package gen

import (
	"slices"
	"strings"
)

// This file makes the json_each of stage 3 of docs/design.md: a table of FROM
// with a row for each key of an object. It also makes the row of the table as
// one value.

// rowItem is the row of the table as one value, which the name of the table is
// in the place of a value: `select stdin from stdin`. quern prints a row of the
// input with the keys that it has, and DuckDB with every column (D-006), which
// package compare knows. Two keys that differ only in case have other names in
// DuckDB (D-015), and a column with the name of the table goes first, so it makes
// none there. Nor does it make the row of a query in FROM or of WITH: the row
// reads every column of that query, and the generator knows what a query reads
// by the columns that it names.
func (g *maker) rowItem() (item, bool) {
	if g.table == "" || twins(g.cols) || g.in.derived {
		return item{}, false
	}
	var fields []field
	for i, c := range g.cols {
		if strings.EqualFold(c.name, g.table) || slices.ContainsFunc(g.cols[:i], func(d column) bool { return strings.EqualFold(d.name, c.name) }) {
			return item{}, false
		}
		fields = append(fields, field{name: c.name, typ: c.typ})
	}
	return item{expr: leaf(&typ{kind: kStruct, fields: fields}, name(g.table))}, len(fields) > 0
}

// eachTable is what an opened holds more if it is a json_each: the columns key
// and type beside value, which is the column of the opened.
type eachTable struct {
	// keyColumn and typeColumn are the names of the columns, and key and kind the
	// columns as a select list reads them.
	keyColumn, typeColumn string
	key, kind             *node
	// convert is the SQL that makes a value of the type of the column value of the
	// JSON that DuckDB has there, and objects returns the objects that the
	// json_each opens in an input with the given rows.
	convert string
	objects func(rows []value) []value
}

// The names that a json_each gives its table and its columns. No key of keyNames,
// alias of aliases, field of objectOf or name of an unnest has them.
var (
	eachTables  = []string{"je", "kv"}
	eachColumns = [][3]string{{"jk", "jv", "jt"}, {"name_2", "val_2", "type_2"}}
	// eachDefaults are the names of the columns without names in the alias.
	eachDefaults = [3]string{"key", "value", "type"}
)

// has reports that name is a column of the table.
func (o *opened) has(name string) bool {
	return name != "" && (name == o.column || o.each != nil && (name == o.each.keyColumn || name == o.each.typeColumn))
}

// rowKey is the column that tells the rows of the table for one row of the input
// apart: the key of a json_each, and the element of an unnest.
func (o *opened) rowKey() *node {
	if o.each != nil {
		return o.each.key
	}
	return o.elem
}

// duckTypes are the names of DuckDB for the types of a value of json_each.
var duckTypes = map[kind]string{
	kBool: "BOOLEAN", kInt: "BIGINT", kHuge: "HUGEINT", kDouble: "DOUBLE", kText: "VARCHAR",
	kDate: "DATE", kTime: "TIME", kStamp: "TIMESTAMP", kStampTZ: "TIMESTAMPTZ", kUUID: "UUID",
}

// structure is the JSON that tells json_transform of DuckDB to make a value of
// the type t, and false if t has a part without a type there: a mix, or a list
// or an object that is empty in every row.
func structure(t *typ) (string, bool) {
	switch t.kind {
	case kList:
		elem, ok := structure(t.elem)
		return "[" + elem + "]", ok
	case kStruct:
		var fields []string
		for _, f := range t.fields {
			of, ok := structure(f.typ)
			if !ok {
				return "", false
			}
			fields = append(fields, quoteJSON(f.name)+":"+of)
		}
		return "{" + strings.Join(fields, ",") + "}", len(fields) > 0
	}
	name, ok := duckTypes[t.kind]
	return quoteJSON(name), ok
}

// written reports that a value of the kind is read from a string of the input.
func written(k kind) bool {
	return slices.Contains([]kind{kText, kDate, kTime, kStamp, kStampTZ, kUUID}, k)
}

// merged is the type that holds the values of both types, as value.SharedType
// makes it of the types of two keys, and false if they share none but a mix.
func merged(a, b *typ) (*typ, bool) {
	number := func(k kind) bool { return k == kInt || k == kHuge || k == kDouble }
	switch {
	case a.kind == kNull:
		return b, true
	case b.kind == kNull:
		return a, true
	case number(a.kind) && number(b.kind):
		switch {
		case a.kind == kDouble || b.kind == kDouble:
			return scalar(kDouble), true
		case a.kind == kInt && b.kind == kInt:
			return a, true
		}
		return scalar(kHuge), true
	case a.kind == kText && b.kind == kText:
		return &typ{kind: kText, numeric: a.numeric && b.numeric}, true
	case written(a.kind) && written(b.kind) && a.kind != b.kind:
		// Two kinds that are read from a string share the text of the input, which
		// DuckDB has only for a date: it writes a time in its own form.
		return scalar(kText), (a.kind == kText || a.kind == kDate) && (b.kind == kText || b.kind == kDate)
	case a.kind != b.kind:
		return nil, false
	case a.kind == kList:
		elem, ok := merged(a.elem, b.elem)
		return &typ{kind: kList, elem: elem}, ok
	case a.kind == kStruct:
		fields := slices.Clone(a.fields)
		for _, f := range b.fields {
			at := slices.IndexFunc(fields, func(g field) bool { return g.name == f.name })
			if at < 0 {
				fields = append(fields, f)
				continue
			}
			both, ok := merged(fields[at].typ, f.typ)
			if !ok {
				return nil, false
			}
			fields[at] = field{name: f.name, typ: both}
		}
		return &typ{kind: kStruct, fields: fields}, true
	}
	return a, a.kind != kMixed
}

// sharedType is the type of the column value of a json_each over an object with
// these fields, as value.SharedType makes it, and the SQL that makes a value of
// that type of the JSON that DuckDB has in the column (D-024). ok is false for
// the fields that the generator leaves out: those that share only a mix, unless
// DuckDB writes the values of each inside a JSON as the input does, and those
// with a part that is a mix, or empty in every row.
func sharedType(fields []field) (t *typ, inDuckDB string, ok bool) {
	var types []*typ
	for _, f := range fields {
		if f.typ.kind != kNull {
			types = append(types, f.typ)
		}
	}
	if len(types) == 0 {
		return nil, "", false
	}
	t, ok = types[0], true
	for _, other := range types[1:] {
		if ok {
			t, ok = merged(t, other)
		}
	}
	if !ok {
		// A mix, of the kinds that DuckDB writes inside a JSON as the input does.
		// Kinds that are all read from a string share a text and no mix.
		if slices.ContainsFunc(types, func(t *typ) bool { return !slices.Contains([]kind{kBool, kInt, kText, kDate}, t.kind) }) ||
			!slices.ContainsFunc(types, func(t *typ) bool { return !written(t.kind) }) {
			return nil, "", false
		}
		numeric := !slices.ContainsFunc(types, func(t *typ) bool { return t.kind == kDate || t.kind == kText && !t.numeric })
		return &typ{kind: kMixed, numeric: numeric}, "nullif(value, 'null'::json)", true
	}
	how, ok := structure(t)
	switch {
	case !ok:
		return nil, "", false
	case t.kind == kList || t.kind == kStruct:
		return t, "json_transform(value, " + literalText(how) + ")", true
	case t.kind == kText:
		return t, "value->>'$'", true
	case slices.Contains([]kind{kDate, kTime, kStamp, kStampTZ, kUUID}, t.kind):
		return t, "cast(value->>'$' as " + duckTypes[t.kind] + ")", true
	}
	return t, "cast(value as " + duckTypes[t.kind] + ")", true
}

// eachCall is json_each(object) in FROM, for an object with a field at a place
// of the input of the case. DuckDB gets a query in its place (inDuckDB). ok is
// false if an object lacks a key and another key is null, which DuckDB cannot
// tell apart.
func (g *maker) eachCall(o operand) (n *node, each *eachTable, ok bool) {
	t := o.node.typ
	if t.kind != kStruct || len(t.fields) == 0 || !o.node.place || o.node.alias || o.of == nil {
		return nil, nil, false
	}
	shared, convert, ok := sharedType(t.fields)
	if !ok {
		return nil, nil, false
	}
	if lacks, nulls := keysIn(t, o.of(g.in.rows)); lacks && nulls {
		return nil, nil, false
	}
	n = call(shared, "json_each({0})", o.node.change(g.qualifyUser))
	each = &eachTable{convert: convert, objects: o.of}
	return n.inDuckDB("D-024", each.inDuckDB(n, nil)), each, true
}

// keysIn reports that one of the objects lacks a key that another has, and that
// one has a key whose value is null.
func keysIn(t *typ, objects []value) (lacks, nulls bool) {
	for _, v := range objects {
		if v.kind != objectValue {
			continue
		}
		for _, f := range t.fields {
			at := slices.IndexFunc(v.members, func(m member) bool { return m.key == f.name })
			lacks = lacks || at < 0
			nulls = nulls || at >= 0 && v.members[at].value.isNull()
		}
	}
	return lacks, nulls
}

// inDuckDB is the query that DuckDB gets for the json_each call, over an input
// with these rows (D-024). It gives the column value the type that it has in
// quern. DuckDB has a key that the object of a row lacks with a null, and quern
// has no row for it: if an object lacks a key, the query leaves out the keys that
// are null, none of which the objects have then (eachFits).
func (e *eachTable) inDuckDB(call *node, rows []value) string {
	where := ""
	if lacks, _ := keysIn(call.kids[0].typ, e.objects(rows)); lacks {
		where = " where type <> 'NULL'"
	}
	return "(select key, " + e.convert + " as value, type from json_each(" + call.kids[0].sql(anyLevel, true) + ")" + where + ")"
}

// eachFits reports that DuckDB can be given each json_each of the query, and of
// the queries in it, over an input with these rows: no object that one opens
// lacks a key beside a key that is null. Shrink makes such inputs.
func (q *query) eachFits(rows []value) bool {
	for _, at := range append(q.allInner(), q) {
		for _, u := range at.from {
			if u.each == nil {
				continue
			}
			if lacks, nulls := keysIn(u.call.kids[0].typ, u.each.objects(rows)); lacks && nulls {
				return false
			}
		}
	}
	return true
}

// entries are the keys, the values and the types that json_each makes of the
// objects, in the order of the fields. outer adds a NULL for an object without a
// key.
func entries(t *typ, objects []value, outer bool) (keys, values, types []value) {
	for _, v := range objects {
		before := len(keys)
		for _, f := range t.fields {
			at := slices.IndexFunc(v.members, func(m member) bool { return m.key == f.name })
			if v.kind != objectValue || at < 0 {
				continue
			}
			keys, values, types = append(keys, text(f.name)), append(values, v.members[at].value), append(types, text(typeOf(v.members[at].value)))
		}
		if outer && len(keys) == before {
			keys, values, types = append(keys, null), append(values, null), append(types, null)
		}
	}
	return keys, values, types
}

// typeOf is a name that the column type can have for v. It is a value to compare
// the column with, and not what the column holds in the row: that is up to the
// type of the key in all rows.
func typeOf(v value) string {
	switch v.kind {
	case nullValue:
		return "NULL"
	case boolValue:
		return "BOOLEAN"
	case numberValue:
		switch {
		case strings.ContainsAny(v.text, ".eE"):
			return "DOUBLE"
		case strings.HasPrefix(v.text, "-"):
			return "BIGINT"
		}
		return "UBIGINT"
	case listValue:
		return "ARRAY"
	case objectValue:
		return "OBJECT"
	}
	return "VARCHAR"
}

// fromEach adds tables of json_each to FROM, and their columns to the scope.
// Two keys that differ only in case make * a list of columns for DuckDB, which
// has no room for them.
func (g *maker) fromEach(q *query) {
	if g.stage < 3 || twins(g.cols) || !chance(g.r, 0.12) {
		return
	}
	// A column of the table with the name of a column of json_each makes that
	// name mean two columns.
	named := !slices.ContainsFunc(g.cols, func(c column) bool {
		return slices.ContainsFunc(eachDefaults[:], func(d string) bool { return strings.EqualFold(c.name, d) })
	})
	order := g.r.Perm(len(eachTables))
	for i := range oneOf(g.r, []int{1, 1, 1, 1, 2}) {
		o, ok := g.find(func(o operand) bool {
			_, _, ok := g.eachCall(o)
			return ok
		})
		if !ok {
			return
		}
		call, each, _ := g.eachCall(o)
		u := &opened{call: call, table: eachTables[order[i]], alias: asTableAndColumn, each: each}
		names := eachColumns[order[i]]
		switch n := g.r.IntN(10); {
		case n < 5:
		case n < 6:
			u.alias = tableAndColumn
		case n < 8 && named:
			u.alias, names = asTable, eachDefaults
		case named:
			u.alias, u.table, names = noAlias, "json_each", eachDefaults
		}
		// Only one table has the names that json_each gives its columns.
		named = named && u.alias != asTable && u.alias != noAlias
		u.each.keyColumn, u.column, u.each.typeColumn = names[0], names[1], names[2]
		u.join = oneOf(g.r, []joinForm{comma, comma, comma, comma, comma, crossJoin, crossJoin, joinOnTrue, innerJoinOnTrue, leftJoin, leftJoin, leftJoin, leftOuterJoin})
		u.lateral = chance(g.r, 0.1)
		column := func(t *typ, column string) *node {
			form := name(column)
			if chance(g.r, 0.3) || u.alias == noAlias && chance(g.r, 0.4) {
				form = name(u.table) + "." + form
			}
			n := leaf(t, form)
			n.reads, n.place = column, true
			return n
		}
		u.each.key, u.elem, u.each.kind = column(scalar(kText), names[0]), column(call.typ, names[1]), column(scalar(kText), names[2])
		keys, values, types := entries(o.node.typ, o.values, u.join.outer())
		q.from = append(q.from, u)
		g.from = q.from
		g.scope = append(g.scope, operand{node: u.each.key, values: keys, column: names[0]})
		g.expand(operand{node: u.elem, values: values, column: names[1]}, 2, &g.scope)
		g.scope = append(g.scope, operand{node: u.each.kind, values: types, column: names[2]})
	}
}
