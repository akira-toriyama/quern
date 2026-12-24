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

// has reports that part is in the tree n.
func (n *node) has(part *node) bool { return !n.all(func(n *node) bool { return n != part }) }

// asks reports that n tests a list with `= any(…)`, which is a subquery to DuckDB.
func (n *node) asks() bool {
	return !n.all(func(n *node) bool { return !strings.Contains(n.form, "= any(") })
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

// query is one SELECT over the input.
type query struct {
	items []item
	where *node
	// order ends with the unique key, or is empty.
	order         []order
	limit, offset string
	// table is the alias of the table, or "".
	table string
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

func (c *clause) word(words string) {
	if c.upper {
		words = strings.ToUpper(words)
	}
	c.raw(words)
}

func (c *clause) raw(text string) {
	if c.text.Len() > 0 {
		c.text.WriteByte(' ')
	}
	c.text.WriteString(text)
}

// sql writes the query for quern, or the one that has its result in DuckDB.
func (c *Case) sql(forDuckDB bool) string {
	q := c.query
	w := &clause{upper: q.upper}
	from := func() {
		w.word("from")
		w.raw(c.from(forDuckDB))
	}
	if q.fromFirst {
		from()
	}
	w.word("select")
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

// from is the table. DuckDB has no `from stdin.tasks` (D-023).
func (c *Case) from(forDuckDB bool) string {
	table := "stdin"
	if c.input.shape == nested {
		var place []string
		for _, key := range c.input.place {
			place = append(place, name(key))
		}
		if forDuckDB {
			table = "(select unnest(r) from (select unnest(" + strings.Join(place, ".") + ") as r from stdin)) as " + cmpOr(c.query.table, "stdin")
			return table
		}
		table += "." + strings.Join(place, ".")
	}
	if c.query.table != "" {
		table += " as " + c.query.table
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
