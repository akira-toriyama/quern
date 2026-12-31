package exec

import (
	"errors"
	"slices"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// This file leaves out a row that an operator cannot compute, where the row is
// not wanted (plan.Node, Wanted): the queries around the operator drop it, or a
// side of the WHERE or the HAVING of its own query that reads no column is false
// or NULL.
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
// (aheadOf).

// unwanted asks the Wanted of one operator of the rows that fail in it. A nil
// one is that of an operator without Wanted, which drops nothing.
type unwanted struct {
	run  *run
	in   plan.Node
	cond plan.Expr
	// filter is the condition of the filter that asks, where it holds a query
	// inside an expression, or nil (of).
	filter plan.Expr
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
}

// unwanted returns what asks wanted of the rows of in, or nil without wanted.
func (r *run) unwanted(wanted plan.Expr, in plan.Node) *unwanted {
	if wanted == nil {
		return nil
	}
	return &unwanted{run: r, in: in, cond: wanted}
}

// of returns u for the rows in which cond fails, the condition of the filter
// that asks.
func (u *unwanted) of(cond plan.Expr) *unwanted {
	if u != nil && hasSubquery(cond) {
		u.filter = cond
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
// (aheadOf). The second row of such a query is no such error: DuckDB looks for
// it in the rows that are wanted.
func (u *unwanted) drops(err error, row []value.Value) bool {
	if u == nil {
		return false
	}
	de, ok := errors.AsType[*diag.Error](err)
	if !ok || de.Kind == diag.Internal || de.Kind == diag.UnsupportedSyntax || de.Kind == diag.SQLSyntax {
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
	if u.ahead != nil {
		if _, err := u.ahead(row); err != nil {
			return false
		}
	}
	return true
}

// compile makes never, eval and ahead of u.
func (u *unwanted) compile() {
	c := u.run.compiler(u.in)
	var cond plan.Expr
	for _, side := range chain(u.cond, plan.And) {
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
	u.eval = eval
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
	for _, side := range chain(cond, plan.And) {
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

// folds reports whether every part of e that reads no column has a value.
func (c compiler) folds(e plan.Expr) bool {
	if _, ok := e.(*plan.Const); ok {
		return true
	}
	if foldable(e) {
		_, ok := c.fold(e)
		return ok
	}
	return !slices.ContainsFunc(operands(e), func(x plan.Expr) bool { return !c.folds(x) })
}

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
