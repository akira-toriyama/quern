package bind

import (
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// This file makes, of an OR in HAVING, the condition on the keys of GROUP BY
// that every group meets which passes the OR.
//
// DuckDB 2.0.1 makes that condition before it takes any condition into a query
// (JoinDependentFilterRule in src/optimizer/rule/join_dependent_filter.cpp, which
// the ExpressionRewriter runs first): of `having zone = 'x' or zone = 'al' and
// count(*) > 0` it makes `zone = 'x' or zone = 'al'`, and tests that before it
// groups, as it does a side of HAVING that reads keys alone (PushdownAggregate),
// and before the sides of WHERE that can fail, in a filter of its own below
// theirs (measured). A row that the condition drops is then never aggregated,
// so a value of it that does not convert stops nothing. quern keeps the OR
// where the query has it, and asks the condition of a row or a group in which
// an operator fails (wanted.go).
//
// The rule is that of DuckDB, as its source has it and as it was measured:
//
//   - It looks at a side of the AND at the top of HAVING that is an OR, and at
//     the sides of that OR as the query writes them, in parentheses or not. An
//     OR that an alias stands for is one side: DuckDB does not look into it.
//   - One of the sides is an AND with a part that reads keys alone and another
//     that reads an aggregate. Without such a side DuckDB makes nothing.
//   - Of each side it takes the parts of the AND that read keys alone, and a
//     side without such a part leaves nothing to make. An AND that an alias
//     stands for is looked into.
//   - The condition is the OR of what it took of each side.
//
// DuckDB rewrites the OR before that rule sees it. The NOT of an AND or of an OR
// is then the OR or the AND that DuckDB makes of it (plan.Not, Split): an OR of
// HAVING as any other, and parts of a side of one (measured). Where DuckDB takes
// a part that every side has out of the OR (DistributivityRule), what it tests
// before it groups drops the rows that the condition here drops, and may drop
// more.
//
// The condition here is never one that drops a row which DuckDB keeps and then
// fails in. So nothing is made where that is not sure:
//
//   - A part that reads keys alone and can fail (canFail). DuckDB computes its
//     condition for every row, and stops in one that quern never asks.
//   - A part that reads a key which can fail where the query writes it out, as
//     `left(g, 2)` or `v::int`. DuckDB has the key in the place of its column
//     once the condition is below the GROUP BY: it computes the key in the
//     condition too, tests that with the sides of WHERE that can fail, in an
//     order of its own, and takes it through no select list of a query in FROM
//     (measured). What quern asks drops a row before it has computed every
//     part (exec/wanted.go), and would give a result where DuckDB stops.
//   - A query inside an expression, or `= any`.
//   - An OR with a part of which DuckDB may have the answer before it reads a
//     row (knownEarly). It takes such a part out of an AND and an OR one at a
//     time, and what is left of the first pass decides (ConjunctionSimplificationRule
//     tells the rewriter of a NULL that it took out of the OR, and of nothing
//     else): after `or 1 = 2` it makes the condition, after `or 1 = 2 or 1 = 3`
//     and after `or 1 = 2 or null` it makes none, and after `or null or 1 = 2`
//     it makes one again (all measured). A part of an AND that is a NULL stays
//     there, and a key that is compared with a NULL is none of what DuckDB
//     takes of its side.
//
// quern then stops where it stopped before. DuckDB makes one more condition of
// what it made here, for each key that every side compares (PredicateFactoringRule),
// and the same of an OR in WHERE for each column. Those are weaker than their OR
// and count only where they go further down than it does, into a query in FROM
// or below an unnest: quern makes none, and stops there where DuckDB does not.
//
// A condition that is made is not asked everywhere. A WHERE with `= any`, also
// that of a query in FROM, is asked none of it (wanted.go): DuckDB runs `= any`
// as a join, and computes the sides of that WHERE without it, as `v::int > 0`,
// for every row before it tests the condition (its plan). A row in which such a
// side fails stops DuckDB, also where the condition would drop it (measured).

// impliedOnKeys returns the conditions on the keys that the ORs of cond imply,
// one for each side of the AND at the top of cond that gives one. cond is the
// condition of a HAVING over the groups of a query that groups by keys, which
// are the first columns of its rows.
func impliedOnKeys(cond plan.Expr, keys []plan.Expr) []plan.Expr {
	if len(keys) == 0 {
		return nil
	}
	// Whether a key can fail is asked once, of the keys that a condition reads.
	fails := map[int]bool{}
	sure := func(c *plan.Column) bool {
		failing, known := fails[c.Index]
		if !known {
			failing = canFail(keys[c.Index])
			fails[c.Index] = failing
		}
		return !failing
	}
	var out []plan.Expr
	for _, side := range sidesOfAnd(cond) {
		if implied := impliedByOr(side, len(keys), sure); implied != nil {
			out = append(out, implied)
		}
	}
	return out
}

// impliedByOr is the condition on the keys that e implies where e is an OR of
// which DuckDB makes one, and nil otherwise. The keys are the first groups
// columns, and sure says of one that it cannot fail where the query writes it
// out.
func impliedByOr(e plan.Expr, groups int, sure func(*plan.Column) bool) plan.Expr {
	or, ok := logicOf(e)
	if !ok || or.Op != plan.Or || hasSubquery(e) || hasEqualsAny(e) || knownEarly(e) {
		return nil
	}
	key := func(c *plan.Column) bool { return c.Index < groups }
	var out plan.Expr
	both := false
	for _, side := range appendWrittenSidesOfOr(nil, or) {
		var keys plan.Expr
		other := false
		for _, part := range sidesOfAnd(side) {
			switch {
			case !readsOnly(part, key):
				other = true
			case canFail(part) || !readsOnly(part, sure):
				return nil
			default:
				keys = allOf(keys, part)
			}
		}
		if keys == nil {
			return nil
		}
		both = both || other
		out = anyOf(out, keys, or.Span)
	}
	if !both {
		return nil
	}
	return out
}

// anyOf returns x OR y at the span at, or y if x is nil.
func anyOf(x, y plan.Expr, at diag.Span) plan.Expr {
	if x == nil {
		return y
	}
	return &plan.Logic{Span: at, Op: plan.Or, Left: x, Right: y}
}

// appendWrittenSidesOfOr appends the sides of the OR or to out, as the query
// writes them: a side that is an OR is a run of sides too where it stands
// inside or in the SQL. DuckDB reads `a or (b or c)` as one OR of three. An OR
// that an alias stands for is written elsewhere, and is one side.
func appendWrittenSidesOfOr(out []plan.Expr, or *plan.Logic) []plan.Expr {
	for _, side := range [...]plan.Expr{or.Left, or.Right} {
		inner, ok := side.(*plan.Logic)
		if ok && inner.Op == plan.Or && or.Span.Offset <= inner.Span.Offset && inner.Span.End() <= or.Span.End() {
			out = appendWrittenSidesOfOr(out, inner)
		} else {
			out = append(out, side)
		}
	}
	return out
}

// knownEarly reports whether DuckDB may have the answer of a part of the
// condition e before it reads a row, and then rewrite e to another condition
// than the one that the query writes. It reports true for:
//
//   - A NULL, also a place that quern has as NULL in every row: a test may give
//     DuckDB the word null for it (test/gen). A comparison with a NULL, a LIKE
//     and most functions of one are a NULL before DuckDB looks.
//   - A side of an AND, of an OR or of a NOT that reads no column, as `true` or
//     `1 = 2`.
//   - A value that reads no column and is not written as it is, as lower('AL')
//     or try_cast('x' as integer): DuckDB computes it, to a NULL or to a value.
//     A constant under a conversion that is no TRY_CAST counts as written.
//   - IS [NOT] DISTINCT FROM between a time and a value that reads no column:
//     DuckDB knows the answer for a date beside a time of a day that is not
//     midnight, and for date_trunc beside a time that is not truncated
//     (ComparisonSimplificationRule, DateTruncSimplificationRule).
func knownEarly(e plan.Expr) bool {
	known := false
	// see reports whether x reads the row, and whether it is a value as the
	// query writes it. inLogic says that x is a side of an AND, an OR or a NOT.
	var see func(x plan.Expr, inLogic bool) (row, written bool)
	see = func(x plan.Expr, inLogic bool) (bool, bool) {
		known = known || x.Type().Kind == value.KindNull
		var logic, cast, times bool
		switch x := x.(type) {
		case *plan.Column, *plan.Param:
			return true, false
		case *plan.Const:
			known = known || inLogic || x.Value.IsNull()
			return false, true
		case *plan.Logic, *plan.Not:
			logic = true
		case *plan.Cast:
			cast = !x.Try
		case *plan.Compare:
			times = (x.Op == plan.Distinct || x.Op == plan.NotDistinct) && (isTime(x.Left) || isTime(x.Right))
		}
		row, written, free := false, cast, false
		rebuilt(x, func(operand plan.Expr) plan.Expr {
			r, w := see(operand, logic)
			row, written, free = row || r, written && w, free || !r
			return operand
		})
		known = known || !row && (inLogic || !written) || times && free
		return row, written
	}
	see(e, true)
	return known
}

// isTime reports whether e is a date, a time of a day, or both.
func isTime(e plan.Expr) bool {
	switch e.Type().Kind {
	case value.KindDate, value.KindTime, value.KindTimestamp, value.KindTimestampTZ:
		return true
	}
	return false
}
