package bind

import (
	"slices"
	"strings"

	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// This file says, for each operator of a query, what is asked of a row of it
// (plan.Node, Wanted): by the queries around it, where it is the table of
// another one, by the sides of its own WHERE and HAVING that read no column,
// and by the ORs of its own HAVING.
//
// DuckDB 2.0.1 takes the sides of the AND at the top of a WHERE into the query
// that the WHERE reads the rows of, as far down as they still mean the same
// (FilterPushdown in src/optimizer/filter_pushdown.cpp and src/optimizer/pushdown
// of DuckDB 2.0.1). A row that such a side drops is then never computed below
// the place that the side came to, so a value that does not convert there stops
// nothing. The plan of quern keeps every condition where the query has it, and
// each operator below that place holds the sides that DuckDB tests below it: the
// executor asks them of a row only where the operator fails in it, and leaves
// the row out if they drop it. So a run in which nothing fails is as it was, and
// a notice still counts the rows that the outer WHERE read.
//
// The rules are those of DuckDB, as its source has them and as it was measured:
//
//   - ORDER BY and DISTINCT let every side through.
//   - The select list lets a side through that cannot fail (canFail), with the
//     items in the place of the columns that it reads. Whether it can fail is
//     asked of the side as the outer query wrote it: `n > 100` goes through also
//     where n is `v::int` (PushdownProjection). DuckDB has rewritten the
//     conditions by then (the ExpressionRewriter runs first), so a few forms
//     that are written with a function that can fail are tests that cannot:
//     `left(x, 2) = 'ab'`, and regexp_matches with a pattern of plain characters.
//     A side that reads an item with a query inside goes through the list too,
//     and stays above that query: it is asked of no operator, and computes the
//     item where it needs its value (level.through, and unread.go for what the
//     list then computes of the item).
//   - GROUP BY lets a side through that reads only what the query groups by
//     (PushdownAggregate). A query that aggregates all its rows lets none through.
//   - An unnest of the select list lets a side through that does not read its
//     elements (PushdownUnnest).
//   - WHERE and HAVING are one filter with the sides that come to them: what
//     fails in them does not count either in a row that such a side drops.
//   - LIMIT and OFFSET let nothing through (PushdownLimit).
//   - A side that reads no column, as `1 = 2`, goes everywhere, also below a
//     LIMIT: DuckDB has its value before it runs the query, and where that is
//     false or NULL, it computes nothing below the filter that has the side
//     (FilterCombiner::AddFilter gives UNSATISFIABLE). So does a side that reads
//     none any more once the items are in the place of its columns, and such a
//     side of HAVING. A side without a value, because it fails, stays where it is
//     (the executor finds that out: exec/wanted.go).
//   - The WHERE and the HAVING of a query ask the query that is its table. Of
//     the operators of their own query, they ask only their sides that read no
//     column, of the filter that has the side and of every operator below it:
//     DuckDB computes nothing for `select max(v::int) from stdin having 1 = 2`
//     (measured). A side that reads a column is asked of no operator of its own
//     query, which runs as it did. A query inside an expression has no query
//     around it that asks, and is asked such sides of its own too (subquery).
//   - An OR of HAVING of which every side tests the keys, and one of them an
//     aggregate beside them, asks what it says of the keys alone, as `zone =
//     'x' or zone = 'al'` for `zone = 'x' or zone = 'al' and count(*) > 0`: of
//     the HAVING, of the GROUP BY and the operators below it, and of the query
//     that is the table, by the rules for a side from above, but of a WHERE with
//     `= any`. DuckDB makes that condition, and tests it before it groups
//     (implied.go has its rule).
//   - A query with an unnest in FROM, or with a query inside an expression in
//     its WHERE, lets nothing into the query that is its table: DuckDB numbers the
//     rows of that table first, with a window that no filter passes (measured).
//   - The WHERE over an unnest of FROM is asked as any WHERE is, and what fails
//     in a side of it that DuckDB tests below the unnest still counts in a row
//     that a side from above drops (exec/wanted.go, belowUnnest). A few sides
//     from above are tested before those: the planner of DuckDB moves conditions
//     below such an unnest before its optimizer runs, through select lists
//     alone, and the optimizer then tests what is no comparison with a value
//     first. The WHERE holds those sides apart (plan.Filter, First), and a row
//     that one of them drops is left out whatever fails in the WHERE (first.go
//     has the rule).
//   - A WHERE with a query inside is still asked the sides that came to it and
//     that cannot fail (canFail) as they are there, with the items and the keys
//     in the place of their columns: DuckDB tests those before it looks for a
//     second row of the last query inside the WHERE, and before it computes the
//     rest of a side with that query (measured; the executor has what DuckDB
//     computes ahead of them: exec/wanted.go). `n <> 2` is no such side where n
//     is `id::int`, though it goes through the select list. Beside `= any` in
//     the same WHERE, which DuckDB runs as one more such query, none is asked.
//   - A query with `= any` in its WHERE lets its own sides through, and not
//     those that came from the queries around it (measured). A side with `= any`
//     or with a query inside stays where it is.
//   - A select list or an ORDER BY with a query inside lets nothing below
//     itself, for the same window. What fails in the list in a row that a side
//     drops still does not count, but for what fails inside that query, which
//     DuckDB computes for every row (the executor knows such an error).
//
// Where a rule is not sure, it lets nothing through: quern then stops where it
// stopped before, and never gives an answer for a row that DuckDB stops at.

// asked is what is asked of the rows of an operator, as that operator is
// reached from above: by the queries around it, and by the sides of its own
// query that read no column.
type asked struct {
	// always are the sides that read no column. They are asked everywhere.
	always []plan.Expr
	// sides read the columns of the rows that the operator gives.
	sides []plan.Expr
	// lost says that a side that was asked above went no further: neither it nor
	// what the items of a select list made of it is among sides any more. DuckDB
	// then tests it where it stopped (level.handed).
	lost bool
}

// expr is the condition that asked stands for, or nil.
func (a asked) expr() plan.Expr {
	var out plan.Expr
	for _, s := range a.always {
		out = allOf(out, s)
	}
	for _, s := range a.sides {
		out = allOf(out, s)
	}
	return out
}

// add takes the sides of the AND at the top of each of es. It leaves out a side
// with `= any`, with a query inside or with a lambda: DuckDB runs the first two
// as a join, and has no value for the third before it runs the query.
//
// It copies the sides of a once, with all those of es, into a new array: the
// asked that it was given keeps its own, and a WHERE of many sides takes time
// and memory in their number, not in its square.
func (a asked) add(es ...plan.Expr) asked {
	var always, sides []plan.Expr
	for _, e := range es {
		for _, s := range sidesOfAnd(e) {
			switch {
			case foldable(s):
				always = append(always, s)
			case hasSubquery(s) || hasEqualsAny(s) || !readsRow(s):
				a.lost = true
			default:
				sides = append(sides, s)
			}
		}
	}
	if len(always) > 0 {
		a.always = slices.Concat(a.always, always)
	}
	if len(sides) > 0 {
		a.sides = slices.Concat(a.sides, sides)
	}
	return a
}

// constants returns asked with the sides of the AND at the top of e that go
// everywhere.
func (a asked) constants(e plan.Expr) asked {
	return asked{always: a.none().add(e).always, sides: a.sides, lost: a.lost}
}

// safe are the sides of a that go everywhere, and those that cannot fail.
func (a asked) safe() asked {
	return a.with(func(s plan.Expr) bool { return !canFail(s) }, nil)
}

// with returns asked with each side as change makes it, without the sides for
// which keep is false. The sides of the AND that a changed side is are sides of
// their own, as in DuckDB (LogicalFilter::SplitPredicates).
func (a asked) with(keep func(plan.Expr) bool, change func(plan.Expr) plan.Expr) asked {
	out := asked{always: a.always, lost: a.lost}
	var kept []plan.Expr
	for _, s := range a.sides {
		if !keep(s) {
			out.lost = true
			continue
		}
		if change != nil {
			s = change(s)
		}
		kept = append(kept, s)
	}
	return out.add(kept...)
}

// none are the sides of a that go everywhere.
func (a asked) none() asked { return asked{always: a.always, lost: a.lost || len(a.sides) > 0} }

// and are the sides of a and those of b, for the query below: nothing of them
// is lost yet.
func (a asked) and(b asked) asked {
	return asked{always: slices.Concat(a.always, b.always), sides: slices.Concat(a.sides, b.sides)}
}

// want gives each operator of the query lv, and of the queries below it, what
// the queries around it ask of its rows. from is what they ask of the rows of
// the result of lv, and implied what the ORs of their HAVING say of their keys
// alone (impliedOnKeys), in the columns of that result. It runs before the plans
// are joined (bindQuery), so a column of a Scan is still a column of the select
// list below.
//
// The WHERE and the HAVING of lv ask the query that is its table too. Their
// sides that read a column go there alone (own), and those that read none are
// asked from the filter that has them on down.
//
// moving are the sides that the planner of DuckDB moves below an unnest of FROM,
// if the query has one right below its select list and its WHERE: those of the
// WHERE of each query around, from the inside out, in the columns of the result
// of lv (first.go). They are sides of from too. The WHERE over the unnest takes
// those of them that DuckDB tests before its own sides (plan.Filter, First).
func (lv *level) want(from, implied asked, moving [][]plan.Expr) {
	list, _ := selectList(lv.root)
	if lv.open || list == nil {
		return
	}
	var own []plan.Expr
	n := list.Input
	_, cut := lv.root.(*plan.Limit)
	if l, ok := n.(*plan.Limit); ok {
		cut, n = true, l.Input
	}
	// The select list, with the ORDER BY and the DISTINCT, which DuckDB computes
	// above it and quern below. A side that DuckDB takes through the list is not
	// yet one that it tests below the list: one that reads an item with a query
	// inside stays above that query.
	for _, s := range from.sides {
		if cut || canFail(s) || lv.b.withoutValue(s) {
			lv.above = append(lv.above, s)
		} else {
			lv.through = append(lv.through, s)
		}
	}
	a := asked{always: from.always, sides: lv.through}
	// The sides that DuckDB moves below an unnest of FROM before it runs go on
	// through a list that only selects (first.go). Every operator between the
	// list and the WHERE ends them, and so do a LIMIT and a query of WITH.
	if cut || lv.ofWith {
		moving = nil
	}
	moving = throughList(moving, list)
	// What DuckDB makes of the ORs of HAVING and tests before it groups
	// (impliedOnKeys) is asked from that HAVING on down, with what is asked from
	// above and by the same rules, but of a WHERE with `= any`. It cannot fail,
	// so it goes through a select list, and not past a LIMIT. It is kept apart:
	// what becomes of it says nothing of the sides of through (handed). A side of
	// it that reads no column any more is asked everywhere, as one of a.
	if cut {
		implied = asked{}
	}
	each := func(change func(asked) asked) {
		a, implied = change(a), change(implied)
		if len(implied.always) > 0 {
			a.always, implied.always = slices.Concat(a.always, implied.always), nil
		}
	}
	wanted := func() plan.Expr { return a.and(implied).expr() }
	inside := false
	each(func(a asked) asked {
		return a.with(func(s plan.Expr) bool {
			return readsOnly(s, func(c *plan.Column) bool { return !hasSubquery(list.Items[c.Index].Expr) })
		}, func(s plan.Expr) plan.Expr {
			return inPlace(s, func(c *plan.Column) plan.Expr { return list.Items[c.Index].Expr })
		})
	})
	for _, item := range list.Items {
		inside = inside || hasSubquery(item.Expr)
	}
	list.Wanted = wanted()
	if sort, ok := n.(*plan.Sort); ok {
		for _, key := range sort.Keys {
			inside = inside || hasSubquery(key.Expr)
		}
		sort.Wanted, n = wanted(), sort.Input
		moving = nil
	}
	if distinct, ok := n.(*plan.DistinctRows); ok {
		distinct.Wanted, n = wanted(), distinct.Input
		moving = nil
	}
	if inside {
		each(asked.none)
	}
	if having, ok := n.(*plan.Filter); ok && !fromRows(having.Input) {
		a = a.constants(having.Cond)
		if agg, ok := having.Input.(*plan.Aggregate); ok {
			implied = implied.add(impliedOnKeys(having.Cond, agg.Groups)...)
		}
		having.Wanted, n = wanted(), having.Input
		moving = nil
	}
	var keys []plan.Expr
	if agg, ok := n.(*plan.Aggregate); ok {
		groups := len(agg.Groups)
		keys = agg.Groups
		each(func(a asked) asked {
			return a.with(func(s plan.Expr) bool {
				return readsOnly(s, func(c *plan.Column) bool { return c.Index < groups })
			}, func(s plan.Expr) plan.Expr {
				return inPlace(s, func(c *plan.Column) plan.Expr { return agg.Groups[c.Index] })
			})
		})
		agg.Wanted, n = wanted(), agg.Input
		moving = nil
	}
	for {
		u, ok := n.(*plan.Unnest)
		if !ok || u.FromTable {
			break
		}
		width := len(u.Input.Columns())
		each(func(a asked) asked {
			return a.with(func(s plan.Expr) bool {
				return readsOnly(s, func(c *plan.Column) bool { return c.Index < width })
			}, nil)
		})
		u.Wanted, n = wanted(), u.Input
		moving = nil
	}
	if where, ok := n.(*plan.Filter); ok {
		cond := where.Cond
		if where.Grouped != nil {
			cond = allOf(cond, where.Grouped)
		}
		a = a.constants(cond)
		switch {
		case hasSubquery(cond) && hasEqualsAny(cond):
			each(asked.none)
			where.Wanted = wanted()
			moving = nil
		case hasSubquery(cond):
			// No side of implied can fail (impliedOnKeys).
			where.Wanted = a.safe().and(implied).expr()
			each(asked.none)
			moving = nil
		case hasEqualsAny(cond):
			// Not implied: DuckDB computes the sides without `= any` for every
			// row before it tests that (implied.go).
			where.Wanted = a.expr()
			each(asked.none)
			own = asked{}.add(cond).sides
			moving = nil
			if !where.Having {
				// The side with `= any` stays, and the others move from below
				// the join that it is.
				sides, _ := movable(where.Cond)
				moving = [][]plan.Expr{sides}
			}
		default:
			where.Wanted = wanted()
			own = asked{}.add(cond).sides
			switch u, ok := where.Input.(*plan.Unnest); {
			case ok && u.FromTable:
				if lv.table == nil && !where.Having && where.Grouped == nil {
					where.First = lv.b.firstBelow(moving, where.Cond, u)
				}
			case where.Having:
				// No WHERE of the query: the sides are of its HAVING.
				moving = nil
			default:
				sides, all := movable(where.Cond)
				if !all {
					moving = nil
				}
				moving = append([][]plan.Expr{sides}, moving...)
			}
		}
		// A key of GROUP BY is one value to DuckDB in a side of HAVING, also where
		// the side writes the key out. So `left(g, 2) = 'al'` is no test of the
		// first characters there (prefixOf) where the query groups by `left(g,
		// 2)`, and goes no further than any other use of left (measured). Which
		// call of a side is a key is known from the syntax tree alone, so where a
		// key is a call of left, the table is asked no side of HAVING with such a
		// comparison.
		grouped := where.Grouped
		if where.Having {
			grouped = where.Cond
		}
		if grouped != nil && slices.ContainsFunc(keys, isLeft) {
			ofHaving := map[plan.Expr]bool{}
			for _, s := range sidesOfAnd(grouped) {
				ofHaving[s] = true
			}
			own = slices.DeleteFunc(own, func(s plan.Expr) bool { return ofHaving[s] && hasPrefixTest(s) })
		}
		n = where.Input
	}
	for {
		u, ok := n.(*plan.Unnest)
		if !ok {
			break
		}
		each(asked.none)
		own = nil
		moving = nil
		u.Wanted, n = wanted(), u.Input
	}
	lv.handed = !a.lost
	if lv.table != nil {
		lv.table.want(a.and(asked{sides: own}), implied, moving)
	}
}

// sidesOfAnd returns the sides of the AND at the top of e, in their order, or e.
// The AND that DuckDB makes of the NOT of an OR is such an AND (plan.Not,
// Split): its sides are those of Split, which stay the same expressions for as
// long as the NOT does.
func sidesOfAnd(e plan.Expr) []plan.Expr {
	return appendSidesOfAnd(nil, e)
}

// appendSidesOfAnd appends the sides of the AND at the top of e to out. It
// copies no side twice, also where an AND is the right side of another.
func appendSidesOfAnd(out []plan.Expr, e plan.Expr) []plan.Expr {
	if logic, ok := andOf(e); ok {
		return appendSidesOfAnd(appendSidesOfAnd(out, logic.Left), logic.Right)
	}
	return append(out, e)
}

// andOf returns the AND that e is, or that DuckDB makes of it where e is the NOT
// of an OR (logicOf). An AND that DuckDB made of the NOT of an OR out of which
// it took a part is none: its sides are no filters of their own
// (plan.OneFilter).
func andOf(e plan.Expr) (*plan.Logic, bool) {
	logic, ok := logicOf(e)
	return logic, ok && logic.Op == plan.And && !plan.OneFilter(logic)
}

// logicOf returns the AND or the OR that e is, or that DuckDB makes of it where
// e is the NOT of one (plan.Not, Split).
func logicOf(e plan.Expr) (*plan.Logic, bool) {
	if not, ok := e.(*plan.Not); ok && not.Split != nil {
		e = not.Split
	}
	logic, ok := e.(*plan.Logic)
	return logic, ok
}

// readsOnly reports whether ok is true for every column that e reads.
func readsOnly(e plan.Expr, ok func(*plan.Column) bool) bool {
	all := true
	var see func(x plan.Expr) plan.Expr
	see = func(x plan.Expr) plan.Expr {
		if c, isColumn := x.(*plan.Column); isColumn {
			all = all && ok(c)
		} else if all {
			rebuilt(x, see)
		}
		return x
	}
	see(e)
	return all
}

// readsRow reports whether e reads a column.
func readsRow(e plan.Expr) bool {
	return !readsOnly(e, func(*plan.Column) bool { return false })
}

// foldable reports whether DuckDB has the value of e before it runs the query:
// e reads no column, and has no `= any`, no query inside and no lambda. It is
// foldable of the executor.
func foldable(e plan.Expr) bool {
	switch e.(type) {
	case *plan.Column, *plan.EqualsAny, *plan.Subquery, *plan.Lambda, *plan.Param:
		return false
	}
	ok := true
	rebuilt(e, func(x plan.Expr) plan.Expr {
		ok = ok && foldable(x)
		return x
	})
	return ok
}

// inPlace returns e with of(c) in the place of each column c that it reads.
func inPlace(e plan.Expr, of func(*plan.Column) plan.Expr) plan.Expr {
	var change func(x plan.Expr) plan.Expr
	change = func(x plan.Expr) plan.Expr {
		if c, ok := x.(*plan.Column); ok {
			return of(c)
		}
		return rebuilt(x, change)
	}
	return change(e)
}

// hasEqualsAny reports whether an `= any` is among e and its operands.
func hasEqualsAny(e plan.Expr) bool {
	found := false
	var see func(x plan.Expr) plan.Expr
	see = func(x plan.Expr) plan.Expr {
		if _, ok := x.(*plan.EqualsAny); ok {
			found = true
		}
		if !found {
			rebuilt(x, see)
		}
		return x
	}
	see(e)
	return found
}

// neverFails are the functions that DuckDB 2.0.1 does not mark as fallible
// (ScalarFunction::SetFallible) whatever their arguments are, among those that
// quern has. A call of any other function counts as one that can fail, but for
// those that callFails knows by their arguments.
var neverFails = map[string]bool{
	"coalesce": true,
	"lower":    true, "upper": true, "trim": true, "ltrim": true, "rtrim": true,
	"length": true, "len": true,
	"starts_with": true, "ends_with": true, "contains": true,
	"replace": true, "split_part": true, "string_split": true,
	"concat": true, "concat_ws": true,
	"list_contains": true, "list_sort": true, "list_distinct": true,
	"try_strptime": true,
}

// The types of a time that the functions of timeParts were measured with.
var (
	clockTimes    = []value.Kind{value.KindDate, value.KindTime, value.KindTimestamp}
	calendarTimes = []value.Kind{value.KindDate, value.KindTimestamp}
)

// timeParts are the functions for a part of a time that DuckDB 2.0.1 does not
// mark as fallible, each with the types of the time for which that was measured.
// It marks the parts that a calendar counts, as year, month, day and week, and
// with them last_day, date_trunc and date_part; and every part of a time with a
// zone but nanosecond, which is left out here with them.
var timeParts = map[string][]value.Kind{
	"hour": clockTimes, "minute": clockTimes, "second": clockTimes,
	"millisecond": clockTimes, "microsecond": clockTimes, "nanosecond": clockTimes,
	"epoch":   clockTimes,
	"dayname": calendarTimes, "monthname": calendarTimes, "julian": calendarTimes,
}

// The places of a text that DuckDB 2.0.1 counts in: a start, a length or the
// number of a character outside them is an error before it reads a row
// (SubstringBind and StringExtractBind give "outside of supported range").
const (
	firstPlace = -1 << 32
	lastPlace  = 1<<32 - 1
)

// canFail reports whether DuckDB 2.0.1 counts e as an expression that can stop
// the query in a row (Expression::CanThrow), which it then does not take through
// a select list. It reports true wherever that is not known.
//
// A conversion can fail unless every value of its type has one in the other
// (BoundCastExpression::CastCanThrow): TRY_CAST, to VARCHAR, and to a wider type
// of numbers cannot. A part that reads no column cannot either: DuckDB has its
// value before it looks. If the part has none, the side stays where it is
// (withoutValue). The executor says which part has one (Source.Folded), here and
// for what the queries around ask (exec/wanted.go): `strptime('zz', '%Y') is
// null` has none, and `coalesce(1, 'zz'::int)` has the value 1.
//
// A value that DuckDB has as a JSON can fail wherever it is converted: its JSON
// is a type of an extension, of whose conversions DuckDB knows nothing, and it
// converts such a value before it compares it or gives it to a function. That is
// a JSON of quern, and also an object that has no key in any row
// (value.Type.NoKeys), and what quern has as a NULL: a key of such an object,
// an element of a list that has none in any row, and a place in either. What
// reads such a value without a conversion cannot fail (asItIs).
//
// A place that is null in every row is a "NULL" in DuckDB too, and what reads
// it fails only as it would for any other value: a comparison with it, a cast
// of it and a function of it go through a select list (measured), but for a
// conversion that DuckDB counts as failing whatever the value is (nullFails).
// The type says which of the two a NULL is (value.Type.NullInDuckDB, maybeJSON).
// One without the mark counts as the JSON, also where the query made it and
// DuckDB knows better.
//
// A function is asked of its call as the query has it: DuckDB decides most of
// them from the arguments, before it runs the query and so before it puts an
// item of an inner select list in the place of a column. A call with a column
// where a number or a text has to be written counts as one that can fail, and so
// it never comes here with the value of an item there.
func canFail(e plan.Expr) bool { return fails(e, false) }

// failsAsBound is canFail for the planner of DuckDB 2.0.1, which looks at an
// expression as the binder of DuckDB made it: before the optimizer computes the
// parts that read no column and rewrites the rest. So it counts more as an
// expression that can fail than canFail does:
//
//   - a part that reads no column, by what it is made of: `'5'::int` and
//     `date '2026-12-16'` can fail, and a quoted string that is compared with a
//     number or a date too, as it is converted (plan.Const, CanFail).
//   - what only a rewrite makes a test that cannot fail: a comparison of
//     left(x, n) with a text (prefixOf), regexp_matches with a plain pattern
//     (plainPattern), and a comparison with a NULL constant
//     (besideNullConstant).
//   - a coalesce with an argument that the binder converted (converted).
func failsAsBound(e plan.Expr) bool { return fails(e, true) }

// failsAsWritten is canFail for a place where nothing finds out later whether a
// part that reads no column has a value: a part without one counts as one that
// can fail there (withoutValue). DuckDB counts such a part so, as it is still
// the expression that the query wrote (ConstantFoldingRule leaves it):
// `'5'::int`, `date '2026-12-16'` and `strptime('2026', '%Y')` cannot fail, and
// `'zz'::date` can.
func (b *binder) failsAsWritten(e plan.Expr) bool { return canFail(e) || b.withoutValue(e) }

// withoutValue reports whether e has a part that reads no column and has no
// value once DuckDB has computed such parts, before it decides where it tests a
// condition (Source.Folded): `'zz'::int`, `strptime('zz', '%Y')`, and `'zz'::date
// is null and false`, whose AND DuckDB computes with every side. DuckDB counts e
// then as an expression that can fail: the part is still what the query wrote.
func (b *binder) withoutValue(e plan.Expr) bool {
	var without func(x plan.Expr) bool
	without = func(x plan.Expr) bool {
		if _, constant := x.(*plan.Const); constant {
			return false
		}
		if foldable(x) {
			return true
		}
		found := false
		rebuilt(x, func(y plan.Expr) plan.Expr {
			found = found || without(y)
			return y
		})
		return found
	}
	return without(b.src.Folded(e))
}

// twoCanFail reports whether an AND in split, which DuckDB makes of a NOT
// (plan.SplitNot), has two sides that can fail once the item of each query in
// FROM stands in the place of its column. DuckDB tests a side that cannot fail
// before one that can, which it leaves above the select list of the query in
// FROM, so one side that can fail counts only in the rows that the others keep,
// as quern counts it (D-029 in docs/duckdb-differences.md). Two that can fail it
// tests in an order of its own, and stops at the first of them in that order:
// `not (n > 0 or k = 2)` over `marks[1]::int as n, id::varchar::int as k` stops
// at a row whose n does not convert, also where k is 2 (measured). quern
// computes such a NOT as it is written, with every part, and stops where DuckDB
// does, and where DuckDB drops the row first.
//
// Above an aggregate the sides read groups, and no item comes into them.
func (b *binder) twoCanFail(split plan.Expr) bool {
	if b.agg != nil && b.agg.above {
		return false
	}
	logic, ok := split.(*plan.Logic)
	if !ok {
		return false
	}
	if logic.Op == plan.Or {
		return b.twoCanFail(logic.Left) || b.twoCanFail(logic.Right)
	}
	// Each side counts, also in an AND that is one filter to DuckDB
	// (plan.OneFilter): the part that DuckDB took out is in every side of it,
	// and DuckDB tests that part first. An AND that a NOT inside became is one
	// side here, and counts its own sides in its turn.
	fail := 0
	for _, side := range plan.Run(logic) {
		if b.twoCanFail(side) {
			return true
		}
		if canFail(b.inItems(side)) {
			fail++
		}
	}
	return fail > 1
}

// inItems returns e, an expression over the rows of the table of b, with the
// item of the select list of each query in FROM in the place of its column, down
// to the first query that groups, that reads every column of an input whose
// columns are not known, or that is none.
func (b *binder) inItems(e plan.Expr) plan.Expr {
	in := b.below
	if in == nil || in.open {
		return e
	}
	list, _ := selectList(in.root)
	if list == nil {
		return e
	}
	return inPlace(e, func(c *plan.Column) plan.Expr {
		if c.Index >= len(list.Items) {
			return c
		}
		item := list.Items[c.Index].Expr
		if in.b.agg != nil {
			return item
		}
		return in.b.inItems(item)
	})
}

// fails is canFail, or failsAsBound where bound is set.
func fails(e plan.Expr, bound bool) bool {
	if c, ok := e.(*plan.Const); ok && bound {
		return c.CanFail
	}
	t := e.Type()
	if hasKind(t, value.KindJSON) {
		return true
	}
	if !bound && foldable(e) {
		return false
	}
	if maybeJSON(t) {
		return true
	}
	canFail := func(x plan.Expr) bool { return fails(x, bound) }
	some := false
	operands := func() bool {
		rebuilt(e, func(x plan.Expr) plan.Expr {
			some = some || canFail(x)
			return x
		})
		return some
	}
	switch e := e.(type) {
	case *plan.Column, *plan.Const, *plan.Param:
		return false
	case *plan.Cast:
		return castFails(e.X.Type(), e.To, e.Try) || operands()
	case *plan.Compare:
		if x := prefixOf(e); x != nil && !bound {
			return canFail(x)
		}
		if !bound && e.Op != plan.Distinct && e.Op != plan.NotDistinct && besideNullConstant(e.Left, e.Right) {
			return false
		}
		return e.Mixed || operands()
	case *plan.In:
		return e.Mixed && !besideNull(e) || operands()
	case *plan.IsNull:
		return !asItIs(e.X, bound) && operands()
	case *plan.Logic, *plan.Not, *plan.IsBool, *plan.Field:
		return operands()
	case *plan.Element:
		switch e.X.Type().Kind {
		case value.KindList:
			// NULL out of range.
			return operands()
		case value.KindVarchar:
			// A character, at a place that the query has as a number
			// (StringExtractBind).
			return !wholeIn(e.Index, firstPlace, lastPlace) || operands()
		}
		return true
	case *plan.Like:
		if !bound && e.Escape == nil && besideNullConstant(e.X, e.Pattern) {
			return false
		}
		return e.Escape != nil || operands()
	case *plan.Call:
		if bound && e.Func.Name == "coalesce" && slices.ContainsFunc(e.Args, converted) {
			return true
		}
		return !looksAt(e, bound) && (callFails(e, bound) || operands())
	}
	// A slice, `= any`, a query inside, a lambda.
	return true
}

// converted reports whether e is under a conversion that the binder put around
// it. In a coalesce, DuckDB 2.0.1 may convert another argument where quern
// converts this one, by a conversion that can fail: `coalesce(due, '-')` is a
// text in quern, and in DuckDB the date that '-' is not (D-022 in
// docs/duckdb-differences.md).
func converted(e plan.Expr) bool {
	cast, ok := e.(*plan.Cast)
	return ok && cast.Implicit
}

// besideNullConstant reports whether one of a and b is a NULL constant, and the
// other a place that quern has as NULL in every row (neverAValue). DuckDB 2.0.1
// has a comparison with a NULL constant, and a LIKE with one, as a NULL before
// it reads a row, whatever the other side is (measured, also below a LIMIT; not
// IS DISTINCT FROM, nor IN). quern computes the other side, so this holds only
// for a side that it reads without a conversion: a place in an object without a
// key, which DuckDB would convert in each row, and never does here.
func besideNullConstant(a, b plan.Expr) bool {
	null := func(x plan.Expr) bool {
		c, ok := x.(*plan.Const)
		return ok && c.Value.IsNull()
	}
	return null(a) && neverAValue(b) || null(b) && neverAValue(a)
}

// neverAValue reports whether quern has e as NULL in every row, and reads it
// without a conversion that can fail: a column, a field or an element, of the
// type NULL, also under a conversion that the binder put around it.
func neverAValue(e plan.Expr) bool {
	if cast, ok := e.(*plan.Cast); ok && cast.Implicit {
		e = cast.X
	}
	if e.Type().Kind != value.KindNull {
		return false
	}
	for {
		switch x := e.(type) {
		case *plan.Column:
			return true
		case *plan.Field:
			e = x.X
		case *plan.Element:
			if canFail(x.Index) {
				return false
			}
			e = x.X
		default:
			return false
		}
	}
}

// besideNull reports whether the IN e, which has no one type for its sides
// (plan.In, Mixed), has none only because its first operand is a "NULL" in
// DuckDB (value.Type.NullInDuckDB), and cannot fail for it. DuckDB converts that
// NULL to the type of the entries, and e can fail only where that conversion
// counts as one that can (nullFails), or where the entries do not come to one
// type without a conversion that can: `closed in (1, 'x')` reads 'x' as a number
// in DuckDB (D-010).
func besideNull(e *plan.In) bool {
	if t := e.X.Type(); t.Kind != value.KindNull || !t.NullInDuckDB || len(e.List) == 0 {
		return false
	}
	common := e.List[0].Type()
	for _, entry := range e.List[1:] {
		var ok bool
		if common, ok = value.MixType(common, entry.Type()); !ok {
			return false
		}
	}
	return !nullFails(common) &&
		!slices.ContainsFunc(e.List, func(entry plan.Expr) bool { return castFails(entry.Type(), common, false) })
}

// asItIs reports whether e reads a value of the row without a conversion: a
// column, a field of such a STRUCT, or an element of such a LIST at a place that
// cannot fail. `e is null` and `e is not null` then cannot fail, whatever the
// type of e is (measured, also for a JSON, a NULL and a list of either). A field
// or an element of a JSON is looked up in each row, and can fail. bound is that
// of fails, for the place.
func asItIs(e plan.Expr, bound bool) bool {
	switch e := e.(type) {
	case *plan.Column:
		return true
	case *plan.Field:
		// Not of an object without a key in any row, which DuckDB has as a JSON.
		return e.X.Type().Kind == value.KindStruct && !e.X.Type().NoKeys() && asItIs(e.X, bound)
	case *plan.Element:
		return e.X.Type().Kind == value.KindList && asItIs(e.X, bound) && !fails(e.Index, bound)
	}
	return false
}

// looksAt reports whether the call e only looks at a value that it reads
// without a conversion (asItIs), and so cannot fail though the value is a JSON,
// a NULL or a list of either: len of a list, and json_type and json_keys of a
// JSON without a path (measured). With a path, and of any other type, DuckDB
// converts first.
func looksAt(e *plan.Call, bound bool) bool {
	if len(e.Args) != 1 || !asItIs(e.Args[0], bound) {
		return false
	}
	switch kind := e.Args[0].Type().Kind; e.Func.Name {
	case "len", "length":
		return kind == value.KindList
	case "json_type", "json_keys":
		return kind == value.KindJSON
	}
	return false
}

// callFails reports whether DuckDB 2.0.1 counts the call e as one that can fail,
// apart from what its arguments compute. It was measured for each function and
// each form of its arguments here (the cases of testdata/parity/subquery.json
// show them). Where bound is set, it is asked of the call before DuckDB
// rewrites any (failsAsBound).
func callFails(e *plan.Call, bound bool) bool {
	name := e.Func.Name
	switch name {
	case "substring", "substr":
		// Not with a start and a length that the query has as numbers
		// (SubstringBind).
		for _, arg := range e.Args[1:] {
			if !wholeIn(arg, firstPlace, lastPlace) {
				return true
			}
		}
		return false
	case "regexp_extract", "regexp_replace":
		// Not with a pattern, and all after it, that the query has as values:
		// DuckDB then knows that the pattern and the new text are valid
		// (RegexExtractBind, RegexReplaceBind).
		for _, arg := range e.Args[1:] {
			if _, ok := asValue(arg); !ok {
				return true
			}
		}
		return false
	case "regexp_matches":
		return bound || len(e.Args) != 2 || !plainPattern(e.Args[1])
	case "list_contains":
		// Not of a "NULL" that a row gives in the place of the list: DuckDB
		// converts it to a LIST, which counts as a conversion that can fail
		// (nullFails).
		if len(e.Args) == 0 {
			return false
		}
		_, constant := e.Args[0].(*plan.Const)
		return !constant && e.Args[0].Type().Kind == value.KindNull
	}
	if kinds, ok := timeParts[name]; ok {
		return len(e.Args) != 1 || !slices.Contains(kinds, e.Args[0].Type().Kind)
	}
	return !neverFails[name]
}

// asValue returns the value of e where the query has it as a value that is not
// NULL: a number or a text as it is written, and not what DuckDB would compute
// to one, as cast('1' as int).
func asValue(e plan.Expr) (value.Value, bool) {
	c, ok := e.(*plan.Const)
	if !ok || c.Value.IsNull() {
		return value.Value{}, false
	}
	return c.Value, true
}

// wholeIn reports whether the query has e as a whole number from lo to hi.
func wholeIn(e plan.Expr, lo, hi int64) bool {
	v, ok := asValue(e)
	if !ok || v.Kind() != value.KindInteger && v.Kind() != value.KindBigInt {
		return false
	}
	return lo <= v.Int64() && v.Int64() <= hi
}

// plainPattern reports whether e is a pattern of regexp_matches that DuckDB
// 2.0.1 does not run as a regular expression: characters that stand for
// themselves, with a ^ before them, a $ after them, or both. DuckDB looks for
// such a text with contains or LIKE, neither of which can fail
// (RegexOptimizationRule). With a ^ or a $, a % or a _ would mean something to
// LIKE, and the pattern stays one.
//
// Only the printable characters of ASCII count here. DuckDB decides about any
// other by each of its bytes with iscntrl of C, whose answer for a byte above
// 127 depends on the locale of the process.
func plainPattern(e plan.Expr) bool {
	v, ok := asValue(e)
	if !ok || v.Kind() != value.KindVarchar {
		return false
	}
	text := strings.TrimSuffix(strings.TrimPrefix(v.Str(), "^"), "$")
	anchored := len(text) != len(v.Str())
	if text == "" {
		return false
	}
	for _, r := range text {
		switch {
		case r < ' ' || r > '~', strings.ContainsRune(`\.+*?()|[]{}^$`, r), anchored && (r == '%' || r == '_'):
			return false
		}
	}
	return true
}

// prefixOf returns x where e is `left(x, n) = 'text'`, with either side first,
// written so in the query, and nil for any other comparison. DuckDB 2.0.1 makes
// a test of the first characters of x of it before it takes any condition into a
// query (StringPrefixRule), and such a test cannot fail, so e can fail only
// where x can. left can fail by itself: any other use of it stays where it is.
//
// The comparison has to be written around the call. Where the call comes into
// it later, as an item of an inner select list in the place of a column, DuckDB
// has no such test: `q = 'a'` goes through the list that has `left(x, 1) as q`,
// and no further (measured). Nor has it one in a side of HAVING for a call that
// is a key of GROUP BY, which want leaves out.
func prefixOf(e *plan.Compare) plan.Expr {
	if e.Op != plan.Eq {
		return nil
	}
	for _, sides := range [][2]plan.Expr{{e.Left, e.Right}, {e.Right, e.Left}} {
		call, ok := sides[0].(*plan.Call)
		if !ok || !isLeft(call) || len(call.Args) != 2 {
			continue
		}
		text, ok := asValue(sides[1])
		inside := e.Span.Offset <= call.Span.Offset && call.Span.End() <= e.Span.End()
		if ok && text.Kind() == value.KindVarchar && inside && wholeIn(call.Args[1], 0, lastPlace) {
			return call.Args[0]
		}
	}
	return nil
}

// isLeft reports whether e is a call of left.
func isLeft(e plan.Expr) bool {
	call, ok := e.(*plan.Call)
	return ok && call.Func.Name == "left"
}

// hasPrefixTest reports whether a comparison that prefixOf knows is among e and
// its operands.
func hasPrefixTest(e plan.Expr) bool {
	found := false
	var see func(x plan.Expr) plan.Expr
	see = func(x plan.Expr) plan.Expr {
		if c, ok := x.(*plan.Compare); ok && prefixOf(c) != nil {
			found = true
		}
		if !found {
			rebuilt(x, see)
		}
		return x
	}
	see(e)
	return found
}

// hasKind reports whether t is of the kind k, or a LIST or a MAP of such a type.
// A STRUCT with such a field is not one: its other fields are read as they are.
func hasKind(t value.Type, k value.Kind) bool {
	return hasType(t, func(t value.Type) bool { return t.Kind == k })
}

// maybeJSON reports whether t is a NULL that DuckDB may have as a JSON, or a
// LIST or a MAP of one: a NULL without the mark of a "NULL" in DuckDB
// (value.Type.NullInDuckDB). An object without a key in any row is a JSON in
// DuckDB too (value.Type.NoKeys).
func maybeJSON(t value.Type) bool {
	return hasType(t, func(t value.Type) bool { return t.Kind == value.KindNull && !t.NullInDuckDB || t.NoKeys() })
}

// hasType reports whether is holds for t, or for what a LIST or a MAP of the
// type t holds.
func hasType(t value.Type, is func(value.Type) bool) bool {
	switch {
	case is(t):
		return true
	case t.Kind == value.KindList:
		return hasType(*t.Elem, is)
	case t.Kind == value.KindMap:
		return hasType(*t.Key, is) || hasType(*t.Elem, is)
	}
	return false
}

// nullFails reports whether DuckDB 2.0.1 counts the conversion of a "NULL" to
// the type to as one that can fail, though no NULL fails to convert
// (CastCanThrow, measured): it does to a DECIMAL, to a TIMESTAMP with or without
// a zone, and to a LIST, a STRUCT or a MAP, where it asks no further what the
// value is. A condition that compares a column that is null in every row with a
// value of such a type therefore stays above a select list.
func nullFails(to value.Type) bool {
	switch to.Kind {
	case value.KindDecimal, value.KindTimestamp, value.KindTimestampTZ,
		value.KindList, value.KindStruct, value.KindMap:
		return true
	}
	return false
}

// castFails is BoundCastExpression::CastCanThrow of DuckDB 2.0.1 for the types
// that quern has. It reports true for the pairs that it does not decide.
func castFails(from, to value.Type, try bool) bool {
	switch {
	case from.Kind == value.KindJSON || to.Kind == value.KindJSON:
		return true
	case try || to.Kind == value.KindVarchar:
		return false
	case from.Kind == value.KindNull:
		return nullFails(to)
	case from.DoubleInDuckDB || to.DoubleInDuckDB:
		// A DOUBLE in DuckDB, whose conversions are not those of a HUGEINT.
		return true
	case from.Equal(to):
		return false
	}
	// The digits that every value of the type fits in (IntegerTypeDecimalDigits).
	digits := map[value.Kind]uint8{value.KindBoolean: 1, value.KindInteger: 10, value.KindBigInt: 19}
	switch to.Kind {
	case value.KindInteger:
		return from.Kind != value.KindBoolean
	case value.KindBigInt:
		return from.Kind != value.KindBoolean && from.Kind != value.KindInteger
	case value.KindHugeInt:
		return from.Kind != value.KindBoolean && from.Kind != value.KindInteger && from.Kind != value.KindBigInt
	case value.KindDouble:
		switch from.Kind {
		case value.KindBoolean, value.KindInteger, value.KindBigInt, value.KindDecimal:
			return false
		}
	case value.KindDecimal:
		if from.Kind == value.KindDecimal {
			return to.Scale < from.Scale || to.Width-to.Scale < from.Width-from.Scale
		}
		if n, ok := digits[from.Kind]; ok && from.Kind != value.KindBoolean {
			return to.Width-to.Scale < n
		}
	}
	return true
}
