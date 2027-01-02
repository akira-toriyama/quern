package bind

import (
	"slices"

	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// This file takes out of the plan of a query that is the table of another one
// what no query around it reads.
//
// DuckDB 2.0.1 takes a column that nothing reads out of its plan before it runs
// the query (RemoveUnusedColumns in src/optimizer/remove_unused_columns.cpp), so
// a value that does not convert in such a column stops nothing. Whether a column
// is read is in the SQL alone, and is the same for every row. So the plan of
// quern loses the column too (unread), where the sides of an outer WHERE, which
// drop one row and keep another, are asked while the query runs (wanted.go).
//
// The rules are those of DuckDB, as its source has them and as it was measured:
//
//   - An item of a select list that the query around it does not read is not
//     computed (LOGICAL_PROJECTION). It is a NULL in the plan.
//   - What only such an item read is not read either, so the same holds for the
//     query below, and for the one below that: `select id from (select * from
//     (select id, v::int as n from stdin order by id) as a limit 5) as t` never
//     converts v.
//   - An aggregate that nothing reads any more is not computed
//     (LOGICAL_AGGREGATE_AND_GROUP_BY). What a query groups by is computed also
//     where nothing reads it.
//   - SELECT DISTINCT reads every column of its query (LOGICAL_DISTINCT).
//   - A WHERE, a HAVING, an ORDER BY and an unnest read what they read, whatever
//     reads the result.
//   - A query inside an item that nothing reads still runs for each row, but for
//     its own select list (unreadQuery). The expression around it, as the cast of
//     `cast((select …) as int)`, is not computed (measured).
//   - An item that only sides of a WHERE around it read which DuckDB tests below
//     the select list (FilterPushdown, wanted.go) is not computed in the list
//     either. Such a side has the item in the place of the column, and computes
//     it in the rows in which it needs the value: not where `or` or coalesce has
//     a value without it (measured). The item stays in the plan, for the side,
//     and the level says that it is such a one (level.lazy): where the item has
//     a query inside, the query around computes the query alone for each row
//     (join), and no longer the expression around it. Where the query around
//     leaves the list, the list computes the item for each of its rows, and
//     says which items are such ones and what sides read them (plan.Project,
//     Lazy and Readers): the executor asks those sides in a row in which the
//     item fails.
//   - Any other item that a query around reads is computed in the list, in each
//     row that comes to the list, also where the query around reads its value
//     in no row. Of such an item that can fail and has no query inside, the
//     level says so (level.stops), and the query around that takes the list
//     computes it in each of those rows (join).
//   - But DuckDB reads an item only in what is left of the place that reads it
//     once it has taken out each side of an AND or an OR that reads no column
//     and is TRUE or FALSE, with the other side where that side decides
//     (ConjunctionSimplificationRule, before it places anything): `1 = 1 or n
//     > 0` reads no n. Only the executor has the value of such a side (reduce
//     there). So an item that is read only in places with such a side
//     (mayTakeOut) is none that the level says that of: it is computed where a
//     row needs its value, which is right where the side decides, and computes
//     the item in fewer rows than DuckDB where it does not.
//
// The outermost query is read whole: its columns are the result.
//
// In one place DuckDB keeps what nothing reads. It runs a query inside an
// expression as a join with the rows of the query around it, and where nothing
// above that join reads a column of it, it takes nothing out below it
// (LOGICAL_MATERIALIZED_CTE, prune_rhs_outputs): not the select list of that
// query inside, and no column of the query that is the table there. That is so
// for `select count(*) from (select id, (select …) as n from stdin) as t`, and
// not for `select count(id) from …`. quern takes those out there too, and gives
// the result where a value in them stops DuckDB.

// unread takes out of lv, and of the queries below it, what nothing reads. read
// says of each column of the result of lv whether a query around lv reads it,
// and nil that all are read. listed says whether DuckDB then computes the column
// in the select list of lv (level.listed): of a column that is read and that it
// does not compute there, lv keeps that (level.lazy). sure says whether one of
// the places that make it compute the column there reads it whatever a constant
// in that place is (level.listed). unread runs before the plans are joined
// (bindQuery), as want does, and after it: a side of an outer WHERE says what
// it asks in the items of the select lists as the queries wrote them, and it
// reads no item that unread takes away.
func (lv *level) unread(read, listed, sure []bool) {
	list, _ := selectList(lv.root)
	if lv.open || list == nil {
		return
	}
	if read != nil && !hasDistinct(list.Input) {
		lv.sure = sure
		for i, item := range list.Items {
			if i >= len(read) {
				continue
			}
			if read[i] {
				switch {
				case !listed[i]:
					if lv.lazy == nil {
						lv.lazy = make([]bool, len(list.Items))
					}
					lv.lazy[i] = true
				case !hasSubquery(item.Expr) && canFail(item.Expr) && sure[i]:
					if lv.stops == nil {
						lv.stops = make([]bool, len(list.Items))
					}
					lv.stops[i] = true
				}
				continue
			}
			for _, s := range subqueries(item.Expr) {
				list.Also = append(list.Also, unreadQuery(s.(*plan.Subquery)))
			}
			list.Items[i].Expr = null(item.Expr.Pos(), item.Expr.Type())
		}
		if lv.lazy != nil {
			// The list keeps such an item where the query around does not take the
			// list (join), and says of it what the sides that read it are.
			list.Lazy = lv.lazy
			for _, s := range lv.through {
				list.Readers = allOf(list.Readers, inPlace(s, func(c *plan.Column) plan.Expr { return list.Items[c.Index].Expr }))
			}
		}
		unusedCalls(list)
	}
	if lv.table == nil {
		return
	}
	// What is left of lv reads these columns of the query that is its table.
	used := make([]bool, len(lv.b.scan.Cols))
	var see func(e plan.Expr) plan.Expr
	see = func(e plan.Expr) plan.Expr {
		if col, ok := e.(*plan.Column); ok {
			if col.Index < len(used) {
				used[col.Index] = true
			}
			return e
		}
		rebuilt(e, see)
		return e
	}
	overRows(lv.root, see)
	inList, whatever := lv.listed(list)
	lv.table.unread(used, inList, whatever)
}

// listed says of each column of the query that is the table of lv whether DuckDB
// computes it in the select list of that query: lv reads it in a place that
// DuckDB computes above that list. list is the select list of lv.
//
// A side of the WHERE of lv that DuckDB takes through that list (level.through)
// is no such place: the side then computes the item where it needs its value, and
// not in a row where `or` or coalesce has a value without it. Nor is an item of
// lv that only such sides of the queries around read (level.lazy), once they have
// all gone on to the table (level.handed): they read the column in the place of
// the item. One of them that DuckDB leaves above the list of the table
// (level.above) is such a place again.
//
// sure says of each such column whether one of those places reads it whatever
// the value of a constant is: the place has no side of an AND or an OR that
// DuckDB may take out (mayTakeOut), and it is no item of lv that is read only
// in places with such a side itself (level.sure). A place is a side of the AND
// at the top of an expression.
func (lv *level) listed(list *plan.Project) (out, sure []bool) {
	out, sure = make([]bool, len(lv.b.scan.Cols)), make([]bool, len(lv.b.scan.Cols))
	through := make(map[plan.Expr]bool, len(lv.table.through))
	for _, s := range lv.table.through {
		through[s] = true
	}
	// whatever says that of the place that see is looking through.
	whatever := false
	var see func(e plan.Expr) plan.Expr
	see = func(e plan.Expr) plan.Expr {
		if through[e] {
			return e
		}
		switch x := e.(type) {
		case *plan.Column:
			if x.Index < len(out) {
				out[x.Index] = true
				sure[x.Index] = sure[x.Index] || whatever
			}
		case *plan.Not:
			// What DuckDB makes of the NOT reads the same columns, and has the
			// sides that go through the list (sidesOfAnd).
			if x.Split != nil {
				see(x.Split)
				break
			}
			rebuilt(e, see)
		default:
			rebuilt(e, see)
		}
		return e
	}
	places := func(e plan.Expr, read bool) {
		sides := sidesOfAnd(e)
		// A side of that AND itself that is FALSE decides the whole of e. Where e
		// is a condition, no row is left then, and a side of it that DuckDB
		// leaves above the list is a place of its own (above, below).
		read = read && !slices.ContainsFunc(sides, lv.b.mayDecide)
		for _, s := range sides {
			whatever = read && !lv.b.mayTakeOut(s)
			see(s)
		}
	}
	rows := func(e plan.Expr) plan.Expr {
		places(e, true)
		return e
	}
	if !rowsOf(list.Input, rows, false) {
		for i, item := range list.Items {
			if lv.handed && lv.lazy != nil && lv.lazy[i] {
				continue
			}
			places(item.Expr, lv.sure == nil || lv.sure[i])
		}
		for _, x := range list.Also {
			places(x, true)
		}
	}
	for _, s := range lv.table.above {
		places(s, true)
	}
	return out, sure
}

// mayTakeOut reports whether DuckDB may read less of e than its form says: an
// AND or an OR in e has a side that reads no column, and the binder does not
// know that the side stays. DuckDB takes such a side out before it places a
// condition, with the other side where the side decides
// (ConjunctionSimplificationRule, which the executor follows: reduce there), so
// only the executor knows what e reads in the end. A side that is NULL or that
// fails stays, and the binder knows that of a constant under conversions
// (converted, withoutValue).
func (b *binder) mayTakeOut(e plan.Expr) bool {
	found := false
	var see func(x plan.Expr) plan.Expr
	see = func(x plan.Expr) plan.Expr {
		if found {
			return x
		}
		if logic, ok := x.(*plan.Logic); ok && (b.mayDecide(logic.Left) || b.mayDecide(logic.Right)) {
			found = true
			return x
		}
		rebuilt(x, see)
		return x
	}
	see(e)
	return found
}

// mayDecide reports whether side, a side of an AND or an OR, is one that DuckDB
// may take out of it (mayTakeOut): it reads no column, and the binder does not
// know that it is NULL or that it fails.
func (b *binder) mayDecide(side plan.Expr) bool {
	zone := &value.Zone{Loc: b.src.Zone}
	if !foldable(side) || withoutValue(side, zone) {
		return false
	}
	v, known, ok := converted(side, zone)
	return !known || !ok || !v.IsNull()
}

// unreadQuery returns the query inside an expression s as DuckDB 2.0.1 runs it
// where nothing reads its value: with its FROM, its WHERE, what it groups by, its
// HAVING, its DISTINCT and its ORDER BY, and without its select list and the
// aggregates that only the list reads (measured). It still stops where it gives a
// second row. s itself is not changed: an ORDER BY of the query around it can
// read the same query.
func unreadQuery(s *plan.Subquery) *plan.Subquery {
	if s.Exists {
		// EXISTS reads no select list as it is (subquery).
		return s
	}
	out := *s
	out.Root = withoutList(s.Root)
	return &out
}

// withoutList returns a copy of the plan root of a query, whose select list is
// NULL in every item. The copy shares the operators that it does not change.
func withoutList(root plan.Node) plan.Node {
	switch n := root.(type) {
	case *plan.Limit:
		out := *n
		out.Input = withoutList(n.Input)
		return &out
	case *plan.Project:
		out := *n
		out.Items, out.Input = slices.Clone(n.Items), ownCalls(n.Input)
		for i, item := range out.Items {
			out.Items[i].Expr = null(item.Expr.Pos(), item.Expr.Type())
		}
		unusedCalls(&out)
		return &out
	}
	return root
}

// ownCalls returns n with a copy of each operator from n down to the Aggregate
// that unusedCalls changes the calls of, and of those calls. It is n where
// unusedCalls finds no Aggregate.
func ownCalls(n plan.Node) plan.Node {
	switch x := n.(type) {
	case *plan.Aggregate:
		out := *x
		out.Calls = slices.Clone(x.Calls)
		for i, call := range out.Calls {
			out.Calls[i].Args = slices.Clone(call.Args)
		}
		return &out
	case *plan.Limit:
		if below := ownCalls(x.Input); below != x.Input {
			out := *x
			out.Input = below
			return &out
		}
	case *plan.Sort:
		if below := ownCalls(x.Input); below != x.Input {
			out := *x
			out.Input = below
			return &out
		}
	case *plan.Filter:
		if below := ownCalls(x.Input); below != x.Input {
			out := *x
			out.Input = below
			return &out
		}
	}
	return n
}

// unusedCalls takes the arguments from the calls of aggregates that nothing
// above the Aggregate below list reads any more: DuckDB does not compute an
// aggregate that the query around it leaves out. Such a call then gets a NULL
// for each argument, in every row.
func unusedCalls(list *plan.Project) {
	readers := slices.Clone(list.Also)
	for _, item := range list.Items {
		readers = append(readers, item.Expr)
	}
	// What the queries around ask of a group reads no aggregate that the list
	// does not read, and it is here so that this holds whatever they ask.
	asked := func(wanted plan.Expr) {
		if wanted != nil {
			readers = append(readers, wanted)
		}
	}
	asked(list.Wanted)
	asked(list.Readers)
	var agg *plan.Aggregate
	for n := list.Input; agg == nil; {
		switch x := n.(type) {
		case *plan.Aggregate:
			agg = x
		case *plan.Limit:
			n = x.Input
		case *plan.Sort:
			for _, key := range x.Keys {
				readers = append(readers, key.Expr)
			}
			asked(x.Wanted)
			n = x.Input
		case *plan.Filter:
			readers = append(readers, x.Cond)
			asked(x.Wanted)
			n = x.Input
		default:
			return
		}
	}
	used := make([]bool, len(agg.Groups)+len(agg.Calls))
	var see func(e plan.Expr) plan.Expr
	see = func(e plan.Expr) plan.Expr {
		if col, ok := e.(*plan.Column); ok {
			if col.Index < len(used) {
				used[col.Index] = true
			}
			return e
		}
		rebuilt(e, see)
		return e
	}
	for _, e := range readers {
		see(e)
	}
	for i := range agg.Calls {
		if call := &agg.Calls[i]; !used[len(agg.Groups)+i] {
			for j, arg := range call.Args {
				call.Args[j] = null(arg.Pos(), arg.Type())
			}
			call.Filter, call.OrderBy, call.Distinct = nil, nil, false
		}
	}
}
