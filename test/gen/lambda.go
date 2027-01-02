package gen

import (
	"slices"
	"strings"
)

// This file makes the SQL of stage 3 of docs/design.md that picks from a list:
// list_filter and list_transform with a lambda, and list comprehensions, which
// DuckDB 2.0.1 reads as the two.

// The names that a lambda and a list comprehension give to an element and to its
// place in the list: the first for one inside no other, the second for one inside
// another. No key of keyNames, alias of aliases, field of objectOf, name of an
// unnest or of a query in a query has them, and the generator writes none of them
// as a text. So x.text reads the element in every clause: with a column or a
// table x, DuckDB would read that in some clauses, and quern stops (D-055 in
// docs/duckdb-differences.md).
var (
	elementNames = []string{"x", "y"}
	placeNames   = []string{"i", "j"}
)

// pickForm is how a list is picked from.
type pickForm uint8

const (
	filterForm    pickForm = iota // list_filter(l, lambda x: c)
	transformForm                 // list_transform(l, lambda x: v)
	comprehension                 // [v for x in l], or [v for x in l if c]
)

// lambdaPick is what a lambda or a list comprehension reads.
type lambdaPick struct {
	form pickForm
	// list is the list that it reads, as the query writes it.
	list *node
	// element is the name of the element, and place the name of its place in the
	// list, or "".
	element, place string
	// cond says that a comprehension has IF, inner that the pick is inside
	// another one, chained that the list is another pick, and holes that a list
	// has a null element.
	cond, inner, chained, holes bool
}

// picking says that a lambda may be made here: anywhere, also in a key of GROUP
// BY, in an aggregate and in what reads the groups. An aggregate inside one reads
// the rows (aggregate), and not the element, which DuckDB and quern refuse.
func (g *maker) picking() bool {
	return g.stage >= 3 && g.lambdas < len(elementNames)
}

// pickable reports that a lambda can read o: a list, or a value that is null in
// every row, of which both make a NULL.
func pickable(o operand) bool { return o.kind() == kList || o.kind() == kNull }

// picked makes a list of the elements of another one, or of a value of each:
// list_filter or list_transform with a lambda, or a list comprehension with or
// without IF. The values are, for each row, the list of every value that it can
// give: exact says that they are the values.
//
// The lambda reads the element, its place if it names one, and the places of the
// row half the time. It holds no conversion that fails: which elements DuckDB
// computes one for is up to the form (docs/limits.md, "A lambda"). Nor does it
// hold a query or `= any(…)`, which DuckDB reads as one: DuckDB refuses a query
// in a lambda.
func (g *maker) picked() (operand, bool, bool) {
	if !g.picking() {
		return operand{}, false, false
	}
	var l operand
	ok := false
	chained := false
	if !g.chain && chance(g.r, 0.15) {
		// A list that a lambda makes, such as list_filter(…) of [… for x in …].
		g.chain = true
		l, chained, _ = g.picked()
		g.chain = false
		ok = chained
	}
	if !ok && chance(g.r, 0.4) {
		// The element of a list of objects has places of its own.
		l, ok = g.find(func(o operand) bool { return o.kind() == kList && o.node.typ.elem.kind == kStruct })
	}
	if !ok && chance(g.r, 0.85) {
		// A list that is null in every row is worth less: the lambda computes
		// nothing.
		l, ok = g.ofKind(kList)
	}
	if !ok {
		l, ok = g.find(pickable)
	}
	if !ok {
		return operand{}, false, false
	}
	if !chained && sliceable(l) && l.kind() == kList && chance(g.r, 0.1) {
		l = g.slice(l)
	}
	all := elements(l.values, false)
	element, place := elementNames[g.lambdas], placeNames[g.lambdas]
	p := &lambdaPick{
		form: pickForm(g.r.IntN(3)), list: l.node, element: element, inner: g.lambdas > 0, chained: chained,
		holes: slices.ContainsFunc(all, value.isNull),
	}
	if chance(g.r, 0.2) {
		p.place = place
	}
	ref := element
	if chance(g.r, 0.05) {
		// A name of a lambda is a name of the query, in any case.
		ref = strings.ToUpper(element)
	}
	if g.having {
		// DuckDB 2.0.1 takes x.n in HAVING for a column n that the query does not
		// group by, and refuses the query. It reads (x).n.
		ref = "(" + ref + ")"
	}
	elem := leaf(elemType(l.node.typ), ref)
	elem.reads, elem.place = element, l.node.place
	var scope []operand
	g.expand(operand{node: elem, values: all, column: element}, 2, &scope)
	if !l.node.place {
		// quern converts a date of a list that the query calculates as DuckDB
		// does. One of a place of the input beside a text is the text of D-022.
		for i := range scope {
			scope[i].node = scope[i].node.change(unplaced)
		}
	}
	if p.place != "" {
		at := leaf(scalar(kInt), place)
		at.reads = place
		scope = append(scope, operand{node: at, values: places(l.values), column: place})
	}
	// perRow reads these alone: a value of the row can have as many values as
	// there are elements.
	own := len(scope)
	if chance(g.r, 0.5) {
		for _, o := range g.scope {
			if !o.node.alias && !o.node.foldsALambdaOfDuckDB() {
				scope = append(scope, o)
			}
		}
	}
	saved, depth, queries := g.scope, g.depth, g.queries
	g.scope, g.queries = scope, false
	g.lambdas++
	defer func() { g.scope, g.depth, g.queries = saved, depth, queries; g.lambdas-- }()
	var value, cond *node
	switch p.form {
	case filterForm:
		cond, ok = g.lambdaCondition()
	case transformForm:
		value, ok = g.lambdaValue()
	default:
		value, ok = g.lambdaValue()
		if ok && chance(g.r, 0.6) {
			cond, ok = g.lambdaCondition()
		}
	}
	if !ok || value.failing() || cond.failing() {
		return operand{}, false, false
	}
	list := l.node
	if l.kind() == kList && l.node.typ.elem.kind == kNull {
		// DuckDB reads the elements of a list that is empty in every row as JSON
		// (D-009), and quern as NULLs.
		list = call(l.node.typ, "{0}", l.node).inDuckDB("D-009", "list_transform({0}, lambda e: null)")
	}
	names := element
	if p.place != "" {
		names += ", " + place
	}
	var n *node
	switch t := l.node.typ; p.form {
	case filterForm:
		if p.place == "" && chance(g.r, 0.03) {
			names += ", "
		}
		n = call(t, "list_filter({0}, lambda "+names+": {1})", list, cond)
	case transformForm:
		if p.place == "" && chance(g.r, 0.03) {
			names += ", "
		}
		n = call(pickedType(t, value.typ), "list_transform({0}, lambda "+names+": {1})", list, value)
	default:
		switch {
		case p.place != "":
		case chance(g.r, 0.03):
			names = literalText(element)
		case chance(g.r, 0.03):
			names += ","
		}
		kids, form := []*node{list, value}, "[{1} for "+names+" in {0}]"
		if cond != nil {
			kids, form, p.cond = append(kids, cond), "[{1} for "+names+" in {0} if {2}]", true
		}
		n = op(primaryLevel, pickedType(t, value.typ), form, []int{primaryLevel, anyLevel}, kids...)
	}
	n.picks = p
	if p.form == filterForm {
		return operand{node: n, values: l.values}, true, false
	}
	values := perRow(l.values, scope[:own], value)
	return operand{node: n, values: values}, true, values != nil && cond == nil
}

// foldsAPick reports that n has an aggregate with a lambda or a list
// comprehension in it: in its argument, its ORDER BY or its FILTER. DuckDB 2.0.1
// stops at such an aggregate in the body of another pick, whatever names they
// give, and quern runs it (D-056, foldOfAPickInAPick).
func (n *node) foldsAPick() bool {
	return !n.all(func(m *node) bool {
		return !m.folds || m.all(func(k *node) bool { return k.picks == nil })
	})
}

// foldsALambdaOfDuckDB reports that n has an aggregate with a lambda in it that
// only the SQL for DuckDB has, as `list_transform(l, lambda e: null)` for a list
// that is empty in every row (D-009). In the body of a pick, DuckDB 2.0.1 stops
// at it as at an aggregate with a pick (foldsAPick), so that SQL would not have
// the result of quern, whose SQL has no such aggregate.
func (n *node) foldsALambdaOfDuckDB() bool {
	return !n.all(func(m *node) bool {
		return !m.folds || m.all(func(k *node) bool { return !strings.Contains(k.duck, "lambda ") })
	})
}

// foldsAPickInAPick reports that the body of a lambda or a list comprehension
// in q, or in a query inside it, holds an aggregate with another one in it
// (foldsAPick). The list of a pick is outside its body: DuckDB runs
// `list_filter(list(len([y for y in tags])), lambda x: x > 1)`.
func (q *query) foldsAPickInAPick() bool {
	found := false
	q.each(func(n *node) bool {
		found = found || n.foldsAPickInAPick()
		return !found
	})
	return found
}

// foldsAPickInAPick reports that the body of a lambda or a list comprehension in
// n holds an aggregate with another one in it (foldsAPick). The list of
// `= any(…)` holds none: DuckDB 2.0.1 reads that list as a query, and there it
// does not stop at such an aggregate with the internal error of D-056. It
// refuses `'web' = any(list_transform(arg_max(list_filter(l, lambda x: …), n),
// lambda x: arg_max(list_filter(l, lambda x: x.a = 'm'), n) is null))` with
// "column l must appear in the GROUP BY clause", and so a HAVING of `'true' =
// any(list_transform(k, lambda x: sum(len([s for x in m if x.a > 1])) > 1))`,
// where an inner element has the name of the outer one and the inner pick reads
// a field of it, and it runs the same query where the inner pick gives its
// element another name (measured; seeds 11 and 41 made such cases, 10684 and
// 44484, of 100,000). No listed difference counts such a refusal.
func (n *node) foldsAPickInAPick() bool {
	return !n.all(func(m *node) bool {
		// The first operand is the list.
		return m.picks == nil || !slices.ContainsFunc(m.kids[1:], (*node).foldsAPick)
	})
}

// aliasesAPick reports that n reads the alias of an item with a lambda or a list
// comprehension, also through the alias of another item that reads it, as x1 of
// `[x for x in m if x.a] as flag, len(flag) > 0 as x1`. DuckDB 2.0.1 binds the
// item again in HAVING, where it takes x.a for a column a that the query does not
// group by (picked), and so it does through x1 (measured).
func aliasesAPick(n *node, items []item) bool {
	return !n.all(func(m *node) bool {
		return !m.alias || !slices.ContainsFunc(items, func(it item) bool {
			return !it.star && it.alias != "" && name(it.alias) == m.form &&
				(!it.expr.all(func(k *node) bool { return k.picks == nil }) || aliasesAPick(it.expr, items))
		})
	})
}

// shadowsAKey reports that a lambda or a list comprehension in n reads, in its
// body, a key of GROUP BY that holds one that gives its element the same name.
// DuckDB 2.0.1 reads the list of `= any(…)` as a query, and does not take such a
// key for one there: `-1 = any(list_filter(l, lambda x: [x.a for x in m] is not
// null))` beside `group by l, [x.a for x in m]` stops with "column m must appear
// in the GROUP BY clause" (measured in the select list and HAVING). It runs with
// another name in the outer lambda, and in list_contains and IN, as quern does.
func (g *maker) shadowsAKey(n *node) bool {
	var walk func(n *node, names []string) bool
	walk = func(n *node, names []string) bool {
		if len(names) > 0 && g.isKey(n) && !n.all(func(m *node) bool { return m.picks == nil || !slices.Contains(names, m.picks.element) }) {
			return true
		}
		for i, kid := range n.kids {
			inner := names
			if n.picks != nil && i > 0 {
				// The first operand is the list, which is outside the body.
				inner = append(slices.Clone(names), n.picks.element)
			}
			if walk(kid, inner) {
				return true
			}
		}
		return false
	}
	return walk(n, nil)
}

// lambdaCondition is the condition of list_filter, or after IF.
func (g *maker) lambdaCondition() (*node, bool) {
	g.depth = 2
	return g.condition()
}

// lambdaValue is the value of list_transform, or before FOR: a condition
// sometimes, and a default for a date of the element. Where the list is a place
// of the input, the query makes a text of the date first: without that, the
// value is one that a query only prints (D-022), and what picks from the list
// goes on to read it. shown makes that one. Few elements have a date, so the
// value is mostly a default where one has.
func (g *maker) lambdaValue() (*node, bool) {
	if chance(g.r, 0.15) {
		return g.lambdaCondition()
	}
	element := elementNames[g.lambdas-1]
	dates := slices.DeleteFunc(slices.Clone(g.scope), func(o operand) bool { return o.column != element || o.kind() != kDate })
	if len(dates) > 0 && chance(g.r, 0.8) {
		if o := oneOf(g.r, dates); o.node.place && chance(g.r, 0.85) {
			return textOrDefault(g.r, o.node), true
		}
		saved := g.scope
		g.scope = dates
		defer func() { g.scope = saved }()
		o, ok := g.coalesce()
		return o.node, ok
	}
	o, ok := choose(g, operands)
	return o.node, ok
}

// failing reports that a conversion in n fails.
func (n *node) failing() bool {
	return n != nil && !n.all(func(n *node) bool { return n.fails == "" })
}

// unplaced is n as a value that the query calculates.
func unplaced(n *node) *node {
	if !n.place {
		return n
	}
	changed := *n
	changed.place = false
	return &changed
}

// pickedType is the type of a list of values of type elem that a lambda makes of a
// list of type of. Of a NULL, it makes a NULL.
func pickedType(of, elem *typ) *typ {
	if of.kind == kNull {
		return of
	}
	return &typ{kind: kList, elem: elem}
}

// places are the places of the elements of lists with these values, from 1, as
// elements writes the elements.
func places(values []value) []value {
	var out []value
	for _, v := range values {
		for i := range v.list {
			out = append(out, number(itoa(i+1)))
		}
	}
	return out
}

// perRow is, for each row, the list of the values of the place of an element in
// scope, which n is, or nil if n is no such place.
func perRow(lists []value, scope []operand, n *node) []value {
	at := slices.IndexFunc(scope, func(o operand) bool { return o.node == n })
	if at < 0 || len(scope[at].values) != len(elements(lists, false)) {
		return nil
	}
	values := scope[at].values
	var out []value
	for _, v := range lists {
		if v.kind != listValue {
			out = append(out, null)
			continue
		}
		out = append(out, list(values[:len(v.list)]...))
		values = values[len(v.list):]
	}
	return out
}

// It refers to the function that chooses among the operands.
func init() {
	operands = append(operands, rule[operand]{3, 12, "a picked list", (*maker).pickedValue})
}

// pickedValue is a list that a lambda or a list comprehension makes, its length
// or one of its elements.
func (g *maker) pickedValue() (operand, bool) {
	o, ok, exact := g.picked()
	if !ok {
		return o, false
	}
	switch n := g.r.IntN(10); {
	case n < 2:
		lengths := []value{number("0"), number("1"), number("2"), number("4")}
		return operand{node: call(scalar(kInt), "len({0})", o.node), values: lengths}, true
	case n < 3 && o.kind() == kList:
		at := oneOf(g.r, []int{1, 2, -1})
		var values []value
		for _, v := range o.values {
			values = append(values, v.at(at))
		}
		if !exact {
			values = nil
		}
		return operand{node: op(primaryLevel, o.node.typ.elem, "{0}["+itoa(at)+"]", []int{primaryLevel}, o.node), values: values}, true
	}
	return o, true
}

// inPicked is a test for a value in a list that a lambda or a list comprehension
// makes. DuckDB refuses `= any(…)` in a lambda.
func (g *maker) inPicked() (*node, bool) {
	forms := []struct {
		form  string
		level int
	}{{"{0} = any({1})", anyOfLevel}, {"list_contains({1}, {0})", primaryLevel}, {"{0} in {1}", memberLevel}}
	if g.lambdas > 0 {
		forms = forms[1:]
	}
	f := oneOf(g.r, forms)
	asks := strings.Contains(f.form, "= any(")
	for range 3 {
		l, ok, _ := g.picked()
		if ok && searchable(l, f.form) && (!asks || !l.node.foldsNoColumn() && !l.node.foldsAPickInAPick() && !g.shadowsAKey(l.node)) {
			return g.containsIn(f.form, f.level, l), true
		}
	}
	return nil, false
}

// plainerPick returns the lambdas or list comprehensions that are one step plainer
// than n: without the name of the place of the element where nothing reads it, and
// without IF.
func (n *node) plainerPick() []*node {
	p := n.picks
	if p == nil {
		return nil
	}
	var out []*node
	less := func(change func(m *node, q *lambdaPick)) {
		m, q := *n, *p
		m.picks = &q
		change(&m, &q)
		out = append(out, &m)
	}
	if p.place != "" && !slices.ContainsFunc(n.kids[1:], func(kid *node) bool { return !kid.all(func(k *node) bool { return k.reads != p.place }) }) {
		less(func(m *node, q *lambdaPick) {
			m.form = strings.Replace(m.form, p.element+", "+p.place, p.element, 1)
			q.place = ""
		})
	}
	if p.cond {
		less(func(m *node, q *lambdaPick) {
			m.form = strings.Replace(m.form, " if {2}]", "]", 1)
			m.kids = m.kids[:2]
			q.cond = false
		})
	}
	return out
}
