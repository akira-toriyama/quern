package fn

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"iter"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

// jsonFuncs is the json family: functions that look into a JSON value, and the
// one that makes one.
//
// Such a function takes a value of any type as the JSON that it is: an object, a
// list, a number, and a date as the string of DuckDB's form. A text is the
// exception. It has to hold JSON itself, so a column of plain texts is an error.
// to_json does not look into a value, and makes a string of a text.
//
// An object has the keys that its row has, also one whose value is null. In DuckDB
// it has the keys of all rows (D-031 in docs/duckdb-differences.md).
//
// json_extract and to_json return a JSON (value.KindDocument), as DuckDB writes
// one: without spaces, and a number as it writes the number. A null that they
// find is a JSON too, and no NULL: only a path that finds nothing gives NULL.
var jsonFuncs = Group{Family: FamilyJSON, Funcs: []*Func{
	jsonFunc("json_keys(json [, path])", "the keys of an object, as a list; empty for any other value",
		value.ListOf(value.VarcharType), jsonKeys),
	jsonFunc("json_type(json [, path])", "OBJECT, ARRAY, VARCHAR, UBIGINT, BIGINT, DOUBLE, BOOLEAN or NULL, as a text",
		value.VarcharType, func(n node) value.Value { return value.Varchar(n.typeName()) }),
	jsonFunc("json_extract_string(json, path)", "the value at a path such as '$.a.b[0]' or '/a/b/0', as a text; a list of them if the path has a *. json ->> path is the same",
		value.VarcharType, jsonString),
	jsonFunc("json_extract(json, path)", "the value at a path, as a JSON: a text keeps its quotes, and a null is a value; a list of them if the path has a *. json -> path is the same",
		value.DocumentType, jsonDocument),
	{Name: "to_json", Usage: "to_json(value)", Summary: "the value as a JSON: an object with the keys of its row, a list, a text in quotes", Bind: bindToJSON},
}}

// Arrow and ArrowText are the operators -> and ->>: json_extract and
// json_extract_string, under the names by which an error calls them. They are in
// no Group, because a query does not call them as functions.
var (
	Arrow     = &Func{Name: arrow, Bind: bindJSON(arrow, arrowWant(arrow), true, value.DocumentType, jsonDocument)}
	ArrowText = &Func{Name: arrowText, Bind: bindJSON(arrowText, arrowWant(arrowText), true, value.VarcharType, jsonString)}
)

const arrow, arrowText = "->", "->>"

func arrowWant(op string) string {
	return "write a key, a path or the place of an element after it, as in meta " + op + " 'owner', meta " + op + " '$.a[0]' and tags " + op + " 0"
}

func jsonKeys(n node) value.Value {
	keys := []value.Value{}
	if n.shape() == shapeObject {
		for key := range n.children() {
			keys = append(keys, value.Varchar(key))
		}
	}
	return value.List(keys)
}

func jsonString(n node) value.Value {
	switch n.shape() {
	case shapeNull:
		return value.Null
	case shapeText:
		return value.Varchar(n.text())
	}
	return value.Varchar(string(n.append(nil)))
}

func jsonDocument(n node) value.Value { return value.Document(string(n.append(nil))) }

// bindToJSON binds to_json. Unlike the functions that look into a JSON, it takes
// a text as the string that it is, and a whole number that the query writes.
func bindToJSON(args []Operand) (*Impl, error) {
	const name = "to_json"
	if len(args) != 1 {
		return nil, refuse(name, "write to_json(value), with one value", args)
	}
	typ := args[0].Type
	if typ.Kind == value.KindStringLiteral {
		typ = value.VarcharType
	}
	typ, ok := timesAsText(typ)
	if !ok {
		return nil, diag.Errorf(diag.UnsupportedSyntax, "quern cannot write a %s as JSON (%s) in this version: %s", args[0].Type, name, diag.Elsewhere)
	}
	if null := nullCall(args, value.DocumentType); null != nil {
		return null, nil
	}
	return &Impl{Params: []value.Type{typ}, Result: value.DocumentType, Scalar: strict(func(args []value.Value) (value.Value, error) {
		return jsonDocument(node{typ: typ, val: args[0]}), nil
	})}, nil
}

// jsonFunc is a function that reads a JSON value, or the values at a path in it.
// Its name is the one in usage, and the path can be left out where usage says so.
// Only a function that needs a path takes the index of an element in place of
// one, as in DuckDB.
func jsonFunc(usage, summary string, result value.Type, read func(node) value.Value) *Func {
	name, _, _ := strings.Cut(usage, "(")
	needsPath := !strings.Contains(usage, "[")
	want := "write " + name + "(json, '$.a[0]')"
	if !needsPath {
		want = "write " + name + "(json), or " + name + "(json, '$.a[0]')"
	}
	return &Func{Name: name, Usage: usage, Summary: summary, Bind: bindJSON(name, want, needsPath, result, read)}
}

// bindJSON is the Bind of a function or an operator that reads a JSON value: name
// is what an error calls it, and want what it takes.
func bindJSON(name, want string, needsPath bool, result value.Type, read func(node) value.Value) func([]Operand) (*Impl, error) {
	return func(args []Operand) (*Impl, error) {
		if len(args) > 2 || len(args) == 0 || len(args) == 1 && needsPath {
			return nil, refuse(name, want, args)
		}
		typ, err := documentType(name, want, args)
		if err != nil {
			return nil, err
		}
		var path boundPath
		if len(args) == 2 {
			if path, err = bindPath(name, want, needsPath, args); err != nil {
				return nil, err
			}
		}
		if null := nullCall(args, result); null != nil {
			return null, nil
		}
		impl := &Impl{Params: []value.Type{typ}, Result: result}
		if len(args) == 1 {
			impl.Scalar = strict(func(args []value.Value) (value.Value, error) { return read(document(args[0], typ)), nil })
			return impl, nil
		}
		impl.Params = append(impl.Params, path.param)
		if path.fixed != nil && path.fixed.Several {
			impl.Result = value.ListOf(result)
		}
		impl.Scalar = strict(func(args []value.Value) (value.Value, error) {
			p, err := path.of(args[1])
			if err != nil {
				return value.Null, err
			}
			found := []value.Value{}
			p.find(document(args[0], typ), func(n node) { found = append(found, read(n)) })
			switch {
			case p.Several:
				return value.List(found), nil
			case len(found) == 0:
				return value.Null, nil
			}
			return found[0], nil
		})
		return impl, nil
	}
}

// documentType returns the type that the first argument is cast to: JSON for a
// text, and for any other type itself, with VARCHAR for the dates, times and
// UUIDs in it. The binder makes them strings, because it knows the time zone.
func documentType(name, want string, args []Operand) (value.Type, error) {
	t := args[0].Type
	switch t.Kind {
	case value.KindVarchar, value.KindStringLiteral, value.KindNull, value.KindJSON:
		return value.JSONType, nil
	case value.KindDocument:
		return t, nil
	case value.KindInteger, value.KindBigInt, value.KindHugeInt, value.KindUHugeInt:
		if args[0].Const != nil { // DuckDB takes 1.5 and not 5
			return t, refuse(name, want, args)
		}
	}
	t, ok := timesAsText(t)
	if !ok {
		return t, diag.Errorf(diag.UnsupportedSyntax, "quern cannot read a %s with %s in this version: %s", args[0].Type, name, diag.Elsewhere)
	}
	return t, nil
}

// timesAsText returns t with VARCHAR in place of each type that JSON has as a
// string. It reports false for a type that quern cannot write as JSON.
func timesAsText(t value.Type) (value.Type, bool) {
	switch t.Kind {
	case value.KindDate, value.KindTime, value.KindTimestamp, value.KindTimestampTZ, value.KindUUID:
		return value.VarcharType, true
	case value.KindList:
		elem, ok := timesAsText(*t.Elem)
		return value.ListOf(elem), ok
	case value.KindStruct:
		fields := make([]value.Field, len(t.Fields))
		for i, f := range t.Fields {
			typ, ok := timesAsText(f.Type)
			if !ok {
				return t, false
			}
			fields[i] = value.Field{Name: f.Name, Type: typ}
		}
		return value.StructOf(fields...), true
	case value.KindMap, value.KindBigNum:
		return t, false
	}
	return t, true
}

// boundPath is the path argument of a call.
type boundPath struct {
	param value.Type
	// fixed is the path that the query has as a literal, and nil for one that
	// each row has.
	fixed *Path
}

// bindPath binds the path, the second of args. It reads a path that the query
// writes only where no argument is NULL in every row: DuckDB does not read it
// then (nullCall).
func bindPath(name, want string, takesIndex bool, args []Operand) (boundPath, error) {
	a := args[1]
	switch {
	case takesIndex && (a.Type.Kind == value.KindInteger || a.Type.Kind == value.KindBigInt):
		return boundPath{param: value.BigIntType}, nil
	case a.Type.Kind == value.KindList:
		return boundPath{}, diag.Errorf(diag.UnsupportedSyntax, "quern cannot read a list of paths with %s in this version: %s", name, oncePerPath(name))
	case !isText(a.Type):
		return boundPath{}, refuse(name, want, args)
	case a.Type.Kind != value.KindStringLiteral || a.Const == nil || slices.ContainsFunc(args, Operand.isNull):
		return boundPath{param: value.VarcharType}, nil
	}
	if err := unrooted(a.Const.Str()); err != nil {
		return boundPath{}, err
	}
	p, err := ParsePath(a.Const.Str())
	return boundPath{param: value.VarcharType, fixed: &p}, err
}

// oncePerPath says what to write in place of a list of paths.
func oncePerPath(name string) string {
	if name == arrow || name == arrowText {
		return "write it once for each path"
	}
	return "call it once for each path"
}

// unrooted stops at a path that the query writes as jq does, without $ in front.
// DuckDB reads it as one key, dots and all, and finds nothing (D-032 in
// docs/duckdb-differences.md). A path of the input is such a key.
func unrooted(text string) error {
	if text == "" || text[0] == '$' || text[0] == '/' || !strings.ContainsAny(text, ".[") {
		return nil
	}
	path := "$." + text
	if text[0] == '.' || text[0] == '[' {
		path = "$" + text
	}
	key := quoted(`$."` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(text) + `"`)
	if _, err := ParsePath(path); err != nil {
		return &Mistake{Arg: 1, Instead: map[int]string{1: key}, Err: diag.Errorf(diag.SQLSyntax,
			"the path %s does not start with $: a path is written as '$.a.b[0]', and %s is the key with this whole name", quoted(text), key)}
	}
	return &Mistake{Arg: 1, Instead: map[int]string{1: quoted(path)}, Err: diag.Errorf(diag.SQLSyntax,
		"the path %s does not start with $: write %s, or %s for the key with this whole name", quoted(text), quoted(path), key)}
}

// of returns the path for one row, from the value of the argument.
func (b boundPath) of(v value.Value) (Path, error) {
	switch {
	case b.fixed != nil:
		return *b.fixed, nil
	case b.param.Kind == value.KindBigInt:
		return IndexPath(v.Int64()), nil
	}
	p, err := ParsePath(v.Str())
	if de, ok := errors.AsType[*diag.Error](err); ok && de.Kind == diag.SQLSyntax {
		// The query is right, and a value of the input is not.
		de.Kind = diag.Conversion
	}
	if err == nil && p.Several {
		err = diag.Errorf(diag.Conversion, "the path '%s' finds several values, so it has to be a string in the query: the type of the result depends on it", v.Str())
	}
	return p, err
}

// node is one value inside a JSON value. Its type is JSON for a part of a JSON
// text, which val then holds without a space around it, and so is the type of a
// JSON that a query made (isJSONText). Any other type is that of a value of the
// input, which is not turned into text to look into it.
type node struct {
	typ value.Type
	val value.Value
}

func document(v value.Value, t value.Type) node {
	if t.Kind == value.KindJSON {
		v = value.JSON(strings.Trim(v.Str(), jsonSpaces))
	}
	return node{typ: t, val: v}
}

// isJSONText reports whether a value of the type t holds its JSON as a text: a
// value of a column that mixes types, and a JSON that a query made.
func isJSONText(t value.Type) bool {
	return t.Kind == value.KindJSON || t.Kind == value.KindDocument
}

const jsonSpaces = " \t\n\r"

type jsonShape uint8

const (
	shapeNull jsonShape = iota
	shapeBoolean
	shapeNumber
	shapeText
	shapeArray
	shapeObject
)

func (n node) shape() jsonShape {
	if n.val.IsNull() {
		return shapeNull
	}
	switch n.typ.Kind {
	case value.KindBoolean:
		return shapeBoolean
	case value.KindVarchar:
		return shapeText
	case value.KindList:
		return shapeArray
	case value.KindStruct:
		return shapeObject
	case value.KindJSON, value.KindDocument:
		return shapeOf(n.val.Str())
	}
	return shapeNumber
}

// shapeOf returns the shape of a JSON text.
func shapeOf(text string) jsonShape {
	switch {
	case text[0] == '"':
		return shapeText
	case text[0] == '[':
		return shapeArray
	case text[0] == '{':
		return shapeObject
	case text == "true" || text == "false":
		return shapeBoolean
	case text == "null":
		return shapeNull
	}
	return shapeNumber
}

// children returns the members of an object with their keys, or the elements of
// an array.
func (n node) children() iter.Seq2[string, node] {
	return func(yield func(string, node) bool) {
		switch n.typ.Kind {
		case value.KindList:
			for _, e := range n.val.Elems() {
				if !yield("", node{typ: *n.typ.Elem, val: e}) {
					return
				}
			}
		case value.KindStruct:
			for i, e := range n.val.Elems() {
				if e.IsMissing() {
					continue
				}
				if !yield(n.typ.Fields[i].Name, node{typ: n.typ.Fields[i].Type, val: e}) {
					return
				}
			}
		case value.KindJSON, value.KindDocument:
			for key, text := range jsonEntries(n.val.Str()) {
				if !yield(key, node{typ: value.JSONType, val: value.JSON(text)}) {
					return
				}
			}
		}
	}
}

// element returns element i of an array, from 0.
func (n node) element(i uint64) (node, bool) {
	if n.typ.Kind == value.KindList {
		elems := n.val.Elems()
		if i >= uint64(len(elems)) {
			return node{}, false
		}
		return node{typ: *n.typ.Elem, val: elems[i]}, true
	}
	for _, child := range n.children() {
		if i == 0 {
			return child, true
		}
		i--
	}
	return node{}, false
}

// text returns the characters of a string.
func (n node) text() string {
	if isJSONText(n.typ) {
		return unquoteJSON(n.val.Str())
	}
	return n.val.Str()
}

// typeName returns the type as json_type names it.
func (n node) typeName() string {
	switch n.shape() {
	case shapeNull:
		return "NULL"
	case shapeBoolean:
		return "BOOLEAN"
	case shapeText:
		return "VARCHAR"
	case shapeArray:
		return "ARRAY"
	case shapeObject:
		return "OBJECT"
	}
	_, name := jsonNumber(n.scalar())
	return name
}

// scalar returns a number or a boolean as JSON.
func (n node) scalar() string {
	if isJSONText(n.typ) {
		return n.val.Str()
	}
	// Without the source: DuckDB writes the value and not how the input wrote it.
	v, _ := value.Cast(n.val.WithSource(""), n.typ, value.JSONType, nil) // there is one for each number and for BOOLEAN
	return v.Str()
}

// append appends the value as DuckDB writes JSON.
func (n node) append(dst []byte) []byte {
	if isJSONText(n.typ) && !n.val.IsNull() {
		return appendJSON(dst, n.val.Str())
	}
	shape := n.shape()
	switch shape {
	case shapeNull:
		return append(dst, "null"...)
	case shapeBoolean:
		return append(dst, n.scalar()...)
	case shapeNumber:
		text, _ := jsonNumber(n.scalar())
		return append(dst, text...)
	case shapeText:
		return quoteJSON(dst, n.val.Str())
	}
	open, closing := byte('['), byte(']')
	if shape == shapeObject {
		open, closing = '{', '}'
	}
	dst = append(dst, open)
	first := true
	for key, child := range n.children() {
		if !first {
			dst = append(dst, ',')
		}
		first = false
		if shape == shapeObject {
			dst = append(quoteJSON(dst, key), ':')
		}
		dst = child.append(dst)
	}
	return append(dst, closing)
}

// The rest reads and writes JSON text. The text is one that DuckDB takes, and has
// been checked: besides JSON, it can have NaN and the infinities by name and a
// comma after the last entry. Package value has a reader of its own for how such
// values compare.

// jsonEntries returns the entries of an array or an object as they are written,
// each with its key in an object.
func jsonEntries(text string) iter.Seq2[string, string] {
	return func(yield func(key, entry string) bool) {
		for at := nextJSON(text, 1); at < len(text)-1; at = nextJSON(text, at) {
			key := ""
			if text[0] == '{' {
				end := skipJSON(text, at)
				key, at = unquoteJSON(text[at:end]), nextJSON(text, end)
			}
			end := skipJSON(text, at)
			if !yield(key, text[at:end]) {
				return
			}
			at = end
		}
	}
}

// nextJSON returns the offset of the next value, or of the bracket that closes
// the one around it.
func nextJSON(text string, at int) int {
	for at < len(text) && strings.IndexByte(jsonSpaces+",:", text[at]) >= 0 {
		at++
	}
	return at
}

// skipJSON returns the offset behind the value at an offset.
func skipJSON(text string, at int) int {
	for depth := 0; at < len(text); {
		switch text[at] {
		case '[', '{':
			depth++
			at = nextJSON(text, at+1)
			continue
		case ']', '}':
			depth--
			at++
		case '"':
			for at++; text[at] != '"'; at++ {
				if text[at] == '\\' {
					at++
				}
			}
			at++
		default:
			for at < len(text) && strings.IndexByte(jsonSpaces+",:]}", text[at]) < 0 {
				at++
			}
		}
		if depth == 0 {
			break
		}
		at = nextJSON(text, at)
	}
	return at
}

// appendJSON appends a JSON text as DuckDB writes it again: without spaces, and
// with its own spelling of the numbers and the escapes.
func appendJSON(dst []byte, text string) []byte {
	for at := 0; at < len(text); {
		c := text[at]
		switch {
		case strings.IndexByte(jsonSpaces, c) >= 0:
			at++
			continue
		case c == ',':
			if next := nextJSON(text, at); text[next] != ']' && text[next] != '}' {
				dst = append(dst, c)
			}
			at++
			continue
		case strings.IndexByte("[]{}:", c) >= 0:
			dst = append(dst, c)
			at++
			continue
		}
		end := skipJSON(text, at)
		switch word := text[at:end]; shapeOf(word) {
		case shapeText:
			dst = quoteJSON(dst, unquoteJSON(word))
		case shapeNumber:
			number, _ := jsonNumber(word)
			dst = append(dst, number...)
		default:
			dst = append(dst, word...)
		}
		at = end
	}
	return dst
}

// jsonNumber returns a number as DuckDB writes it, and the name of its type.
// DuckDB reads one that fits in 64 bits as a whole number and any other as a
// DOUBLE. What neither holds keeps its text: a longer whole number, 1e400, and
// NaN and the infinities by name.
func jsonNumber(text string) (number, typeName string) {
	if strings.Trim(text, "0123456789") == "" {
		if _, err := strconv.ParseUint(text, 10, 64); err == nil {
			return text, "UBIGINT"
		}
		return text, "DOUBLE"
	}
	if strings.Trim(text[1:], "0123456789") == "" {
		if n, err := strconv.ParseInt(text, 10, 64); err == nil {
			return strconv.FormatInt(n, 10), "BIGINT" // -0 is 0
		}
		return text, "DOUBLE"
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return text, "DOUBLE"
	}
	v, _ := value.Cast(value.Double(f), value.DoubleType, value.JSONType, nil)
	return v.Str(), "DOUBLE"
}

func unquoteJSON(quoted string) string {
	if !strings.Contains(quoted, `\`) {
		return quoted[1 : len(quoted)-1]
	}
	s, _ := jsontext.AppendUnquote(nil, quoted) // the text has been checked
	return string(s)
}

// quoteJSON is not jsontext.AppendQuote, which writes \u001f for \u001F.
func quoteJSON(dst []byte, s string) []byte {
	const escaped, letters = "\"\\\b\f\n\r\t", `"\bfnrt`
	dst = append(dst, '"')
	for i := range len(s) {
		c := s[i]
		if at := strings.IndexByte(escaped, c); at >= 0 {
			dst = append(dst, '\\', letters[at])
		} else if c < ' ' {
			dst = fmt.Appendf(dst, `\u%04X`, c)
		} else {
			dst = append(dst, c)
		}
	}
	return append(dst, '"')
}
