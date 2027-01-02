// Package exec runs a plan over the rows of the input and returns the rows of
// the result. It also says what a query did without saying so, such as dropping
// a row whose condition was NULL (dropped.go, compared.go, empty.go).
//
// It trusts the plan: names and types were settled by the binder, so nothing
// here looks a name up or converts a type the plan did not ask for. It returns
// values, never text: how a result is printed is not its concern. The time zone
// is an argument, because only the command line knows the environment.
//
// An operator is run over all its rows before the next one starts. An
// expression is first compiled to a function (eval.go), which then runs on each
// row. One that it cannot run yet is refused with unsupported-syntax.
//
// The rows above a plan.Aggregate are its groups (aggregate.go). They come from
// no single row of the input, so an error there names none.
//
// The rows of a plan.Unnest of FROM take the place of the input for the rest of
// the run (unnest.go): the notices count them, and an error names the row of
// the input that such a row came from.
//
// A query whose table is another query (a plan.Scan with From) is a run of its
// own over the rows of that query, which is run first (derived.go). Each of the
// two has its notices, those of the inner one first.
//
// An operator can hold what is asked of its rows (plan.Node, Wanted): by the
// queries around such an inner query, and by the sides of the WHERE and the
// HAVING of its own query that read no column. A row in which it fails, and
// which they drop, is left out, and the run goes on (wanted.go): the row is in
// no result, and in no notice of the operators above.
package exec

import (
	"errors"
	"slices"
	"time"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// Result is what a query gave.
type Result struct {
	// Table has the rows of the result. Its Zone is the zone the query ran in.
	Table value.Table
	// Matched is the number of rows before LIMIT and OFFSET cut the result, and
	// so the number of rows of Table when the query has neither.
	Matched int
	// Limit is the LIMIT and OFFSET of the query, or nil when it has neither.
	Limit *plan.Limit
	// ZoneUsed says that a time was read or converted in the time zone, so the
	// result can be another one in another zone. It does not cover how a
	// TIMESTAMPTZ of the result is printed.
	ZoneUsed bool
	Warnings []diag.Warning
}

// Execute runs q over the rows of in, whose columns are the ones q's Scan was
// bound to. zone is the time zone of the query, and nil is UTC. Without an ORDER
// BY the result keeps the order of the input, and so do the rows that an ORDER
// BY finds equal. The input rows are not changed.
//
// The error is a *diag.Error with the span of the expression that failed. One
// that a value of the input caused has the number of its row in the message,
// counted from 1 in the input.
func Execute(q *plan.Query, in value.Table, zone *time.Location) (*Result, error) {
	res, r, err := execute(q, in, zone)
	if err != nil {
		return nil, err
	}
	res.Warnings = append(r.inner, notices(r.facts(len(res.Table.Rows)))...)
	return res, nil
}

// execute is Execute without the notices.
func execute(q *plan.Query, in value.Table, zone *time.Location) (*Result, *run, error) {
	r := &run{query: q, in: in, source: in, of: "the input", zone: &value.Zone{Loc: zone}, matched: -1}
	out, err := r.node(q.Root)
	if err != nil {
		return nil, nil, err
	}
	if r.matched < 0 {
		r.matched = len(out.vals)
	}
	r.shown = make([]int, len(out.vals))
	for i := range r.shown {
		r.shown[i] = out.input(i)
	}
	return &Result{
		Table:    value.Table{Columns: q.Root.Columns(), Rows: out.vals, Zone: zone},
		Matched:  r.matched,
		Limit:    r.limited,
		ZoneUsed: r.zone.Used,
	}, r, nil
}

// rows are the rows between two operators. from[i] is the row of the input that
// vals[i] was made from, and a nil from means that row i was made from row i.
// The input is run.in here: the rows of the tables of FROM.
type rows struct {
	vals [][]value.Value
	from []int
}

func (r rows) input(i int) int {
	if r.from == nil {
		return i
	}
	return r.from[i]
}

// pick returns the rows with the given positions, in their order.
func (r rows) pick(positions []int) rows {
	out := rows{vals: make([][]value.Value, len(positions)), from: make([]int, len(positions))}
	for i, at := range positions {
		out.vals[i], out.from[i] = r.vals[at], r.input(at)
	}
	return out
}

// run is one execution of a query. What it keeps besides the zone is for the
// notices; see facts.
type run struct {
	query *plan.Query
	// in are the rows that the tables of FROM give, which the rest of the query
	// and the notices read as the input: source, what Execute got, or the rows
	// that an UNNEST of FROM made of it (unnest). base then has the row of source
	// that each row of in came from, and is nil otherwise.
	in     value.Table
	source value.Table
	base   []int
	// blocks has the place of each row of in among the rows that DuckDB passes
	// on in blocks of vectorSize (aggregate.go), where a query in FROM made in:
	// the place of the row of that query among the rows of its own FROM. It is
	// nil where the place of a row in in is its place (place).
	blocks []int
	// of is what a message calls the rows that base counts in: "the input", or
	// the name of a query in FROM whose rows came from no single row of the input,
	// as the groups of a GROUP BY do. base is then nil, and a row has its number
	// among the rows of that query.
	of string
	// inner are the notices of the query that is the table of this one, and of
	// those inside it.
	inner []diag.Warning
	// listAbove says that the query above this one computes its select list
	// (plan.Scan.Whole), so the notices about the items are those of that query.
	listAbove bool
	// names are the plan.Scan.Names of the query in FROM whose select list this
	// query computes, and those of the queries in FROM below it, whose
	// expressions that list can hold (run.derived). A notice speaks of such an
	// expression by its name (compiler.pos).
	names map[plan.Expr]diag.Span
	// depth says, for an expression of names, how many queries in FROM are between
	// the one whose select list this query computes and the one that wrote it: 0,
	// which the map leaves out, for that query itself.
	depth map[plan.Expr]int
	// inside says that the run is a query inside an expression of another run
	// (subquery.go), whose row an error names: its own rows are not named.
	inside bool
	zone   *value.Zone
	// matched is the number of rows before the outermost LIMIT, or -1.
	matched int
	limited *plan.Limit
	where   *plan.Filter
	kept    []int
	null    []int
	passed  int
	// left are the rows that the WHERE left out, and havingLeft the groups that
	// the filter over the groups did: the condition failed for them, and they are
	// not wanted (unwanted).
	left       []int
	havingLeft []int
	order      *plan.Sort
	// distinct are the rows of the input that a plan.DistinctRows kept, in their
	// order, or nil.
	distinct []int
	shown    []int
	// grouped is the filter over the scan that tests sides of HAVING
	// (plan.Filter.Grouped, or Cond where Having is set), and toGroup the rows of
	// the input that reached those sides: the ones for which the WHERE was true.
	grouped *plan.Filter
	toGroup []int
	// agg is the plan.Aggregate, with the rows that it read and the group of each.
	// first is the row of the input that each group first had, or noRow, and
	// firstIn the same row among those that it read.
	agg     *plan.Aggregate
	aggIn   rows
	groupOf []int
	first   []int
	firstIn []int
	// having is the filter over the groups, the groups that it read, those for
	// which it was NULL, and how many it kept.
	having     *plan.Filter
	groups     [][]value.Value
	havingNull []int
	havingKept int
	// ofQuery are the errors of constants, which are not about a row.
	ofQuery []error
	// within is the last error that came up inside a query inside an expression
	// of this run, while it was computed for a row (subquery.go).
	within error
	// failedInRow says that the error of the run came up while a row was computed
	// (inRow), and not while the query was prepared.
	failedInRow bool
	// folds are the values that compiler.fold has computed.
	folds map[plan.Expr]folded
	// unnested are the rows that each plan.Unnest left out, in the order in which
	// the nodes ran: the UNNESTs of FROM in their order, and then the calls of the
	// select list. overFrom is the filter over the tables of FROM, or nil.
	unnested []leftOut
	overFrom *plan.Filter
}

func (r *run) node(n plan.Node) (rows, error) {
	switch n := n.(type) {
	case *plan.Scan:
		if n.From != nil {
			return r.derived(n)
		}
		return rows{vals: r.in.Rows}, nil
	case *plan.Unnest:
		return r.unnest(n)
	case *plan.Filter:
		return r.filter(n)
	case *plan.Aggregate:
		return r.aggregate(n)
	case *plan.Project:
		return r.project(n)
	case *plan.DistinctRows:
		return r.distinctRows(n)
	case *plan.Sort:
		return r.sort(n)
	case *plan.Limit:
		return r.limit(n)
	default:
		return rows{}, diag.Errorf(diag.Internal, "the plan holds an operator this build does not know: %T", n)
	}
}

// filter keeps the rows for which the condition is true. It never stops early:
// the number of rows before a LIMIT is part of the result.
//
// The sides of HAVING that are tested before the rows are grouped
// (plan.Filter.Grouped) are one more side of an AND with the WHERE, as in DuckDB.
// The notices are still about the WHERE alone: the rows that a NULL dropped are
// those for which the WHERE itself is NULL, and the rows that passed those for
// which it is true.
func (r *run) filter(n *plan.Filter) (rows, error) {
	in, err := r.node(n.Input)
	if err != nil {
		return rows{}, err
	}
	c := r.compiler(n.Input)
	_, c.ordered = n.Input.(*plan.Aggregate)
	where, err := c.condition(n.Cond)
	if err != nil {
		return rows{}, err
	}
	also, err := c.compileAll(n.Also...)
	if err != nil {
		return rows{}, err
	}
	cond := where
	if n.Grouped != nil {
		grouped, err := c.condition(n.Grouped)
		if err != nil {
			return rows{}, err
		}
		cond = eitherFalse(where, grouped)
	}
	var kept, null, toGroup, left []int
	passed := 0
	unwanted := r.unwanted(n.Wanted, n.Input).of(n)
rows:
	for i, row := range in.vals {
		v, err := cond(row)
		if err != nil {
			if unwanted.drops(err, row) {
				left = append(left, i)
				continue
			}
			return rows{}, r.inRow(err, in.input(i))
		}
		if !v.IsNull() && v.Bool() {
			for _, eval := range also {
				if _, err := eval(row); err != nil {
					if unwanted.drops(err, row) {
						left = append(left, i)
						continue rows
					}
					return rows{}, r.inRow(err, in.input(i))
				}
			}
			kept = append(kept, i)
			toGroup = append(toGroup, i)
			passed++
			continue
		}
		if n.Grouped != nil {
			if v, err = where(row); err != nil {
				continue // the other side dropped the row before this one failed
			}
		}
		switch {
		case v.IsNull():
			null = append(null, i)
		case v.Bool():
			toGroup = append(toGroup, i)
			passed++
		}
	}
	out := in.pick(kept)
	overScan := isFrom(n.Input)
	if overScan {
		r.overFrom = n
	}
	switch {
	case overScan && n.Having:
		r.grouped, r.toGroup = n, except(len(in.vals), left)
	case overScan:
		r.where, r.kept, r.null, r.left, r.passed = n, out.from, null, left, passed
		if n.Grouped != nil {
			r.grouped, r.toGroup = n, toGroup
		}
	default:
		if _, ok := n.Input.(*plan.Aggregate); ok {
			r.having, r.groups, r.havingNull, r.havingLeft, r.havingKept = n, in.vals, null, left, len(kept)
		}
	}
	return out, nil
}

func (r *run) project(n *plan.Project) (rows, error) {
	in, err := r.node(n.Input)
	if err != nil {
		return rows{}, err
	}
	c := r.compiler(n.Input)
	items := make([]evaluator, len(n.Items))
	for i, item := range n.Items {
		if items[i], err = c.compile(item.Expr); err != nil {
			return rows{}, err
		}
	}
	also, err := c.compileAll(n.Also...)
	if err != nil {
		return rows{}, err
	}
	out := rows{vals: make([][]value.Value, len(in.vals)), from: in.from}
	cells := make([]value.Value, len(in.vals)*len(items))
	unwanted := r.unwanted(n.Wanted, n.Input)
	lazy := &lazily{unwanted: unwanted, c: c, list: n}
	var left []int
	// compute fills in the row of the result for row, and computes what nothing
	// reads of it (plan.Project.Also). It reports whether the row is one to leave
	// out instead: something failed in it, and the row is not wanted.
	compute := func(row, into []value.Value) (leave bool, err error) {
		for j, item := range items {
			v, err := item(row)
			if err != nil {
				switch lazy.fate(j, err, row) {
				case errorCounts:
					return false, err
				case rowLeftOut:
					return true, nil
				}
				v = value.Null
			}
			into[j] = v
		}
		for _, eval := range also {
			if _, err := eval(row); err != nil {
				return unwanted.drops(err, row), err
			}
		}
		return false, nil
	}
	for i, row := range in.vals {
		out.vals[i], cells = cells[:len(items):len(items)], cells[len(items):]
		switch leave, err := compute(row, out.vals[i]); {
		case leave:
			left = append(left, i)
		case err != nil:
			return rows{}, r.inRow(err, in.input(i))
		}
	}
	if left != nil {
		out = out.pick(except(len(in.vals), left))
	}
	return out, nil
}

// distinctRows keeps the first row of each set of rows with the same values. The
// rows that the result shows are those rows, so their values are as the first
// one wrote them (D-006 in docs/duckdb-differences.md), and a key of ORDER BY
// has its value there.
func (r *run) distinctRows(n *plan.DistinctRows) (rows, error) {
	in, err := r.node(n.Input)
	if err != nil {
		return rows{}, err
	}
	c := r.compiler(n.Input)
	values := make([]evaluator, len(n.Values))
	for i, x := range n.Values {
		if values[i], err = c.compile(x); err != nil {
			return rows{}, err
		}
	}
	computed := make([]evaluator, len(n.Computed))
	for i, x := range n.Computed {
		if computed[i], err = c.compile(x); err != nil {
			return rows{}, err
		}
	}
	seen := map[string]bool{}
	var kept []int
	var key []byte
	unwanted := r.unwanted(n.Wanted, n.Input)
	compute := func(row []value.Value) error {
		key = key[:0]
		for _, eval := range values {
			v, err := eval(row)
			if err != nil {
				return err
			}
			key = v.AppendKey(key)
		}
		for _, eval := range computed {
			if _, err := eval(row); err != nil {
				return err
			}
		}
		return nil
	}
	for i, row := range in.vals {
		if err := compute(row); err != nil {
			if unwanted.drops(err, row) {
				continue
			}
			return rows{}, r.inRow(err, in.input(i))
		}
		if !seen[string(key)] {
			seen[string(key)] = true
			kept = append(kept, i)
		}
	}
	out := in.pick(kept)
	r.distinct = out.from
	return out, nil
}

func (r *run) sort(n *plan.Sort) (rows, error) {
	in, err := r.node(n.Input)
	if err != nil {
		return rows{}, err
	}
	c := r.compiler(n.Input)
	keys := make([]evaluator, len(n.Keys))
	for i, key := range n.Keys {
		if keys[i], err = c.compile(key.Expr); err != nil {
			return rows{}, err
		}
	}
	// Each key is computed once per row, and not once per comparison.
	cells := make([]value.Value, len(in.vals)*len(keys))
	unwanted := r.unwanted(n.Wanted, n.Input)
	var left []int
	for i, row := range in.vals {
		for j, key := range keys {
			if cells[i*len(keys)+j], err = key(row); err != nil {
				if unwanted.drops(err, row) {
					left = append(left, i)
					break
				}
				return rows{}, r.inRow(err, in.input(i))
			}
		}
	}
	order := except(len(in.vals), left)
	slices.SortStableFunc(order, func(a, b int) int {
		for j, key := range n.Keys {
			if c := value.Order(cells[a*len(keys)+j], cells[b*len(keys)+j], key.Desc, key.NullsFirst); c != 0 {
				return c
			}
		}
		return 0
	})
	r.order = n
	return in.pick(order), nil
}

// limit cuts the rows. Below a LIMIT of 0 DuckDB runs nothing
// (FilterPushdown::PushdownLimit makes it an empty result), so no row can fail
// there. quern runs the rows to count them, and leaves out the count if they fail.
func (r *run) limit(n *plan.Limit) (rows, error) {
	in, err := r.node(n.Input)
	if err != nil && r.failedInRow && n.HasCount && n.Count == 0 {
		r.limited = n
		return rows{}, nil
	}
	if err != nil {
		return rows{}, err
	}
	r.matched, r.limited = len(in.vals), n
	start := int(min(n.Offset, int64(len(in.vals))))
	end := len(in.vals)
	if n.HasCount {
		end = start + int(min(n.Count, int64(end-start)))
	}
	out := rows{vals: in.vals[start:end:end]}
	if in.from != nil {
		out.from = in.from[start:end:end]
	} else {
		for i := start; i < end; i++ {
			out.from = append(out.from, i)
		}
	}
	return out, nil
}

// inRow adds the number of the row that a value failed in to an error of
// evaluating an expression. at counts from 0 in r.in, and the message from 1 in
// the input (rowName). Above a
// plan.Aggregate it is noRow, and the message names none: the value is that of a
// group.
func (r *run) inRow(err error, at int) error {
	de, ok := errors.AsType[*diag.Error](err)
	if !ok {
		if at == noRow {
			return diag.Errorf(diag.Internal, "%v", err)
		}
		return diag.Errorf(diag.Internal, "%s: %v", r.rowName(at), err)
	}
	r.failedInRow = de.Kind != diag.Internal
	if de.Kind == diag.SQLSyntax || slices.Contains(r.ofQuery, err) {
		// The query is wrong, and not the row: a pattern of LIKE, or a constant
		// that does not convert.
		return de
	}
	if at == noRow || r.inside {
		return de
	}
	located := *de
	located.Message = r.rowName(at) + ": " + de.Message
	return &located
}
