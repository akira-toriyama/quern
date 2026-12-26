package gen

import (
	"math/rand/v2"
	"slices"
	"strings"
)

// Case is an input and a query over it.
type Case struct {
	Seed  uint64
	Index int
	// Error is the kind of the error that quern has to stop with, or "".
	Error string

	// zone is the time zone of the query, or "" for oracle.Zone.
	zone  string
	input *input
	query *query
	// bad is what quern has to stop at if there is an Error, and stops is the
	// difference that lets DuckDB run it, or "".
	bad   *node
	stops string
}

// perInput is how many cases follow one another with the same input. DuckDB takes
// longer to read an input than to answer a query.
const perInput = 20

// stage is the last stage of docs/design.md whose SQL is made.
const stage = 1

// New makes the case with this number. The same seed and the same number always
// make the same case.
func New(seed uint64, index int) *Case {
	in := newInput(rand.New(rand.NewPCG(seed, uint64(index/perInput)*2+1)))
	c := &Case{Seed: seed, Index: index, input: in}
	g := &maker{r: rand.New(rand.NewPCG(seed, uint64(index)*2)), in: in, cols: in.columns(), stage: stage, table: "stdin"}
	c.query = g.query()
	if chance(g.r, 0.02) {
		g.spoil(c)
	}
	return c
}

// Input is the JSON.
func (c *Case) Input() string { return c.input.json() }

// SQL is the query.
func (c *Case) SQL() string { return c.sql(false) }

// DuckDB is the query whose result in DuckDB is the right one for SQL. It is the
// same query unless a listed difference applies.
func (c *Case) DuckDB() string { return c.sql(true) }

// Ordered says that the query settles the order of the rows.
func (c *Case) Ordered() bool { return len(c.query.order) > 0 }

// Failing is the form of the first conversion in the query that fails, or "".
// With one, each of the two programs stops or not by the rows that it computes
// the conversion for.
func (c *Case) Failing() string {
	if forms := c.failures(); len(forms) > 0 {
		return forms[0]
	}
	return ""
}

// listedStop returns the difference of docs/duckdb-differences.md by which only
// one of the two stops at a conversion that fails, or "".
//
//   - D-038, only quern: the value of an IN is a constant, and so is an element
//     after the conversion. DuckDB takes the rest of the list out.
//   - D-029, only DuckDB: the conversion is in one side of an AND of the WHERE.
//     quern drops a row that the other side does not keep. An AND of the select
//     list counts if the WHERE names its alias, so any AND in the query does here.
func (c *Case) listedStop(quern bool) string {
	switch q := c.query; {
	case quern && slices.Contains(c.failures(), inTheListWithItsValue):
		return "D-038"
	case !quern && q.where != nil && strings.Contains(strings.ToLower(c.SQL()), " and "):
		return "D-029"
	}
	return ""
}

// failures are the forms of all the conversions in the query that fail.
func (c *Case) failures() []string {
	var forms []string
	note := func(n *node) bool {
		if n.fails != "" {
			forms = append(forms, n.fails)
		}
		return true
	}
	for _, it := range c.query.items {
		it.expr.all(note)
	}
	c.query.where.all(note)
	for _, o := range c.query.order {
		o.expr.all(note)
	}
	return forms
}

// Differences are the ids of docs/duckdb-differences.md that make DuckDB another
// query than SQL, or that make quern stop.
func (c *Case) Differences() []string {
	found := map[string]bool{}
	note := func(n *node) bool {
		if n.duck != "" {
			found[n.diff] = true
		}
		return true
	}
	for _, it := range c.query.items {
		it.expr.all(note)
		if it.star && twins(c.input.columns()) {
			found["D-015"] = true
		}
	}
	c.query.where.all(note)
	for _, o := range c.query.order {
		o.expr.all(note)
		if o.value.typ.kind == kMixed {
			found["D-013"] = true
		}
	}
	if c.input.shape == nested {
		found["D-023"] = true
	}
	if c.stops != "" {
		found[c.stops] = true
	}
	var ids []string
	for id := range found {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func (g *maker) query() *query {
	q := &query{upper: chance(g.r, 0.2), fromFirst: chance(g.r, 0.05), comma: chance(g.r, 0.03)}
	if chance(g.r, 0.1) {
		q.table, g.table = "t", "t"
	}
	g.scope = g.places()
	columns := len(g.scope)
	q.items = g.items()
	if chance(g.r, 0.75) {
		q.where, _ = g.condition()
	}
	g.scope = g.scope[:columns]
	if chance(g.r, 0.5) {
		q.order = g.order(q.items)
	}
	if chance(g.r, 0.25) {
		q.limit = oneOf(g.r, []string{"0", "1", "2", "2", "3", "3", "5", "5", "100", "100"})
	}
	if chance(g.r, 0.08) {
		q.offset = oneOf(g.r, []string{"0", "1", "1", "1", "2", "2", "20"})
	}
	if q.unsettled() {
		id := operandNamed(g.scope, uniqueKey)
		q.order = []order{{expr: id, value: id}}
	}
	return q
}

// unsettled reports that LIMIT or OFFSET may cut the rows anywhere. DuckDB warns of
// it if there is no ORDER BY and it plans a part of the query as a join, which
// `= any(…)` is. Without a join the rows keep the order of the input.
func (q *query) unsettled() bool {
	return len(q.order) == 0 && q.limit+q.offset != "" &&
		(q.where.asks() || slices.ContainsFunc(q.items, func(it item) bool { return it.expr.asks() }))
}

// aliases are names that no key has.
var aliases = []string{"k", "x1", "Total", "out put", "from", "flag", "条件", "is_late"}

// items makes the select list. An item can use the alias of one before it.
func (g *maker) items() []item {
	names := g.r.Perm(len(aliases))
	var items []item
	for range 1 + g.r.IntN(4) {
		it, ok := choose(g, itemRules)
		if !ok {
			continue
		}
		if !it.star && (it.alias == "" && chance(g.r, 0.5) || it.expr.reads == "" && (it.expr.differs() || chance(g.r, 0.9))) {
			it.alias = aliases[names[len(items)]]
			if c := oneOf(g.r, g.cols); chance(g.r, 0.08) && c.name != uniqueKey && !twins(g.cols) && !slices.Contains(g.hidden, c.name) {
				it.alias = c.name
				g.hidden = append(g.hidden, c.name)
			} else if !it.expr.asks() {
				// DuckDB does not let another item use an alias of a subquery.
				alias := leaf(it.expr.typ, name(it.alias))
				alias.place = it.expr.place
				g.scope = append(g.scope, operand{node: alias, column: it.alias})
			}
			it.bare = chance(g.r, 0.1)
		}
		items = append(items, it)
	}
	if len(items) == 0 {
		items = []item{{star: true}}
	}
	return items
}

// itemRules are what a select list can hold.
var itemRules = []rule[item]{
	{1, 12, "star", func(*maker) (item, bool) { return item{star: true}, true }},
	{1, 6, "star without columns", func(g *maker) (item, bool) {
		it := item{star: true}
		for _, i := range g.r.Perm(len(g.cols))[:g.r.IntN(len(g.cols))] {
			it.exclude = append(it.exclude, g.cols[i].name)
		}
		return it, true
	}},
	{1, 40, "column", func(g *maker) (item, bool) {
		o, ok := g.find(func(o operand) bool { return o.node.reads != "" })
		return item{expr: o.node}, ok
	}},
	{1, 40, "value", func(g *maker) (item, bool) {
		o, ok := choose(g, operands)
		return item{expr: o.node}, ok
	}},
	{1, 14, "condition", func(g *maker) (item, bool) {
		g.depth = 1
		defer func() { g.depth = 0 }()
		n, ok := g.condition()
		return item{expr: n}, ok
	}},
	{1, 3, "literal", func(g *maker) (item, bool) {
		return item{expr: oneOf(g.r, []*node{
			g.nullLiteral(), leaf(scalar(kText), "'x'"), leaf(scalar(kInt), "1"), leaf(scalar(kDouble), "2.5"), leaf(scalar(kBool), "true"),
		})}, true
	}},
}

// order makes the keys of ORDER BY. The unique key comes last, so that there are
// no ties: DuckDB promises nothing about them.
func (g *maker) order(items []item) []order {
	var keys []order
	for range g.r.IntN(3) {
		o, ok := choose(g, []rule[order]{
			{1, 70, "value", func(g *maker) (order, bool) {
				o, ok := choose(g, operands)
				return order{expr: o.node, value: o.node}, ok && !g.reads(o.node, g.hidden)
			}},
			{1, 15, "alias", func(g *maker) (order, bool) {
				it := oneOf(g.r, items)
				if it.alias == "" {
					return order{}, false
				}
				return order{expr: leaf(it.expr.typ, name(it.alias)), value: it.expr}, true
			}},
			{1, 10, "number", func(g *maker) (order, bool) {
				// A star before it would move the number.
				i := g.r.IntN(len(items))
				if slices.ContainsFunc(items[:i+1], func(it item) bool { return it.star }) {
					return order{}, false
				}
				return order{expr: leaf(items[i].expr.typ, itoa(i+1)), value: items[i].expr}, true
			}},
			{1, 8, "condition", func(g *maker) (order, bool) {
				g.depth = 2
				defer func() { g.depth = 0 }()
				n, ok := g.condition()
				return order{expr: n, value: n}, ok && !g.reads(n, g.hidden)
			}},
		})
		if ok && sortable(o.value) {
			o.tail = g.direction()
			keys = append(keys, o)
		}
	}
	id := operandNamed(g.scope, uniqueKey)
	return append(keys, order{expr: id, value: id, tail: g.direction()})
}

func operandNamed(scope []operand, key string) *node {
	return scope[slices.IndexFunc(scope, func(o operand) bool { return o.node.reads == key })].node
}

func (g *maker) reads(n *node, keys []string) bool {
	return !n.all(func(n *node) bool { return !slices.Contains(keys, n.reads) })
}

// sortable reports that quern and DuckDB can be made to agree on the order of the
// values. A constant orders nothing, and DuckDB refuses most of them.
func sortable(n *node) bool {
	if n.all(func(n *node) bool { return n.reads == "" }) {
		return false
	}
	return n.typ.kind == kMixed && !n.typ.deep || n.typ.plain()
}

func (g *maker) direction() string {
	return strings.TrimSpace(oneOf(g.r, []string{"", "", "", "asc", "desc", "desc"}) + " " + oneOf(g.r, []string{"", "", "", "nulls first", "nulls last"}))
}

// spoil puts one mistake into the query, which quern has to stop at. DuckDB
// either refuses it too, or there is a listed difference.
func (g *maker) spoil(c *Case) {
	type mistake struct {
		node  *node
		err   string
		stops string
	}
	m, ok := choose(g, []rule[mistake]{
		{1, 3, "column", func(g *maker) (mistake, bool) {
			return mistake{leaf(scalar(kBool), oneOf(g.r, []string{"nope", "nope = 1", g.table + ".nope is null"})), "column-not-found", ""}, true
		}},
		{1, 40, "a third spelling", func(g *maker) (mistake, bool) {
			// Only an input with two such keys has it, so it goes first there.
			for _, c := range g.cols {
				if c.name == c.duck {
					continue
				}
				third := strings.ToUpper(c.name[:1]) + strings.ToLower(c.name[1:])
				if !slices.ContainsFunc(g.cols, func(d column) bool { return d.name == third }) {
					return mistake{leaf(scalar(kNull), quoted(third)), "column-not-found", "D-015"}, true
				}
			}
			return mistake{}, false
		}},
		{1, 2, "field", func(g *maker) (mistake, bool) {
			o, ok := g.ofKind(kStruct)
			if !ok || len(o.node.typ.fields) == 0 {
				return mistake{}, false
			}
			return mistake{op(primaryLevel, scalar(kNull), "{0}.nope", []int{primaryLevel}, o.node), "column-not-found", ""}, true
		}},
		{1, 1, "function", func(g *maker) (mistake, bool) {
			o, ok := g.find(func(operand) bool { return true })
			return mistake{call(scalar(kNull), "lenn({0})", o.node), "function-not-found", ""}, ok
		}},
		{1, 3, "a text that is no number", func(g *maker) (mistake, bool) {
			o, ok := g.ofKind(kInt, kHuge, kDouble, kBool, kDate, kStamp, kStampTZ, kUUID)
			if !ok {
				return mistake{}, false
			}
			form := oneOf(g.r, []string{"{0} = 'high'", "{0} in ('high')", "{0} != 'high'", "{0} is distinct from 'high'"})
			return mistake{op(comparisonLevel, scalar(kBool), form, []int{memberLevel}, o.node), "type-mismatch", "D-020"}, true
		}},
		{1, 3, "a text that is another value", func(g *maker) (mistake, bool) {
			o, ok := g.ofKind(kInt, kHuge, kDate, kStamp, kStampTZ)
			if !ok {
				return mistake{}, false
			}
			texts := []string{"'26-12-16'", "'26-12-16 10:00:00'"}
			switch k := o.kind(); {
			case isWhole(k):
				texts = []string{"'2.5'", "'2.4'", "'-15e-1'"}
			case k == kDate:
				texts = append(texts, "'2026-12-16 10:00:00'", "'2026-12-16T00:00:00Z'")
			case k == kStamp:
				texts = append(texts, "'2026-12-16T17:10:00Z'", "'2026-12-16 17:10:00+09:00'")
			}
			form := oneOf(g.r, []string{"{0} = ", "{0} > ", "{0} <= ", "{0} is not distinct from "}) + oneOf(g.r, texts)
			return mistake{op(comparisonLevel, scalar(kBool), form, []int{memberLevel}, o.node), "type-mismatch", "D-020"}, true
		}},
		{1, 40, "a date among values that mix types", func(g *maker) (mistake, bool) {
			// Few inputs have both, so it goes first there.
			day, ok := g.ofKind(kDate, kTime, kStamp, kStampTZ)
			mixed, found := g.find(func(o operand) bool { return o.kind() == kList && o.node.typ.elem.kind == kMixed })
			if !ok || !found {
				return mistake{}, false
			}
			if chance(g.r, 0.5) {
				return mistake{call(scalar(kBool), "list_contains({0}, {1})", mixed.node, day.node), "type-mismatch", "D-047"}, true
			}
			return mistake{op(anyOfLevel, scalar(kBool), "{0} = any({1})", []int{signLevel, anyLevel}, day.node, mixed.node), "type-mismatch", "D-047"}, true
		}},
		{1, 3, "a written NULL", func(g *maker) (mistake, bool) {
			o, ok := g.find(func(operand) bool { return true })
			form := oneOf(g.r, []string{"{0} = null", "{0} != null", "null <> {0}", "{0} not in (null)"})
			return mistake{op(comparisonLevel, scalar(kBool), form, []int{memberLevel}, o.node), "sql-syntax", "D-044"}, ok
		}},
		{1, 2, "a backslash without ESCAPE", func(g *maker) (mistake, bool) {
			o, ok := g.words()
			form := oneOf(g.r, []string{`{0} like 'a\_b'`, `{0} not like '100\%'`, `{0} ilike '%\_%'`})
			return mistake{op(memberLevel, scalar(kBool), form, []int{anyOfLevel}, o.node), "sql-syntax", "D-045"}, ok
		}},
		{1, 2, "a column in single quotes", func(g *maker) (mistake, bool) {
			if len(g.cols) == 0 {
				return mistake{}, false
			}
			form := oneOf(g.r, []string{" = 'ready'", " != ''", " in ('m', 'ready')", " like '%a%'"})
			return mistake{leaf(scalar(kBool), literalText(oneOf(g.r, g.cols).name)+form), "sql-syntax", "D-046"}, true
		}},
		{1, 2, "a list and a number", func(g *maker) (mistake, bool) {
			o, ok := g.find(func(o operand) bool { return (o.kind() == kList || o.kind() == kStruct) && o.node.typ.plain() })
			return mistake{op(comparisonLevel, scalar(kBool), "{0} = 3", []int{memberLevel}, o.node), "type-mismatch", "D-020"}, ok
		}},
		{1, 2, "a text and a number", func(g *maker) (mistake, bool) {
			// An element of a NULL is a text to DuckDB that no row reaches.
			o, ok := g.find(func(o operand) bool { return o.kind() == kText && len(contents(o.values)) > 0 })
			form := oneOf(g.r, []string{"{0} < 10", "{0} >= 2.5", "coalesce({0}, 1)"})
			return mistake{op(comparisonLevel, scalar(kBool), form, []int{memberLevel}, o.node), "type-mismatch", ""}, ok
		}},
		{1, 2, "an element of another type", func(g *maker) (mistake, bool) {
			o, ok := g.find(func(o operand) bool { return o.kind() == kList && o.node.typ.elem.kind == kText })
			form := oneOf(g.r, []string{"list_contains({0}, 1)", "1 = any({0})"})
			return mistake{call(scalar(kBool), form, o.node), "type-mismatch", ""}, ok
		}},
		{1, 2, "len of a number", func(g *maker) (mistake, bool) {
			o, ok := g.ofKind(kInt, kHuge, kDouble, kBool, kStruct)
			if !ok || o.kind() == kStruct && len(o.node.typ.fields) == 0 {
				return mistake{}, false
			}
			return mistake{call(scalar(kInt), "len({0})", o.node), "type-mismatch", ""}, true
		}},
		{1, 2, "len of mixed types", func(g *maker) (mistake, bool) {
			o, ok := g.ofKind(kMixed)
			return mistake{call(scalar(kInt), "len({0})", o.node), "type-mismatch", "D-013"}, ok
		}},
		{1, 2, "the index 0", func(g *maker) (mistake, bool) {
			o, ok := g.find(func(o operand) bool {
				return o.kind() == kText || o.kind() == kList && o.node.typ.elem.kind != kNull
			})
			return mistake{op(primaryLevel, scalar(kNull), "{0}[0]", []int{primaryLevel}, o.node), "zero-index", "D-005"}, ok
		}},
		{1, 8, "a function of a time", func(g *maker) (mistake, bool) {
			n, err, ok := g.timeMistake()
			return mistake{n, err, ""}, ok
		}},
		{1, 3, "a function of a time, in a row", func(g *maker) (mistake, bool) {
			n, err, ok := g.rowMistake(c.query, c.Failing() != "")
			return mistake{n, err, ""}, ok
		}},
		{1, 2, "a list without parentheses", func(g *maker) (mistake, bool) {
			o, ok := g.words()
			form := oneOf(g.r, []string{"{0} in 'ready'", "{0} not in 'ready'"})
			return mistake{op(memberLevel, scalar(kBool), form, []int{anyOfLevel}, o.node), "sql-syntax", "D-033"}, ok
		}},
	})
	if !ok {
		return
	}
	c.Error, c.bad, c.stops = m.err, m.node, m.stops
	q := c.query
	if m.node.typ.kind != kBool || q.where == nil || chance(g.r, 0.5) {
		q.items = append(slices.Clone(q.items), item{expr: m.node, alias: "bad"})
		return
	}
	q.where = op(andLevel, scalar(kBool), "{0} and {1}", []int{andLevel, notLevel}, q.where, m.node)
}
