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
	calls := make([]*aggCall, len(n.Calls))
	for i := range n.Calls {
		if calls[i], err = c.aggCall(&n.Calls[i]); err != nil {
			return rows{}, err
		}
	}
	type group struct {
		key    []value.Value
		states []aggState
		index  int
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
	for i, row := range in.vals {
		var g *group
		if len(keys) == 0 {
			g = groups[0]
		} else {
			key := make([]value.Value, len(keys))
			text = text[:0]
			for j, eval := range keys {
				if key[j], err = eval(row); err != nil {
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
		for j, call := range calls {
			if err := call.step(&g.states[j], row); err != nil {
				return rows{}, r.inRow(err, in.input(i))
			}
		}
	}
	out := rows{vals: make([][]value.Value, len(groups)), from: make([]int, len(groups))}
	for i, g := range groups {
		vals := slices.Grow(g.key, len(calls))
		for j, call := range calls {
			v, err := call.result(&g.states[j])
			if err != nil {
				return rows{}, r.inRow(err, noRow)
			}
			vals = append(vals, v)
		}
		out.vals[i], out.from[i] = vals, noRow
	}
	// The notices read these only once every row has its group. A row that fails
	// stops the run before that, and below a LIMIT of 0 the run goes on (limit):
	// the rows that it had not reached had no group, and a key that failed in the
	// first row left no group at all.
	r.agg, r.aggIn, r.groupOf, r.first, r.firstIn = n, in, groupOf, first, firstIn
	return out, nil
}

// aggCall is a call of an aggregate, compiled.
type aggCall struct {
	plan   *plan.AggCall
	args   []evaluator
	filter evaluator
	order  []evaluator
}

// aggState is what a call keeps for one group.
type aggState struct {
	acc fn.Accumulator
	// seen are the arguments that a DISTINCT call has taken.
	seen map[string]bool
	// held are the rows of a call with an ORDER BY, which takes them once they
	// are sorted.
	held []heldRow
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

// step gives a row of the group to the call.
func (a *aggCall) step(s *aggState, row []value.Value) error {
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
	return a.located(s.acc.Step(args))
}

// result returns what the call is for the group.
func (a *aggCall) result(s *aggState) (value.Value, error) {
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
