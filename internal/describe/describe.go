// Package describe lists what a table of the loader holds, so that a query can
// be written without guessing: every place in it with its type, how many values
// are missing, null or empty, and which values there are. The list is a table
// too, and package render prints it like the result of a query.
//
// # Rows
//
// There is one row for each place, in the order in which the places first appear
// in the input, and each is followed by the places inside it. A place that only
// some objects have is there, and so is one that is null everywhere. A name can
// be copied into a query, except for two marks:
//
//   - tags[] is any element of the list tags. In a query it is tags[1].
//   - days{} is the value of any key of the object days. One row stands for all
//     keys if they are data, such as the paths in a lock file or the days in a
//     report (keysAreData says when), and the note has the keys. A name with this
//     mark is not SQL.
//
// A name has quotes where a query needs them, and where another key differs from
// it only in case.
//
// # Columns
//
//   - name: the place.
//   - type: its type. A STRUCT is without its fields, because they have rows of
//     their own. Under the mark {}, it has the types of all keys: DATE or VARCHAR.
//   - count: how many values there can be: the rows for a column, the objects for
//     a key in them, the elements for [], and the entries for {}.
//   - missing, nulls, empty: how many of those have no such key, are null, or are
//     an empty text, list or object. A row that is null has no key at all.
//   - values: the texts, numbers, dates and so on at the place, written as in SQL,
//     each with how often it is there. The most frequent is first: 'done' (12).
//     Lists and objects are not values here. The next section says what is cut.
//   - note: what the type does not say and the next query may depend on: the
//     format of a date, why a column of dates or times is text, which types are
//     mixed, a key that differs only in case, and whole numbers that a DOUBLE
//     rounded. Where texts look like dates or times in a form that is not read,
//     it names strptime and no format, because 01/02/2026 does not say which
//     part is the month.
//
// None of the column names needs quotes in a query over the list.
//
// # Limits
//
// Claude Code shows only the start of an output of more than about 30,000
// characters, so a row is short:
//
//   - A text has at most 40 characters (maxText), and a cut one ends with "…".
//   - The values are all there if they fit into 400 characters (maxCell) and are
//     5 or fewer, or occur twice or more on average. In place of others there are
//     how many different ones there are and an extract: as many as fit if they
//     occur that often, and otherwise 3 of them. For numbers, dates and times it is
//     the smallest and the largest one.
//   - The different values of a place are counted up to 10,000 (maxDifferent). Then
//     it says "over 10000 different", and the 3 texts are the first ones.
//
// The number of rows has no limit, because a place that is left out silently
// would be taken for one that does not exist.
//
// It does no I/O. The text of a value in a column that mixes types is JSON as the
// loader writes it, without white space.
package describe

import (
	"slices"
	"strings"

	"github.com/akira-toriyama/quern/internal/value"
)

// Table returns the list for t, which has to come from the loader with all its
// columns: Table.Seen says how many values of each type a place has. The list
// for a table without columns has no rows.
func Table(t value.Table) value.Table {
	var l list
	root := &route{}
	l.inside("", []source{{
		typ:   value.StructOf(t.Columns...),
		seen:  &value.Seen{Objects: len(t.Rows), Fields: t.Seen},
		route: root,
	}})
	for _, row := range t.Rows {
		for i, v := range row {
			root.fields[i].add(v)
		}
	}
	out := value.Table{Columns: []value.Field{
		{Name: "name", Type: value.VarcharType},
		{Name: "type", Type: value.VarcharType},
		{Name: "count", Type: value.BigIntType},
		{Name: "missing", Type: value.BigIntType},
		{Name: "nulls", Type: value.BigIntType},
		{Name: "empty", Type: value.BigIntType},
		{Name: "values", Type: value.VarcharType},
		{Name: "note", Type: value.VarcharType},
	}}
	for _, p := range l.places {
		out.Rows = append(out.Rows, p.row())
	}
	return out
}

// list has the places in the order of the rows.
type list struct{ places []*place }

// place is one row of the list.
type place struct {
	name string
	// sources are the places of the input that the row stands for: one, or under
	// the mark {} one for each key.
	sources []source
	types   []string
	count   int
	// about has the notes that are known before any value is read.
	about []string
	// empty is how many values are empty, and blank how many of those are texts.
	empty, blank int
	values       tally
}

// source is a place of the input: its type, what the loader saw there, and the
// route that brings its values to their row.
type source struct {
	typ   value.Type
	seen  *value.Seen
	route *route
}

// route says which row counts the values of a source, and those inside them.
type route struct {
	to     *place
	fields []*route
	// index finds the field of a key in the text of a JSON.
	index map[string]int
	elem  *route
}

// key is a key of objects, and the places it has: one for each source of the
// objects that has the key.
type key struct {
	name    string
	sources []source
}

// add makes the row for a place and the rows for the places inside it.
func (l *list) add(name string, count int, sources []source, about ...string) {
	p := &place{name: name, sources: sources, count: count, about: about}
	for _, s := range sources {
		s.route.to = p
		if typ := short(s.typ); s.typ.Kind != value.KindNull && !slices.Contains(p.types, typ) {
			p.types = append(p.types, typ)
		}
	}
	if p.types == nil {
		p.types = []string{value.NullType.String()}
	}
	p.values.convert = len(p.types) > 1
	l.places = append(l.places, p)
	l.inside(name, sources)
}

// inside makes the rows for the keys and the elements of the values at sources.
func (l *list) inside(name string, sources []source) {
	keys, objects := keysOf(sources)
	if keysAreData(keys, objects) {
		var entries []source
		for _, k := range keys {
			entries = append(entries, k.sources...)
		}
		l.add(name+"{}", total(entries), entries, keysNote(keys, name == ""))
	} else {
		others := caseNotes(keys, name == "")
		for i, k := range keys {
			quoted := sqlName(k.name, name == "", others[i] != "")
			if name != "" {
				quoted = name + "." + quoted
			}
			l.add(quoted, objects, k.sources, others[i])
		}
	}
	// A list that is empty everywhere has no place inside it.
	if elems := elemsOf(sources); total(elems) > 0 {
		l.add(name+"[]", total(elems), elems)
	}
}

// keysOf returns the keys of the objects at sources, in the order in which they
// first appear, and how many objects there are.
func keysOf(sources []source) (keys []key, objects int) {
	index := map[string]int{}
	for _, s := range sources {
		objects += s.seen.Objects
		s.route.fields = make([]*route, len(s.typ.Fields))
		if s.typ.Kind == value.KindJSON {
			s.route.index = make(map[string]int, len(s.typ.Fields))
		}
		for i, f := range s.typ.Fields {
			s.route.fields[i] = &route{}
			if s.route.index != nil {
				s.route.index[f.Name] = i
			}
			at, ok := index[f.Name]
			if !ok {
				at = len(keys)
				index[f.Name] = at
				keys = append(keys, key{name: f.Name})
			}
			keys[at].sources = append(keys[at].sources, source{f.Type, &s.seen.Fields[i], s.route.fields[i]})
		}
	}
	return keys, objects
}

// elemsOf returns the elements of the lists at sources.
func elemsOf(sources []source) []source {
	var elems []source
	for _, s := range sources {
		if s.typ.Elem != nil {
			s.route.elem = &route{}
			elems = append(elems, source{*s.typ.Elem, s.seen.Elem, s.route.elem})
		}
	}
	return elems
}

// total returns how many values the sources have, nulls included.
func total(sources []source) int {
	n := 0
	for _, s := range sources {
		n += s.seen.Nulls + s.seen.Strings + s.seen.Numbers + s.seen.Booleans + s.seen.Lists + s.seen.Objects
	}
	return n
}

// short returns the name of a type without the fields of a STRUCT.
func short(t value.Type) string {
	switch t.Kind {
	case value.KindList:
		return short(*t.Elem) + "[]"
	case value.KindStruct:
		return "STRUCT"
	}
	return t.String()
}

func (p *place) row() []value.Value {
	nulls := 0
	for _, s := range p.sources {
		nulls += s.seen.Nulls
	}
	return []value.Value{
		value.Varchar(p.name),
		value.Varchar(strings.Join(p.types, " or ")),
		value.BigInt(int64(p.count)),
		value.BigInt(int64(p.count - total(p.sources))),
		value.BigInt(int64(nulls)),
		value.BigInt(int64(p.empty)),
		value.Varchar(p.values.String()),
		value.Varchar(p.note()),
	}
}

// add brings v, and what is inside it, to its row.
func (r *route) add(v value.Value) {
	switch v.Kind() {
	case value.KindNull:
	case value.KindList:
		if len(v.Elems()) == 0 {
			r.to.empty++
		}
		for _, elem := range v.Elems() {
			r.elem.add(elem)
		}
	case value.KindStruct:
		empty := true
		for i, field := range v.Elems() {
			if !field.IsMissing() {
				empty = false
				r.fields[i].add(field)
			}
		}
		if empty {
			r.to.empty++
		}
	case value.KindJSON:
		r.addJSON(v.Str(), 0)
	default:
		r.to.scalar(v, v.Kind() == value.KindVarchar && v.Str() == "")
	}
}

// addJSON is add for the JSON value that begins at text[at]. It returns where
// that ends.
func (r *route) addJSON(text string, at int) int {
	switch text[at] {
	case 'n':
		return at + len("null")
	case '[', '{':
		if text[at+1] == ']' || text[at+1] == '}' {
			r.to.empty++
		}
		object := text[at] == '{'
		for at++; text[at] != ']' && text[at] != '}'; {
			if text[at] == ',' {
				at++
			}
			inner := r.elem
			if object {
				end := scalarEnd(text, at)
				inner = r.fields[r.index[unquote(text[at:end])]]
				at = end + 1 // the colon
			}
			at = inner.addJSON(text, at)
		}
		return at + 1
	}
	end := scalarEnd(text, at)
	r.to.scalar(value.JSON(text[at:end]), text[at:end] == `""`)
	return end
}

// scalar counts a value that is no null, list or object.
func (p *place) scalar(v value.Value, blank bool) {
	if blank {
		p.empty++
		p.blank++
	}
	p.values.add(v)
}

// scalarEnd returns where the string, the number or the word ends that begins at
// text[at].
func scalarEnd(text string, at int) int {
	if text[at] != '"' {
		for at < len(text) && strings.IndexByte(",]}", text[at]) < 0 {
			at++
		}
		return at
	}
	for at++; text[at] != '"'; at++ {
		if text[at] == '\\' {
			at++
		}
	}
	return at + 1
}

// unquote returns the characters of a JSON string.
func unquote(text string) string {
	if !strings.Contains(text, `\`) {
		return text[1 : len(text)-1]
	}
	// The cast of a JSON to VARCHAR reads every string.
	v, _ := value.Cast(value.JSON(text), value.JSONType, value.VarcharType, nil)
	return v.Str()
}
