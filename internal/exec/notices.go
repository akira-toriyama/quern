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
	// input, and null the ones for which it was NULL. It was false for the rest.
	kept, null []int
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

	run *run
}

// facts returns them once the query has run. rows is the number of rows of the
// result.
func (r *run) facts(rows int) *facts {
	return &facts{
		query: r.query, in: r.in,
		where: r.where, kept: r.kept, null: r.null, passed: r.passed, order: r.order, distinct: r.distinct,
		matched: r.matched, rows: rows, shown: r.shown,
		run: r,
	}
}

// notices runs once, when the rows of the result are known.
func notices(f *facts) []diag.Warning {
	var out []diag.Warning
	for _, notice := range [...]func(*facts) []diag.Warning{dropped, compared, empty} {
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
