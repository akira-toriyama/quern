package bind

import (
	"slices"

	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// This file says, for each operator of a query, what is asked of a row of it
// (plan.Node, Wanted): by the queries around it, where it is the table of
// another one, and by the sides of its own WHERE and HAVING that read no column.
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
//     where n is `v::int` (PushdownProjection).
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
//   - A query with an unnest in FROM, or with a query inside an expression in
//     its WHERE, lets nothing into the query that is its table: DuckDB numbers the
//     rows of that table first, with a window that no filter passes (measured).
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

// add takes the sides of the AND at the top of e. It leaves out a side with
// `= any`, with a query inside or with a lambda: DuckDB runs the first two as a
// join, and has no value for the third before it runs the query.
func (a asked) add(e plan.Expr) asked {
	for _, s := range sidesOfAnd(e) {
		switch {
		case foldable(s):
			a.always = append(a.always[:len(a.always):len(a.always)], s)
		case hasSubquery(s) || hasEqualsAny(s) || !readsRow(s):
		default:
			a.sides = append(a.sides[:len(a.sides):len(a.sides)], s)
		}
	}
	return a
}

// constants returns asked with the sides of the AND at the top of e that go
// everywhere.
func (a asked) constants(e plan.Expr) asked {
	return asked{always: a.none().add(e).always, sides: a.sides}
}

// safe are the sides of a that go everywhere, and those that cannot fail.
func (a asked) safe() asked {
	return a.with(func(s plan.Expr) bool { return !canFail(s) }, nil)
}

// with returns asked with each side as change makes it, without the sides for
// which keep is false. The sides of the AND that a changed side is are sides of
// their own, as in DuckDB (LogicalFilter::SplitPredicates).
func (a asked) with(keep func(plan.Expr) bool, change func(plan.Expr) plan.Expr) asked {
	out := asked{always: a.always}
	for _, s := range a.sides {
		if !keep(s) {
			continue
		}
		if change != nil {
			s = change(s)
		}
		out = out.add(s)
	}
	return out
}

// none are the sides of a that go everywhere.
func (a asked) none() asked { return asked{always: a.always} }

// and are the sides of a and those of b.
func (a asked) and(b asked) asked {
	return asked{always: slices.Concat(a.always, b.always), sides: slices.Concat(a.sides, b.sides)}
}

// want gives each operator of the query lv, and of the queries below it, what
// the queries around it ask of its rows. from is what they ask of the rows of
// the result of lv. It runs before the plans are joined (bindQuery), so a column
// of a Scan is still a column of the select list below.
//
// The WHERE and the HAVING of lv ask the query that is its table too. Their
// sides that read a column go there alone (own), and those that read none are
// asked from the filter that has them on down.
func (lv *level) want(from asked) {
	list, _ := selectList(lv.root)
	if lv.open || list == nil {
		return
	}
	a := from
	var own []plan.Expr
	n := list.Input
	if _, cut := lv.root.(*plan.Limit); cut {
		a = a.none()
	}
	if l, cut := n.(*plan.Limit); cut {
		a, n = a.none(), l.Input
	}
	// The select list, with the ORDER BY and the DISTINCT, which DuckDB computes
	// above it and quern below.
	inside := false
	a = a.with(func(s plan.Expr) bool {
		return !canFail(s) && readsOnly(s, func(c *plan.Column) bool { return !hasSubquery(list.Items[c.Index].Expr) })
	}, func(s plan.Expr) plan.Expr {
		return inPlace(s, func(c *plan.Column) plan.Expr { return list.Items[c.Index].Expr })
	})
	for _, item := range list.Items {
		inside = inside || hasSubquery(item.Expr)
	}
	list.Wanted = a.expr()
	if sort, ok := n.(*plan.Sort); ok {
		for _, key := range sort.Keys {
			inside = inside || hasSubquery(key.Expr)
		}
		sort.Wanted, n = a.expr(), sort.Input
	}
	if distinct, ok := n.(*plan.DistinctRows); ok {
		distinct.Wanted, n = a.expr(), distinct.Input
	}
	if inside {
		a = a.none()
	}
	if having, ok := n.(*plan.Filter); ok && !fromRows(having.Input) {
		a = a.constants(having.Cond)
		having.Wanted, n = a.expr(), having.Input
	}
	if agg, ok := n.(*plan.Aggregate); ok {
		groups := len(agg.Groups)
		a = a.with(func(s plan.Expr) bool {
			return readsOnly(s, func(c *plan.Column) bool { return c.Index < groups })
		}, func(s plan.Expr) plan.Expr {
			return inPlace(s, func(c *plan.Column) plan.Expr { return agg.Groups[c.Index] })
		})
		agg.Wanted, n = a.expr(), agg.Input
	}
	for {
		u, ok := n.(*plan.Unnest)
		if !ok || u.FromTable {
			break
		}
		width := len(u.Input.Columns())
		a = a.with(func(s plan.Expr) bool {
			return readsOnly(s, func(c *plan.Column) bool { return c.Index < width })
		}, nil)
		u.Wanted, n = a.expr(), u.Input
	}
	if where, ok := n.(*plan.Filter); ok {
		cond := where.Cond
		if where.Grouped != nil {
			cond = allOf(cond, where.Grouped)
		}
		a = a.constants(cond)
		switch {
		case hasSubquery(cond) && hasEqualsAny(cond):
			a = a.none()
			where.Wanted = a.expr()
		case hasSubquery(cond):
			where.Wanted = a.safe().expr()
			a = a.none()
		case hasEqualsAny(cond):
			where.Wanted = a.expr()
			a, own = a.none(), asked{}.add(cond).sides
		default:
			where.Wanted = a.expr()
			own = asked{}.add(cond).sides
		}
		n = where.Input
	}
	for {
		u, ok := n.(*plan.Unnest)
		if !ok {
			break
		}
		a, own = a.none(), nil
		u.Wanted, n = a.expr(), u.Input
	}
	if lv.table != nil {
		lv.table.want(a.and(asked{sides: own}))
	}
}

// sidesOfAnd returns the sides of the AND at the top of e, in their order, or e.
func sidesOfAnd(e plan.Expr) []plan.Expr {
	if logic, ok := e.(*plan.Logic); ok && logic.Op == plan.And {
		return append(sidesOfAnd(logic.Left), sidesOfAnd(logic.Right)...)
	}
	return []plan.Expr{e}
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
// (ScalarFunction::SetFallible), among those that quern has. A call of any other
// function counts as one that can fail.
var neverFails = map[string]bool{
	"coalesce": true,
	"lower":    true, "upper": true, "trim": true, "ltrim": true, "rtrim": true,
	"length": true, "len": true,
	"starts_with": true, "ends_with": true, "contains": true,
	"list_contains": true,
	"try_strptime":  true,
}

// canFail reports whether DuckDB 2.0.1 counts e as an expression that can stop
// the query in a row (Expression::CanThrow), which it then does not take through
// a select list. It reports true wherever that is not known.
//
// A conversion can fail unless every value of its type has one in the other
// (BoundCastExpression::CastCanThrow): TRY_CAST, to VARCHAR, and to a wider type
// of numbers cannot. A part that reads no column cannot either: DuckDB has its
// value before it looks. If the part has none, the side stays where it is, which
// the executor finds out (exec/wanted.go).
//
// A value that DuckDB has as a JSON can fail wherever it is used: DuckDB
// converts it first, and its JSON is a type of an extension, of whose
// conversions it knows nothing. That is a JSON of quern, and also a place that
// is null or an empty list in every row, which quern has as a NULL.
func canFail(e plan.Expr) bool {
	t := e.Type()
	if hasKind(t, value.KindJSON) {
		return true
	}
	if foldable(e) {
		return false
	}
	if hasKind(t, value.KindNull) {
		return true
	}
	fails := false
	operands := func() bool {
		rebuilt(e, func(x plan.Expr) plan.Expr {
			fails = fails || canFail(x)
			return x
		})
		return fails
	}
	switch e := e.(type) {
	case *plan.Column, *plan.Const, *plan.Param:
		return false
	case *plan.Cast:
		return castFails(e.X.Type(), e.To, e.Try) || operands()
	case *plan.Compare:
		return e.Mixed || operands()
	case *plan.In:
		return e.Mixed || operands()
	case *plan.Logic, *plan.Not, *plan.IsNull, *plan.IsBool, *plan.Field:
		return operands()
	case *plan.Element:
		// An element of a text can fail, and one of a list is NULL out of range.
		return e.X.Type().Kind != value.KindList || operands()
	case *plan.Like:
		return e.Escape != nil || operands()
	case *plan.Call:
		return !neverFails[e.Func.Name] || operands()
	}
	// A slice, `= any`, a query inside, a lambda.
	return true
}

// hasKind reports whether t is of the kind k, or a LIST or a MAP of such a type.
// A STRUCT with such a field is not one: its other fields are read as they are.
func hasKind(t value.Type, k value.Kind) bool {
	switch t.Kind {
	case k:
		return true
	case value.KindList:
		return hasKind(*t.Elem, k)
	case value.KindMap:
		return hasKind(*t.Key, k) || hasKind(*t.Elem, k)
	}
	return false
}

// castFails is BoundCastExpression::CastCanThrow of DuckDB 2.0.1 for the types
// that quern has. It reports true for the pairs that it does not decide.
func castFails(from, to value.Type, try bool) bool {
	switch {
	case from.Kind == value.KindJSON || to.Kind == value.KindJSON:
		return true
	case try || to.Kind == value.KindVarchar || from.Kind == value.KindNull:
		return false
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
