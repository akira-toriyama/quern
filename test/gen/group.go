package gen

import (
	"slices"
	"strings"
)

// This file makes the SQL of stage 2 of docs/design.md: the aggregates, with
// DISTINCT, FILTER and ORDER BY inside them, GROUP BY, HAVING, SELECT DISTINCT and
// ORDER BY ALL.

// aggCall is the call of an aggregate, which build writes.
type aggCall struct {
	name string
	args []*node
	// distinct and order are DISTINCT and the keys of ORDER BY inside the call, and
	// filter is the condition of FILTER (WHERE …), or nil.
	distinct bool
	order    []order
	filter   *node
	typ      *typ
	values   []value
	// mixed is the number of the argument that is a value of a column that mixes
	// types, which min, max and the like order by type, and DuckDB as JSON text
	// (D-013). It is -1 if there is none.
	mixed int
	// average says that DuckDB computes the call as quern does only as
	// sum(x) / count(x) (D-042).
	average bool
	// asMax is the id of the listed difference for which DuckDB computes the
	// call as max, or "": the median of a NULL that DuckDB is given as the word
	// null (nullWord).
	asMax string
}

// build writes the call, and the form that has its result in DuckDB.
func (a *aggCall) build() operand {
	var kids []*node
	at := func(n *node) string {
		kids = append(kids, n)
		return "{" + itoa(len(kids)-1) + "}"
	}
	args := make([]string, len(a.args))
	for i, x := range a.args {
		args[i] = at(x)
	}
	var keys, duckKeys []string
	for _, o := range a.order {
		p := at(o.expr)
		keys = append(keys, strings.TrimSpace(p+" "+o.tail))
		if o.expr.typ.kind != kMixed {
			duckKeys = append(duckKeys, strings.TrimSpace(p+" "+o.tail))
			continue
		}
		for _, k := range mixedKeys("(" + p + ")") {
			duckKeys = append(duckKeys, strings.TrimSpace(k+" "+o.tail))
		}
	}
	filter := ""
	if a.filter != nil {
		filter = " filter (where " + at(a.filter) + ")"
	}
	write := func(name string, distinct bool, args, keys []string) string {
		s := name + "("
		if distinct {
			s += "distinct "
		}
		s += strings.Join(args, ", ")
		if len(keys) > 0 {
			s += " order by " + strings.Join(keys, ", ")
		}
		return s + ")" + filter
	}
	form := write(a.name, a.distinct, args, keys)
	duck, diff := write(a.name, a.distinct, args, duckKeys), "D-013"
	if a.name == "count(*)" {
		form = "count(*)" + filter
		duck = form
	}
	n := call(a.typ, form, kids...)
	n.folds, n.call = true, a
	switch {
	case a.average:
		// quern adds the values in the order of the ORDER BY of the call, and
		// DuckDB in another without one in the sum: the last digit of a sum of
		// DOUBLEs depends on it.
		sum := write("sum", a.distinct, args, duckKeys)
		duck, diff = "(cast("+sum+" as double) / "+write("count", a.distinct, args, nil)+")", "D-042"
	case a.asMax != "":
		duck, diff = write("max", a.distinct, args, duckKeys), a.asMax
	case a.mixed >= 0 && (a.name == "min" || a.name == "max"):
		duck = write("arg_"+a.name, false, []string{args[0], typeKey("(" + args[0] + ")")}, duckKeys)
	case a.mixed >= 0:
		duckArgs := slices.Clone(args)
		duckArgs[a.mixed] = typeKey("(" + args[a.mixed] + ")")
		duck = write(a.name, a.distinct, duckArgs, duckKeys)
	}
	if duck != form {
		n.inDuckDB(diff, duck)
	}
	return operand{node: n, values: a.values}
}

// plainer returns the call n without one of FILTER, ORDER BY and DISTINCT, for
// shrinking. The kids of n may be smaller than those of the call that made it.
func (n *node) plainer() []*node {
	a := n.call
	if a == nil {
		return nil
	}
	now := *a
	now.args = n.kids[:len(a.args)]
	now.order = slices.Clone(a.order)
	for i := range now.order {
		now.order[i].expr = n.kids[len(a.args)+i]
		now.order[i].value = now.order[i].expr
	}
	if a.filter != nil {
		now.filter = n.kids[len(n.kids)-1]
	}
	var out []*node
	less := func(change func(*aggCall)) {
		b := now
		change(&b)
		out = append(out, b.build().node)
	}
	if now.filter != nil {
		less(func(b *aggCall) { b.filter = nil })
	}
	if len(now.order) > 0 && (!now.distinct || !showsOrder(now.name)) {
		less(func(b *aggCall) { b.order = nil })
	}
	if now.distinct {
		less(func(b *aggCall) { b.distinct = false })
	}
	return out
}

// typeKey is a value by which DuckDB orders the values v of a column that mixes
// types as quern does (D-013), and which is NULL where v is: false, true, numbers,
// strings.
func typeKey(v string) string {
	k := mixedKeys(v)
	return "case when " + v + " is null then null else struct_pack(t := " + k[0] + ", d := coalesce(" + k[1] + ", 0), h := coalesce(" + k[2] + ", 0), s := coalesce(" + k[3] + ", '')) end"
}

// aggregate makes the call of an aggregate over the rows of a group.
func (g *maker) aggregate() (operand, bool) {
	saved, depth, folding := g.scope, g.depth, g.folding
	g.scope, g.depth, g.folding = g.rows, 2, true
	defer func() { g.scope, g.depth, g.folding = saved, depth, folding }()
	a, ok := choose(g, aggregates)
	if !ok || a == nil {
		return operand{}, false
	}
	return a.build(), true
}

// nullElement reports that n is an element of a column of nulls, such as x[1].
func nullElement(n *node) bool {
	return n.place && n.typ.kind == kText && len(n.kids) == 1 && n.kids[0].typ.kind == kNull
}

// known returns the values of o if they are those of the rows, and nil if they
// are not known. A value of min, max, any_value, first and last is one of them.
func known(o operand) []value {
	if o.node.place {
		return o.values
	}
	return nil
}

// counts are values that a count may have.
func (g *maker) counts() []value {
	return numbers([]string{"0", "1", "2", "3", itoa(len(g.in.rows))})
}

// argument picks a value of the rows that fits an aggregate.
func (g *maker) argument(fits func(operand) bool) (operand, bool) {
	for range 4 {
		if o, ok := choose(g, operands); ok && fits(o) {
			return o, true
		}
	}
	return g.find(fits)
}

func ofKinds(kinds ...kind) func(operand) bool {
	return func(o operand) bool { return slices.Contains(kinds, o.kind()) }
}

// orderable says that min, max and ORDER BY can order the values of o alike in
// quern and in DuckDB: by their type, or by type first where they mix types.
func orderable(o operand) bool {
	return o.node.typ.plain() || o.kind() == kMixed && !o.node.typ.deep
}

// truthful is a condition for count_if, bool_or, bool_and and FILTER: a BOOLEAN,
// which no `= any(…)` holds. DuckDB plans that as a join.
func (g *maker) truthful() (*node, bool) {
	for range 4 {
		if n, ok := g.condition(); ok && (n.typ.kind == kBool || n.typ.kind == kNull) && !n.asks() {
			return n, true
		}
	}
	return nil, false
}

// aggregates are the calls that fold the rows of a group.
var aggregates = []rule[*aggCall]{
	{2, 10, "count(*)", func(g *maker) (*aggCall, bool) {
		return g.modify(&aggCall{name: "count(*)", typ: scalar(kInt), values: g.counts(), mixed: -1}), true
	}},
	{2, 6, "count", func(g *maker) (*aggCall, bool) {
		o, ok := g.argument(func(operand) bool { return true })
		if !ok {
			return nil, false
		}
		a := &aggCall{name: "count", args: []*node{o.node}, typ: scalar(kInt), values: g.counts(), mixed: -1}
		a.distinct = chance(g.r, 0.35)
		return g.modify(a), true
	}},
	{2, 7, "sum", func(g *maker) (*aggCall, bool) {
		o, ok := g.argument(ofKinds(kInt, kHuge, kDouble, kDecimal, kBool, kNull))
		if !ok || !g.adds(o) {
			return nil, false
		}
		t := scalar(kHuge)
		if k := o.kind(); k == kDouble || k == kDecimal {
			t = scalar(k)
		}
		a := &aggCall{name: "sum", args: []*node{o.node}, typ: t, mixed: -1}
		a.distinct = chance(g.r, 0.1)
		return g.modify(a), true
	}},
	{2, 6, "avg", func(g *maker) (*aggCall, bool) {
		o, ok := g.argument(ofKinds(kInt, kHuge, kDouble, kDecimal, kNull, kTime, kStamp, kStampTZ))
		if !ok || !g.adds(o) {
			return nil, false
		}
		t := scalar(kDouble)
		if k := o.kind(); k == kTime || k == kStamp || k == kStampTZ {
			t = scalar(k)
		}
		a := &aggCall{name: "avg", args: []*node{o.node}, typ: t, mixed: -1}
		a.distinct = chance(g.r, 0.1)
		a = g.modify(a)
		// DuckDB computes the average of a DECIMAL in another way with GROUP BY
		// and with any of these, and the last digit can differ. Of a DOUBLE with
		// FILTER alone, its avg is that of quern: both add a value that reads no
		// column once for each row, where a sum with FILTER adds it times the
		// number of its rows in a query without GROUP BY.
		//
		// DuckDB divides a sum of whole numbers in the long double of the machine,
		// which has 80 bits on x86-64 and 64 on arm64. The two differ in the last
		// digit where the sum has more than 53 bits.
		k := o.kind()
		a.average = k == kDecimal && (g.grouping || a.distinct || a.filter != nil || len(a.order) > 0) ||
			k == kDouble && (g.grouping || a.distinct || len(a.order) > 0) ||
			(k == kInt || k == kHuge) && g.beyond
		return a, true
	}},
	{2, 10, "min or max", func(g *maker) (*aggCall, bool) {
		o, ok := g.argument(orderable)
		if !ok {
			return nil, false
		}
		a := &aggCall{name: oneOf(g.r, []string{"min", "max"}), args: []*node{o.node}, typ: o.node.typ, values: known(o), mixed: -1}
		if o.kind() == kMixed {
			a.mixed = 0
		} else {
			a.distinct = chance(g.r, 0.1)
		}
		return g.modify(a), true
	}},
	{2, 6, "list", func(g *maker) (*aggCall, bool) {
		o, ok := g.argument(func(operand) bool { return true })
		if !ok {
			return nil, false
		}
		return g.modify(&aggCall{name: "list", args: []*node{o.node}, typ: &typ{kind: kList, elem: o.node.typ}, mixed: -1}), true
	}},
	{2, 5, "string_agg", func(g *maker) (*aggCall, bool) {
		o, ok := g.argument(func(o operand) bool { return isScalar(o.kind()) || o.kind() == kMixed && !o.node.typ.deep })
		if !ok {
			return nil, false
		}
		arg := o.node
		if o.kind() == kMixed {
			// quern writes a string of the column without its quotes.
			arg = asText(arg)
		}
		a := &aggCall{name: "string_agg", args: []*node{arg}, typ: scalar(kText), mixed: -1}
		switch sep := g.r.IntN(10); {
		case sep < 4:
		case sep == 4:
			a.args = append(a.args, g.nullLiteral())
		default:
			a.args = append(a.args, leaf(scalar(kText), oneOf(g.r, []string{"','", "', '", "'-'", "''", "' | '"})))
		}
		return g.modify(a), true
	}},
	{2, 4, "arg_max and the like", func(g *maker) (*aggCall, bool) {
		x, ok := g.argument(func(operand) bool { return true })
		if !ok {
			return nil, false
		}
		by, ok := g.argument(orderable)
		if !ok {
			return nil, false
		}
		a := &aggCall{name: oneOf(g.r, []string{"arg_max", "arg_min", "arg_max_null", "arg_min_null"}), args: []*node{x.node, by.node}, typ: x.node.typ, values: known(x), mixed: -1}
		if by.kind() == kMixed {
			a.mixed = 1
		}
		return g.modify(a), true
	}},
	{2, 3, "any_value", func(g *maker) (*aggCall, bool) {
		o, ok := g.argument(func(operand) bool { return true })
		return g.modify(&aggCall{name: "any_value", args: []*node{o.node}, typ: o.node.typ, values: known(o), mixed: -1}), ok
	}},
	{2, 3, "first and last", func(g *maker) (*aggCall, bool) {
		o, ok := g.argument(func(operand) bool { return true })
		if !ok {
			return nil, false
		}
		a := &aggCall{name: oneOf(g.r, []string{"first", "last"}), args: []*node{o.node}, typ: o.node.typ, values: known(o), mixed: -1}
		a.distinct = chance(g.r, 0.1)
		return g.modify(a), true
	}},
	{2, 3, "count_if", func(g *maker) (*aggCall, bool) {
		x, ok := g.truthful()
		return g.modify(&aggCall{name: "count_if", args: []*node{x}, typ: scalar(kHuge), values: g.counts(), mixed: -1}), ok
	}},
	{2, 3, "bool_or and bool_and", func(g *maker) (*aggCall, bool) {
		x, ok := g.truthful()
		return g.modify(&aggCall{name: oneOf(g.r, []string{"bool_or", "bool_and"}), args: []*node{x}, typ: scalar(kBool), mixed: -1}), ok
	}},
	{2, 3, "median", func(g *maker) (*aggCall, bool) {
		// An element of a column of nulls (nullElement) is a VARCHAR in DuckDB, and
		// so is its median. In quern the median has the type "NULL" of the element,
		// which fits every function (D-010), and is a text beside a text, as here.
		o, ok := operand{}, false
		if chance(g.r, 0.3) {
			// Few inputs have a column of nulls, and argument picks an element of
			// one seldom.
			o, ok = g.find(func(o operand) bool { return nullElement(o.node) })
		}
		if !ok {
			o, ok = g.argument(ofKinds(kInt, kHuge, kDouble, kDecimal, kNull, kDate, kStamp, kStampTZ, kTime, kText, kUUID))
		}
		if !ok {
			return nil, false
		}
		a := &aggCall{name: "median", args: []*node{o.node}, typ: o.node.typ, mixed: -1}
		switch k := o.kind(); {
		case k == kNull && nullWord(o.node) != "":
			// A place that no row has, as tags[1] of lists that are empty in every
			// row, and what a function makes of one, is a JSON in DuckDB, and its
			// median is one of the values. In quern it is the NULL of the
			// argument, which fits every function, as its min is (D-009 and D-010
			// in docs/duckdb-differences.md). DuckDB is given the word null, and
			// its median of that is a DOUBLE, so it computes max.
			a.asMax = nullWord(o.node)
		case k == kInt || k == kHuge || k == kDouble || k == kNull:
			a.typ = scalar(kDouble)
		case k == kDate:
			a.typ = scalar(kStamp)
		}
		return g.modify(a), true
	}},
}

// nullWord returns the id of the listed difference for which DuckDB is given a
// node in n as the word null (D-009, D-010), or "" if it is given none. quern has
// n, if it is a NULL, as none that DuckDB has as a "NULL": a NULL beside such a
// node is none either.
//
// A lambda or a list comprehension of a NULL is the NULL of its list in quern,
// whatever the lambda computes, so only the list counts there: the median of
// `[x for x, i in nc if date_trunc('doy', nc) in (2.5)]`, over a column of nulls
// nc, is a DOUBLE in quern, although DuckDB is given the date_trunc as the word
// null (seed 20270109, case 21701 of the generator of quern#165). One of a list
// has what the lambda computes: an element of `[date_trunc('doy', x) for x in
// tags]`, over lists that are empty in every row, is the NULL of the date_trunc.
func nullWord(n *node) string {
	if n.duck == "null" {
		return n.diff
	}
	kids := n.kids
	if n.picks != nil && len(kids) > 1 && kids[0].typ.kind == kNull {
		kids = kids[:1]
	}
	for _, k := range kids {
		if id := nullWord(k); id != "" {
			return id
		}
	}
	return ""
}

// adds reports that a sum of o is the same in quern and DuckDB. After an unnest
// of FROM, DuckDB can add the rows in another order, and the last digit of a sum
// of doubles can then differ.
//
// Nor is it where every key of GROUP BY is a constant in the form for DuckDB
// alone (constantKeys) and o reads no column there: DuckDB adds such a DOUBLE as
// the value times the rows of a block, as without GROUP BY, and quern, whose keys
// read a column, adds it one row at a time (D-050 in docs/duckdb-differences.md).
// The keys of a query read a column (groupKeys), and a listed difference makes
// one the word null for DuckDB (D-009, D-010): seed 12 made
// `sum(julian(cast('2026-12-16 09:00:00+05:30' as timestamptz)))` over
// `group by cast(user[1] as time)`, which DuckDB was given as `group by
// cast(null as time)`, in the zone Australia/Lord_Howe (case 13393 of the
// generator of quern#145). The avg of such a DOUBLE is the same.
func (g *maker) adds(o operand) bool {
	if o.kind() != kDouble {
		return true
	}
	return len(g.from) == 0 && (!g.constantKeys || !o.node.fixed())
}

// showsOrder reports that the aggregate name takes the rows in an order that
// shows: list and string_agg put the values in it, and first and last take the
// value of a row by it.
func showsOrder(name string) bool {
	return name == "list" || name == "string_agg" || name == "first" || name == "last"
}

// modify adds FILTER and ORDER BY to some calls. One that takes the rows in an
// order that shows (showsOrder) with DISTINCT is ordered by its value: DuckDB
// takes the values in any order without ORDER BY, and takes only the argument
// after it.
func (g *maker) modify(a *aggCall) *aggCall {
	if a == nil {
		return a
	}
	// After an unnest of FROM, DuckDB can make the rows in another order than
	// quern: a left join puts the rows without an element last, and a WHERE that
	// reads the input and the elements reorders them. These aggregates show it:
	// they take the first value, or all in order.
	last, settles := g.rowKeys()
	if len(g.from) > 0 && (strings.HasPrefix(a.name, "arg_") || a.name == "any_value") {
		return nil
	}
	if chance(g.r, 0.15) {
		a.filter, _ = g.truthful()
	}
	switch {
	case a.name == "count(*)":
		return a
	case a.distinct && showsOrder(a.name):
		o := operand{node: a.args[0]}
		if a.name == "string_agg" && a.args[0].duck != "" || !orderable(o) || o.kind() == kMixed || !sortable(o.node) {
			a.distinct = false
			break
		}
		a.order = []order{{expr: a.args[0], value: a.args[0], tail: g.direction()}}
		return a
	case a.distinct:
		return a
	}
	ordered := showsOrder(a.name)
	if len(g.from) > 0 && ordered && !settles {
		return nil
	}
	// The keys last tell the rows apart.
	if settles && (chance(g.r, 0.4) && ordered || len(g.from) > 0 && ordered || chance(g.r, 0.05)) {
		for range g.r.IntN(2) {
			if o, ok := g.find(orderable); ok && sortable(o.node) {
				a.order = append(a.order, order{expr: o.node, value: o.node, tail: g.direction()})
			}
		}
		for _, n := range last {
			a.order = append(a.order, order{expr: n, value: n, tail: g.direction()})
		}
	}
	return a
}

// groupedItemRules are what the select list of a query with groups holds: the
// keys, aggregates, and values and conditions that are made of them.
var groupedItemRules = []rule[item]{
	{2, 25, "key", func(g *maker) (item, bool) {
		if len(g.keys) == 0 {
			return item{}, false
		}
		return item{expr: oneOf(g.r, g.keys).node}, true
	}},
	{2, 40, "aggregate", func(g *maker) (item, bool) {
		o, ok := g.aggregate()
		return item{expr: o.node}, ok
	}},
	{2, 12, "value", func(g *maker) (item, bool) {
		o, ok := choose(g, operands)
		return item{expr: o.node}, ok && !g.joinsAKey(o.node)
	}},
	{2, 10, "condition", func(g *maker) (item, bool) {
		g.depth = 1
		defer func() { g.depth = 0 }()
		n, ok := g.condition()
		return item{expr: n}, ok && !g.joinsAKey(n)
	}},
	{2, 3, "a key below the other of AND and OR", func(g *maker) (item, bool) {
		g.depth = 1
		defer func() { g.depth = 0 }()
		n, ok := g.aroundAKey()
		return item{expr: n}, ok
	}},
	literalItem,
}

// literalItem is an item that reads nothing.
var literalItem = rule[item]{2, 2, "literal", func(g *maker) (item, bool) {
	return item{expr: oneOf(g.r, []*node{leaf(scalar(kText), "'x'"), leaf(scalar(kInt), "1"), leaf(scalar(kBool), "true")})}, true
}}

// groupKeys are the keys of GROUP BY: values and conditions that read a column.
func (g *maker) groupKeys() []operand {
	var keys []operand
	for range oneOf(g.r, []int{0, 1, 1, 1, 2, 2}) {
		var o operand
		ok := false
		g.folding = true
		if chance(g.r, 0.15) {
			g.depth = 2
			o.node, ok = g.condition()
			if chance(g.r, 0.25) {
				// An AND or an OR, which the select list, HAVING and ORDER BY can
				// hold as a side of the other one.
				if chance(g.r, 0.5) {
					o.node, ok = g.both("{0} and {1}", andLevel)
				} else {
					o.node, ok = g.both("{0} or {1}", orLevel)
				}
			}
			g.depth = 0
		} else {
			o, ok = choose(g, operands)
		}
		g.folding = false
		if !ok || o.node.all(func(n *node) bool { return n.reads == "" }) || o.node.asks() ||
			slices.ContainsFunc(keys, func(k operand) bool { return k.node == o.node }) {
			continue
		}
		keys = append(keys, o)
	}
	return keys
}

// grouped makes a query that folds its rows into groups: an aggregate over all
// rows, or GROUP BY.
func (g *maker) grouped(q *query) {
	q.grouped = true
	if chance(g.r, 0.6) {
		q.where, _ = g.condition()
	}
	// quern runs a query inside an expression of a query that groups only in its
	// WHERE.
	g.queries = false
	// An unnest in the select list that GROUP BY names: the first item.
	var unnested item
	opens := false
	if g.stage >= 3 && chance(g.r, 0.2) {
		unnested, opens = g.groupedUnnest()
	}
	g.keys = g.groupKeys()
	g.grouping = len(g.keys) > 0 || opens
	g.constantKeys = !opens && len(g.keys) > 0 && !slices.ContainsFunc(g.keys, func(k operand) bool { return !k.node.fixed() })
	// What follows GROUP BY reads the keys, the aggregates and the aliases. The
	// values of a key that is no place are not known: those of a coalesce are of
	// its first argument.
	g.scope = slices.Clone(g.keys)
	for i, k := range g.scope {
		if !k.node.place {
			g.scope[i].values = nil
		}
	}
	for range 1 + g.r.IntN(3) {
		if a, ok := g.aggregate(); ok && a.kind() != kList {
			g.scope = append(g.scope, a)
		}
	}
	// GROUP BY ALL of items that read nothing makes no group, and gives a row for
	// each row of the input: `select 1 as k from stdin group by all`.
	plain := len(g.keys) == 0 && !opens && chance(g.r, 0.05)
	if plain {
		q.items, q.groupAll = g.items([]rule[item]{literalItem}, false), true
	} else {
		q.items = g.items(groupedItemRules, false)
	}
	if len(q.items) == 0 {
		// Not *, which would read the columns outside the groups, at which both
		// stop: seed 20270105 made `select unnest(done.owner) as elem_k, * from
		// stdin group by unnest(done.owner), done.owner` (98686) of 100,000.
		q.items = []item{{expr: leaf(scalar(kInt), "1")}}
	}
	if !plain && len(g.keys) == 0 && !opens && !slices.ContainsFunc(q.items, func(it item) bool { return !it.star && it.expr.aggregated() }) {
		// The name of a column without an alias is its SQL, which differs in the
		// form for DuckDB.
		if a, ok := g.aggregate(); ok {
			first := item{expr: a.node}
			if a.node.differs() || chance(g.r, 0.5) {
				first.alias = "agg"
			}
			q.items = append([]item{first}, q.items...)
		}
	}
	if opens {
		q.items = append([]item{unnested}, q.items...)
	}
	for _, k := range g.keys {
		key := groupKey{expr: k.node, item: slices.IndexFunc(q.items, func(it item) bool { return it.expr == k.node })}
		switch n := g.r.IntN(5); {
		case key.item < 0 || n < 3:
			key.item = -1
		case n == 3 && q.items[key.item].alias != "":
			key.byAlias = true
		}
		q.group = append(q.group, key)
	}
	if opens {
		// By the alias, by the number or as the expression.
		key := groupKey{expr: unnested.expr, item: 0}
		switch g.r.IntN(3) {
		case 0:
			key.item = -1
		case 1:
			key.byAlias = true
		}
		at := g.r.IntN(len(q.group) + 1)
		q.group = slices.Insert(q.group, at, key)
		// HAVING and ORDER BY read the alias.
		g.scope = append(g.scope, operand{node: aliasKey(unnested), column: unnested.alias})
	}
	// DuckDB does not group by a constant beside GROUP BY ALL, and a listed
	// difference can make a key one in the form for DuckDB. Nor does it group by
	// ALL beside an unnest.
	q.groupAll = q.groupAll || !opens && g.everyKeyAnItem(q) && chance(g.r, 0.2) &&
		!slices.ContainsFunc(g.keys, func(k operand) bool { return k.node.fixed() })
	if chance(g.r, 0.3) {
		g.depth, g.having = 1, true
		// DuckDB refuses an alias inside `= any(…)` in HAVING, and takes a key that
		// is an item for one. Beside GROUP BY ALL, it refuses a column in the list
		// outside an aggregate (asksAColumn): it reads the list in a subquery, and
		// a column there "cannot reference column … in correlated subquery and
		// group by all" (measured with DuckDB 2.0.1, also for a key that is an item
		// and for a column with the name of its table, D-021). It runs the list of
		// an aggregate, and `x in l`.
		n, ok := g.condition()
		if key, found := g.logicalKey(); found && chance(g.r, 0.6) {
			// The whole of HAVING, or a side of the other of AND and OR. Few keys
			// are an AND or an OR, so HAVING is mostly one where there is one.
			n, ok = key, true
			if chance(g.r, 0.5) {
				n, ok = g.aroundAKey()
			}
		}
		if ok && (!n.asks() || !n.aliased() && !readsAnItem(n, q.items) && (!q.groupAll || !n.asksAColumn())) && !g.joinsAKey(n) && !g.asksTheUnnested(n) &&
			!aliasesAPick(n, q.items) {
			q.having = n
		}
		g.depth, g.having = 0, false
	}
	q.distinct = chance(g.r, 0.05)
	g.sort(q)
}

// everyKeyAnItem reports that the items without an aggregate are the keys of
// GROUP BY or read nothing, and that every key is an item: then GROUP BY ALL
// groups by the same. An item with an aggregate reads no key outside it, which
// DuckDB refuses beside GROUP BY ALL. Neither groups by an item that reads
// nothing.
func (g *maker) everyKeyAnItem(q *query) bool {
	for _, it := range q.items {
		switch {
		case it.expr.aggregated():
			if g.outside(it.expr) {
				return false
			}
		case readsNothing(it.expr):
		case !slices.ContainsFunc(g.keys, func(k operand) bool { return k.node == it.expr }):
			return false
		}
	}
	for _, k := range g.keys {
		if !slices.ContainsFunc(q.items, func(it item) bool { return it.expr == k.node }) {
			return false
		}
	}
	return true
}

// readsNothing reports that n reads no column, alias or aggregate, in either
// form.
func readsNothing(n *node) bool {
	return n.fixed() && n.all(func(n *node) bool { return n.reads == "" && !n.folds && !n.alias })
}

// readsAnItem reports that n reads the expression of an item.
func readsAnItem(n *node, items []item) bool {
	return !n.all(func(n *node) bool { return !slices.ContainsFunc(items, func(it item) bool { return it.expr == n }) })
}

// asksAnAlias reports that the list of a `= any(…)` in n reads a column that an
// item writes in another case than its key, such as MARKS for marks. If n is to
// be an item too, it also reports that n is such a column and that the list of
// one in an item reads it. DuckDB names the item by the key, and takes the column
// in the list, which it reads in a subquery, for that alias. With GROUP BY it then
// refuses the query. It names an item with an alias by that alias.
func asksAnAlias(n *node, items []item, isItem bool) bool {
	var respelled []string
	for _, it := range items {
		if !it.star && it.alias == "" && it.expr.respelled() {
			respelled = append(respelled, it.expr.reads)
		}
	}
	return n.asksFor(respelled) ||
		isItem && n.respelled() && slices.ContainsFunc(items, func(it item) bool { return !it.star && it.expr.asksFor([]string{n.reads}) })
}

// asksTheUnnested reports that a `= any(…)` in n, outside an aggregate, tests the
// list whose unnest in the select list GROUP BY names: the same SQL for DuckDB.
// DuckDB 2.0.1 reads `x = any(l)` as `x = any((select unnest(l)))`, takes that
// unnest(l) for the key, and compares x with the element of the group alone:
// `0 = any(l)` is false for the group of 1 of [1, 0] (measured in the select
// list, HAVING and ORDER BY, with the key by its alias, by its number and as
// itself). It compares with the whole list inside an aggregate, beside unlist(l),
// with IN, and for another list, as a slice of l. It does so in WHERE too, and
// beside an unnest of FROM, which the generator still makes. quern compares
// with the whole list in each of these. No listed difference counts a wrong
// answer of DuckDB, so the generator makes no such query (where DuckDB reads it
// so: src/parser/peg/transformer/transform_expression.cpp).
func (g *maker) asksTheUnnested(n *node) bool {
	if g.unnested == nil || n.folds {
		return false
	}
	if at := strings.Index(n.form, "= any({"); at >= 0 &&
		strings.EqualFold(n.kids[n.form[at+7]-'0'].sql(anyLevel, true), g.unnested.sql(anyLevel, true)) {
		return true
	}
	return slices.ContainsFunc(n.kids, g.asksTheUnnested)
}

// joinsAKey reports that a key of GROUP BY that is an AND or an OR is a side of
// another of the same in n. DuckDB takes the sides of both for one list, in which
// it does not find the key, and refuses the columns that the key reads. quern
// refuses them where the key is the left side, and finds the key where it is the
// right one. Below the other one, both find the key.
func (g *maker) joinsAKey(n *node) bool {
	if n == nil {
		return false
	}
	if logic(n) && slices.ContainsFunc(n.kids, func(kid *node) bool { return kid.form == n.form && g.isKey(kid) }) {
		return true
	}
	return slices.ContainsFunc(n.kids, g.joinsAKey)
}

// isKey reports that n is written as a key of GROUP BY, also in parentheses that
// it does not need: condition puts some nodes in them, which is a copy.
func (g *maker) isKey(n *node) bool {
	return slices.ContainsFunc(g.keys, func(k operand) bool { return k.node == n || plainSQL(k.node) == plainSQL(n) })
}

// plainSQL is the SQL of n without the parentheses that it does not need.
func plainSQL(n *node) string {
	plain := *n
	plain.extra = false
	return plain.sql(anyLevel, false)
}

// logicalKey returns a key of GROUP BY that is an AND or an OR.
func (g *maker) logicalKey() (*node, bool) {
	var keys []*node
	for _, k := range g.keys {
		if logic(k.node) {
			keys = append(keys, k.node)
		}
	}
	if len(keys) == 0 {
		return nil, false
	}
	return oneOf(g.r, keys), true
}

// aroundAKey makes a key of GROUP BY that is an AND or an OR a side of the other
// one, where both find the key: `(a = 1 or b = 2) and count(*) > 0`.
func (g *maker) aroundAKey() (*node, bool) {
	key, ok := g.logicalKey()
	if !ok {
		return nil, false
	}
	other, ok := g.condition()
	if !ok {
		return nil, false
	}
	form, level := "{0} and {1}", andLevel
	if key.form == form {
		form, level = "{0} or {1}", orLevel
	}
	sides := []*node{key, other}
	if chance(g.r, 0.3) {
		sides[0], sides[1] = other, key
	}
	n := op(level, scalar(kBool), form, []int{level, level + 1}, sides...)
	return n, !g.joinsAKey(n)
}

// logic reports that n is an AND or an OR.
func logic(n *node) bool { return n.form == "{0} and {1}" || n.form == "{0} or {1}" }

// outside reports that n reads a column, a key or an alias outside its aggregates.
func (g *maker) outside(n *node) bool {
	switch {
	case n.folds:
		return false
	case n.reads != "" || slices.ContainsFunc(g.scope, func(o operand) bool { return o.node == n }):
		return true
	}
	return slices.ContainsFunc(n.kids, g.outside)
}

// sort adds ORDER BY, LIMIT and OFFSET to a query with groups. The keys of GROUP BY
// settle the order of the groups, and ORDER BY ends with them. Without an order
// that they settle, LIMIT and OFFSET would cut the groups anywhere (D-007).
func (g *maker) sort(q *query) {
	var keys []*node
	for _, k := range g.keys {
		keys = append(keys, k.node)
	}
	for _, it := range q.items {
		if !it.star && it.expr.opened() {
			keys = append(keys, aliasKey(it))
		}
	}
	switch {
	case chance(g.r, 0.5):
	case (chance(g.r, 0.25) || q.distinct) && g.sortsAll(q):
		q.orderAll, q.orderTail = true, g.direction()
	case q.distinct:
	// Beside GROUP BY ALL, DuckDB refuses the keys that order a column that mixes
	// types as quern does (D-013).
	case !slices.ContainsFunc(keys, func(n *node) bool { return !sortable(n) || q.groupAll && n.typ.kind == kMixed }):
		q.order, q.settle = g.order(q.items, keys, q.groupAll), len(keys)
	}
	if len(keys) > 0 && !q.ordered() {
		return
	}
	g.cut(q)
}

// cut adds LIMIT and OFFSET.
func (g *maker) cut(q *query) {
	if chance(g.r, 0.25) {
		q.limit = oneOf(g.r, []string{"0", "1", "2", "2", "3", "3", "5", "5", "100", "100"})
	}
	if chance(g.r, 0.08) {
		q.offset = oneOf(g.r, []string{"0", "1", "1", "1", "2", "2", "20"})
	}
}

// sortsAll reports that ORDER BY ALL puts the rows in one order, the same in quern
// and DuckDB: every item sorts alike in both, and the items tell every two rows
// apart. A column that mixes types sorts otherwise in DuckDB (D-013).
func (g *maker) sortsAll(q *query) bool {
	for _, it := range q.items {
		if it.star || it.expr.typ.kind == kMixed || !it.expr.typ.plain() {
			return false
		}
	}
	switch {
	case q.distinct:
		return true
	case q.grouped:
		return !slices.ContainsFunc(g.keys, func(k operand) bool {
			return !slices.ContainsFunc(q.items, func(it item) bool { return it.expr == k.node })
		})
	}
	// The unique key tells the rows apart, unless a list is opened.
	return !q.unnests() && slices.ContainsFunc(q.items, func(it item) bool { return it.expr.reads == g.key && len(it.expr.kids) == 0 })
}
