package value

import (
	"encoding/json/jsontext"
	"slices"
)

// This file gives one type to values that come from several places, and brings
// each value to it. It is for the `value` of json_each, a column with the
// values of all the keys of an object (D-024 in docs/duckdb-differences.md): in
// DuckDB that column is a JSON, and here it has a type as a column of the input
// has one.
//
// Package load gives a column its type from its values. The binder has no
// values, so SharedType works from the types of the keys, and follows load as
// far as those say: what load would read as one type shares it, and what it
// would read as a column that mixes types is the JSON of one (D-013). Two
// things differ, because a type does not say them. Whole numbers of several
// keys are a BIGINT where each key is one, also where one key has only numbers
// below zero and another none, which one column reads as a HUGEINT. And times
// of several keys are a TIMESTAMP where each key is one, also where the keys
// write them in different forms, which one column reads as strings.

// shape is what a value of a type is in JSON.
type shape uint8

const (
	// shapeNone: the type "NULL", of a place that has no value to say a type.
	shapeNone shape = iota
	shapeBoolean
	shapeNumber
	// shapeString: a string, and what load reads from one: a date, a time, a UUID.
	shapeString
	shapeList
	shapeObject
	// shapeAny: a JSON, which is any of them in each row, and a MAP.
	shapeAny
)

func shapeOf(t Type) shape {
	switch t.Kind {
	case KindNull:
		return shapeNone
	case KindBoolean:
		return shapeBoolean
	case KindInteger, KindBigInt, KindHugeInt, KindUHugeInt, KindBigNum, KindDouble, KindDecimal:
		return shapeNumber
	case KindVarchar, KindStringLiteral, KindDate, KindTime, KindTimestamp, KindTimestampTZ, KindUUID:
		return shapeString
	case KindList:
		return shapeList
	case KindStruct:
		return shapeObject
	}
	return shapeAny
}

// SharedType returns the type of one column that holds the values of places of
// the types given:
//
//   - Places of one type share that type.
//   - Numbers share the number type that holds all of them, as MixType says: a
//     DOUBLE if one is a DOUBLE, and a HUGEINT for a BIGINT and a HUGEINT.
//   - Strings, dates, times and UUIDs of more than one type share VARCHAR. The
//     value is then the string that the input has (Shared).
//   - Objects share an object with the keys of all of them, each of the type
//     that the places with that key share.
//   - Lists share a list of what their elements share.
//   - Anything else is a JSON, as a column that mixes types is. It knows the
//     keys inside it, as such a column does (Type.Fields).
//
// A place of the type "NULL" has no value that says a type, and does not count.
// With no other place, the column is a "NULL" too, which DuckDB has as one only
// where every place is one (Type.NullInDuckDB).
//
// The type has the mark of a value of the input (Type.Inferred) where every
// place that counts has it.
func SharedType(types []Type) Type {
	var counted []Type
	nullInDuckDB := len(types) > 0
	for _, t := range types {
		if shapeOf(t) == shapeNone {
			nullInDuckDB = nullInDuckDB && t.NullInDuckDB
			continue
		}
		counted = append(counted, t)
	}
	if len(counted) == 0 {
		return Type{Kind: KindNull, NullInDuckDB: nullInDuckDB}
	}
	first := counted[0]
	first.Allowed = nil
	as := shapeOf(first)
	if as == shapeAny || slices.ContainsFunc(counted, func(t Type) bool { return shapeOf(t) != as }) {
		return sharedJSON(counted)
	}
	inferred := !slices.ContainsFunc(counted, func(t Type) bool { return !t.Inferred })
	switch as {
	case shapeNumber:
		out := first
		for _, t := range counted[1:] {
			mixed, ok := MixType(out, t)
			if !ok {
				return sharedJSON(counted)
			}
			out = mixed
		}
		out.Inferred = inferred
		return out
	case shapeString:
		out := first
		if slices.ContainsFunc(counted, func(t Type) bool { return !t.Equal(first) }) || first.Kind == KindStringLiteral {
			out = VarcharType
		}
		out.Inferred = inferred
		return out
	case shapeList:
		elems := make([]Type, len(counted))
		for i, t := range counted {
			elems[i] = *t.Elem
		}
		out := ListOf(SharedType(elems))
		out.Inferred = inferred
		return out
	case shapeObject:
		out := StructOf(sharedFields(counted, SharedType)...)
		out.Inferred = inferred
		return out
	}
	// BOOLEAN.
	first.Inferred = inferred
	return first
}

// sharedFields returns the fields of all the types given, which are objects or
// JSONs that know their keys, in the order in which they first appear. Each has
// the type that share gives for the fields of its name.
func sharedFields(types []Type, share func([]Type) Type) []Field {
	var names []string
	of := map[string][]Type{}
	for _, t := range types {
		for _, f := range t.Fields {
			if _, seen := of[f.Name]; !seen {
				names = append(names, f.Name)
			}
			of[f.Name] = append(of[f.Name], f.Type)
		}
	}
	fields := make([]Field, len(names))
	for i, name := range names {
		fields[i] = Field{Name: name, Type: share(of[name])}
	}
	return fields
}

// sharedJSON returns the JSON of a column that holds values of the types given,
// which are not of one shape. As the JSON of a column of the input, it has the
// keys of all objects in it and what its arrays hold, for a name in a query to
// be resolved.
func sharedJSON(types []Type) Type {
	out := JSONType
	out.Inferred = !slices.ContainsFunc(types, func(t Type) bool { return !t.Inferred })
	var objects, elems []Type
	for _, t := range types {
		switch t.Kind {
		case KindStruct:
			objects = append(objects, t)
		case KindList:
			elems = append(elems, *t.Elem)
		case KindJSON:
			if t.Fields != nil {
				objects = append(objects, t)
			}
			if t.Elem != nil {
				elems = append(elems, *t.Elem)
			}
		}
	}
	if len(objects) > 0 {
		out.Fields = sharedFields(objects, sharedJSON)
	}
	if len(elems) > 0 {
		elem := sharedJSON(elems)
		out.Elem = &elem
	}
	return out
}

// Shared returns v, a value of the type from, as a value of the type to, which
// SharedType gave for from and other types. It is the value that package load
// makes of what the input has there, at a place of the type to:
//
//   - A number of another number type is that number, and keeps the text that
//     it was read from.
//   - A date, a time or a UUID among strings is the string that the input has.
//   - An object gets the keys of the others, which it does not have, and a
//     list the elements that Shared makes of its own.
//   - A value among values of other shapes is its JSON.
//
// z is the time zone of the query, for a time that the query made and that has
// to be written. The error is that of Cast, for a number that the shared type
// does not hold, which no value of the input is.
func Shared(v Value, from, to Type, z *Zone) (Value, error) {
	if v.IsNull() || from.Equal(to) {
		return v, nil
	}
	switch {
	case to.Kind == KindJSON:
		return JSON(string(appendWritten(nil, v, from, z))), nil
	case from.Kind == KindNull:
		// An object without a key, at a place where no object has one (D-009).
		return emptyObject(v, to), nil
	case to.Kind == KindVarchar:
		if src, ok := v.Source(); ok {
			return Varchar(src), nil
		}
		return Varchar(castText(v, from, z)), nil
	case to.Kind == KindList && from.Kind == KindList:
		elems := make([]Value, len(v.elems))
		for i, e := range v.elems {
			out, err := Shared(e, *from.Elem, *to.Elem, z)
			if err != nil {
				return Null, err
			}
			elems[i] = out
		}
		return List(elems).withSourceOf(v), nil
	case to.Kind == KindStruct && from.Kind == KindStruct:
		fields := make([]Value, len(to.Fields))
		for i, f := range from.Fields {
			at := slices.IndexFunc(to.Fields, func(g Field) bool { return g.Name == f.Name })
			if at < 0 || i >= len(v.elems) {
				continue
			}
			out, err := Shared(v.elems[i], f.Type, to.Fields[at].Type, z)
			if err != nil {
				return Null, err
			}
			fields[at] = out
		}
		return Struct(fields).withSourceOf(v), nil
	}
	out, err := Cast(v, from, to, z)
	if err != nil {
		return Null, err
	}
	return out.withSourceOf(v), nil
}

// withSourceOf returns v with the text that from was read from, if it has one.
func (v Value) withSourceOf(from Value) Value {
	if src, ok := from.Source(); ok {
		return v.WithSource(src)
	}
	return v
}

// appendWritten appends v, a value of the type t, as JSON: the text that the
// input has for it where it kept one, and otherwise what the query made, as
// DuckDB writes a value in a JSON. An object has the keys that its row has
// (D-031 in docs/duckdb-differences.md).
func appendWritten(dst []byte, v Value, t Type, z *Zone) []byte {
	if v.IsNull() {
		return append(dst, "null"...)
	}
	src, written := v.Source()
	switch v.kind {
	case KindJSON:
		return append(dst, v.text...)
	case KindVarchar:
		dst, _ = jsontext.AppendQuote(dst, v.text)
		return dst
	case KindBoolean:
		return append(dst, v.Text()...)
	case KindDate, KindTime, KindTimestamp, KindTimestampTZ, KindUUID:
		if !written {
			src = castText(v, t, z)
		}
		dst, _ = jsontext.AppendQuote(dst, src)
		return dst
	case KindList, KindStruct, KindMap:
		if written {
			return append(dst, src...)
		}
	default:
		return append(dst, castToJSON(v, t).text...)
	}
	switch {
	case v.kind == KindList && t.Kind == KindList:
		dst = append(dst, '[')
		for i, e := range v.elems {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = appendWritten(dst, e, *t.Elem, z)
		}
		return append(dst, ']')
	case v.kind == KindStruct && t.Kind == KindStruct:
		dst = append(dst, '{')
		first := true
		for i, e := range v.elems {
			if e.IsMissing() || i >= len(t.Fields) {
				continue
			}
			if !first {
				dst = append(dst, ',')
			}
			first = false
			dst, _ = jsontext.AppendQuote(dst, t.Fields[i].Name)
			dst = append(dst, ':')
			dst = appendWritten(dst, e, t.Fields[i].Type, z)
		}
		return append(dst, '}')
	}
	// An object without a key at a place of the type "NULL", which kept its text,
	// is above. Nothing else is left.
	return append(dst, "null"...)
}
