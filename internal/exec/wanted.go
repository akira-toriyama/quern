package exec

import (
	"errors"
	"slices"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// This file leaves out a row that an operator cannot compute, where the queries
// around the operator do not want the row (plan.Node, Wanted).
//
// DuckDB 2.0.1 tests the WHERE of a query below the operators of the query that
// is its table, where it can, so a row that the WHERE drops never reaches them.
// quern runs each query in its turn, and gets the same result another way: an
// operator that fails in a row asks what the queries around it want (unwanted),
// and leaves the row out if they drop it. The row is then as if the input did
// not have it: nothing above reads it, and no notice counts it. An error counts
// only in a row that every side keeps, as in an AND of one WHERE (eitherFalse).
//
// Nothing is asked in a run in which nothing fails.
//
// A side of what they want is asked only if every part of it that reads no
// column has a value (folds). DuckDB computes such a part before it decides
// where it tests a side, and leaves a side with a part that fails where the
// query has it, above the operator.

// unwanted asks the Wanted of one operator of the rows that fail in it. A nil
// one is that of an operator without Wanted, which drops nothing.
type unwanted struct {
	run  *run
	in   plan.Node
	cond plan.Expr
	// eval computes cond. It is compiled when the first row fails, and stays nil
	// if it does not compile.
	eval     evaluator
	compiled bool
}

// unwanted returns what asks wanted of the rows of in, or nil without wanted.
func (r *run) unwanted(wanted plan.Expr, in plan.Node) *unwanted {
	if wanted == nil {
		return nil
	}
	return &unwanted{run: r, in: in, cond: wanted}
}

// drops reports whether row, in which the operator failed with err, is a row
// that the queries around the operator drop: what they ask of it is false or
// NULL, and does not fail itself.
//
// It reports false for an error that is not one of the row: one that quern has
// no answer for, one of the query, as a pattern that no LIKE reads, and one
// that came up inside a query inside an expression, which DuckDB computes for
// every row before it looks at the row (run.within). The second row of such a
// query is no such error: DuckDB looks for it in the rows that are wanted.
func (u *unwanted) drops(err error, row []value.Value) bool {
	if u == nil || err == u.run.within {
		return false
	}
	de, ok := errors.AsType[*diag.Error](err)
	if !ok || de.Kind == diag.Internal || de.Kind == diag.UnsupportedSyntax || de.Kind == diag.SQLSyntax {
		return false
	}
	if !u.compiled {
		u.compiled = true
		c := u.run.compiler(u.in)
		var cond plan.Expr
		for _, side := range chain(u.cond, plan.And) {
			switch {
			case !c.folds(side):
			case cond == nil:
				cond = side
			default:
				cond = &plan.Logic{Span: cond.Pos().Cover(side.Pos()), Op: plan.And, Left: cond, Right: side}
			}
		}
		if cond != nil {
			if eval, err := c.condition(cond); err == nil {
				u.eval = eval
			}
		}
	}
	if u.eval == nil {
		return false
	}
	v, err := u.eval(row)
	return err == nil && (v.IsNull() || !v.Bool())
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
