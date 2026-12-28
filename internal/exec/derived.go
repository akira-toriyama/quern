package exec

import (
	"maps"

	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// derived runs the query that is the table of n (plan.Scan.From), and makes its
// rows the input of r: what the operators above n read, what the notices of r
// count, and what a row of the result of r is made from.
//
// The inner query is a run of its own, so its notices are about its own WHERE
// and its own rows. base says which row of the input each of its rows came
// from, for a message that names a row. Rows that came from no single row, as
// the groups of a GROUP BY, are named by their place among the rows of that
// query (run.of).
func (r *run) derived(n *plan.Scan) (rows, error) {
	whole := n.Whole
	if whole == nil {
		whole = n.From
	}
	sub := &run{
		query: &plan.Query{SQL: r.query.SQL, Root: whole},
		in:    r.in, source: r.source, base: r.base, blocks: r.blocks, of: r.of,
		zone: r.zone, matched: -1, listAbove: n.Whole != nil,
	}
	out, err := sub.node(n.From)
	if err != nil {
		r.failedInRow, r.ofQuery = sub.failedInRow, append(r.ofQuery, sub.ofQuery...)
		return rows{}, err
	}
	if sub.matched < 0 {
		sub.matched = len(out.vals)
	}
	sub.shown = make([]int, len(out.vals))
	base, traced := make([]int, len(out.vals)), sub.of == "the input"
	for i := range out.vals {
		at := out.input(i)
		sub.shown[i] = at
		if traced = traced && at != noRow; traced {
			base[i] = sub.inputRow(at)
		}
	}
	r.inner = append(append(r.inner, sub.inner...), notices(sub.facts(len(out.vals)))...)
	vals := out.vals
	if width := len(n.Cols); len(vals) > 0 && len(vals[0]) < width {
		// Over an input without rows, the outer query can name a column that the
		// inner one does not have (bind.Source.Open). It is NULL.
		vals = make([][]value.Value, len(out.vals))
		for i, row := range out.vals {
			vals[i] = make([]value.Value, width)
			for j := copy(vals[i], row); j < width; j++ {
				vals[i][j] = value.Null
			}
		}
	}
	r.in, r.base, r.of = value.Table{Columns: n.Cols, Rows: vals, Zone: r.in.Zone}, base, "the input"
	r.blocks = nil
	if keepsBlocks(n.From) {
		r.blocks = make([]int, len(out.vals))
		for i := range out.vals {
			r.blocks[i] = sub.place(out.input(i))
		}
	}
	// An expression that the inner query wrote over a column of its own query in
	// FROM keeps that column, which this query computes now too: the names of
	// the inner query hold for it (compiler.pos).
	r.names, r.depth = n.Names, nil
	if len(sub.names) > 0 {
		r.names, r.depth = maps.Clone(sub.names), make(map[plan.Expr]int, len(sub.names))
		for e := range sub.names {
			r.depth[e] = sub.depth[e] + 1
		}
		maps.Copy(r.names, n.Names)
		maps.DeleteFunc(r.depth, func(e plan.Expr, _ int) bool { _, own := n.Names[e]; return own })
	}
	if !traced {
		r.base, r.of = nil, n.Table
		if n.Table == unnamedQuery {
			r.of = "the query in FROM"
		}
	}
	return rows{vals: vals}, nil
}

// keepsBlocks reports that the rows of n are the rows of the tables of FROM of
// its query, which its WHERE, LIMIT and OFFSET may leave out, with its select
// list: DuckDB passes them on in the blocks in which it made them. A GROUP BY,
// DISTINCT, ORDER BY and an unnest in the select list make new blocks, which
// quern counts in the order of its rows. Of more than 2,048 groups, DuckDB's
// blocks are others. So are they with more than one thread where a LIMIT keeps
// rows after a WHERE, which DuckDB then passes on in full blocks, and where a
// LIMIT keeps the rows of a query in FROM with a LIMIT of its own, or the rows
// of an unnest of FROM, whose constant column DuckDB then adds once for each row
// (measured): quern follows DuckDB with one thread.
func keepsBlocks(n plan.Node) bool {
	for {
		switch x := n.(type) {
		case *plan.Scan:
			return true
		case *plan.Unnest:
			return x.FromTable
		case *plan.Filter:
			n = x.Input
		case *plan.Limit:
			n = x.Input
		case *plan.Project:
			n = x.Input
		default:
			return false
		}
	}
}

// place returns the place of row at of r.in among the rows that DuckDB passes
// on in blocks of vectorSize (run.blocks).
func (r *run) place(at int) int {
	if r.blocks == nil || at < 0 {
		return at
	}
	return r.blocks[at]
}

// unnamedQuery is the name that the binder gives a query in FROM without an
// alias, as DuckDB does.
const unnamedQuery = "unnamed_subquery"
