package fn

import (
	"slices"
	"strconv"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

// This file has the two functions that the binder calls by itself, and that are
// in no Group, because a query cannot call them where it calls a function.

// JSONEach is json_each, a table of FROM: `from stdin, json_each(deps)` has a
// row for each key of deps. The function returns those rows for one value, as a
// list of entries, and the plan opens the list as it opens one of unnest. An
// entry is a STRUCT with the columns of the table, in the order of EachColumns.
//
// What the value is decides its entries, as in DuckDB 2.0.1:
//
//   - An object has one for each key that its row has. DuckDB has one for each
//     key of all rows (D-024 in docs/duckdb-differences.md).
//   - A list has one for each element, whose key is its place from 0, as a text.
//   - Any other value has one, without a key.
//   - NULL has none.
//
// The column value has one type for all entries, which the type of the argument
// gives (value.SharedType), and a null in it is NULL. In DuckDB it is a JSON.
// The column type is what json_type says of the value.
//
// Of a JSON that the query made (value.KindDocument), as in
// json_each(to_json(deps)), the column value is such a JSON, as in DuckDB: a
// null in it is a value, and no NULL.
var JSONEach = &Func{Name: "json_each", Bind: bindEach}

// EachColumns are the names of the columns of json_each. DuckDB has five more,
// which say where an entry is in the document.
var EachColumns = [...]string{"key", "value", "type"}

func bindEach(args []Operand) (*Impl, error) {
	const (
		name = "json_each"
		want = "write json_each(object), as in from stdin, json_each(deps)"
	)
	if len(args) != 1 {
		return nil, refuse(name, want, args)
	}
	t := args[0].Type
	param, ofText := t, false
	switch t.Kind {
	case value.KindVarchar, value.KindStringLiteral:
		// A text has to hold JSON itself, as for every function of JSON.
		param, ofText = value.JSONType, true
	case value.KindInteger, value.KindBigInt, value.KindHugeInt, value.KindUHugeInt:
		if args[0].Const != nil { // DuckDB takes 1.5 and not 5, as documentType says
			return nil, refuse(name, want, args)
		}
	case value.KindStruct, value.KindMap:
		if t.HoldsDocument() {
			// The values of its entries would share one type, and a JSON that a
			// query made shares none with a value of another type.
			return nil, diag.Errorf(diag.UnsupportedSyntax, "quern cannot open an object that holds a JSON which the query made with %s in this version: to_json makes one JSON of the whole object, and %s opens that", name, name)
		}
	}
	if _, ok := timesAsText(param); !ok {
		return nil, diag.Errorf(diag.UnsupportedSyntax, "quern cannot read a %s with %s in this version: %s", t, name, diag.Elsewhere)
	}
	val := eachValue(param)
	entry := value.StructOf(
		value.Field{Name: EachColumns[0], Type: value.VarcharType},
		value.Field{Name: EachColumns[1], Type: val},
		value.Field{Name: EachColumns[2], Type: value.VarcharType},
	)
	return &Impl{Params: []value.Type{param}, Result: value.ListOf(entry), Scalar: func(args Args) (value.Value, error) {
		v, err := args.Arg(0)
		if err != nil || v.IsNull() {
			return value.Null, err
		}
		var entries []value.Value
		add := func(key value.Value, n node) error {
			shared := value.JSONNull
			switch {
			case val.Kind == value.KindDocument:
				// What is inside a JSON that a query made is such a JSON, and a null
				// in it is one too.
				shared = jsonDocument(n)
			case n.shape() != shapeNull:
				if shared, err = value.Shared(n.val, n.typ, val, args.Zone()); err != nil {
					return err
				}
			}
			if ofText && shared.Kind() == value.KindJSON {
				// As a nested value of the input is kept, and as DuckDB writes it:
				// without the spaces between its parts.
				shared = value.JSON(value.JSONText(shared.Str()))
			}
			entries = append(entries, value.Struct([]value.Value{key, shared, value.Varchar(eachType(n))}))
			return nil
		}
		doc := document(v, param)
		switch doc.shape() {
		case shapeObject:
			for key, child := range doc.children() {
				if err := add(value.Varchar(key), child); err != nil {
					return value.Null, err
				}
			}
		case shapeArray:
			at := 0
			for _, child := range doc.children() {
				if err := add(value.Varchar(strconv.Itoa(at)), child); err != nil {
					return value.Null, err
				}
				at++
			}
		default:
			if err := add(value.Null, doc); err != nil {
				return value.Null, err
			}
		}
		return value.List(entries), nil
	}}, nil
}

// eachValue returns the type of the column value of json_each over a value of
// the type t: the one type that the values of all its entries share.
func eachValue(t value.Type) value.Type {
	switch t.Kind {
	case value.KindStruct:
		types := make([]value.Type, len(t.Fields))
		for i, f := range t.Fields {
			types[i] = f.Type
		}
		return value.SharedType(types)
	case value.KindList:
		return *t.Elem
	case value.KindJSON:
		// What is inside a JSON is a JSON, with the keys that it is known to have.
		inside := []value.Type{{Kind: value.KindJSON, Inferred: t.Inferred}}
		for _, f := range t.Fields {
			inside = append(inside, f.Type)
		}
		if t.Elem != nil {
			inside = append(inside, *t.Elem)
		}
		return value.SharedType(inside)
	case value.KindNull:
		return value.NullIn(t)
	}
	// One entry, which is the value itself.
	return t
}

// eachType returns the type of an entry as json_type names it. A date, a time and
// a UUID are strings in JSON.
func eachType(n node) string {
	if !n.val.IsNull() {
		switch n.typ.Kind {
		case value.KindDate, value.KindTime, value.KindTimestamp, value.KindTimestampTZ, value.KindUUID:
			return "VARCHAR"
		}
	}
	return n.typeName()
}

// Row is the function that makes one value of a row of a table: the STRUCT that
// a query means where it names the table as a value, as in to_json(stdin) and
// `select s from stdin as s`. Its arguments are the columns of the row, and RowOf
// binds it to them.
var Row = &Func{Name: "row", Bind: func([]Operand) (*Impl, error) {
	return nil, diag.Errorf(diag.Internal, "row is bound by the names of its columns, which a call does not have")
}}

// RowOf returns Row bound to the columns of a table: a call with the value of
// each column returns the STRUCT of them.
//
// A row of the input keeps its own keys: one that it does not have stays one
// that is not there (value.Value.IsMissing), so the functions of JSON see the
// keys of the row (D-031 in docs/duckdb-differences.md), and the row is printed
// without it (D-006). made says that the table is a query instead, whose rows
// the query makes: each has every column, and a NULL is the value of its key.
func RowOf(columns []value.Field, made bool) *Impl {
	params := make([]value.Type, len(columns))
	for i, c := range columns {
		params[i] = c.Type
	}
	return &Impl{Params: params, Result: value.StructOf(columns...), Scalar: Eager(func(args []value.Value) (value.Value, error) {
		fields := slices.Clone(args)
		if made {
			for i, v := range fields {
				if v.IsNull() {
					fields[i] = value.JSONNull
				}
			}
		}
		return value.Struct(fields), nil
	})}
}
