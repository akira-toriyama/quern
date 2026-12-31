package exec

import (
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// facts is what a query did, for the notices. Collecting it costs a run nothing
// that shows: the filter appends the number of a row to a slice. All that takes
// time belongs in a notice, which looks at the rows again.
type facts struct {
	query *plan.Query
	// in is the input. The numbers of rows below count from 0 in it.
	in value.Table
	// where is the filter over the scan, or nil without a WHERE. A condition on
	// groups (HAVING) is another filter, and not here.
	where *plan.Filter
	// kept are the rows for which the condition was true, in the order of the
	// input, and null the ones for which it was NULL. left are the ones that it
	// left out, because the condition failed and a query around this one drops
	// them (plan.Node, Wanted). It was false for the rest.
	kept, null, left []int
	// passed is the number of rows for which the WHERE was true: more than
	// len(kept) where a side of HAVING, which is tested with it, dropped a row.
	passed int
	// order is the ORDER BY, or nil. distinct are the rows of the input that
	// SELECT DISTINCT kept, which ORDER BY sorts, or nil.
	order    *plan.Sort
	distinct []int
	// matched is Result.Matched, and rows the number of rows of the result. The
	// two differ in a query with a LIMIT, and from len(kept) in one that groups.
	matched, rows int
	// shown are the rows of the input that the rows of the result were made from, in
	// the order of the result: the ones that a LIMIT left of kept.
	shown []int
	// grouped is the filter over the input that tests sides of HAVING, which read
	// what the query groups by, and toGroup the rows of the input that reached them.
	grouped *plan.Filter
	toGroup []int
	// agg is the GROUP BY or the aggregate over all rows, or nil. aggIn are the rows
	// that it read, groupOf has the group of each, and first the row of the input
	// that each group first had (noRow for a group without a row).
	agg     *plan.Aggregate
	aggIn   rows
	groupOf []int
	first   []int
	firstIn []int
	// having is the filter over the groups, or nil. groups are the rows that it
	// read, havingNull those for which it was NULL, havingLeft those that it left
	// out as left has them, and havingKept the number that it kept.
	having     *plan.Filter
	groups     [][]value.Value
	havingNull []int
	havingLeft []int
	havingKept int

	run *run
}

// facts returns them once the query has run. rows is the number of rows of the
// result.
func (r *run) facts(rows int) *facts {
	return &facts{
		query: r.query, in: r.in,
		where: r.where, kept: r.kept, null: r.null, left: r.left, passed: r.passed, order: r.order, distinct: r.distinct,
		matched: r.matched, rows: rows, shown: r.shown,
		grouped: r.grouped, toGroup: r.toGroup,
		agg: r.agg, aggIn: r.aggIn, groupOf: r.groupOf, first: r.first, firstIn: r.firstIn,
		having: r.having, groups: r.groups, havingNull: r.havingNull, havingLeft: r.havingLeft, havingKept: r.havingKept,
		run: r,
	}
}

// notices runs once, when the rows of the result are known.
func notices(f *facts) []diag.Warning {
	var out []diag.Warning
	for _, notice := range [...]func(*facts) []diag.Warning{unnested, dropped, compared, empty, aggregated} {
		out = append(out, notice(f)...)
	}
	return out
}

// eval compiles an expression over the columns of the input, one of the query or
// one that a notice built out of its parts: the condition with a default in the
// place of a column, or a date in the place of a text. The function takes a row
// of in, and an error in one side of an AND or OR counts as in the WHERE
// (condition). A notice drops a row for which it fails: the query itself has run.
//
// Such a calculation does not count for Result.ZoneUsed.
func (f *facts) eval(e plan.Expr) (func(row []value.Value) (value.Value, error), error) {
	quiet := *f.run
	quiet.zone = &value.Zone{Loc: f.run.zone.Loc}
	return compiler{run: &quiet, width: len(f.in.Columns)}.condition(e)
}
