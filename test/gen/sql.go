package gen

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/akira-toriyama/quern/internal/keyword"
)

// The levels of an expression, the loosest first, as in internal/parse/expr.go. A
// node is written in parentheses where its level is lower than its place asks for.
const (
	anyLevel = iota
	orLevel
	andLevel
	notLevel
	testLevel
	distinctLevel
	comparisonLevel
	memberLevel
	anyOfLevel
	signLevel
	primaryLevel
)

// node is an expression. Nodes are never changed: a smaller expression is a new
// tree that shares what stays.
type node struct {
	level int
	typ   *typ
	// form is the SQL with {0} for the first operand, and {1+} for the second one
	// and all after it, separated by commas.
	form string
	// duck is the form for DuckDB if it differs, because of the listed difference
	// diff.
	duck string
	diff string
	kids []*node
	// slots are the levels that the operands need. The last one stands for all that
	// follow.
	slots []int
	// extra writes parentheses that the node does not need.
	extra bool
	// reads is the key of the input that the node names, or "".
	reads string
	// place says that the node is a column of the input, a field or an element of
	// one, or an alias of such a node. Its type is then the one that quern inferred
	// from the values, which is where D-022 applies.
	place bool
	// fails names the form of a node that holds a conversion without a value for
	// some row, or for every row, such as cast('zz' as date). It is "" for any other
	// node. Whether a query stops at the conversion is up to which rows it is
	// computed for.
	fails string
	// old says that the node is a time that can be before the clocks of today in
	// the time zones of the generator (dateTrunc), or an alias of an item that
	// holds one, or a column of a query in FROM that holds one.
	old bool
	// folds says that the node is an aggregate, such as count(*): a call that
	// folds the rows of a group into one value. call is what made it.
	folds bool
	call  *aggCall
	// alias says that the node is the alias of an item.
	alias bool
	// opens says that the node is an unnest of the select list.
	opens bool
	// subquery is the FROM and the WHERE of the query, if the node is a query
	// inside an expression: exists (select … from unnest(tags) …), or (select …
	// from unnest(tags) …).
	subquery *listQuery
	// picks is what a lambda or a list comprehension reads, if the node is one:
	// list_filter(tags, lambda x: …), list_transform(…) or [… for x in tags].
	picks *lambdaPick
}

var placeholder = regexp.MustCompile(`\{(\d)(\+?)\}`)

// sql writes the node for a place of the given level.
func (n *node) sql(level int, forDuckDB bool) string {
	form := n.form
	if forDuckDB && n.duck != "" {
		form = n.duck
	}
	if len(n.kids) > 0 {
		form = placeholder.ReplaceAllStringFunc(form, func(p string) string {
			i := int(p[1] - '0')
			if p[2] != '+' {
				return n.operand(i, forDuckDB)
			}
			var rest []string
			for ; i < len(n.kids); i++ {
				rest = append(rest, n.operand(i, forDuckDB))
			}
			return strings.Join(rest, ", ")
		})
	}
	if n.level < level || n.extra {
		return "(" + form + ")"
	}
	return form
}

func (n *node) operand(i int, forDuckDB bool) string {
	slot := anyLevel
	if len(n.slots) > 0 {
		slot = n.slots[min(i, len(n.slots)-1)]
	}
	return n.kids[i].sql(slot, forDuckDB)
}

// all yields the node and everything below it.
func (n *node) all(yield func(*node) bool) bool {
	if n == nil {
		return true
	}
	if !yield(n) {
		return false
	}
	for _, kid := range n.kids {
		if !kid.all(yield) {
			return false
		}
	}
	return true
}

// differs reports that DuckDB needs another form somewhere in n.
func (n *node) differs() bool {
	return !n.all(func(n *node) bool { return n.duck == "" })
}

// holdsOld reports that n is or holds a time that can be before the clocks of
// today (node.old).
func (n *node) holdsOld() bool {
	return !n.all(func(n *node) bool { return !n.old })
}

// fixed reports that n is a constant in the form for DuckDB: it reads no column,
// alias or aggregate there. A listed difference can make the word null of a
// place, and a NULL of a type of a call (nullOf).
// The element of a lambda or a list comprehension, and its place, are no column:
// a pick of a list that is a constant is one too, as `list_filter(null, lambda
// x: x.owner = 'a')`, unless its body reads the row.
func (n *node) fixed() bool { return n.fixedBeside(nil) }

// fixedBeside is fixed, where the names in params are those of the elements and
// places of the picks around n.
func (n *node) fixedBeside(params []string) bool {
	switch {
	case isNull(n.duck):
		return true
	case n.reads != "" && !slices.Contains(params, n.reads) || n.folds || n.alias:
		return false
	case n.picks != nil:
		// The first operand is the list, which is outside the body.
		inner := append(slices.Clone(params), n.picks.element, n.picks.place)
		return n.kids[0].fixedBeside(params) && !slices.ContainsFunc(n.kids[1:], func(kid *node) bool { return !kid.fixedBeside(inner) })
	}
	return !slices.ContainsFunc(n.kids, func(kid *node) bool { return !kid.fixedBeside(params) })
}

// foldsNoColumn reports that n holds an aggregate that reads no column in the
// form for DuckDB: count(*), or one of a value that a listed difference makes
// the word null, as min(null) of min(date_trunc('epoch', nc)) (D-010), and
// max(null) or max(cast(null as bigint)) (nullOf). DuckDB 2.0.1 reads `x = any(l)` as `x = any((select
// unnest(l)))`, and an aggregate that reads no column belongs to that query: it
// folds the one row of the query, for each row of the input. So `3 =
// any(min(null))` gives a row for each row, without GROUP BY, and
// `'2' = any(string_split(count(*)::varchar, ','))` is false of two rows
// (measured). quern folds the rows of the query. No listed difference counts a
// wrong answer of DuckDB, so the generator makes no `= any(…)` of such a list.
// An aggregate of a column, as min(nc), is one of the query in DuckDB too.
func (n *node) foldsNoColumn() bool {
	switch {
	case strings.HasPrefix(n.duck, "max(") && isNull(strings.TrimSuffix(n.duck[len("max("):], ")")):
		return true
	case n.duck != "" && !placeholder.MatchString(n.duck):
		return false
	case n.folds:
		return !slices.ContainsFunc(n.kids, func(kid *node) bool { return !kid.fixed() })
	}
	return slices.ContainsFunc(n.kids, (*node).foldsNoColumn)
}

// aliased reports that an alias is in n.
func (n *node) aliased() bool {
	return !n.all(func(n *node) bool { return !n.alias })
}

// aggregated reports that n holds an aggregate.
func (n *node) aggregated() bool {
	return !n.all(func(n *node) bool { return !n.folds })
}

// asks reports that n tests a list with `= any(…)`, which is a subquery to DuckDB,
// or holds a query inside an expression.
func (n *node) asks() bool {
	return !n.all(func(n *node) bool { return n.subquery == nil && !strings.Contains(n.form, "= any(") })
}

// asksFor reports that the list of a `= any(…)` in n reads one of the columns
// outside an aggregate. DuckDB reads that list in a subquery.
func (n *node) asksFor(columns []string) bool {
	return len(columns) > 0 && n.asksReading(func(name string) bool { return slices.Contains(columns, name) })
}

// asksAColumn reports that the list of a `= any(…)` in n reads any column
// outside an aggregate, which DuckDB then reads in a subquery.
func (n *node) asksAColumn() bool {
	return n.asksReading(func(name string) bool { return name != "" })
}

// asksReading reports that the list of a `= any(…)` in n reads a column whose
// name column takes, outside an aggregate.
func (n *node) asksReading(column func(name string) bool) bool {
	if n.folds {
		return false
	}
	if at := strings.Index(n.form, "= any({"); at >= 0 && readsOutside(n.kids[n.form[at+7]-'0'], column) {
		return true
	}
	return slices.ContainsFunc(n.kids, func(kid *node) bool { return kid.asksReading(column) })
}

// readsOutside reports that n reads a column whose name column takes, outside an
// aggregate.
func readsOutside(n *node, column func(name string) bool) bool {
	switch {
	case n.folds:
		return false
	case column(n.reads):
		return true
	}
	return slices.ContainsFunc(n.kids, func(kid *node) bool { return readsOutside(kid, column) })
}

// respelled reports that n is a column written in another case than its key,
// such as MARKS for marks. DuckDB gives an item of such a column the key as its
// alias.
func (n *node) respelled() bool {
	return len(n.kids) == 0 && n.reads != "" && n.form != n.reads && strings.EqualFold(n.form, n.reads)
}

// change returns a tree in which each node is what the function makes of it.
func (n *node) change(f func(*node) *node) *node {
	kids := make([]*node, len(n.kids))
	for i, kid := range n.kids {
		kids[i] = kid.change(f)
	}
	if !slices.Equal(kids, n.kids) {
		changed := *n
		changed.kids = kids
		n = &changed
	}
	return f(n)
}

// smaller returns the trees that are one step smaller than n.
func (n *node) smaller() []*node {
	if n == nil {
		return nil
	}
	var out []*node
	for _, kid := range n.kids {
		if kid.typ.equal(n.typ) {
			out = append(out, kid)
		}
	}
	if n.extra {
		plain := *n
		plain.extra = false
		out = append(out, &plain)
	}
	out = append(out, n.plainer()...)
	out = append(out, n.plainerPick()...)
	if first := n.firstOfMany(); first >= 0 {
		for i := first; i < len(n.kids) && len(n.kids) > first+1; i++ {
			fewer := *n
			fewer.kids = slices.Delete(slices.Clone(n.kids), i, i+1)
			out = append(out, &fewer)
		}
	}
	for i, kid := range n.kids {
		for _, less := range kid.smaller() {
			changed := *n
			changed.kids = slices.Clone(n.kids)
			changed.kids[i] = less
			out = append(out, &changed)
		}
	}
	return out
}

// firstOfMany returns the number of the first operand that the node can lose:
// the one that `{n+}` names in the form, or in the form for DuckDB if that one
// comes later. It is -1 if the node has no such operand.
func (n *node) firstOfMany() int {
	first := -1
	for _, form := range []string{n.form, n.duck} {
		if at := strings.Index(form, "+}"); at > 0 {
			first = max(first, int(form[at-1]-'0'))
		}
	}
	return first
}

// item is an entry of the select list: an expression, or * without some columns.
type item struct {
	expr  *node
	alias string
	// bare writes the alias without AS.
	bare    bool
	star    bool
	exclude []string
}

// order is an entry of ORDER BY.
type order struct {
	expr *node
	// value is what expr stands for if it is an alias or a number, or else expr.
	value *node
	tail  string // desc, nulls first
}

// groupKey is a key of GROUP BY.
type groupKey struct {
	expr *node
	// item is the number of the item, from 0, that GROUP BY names by its number,
	// or by its alias if byAlias is set. It is -1 for the expression itself.
	item    int
	byAlias bool
}

// query is one SELECT over the input.
type query struct {
	items []item
	where *node
	// order ends with keys that settle the order of the rows, or is empty: the
	// unique key, or else the keys of GROUP BY. settle is how many such keys
	// order ends with.
	order  []order
	settle int
	// orderAll writes ORDER BY ALL, with the tail orderTail, in the place of
	// order. The select list then settles the order of the rows.
	orderAll  bool
	orderTail string
	// distinct is SELECT DISTINCT.
	distinct bool
	// grouped says that the query folds its rows into groups: it has a GROUP BY,
	// or an aggregate in its select list. group are the keys of GROUP BY, which
	// groupAll writes as ALL. having is HAVING, or nil.
	grouped       bool
	group         []groupKey
	groupAll      bool
	having        *node
	limit, offset string
	// table is the alias of the input, or "". from are the tables of unnest
	// after it.
	table string
	from  []*opened
	// source is the table that FROM reads in the place of the input, or nil.
	// with are the queries of WITH in front of the query.
	source *fromQuery
	with   []*withQuery
	// fromFirst puts FROM in front of SELECT.
	fromFirst bool
	// comma ends the select list with a comma.
	comma bool
	upper bool
}

// clause joins the words of a query and spells its keywords.
type clause struct {
	upper bool
	text  strings.Builder
}

func (c *clause) word(words string) { c.raw(c.spell(words)) }

// spell writes keywords in capitals if the query has them so.
func (c *clause) spell(words string) string {
	if c.upper {
		return strings.ToUpper(words)
	}
	return words
}

// tableColumns writes the names of the columns of a table, (a, b), or "".
func tableColumns(columns []string) string {
	if len(columns) == 0 {
		return ""
	}
	var out []string
	for _, c := range columns {
		out = append(out, name(c))
	}
	return "(" + strings.Join(out, ", ") + ")"
}

func (c *clause) raw(text string) {
	if c.text.Len() > 0 {
		c.text.WriteByte(' ')
	}
	c.text.WriteString(text)
}

// sql writes the query for quern, or the one that has its result in DuckDB.
func (c *Case) sql(forDuckDB bool) string { return c.write(c.query, forDuckDB) }

// write writes q, the query of the case or a query inside it.
func (c *Case) write(q *query, forDuckDB bool) string {
	w := &clause{upper: q.upper}
	if len(q.with) > 0 {
		w.word("with")
		var parts []string
		for _, wq := range q.with {
			part := name(wq.name) + tableColumns(wq.columns) + w.spell(" as ")
			if wq.notMaterialized {
				part += w.spell("not materialized ")
			}
			parts = append(parts, part+"("+c.write(wq.query, forDuckDB)+")")
		}
		w.raw(strings.Join(parts, ", "))
	}
	from := func() {
		w.word("from")
		w.raw(c.from(q, forDuckDB))
	}
	if q.fromFirst {
		from()
	}
	w.word("select")
	if q.distinct {
		w.word("distinct")
	}
	var items []string
	for _, it := range q.items {
		items = append(items, c.item(it, forDuckDB))
	}
	list := strings.Join(items, ", ")
	if q.comma && !q.fromFirst {
		list += ","
	}
	w.raw(list)
	if !q.fromFirst {
		from()
	}
	if q.where != nil {
		w.word("where")
		w.raw(q.where.sql(anyLevel, forDuckDB))
	}
	keys := q.groupBy(forDuckDB)
	if keys != "" {
		w.word("group by")
		w.raw(keys)
	}
	if q.having != nil {
		w.word("having")
		w.raw(q.having.sql(anyLevel, forDuckDB))
	}
	if q.orderAll {
		w.word("order by all")
		if q.orderTail != "" {
			w.word(q.orderTail)
		}
	}
	if keys := q.keys(forDuckDB); len(keys) > 0 {
		w.word("order by")
		w.raw(strings.Join(keys, ", "))
	}
	if q.limit != "" {
		w.word("limit")
		w.raw(q.limit)
	}
	if q.offset != "" {
		w.word("offset")
		w.raw(q.offset)
	}
	return w.text.String()
}

// groupBy writes the keys of GROUP BY, or "" if there are none.
func (q *query) groupBy(forDuckDB bool) string {
	if q.groupAll {
		if q.upper {
			return "ALL"
		}
		return "all"
	}
	if len(q.group) == 0 {
		return ""
	}
	var keys []string
	for _, k := range q.group {
		switch {
		case k.item < 0:
			keys = append(keys, k.expr.sql(anyLevel, forDuckDB))
		case k.byAlias:
			keys = append(keys, name(q.items[k.item].alias))
		default:
			keys = append(keys, itoa(k.item+1))
		}
	}
	return strings.Join(keys, ", ")
}

func (q *query) keys(forDuckDB bool) []string {
	var keys []string
	for _, o := range q.order {
		exprs := []string{o.expr.sql(anyLevel, forDuckDB)}
		if forDuckDB && o.value.typ.kind == kMixed {
			exprs = mixedKeys(o.value.sql(primaryLevel, true))
		}
		if forDuckDB && strings.Trim(exprs[0], "()") == "null" {
			// DuckDB refuses a constant, and it orders nothing.
			continue
		}
		for _, e := range exprs {
			keys = append(keys, strings.TrimSpace(e+" "+o.tail))
		}
	}
	return keys
}

// mixedKeys are the keys that order a column that mixes types as quern does
// (D-013): false, true, numbers, strings. Two whole numbers that are the same
// DOUBLE have a key of their own. Lists and objects have no such keys.
func mixedKeys(v string) []string {
	return []string{
		"case when " + v + " is null then null when json_type(" + v + ") = 'BOOLEAN' then 0 when json_type(" + v + ") = 'VARCHAR' then 2 else 1 end",
		"case json_type(" + v + ") when 'BOOLEAN' then (" + v + "->>'$')::boolean::integer::double when 'VARCHAR' then null else (" + v + "->>'$')::double end",
		"case when json_type(" + v + ") not in ('BOOLEAN', 'VARCHAR') then try_cast(" + v + "->>'$' as hugeint) end",
		"case json_type(" + v + ") when 'VARCHAR' then " + v + "->>'$' end",
	}
}

// from is the table of q, and the tables of unnest after it. DuckDB has no `from
// stdin.tasks` (D-023).
func (c *Case) from(q *query, forDuckDB bool) string {
	table := "stdin"
	w := &clause{upper: q.upper}
	switch s := q.source; {
	case s != nil:
		if s.with != nil {
			table = name(s.with.name)
		} else {
			table = "(" + c.write(s.query, forDuckDB) + ")"
		}
		switch {
		case s.alias == "":
		case s.bare:
			table += " " + name(s.alias)
		default:
			table += w.spell(" as ") + name(s.alias)
		}
		table += tableColumns(s.columns)
	case c.input.shape == nested:
		var place []string
		for _, key := range c.input.place {
			place = append(place, name(key))
		}
		if forDuckDB {
			table = "(select unnest(r) from (select unnest(" + strings.Join(place, ".") + ") as r from stdin)) as " + cmpOr(q.table, "stdin")
		} else {
			table += "." + strings.Join(place, ".")
		}
	}
	if q.source == nil && q.table != "" && (c.input.shape != nested || !forDuckDB) {
		table += " as " + q.table
	}
	for _, u := range q.from {
		table += u.sql(q.upper, forDuckDB, c.input.rows)
	}
	return table
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (c *Case) item(it item, forDuckDB bool) string {
	if it.star {
		return c.star(it, forDuckDB)
	}
	text := it.expr.sql(anyLevel, forDuckDB)
	switch {
	case it.alias == "" && forDuckDB && it.expr.duck != "" && it.expr.reads != "":
		return text + " as " + quoted(it.expr.reads)
	case it.alias == "":
		return text
	case it.bare:
		return text + " " + name(it.alias)
	}
	return text + " as " + name(it.alias)
}

// star writes `*`. Beside two keys that differ only in case, DuckDB gives one of
// them another name, so there it is a list of the columns.
func (c *Case) star(it item, forDuckDB bool) string {
	cols := c.input.columns()
	if forDuckDB && twins(cols) {
		var all []string
		for _, col := range cols {
			if !slices.Contains(it.exclude, col.name) {
				all = append(all, quoted(col.duck)+" as "+quoted(col.name))
			}
		}
		return strings.Join(all, ", ")
	}
	if len(it.exclude) == 0 {
		return "*"
	}
	var out []string
	for _, key := range it.exclude {
		out = append(out, name(key))
	}
	return "* exclude (" + strings.Join(out, ", ") + ")"
}

var word = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// name writes a name, in quotes if it needs them.
func name(s string) string {
	if word.MatchString(s) && keyword.IsColumn(s) && keyword.IsBareAlias(s) {
		return s
	}
	return quoted(s)
}

func quoted(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

func literalText(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// leaf is a node without operands.
func leaf(t *typ, sql string) *node {
	n := &node{level: primaryLevel, typ: t, form: sql}
	if strings.HasPrefix(sql, "-") {
		n.level = signLevel
	}
	return n
}

func op(level int, t *typ, form string, slots []int, kids ...*node) *node {
	return &node{level: level, typ: t, form: form, slots: slots, kids: kids}
}

// call is a function or anything else with brackets of its own.
func call(t *typ, form string, kids ...*node) *node {
	return op(primaryLevel, t, form, nil, kids...)
}

// inDuckDB is n with another form for DuckDB.
func (n *node) inDuckDB(diff, form string) *node {
	n.duck, n.diff = form, diff
	return n
}

func itoa(n int) string { return strconv.Itoa(n) }
