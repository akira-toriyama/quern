package exec

import (
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// This file runs a query inside an expression (plan.Subquery).
//
// The query is a run of its own for each row of the operator it stands in, over
// one row: the values that it reads of that row (plan.Subquery.Outer). Its
// errors are about that row, so they name it, and not a row of the inner run.
// It has no notices: its rows are not rows of the input, and the time zone is
// the only thing that it shares with the run around it.
//
// DuckDB 2.0.1 runs such a query as a join below the operator that reads it, so
// it computes the query for every row that reaches that operator, whatever the
// expression around it needs. An error in it then stops the query even where
// COALESCE or an OR has its value already. A compiler does the same: an
// expression that holds a Subquery first computes all of them, in the order of
// the text, and then the rest of it (eagerly). A condition of a filter does it
// for each side of an AND at its top, because DuckDB filters by the other sides
// first: an error in a side counts only where the other sides are true
// (eitherFalse), as for any side.

// pending are the queries inside an expression that a compiler has met, which
// the evaluator of the whole expression computes first, and their values for
// the row.
type pending struct {
	evals []evaluator
	vals  []value.Value
}

// eagerly compiles e, which holds a Subquery, so that its queries are computed
// first, for every row. compile reads the expression as a value, and part as
// the side of a condition at its place.
func (c compiler) eagerly(e plan.Expr, compile func(compiler, plan.Expr) (evaluator, error)) (evaluator, error) {
	c.pending = &pending{}
	eval, err := compile(c, e)
	if err != nil {
		return nil, err
	}
	subs := c.pending
	return func(row []value.Value) (value.Value, error) {
		for i, sub := range subs.evals {
			v, err := sub(row)
			if err != nil {
				return value.Null, err
			}
			subs.vals[i] = v
		}
		return eval(row)
	}, nil
}

// subquery compiles a query inside an expression. Its value is the one that
// eagerly computed for the row.
func (c compiler) subquery(e *plan.Subquery) (evaluator, error) {
	outer, err := c.compileAll(e.Outer...)
	if err != nil {
		return nil, err
	}
	cols := make([]value.Field, len(e.Outer))
	for i, x := range e.Outer {
		cols[i] = value.Field{Type: x.Type()}
	}
	r := c.run
	run := func(row []value.Value) (value.Value, error) {
		vals := make([]value.Value, len(outer))
		for i, eval := range outer {
			v, err := eval(row)
			if err != nil {
				r.within = err
				return value.Null, err
			}
			vals[i] = v
		}
		in := value.Table{Columns: cols, Rows: [][]value.Value{vals}, Zone: r.in.Zone}
		sub := &run{
			query: &plan.Query{SQL: r.query.SQL, Root: e.Root},
			in:    in, source: in, of: "the input", zone: r.zone, matched: -1, inside: true,
		}
		out, err := sub.node(e.Root)
		if err != nil {
			r.ofQuery, r.within = append(r.ofQuery, sub.ofQuery...), err
			return value.Null, err
		}
		switch n := len(out.vals); {
		case e.Exists:
			return value.Boolean(n > 0), nil
		case n == 0:
			return value.Null, nil
		case n == 1:
			return out.vals[0][0], nil
		default:
			return value.Null, diag.Errorf(diag.TooManyRows, "the query in the place of a value gives %d rows for this row, and it has to give one: keep one row with a condition or limit 1, or make one value of them with an aggregate, as in list(%s)", n, e.Column).At(e.Span)
		}
	}
	if c.pending == nil {
		return run, nil
	}
	at := len(c.pending.evals)
	c.pending.evals = append(c.pending.evals, run)
	c.pending.vals = append(c.pending.vals, value.Null)
	slots := c.pending
	return func([]value.Value) (value.Value, error) { return slots.vals[at], nil }, nil
}

// hasSubquery reports whether e or one of its operands is a Subquery. It does not
// look into the plan of one.
func hasSubquery(e plan.Expr) bool {
	if _, ok := e.(*plan.Subquery); ok {
		return true
	}
	for _, x := range operands(e) {
		if hasSubquery(x) {
			return true
		}
	}
	return false
}
