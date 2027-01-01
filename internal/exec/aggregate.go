package exec

import (
	"slices"

	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// noRow is the row of the input that a row above a plan.Aggregate was made
// from: none, because it has the values of a group.
const noRow = -1

// aggregate groups the rows of its input and computes the aggregates for each
// group. The groups are in the order in which the input has their first rows
// (D-007 in docs/duckdb-differences.md), and the values that they are grouped by
// are those of that first row, as it wrote them (D-006).
//
// What is in an aggregate is computed for every row of every group, also for a
// row that its FILTER leaves out, as in DuckDB: a value that does not convert
// stops the query wherever it is.
//
// Where a group is not wanted (plan.Aggregate, Wanted), what fails in a row of
// it stops nothing: a row whose keys fail is left out, and so is all of a group
// in which an aggregate fails. A group is unwanted if both the row that failed
// and its first row say so.
func (r *run) aggregate(n *plan.Aggregate) (rows, error) {
	in, err := r.node(n.Input)
	if err != nil {
		return rows{}, err
	}
	c := r.compiler(n.Input)
	keys := make([]evaluator, len(n.Groups))
	for i, group := range n.Groups {
		if keys[i], err = c.compile(group); err != nil {
			return rows{}, err
		}
	}
	// DuckDB gives an aggregate the rows of a block of its input at once without
	// GROUP BY, and where the keys are constants that it does not hash perfectly.
	atOnce := len(keys) == 0 || c.constantKeys(n, keys, in.vals)
	calls := make([]*aggCall, len(n.Calls))
	for i := range n.Calls {
		if calls[i], err = c.aggCall(&n.Calls[i]); err != nil {
			return rows{}, err
		}
		calls[i].repeat = atOnce && calls[i].repeats(n.Input, len(keys) > 0)
	}
	type group struct {
		key    []value.Value
		states []aggState
		index  int
		// left says that the group is not wanted.
		left bool
	}
	var groups []*group
	groupOf := make([]int, len(in.vals))
	var first, firstIn []int
	add := func(key []value.Value, i int) *group {
		at := noRow
		if i != noRow {
			at = in.input(i)
		}
		first, firstIn = append(first, at), append(firstIn, i)
		g := &group{key: key, states: make([]aggState, len(calls)), index: len(groups)}
		for i, call := range calls {
			g.states[i].acc = call.plan.Impl.Aggregate()
		}
		groups = append(groups, g)
		return g
	}
	if len(keys) == 0 {
		i := noRow
		if len(in.vals) > 0 {
			i = 0
		}
		add(nil, i) // all rows are one group, which is there without a row too
	}
	index := map[string]*group{}
	var text []byte
	unwanted := r.unwanted(n.Wanted, n.Input)
	// drops reports whether g is not wanted, in whose row i something failed
	// with err.
	drops := func(g *group, err error, i int) bool {
		at := firstIn[g.index]
		return at != noRow && unwanted.drops(err, in.vals[at]) && (i == at || i == noRow || unwanted.drops(err, in.vals[i]))
	}
	left := false
rows:
	for i, row := range in.vals {
		var g *group
		if len(keys) == 0 {
			g = groups[0]
		} else {
			key := make([]value.Value, len(keys))
			text = text[:0]
			for j, eval := range keys {
				if key[j], err = eval(row); err != nil {
					if unwanted.drops(err, row) {
						groupOf[i], left = noRow, true
						continue rows
					}
					return rows{}, r.inRow(err, in.input(i))
				}
				text = key[j].AppendKey(text)
			}
			if g = index[string(text)]; g == nil {
				g = add(key, i)
				index[string(text)] = g
			}
		}
		groupOf[i] = g.index
		if g.left {
			continue
		}
		block := r.place(in.input(i)) / vectorSize
		for j, call := range calls {
			if err := call.step(&g.states[j], row, block); err != nil {
				if !drops(g, err, i) {
					return rows{}, r.inRow(err, in.input(i))
				}
				g.left, left = true, true
				break
			}
		}
	}
	out := rows{vals: make([][]value.Value, 0, len(groups)), from: make([]int, 0, len(groups))}
groups:
	for _, g := range groups {
		if g.left {
			continue
		}
		vals := slices.Grow(g.key, len(calls))
		for j, call := range calls {
			v, err := call.result(&g.states[j])
			if err != nil {
				if drops(g, err, noRow) {
					g.left, left = true, true
					continue groups
				}
				return rows{}, r.inRow(err, noRow)
			}
			vals = append(vals, v)
		}
		out.vals, out.from = append(out.vals, vals), append(out.from, noRow)
	}
	if left {
		// The rows and the groups that are left out are as if the input did not
		// have them, also for the notices.
		at := make([]int, len(groups))
		var keptFirst, keptFirstIn []int
		for i, g := range groups {
			at[i] = noRow
			if !g.left {
				at[i] = len(keptFirst)
				keptFirst, keptFirstIn = append(keptFirst, first[i]), append(keptFirstIn, firstIn[i])
			}
		}
		var kept, keptGroupOf []int
		rowAt := make([]int, len(in.vals))
		for i, g := range groupOf {
			if g != noRow && at[g] != noRow {
				rowAt[i] = len(kept)
				kept, keptGroupOf = append(kept, i), append(keptGroupOf, at[g])
			}
		}
		for i, row := range keptFirstIn {
			if row != noRow {
				keptFirstIn[i] = rowAt[row]
			}
		}
		if r.grouped != nil {
			// The rows of FROM of which no row came to a group any more.
			gone, came := map[int]bool{}, map[int]bool{}
			for i, g := range groupOf {
				gone[in.input(i)], came[in.input(i)] = g == noRow, came[in.input(i)] || g != noRow
			}
			r.toGroup = slices.DeleteFunc(slices.Clone(r.toGroup), func(at int) bool { return gone[at] && !came[at] })
		}
		in, groupOf, first, firstIn = in.pick(kept), keptGroupOf, keptFirst, keptFirstIn
	}
	// The notices read these only once every row has its group. A row that fails
	// stops the run before that, and below a LIMIT of 0 the run goes on (limit):
	// the rows that it had not reached had no group, and a key that failed in the
	// first row left no group at all.
	r.agg, r.aggIn, r.groupOf, r.first, r.firstIn = n, in, groupOf, first, firstIn
	return out, nil
}

// vectorSize is the number of rows that DuckDB reads and passes on together, its
// STANDARD_VECTOR_SIZE. A filter keeps fewer of them, and passes on the rest
// together. Where it keeps 64 or fewer, DuckDB holds them back and passes them
// on with those of the next blocks, up to vectorSize rows (CachingPhysicalOperator
// in src/execution/physical_operator.cpp of DuckDB 2.0.1), which quern does not
// follow: of 9,000 rows, a WHERE that keeps 66, 63, 63, 63 and 24 rows of the
// five blocks passes them on to DuckDB's sum in two blocks, of 66 and 213
// (measured). DuckDB holds none back where the filter passes on a column of a
// type that CanCacheType refuses, such as a LIST: with count(tags) in the
// select list, quern gives DuckDB's sum (measured).
const vectorSize = 2048

// aggCall is a call of an aggregate, compiled.
type aggCall struct {
	plan   *plan.AggCall
	args   []evaluator
	filter evaluator
	order  []evaluator
	// repeat says that the call gives its accumulator, a fn.Repeater, the rows of
	// each block of vectorSize rows of the input at once (aggregate).
	repeat bool
}

// aggState is what a call keeps for one group.
type aggState struct {
	acc fn.Accumulator
	// seen are the arguments that a DISTINCT call has taken.
	seen map[string]bool
	// held are the rows of a call with an ORDER BY, which takes them once they
	// are sorted.
	held []heldRow
	// pending is the number of rows of the block that a call with repeat has
	// counted and not given to acc, block is that block, and args are the
	// arguments of those rows.
	pending int64
	block   int
	args    []value.Value
}

type heldRow struct{ args, keys []value.Value }

func (c compiler) aggCall(call *plan.AggCall) (*aggCall, error) {
	out := &aggCall{plan: call, args: make([]evaluator, len(call.Args)), order: make([]evaluator, len(call.OrderBy))}
	var err error
	for i, arg := range call.Args {
		if out.args[i], err = c.compile(arg); err != nil {
			return nil, err
		}
	}
	for i, key := range call.OrderBy {
		if out.order[i], err = c.compile(key.Expr); err != nil {
			return nil, err
		}
	}
	if call.Filter != nil {
		// Every side of an AND and of an OR is computed here, as where a value
		// is wanted: DuckDB computes the condition for all rows at once.
		if out.filter, err = c.compile(call.Filter); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// repeats reports that DuckDB takes the rows of the call that a block of its
// input holds at once, where it has no GROUP BY or its keys are constants that
// it does not hash perfectly (constantKeys), which grouped says: the call has no
// DISTINCT and no ORDER BY, and DuckDB has its arguments as constants
// (constantIn). sum then adds a DOUBLE times the number of the rows that FILTER
// keeps in the block (ExecuteUnaryClusteredConstantOpt in
// src/include/duckdb/common/vector_operations/aggregate_executor.hpp of DuckDB
// 2.0.1). So does avg, which DuckDB computes as sum / count, but not with FILTER
// (AvgRewriteRule in src/optimizer/aggregate_function_rewriter.cpp): avg itself
// adds the value once for each row that FILTER keeps. Over constant keys, the
// hash table takes the rows that FILTER keeps one at a time
// (RowOperations::UpdateFilteredStates), and so does a sum with FILTER (measured
// with DuckDB 2.0.1). Without FILTER, avg adds the value times the number of
// rows there too (the ConstantOperation of NumericAverageOperation in
// extension/core_functions/aggregate/algebraic/avg.cpp).
//
// Over other keys, DuckDB adds the rows of a group one at a time in a block of
// fewer than 128 rows. In a larger one, it may take a run of the rows of one
// group at once, as its hash table decides (ClusteredAggrState::TryBuild in
// src/common/clustered_aggregate.cpp), which quern does not follow.
func (a *aggCall) repeats(in plan.Node, grouped bool) bool {
	switch {
	case a.plan.Distinct || len(a.plan.OrderBy) > 0:
		return false
	case a.plan.Filter != nil && (grouped || a.plan.Func.Name == "avg"):
		return false
	case slices.ContainsFunc(a.plan.Args, func(e plan.Expr) bool { return !constantIn(e, in) }):
		return false
	}
	_, ok := a.plan.Impl.Aggregate().(fn.Repeater)
	return ok
}

// constantKeys reports that DuckDB finds the group of all rows of a block of the
// input of n at once, as if n had no GROUP BY: every key of n is a constant
// (constantIn), also where a side of an AND or an OR decides it (reduce), and
// DuckDB does not keep the keys in a perfect hash table (perfectlyHashed). Its
// hash table then takes the block as one group (TryAddConstantGroups in
// src/execution/aggregate_hashtable.cpp of DuckDB 2.0.1). rows are the rows of
// the input, whose first gives the values of the keys: a key that fails there
// stops the query or leaves the row out before any aggregate takes a row.
//
// Where the query has two aggregates or more that DuckDB updates in runs, it
// takes a block of 128 rows or more in two halves, each at once (ClusteredAggr
// in src/common/clustered_aggregate.cpp), and after a smaller block it skips
// that for a while (ClusteredAggrState::TryBuild), which quern does not follow
// (D-050 in docs/duckdb-differences.md): of 129 rows, it adds 0.3 as 0.3 * 64 +
// 0.3 * 65 beside count(*), and as 0.3 * 129 alone (measured). Most aggregates
// are updated in runs, but not the avg of whole numbers, string_agg, median,
// arg_max, bool_or, a call with DISTINCT or FILTER, nor a second call that is
// written as the first (CountAggregatesClustered in
// src/execution/base_aggregate_hashtable.cpp; measured beside a sum).
func (c compiler) constantKeys(n *plan.Aggregate, keys []evaluator, rows [][]value.Value) bool {
	if len(rows) == 0 {
		return false
	}
	vals := make([]value.Value, len(keys))
	for i, key := range n.Groups {
		if !constantIn(c.reduce(key), n.Input) {
			return false
		}
		var err error
		if vals[i], err = keys[i](rows[0]); err != nil {
			return false
		}
	}
	return !perfectlyHashed(n.Groups, vals)
}

// perfectlyHashed reports that DuckDB keeps the groups of keys, constants whose
// values are vals, in a perfect hash table, which takes the rows one at a time
// (CanUsePerfectHashAggregate in src/execution/physical_plan/plan_aggregate.cpp
// of DuckDB 2.0.1): there are at most six keys, none is NULL, and each is a whole
// number, a DECIMAL of at most 18 digits, a date, a time, a timestamp, or a text
// of one byte. DuckDB needs two bits for a constant and takes at most 12
// (perfect_ht_threshold), and it knows the range of a text only where it makes
// the text a whole number of one byte (GetStringCompress in
// src/optimizer/compressed_materialization.cpp). It adds the rows at once over
// the others, such as NULL, BOOLEAN, DOUBLE, UUID, a DECIMAL of 19 digits, a text
// of no byte or of two, and seven whole numbers (measured). The binder has made
// keys that are written the same one key, as DuckDB does (same). Beside another
// aggregate, it takes the two halves of constantKeys there too (measured).
func perfectlyHashed(keys []plan.Expr, vals []value.Value) bool {
	if len(keys) > 6 {
		return false
	}
	for i, key := range keys {
		if vals[i].IsNull() {
			return false
		}
		switch t := key.Type(); t.Kind {
		case value.KindInteger, value.KindBigInt, value.KindHugeInt, value.KindUHugeInt,
			value.KindDate, value.KindTime, value.KindTimestamp, value.KindTimestampTZ:
		case value.KindDecimal:
			if t.Width > 18 {
				return false
			}
		case value.KindVarchar, value.KindJSON:
			if len(vals[i].Str()) != 1 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// constantIn reports that DuckDB has e as a constant over the rows of in: e
// reads no column (foldable), or only columns that are constants there
// (constantColumns).
func constantIn(e plan.Expr, in plan.Node) bool {
	var cols []bool
	read := false
	return readsOnly(e, func(c *plan.Column) bool {
		if !read {
			cols, read = constantColumns(in), true
		}
		return c.Index < len(cols) && cols[c.Index]
	})
}

// constantColumns reports for each column of the rows of n whether DuckDB has
// it as a constant: a column of the select list of a query in FROM or of WITH
// that is a constant over the rows below that list, in a query without DISTINCT
// and ORDER BY. DuckDB computes the list above the rest of the query but those
// two and LIMIT, and LIMIT, OFFSET and the WHERE of the outer query pass the
// constant on, while DISTINCT and ORDER BY make a value for each row of it
// (measured with DuckDB 2.0.1, with one thread for DISTINCT: with more, its
// answer over DISTINCT changed from one run to the next). A column of the input,
// of the groups or of an unnest of FROM is none, and nil is none at all. Past an
// unnest of FROM of the outer query, DuckDB still has such a column as a constant
// where no WHERE reads the element and the join is not LEFT, which this does not
// follow.
func constantColumns(n plan.Node) []bool {
	switch n := n.(type) {
	case *plan.Scan:
		if n.From == nil {
			return nil
		}
		return constantColumns(n.From)
	case *plan.Filter:
		return constantColumns(n.Input)
	case *plan.Limit:
		return constantColumns(n.Input)
	case *plan.Project:
		below := n.Input
		if limit, ok := below.(*plan.Limit); ok {
			below = limit.Input
		}
		switch below.(type) {
		case *plan.Sort, *plan.DistinctRows:
			return nil
		}
		out := make([]bool, len(n.Items))
		for i, item := range n.Items {
			out[i] = constantIn(item.Expr, n.Input)
		}
		return out
	}
	return nil
}

// step gives a row of the group to the call. block is the block of vectorSize
// rows of the input that the row is in.
func (a *aggCall) step(s *aggState, row []value.Value, block int) error {
	counts := true
	if a.filter != nil {
		v, err := a.filter(row)
		if err != nil {
			return err
		}
		counts = !v.IsNull() && v.Bool()
	}
	args := make([]value.Value, len(a.args))
	for i, arg := range a.args {
		var err error
		if args[i], err = arg(row); err != nil {
			return err
		}
	}
	var keys []value.Value
	for _, key := range a.order {
		v, err := key(row)
		if err != nil {
			return err
		}
		keys = append(keys, v)
	}
	if !counts {
		return nil
	}
	if a.plan.Distinct {
		var text []byte
		for _, arg := range args {
			text = arg.AppendKey(text)
		}
		if s.seen[string(text)] {
			return nil
		}
		if s.seen == nil {
			s.seen = map[string]bool{}
		}
		s.seen[string(text)] = true
	}
	if len(a.order) > 0 {
		s.held = append(s.held, heldRow{args: args, keys: keys})
		return nil
	}
	if a.repeat {
		if s.block != block {
			a.flush(s)
		}
		s.pending, s.block, s.args = s.pending+1, block, args
		return nil
	}
	return a.located(s.acc.Step(args))
}

// flush gives the rows that a call with repeat has counted to its accumulator.
func (a *aggCall) flush(s *aggState) {
	if s.pending > 0 {
		s.acc.(fn.Repeater).Repeat(s.args, s.pending)
		s.pending = 0
	}
}

// result returns what the call is for the group.
func (a *aggCall) result(s *aggState) (value.Value, error) {
	a.flush(s)
	if len(a.order) > 0 {
		slices.SortStableFunc(s.held, func(x, y heldRow) int {
			for i, key := range a.plan.OrderBy {
				if c := value.Order(x.keys[i], y.keys[i], key.Desc, key.NullsFirst); c != 0 {
					return c
				}
			}
			return 0
		})
		for _, row := range s.held {
			if err := s.acc.Step(row.args); err != nil {
				return value.Null, a.located(err)
			}
		}
	}
	v, err := s.acc.Result()
	return v, a.located(err)
}

func (a *aggCall) located(err error) error {
	if err == nil {
		return nil
	}
	return located(err, a.plan.Span)
}
