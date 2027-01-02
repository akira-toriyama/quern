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
//   - But an aggregate with DISTINCT is computed in two steps, and the first
//     one, which finds the values of its arguments that differ, stays where
//     nothing reads the aggregate: its arguments and its FILTER are computed in
//     every row (MultiStageAggregateRewriter in
//     src/optimizer/multi_stage_aggregate_rewriter.cpp, which runs before
//     anything is taken out). Not of min, max, first, last, any_value, bool_and
//     and bool_or, whose DISTINCT changes nothing and which DuckDB plans
//     without it (staysDistinct).
//   - Aggregates of two kinds or more (kinds) read the rows below them from a
//     table that DuckDB makes of those rows first (LOGICAL_MATERIALIZED_CTE).
//     Where nothing above reads a column of the aggregates, it takes none of
//     them out (prune_rhs_outputs). And where no key of GROUP BY and no
//     aggregate reads a column of those rows, it keeps the first column of them
//     ("If we have no columns selected just select the first column"): the
//     first item of the select list of the query that is the table, which is
//     then computed in every row that comes to that list, as an item that the
//     query reads (keepsFirst).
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
//     computes it in each of those rows (join). A constant that has no value,
//     as `'zz'::int`, is such an item too (failsAsWritten): DuckDB computes it
//     in the list for each row, and stops at the first (measured, with
//     `coalesce(id, n)` over `'zz'::int as n`, which stops, and over no row,
//     which does not).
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
//
// duck says of each column whether a query around lv reads it in its
// expressions as DuckDB has them (level.ducked), and nil that all are so read.
// It is for the aggregates that nothing reads (unusedCalls) alone.
func (lv *level) unread(read, listed, sure, duck []bool) {
	list, _ := selectList(lv.root)
	if lv.open || list == nil {
		return
	}
	// kept says that the aggregates of lv that nothing reads kept their
	// arguments, beside one with DISTINCT (unusedCalls).
	kept := false
	if read == nil || hasDistinct(list.Input) {
		// The result, and SELECT DISTINCT, read every item as it is.
		duck = nil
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
				case !hasSubquery(item.Expr) && lv.b.failsAsWritten(item.Expr) && sure[i]:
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
		kept = unusedCalls(list, lv.b.made, listed, duck)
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
	ducked := lv.ducked(list, duck)
	if len(used) > 0 && lv.b.keepsFirst(lv.root, kept) {
		used[0], inList[0], whatever[0] = true, true, true
		// keepsFirst counts two kinds where DuckDB may have one (kinds), and
		// quern then computes the first column where DuckDB does not. That is
		// more, but a query below that took it for a column that DuckDB reads
		// would take out the aggregates beside one with DISTINCT there
		// (unusedCalls), and compute less.
		if ducked != nil && twoKinds(aggregateOf(lv.root)) {
			ducked[0] = true
		}
	}
	lv.table.unread(used, inList, whatever, ducked)
}

// ducked says of each column of the query that is the table of lv whether lv
// reads it in what is left of its expressions once DuckDB 2.0.1 has made a
// constant of each part that it knows before it reads a row (binder.made): as a
// NULL, as `len(o)` of a column o that is null in every row and `s like null`,
// or as TRUE or FALSE, as `g = 1 or 1 = 1`. DuckDB reads no column in such a
// part, and an aggregate that only such a part reads is one that nothing reads
// (unusedCalls). duck says that of each item of the select list of lv, for the
// query around lv, and nil that it reads every item so.
//
// made makes a constant of at least what DuckDB does, so a column that it says
// is read is one that DuckDB reads. Measured with DuckDB 2.0.1, over an x that is
// no number in a row, in front of `from (select id as g, s as h, count(distinct
// 1) as a, count(x::int) as c from stdin group by id, s) as o`: `select g = 1 or
// 1 = 1 as v`, `select h like null as v`, `select 1 as one … where a > 0 or 1 =
// 1` and `select 1 as one … order by g = 1 or 1 = 1` stop, as `select 1 as one`
// does, and `select g` does not. So do `select len(g2) as v` and `select g2 like
// 'a' as v` over `nc as g2 … group by nc`, where nc is null in every row.
//
// Where lv groups, what it reads of the rows are its keys, its calls with a
// DISTINCT that stays (staysDistinct), and the other calls that something above
// the Aggregate reads so (readCalls): DuckDB takes out the others
// (RemoveUnusedColumns, LOGICAL_AGGREGATE_AND_GROUP_BY). Where lv has two kinds
// of aggregates (kinds) and nothing above reads one, DuckDB keeps them all, but
// it then also computes the first column of the rows (keepsFirst), so it reads
// a column of them all the same. Measured in front of `from (select max(a) as m
// from o) as p`, with o as above: `select m = 1 or 1 = 1 as v`, `select count(m
// = 1 or 1 = 1) as v` and `select 1 as one … where m > 0 or 1 = 1` stop, and
// `select m` and `select 1 as one … where m > 0` do not. So does `select m = 1
// or 1 = 1 as v` over `(select max(a) as m from o having count(*) > 0)`, and
// not over `(select max(a) as m from o having max(a) > 0)`, nor over
// `(select count(distinct g) as m from o)`.
//
// It is nil, for every column, where no query below lv has an aggregate with a
// DISTINCT that stays (staysDistinct): only unusedCalls of such a query reads
// it, and made folds each operand again, which takes long over a long run of
// AND (TestBind_LongChainOfConditionsOverAQueryInFrom).
func (lv *level) ducked(list *plan.Project, duck []bool) []bool {
	if !lv.distinctBelow() {
		return nil
	}
	out := make([]bool, len(lv.b.scan.Cols))
	var see func(e plan.Expr) plan.Expr
	see = func(e plan.Expr) plan.Expr {
		if col, ok := e.(*plan.Column); ok {
			if col.Index < len(out) {
				out[col.Index] = true
			}
			return e
		}
		rebuilt(e, see)
		return e
	}
	read := func(e plan.Expr) plan.Expr {
		if e != nil {
			see(lv.b.made(e))
		}
		return e
	}
	agg := aggregateOf(lv.root)
	if agg == nil {
		// Of the list, lv reads the items that the query around reads so
		// (asks), and the rest of lv reads what it reads: an ORDER BY of an
		// item, which has the expression of the item, also where nothing reads
		// the item.
		overRows(list.Input, read)
		for i, item := range list.Items {
			if asks(duck, i) {
				read(item.Expr)
			}
		}
		for _, x := range list.Also {
			read(x)
		}
		read(list.Wanted)
		read(list.Readers)
		return out
	}
	calls := lv.readCalls(list, agg, duck)
	overRows(agg.Input, read)
	read(agg.Wanted)
	for _, group := range agg.Groups {
		read(group)
	}
	for i := range agg.Calls {
		call := &agg.Calls[i]
		if !staysDistinct(call) && !calls[i] {
			continue
		}
		for _, arg := range call.Args {
			read(arg)
		}
		read(call.Filter)
		for _, key := range call.OrderBy {
			read(key.Expr)
		}
	}
	return out
}

// readCalls says of each call of agg, the Aggregate below list, whether
// something above agg in the query reads its column in what is left of it as
// DuckDB 2.0.1 has it (binder.made): an item of list that the query around
// reads so (duck, as for level.ducked), and what the query computes beside its
// list, sorts by, tests in HAVING, or is asked of its rows (level.ducked). Of a
// form that it does not know it says that nothing reads the call, which makes
// the query below compute more.
func (lv *level) readCalls(list *plan.Project, agg *plan.Aggregate, duck []bool) []bool {
	out := make([]bool, len(agg.Calls))
	var see func(e plan.Expr) plan.Expr
	see = func(e plan.Expr) plan.Expr {
		if col, ok := e.(*plan.Column); ok {
			if i := col.Index - len(agg.Groups); i >= 0 && i < len(out) {
				out[i] = true
			}
			return e
		}
		rebuilt(e, see)
		return e
	}
	read := func(e plan.Expr) {
		if e != nil {
			see(lv.b.made(e))
		}
	}
	reads := func(es ...plan.Expr) {
		for _, e := range es {
			read(e)
		}
	}
	for i, item := range list.Items {
		if asks(duck, i) {
			read(item.Expr)
		}
	}
	reads(list.Also...)
	reads(list.Wanted, list.Readers)
	for n := list.Input; n != agg; {
		switch x := n.(type) {
		case *plan.Limit:
			n = x.Input
		case *plan.Sort:
			for _, key := range x.Keys {
				read(key.Expr)
			}
			read(x.Wanted)
			n = x.Input
		case *plan.Filter:
			reads(x.Cond, x.Grouped, x.Wanted, x.First)
			reads(x.Also...)
			n = x.Input
		case *plan.DistinctRows:
			reads(x.Values...)
			reads(x.Computed...)
			read(x.Wanted)
			n = x.Input
		default:
			return make([]bool, len(agg.Calls))
		}
	}
	return out
}

// asks reports whether the query around a list reads its item i as DuckDB has
// it, where duck says that of each item, or is nil where it reads each so
// (level.ducked).
func asks(duck []bool, i int) bool { return i >= len(duck) || duck[i] }

// distinctBelow reports whether a query that lv reads through FROM or WITH, or
// one that such a query reads so, has an aggregate with a DISTINCT that stays
// (staysDistinct).
func (lv *level) distinctBelow() bool {
	for t := lv.table; t != nil; t = t.table {
		if agg := aggregateOf(t.root); agg != nil && slices.ContainsFunc(agg.Calls, func(call plan.AggCall) bool { return staysDistinct(&call) }) {
			return true
		}
	}
	return false
}

// keepsFirst reports whether DuckDB 2.0.1 computes the first column of the rows
// of FROM of the query with the plan root for each of those rows, although the
// query may not read it: the aggregates of the query are of two kinds or more
// (kinds), and no key of GROUP BY and no aggregate reads a column as DuckDB has
// them (made), as `count(distinct o.p), count(*)` and `group by o.p` over a
// column o that is null in every row. DuckDB then has the rows below the
// aggregates in a table of their own, from which it takes out what the
// aggregates do not read, but for one column: the first (RemoveUnusedColumns,
// LOGICAL_MATERIALIZED_CTE). An aggregate that nothing reads counts as it is
// left (unusedCalls, which runs first). Where those kept their arguments (kept)
// although DuckDB may have taken them out, one without a DISTINCT that stays
// does not count: DuckDB computes the first column there if it took them out,
// and so does quern.
//
// Measured with DuckDB 2.0.1: `select count(distinct o.p), count(*) from (select
// x::int as k, id, o from stdin) as t` stops at an x that is no number, and with
// `id, x::int as k` in the list, with `count(id)`, with `group by id` or without
// the count(*) it does not.
func (b *binder) keepsFirst(root plan.Node, kept bool) bool {
	agg := aggregateOf(root)
	if agg == nil || kinds(agg) < 2 {
		return false
	}
	reads := func(e plan.Expr) bool { return e != nil && readsRow(b.made(e)) }
	if slices.ContainsFunc(agg.Groups, reads) {
		return false
	}
	for i := range agg.Calls {
		call := &agg.Calls[i]
		if kept && !staysDistinct(call) {
			continue
		}
		if slices.ContainsFunc(call.Args, reads) || reads(call.Filter) ||
			slices.ContainsFunc(call.OrderBy, func(key plan.SortKey) bool { return reads(key.Expr) }) {
			return false
		}
	}
	return true
}

// aggregateOf returns the Aggregate in the plan root of a query, or nil if the
// query does not group.
func aggregateOf(root plan.Node) *plan.Aggregate {
	for n := root; ; {
		switch x := n.(type) {
		case *plan.Aggregate:
			return x
		case *plan.Limit:
			n = x.Input
		case *plan.Project:
			n = x.Input
		case *plan.Sort:
			n = x.Input
		case *plan.DistinctRows:
			n = x.Input
		case *plan.Filter:
			n = x.Input
		default:
			return nil
		}
	}
}

// dropsDistinct are the aggregates whose DISTINCT DuckDB 2.0.1 takes away before
// it plans them, among those that quern has: the result is the same without it
// (AggregateDistinctDependent::NOT_DISTINCT_DEPENDENT, which
// DistinctAggregateOptimizer reads). Measured for each aggregate of quern.
var dropsDistinct = map[string]bool{
	"min": true, "max": true,
	"first": true, "last": true, "any_value": true,
	"bool_and": true, "bool_or": true,
}

// staysDistinct reports whether call has a DISTINCT that DuckDB 2.0.1 plans: it
// then finds the values of the arguments that differ in a step of its own,
// before the aggregate (dropsDistinct has the others).
func staysDistinct(call *plan.AggCall) bool {
	return call.Distinct && !dropsDistinct[call.Func.Name]
}

// kinds returns how many kinds the aggregates of agg are of. DuckDB 2.0.1
// computes each kind apart, over the same rows, and joins the results
// (MultiStageAggregateRewriter::TryRewrite): the aggregates without a DISTINCT
// that stays (staysDistinct) are one kind, and each one with it is a kind of its
// own.
//
// A list with DISTINCT that is sorted by its argument is of two kinds alone:
// DuckDB sorts the list that the aggregate made, and puts a count(*) beside the
// aggregate for that (ListRewriteRule in
// src/optimizer/aggregate_function_rewriter.cpp). `select list(distinct o.p
// order by o.p) from (select x::int as k, o from stdin) as t` stops at an x that
// is no number, and without the ORDER BY it does not (measured).
//
// DuckDB computes two aggregates with DISTINCT as one kind where they have the
// same arguments and FILTER as it has them, as count(distinct 1) and
// sum(distinct 1), and count(distinct o.p) and list(distinct o.p), but not
// count(distinct o.p) and sum(distinct o.p), whose NULL it converts for sum
// (measured). kinds does not follow that: with two such aggregates and no other
// one, over no column, quern computes the first column (keepsFirst) and DuckDB
// does not. It is the same with a list that DuckDB does not sort so: by a number,
// as in list(distinct o.p order by 1), or by a key of GROUP BY.
//
// So the first column that quern computes then is none that it tells the query
// below of as one that DuckDB reads, unless DuckDB surely has two kinds there
// (twoKinds). `select 1 as one from (select count(distinct 1) as p1, sum(distinct
// 1) as p2 from o) as q` stops in DuckDB 2.0.1 over `o` of level.ducked, whose
// other aggregates it computes, and `… count(distinct 1) as p1, count(*) as p2
// …` does not (measured).
func kinds(agg *plan.Aggregate) int {
	distinct, plain := 0, 0
	for i := range agg.Calls {
		call := &agg.Calls[i]
		if !staysDistinct(call) {
			plain = 1
			continue
		}
		distinct++
		if call.Func.Name == "list" && call.Sorted {
			plain = 1
		}
	}
	return distinct + plain
}

// twoKinds reports whether DuckDB 2.0.1 surely computes the aggregates of agg in
// two kinds or more (kinds): agg has a call with a DISTINCT that stays, and one
// without it. Of two calls with DISTINCT, DuckDB may make one kind, and of a
// list with DISTINCT whose ORDER BY is not its argument, one too.
func twoKinds(agg *plan.Aggregate) bool {
	if agg == nil {
		return false
	}
	distinct := func(call plan.AggCall) bool { return staysDistinct(&call) }
	return slices.ContainsFunc(agg.Calls, distinct) &&
		slices.ContainsFunc(agg.Calls, func(call plan.AggCall) bool { return !distinct(call) })
}

// made returns e as DuckDB 2.0.1 has it where it looks which columns an
// expression reads (keepsFirst): with a constant for each part that reads no
// column and has a value (Source.Folded), and with a NULL for each part that its
// binder or its optimizer makes one of before that, whatever columns the part
// names (madeNull). So `len(o)`, `upper(o.p)` and `s like o.p` read no column
// where o is null in every row, and `o`, `o is null` and `concat(o, s)` read
// one.
func (b *binder) made(e plan.Expr) plan.Expr {
	e = b.src.Folded(rebuilt(e, b.made))
	if madeNull(e) {
		return null(e.Pos(), e.Type())
	}
	return e
}

// takesNull are the functions of quern that DuckDB 2.0.1 calls also with an
// argument that is NULL as the query is written (madeNull): it knows the result
// of no such call before it reads a row. Measured for each function of quern
// and each of its arguments, with a column that is null in every row and with a
// NULL that the query writes.
var takesNull = map[string]bool{
	"coalesce": true, "concat": true, "concat_ws": true,
	"string_split": true, "split_part": true,
	"regexp_matches": true, "regexp_extract": true, "regexp_replace": true,
	"strptime": true, "try_strptime": true,
	"list_contains": true, "list_sum": true, "list_min": true, "list_max": true,
	"array_to_string": true,
}

// madeNull reports whether DuckDB 2.0.1 makes a NULL of e before it looks which
// columns the query reads, where the operands of e are as made returns them:
//
//   - A call of a function with an argument that is NULL as the query is
//     written: a NULL that reads no column, or a value of the type "NULL", as a
//     column that is null in every row (value.Type.NullInDuckDB). DuckDB does
//     not call the function then (FunctionBinder::BindScalarFunction, for a
//     function with FunctionNullHandling::DEFAULT_NULL_HANDLING). LIKE is such a
//     function in DuckDB, with its ESCAPE as an argument too: `s like 'a' escape
//     o` reads no column (measured). Those of takesNull and the ones with a
//     lambda are not.
//   - Of takesNull: split_part whose first argument that reads no column is a
//     NULL, regexp_matches with a pattern that is a NULL that reads no column
//     (RegexOptimizationRule), and list_contains of a list that is NULL as the
//     query is written, as DuckDB has `x in o`. It calls list_contains(o, x),
//     which is the same to quern, and quern counts that as a NULL too. DuckDB
//     writes split_part(s, d, n) as `if(s is not null and d is not null and n is
//     not null, …, null)`, and of an AND it looks at the first side that reads
//     no column alone (ConjunctionSimplificationRule): it takes a TRUE out, and
//     not a FALSE after it. So split_part(s, ',', null) reads s, and
//     split_part(s, null, 1) and split_part(s, t, null) read no column.
//   - A comparison with a NULL that reads no column, on either side
//     (ComparisonSimplificationRule). Source.Folded makes a NULL of the one
//     whose first operand is it, and leaves the other for the executor, which
//     computes the first operand (D-038 in docs/duckdb-differences.md).
func madeNull(e plan.Expr) bool {
	constant := func(x plan.Expr) bool {
		c, ok := x.(*plan.Const)
		return ok && c.Value.IsNull()
	}
	written := func(x plan.Expr) bool {
		if cast, ok := x.(*plan.Cast); ok && cast.Implicit {
			x = cast.X
		}
		t := x.Type()
		return constant(x) || t.Kind == value.KindNull && t.NullInDuckDB
	}
	switch e := e.(type) {
	case *plan.Compare:
		return e.Op != plan.Distinct && e.Op != plan.NotDistinct && (constant(e.Left) || constant(e.Right))
	case *plan.Like:
		return written(e.X) || written(e.Pattern) || e.Escape != nil && written(e.Escape)
	case *plan.Call:
		switch name := e.Func.Name; {
		case e.Impl.Each != nil:
			return false
		case name == "split_part":
			first := slices.IndexFunc(e.Args, foldable)
			return first >= 0 && constant(e.Args[first])
		case name == "regexp_matches":
			return constant(e.Args[1])
		case name == "list_contains":
			return written(e.Args[0])
		case takesNull[name]:
			return false
		}
		return slices.ContainsFunc(e.Args, written)
	}
	return false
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
// has no value stays, and the binder knows which side that is (Source.Folded).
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
// may take out of it (mayTakeOut): it reads no column, and has a value that is
// not NULL (Source.Folded).
func (b *binder) mayDecide(side plan.Expr) bool {
	if !foldable(side) {
		return false
	}
	k, ok := b.src.Folded(side).(*plan.Const)
	return ok && !k.Value.IsNull()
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
		unusedCalls(&out, nil, nil, nil)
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
//
// A call with a DISTINCT that stays keeps them (staysDistinct): DuckDB finds the
// values that differ whatever reads the aggregate, and computes the arguments
// and the FILTER of the call in every row for that.
//
// Beside such a call, DuckDB takes the other calls out only where something
// above reads a column of the Aggregate at all: it computes the two kinds apart
// (kinds), and takes out of that only what is not read beside something that is
// (prune_rhs_outputs). Something reads such a column where, in the expressions
// as DuckDB has them (made),
//
//   - an item of the list that DuckDB computes there (listed), an ORDER BY of
//     the query or another expression that it computes beside the list reads a
//     key or an aggregate, or
//   - a HAVING, or a side that a query around asks of the rows, reads an
//     aggregate. One that reads keys alone goes below the Aggregate
//     (FilterPushdown::PushdownAggregate), and reads nothing of it then.
//
// Where nothing does, each call keeps its arguments, and unusedCalls reports
// that. DuckDB may still have taken the other calls out there: it reads a key
// in places where quern has none, as for `o.p` in `select o.p, … group by o.p`
// over an o that is null in every row, which is a NULL here. So what DuckDB
// computes of the rows below is then what it computes with those calls or
// without them (keepsFirst).
//
// Measured with DuckDB 2.0.1, over an x that is no number in a row, with the
// outer query in front of `from (select id as g, count(distinct 1) as a,
// count(x::int) as c from stdin group by id) as o`: `select 1 as one` stops, and
// so does `select 1 as one … where g > 0`, whose WHERE goes below the
// aggregates. `select g`, `select a`, `select 1 as one … where a > 0` and
// `select 1 as one … order by g` do not. With `(1 = 1 or id > 0) as g`, which
// is TRUE before DuckDB looks, `select g` stops. Without the count(distinct 1),
// none of them stops, and neither does one over `max(distinct x::int)`.
//
// An item of the list is such a reader only where the query around reads it as
// DuckDB has its own expressions (duck): not where it reads it only in a part of
// which DuckDB makes a constant, as `g = 1 or 1 = 1` or `len(g)` of a key g that
// is null in every row (level.ducked). An ORDER BY of the query that names the
// item still reads it: `select g = 1 or 1 = 1 as v` over `(select id as g,
// count(distinct 1) as a, count(x::int) as c from stdin group by id order by
// g)` does not stop (measured).
//
// made is binder.made, and listed says of each item of the list whether DuckDB
// computes it in the list. Both are nil for a query inside an expression whose
// value nothing reads. DuckDB takes the other calls out of that one whatever
// reads it: `exists (select count(distinct e), count(e::int) from unnest(tags)
// as s(e))` does not stop at an e that is no number, and `exists (select
// count(distinct e::int) from …)` does (measured). duck says of each item
// whether the query around reads it so, and nil that it reads every item so.
func unusedCalls(list *plan.Project, made func(plan.Expr) plan.Expr, listed, duck []bool) (kept bool) {
	// keyed are the readers in which a key is a column of the Aggregate for
	// DuckDB, and asking are the ones in which only an aggregate is. Of each,
	// the one of duck leaves out the items that the query around does not read
	// as DuckDB has them (asks). An ORDER BY of such an item stays in it.
	var keyed, asking, duckKeyed, duckAsking []plan.Expr
	key := func(e plan.Expr, asked bool) {
		keyed = append(keyed, e)
		if asked {
			duckKeyed = append(duckKeyed, e)
		}
	}
	ask := func(e plan.Expr, asked bool) {
		if e != nil {
			asking = append(asking, e)
			if asked {
				duckAsking = append(duckAsking, e)
			}
		}
	}
	for _, x := range list.Also {
		key(x, true)
	}
	for i, item := range list.Items {
		if i < len(listed) && listed[i] {
			key(item.Expr, asks(duck, i))
		} else {
			ask(item.Expr, asks(duck, i))
		}
	}
	// What the queries around ask of a group reads no aggregate that the list
	// does not read, and it is here so that this holds whatever they ask.
	ask(list.Wanted, true)
	ask(list.Readers, true)
	var agg *plan.Aggregate
	for n := list.Input; agg == nil; {
		switch x := n.(type) {
		case *plan.Aggregate:
			agg = x
		case *plan.Limit:
			n = x.Input
		case *plan.Sort:
			for _, k := range x.Keys {
				key(k.Expr, true)
			}
			ask(x.Wanted, true)
			n = x.Input
		case *plan.Filter:
			ask(x.Cond, true)
			ask(x.Wanted, true)
			n = x.Input
		default:
			return false
		}
	}
	used := make([]bool, len(agg.Groups)+len(agg.Calls))
	// from is the first column of the Aggregate that counts in the reader that
	// see looks through, and read says that see found one.
	from, read := 0, false
	var see func(e plan.Expr) plan.Expr
	see = func(e plan.Expr) plan.Expr {
		if col, ok := e.(*plan.Column); ok {
			if col.Index < len(used) {
				used[col.Index] = true
				read = read || col.Index >= from
			}
			return e
		}
		rebuilt(e, see)
		return e
	}
	for _, e := range slices.Concat(keyed, asking) {
		see(e)
	}
	if made != nil && slices.ContainsFunc(agg.Calls, func(call plan.AggCall) bool { return staysDistinct(&call) }) {
		was := slices.Clone(used)
		read = false
		for _, e := range duckKeyed {
			see(made(e))
		}
		from = len(agg.Groups)
		for _, e := range duckAsking {
			see(made(e))
		}
		if used = was; !read {
			return true
		}
	}
	for i := range agg.Calls {
		if call := &agg.Calls[i]; !used[len(agg.Groups)+i] && !staysDistinct(call) {
			for j, arg := range call.Args {
				call.Args[j] = null(arg.Pos(), arg.Type())
			}
			call.Filter, call.OrderBy, call.Distinct = nil, nil, false
		}
	}
	return false
}
