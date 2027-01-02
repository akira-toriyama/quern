package gen

import (
	"slices"
	"strings"
)

// This file makes the arrows and the to_json of stage 3 of docs/design.md. The
// result of ->> is a text, which every other rule takes as a text. A JSON, which
// -> and to_json make, is in a query only where quern runs it and where its text
// does not depend on the keys of the row (D-031): as the left side of another
// arrow, and as the text that ::varchar makes of a value without an object in it.

// arrowText is a text that ->> reads: the text under a key of an object, in one
// of the ways to write that, or an element of a list of texts.
func (g *maker) arrowText() (operand, bool) {
	o, ok := g.find(func(o operand) bool {
		t := o.node.typ
		switch t.kind {
		case kStruct:
			return slices.ContainsFunc(t.fields, func(f field) bool { return arrowKey(t, f) })
		case kList:
			return t.elem.kind == kText
		}
		return false
	})
	if !ok {
		return o, false
	}
	t := o.node.typ
	if t.kind == kList {
		// The place counts from 0 after an arrow, and from the end below it.
		n := oneOf(g.r, []int{0, 1, -1, 8})
		at := n + 1
		if n < 0 {
			at = n
		}
		values := mapRows(o.values, func(v value) value { return v.at(at) })
		return operand{node: arrow(t.elem, "{0}->>"+itoa(n), o.node), values: values, column: o.column}, true
	}
	var keys []field
	for _, f := range t.fields {
		if arrowKey(t, f) {
			keys = append(keys, f)
		}
	}
	f := oneOf(g.r, keys)
	values := mapRows(o.values, func(v value) value { return v.get(f.name) })
	form := oneOf(g.r, []string{
		"{0}->>'" + f.name + "'",
		"{0} ->> '$." + f.name + "'",
		"{0}->>'/" + f.name + "'",
		"{0}->'" + f.name + "'->>'$'",
		"{0}->'$'->>'" + f.name + "'",
		"json_extract({0}, '" + f.name + "')->>'$'",
	})
	n := arrow(f.typ, form, o.node)
	if strings.HasPrefix(form, "json_extract(") {
		n = op(signLevel, f.typ, form, []int{anyLevel}, o.node)
	}
	return operand{node: n, values: values, column: o.column}, true
}

// arrow is a chain of arrows over the value kid. An arrow binds looser than a
// cast, a field and an element, and tighter than a comparison.
func arrow(t *typ, form string, kid *node) *node {
	return op(signLevel, t, form, []int{primaryLevel}, kid)
}

// arrowKey reports that f is a text under a key that a path can name as it is,
// and that no other key of t has in another case (D-015).
func arrowKey(t *typ, f field) bool {
	if f.typ.kind != kText || !word.MatchString(f.name) {
		return false
	}
	return !slices.ContainsFunc(t.fields, func(o field) bool { return o.name != f.name && strings.EqualFold(o.name, f.name) })
}

// jsonText is the text of the JSON that to_json, or json_extract with the path of
// the whole value, makes of a value. The value has no object in it, whose keys DuckDB has
// for every row (D-031), no whole number that DuckDB has as a DOUBLE (D-011), and
// no mix of types.
func (g *maker) jsonText() (operand, bool) {
	o, ok := g.find(func(o operand) bool { return jsonPlain(o.node.typ) })
	if !ok {
		return o, false
	}
	form := "to_json({0})"
	if o.kind() != kText && o.node.place && chance(g.r, 0.4) {
		// json_extract reads a text as the JSON that it holds, and takes no whole
		// number that the query writes, as DuckDB takes none.
		form = "json_extract({0}, '$')"
	}
	made := call(scalar(kText), form, o.node)
	if chance(g.r, 0.3) {
		return operand{node: call(scalar(kText), "cast({0} as varchar)", made)}, true
	}
	return operand{node: op(primaryLevel, scalar(kText), "{0}::varchar", []int{primaryLevel}, made)}, true
}

func jsonPlain(t *typ) bool {
	switch t.kind {
	case kText, kInt, kDouble, kBool:
		return true
	case kList:
		return t.elem.kind != kList && jsonPlain(t.elem)
	}
	return false
}
