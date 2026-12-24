package bind

import (
	_ "embed" // for duckdb_functions.txt
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// call binds a function call. The function says what it takes (fn.Func.Bind): it
// sees a quoted string as one, and gets each argument converted to the type it
// asks for.
func (b *binder) call(e *ast.Call) (plan.Expr, error) {
	f, ok := b.funcs.Lookup(e.Name.Name)
	if !ok {
		return nil, b.unknownFunction(e.Name)
	}
	args := make([]plan.Expr, len(e.Args))
	operands := make([]fn.Operand, len(e.Args))
	for i, arg := range e.Args {
		x, err := b.operand(arg)
		if err != nil {
			return nil, err
		}
		args[i], operands[i] = x, fn.Operand{Type: x.Type(), Inferred: inferred(x)}
		if c, ok := x.(*plan.Const); ok {
			operands[i].Const = &c.Value
		}
	}
	impl, err := f.Bind(operands)
	if err != nil {
		return nil, b.mistake(e, err)
	}
	if impl.Scalar == nil {
		return nil, cannot(e.Span, "group rows ("+f.Name+")", elsewhere)
	}
	if len(impl.Params) != len(args) {
		return nil, diag.Errorf(diag.Internal, "%s is bound to %d parameters for %d arguments", f.Name, len(impl.Params), len(args)).At(e.Span)
	}
	for i, to := range impl.Params {
		x, err := b.convert(args[i], to, nil)
		if err != nil {
			return nil, err
		}
		if cast, ok := x.(*plan.Cast); ok && cast.Implicit && impl.AsWritten && to.Kind == value.KindVarchar {
			cast.AsWritten = true
		}
		args[i] = x
	}
	return &plan.Call{Span: e.Span, Func: f, Impl: impl, Args: args}, nil
}

// mistake is the error of fn.Func.Bind for the call e: at the argument at fault,
// with the query as it should be, if the function says so (fn.Mistake), and else
// at the call.
func (b *binder) mistake(e *ast.Call, err error) error {
	m, ok := errors.AsType[*fn.Mistake](err)
	if !ok {
		return located(err, e.Span)
	}
	out := *m.Err
	if m.Instead != nil {
		out.Hint = b.sql
	}
	for i, arg := range slices.Backward(e.Args) {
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
			at = diag.Span{Offset: comma, Length: e.Span.End() - len(")") - comma}
		}
		out.Hint = rewrite(out.Hint, at, text)
	}
	return out.At(e.Args[m.Arg].Pos())
}

func (b *binder) unknownFunction(name ast.Ident) error { return UnknownFunction(b.funcs, name) }

// UnknownFunction is the error for a call of name, or nil if funcs has it. A
// function of DuckDB is unsupported-syntax, because the query is not wrong. Any
// other name is function-not-found, with the names that are close to it.
func UnknownFunction(funcs *fn.Table, name ast.Ident) *diag.Error {
	if _, ok := funcs.Lookup(name.Name); ok {
		return nil
	}
	if r, ok := fn.Instead(name.Name); ok {
		kind, what := diag.FunctionNotFound, "there is no function %s: write %s"
		if r.DuckDB {
			kind, what = diag.UnsupportedSyntax, "quern does not have the function %s in this version: write %s"
		}
		use := strings.TrimPrefix(r.Use, "not ")
		use, _, _ = strings.Cut(use, "(")
		return diag.Errorf(kind, what, name.Name, r.Use).At(name.Span).WithCandidates(use)
	}
	if duckDBFunctions()[lower(name.Name)] {
		return diag.Errorf(diag.UnsupportedSyntax, "quern does not have the function %s in this version: %s", lower(name.Name), elsewhere).At(name.Span)
	}
	var names []string
	for _, group := range funcs.Groups() {
		for _, f := range group.Funcs {
			names = append(names, f.Name)
		}
	}
	return diag.Errorf(diag.FunctionNotFound, "function %q not found", name.Name).
		At(name.Span).
		WithCandidates(similar(names, lower(name.Name))...)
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
