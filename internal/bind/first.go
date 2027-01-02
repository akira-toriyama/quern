package bind

import (
	"slices"
	"strings"

	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// The sides that DuckDB 2.0.1 tests first below an unnest of FROM.
//
// DuckDB runs an unnest of FROM as a join of each row with the elements of its
// list. Its planner moves conditions to the rows below that join before its
// optimizer runs (PushEligibleFilterExpressionsIntoDelimJoinInputs), one WHERE
// after the other from the unnest up, and each by the sides of its AND as the
// query writes them:
//
//   - Of the WHERE right over the unnest, every side that reads a column, and
//     none of the unnest. Where one side stays, the WHERE stays.
//   - Of the WHERE of a query around, every side that reads a column, cannot
//     fail as DuckDB binds it (failsAsBound) and holds no query, and whose
//     columns every select list on the way gives as they are, down to a column
//     below the unnest. Where one side stays, the WHERE stays. None of its
//     sides moves where an item of a list on the way can fail as DuckDB binds
//     it, or holds a query: `'5'::int as z` is such an item.
//   - Nothing moves from above a WHERE that stays, nor from above anything else
//     than a select list: an ORDER BY, a DISTINCT, a GROUP BY, a LIMIT, an
//     unnest in a select list, a query of WITH.
//
// The sides that moved are one filter, in the order in which they came: those
// of the WHERE over the unnest, then those of each query around, from the inside
// out. The optimizer computes the parts of them that read no column and
// rewrites the rest, splits them at AND once more, and puts them in a new
// order (FilterCombiner::GenerateFilters): the sides that are no comparison
// with a value first, in the order in which they came, and then the
// comparisons with a value, by what they compare.
//
// So a side of a query around is tested before every side of the WHERE over
// the unnest that can fail where three things hold: the side moved, it is no
// comparison with a value once it is rewritten (firstForm), and every side of
// that WHERE that can fail is a comparison with a value (combines). A row that
// such a side drops is left out where the WHERE fails in it: those sides are
// First of the WHERE (plan.Filter).
//
// Every other side of a query around counts only in the rows for which the WHERE
// does not fail (exec/wanted.go, belowUnnest). There quern stops where DuckDB
// may not. DuckDB tests the comparisons with a value in the order in which the
// filter first has what they compare, so one of a query around can come before
// one of the WHERE, and quern does not follow that order. Nor does it take a
// side of a form that was not measured (plainTest), as `lower(k) in ('a')`.
// It never takes a side that DuckDB tests later: quern then answers for a row at
// which DuckDB stops.

// isColumn reports whether e is a column as it is.
func isColumn(e plan.Expr) bool {
	_, ok := e.(*plan.Column)
	return ok
}

// writtenSides returns the sides of the AND at the top of e as the query writes
// it, in their order, or e. The NOT of an OR is one side here, and two sides
// once DuckDB has rewritten it (sidesOfAnd).
func writtenSides(e plan.Expr) []plan.Expr {
	if logic, ok := e.(*plan.Logic); ok && logic.Op == plan.And {
		return append(writtenSides(logic.Left), writtenSides(logic.Right)...)
	}
	return []plan.Expr{e}
}

// readsValue reports whether e reads a column in DuckDB 2.0.1 too. A side of a
// WHERE that reads none stays where it is. DuckDB has a function of a value
// whose type is "NULL", as a key that is null in every row, as the NULL
// constant when it binds the query: `upper(x) is null` reads no column there
// (measured, also for a field and for an element of that type, and for LIKE).
// A comparison with such a value counts as such a function here.
func readsValue(e plan.Expr) bool {
	switch e.(type) {
	case *plan.Column:
		return true
	case *plan.Call, *plan.Like, *plan.Compare, *plan.In:
		null := false
		rebuilt(e, func(x plan.Expr) plan.Expr {
			// As the query writes it, without what the binder put around it.
			for cast, ok := x.(*plan.Cast); ok && cast.Implicit; cast, ok = x.(*plan.Cast) {
				x = cast.X
			}
			null = null || x.Type().Kind == value.KindNull
			return x
		})
		if null {
			return false
		}
	}
	found := false
	rebuilt(e, func(x plan.Expr) plan.Expr {
		found = found || readsValue(x)
		return x
	})
	return found
}

// movable returns the sides of cond, the condition of the WHERE of a query
// around an unnest of FROM, that the planner of DuckDB 2.0.1 moves below that
// unnest if the select lists on the way let it, and whether those are all its
// sides. It reports a side that it does not decide as one that stays.
func movable(cond plan.Expr) (sides []plan.Expr, all bool) {
	all = true
	for _, s := range writtenSides(cond) {
		if !readsValue(s) || hasLambda(s) || hasSubquery(s) || hasEqualsAny(s) || failsAsBound(s) {
			all = false
			continue
		}
		sides = append(sides, s)
	}
	return sides, all
}

// throughList returns moving, the sides that the planner of DuckDB 2.0.1 moves
// from each WHERE above list, the select list of a query, as the rows below the
// list have them. moving has the sides of one WHERE after the other, from the
// inside out.
//
// A side goes through by the columns that the list gives as they are. One that
// reads another item stays above, with its WHERE and with every WHERE above
// that one. No side goes through a list with an item that can fail as DuckDB
// binds it or that holds a query.
func throughList(moving [][]plan.Expr, list *plan.Project) [][]plan.Expr {
	if len(moving) == 0 || slices.ContainsFunc(list.Items, func(item plan.Item) bool {
		return !isColumn(item.Expr) && (hasSubquery(item.Expr) || failsAsBound(item.Expr))
	}) {
		return nil
	}
	var out [][]plan.Expr
	for _, sides := range moving {
		var through []plan.Expr
		for _, s := range sides {
			if readsOnly(s, func(c *plan.Column) bool { return isColumn(list.Items[c.Index].Expr) }) {
				through = append(through, inPlace(s, func(c *plan.Column) plan.Expr { return list.Items[c.Index].Expr }))
			}
		}
		out = append(out, through)
		if len(through) < len(sides) {
			break
		}
	}
	return out
}

// hasLambda reports whether a lambda is among e and its operands.
func hasLambda(e plan.Expr) bool {
	found := false
	var see func(x plan.Expr) plan.Expr
	see = func(x plan.Expr) plan.Expr {
		if _, ok := x.(*plan.Lambda); ok {
			found = true
		}
		if !found {
			rebuilt(x, see)
		}
		return x
	}
	see(e)
	return found
}

// firstBelow returns the AND of the sides of moving that DuckDB 2.0.1 tests
// before the sides of cond, the condition of a WHERE over u, an unnest of FROM,
// or nil. moving has the sides that its planner moves from each WHERE of the
// queries around, from the inside out, in the columns of u.
func (b *binder) firstBelow(moving [][]plan.Expr, cond plan.Expr, u *plan.Unnest) plan.Expr {
	if len(moving) == 0 || u.Entries {
		return nil
	}
	// The WHERE stays where a side of it does.
	last := len(u.Columns()) - 1
	for _, s := range writtenSides(cond) {
		if !readsValue(s) || hasLambda(s) || !readsOnly(s, func(c *plan.Column) bool { return c.Index != last }) {
			return nil
		}
	}
	// A side of it that can fail and is no comparison with a value is tested
	// before every side that came after it.
	for _, s := range sidesOfAnd(cond) {
		if canFail(s) && !b.combines(s) {
			return nil
		}
	}
	var base plan.Node = u
	for {
		below, ok := base.(*plan.Unnest)
		if !ok {
			break
		}
		base = below.Input
	}
	width := len(base.Columns())
	var out plan.Expr
	for _, sides := range moving {
		stays := false
		for _, moved := range sides {
			if !readsOnly(moved, func(c *plan.Column) bool { return c.Index < width }) {
				stays = true
				continue
			}
			for _, s := range sidesOfAnd(moved) {
				if firstForm(s) {
					out = allOf(out, s)
				}
			}
		}
		if stays {
			break
		}
	}
	return out
}

// firstForm reports whether s, a side of a condition once DuckDB 2.0.1 has
// rewritten it, is one that its FilterCombiner leaves as it is: no comparison
// with a value.
func firstForm(s plan.Expr) bool {
	if !plainTest(s) {
		return false
	}
	if logic, ok := logicOf(s); ok {
		return logic.Op == plan.Or && !sharesPart(logic)
	}
	if not, ok := s.(*plan.Not); ok {
		s = not.X
	}
	switch s := s.(type) {
	case *plan.Column, *plan.In, *plan.IsNull, *plan.Like, *plan.Call:
		return true
	case *plan.Compare:
		return s.Op == plan.Distinct || s.Op == plan.NotDistinct
	}
	return false
}

// firstCalls are the functions of which a call is a test that DuckDB leaves as
// it is.
var firstCalls = map[string]bool{"starts_with": true, "ends_with": true, "contains": true, "list_contains": true}

// plainTest reports whether e is a test of columns as they are against values
// that the query writes, or an AND, an OR or a NOT of such tests. What DuckDB
// 2.0.1 rewrites such a test to was measured for each form. A value that the
// binder converted by a conversion that can fail is none (plan.Const, CanFail):
// a side with one does not move.
func plainTest(e plan.Expr) bool {
	column := func(x plan.Expr) bool {
		c, ok := x.(*plan.Column)
		return ok && c.Type().Kind != value.KindNull
	}
	written := func(x plan.Expr) bool {
		c, ok := x.(*plan.Const)
		return ok && !c.Value.IsNull() && !c.CanFail
	}
	switch e := e.(type) {
	case *plan.Column:
		return e.Type().Kind == value.KindBoolean
	case *plan.Compare:
		return !e.Mixed && (column(e.Left) && written(e.Right) || written(e.Left) && column(e.Right))
	case *plan.In:
		return !e.Mixed && column(e.X) && !slices.ContainsFunc(e.List, func(x plan.Expr) bool { return !written(x) })
	case *plan.Like:
		if !column(e.X) || !written(e.Pattern) || e.Escape != nil {
			return false
		}
		pattern := e.Pattern.(*plan.Const).Value
		return pattern.Kind() == value.KindVarchar && strings.ContainsAny(pattern.Str(), "%_")
	case *plan.IsNull:
		return column(e.X)
	case *plan.Call:
		return firstCalls[e.Func.Name] && len(e.Args) == 2 && column(e.Args[0]) && written(e.Args[1])
	case *plan.Not:
		if e.Split != nil {
			return plainTest(e.Split)
		}
		return plainTest(e.X)
	case *plan.Logic:
		return plainTest(e.Left) && plainTest(e.Right)
	}
	return false
}

// sharesPart reports whether DuckDB may take a part out of or, an OR: every
// side has a same part (plan.Shared).
func sharesPart(or *plan.Logic) bool {
	sides := plan.Run(or)
	lists := make([][]plan.Expr, len(sides))
	for i, side := range sides {
		lists[i] = []plan.Expr{side}
		if and, ok := logicOf(side); ok && and.Op == plan.And {
			lists[i] = plan.Run(and)
		}
	}
	return len(plan.Shared(lists)) > 0
}

// combines reports whether s is a comparison that the FilterCombiner of DuckDB
// 2.0.1 takes: one of an expression that reads a column with a part that reads
// none and has a value once DuckDB has computed it (Source.Folded), as `0` and
// `date '2026-12-16'`. A part without a value, as `'zz'::int`, leaves the
// comparison with the sides that are tested in the order in which they came.
func (b *binder) combines(s plan.Expr) bool {
	cmp, ok := s.(*plan.Compare)
	if !ok || cmp.Mixed || cmp.Op == plan.Distinct || cmp.Op == plan.NotDistinct {
		return false
	}
	hasValue := func(x plan.Expr) bool {
		if !foldable(x) {
			return false
		}
		_, ok := b.src.Folded(x).(*plan.Const)
		return ok
	}
	return hasValue(cmp.Left) && !foldable(cmp.Right) || hasValue(cmp.Right) && !foldable(cmp.Left)
}
