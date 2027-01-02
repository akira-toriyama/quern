package exec

import (
	"errors"
	"slices"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// This file leaves out a row that an operator cannot compute, where the row is
// not wanted (plan.Node, Wanted): the queries around the operator drop it, a
// side of the WHERE or the HAVING of its own query that reads no column is false
// or NULL, or what an OR of that HAVING says of the keys alone is.
//
// DuckDB 2.0.1 tests the WHERE of a query below the operators of the query that
// is its table, where it can, so a row that the WHERE drops never reaches them.
// quern runs each query in its turn, and gets the same result another way: an
// operator that fails in a row asks what is wanted of it (unwanted), and leaves
// the row out if that drops it. The row is then as if the input did not have it:
// nothing above reads it, and no notice counts it. An error counts only in a row
// that every side keeps, as in an AND of one WHERE (eitherFalse).
//
// Nothing is asked in a run in which nothing fails.
//
// An item of a select list that only such sides read is one that DuckDB does not
// compute in the list at all: a side computes it, where it needs its value
// (plan.Project, Lazy). So where such an item fails in a row that is wanted, the
// sides that read it decide, and the item is a NULL where none of them needs it
// (lazily).
//
// A side of what is wanted is asked only if every part of it that reads no
// column has a value (folds). DuckDB computes such a part before it decides
// where it tests a side, and leaves a side with a part that fails where the
// query has it, above the operator.
//
// A side that reads no column at all is false or NULL for every row, or for
// none. Where it is, DuckDB computes nothing below the filter that has the side,
// so nothing that fails in a row counts there (never), also inside a query
// inside an expression.
//
// A side that reads a column drops a row only after what DuckDB computes ahead
// of it. That is a query inside an expression, which DuckDB computes for every
// row that reaches the operator: an error from inside it counts in every row
// (run.within). In a filter whose condition holds such a query, it is more
// (aheadOf). In a WHERE over an unnest of FROM, it is the sides of that WHERE
// that DuckDB tests below the unnest (belowUnnest). There, some sides are tested
// before even those, and drop a row whatever fails in the WHERE (plan.Filter,
// First).

// unwanted asks the Wanted of one operator of the rows that fail in it. A nil
// one is that of an operator without Wanted, which drops nothing.
type unwanted struct {
	run  *run
	in   plan.Node
	cond plan.Expr
	// filter is the condition of the filter that asks, where it holds a query
	// inside an expression, or nil (of).
	filter plan.Expr
	// below are the sides of the condition of the filter that asks which DuckDB
	// tests below the last unnest of FROM, or nil (of).
	below plan.Expr
	// The rest is compiled when the first row fails.
	compiled bool
	// never says that a side of cond that reads no column is false or NULL, so
	// that no row is wanted.
	never bool
	// eval computes the sides of cond that read a column. It is nil if there is
	// none, or if they do not compile.
	eval evaluator
	// ahead computes what DuckDB computes of filter before it asks cond (aheadOf).
	// It is nil without filter.
	ahead evaluator
	// early computes below, which DuckDB computes before it asks cond too. It is
	// nil without below.
	early evaluator
	// first are the sides of cond that DuckDB tests before below (plan.Filter,
	// First), or nil, and firstly computes them.
	first   plan.Expr
	firstly evaluator
}

// unwanted returns what asks wanted of the rows of in, or nil without wanted.
func (r *run) unwanted(wanted plan.Expr, in plan.Node) *unwanted {
	if wanted == nil {
		return nil
	}
	return &unwanted{run: r, in: in, cond: wanted}
}

// of returns u for the rows in which the condition of n fails, the filter that
// asks.
func (u *unwanted) of(n *plan.Filter) *unwanted {
	if u == nil {
		return nil
	}
	if hasSubquery(n.Cond) {
		u.filter = n.Cond
	}
	if !n.Having {
		u.below = belowUnnest(n.Cond, u.in)
		u.first = n.First
	}
	return u
}

// drops reports whether row, in which the operator failed with err, is a row
// that is not wanted: what is asked of it is false or NULL, and does not fail
// itself.
//
// It reports false for an error that is not one of the row: one that quern has
// no answer for, and one of the query, as a pattern that no LIKE reads. Where a
// side that reads a column drops the row, it reports false also for an error
// that came up inside a query inside an expression, which DuckDB computes for
// every row before it looks at the row (run.within), and for a row in which a
// part of the condition of a filter fails that DuckDB computes as early
// (aheadOf, belowUnnest). The second row of such a query is no such error:
// DuckDB looks for it in the rows that are wanted. A row that a side drops which
// DuckDB tests before the sides below an unnest (plan.Filter, First) is not
// wanted, whatever fails in those.
func (u *unwanted) drops(err error, row []value.Value) bool {
	if u == nil || !ofRow(err) {
		return false
	}
	if !u.compiled {
		u.compiled = true
		u.compile()
	}
	switch {
	case u.never:
		return true
	case err == u.run.within || u.eval == nil:
		return false
	}
	if v, err := u.eval(row); err != nil || !v.IsNull() && v.Bool() {
		return false
	}
	if u.firstly != nil {
		if v, err := u.firstly(row); err == nil && (v.IsNull() || !v.Bool()) {
			return true
		}
	}
	for _, ahead := range []evaluator{u.early, u.ahead} {
		if ahead == nil {
			continue
		}
		if _, err := ahead(row); err != nil {
			return false
		}
	}
	return true
}

// ofRow reports whether err is an error of the row that an operator computed:
// not one that quern has no answer for, and not one of the query.
func ofRow(err error) bool {
	de, ok := errors.AsType[*diag.Error](err)
	return ok && de.Kind != diag.Internal && de.Kind != diag.UnsupportedSyntax && de.Kind != diag.SQLSyntax
}

// fate is what becomes of a row in which an item of a select list fails
// (lazily.fate).
type fate uint8

const (
	// errorCounts: the run stops at the error.
	errorCounts fate = iota
	// rowLeftOut: the row is none of the result.
	rowLeftOut
	// itemUnread: nothing reads the item in the row, and it is a NULL there.
	itemUnread
)

// lazily decides what becomes of a row in which an item of a select list fails
// that only sides read which DuckDB 2.0.1 tests below the list (plan.Project,
// Lazy). DuckDB computes no such item in the list: a side computes it, in the
// rows in which it needs its value. quern computes the item for each row of the
// list, and where it fails, it asks the sides what they do with the row
// (plan.Project, Readers), which have the item in the place of its column. They
// are the sides of one AND, as in a WHERE: an error counts only in a row that
// the others keep (eitherFalse).
//
//   - A side drops the row, and none fails: the row is left out, as DuckDB drops
//     it below the list.
//   - The sides keep the row: none of them read the item there, so nothing does,
//     and the item is a NULL in the row. So is it where the side that read it is
//     a side of an AND whose other side is false or NULL in the row, which the
//     error does not count in (eitherFalse). DuckDB 2.0.1 stops there where that
//     side comes first in the AND, and quern answers, as it does where the
//     query around takes the list (D-029 in docs/duckdb-differences.md).
//   - A side fails, as the one does that reads the item: the error of the item
//     counts.
//
// DuckDB computes a query inside such an item for each row that reaches the
// list, whatever the sides read. So an error from inside it counts as it does
// for any item (unwanted.drops), and where the sides keep the row, a second row
// of that query counts too: the item is a NULL only where its queries alone give
// a value.
//
// A side with a part that reads no column and has no value is none that DuckDB
// tests below the list (folds): it computes the items in the list then, and so
// every error of one counts.
type lazily struct {
	unwanted *unwanted
	c        compiler
	list     *plan.Project
	// The rest is compiled when the first such item fails.
	compiled bool
	// readers computes the sides that read the items. It is nil where the list
	// computes the items after all.
	readers evaluator
	// inside computes the queries inside each item alone.
	inside [][]evaluator
}

// fate says what becomes of row, in which the item at of the list failed with
// err.
func (l *lazily) fate(at int, err error, row []value.Value) fate {
	if l.unwanted.drops(err, row) {
		return rowLeftOut
	}
	if l.list.Lazy == nil || !l.list.Lazy[at] || !ofRow(err) || err == l.c.run.within {
		return errorCounts
	}
	if !l.compiled {
		l.compiled = true
		l.compile()
	}
	if l.readers == nil {
		return errorCounts
	}
	v, err := l.readers(row)
	switch {
	case err != nil:
		return errorCounts
	case v.IsNull() || !v.Bool():
		return rowLeftOut
	}
	for _, query := range l.inside[at] {
		if _, err := query(row); err != nil {
			return errorCounts
		}
	}
	return itemUnread
}

// compile makes readers and inside of l.
func (l *lazily) compile() {
	for _, side := range filters(l.list.Readers) {
		if !l.c.folds(side) {
			return
		}
	}
	inside := make([][]evaluator, len(l.list.Items))
	for i, item := range l.list.Items {
		if !l.list.Lazy[i] {
			continue
		}
		for _, q := range subqueries(item.Expr) {
			eval, err := l.c.subquery(q)
			if err != nil {
				return
			}
			inside[i] = append(inside[i], eval)
		}
	}
	readers, err := l.c.condition(l.list.Readers)
	if err != nil {
		return
	}
	l.readers, l.inside = readers, inside
}

// compile makes never, eval, ahead, early and firstly of u.
func (u *unwanted) compile() {
	c := u.run.compiler(u.in)
	var cond plan.Expr
	for _, side := range filters(u.cond) {
		switch {
		case !c.folds(side):
		case foldable(side):
			if v, _ := c.fold(side); v.IsNull() || !v.Bool() {
				u.never = true
			}
		case cond == nil:
			cond = side
		default:
			cond = &plan.Logic{Span: cond.Pos().Cover(side.Pos()), Op: plan.And, Left: cond, Right: side}
		}
	}
	if cond == nil {
		return
	}
	eval, err := c.condition(cond)
	if err != nil {
		return
	}
	if u.filter != nil {
		// Without it, nothing says which errors of the filter count in every row,
		// so every one counts.
		if u.ahead, err = c.aheadOf(u.filter); err != nil {
			return
		}
	}
	if u.below != nil {
		// The same holds for it.
		if u.early, err = c.condition(u.below); err != nil {
			return
		}
	}
	if u.first != nil && u.filter == nil && !slices.ContainsFunc(filters(u.below), func(side plan.Expr) bool { return !c.folds(side) }) {
		// Without it, the sides are asked after what is below, as the rest.
		u.firstly, _ = c.condition(u.first)
	}
	u.eval = eval
}

// belowUnnest returns the sides of the AND at the top of cond, the condition of
// a filter over in, that DuckDB 2.0.1 tests below the last unnest of FROM: those
// that do not read the column of that unnest. It is nil where in is no unnest of
// FROM, and where every side reads the column.
//
// DuckDB tests such a side right after the last unnest whose column it reads,
// or before every unnest (D-049 in docs/duckdb-differences.md has what that
// means for a row that a later unnest leaves out). The sides that the queries
// around the filter ask of a row come after them, in the same filter where such
// a side compares (its plan, also for LEFT JOIN … ON TRUE and with two
// unnests). So what fails in a side below counts in every row, also in one that
// those sides drop: `select id from (select id from stdin, unnest(tags) as u(t)
// where v::int > 0) where id <> 2` stops at a v that is no number in the row
// with the id 2. Among themselves the sides below are the sides of one AND: an
// error counts in a row that the others keep.
//
// Some of the sides that the queries around ask are tested before the sides
// below, not after them: those that the planner of DuckDB moved below the unnest
// and that its optimizer leaves as no comparison with a value, as an `or`, an
// `in` list, a `like` and `is distinct from`. The binder says which they are
// (plan.Filter, First), and a row that one of them drops is left out before a
// side below counts (unwanted.drops): `… where id in (1, 3)` around the same
// query answers. Of the sides that DuckDB moves, quern takes as First only the
// forms that were measured. With any other, as `lower(k) in ('a')`, it stops
// where DuckDB does not.
//
// A side with a lambda is such a side too, where the lambda does not read the
// column either. One with a query inside an expression or with = ANY is not:
// DuckDB computes those in a place of their own (aheadOf has what counts of a
// query inside in every row).
//
// That is so for the WHERE alone. The sides of HAVING that DuckDB tests before
// it groups stay above the unnest, with the sides that are asked (measured).
func belowUnnest(cond plan.Expr, in plan.Node) plan.Expr {
	u, ok := in.(*plan.Unnest)
	if !ok || !u.FromTable {
		return nil
	}
	last := len(u.Columns()) - 1
	var below plan.Expr
	for _, side := range filters(cond) {
		switch {
		case !readsOnlyIn(side, func(c *plan.Column) bool { return c.Index != last }, true):
		case below == nil:
			below = side
		default:
			below = &plan.Logic{Span: below.Pos().Cover(side.Pos()), Op: plan.And, Left: below, Right: side}
		}
	}
	return below
}

// aheadOf compiles what DuckDB 2.0.1 computes of cond, the condition of a
// filter with a query inside an expression, before it tests the sides that the
// queries around the filter ask of a row. What fails there counts in every row,
// also in one that those sides drop.
//
// DuckDB runs each query inside as a join with the rows that reach it, one
// query after the other in the order of the SQL, and it tests those sides below
// the last join alone: the rows that they drop are no rows of that join
// (measured). So it computes ahead of them:
//
//   - the sides of the AND at the top of cond that do not hold the last query.
//     Where they drop the row, it computes no more of it.
//   - in the sides that hold the last query, every query but the last one, with
//     its second row, and the rows of the last one.
//
// After them it looks for a second row of the last query, and computes the rest
// of the sides that hold it, as a cast around a query and the other side of an
// OR. So `where v::int > 0 and (select …) is not null` stops at a v that is no
// number in every row, and at a second row of the query only in a row that is
// wanted.
func (c compiler) aheadOf(cond plan.Expr) (evaluator, error) {
	all := subqueries(cond)
	last := all[len(all)-1]
	var before plan.Expr
	var with []*plan.Subquery
	for _, side := range filters(cond) {
		inside := subqueries(side)
		switch {
		case slices.Contains(inside, last):
			with = append(with, inside...)
		case before == nil:
			before = side
		default:
			before = &plan.Logic{Span: before.Pos().Cover(side.Pos()), Op: plan.And, Left: before, Right: side}
		}
	}
	keeps := func([]value.Value) (bool, error) { return true, nil }
	if before != nil {
		eval, err := c.condition(before)
		if err != nil {
			return nil, err
		}
		keeps = func(row []value.Value) (bool, error) {
			v, err := eval(row)
			return err == nil && !v.IsNull() && v.Bool(), err
		}
	}
	queries := make([]evaluator, len(with))
	for i, q := range with {
		if q != last {
			eval, err := c.subquery(q)
			if err != nil {
				return nil, err
			}
			queries[i] = eval
			continue
		}
		rows, err := c.inside(q)
		if err != nil {
			return nil, err
		}
		queries[i] = func(row []value.Value) (value.Value, error) {
			_, err := rows(row)
			return value.Null, err
		}
	}
	return func(row []value.Value) (value.Value, error) {
		if ok, err := keeps(row); err != nil || !ok {
			return value.Null, err
		}
		for _, query := range queries {
			if _, err := query(row); err != nil {
				return value.Null, err
			}
		}
		return value.Null, nil
	}, nil
}

// subqueries returns the queries inside e, in the order of the SQL. It does not
// look into the plan of one.
func subqueries(e plan.Expr) []*plan.Subquery {
	var out []*plan.Subquery
	var see func(x plan.Expr)
	see = func(x plan.Expr) {
		if s, ok := x.(*plan.Subquery); ok {
			out = append(out, s)
			return
		}
		for _, operand := range operands(x) {
			see(operand)
		}
	}
	see(e)
	slices.SortStableFunc(out, func(a, b *plan.Subquery) int { return a.Span.Offset - b.Span.Offset })
	return out
}

// folds reports whether every part of e that reads no column has a value, once
// DuckDB has computed such parts (folded).
func (c compiler) folds(e plan.Expr) bool { return !withoutValue(c.folded(e)) }

// except returns the numbers from 0 up to n that are not in left, which is in
// order.
func except(n int, left []int) []int {
	out := make([]int, 0, n-len(left))
	for i := range n {
		if len(left) > 0 && left[0] == i {
			left = left[1:]
			continue
		}
		out = append(out, i)
	}
	return out
}
