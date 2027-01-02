package bind

import (
	_ "embed" // for duckdb_functions.txt
	"errors"
	"fmt"
	"math/bits"
	"slices"
	"strings"
	"sync"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/hint"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// call binds a function call. The function says what it takes (fn.Func.Bind): it
// sees a quoted string as one, and gets each argument converted to the type it
// asks for.
func (b *binder) call(e *ast.Call) (plan.Expr, error) {
	if isUnnest(e) {
		if err := b.insideLambda(e.Span, "an unnest"); err != nil {
			return nil, err
		}
		return b.unnestCall(e)
	}
	f, ok := b.funcs.Lookup(e.Name.Name)
	switch {
	case !ok:
		return nil, b.unknownFunction(e)
	case b.funcs.Aggregate(f):
		if b.mentionsParam(e) {
			return nil, b.paramAggregate(e, f)
		}
		return b.aggregate(e, f)
	case e.Star || e.Distinct || len(e.OrderBy) > 0 || e.Filter != nil:
		return nil, b.notAggregate(e, f)
	case f.Lambda:
		return b.lambdaCall(e, f)
	}
	args, impl, err := b.arguments(e, f)
	if err != nil {
		return nil, err
	}
	if impl.Scalar == nil {
		return nil, diag.Errorf(diag.Internal, "%s is in no aggregate family and is bound to no scalar function", f.Name).At(e.Span)
	}
	return &plan.Call{Span: e.Span, Func: f, Impl: impl, Args: args}, nil
}

// arguments binds the arguments of the call e of f, and f to them. Each argument
// comes back with the type that f asks for, and the result with the mark of a
// value of the input where f returns one unchanged (kept).
func (b *binder) arguments(e *ast.Call, f *fn.Func) ([]plan.Expr, *fn.Impl, error) {
	args := make([]plan.Expr, len(e.Args))
	operands := make([]fn.Operand, len(e.Args))
	for i, arg := range e.Args {
		x, err := b.operand(arg)
		if err != nil {
			return nil, nil, err
		}
		args[i], operands[i] = x, fnOperand(x)
	}
	if f.Name == "list_contains" && len(args) == 2 {
		// The same search as = ANY, and the same error: it is made here, because it
		// quotes the query.
		if err := b.timeAmongMixed(e.Span, f.Name, side{args[1], e.Args[1]}, side{args[0], e.Args[0]}, func(sought string) string {
			return f.Name + "(" + textOf(b.sql, e.Args[0].Pos()) + ", " + sought + ")"
		}); err != nil {
			return nil, nil, err
		}
	}
	impl, err := f.Bind(operands)
	if err != nil {
		err = b.mistake(e, f, operands, err)
		if de, ok := errors.AsType[*diag.Error](err); ok && de.Kind == diag.TypeMismatch {
			plain := make([]fn.Operand, len(operands))
			for i, o := range operands {
				plain[i], plain[i].Type = o, withoutMark(o.Type)
			}
			if _, bad := f.Bind(plain); bad == nil {
				de.Message += b.asDouble(args, e.Args)
			}
		}
		return nil, nil, b.besideMistake(err, e, f, args, operands)
	}
	if len(impl.Params) != len(args) {
		return nil, nil, diag.Errorf(diag.Internal, "%s is bound to %d parameters for %d arguments", f.Name, len(impl.Params), len(args)).At(e.Span)
	}
	for i, to := range impl.Params {
		x, err := b.convert(args[i], to, nil)
		if err != nil {
			return nil, nil, err
		}
		if cast, ok := x.(*plan.Cast); ok && cast.Implicit && impl.AsWritten && to.Kind == value.KindVarchar {
			cast.AsWritten = true
		}
		if cast, ok := x.(*plan.Cast); ok && cast.Implicit && isLiteral(args[i]) {
			// The string is no value of the type that the other arguments ask for.
			cast.Hint = b.asTexts(e, f, operands)
		}
		args[i] = x
	}
	out := *impl
	out.Result = kept(f, impl.Result, args)
	return args, &out, nil
}

// fnOperand is what a function is told of its argument x before any row is read.
func fnOperand(x plan.Expr) fn.Operand {
	o := fn.Operand{Type: x.Type(), Null: nullConstant(x), PerRow: !foldable(x)}
	switch c, ok := x.(*plan.Const); {
	case ok:
		o.Const = &c.Value
	case inNothing(x):
		// NULL whatever the row is, as the NULL that the query writes.
		null := value.Null
		o.Const, o.PerRow = &null, false
	}
	return o
}

// besideMistake returns err, the error of the call e of f as mistake made it,
// with what the types of its arguments tell besides. args are the arguments
// before any conversion, and operands what f was told of them.
//
//   - A type-mismatch where a place that is null in every row gave an argument
//     its type says so, and its hint is the query with the cast of the place
//     that f takes (untyped.go).
//   - The unsupported-syntax of a JSON that the query made, beside a value that
//     DuckDB makes a JSON of, has the query with to_json around that value as
//     its hint (asJSONs).
func (b *binder) besideMistake(err error, e *ast.Call, f *fn.Func, args []plan.Expr, operands []fn.Operand) error {
	de, ok := errors.AsType[*diag.Error](err)
	switch {
	case !ok:
	case de.Kind == diag.TypeMismatch:
		if u, i, ok := b.untypedArg(f, args, operands); ok {
			de.Message += b.whyUntyped(u, textOf(b.sql, e.Args[i].Pos()))
			de.Hint = b.castHint(u)
		}
	case de.Kind == diag.UnsupportedSyntax && de.Hint == "" && holdDocument(operands):
		de.Hint = b.asJSONs(e, f, operands)
	}
	return err
}

// kept returns result, the type of what a call of f returns, with the mark of a
// value of the input (value.Type.Inferred) where f returns values of its
// arguments unchanged (fn.Keep) and every argument that they can come from has
// it. args are the arguments of the call after the conversions that f asks for:
// a conversion makes its values, and its type has no mark. An argument that
// gives no value but NULL does not count (noValue). Any other function makes
// its result, also of values of the input, as upper(due::varchar) and
// list_sum(ns) do, and its type has no mark.
func kept(f *fn.Func, result value.Type, args []plan.Expr) value.Type {
	result = result.Made()
	k := f.Keeps
	if k == nil {
		return result
	}
	var from []value.Type
	for i, arg := range args {
		if k.Of != nil && !slices.Contains(k.Of, i) || noValue(arg) {
			continue
		}
		t := arg.Type()
		switch k.Shape {
		case fn.AnElement, fn.Elements:
			if t.Kind != value.KindList {
				return result
			}
			if k.Shape == fn.AnElement {
				t = *t.Elem
			}
		}
		from = append(from, t)
	}
	switch {
	case len(from) == 0:
		return result
	case k.Shape == fn.ListOf:
		if result.Kind != value.KindList {
			return result
		}
		elem := marked(*result.Elem, from)
		result.Elem = &elem
		return result
	case k.Shape == fn.Elements && result.Kind != value.KindList:
		return result
	}
	return marked(result, from)
}

// noValue reports whether the argument x gives no value but NULL: it is NULL
// before any row is read (nullConstant), or it was a place of the type "NULL"
// before a conversion. Such a place holds NULLs alone (D-009 and D-010 in
// docs/duckdb-differences.md).
func noValue(x plan.Expr) bool {
	if nullConstant(x) {
		return true
	}
	for {
		c, ok := x.(*plan.Cast)
		if !ok || !c.Implicit {
			return x.Type().Kind == value.KindNull
		}
		x = c.X
	}
}

// marked returns t, a type without the mark of a value of the input
// (value.Type.Inferred), with the mark where every one of the types from has
// it, at the same place inside: t is the type of a value that is one of theirs.
// Below a place where they are not all of the kind of t, it marks nothing.
func marked(t value.Type, from []value.Type) value.Type {
	if slices.ContainsFunc(from, func(f value.Type) bool { return f.Kind != t.Kind }) {
		return t
	}
	t.Inferred = !slices.ContainsFunc(from, func(f value.Type) bool { return !f.Inferred })
	if t.Elem != nil {
		if inner, ok := insideAll(from, func(f value.Type) *value.Type { return f.Elem }); ok {
			elem := marked(*t.Elem, inner)
			t.Elem = &elem
		}
	}
	if t.Key != nil {
		if inner, ok := insideAll(from, func(f value.Type) *value.Type { return f.Key }); ok {
			key := marked(*t.Key, inner)
			t.Key = &key
		}
	}
	if t.Fields != nil {
		fields := slices.Clone(t.Fields)
		for i, field := range fields {
			inner, ok := insideAll(from, func(f value.Type) *value.Type {
				if len(f.Fields) != len(fields) || f.Fields[i].Name != field.Name {
					return nil
				}
				return &f.Fields[i].Type
			})
			if ok {
				fields[i].Type = marked(field.Type, inner)
			}
		}
		t.Fields = fields
	}
	return t
}

// insideAll returns the type that in returns of each of the types from, and
// false if it returns nil for one of them.
func insideAll(from []value.Type, in func(value.Type) *value.Type) ([]value.Type, bool) {
	inner := make([]value.Type, len(from))
	for i, f := range from {
		p := in(f)
		if p == nil {
			return nil, false
		}
		inner[i] = *p
	}
	return inner, true
}

// nullConstant reports whether x is a NULL that the plan holds as a constant, a
// call that is NULL before any row is read (fn.Impl.Null), or a cast of one of
// them, such as NULL::DATE or coalesce(NULL, NULL)::DATE. DuckDB computes it
// before it reads a row, and a function with this argument can then be NULL
// without reading the others (fn.Operand.Null).
//
// A place that no row has (inNothing) counts as one too. DuckDB looks it up in
// each row, and quern has it as NULL whatever the row holds (D-009 in
// docs/duckdb-differences.md): a function is told of it what it is told of a
// NULL that the query writes.
func nullConstant(x plan.Expr) bool {
	for {
		switch e := x.(type) {
		case *plan.Const:
			return e.Value.IsNull()
		case *plan.Call:
			return e.Impl.Null
		case *plan.Cast:
			x = e.X
		default:
			return inNothing(x)
		}
	}
}

// mistake is the error of fn.Func.Bind for the call e of f: at the argument at
// fault, with the query as it should be, if the function says so (fn.Mistake),
// and else at the call, with ::varchar after the arguments that are no text, if f
// takes them so.
func (b *binder) mistake(e *ast.Call, f *fn.Func, operands []fn.Operand, err error) error {
	m, ok := errors.AsType[*fn.Mistake](err)
	if !ok {
		out := located(err, e.Span)
		de, ok := errors.AsType[*diag.Error](out)
		switch {
		case !ok || de.Hint != "":
		case de.Kind == diag.TypeMismatch && holdsLists(f, operands):
			count := "(select count(*) from json_each(" + b.operandText(e.Args[0]) + "))"
			de.Message += ". " + count + " counts " + entriesText(operands[0].Type) + " and 0 for NULL"
			de.Hint = rewrite(b.sql, e.Span, count)
		case de.Kind == diag.TypeMismatch:
			de.Hint = b.asTexts(e, f, operands)
		case holdDocument(operands):
			// The function stops at a use of a JSON that quern lacks, and DuckDB
			// answers by the JSON (asText).
			return de.WithOther(asTextLead, b.documentsAsTexts(e, f, operands))
		}
		return out
	}
	out := *m.Err
	if m.Call != "" {
		if call, ok := b.callAs(m.Call, e); ok {
			out.Hint = rewrite(b.sql, e.Span, call)
		}
		return out.At(e.Args[m.Arg].Pos())
	}
	if m.Instead != nil || m.Order != nil || m.Name != "" {
		out.Hint = b.sql
	}
	for i, arg := range slices.Backward(e.Args) {
		if m.Order != nil {
			text, ok := m.Instead[m.Order[i]]
			if !ok {
				text = textOf(b.sql, e.Args[m.Order[i]].Pos())
			}
			out.Hint = rewrite(out.Hint, arg.Pos(), text)
			continue
		}
		text, ok := m.Instead[i]
		if !ok {
			continue
		}
		at := arg.Pos()
		if text == "" {
			// It goes with its comma, and with the parentheses around it, which its
			// span leaves out.
			before := e.Args[i-1].Pos().End()
			comma := before + strings.IndexByte(b.sql[before:], ',')
			at = diag.Span{Offset: comma, Length: e.ArgsEnd - len(")") - comma}
		}
		out.Hint = rewrite(out.Hint, at, text)
	}
	if m.Name != "" {
		out.Hint = rewrite(out.Hint, e.Name.Span, m.Name)
	}
	return out.At(e.Args[m.Arg].Pos())
}

// asTexts returns the query with ::varchar after the fewest arguments of the call
// e that make f take them, or "" if no such choice does. Only a number, a date, a
// time, a UUID or a BOOLEAN becomes a text this way: the text of a list or of an
// object is rarely what a query is after. Where f returns one of its arguments
// and one is an object or a list, the query has a JSON of each instead
// (asJSONs).
func (b *binder) asTexts(e *ast.Call, f *fn.Func, operands []fn.Operand) string {
	if sql := b.asJSONs(e, f, operands); sql != "" {
		return sql
	}
	if holdDocument(operands) {
		// Its text has the quotes of JSON, and ->> reads the value without them.
		// DuckDB stops at the call too, so the query is a hint.
		return b.documentsAsTexts(e, f, operands)
	}
	var scalars []int
	for i, o := range operands {
		switch o.Type.Kind {
		case value.KindVarchar, value.KindStringLiteral, value.KindNull, value.KindJSON, value.KindList, value.KindStruct, value.KindMap:
		default:
			if o.Const == nil {
				scalars = append(scalars, i)
			}
		}
	}
	if len(scalars) == 0 || len(scalars) > 4 {
		return ""
	}
	best := 0
	for set := 1; set < 1<<len(scalars); set++ {
		if best != 0 && bits.OnesCount(uint(set)) >= bits.OnesCount(uint(best)) {
			continue
		}
		as := slices.Clone(operands)
		for n, i := range scalars {
			if set&(1<<n) != 0 {
				as[i] = fn.Operand{Type: value.VarcharType}
			}
		}
		if _, err := f.Bind(as); err == nil {
			best = set
		}
	}
	if best == 0 {
		return ""
	}
	sql := b.sql
	for n, i := range slices.Backward(scalars) {
		if best&(1<<n) != 0 {
			sql = rewrite(sql, e.Args[i].Pos(), b.operandText(e.Args[i])+"::varchar")
		}
	}
	return sql
}

// unknownFunction is UnknownFunction for the call e, with the query as it should
// be where the arguments stay what they are.
func (b *binder) unknownFunction(e *ast.Call) error {
	err := UnknownFunction(b.funcs, e.Name)
	if r, ok := fn.Instead(e.Name.Name); ok {
		if call, ok := b.callAs(r.Call, e); ok {
			err.Hint = rewrite(b.sql, e.Span, call)
		}
	} else if l, ok := fn.Lacking(e.Name.Name); ok {
		// The advice is about the column of this call, and not about an example.
		if len(e.Args) > 0 && isPlace(e.Args[0]) {
			return lacking(e.Name, l, textOf(b.sql, e.Args[0].Pos()))
		}
	} else if name, ok := b.misspelled(e.Name); ok {
		err.Hint = rewrite(b.sql, e.Name.Span, name)
	}
	return err
}

// isPlace reports whether e is a column or a place inside one.
func isPlace(e ast.Expr) bool {
	switch e.(type) {
	case *ast.ColumnRef, *ast.Field, *ast.Index, *ast.Slice:
		return true
	}
	return false
}

// lacking is the error for a call of name, a function that quern has nothing
// for. arg is the argument that the advice is about, or "".
func lacking(name ast.Ident, l fn.Lack, arg string) *diag.Error {
	word := lower(name.Name)
	if l.DuckDB {
		return cannot(name.Span, l.What+" ("+word+")", l.For(arg))
	}
	return diag.Errorf(diag.FunctionNotFound, "there is no function %s, and quern cannot %s in this version: %s", word, l.What, l.For(arg)).At(name.Span)
}

// callAs returns the call e as the template of a fn.Replacement writes it: $* is
// all the arguments as they are, and $1 the first one. It reports false if the
// template is "" or has not as many arguments as e.
func (b *binder) callAs(template string, e *ast.Call) (string, bool) {
	if template == "" {
		return "", false
	}
	if strings.Contains(template, "$*") {
		open := e.Name.Span.End() + strings.IndexByte(b.sql[e.Name.Span.End():e.ArgsEnd], '(')
		return strings.ReplaceAll(template, "$*", b.sql[open+1:e.ArgsEnd-1]), true
	}
	used := 0
	var out strings.Builder
	for i := 0; i < len(template); i++ {
		if n := int(template[min(i+1, len(template)-1)] - '0'); template[i] == '$' && n >= 1 && n <= 9 {
			if n > len(e.Args) {
				return "", false
			}
			out.WriteString(b.operandText(e.Args[n-1]))
			used = max(used, n)
			i++
			continue
		}
		out.WriteByte(template[i])
	}
	return out.String(), used == len(e.Args)
}

// misspelled returns the function that name is one or two letters away from, if
// there is exactly one.
func (b *binder) misspelled(name ast.Ident) (string, bool) {
	if _, known := fn.Lacking(name.Name); known || duckDBFunctions()[lower(name.Name)] {
		return "", false
	}
	return hint.Misspelled(functionNames(b.funcs), lower(name.Name))
}

func functionNames(funcs *fn.Table) []string {
	var names []string
	for _, group := range funcs.Groups() {
		for _, f := range group.Funcs {
			names = append(names, f.Name)
		}
	}
	return names
}

// UnknownFunction is the error for a call of name, or nil if funcs has it. A
// function of DuckDB is unsupported-syntax, because the query is not wrong. Any
// other name is function-not-found, with the names that are close to it.
func UnknownFunction(funcs *fn.Table, name ast.Ident) *diag.Error {
	if _, ok := funcs.Lookup(name.Name); ok {
		return nil
	}
	word := lower(name.Name)
	if word == fn.JSONEach.Name {
		// DuckDB: "is a table function but it was used as a scalar function".
		return diag.Errorf(diag.SQLSyntax, "json_each is a table of FROM, with a row for each key of an object, and not a function: write it after the table of the input, as in from stdin, json_each(deps)").At(name.Span)
	}
	if r, ok := fn.Instead(word); ok {
		use := "write " + r.Use
		if r.But != "" {
			use = r.Use + " " + r.But
		}
		called := strings.TrimPrefix(r.Use, "not ")
		called, _, _ = strings.Cut(called, "(")
		if strings.ContainsAny(called, "[ ") {
			called = ""
		}
		var err *diag.Error
		if r.DuckDB {
			err = diag.Errorf(diag.UnsupportedSyntax, "quern does not have the function %s in this version: %s", word, use)
		} else {
			err = diag.Errorf(diag.FunctionNotFound, "there is no function %s: %s", word, use)
		}
		if called != "" {
			err.Candidates = []string{called}
		}
		return err.At(name.Span)
	}
	if l, ok := fn.Lacking(word); ok {
		return lacking(name, l, "")
	}
	if duckDBFunctions()[word] {
		return diag.Errorf(diag.UnsupportedSyntax, "quern does not have the function %s in this version: %s", word, elsewhere).At(name.Span)
	}
	names := functionNames(funcs)
	err := diag.Errorf(diag.FunctionNotFound, "there is no function %s: quern --help lists the functions", word).
		At(name.Span).
		WithCandidates(similar(names, word)...)
	if nearest, ok := hint.Misspelled(names, word); ok {
		err.Message = fmt.Sprintf("there is no function %s: the closest name is %s", word, nearest)
	}
	return err
}

// duckdb_functions.txt has the name of every function, macro and operator of
// DuckDB 2.0.1, one in a line. It is what tells a function that quern lacks
// from a name that is none. This writes it again, for another version:
//
//	"$(sh scripts/duckdb.sh)" -no-init -noheader -list -c \
//	  'select distinct function_name from duckdb_functions() order by function_name collate "C"' \
//	  > internal/bind/duckdb_functions.txt
//
//go:embed duckdb_functions.txt
var duckDBFunctionList string

// parserFunctions are the names that DuckDB's parser turns into other syntax, so
// duckdb_functions() does not list them (ParserRewriteFunction in
// src/parser/peg/transformer/transform_expression.cpp).
var parserFunctions = [...]string{"construct_array", "date", "ifnull", "try", "unpack"}

var duckDBFunctions = sync.OnceValue(func() map[string]bool {
	names := map[string]bool{}
	for name := range strings.Lines(duckDBFunctionList) {
		names[strings.TrimSuffix(name, "\n")] = true
	}
	for _, name := range parserFunctions {
		names[name] = true
	}
	return names
})
