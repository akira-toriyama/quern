// Package jsonschema reads a JSON Schema into the columns of the rows that it
// describes: their names, their types and the values that they can hold. It
// never reads a row, and it checks no data against the schema.
//
// The schema describes one row (an object) or the whole input (an array of
// objects). These keywords are read, and give the types that DuckDB infers
// from data of the same shape:
//
//	type, enum            string is VARCHAR, integer BIGINT, number DOUBLE,
//	                      boolean BOOLEAN; several types beside null are JSON
//	format                of a string: date is DATE, date-time TIMESTAMPTZ,
//	                      uuid UUID
//	items                 LIST
//	properties, required  STRUCT
//	additionalProperties  MAP(VARCHAR, …), of an object without properties
//	$ref                  the schema at that place of the same document,
//	                      together with the keywords beside the $ref
//
// The NULL type, for a column or inside a nested type, means that the schema
// does not say which type the values there have. The data decides, as it does
// without a schema. An object whose keys the schema does not name is such a
// case, because the data can make it a STRUCT or a MAP. A column of nothing but
// null has the same type, and the data gives it that type too.
//
// Without type, the keywords that speak of one type stand for it: properties
// for an object, items for an array.
//
// Every other keyword that restricts a value is returned in Schema.Unchecked,
// and so is one from the list above where it has no effect on the result.
//
// Beside a malformed schema, Read refuses one that contradicts itself, one that
// does not name the keys of a row, and one with a $ref that leads out of the
// document or back to a schema that contains it.
package jsonschema

import (
	"cmp"
	"io"
	"slices"

	"github.com/akira-toriyama/quern/internal/value"
)

// Schema is what a JSON Schema says about the rows.
type Schema struct {
	// Columns are in the order of properties. A key that only required names
	// comes after them. There is at least one column.
	Columns []Column
	// Unchecked are in the order of the document.
	Unchecked []Unchecked
}

// Column is one key of the rows. The Allowed of its type, or of a type nested
// in it, holds the values that enum lists there, without null. Only a
// VARCHAR, a BIGINT, a DOUBLE and a BOOLEAN have it: enum is in
// Schema.Unchecked for any other type.
type Column struct {
	value.Field
	// Nullable reports that a row can lack the key or have null there.
	Nullable bool
}

// Unchecked is a keyword that restricts the data and that quern does not hold
// the data to.
type Unchecked struct {
	Keyword string
	// At is the place of the keyword in the document, written as a $ref
	// writes it: #/properties/id/pattern.
	At string
}

// Read reads the schema until r ends. The error is a *diag.Error that names
// the place in the document: schema-parse when the schema cannot be read, and
// internal when r itself fails.
func Read(r io.Reader) (*Schema, error) {
	root, err := parse(r)
	if err != nil {
		return nil, err
	}
	rd := &reader{root: root}
	row, err := rd.row()
	if err != nil {
		return nil, err
	}
	columns, err := rd.columns(row)
	if err != nil {
		return nil, err
	}
	if len(columns) == 0 {
		return nil, row.errorf("names no columns").WithHint(rowHint)
	}
	rd.leave(row)
	return &Schema{Columns: columns, Unchecked: rd.report()}, nil
}

const rowHint = "a schema describes one row, or an array of rows, with type: object and properties"

// reader walks the schemas from the root and collects the keywords that it
// does not use.
type reader struct {
	root   *node
	unused []*node
}

// use is a schema, or a part of one, that applies to a place in the data, and
// the one that it was reached from: the schema around it, or the one whose
// $ref names it.
type use struct {
	*node
	from *use
}

// inside reports whether u was reached through n.
func (u *use) inside(n *node) bool {
	for ; u != nil; u = u.from {
		if u.node == n {
			return true
		}
	}
	return false
}

// place is what all the schemas that apply to one place in the data say about
// the value there.
type place struct {
	*node
	// types are the types that the value can have. anyType means that nothing
	// says which.
	types types
	// keywords are those still to be used, by name. A keyword occurs more than
	// once when a $ref has it beside it too; the nearest one is first.
	keywords map[string][]*use
}

// take returns the keywords called name and marks them as used.
func (p *place) take(name string) []*use {
	found := p.keywords[name]
	delete(p.keywords, name)
	return found
}

// annotations are the keywords that restrict nothing.
var annotations = map[string]bool{
	"$schema": true, "$id": true, "$anchor": true, "$dynamicAnchor": true,
	"$vocabulary": true, "$comment": true, "$defs": true, "definitions": true,
	"title": true, "description": true, "default": true, "examples": true,
	"deprecated": true, "readOnly": true, "writeOnly": true,
}

// open combines the schemas in uses and those that they refer to.
func (rd *reader) open(uses ...*use) (*place, error) {
	p := &place{node: uses[0].node, types: anyType, keywords: map[string][]*use{}}
	for i := 0; i < len(uses); i++ {
		u := uses[i]
		switch {
		case u.isTrue():
			continue
		case u.isFalse():
			return nil, u.errorf("is false, which allows no value")
		case !u.isObject():
			return nil, u.errorf("is %s, and a schema is an object", u.describe())
		}
		for _, kw := range u.kids {
			switch {
			case kw.name == "$ref":
				target, err := rd.target(kw)
				if err != nil {
					return nil, err
				}
				if u.inside(target) {
					return nil, kw.errorf("refers back to #%s, which it is a part of, and no column type can contain itself", target.at)
				}
				if !slices.ContainsFunc(uses, func(o *use) bool { return o.node == target }) {
					uses = append(uses, &use{target, u})
				}
			case kw.name == "$id" && u.node != rd.root && !isAnchor(kw):
				return nil, kw.errorf("starts another schema inside this one, which is not supported: a $ref in it is relative to that schema")
			case annotations[kw.name], kw.name == "additionalProperties" && kw.allowsAll():
			default:
				p.keywords[kw.name] = append(p.keywords[kw.name], &use{kw, u})
			}
		}
	}
	return p, p.decideTypes()
}

// isAnchor reports whether an $id only names its place, as in draft 7 and
// before: "#lane".
func isAnchor(id *node) bool {
	s, ok := id.str()
	return ok && s != "" && s[0] == '#'
}

// decideTypes sets p.types from type and enum, and without either from the
// keywords that apply to one type only.
func (p *place) decideTypes() error {
	declared := p.take("type")
	for _, kw := range declared {
		t, err := kw.typeNames()
		if err != nil {
			return err
		}
		if p.types&t == 0 {
			return kw.errorf("allows no type that the schemas joined to it by $ref allow too")
		}
		p.types &= t
	}
	if enum := p.keywords["enum"]; len(enum) > 0 {
		list := enum[0]
		if !list.isArray() || len(list.kids) == 0 {
			return list.errorf("is %s, and enum is an array of values", list.describe())
		}
		var listed types
		for _, v := range list.kids {
			listed |= v.typeOf() & p.types
		}
		if listed == 0 {
			return list.errorf("lists no value of the type that the schema gives")
		}
		if len(declared) > 0 && listed&numberType != 0 {
			// type: number with enum: [1, 2] is still a number.
			listed |= numberType
		}
		p.types &= listed
		return nil
	}
	if len(declared) > 0 {
		return nil
	}
	var implied types
	for _, name := range []string{"properties", "required", "additionalProperties"} {
		if len(p.keywords[name]) > 0 {
			implied |= objectType
		}
	}
	if len(p.keywords["items"]) > 0 {
		implied |= arrayType
	}
	if implied != 0 {
		p.types = implied | nullType
	}
	return nil
}

// row finds the schema of one row.
func (rd *reader) row() (*place, error) {
	p, err := rd.open(&use{node: rd.root})
	if err != nil {
		return nil, err
	}
	if p.types&^nullType == arrayType {
		items := p.takeItems()
		if len(items) == 0 {
			return nil, p.errorf("is an array that does not say what its items are").WithHint(rowHint)
		}
		rd.leave(p)
		if p, err = rd.open(items...); err != nil {
			return nil, err
		}
	}
	if p.types&^nullType != objectType {
		return nil, p.errorf("does not say that a row is an object").WithHint(rowHint)
	}
	return p, nil
}

// columns reads the members of the object at p.
func (rd *reader) columns(p *place) ([]Column, error) {
	var names []string
	members := map[string][]*use{}
	for _, kw := range p.take("properties") {
		if !kw.isObject() {
			return nil, kw.errorf("is %s, and properties is an object of schemas", kw.describe())
		}
		for _, member := range kw.kids {
			if members[member.name] == nil {
				names = append(names, member.name)
			}
			members[member.name] = append(members[member.name], &use{member, kw})
		}
	}
	required := map[string]bool{}
	for _, kw := range p.take("required") {
		if !kw.isArray() {
			return nil, kw.errorf("is %s, and required is an array of names", kw.describe())
		}
		for _, kid := range kw.kids {
			name, ok := kid.str()
			if !ok {
				return nil, kid.errorf("is %s, and required is an array of names", kid.describe())
			}
			required[name] = true
			if members[name] == nil {
				names = append(names, name)
				members[name] = []*use{{anything, kw}}
			}
		}
	}
	var columns []Column
	for _, name := range names {
		if slices.ContainsFunc(members[name], func(u *use) bool { return u.isFalse() }) {
			// No row can have this key.
			continue
		}
		member, err := rd.open(members[name]...)
		if err != nil {
			return nil, err
		}
		nullable := !required[name] || member.types&nullType != 0
		t, err := rd.typeAt(member)
		if err != nil {
			return nil, err
		}
		columns = append(columns, Column{Field: value.Field{Name: name, Type: t}, Nullable: nullable})
	}
	return columns, nil
}

// typeAt returns the type of the values at p, and leaves the keywords that had
// no part in it to Schema.Unchecked.
func (rd *reader) typeAt(p *place) (t value.Type, err error) {
	switch p.types &^ nullType {
	case 0:
		p.take("enum") // It lists null and nothing else.
	case anyType &^ nullType:
	case booleanType:
		t = value.BooleanType
	case integerType:
		t = value.BigIntType
	case fractionType, numberType:
		t = value.DoubleType
	case stringType:
		t, err = p.stringType()
	case arrayType:
		t, err = rd.listType(p)
	case objectType:
		t, err = rd.objectType(p)
	default:
		t = value.JSONType
	}
	if err != nil {
		return t, err
	}
	switch t.Kind {
	case value.KindVarchar, value.KindBigInt, value.KindDouble, value.KindBoolean:
		if enum := p.keywords["enum"]; len(enum) > 0 {
			p.keywords["enum"] = enum[1:]
			if t.Allowed, err = p.allowed(enum[0], t.Kind); err != nil {
				return t, err
			}
		}
	}
	rd.leave(p)
	return t, nil
}

// formats are the formats that change the type of a string. "time" is not one
// of them: it demands an offset, and DuckDB keeps a time with an offset as a
// VARCHAR.
var formats = map[string]value.Type{
	"date":      value.DateType,
	"date-time": value.TimestampTZType,
	"uuid":      value.UUIDType,
}

func (p *place) stringType() (value.Type, error) {
	for i, kw := range p.keywords["format"] {
		name, ok := kw.str()
		if !ok {
			return value.Type{}, kw.errorf("is %s, and format is a string", kw.describe())
		}
		if t, ok := formats[name]; ok {
			p.keywords["format"] = slices.Delete(p.keywords["format"], i, i+1)
			return t, nil
		}
	}
	return value.VarcharType, nil
}

// takeItems returns the schemas of every element of the array at p, or
// nothing when the elements do not share one: items as an array and
// prefixItems give each position its own.
func (p *place) takeItems() []*use {
	if len(p.keywords["prefixItems"]) > 0 ||
		slices.ContainsFunc(p.keywords["items"], func(u *use) bool { return u.isArray() || u.isFalse() }) {
		return nil
	}
	return p.take("items")
}

func (rd *reader) listType(p *place) (value.Type, error) {
	items := p.takeItems()
	if len(items) == 0 {
		return value.ListOf(value.NullType), nil
	}
	elem, err := rd.nested(items)
	return value.ListOf(elem), err
}

func (rd *reader) objectType(p *place) (value.Type, error) {
	// additionalProperties covers every key only when no other keyword names
	// some of them.
	if len(p.keywords["properties"]) == 0 && len(p.keywords["patternProperties"]) == 0 {
		if rest := p.keywords["additionalProperties"]; len(rest) > 0 && !slices.ContainsFunc(rest, func(u *use) bool { return u.isFalse() }) {
			val, err := rd.nested(p.take("additionalProperties"))
			return value.MapOf(value.VarcharType, val), err
		}
	}
	columns, err := rd.columns(p)
	if err != nil || len(columns) == 0 {
		return value.NullType, err
	}
	fields := make([]value.Field, len(columns))
	for i, c := range columns {
		fields[i] = c.Field
	}
	return value.StructOf(fields...), nil
}

func (rd *reader) nested(uses []*use) (value.Type, error) {
	p, err := rd.open(uses...)
	if err != nil {
		return value.Type{}, err
	}
	return rd.typeAt(p)
}

// allowed returns the values that enum lists and the type allows, as values of
// that kind.
func (p *place) allowed(enum *use, kind value.Kind) ([]value.Value, error) {
	var values []value.Value
	for _, kid := range enum.kids {
		if t := kid.typeOf(); t&p.types == 0 || t == nullType {
			continue
		}
		v, ok := kid.value(kind)
		if !ok {
			return nil, kid.errorf("is %s, which does not fit in a %s", kid.raw, value.Type{Kind: kind})
		}
		values = append(values, v)
	}
	return values, nil
}

// leave records the keywords of p that nothing took.
func (rd *reader) leave(p *place) {
	for _, uses := range p.keywords {
		for _, u := range uses {
			rd.unused = append(rd.unused, u.node)
		}
	}
}

func (rd *reader) report() []Unchecked {
	// A schema that several places refer to left its keywords once for each.
	slices.SortFunc(rd.unused, func(a, b *node) int { return cmp.Compare(a.seq, b.seq) })
	var unchecked []Unchecked
	for _, n := range slices.Compact(rd.unused) {
		unchecked = append(unchecked, Unchecked{Keyword: n.name, At: "#" + string(n.at)})
	}
	return unchecked
}
