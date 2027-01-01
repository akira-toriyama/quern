package gen

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/akira-toriyama/quern/internal/diag"
)

// This file makes the SQL of stage 3 of docs/design.md that opens a list:
// unnest in FROM and in the select list, GROUP BY of an unnest, slices, and IN
// with a list.

// opened is a table of FROM after the input: `, unnest(tags) as u(elem)`, or `,
// json_each(meta) as j(jk, jv, jt)`.
type opened struct {
	// call is unnest(list), and its form for DuckDB.
	call *node
	// elem is the column that it adds, as a select list reads it. Of a
	// json_each, it is the column value, and each has the other two.
	elem *node
	each *eachTable
	// table and column are its names. alias is how the query writes them.
	table, column string
	alias         aliasForm
	join          joinForm
	lateral       bool
	// ties says that a list that it opens holds two numbers that tie and print
	// otherwise (tiesInPrint).
	ties bool
}

type aliasForm uint8

const (
	asTableAndColumn aliasForm = iota // as u(elem)
	tableAndColumn                    // u(elem)
	asColumn                          // as elem: the table and the column are elem
	noAlias                           // both are unnest
	asTable                           // as j, of a json_each: the columns are key, value and type
)

type joinForm uint8

const (
	comma joinForm = iota
	crossJoin
	joinOnTrue
	innerJoinOnTrue
	leftJoin
	leftOuterJoin
)

// outer says that the join keeps a row whose list has no element.
func (j joinForm) outer() bool { return j == leftJoin || j == leftOuterJoin }

// sql writes the table, with the words of the query in capitals if upper is set.
func (o *opened) sql(upper, forDuckDB bool, rows []value) string {
	word := func(s string) string {
		if upper {
			return strings.ToUpper(s)
		}
		return s
	}
	call := o.call.sql(primaryLevel, forDuckDB)
	// DuckDB gets a query for a json_each (eachCall), which reads the row.
	if forDuckDB && o.each != nil {
		call = o.each.inDuckDB(o.call, rows)
	}
	if o.lateral || forDuckDB && o.each != nil {
		call = word("lateral ") + call
	}
	switch {
	case o.each == nil:
	case o.alias == asTableAndColumn || o.alias == tableAndColumn:
		as := " "
		if o.alias == asTableAndColumn {
			as = word(" as ")
		}
		call += as + name(o.table) + "(" + name(o.each.keyColumn) + ", " + name(o.column) + ", " + name(o.each.typeColumn) + ")"
	case o.alias == asTable || forDuckDB:
		call += word(" as ") + name(o.table)
	}
	switch o.alias {
	case asTable:
	case asTableAndColumn:
		if o.each != nil {
			break
		}
		call += word(" as ") + name(o.table) + "(" + name(o.column) + ")"
	case tableAndColumn:
		if o.each != nil {
			break
		}
		call += " " + name(o.table) + "(" + name(o.column) + ")"
	case asColumn:
		call += word(" as ") + name(o.column)
	}
	switch o.join {
	case comma:
		return ", " + call
	case crossJoin:
		return word(" cross join ") + call
	case joinOnTrue:
		return word(" join ") + call + word(" on true")
	case innerJoinOnTrue:
		return word(" inner join ") + call + word(" on true")
	case leftJoin:
		return word(" left join ") + call + word(" on true")
	}
	return word(" left outer join ") + call + word(" on true")
}

// The names of the tables and columns that unnest adds. No key of keyNames, alias
// of aliases or field of objectOf has them.
var (
	unnestTables  = []string{"u", "w", "v"}
	unnestColumns = []string{"elem", "part", "piece"}
)

// opens reports that o is a list that unnest can open: a place that is a list,
// or that is null in every row.
func opens(o operand) bool {
	return o.node.place && !o.node.alias && (o.kind() == kList || o.kind() == kNull)
}

// elements are the values that unnest makes of a list with these values. outer
// adds a NULL for a list without an element.
func elements(values []value, outer bool) []value {
	var out []value
	for _, v := range values {
		out = append(out, v.list...)
		if outer && len(v.list) == 0 {
			out = append(out, null)
		}
	}
	return out
}

// elemType is the type of the elements of a list of type t.
func elemType(t *typ) *typ {
	if t.kind == kList {
		return t.elem
	}
	return scalar(kNull)
}

// unnestCall is unnest(list), or unlist(list) if unlist is set. In FROM, DuckDB
// refuses a NULL (D-010) and the place of an empty object (D-009), for which an
// empty list has quern's result. DuckDB reads the elements of a list that is
// empty in every row as JSON (D-009): its form makes them NULLs, as quern does.
// DuckDB reads `user` in FROM as the user of the session (D-021).
func (g *maker) unnestCall(list *node, inFrom, unlist bool) *node {
	f := "unnest"
	if unlist {
		f = "unlist"
	}
	if inFrom {
		list = list.change(g.qualifyUser)
	}
	n := call(elemType(list.typ), f+"({0})", list)
	switch {
	case list.typ.kind == kNull && inFrom && list.duck == "null":
		n.inDuckDB("D-009", f+"([])")
	case list.typ.kind == kNull && inFrom:
		n.inDuckDB("D-010", f+"([])")
	case list.typ.kind == kList && list.typ.elem.kind == kNull:
		n.inDuckDB("D-009", f+"(list_transform({0}, lambda e: null))")
	}
	return n
}

// slices are the slices that a list or a text is cut to, and what they keep.
var sliceForms = []struct {
	form     string
	from, to int // from 1, or from the end if negative; 0 for the end
}{
	{"[2:3]", 2, 3}, {"[2:]", 2, 0}, {"[:-2]", 1, -2}, {"[1:2]", 1, 2}, {"[-2:]", -2, 0},
}

// cut returns the part of v from the element from up to the element to, both
// included, as DuckDB does. A NULL stays NULL.
func cut(v value, from, to int) value {
	var n int
	switch v.kind {
	case listValue:
		n = len(v.list)
	case stringValue:
		n = len([]rune(v.text))
	default:
		return null
	}
	at := func(i int) int {
		if i < 0 {
			return i + n + 1
		}
		return i
	}
	start, end := max(at(from), 1), min(at(to), n)
	if to == 0 {
		end = n
	}
	if v.kind == listValue {
		if start > end {
			return list()
		}
		return list(v.list[start-1 : end]...)
	}
	if start > end {
		return text("")
	}
	return text(string([]rune(v.text)[start-1 : end]))
}

// slice cuts a list or a text.
func (g *maker) slice(o operand) operand {
	s := oneOf(g.r, sliceForms)
	var values []value
	for _, v := range o.values {
		values = append(values, cut(v, s.from, s.to))
	}
	inner := o.node
	if strings.Contains(inner.form, "::") {
		// DuckDB reads x::varchar[2:3] as a cast to a type of lists.
		copied := *inner
		copied.extra = true
		inner = &copied
	}
	t := o.node.typ
	if t.kind == kText {
		// A part of a number in a text can be '', which is no number.
		t = &typ{kind: kText, numeric: t.numeric && len(values) > 0 && allDigits(values)}
	}
	return operand{node: op(primaryLevel, t, "{0}"+s.form, []int{primaryLevel}, inner), values: values, column: o.column}
}

// sliceable reports that a slice of o is a list or a text for both. DuckDB reads
// a list that is empty in every row as JSON (D-009), and quern an element of a
// column of nulls as a NULL.
func sliceable(o operand) bool {
	return o.kind() == kText && !nullElement(o.node) || o.kind() == kList && o.node.typ.elem.kind != kNull
}

// fromUnnests adds tables of unnest to FROM, and their columns to the scope. Two
// keys that differ only in case make * a list of columns for DuckDB, which has no
// room for them.
func (g *maker) fromUnnests(q *query) {
	if g.stage < 3 || twins(g.cols) || !chance(g.r, 0.22) {
		return
	}
	tables, columns := g.r.Perm(len(unnestTables)), g.r.Perm(len(unnestColumns))
	// The aliases first: a table of `as elem` has a column unnest too, which
	// makes unnest of a table without an alias need its table.
	var forms []aliasForm
	for range oneOf(g.r, []int{1, 1, 1, 1, 2, 2, 3}) {
		switch n := g.r.IntN(10); {
		case n < 6:
			forms = append(forms, asTableAndColumn)
		case n < 7:
			forms = append(forms, tableAndColumn)
		case n < 9 || slices.Contains(forms, noAlias):
			forms = append(forms, asColumn)
		default:
			forms = append(forms, noAlias)
		}
	}
	ambiguous := slices.Contains(forms, noAlias) && slices.Contains(forms, asColumn)
	for i, form := range forms {
		o, ok := g.find(opens)
		if !ok {
			return
		}
		if o.kind() == kList && sliceable(o) && chance(g.r, 0.1) {
			o = g.slice(o)
		}
		u := &opened{call: g.unnestCall(o.node, true, false), table: unnestTables[tables[i]], column: unnestColumns[columns[i]], alias: form}
		u.join = oneOf(g.r, []joinForm{comma, comma, comma, comma, comma, crossJoin, crossJoin, joinOnTrue, innerJoinOnTrue, leftJoin, leftJoin, leftJoin, leftOuterJoin})
		u.lateral = chance(g.r, 0.1)
		switch form {
		case asColumn:
			u.table = u.column
		case noAlias:
			u.table, u.column = "unnest", "unnest"
		}
		elem := name(u.column)
		if chance(g.r, 0.15) || form == noAlias && ambiguous {
			elem = name(u.table) + "." + elem
		}
		u.elem = leaf(elemType(o.node.typ), elem)
		u.elem.reads, u.elem.place = u.column, true
		u.ties = tiesInPrint(o.values)
		q.from = append(q.from, u)
		g.from = q.from
		var of func([]value) []value
		if o.of != nil {
			of = func(rows []value) []value { return elements(o.of(rows), u.join.outer()) }
		}
		g.expand(operand{node: u.elem, values: elements(o.values, u.join.outer()), column: u.column, of: of}, 2, &g.scope)
	}
}

// unnestItem is an item that opens a list in the select list: unnest(tags),
// unlist(tags), or a field of the elements, unnest(steps).text.
func (g *maker) unnestItem() (item, bool) {
	o, ok := g.find(opens)
	if !ok || g.asked {
		return item{}, false
	}
	g.opened = true
	if o.kind() == kList && sliceable(o) && chance(g.r, 0.1) {
		o = g.slice(o)
	}
	n := g.unnestCall(o.node, false, chance(g.r, 0.15))
	n.opens = true
	if t := n.typ; t.kind == kStruct && len(t.fields) > 0 && chance(g.r, 0.5) {
		f := oneOf(g.r, t.fields)
		n = op(primaryLevel, f.typ, "{0}."+name(f.name), []int{primaryLevel}, n)
	}
	return item{expr: n}, true
}

// opened reports that n holds an unnest of the select list.
func (n *node) opened() bool {
	return !n.all(func(n *node) bool { return !n.opens })
}

// opensItems reports that the select list opens a list.
func (q *query) opensItems() bool {
	return slices.ContainsFunc(q.items, func(it item) bool { return !it.star && it.expr.opened() })
}

// unnests reports that the query opens a list, in FROM or in the select list.
func (q *query) unnests() bool { return len(q.from) > 0 || q.opensItems() }

// rowKeys are the keys that tell the rows of FROM apart: the unique key, the
// element of each unnest, and the key of each json_each. ok is false if an
// element is of a type that sorts otherwise in DuckDB, or not at all, or if two
// elements of one list tie and print otherwise (tiesInPrint).
func (g *maker) rowKeys() (keys []*node, ok bool) {
	keys = []*node{operandNamed(g.rows, g.key)}
	for _, u := range g.from {
		if !sortable(u.rowKey()) || u.ties {
			return nil, false
		}
		keys = append(keys, u.rowKey())
	}
	return keys, true
}

// settlers are the keys with which ORDER BY ends, so that no two rows of the
// result tie: those of rowKeys, and the alias of each unnest of the select list.
// ok is false if there are no such keys: then the query has no ORDER BY and no
// LIMIT.
func (g *maker) settlers(q *query) (keys []*node, ok bool) {
	keys, ok = g.rowKeys()
	if !ok {
		return nil, false
	}
	for _, it := range q.items {
		if it.star || !it.expr.opened() {
			continue
		}
		if it.alias == "" || it.expr.typ.kind == kMixed || !it.expr.typ.plain() {
			return nil, false
		}
		keys = append(keys, aliasKey(it))
	}
	return keys, true
}

// aliasKey is the alias of an item as a key of ORDER BY, which reads the item.
func aliasKey(it item) *node {
	n := leaf(it.expr.typ, name(it.alias))
	n.reads, n.alias = it.alias, true
	return n
}

// groupedUnnest makes the item of a query with groups that opens a list in the
// select list, which GROUP BY names: `select unnest(tags) as tag, count(*) from
// stdin group by tag`. Its elements are scalars, which ORDER BY can sort.
func (g *maker) groupedUnnest() (item, bool) {
	o, ok := g.find(func(o operand) bool {
		return opens(o) && o.kind() == kList && isScalar(o.node.typ.elem.kind) && o.node.typ.elem.kind != kNull
	})
	if !ok || g.asked {
		return item{}, false
	}
	g.opened = true
	unlist := chance(g.r, 0.1)
	n := g.unnestCall(o.node, false, unlist)
	n.opens = true
	if !unlist {
		g.unnested = o.node
	}
	return item{expr: n, alias: oneOf(g.r, []string{"tag", "each", "elem_k"})}, true
}

// Unnested checks each warning rows-dropped-by-unnest about the last UNNEST of
// FROM: the query with LEFT JOIN … ON TRUE in the place of its join has that many
// more rows. It leaves LIMIT and OFFSET out, and the queries in which a row of the
// input does not count once for each element: of groups, of distinct rows, and
// with an unnest in the select list. An UNNEST before the last one is left out
// too: the rows that the LEFT JOIN brings back are opened again after it.
// warnings is how many it checked, and 0 if quern does not run the query.
func Unnested(engine Engine, c *Case) (problem string, warnings int) {
	q := c.query
	if len(q.from) == 0 || c.Error != "" || c.Failing() != "" || q.folds() || q.opensItems() || q.from[len(q.from)-1].join.outer() {
		return "", 0
	}
	plain := c.with(func(q *query) { q.limit, q.offset = "", "" })
	sql := plain.SQL()
	last := q.from[len(q.from)-1]
	at := strings.LastIndex(sql, last.call.sql(primaryLevel, false))
	before, given := engine(strings.NewReader(c.Input()), sql)
	if before.Kind != "" || before.Broken != "" {
		return "", 0
	}
	for _, w := range given {
		if w.Kind != diag.RowsDroppedByUnnest || w.Span == nil || w.Span.Offset != at {
			continue
		}
		warnings++
		kept := plain.with(func(q *query) {
			q.from = slices.Clone(q.from)
			left := *last
			left.join = leftJoin
			q.from[len(q.from)-1] = &left
		})
		after, _ := engine(strings.NewReader(c.Input()), kept.SQL())
		if after.Kind != "" || after.Broken != "" {
			return fmt.Sprintf("the query with left join does not run\n    %s\n    %s%s", kept.SQL(), after.Stderr, after.Broken), warnings
		}
		if more := len(after.Rows) - len(before.Rows); more != w.Rows {
			return fmt.Sprintf("a warning about unnest counts %d rows, and the query with left join has %d more\n    %s\n    %s", w.Rows, more, sql, kept.SQL()), warnings
		}
	}
	return "", warnings
}

// tiesInPrint reports that one of the lists holds two numbers that compare as
// equal and print otherwise, which only 0 and -0.0 do. They tie in an ORDER BY,
// where quern keeps the order of the input and DuckDB may not after an unnest of
// FROM of an expression (D-007). string_agg shows it: seed 20270105 made such a
// case (83642) of 100,000, `string_agg(coalesce(piece, -0.0), ', ' order by id,
// piece)` after `cross join unnest(done[-2:]) as w(piece)` of `[0, -0.0]`, where
// DuckDB gave "-0.0, 0.0" and quern "0.0, -0.0" (measured with DuckDB 2.0.1).
func tiesInPrint(lists []value) bool {
	for _, l := range lists {
		plus, minus := false, false
		for _, e := range l.list {
			if f, err := strconv.ParseFloat(e.text, 64); e.kind == numberValue && err == nil && f == 0 {
				plus, minus = plus || !math.Signbit(f), minus || math.Signbit(f)
			}
		}
		if plus && minus {
			return true
		}
	}
	return false
}
