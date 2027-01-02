package bind

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// This file binds -> and ->>, and says what a query may do with a JSON that it
// made: the result of ->, json_extract and to_json (value.KindDocument).
//
// DuckDB has such a JSON as a text with another name. It compares and sorts the
// text, in which a string has its quotes, and gives the text to every function
// that takes one, so len(meta -> 'tags') counts characters. quern has rules of
// its own for the JSON of a column that mixes types (D-013 in
// docs/duckdb-differences.md), and a query would get the answer of neither set
// of rules where it expected the other. So a query does with this JSON only what
// has one answer under both:
//
//   - It prints it: as an item of the select list, alone or in a list.
//   - It tests it with IS NULL. A null in it is a value, and only a key or a
//     path that is not there is NULL.
//   - It reads it with ->, ->>, the json functions and json_each.
//   - It makes a text of it with ::varchar: its JSON, with the quotes of a string.
//   - It passes it on unchanged: through coalesce, through an aggregate that
//     keeps a value (documentArgument), through a list of them, and through a
//     query in FROM or WITH and an alias.
//
// Everything else stops with unsupported-syntax, and the error says how to read
// a text with ->>, which compares, sorts and converts as any text does. The query
// with ->> gives another answer than DuckDB gives to the query that came in, so it
// is at the end of the message and no hint (asText). The hint of such an error is
// a query with the answer of DuckDB: `json -> 'key'` for `json.key`.
//
// The rule is one place: operand, through which every expression is bound, asks
// admitted of each part whose type holds such a JSON. What is not listed there
// stops, so syntax that quern learns later stops too until it is listed. Three
// places do not go through it, and refuse by themselves: the keys of ORDER BY
// and GROUP BY and the columns of DISTINCT (unordered), a conversion that the
// query did not write (convert), and the two sides of a comparison (agree).

// arrow binds `json -> key` and `json ->> key` as the calls of json_extract and
// json_extract_string that DuckDB makes of them, under the names of the
// operators.
func (b *binder) arrow(e *ast.Binary) (plan.Expr, error) {
	f := fn.Arrow
	if e.Op == ast.OpArrowText {
		f = fn.ArrowText
	}
	call := &ast.Call{Span: e.Span, Name: ast.Ident{Span: e.OpSpan, Name: f.Name}, Args: []ast.Expr{e.Left, e.Right}, ArgsEnd: e.Span.End()}
	args, impl, err := b.arguments(call, f)
	if err != nil {
		return nil, err
	}
	return &plan.Call{Span: e.Span, Func: f, Impl: impl, Args: args}, nil
}

// isArrow reports whether e is `json -> key` or `json ->> key`.
func isArrow(e ast.Expr) bool {
	bin, ok := e.(*ast.Binary)
	return ok && (bin.Op == ast.OpArrow || bin.Op == ast.OpArrowText)
}

// documentArgument reports whether the function called name takes a value of the
// type t, which is a JSON that the query made or holds one, as its argument i,
// from 0. These are the functions that read a JSON, and the ones that pass a
// value on without looking at it (passesOn): what they return is the answer of
// DuckDB.
func documentArgument(name string, i int, t value.Type) bool {
	switch name {
	case "json_keys", "json_type", "json_extract_string", "json_extract", "to_json", fn.Arrow.Name, fn.ArrowText.Name:
		return i == 0
	}
	return passesOn(name, i, t)
}

// admitted is the error for part, a part of the expression whole that is bound
// to x, whose type is a JSON that the query made or holds one, or nil where the
// query may have it there (see the top of this file). whole is nil for an
// expression that is no part of another: an item of the select list, a key of
// ORDER BY, the WHERE.
func (b *binder) admitted(whole, part ast.Expr, x plan.Expr) error {
	t := x.Type()
	switch whole := whole.(type) {
	case nil, *ast.IsNull, *ast.Subquery:
		return nil
	case *ast.ColumnRef:
		// An alias, which is bound as the item that it names.
		return nil
	case *ast.Cast:
		to, ok := castTarget(whole.Type)
		if !ok || t.Kind != value.KindDocument || to.Kind == value.KindVarchar {
			return nil // cast says what becomes of a list, and of a type that is none
		}
		return b.orAsText(located(value.CheckCast(t, to), whole.Span), part)
	case *ast.Field, *ast.Index, *ast.Slice:
		if t.Kind != value.KindDocument {
			return nil // a list or an object that holds one: field, element and slice say what it has
		}
		return b.insideDocument(whole, part)
	case *ast.Binary:
		switch {
		case isArrow(whole) && part == whole.Left:
			return nil
		case isArrow(whole):
			return cannot(part.Pos(), "read a key or a path from a JSON", "write the key as a text, as in meta -> 'owner', or read the text of the JSON with ->>").WithOther(asTextLead, b.asText(part))
		case whole.Op == ast.OpAnd || whole.Op == ast.OpOr:
			return b.notCondition(part, t)
		}
		return b.notCompared(whole.Span, part)
	case *ast.In, *ast.InList, *ast.InText, *ast.EqualsAny, *ast.Like:
		return b.notCompared(whole.Pos(), part)
	case *ast.Unary, *ast.IsBool:
		return b.notCondition(part, t)
	case *ast.Comprehension:
		if part == whole.List && t.Kind == value.KindList || part == whole.Result {
			return nil
		}
		if part == whole.If {
			return b.notCondition(part, t)
		}
	case *ast.Call:
		return b.admittedArgument(whole, part, t)
	}
	return cannot(part.Pos(), "use a JSON here", documentUses).WithOther(asTextLead, b.asText(part))
}

// documentUses says what a query does with a JSON that it made.
const documentUses = "a query prints a JSON, tests it with IS NULL, reads it with ->, ->> and the json functions, and makes a text of it with ::varchar. ->> reads a value of it as a text, which compares, sorts and converts"

// admittedArgument is admitted for a part of the call whole.
func (b *binder) admittedArgument(whole *ast.Call, part ast.Expr, t value.Type) error {
	if isUnnest(whole) {
		return nil // unnest says what it opens
	}
	i := slices.Index(whole.Args, part)
	if i < 0 {
		for _, arg := range whole.Args {
			if lambda, ok := arg.(*ast.Lambda); ok && lambda.Body == part {
				// What the lambda gives for an element: the function converts a
				// condition (convert), and keeps any other value.
				return nil
			}
		}
		if whole.Filter == part {
			return b.notCondition(part, t)
		}
		// A key of the ORDER BY in the call.
		return b.orAsText(unorderedDocument(part.Pos(), t, "sort by"), part)
	}
	name := lower(whole.Name.Name)
	if f, ok := b.funcs.Lookup(whole.Name.Name); ok {
		name = f.Name
	}
	if !whole.Distinct && documentArgument(name, i, t) {
		return nil
	}
	what := "a JSON"
	if t.Kind != value.KindDocument {
		what = "a value that holds a JSON"
	}
	if whole.Distinct {
		return cannot(part.Pos(), "tell apart the values of "+what+" (DISTINCT)", documentUses).WithOther(asTextLead, b.asText(part))
	}
	instead := documentUses
	switch name {
	case "min", "max", "list_min", "list_max", "list_sort", "list_distinct", "list_contains", "median":
		// They compare.
	case "len", "length":
		// No query: the length of the text of a list is not what the query is after.
		return cannot(part.Pos(), "give "+what+" to "+name,
			"DuckDB counts the characters of its text there. json_keys lists the keys of an object, a path with a * gives a list, as in len(meta -> '$.tags[*]'), and ->> reads a string as a text, as in len(meta ->> 'owner')")
	default:
		if _, known := b.funcs.Lookup(whole.Name.Name); known {
			instead = "->> reads a value of a JSON as a text, and " + name + " takes a text as any other"
		}
	}
	return cannot(part.Pos(), "give "+what+" to "+name, instead).WithOther(asTextLead, b.asText(part))
}

// notCompared is the error for part, a JSON that the query made, as a side of
// the comparison at the span at.
func (b *binder) notCompared(at diag.Span, part ast.Expr) error {
	return cannot(at, "compare a JSON", "DuckDB reads the other side as a JSON there and compares the two texts, so it finds the string x with '\"x\"' and stops at 'x'. ->> reads a value of a JSON as a text, which compares as any text").
		WithOther(asTextLead, b.asText(part))
}

// notCondition is the error for part, a JSON that the query made, where a
// condition stands.
func (b *binder) notCondition(part ast.Expr, t value.Type) error {
	if t.Kind != value.KindDocument {
		return cannot(part.Pos(), "use a value that holds a JSON as a condition", documentUses)
	}
	// The words of convert, which refuses the condition that is no part of another.
	return cannot(part.Pos(), "read a JSON as a BOOLEAN", documentUses).WithOther(asTextLead, b.asText(part))
}

// orAsText returns err, an error about part, with the query that reads the text
// of the JSON instead (asText) for the end of its message.
func (b *binder) orAsText(err error, part ast.Expr) error {
	if de, ok := errors.AsType[*diag.Error](err); ok && de.Hint == "" {
		return de.WithOther(asTextLead, b.asText(part))
	}
	return err
}

// unordered is the error for x, a key of ORDER BY or GROUP BY or a column of
// DISTINCT, at the span at, whose type is a JSON that the query made or a text
// that a query only prints and passes on (passed.go), or holds one of the two,
// and nil for any other type. what is what the query does with it: "sort by".
func (b *binder) unordered(at diag.Span, x plan.Expr, what string) error {
	if x.Type().HoldsWritten() {
		shown := textOf(b.sql, x.Pos())
		if col, ok := x.(*plan.Column); ok && strings.HasSuffix(shown, "*") {
			shown = written(col.Name) // a column of `*` has no text of its own
		}
		return b.onlyPrinted(at, shown, x, what+" %s")
	}
	return unorderedDocument(at, x.Type(), what)
}

// unorderedDocument is unordered for the type t, and a JSON that the query made.
func unorderedDocument(at diag.Span, t value.Type, what string) error {
	if !t.HoldsDocument() {
		return nil
	}
	of := "a JSON"
	if t.Kind != value.KindDocument {
		of = "a value that holds a JSON"
	}
	return cannot(at, what+" "+of, "DuckDB goes by its text there, in which a string has its quotes. ->> reads a value of a JSON as a text, and ::varchar makes a text of the whole JSON")
}

// insideDocument is the error for `json.key`, `json['key']`, `json[n]` and
// `json[a:b]`, where part is a JSON that the query made: the arrows read what is
// inside one. DuckDB reads the key and the place as `json -> …` does (measured
// with 2.0.1), so the hint is that arrow, in parentheses because the last -> of a
// chain takes all that follows it. There is none where the arrow reads the text
// another way: a key that starts as a path does, and between brackets a number
// in quotes, which DuckDB reads there as a place.
func (b *binder) insideDocument(whole, part ast.Expr) error {
	arrow := func(span diag.Span, right string) string {
		return rewrite(b.sql, span, "("+b.operandText(part)+" -> "+right+")")
	}
	switch whole := whole.(type) {
	case *ast.Field:
		return b.keyOfDocument(whole.Span, b.operandText(part), whole.Name)
	case *ast.Index:
		c, ok := constant(whole.Index)
		if ok && c.Typ.Kind == value.KindVarchar {
			err := cannot(whole.Index.Pos(), "read a key of a JSON between brackets", arrowsRead)
			key := c.Value.Str()
			if _, number := strconv.ParseFloat(strings.TrimSpace(key), 64); plainKey(key) && number != nil {
				err.Hint = arrow(whole.Span, sqlString(key))
			}
			return err
		}
		err := cannot(whole.Index.Pos(), "read an element of a JSON with [n]",
			"DuckDB counts from 0 there, as -> does, and not from 1 as in a list: tags -> 0 is the first element, and tags -> -1 the last. ->> reads the element as a text")
		if ok && (c.Typ.Kind == value.KindInteger || c.Typ.Kind == value.KindBigInt) {
			err.Hint = arrow(whole.Span, strconv.FormatInt(c.Value.Int64(), 10))
		}
		return err
	}
	return cannot(whole.Pos(), "take a part of a JSON with [a:b]", "DuckDB takes a part of its text there. A path with a * gives a list, which has parts: (meta -> '$.tags[*]')[1:2]")
}

// arrowsRead says what reads a key of a JSON.
const arrowsRead = "-> reads it as a JSON, and ->> as a text, as in meta ->> 'owner'"

// keyOfDocument is the error for `json.name` at span, where left is the text of
// the JSON: after a value (insideDocument), and in a name with dots, as `j.owner`
// for a column j of a query in FROM (field).
func (b *binder) keyOfDocument(span diag.Span, left string, name ast.Ident) error {
	err := cannot(name.Span, "read a key of a JSON after a dot", arrowsRead)
	if plainKey(name.Name) {
		err.Hint = rewrite(b.sql, span, "("+left+" -> "+sqlString(name.Name)+")")
	}
	return err
}

// plainKey reports whether the arrows read the text key as the name of a key: one
// that starts with $ is a path, and one with / a pointer.
func plainKey(key string) bool { return key != "" && key[0] != '$' && key[0] != '/' }

// sqlString returns text as a string of SQL.
func sqlString(text string) string { return "'" + strings.ReplaceAll(text, "'", "''") + "'" }

// asTextLead is what the query of asText is the query with, in a message.
const asTextLead = "As a text"

// asText returns the query with part, which gives a JSON, as the text of the
// value instead: ->> for ->, and json_extract_string for json_extract. It
// returns "" for any other expression.
//
// The text is another value than the JSON, and DuckDB answers most of what quern
// stops at by the JSON: the quotes of a string count in a comparison and in a
// sort, a number of a JSON rounds to a whole number as a DOUBLE does, and a time
// without an offset is read in UTC. So the query is no hint, which has the answer
// of DuckDB, and goes to the end of the message (diag.Error.Other). suggest.go
// leaves it out if it does not bind.
func (b *binder) asText(part ast.Expr) string {
	if at, text, ok := b.textOfDocument(part); ok {
		return rewrite(b.sql, at, text)
	}
	return ""
}

// textOfDocument returns what to write, and where, to read a text in place of
// the JSON that part gives, and false if part is neither -> nor json_extract.
func (b *binder) textOfDocument(part ast.Expr) (at diag.Span, text string, ok bool) {
	switch part := part.(type) {
	case *ast.Binary:
		if part.Op == ast.OpArrow {
			return part.OpSpan, "->>", true
		}
	case *ast.Call:
		if f, ok := b.funcs.Lookup(part.Name.Name); ok && f.Name == "json_extract" {
			return part.Name.Span, "json_extract_string", true
		}
	}
	return diag.Span{}, "", false
}

// holdDocument reports whether one of the operands is a JSON that the query
// made, or holds one.
func holdDocument(operands []fn.Operand) bool {
	return slices.ContainsFunc(operands, func(o fn.Operand) bool { return o.Type.HoldsDocument() })
}

// documentsAsTexts returns the query with a text in place of each argument of
// the call e of f that is a JSON which the query made (asText), if f takes the
// arguments so, and else "".
func (b *binder) documentsAsTexts(e *ast.Call, f *fn.Func, operands []fn.Operand) string {
	sql, as := b.sql, slices.Clone(operands)
	for i, o := range slices.Backward(operands) {
		if !o.Type.HoldsDocument() {
			continue
		}
		at, text, ok := b.textOfDocument(e.Args[i])
		if !ok || o.Type.Kind != value.KindDocument {
			return ""
		}
		sql, as[i] = rewrite(sql, at, text), fn.Operand{Type: value.VarcharType, PerRow: true}
	}
	if _, err := f.Bind(as); err != nil {
		return ""
	}
	return sql
}

// asJSONs returns the query with to_json around each argument of the call e of
// f, if f returns one of its arguments (fn.Itself), one of them is an object, a
// list or a JSON that the query made, and f takes a JSON of each, and else "".
// The JSON of each argument keeps the one that f returns, as
// coalesce(to_json(meta), to_json(1)) is meta as a JSON, and 1 where meta is
// NULL. A text of an object or a list is rarely what a query is after, and no
// cast makes one in quern (asTexts).
//
// A NULL that the query writes stays, and so does a JSON that a query makes. A
// column that mixes types gets to_json too, which mixes it with the others.
//
// Beside a JSON that the query made, DuckDB makes a JSON of every other value,
// the same one that to_json makes (measured with 2.0.1 for a column that mixes
// types, numbers, BOOLEAN, dates and times, UUID, objects and lists), so the
// query has the answer of DuckDB. Not of a text: DuckDB reads the JSON in a text
// there, where to_json makes a JSON string of it. So there is no query if a
// text stands beside such a JSON.
func (b *binder) asJSONs(e *ast.Call, f *fn.Func, operands []fn.Operand) string {
	if k := f.Keeps; k == nil || k.Shape != fn.Itself || k.Of != nil || len(operands) < 2 {
		return ""
	}
	made := func(o fn.Operand) bool { return o.Type.Kind == value.KindDocument }
	text := func(o fn.Operand) bool {
		return o.Type.Kind == value.KindVarchar || o.Type.Kind == value.KindStringLiteral
	}
	nested := func(o fn.Operand) bool {
		return o.Type.Kind == value.KindStruct || o.Type.Kind == value.KindList || made(o)
	}
	if !slices.ContainsFunc(operands, nested) || slices.ContainsFunc(operands, made) && slices.ContainsFunc(operands, text) {
		return ""
	}
	sql, as := b.sql, slices.Clone(operands)
	for i, o := range slices.Backward(operands) {
		if o.Type.HoldsDocument() || writtenNull(e.Args[i]) {
			continue
		}
		sql = rewrite(sql, e.Args[i].Pos(), "to_json("+textOf(b.sql, e.Args[i].Pos())+")")
		as[i] = fn.Operand{Type: value.DocumentType, PerRow: o.PerRow}
	}
	if _, err := f.Bind(as); err != nil {
		return ""
	}
	return sql
}
