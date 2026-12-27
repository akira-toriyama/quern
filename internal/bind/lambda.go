package bind

import (
	"slices"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// A lambda is the last argument of a function that computes it for each element
// of a list (fn.Func.Lambda): `lambda x: x.a = 1` in list_filter(items, lambda
// x: x.a = 1). Its expression reads the row that the call reads, and the names in
// front of the colon: the element, and after it the place of the element in the
// list, which counts from 1.
//
// # What a name means
//
// A name alone is a parameter before it is a column, and that of the innermost
// lambda first, as in DuckDB 2.0.1. A name with a dot after it, as in x.a, is
// the table and a column first, but in FROM. Then DuckDB decides by the part of
// the query:
//
//   - In FROM, x is the parameter before it is a table or a column: the tables
//     in front of an unnest are those of a lateral join, which DuckDB looks at
//     after the lambda.
//   - In WHERE, x is the parameter before it is a column.
//   - In the select list, GROUP BY, HAVING and ORDER BY, DuckDB resolves the
//     names before it binds the lambda (ColumnQualifier::QualifyColumnNames in
//     src/planner/column_qualifier.cpp), and x is a column of the tables of the
//     query before it is the parameter. Only a run whose last name is a
//     parameter is left for the lambda.
//
// So after `lambda x:`, x.a reads the column x of the input in the select list,
// if there is one, and the element in WHERE. quern does the same.
//
// # What it cannot hold
//
// DuckDB refuses a query and an unnest in a lambda, and an aggregate that reads
// a parameter. So does quern.

// lambdaScope is a lambda whose expression is being bound.
type lambdaScope struct {
	names []ast.Ident
	// elem is the type of an element, and inferred says that the list is a
	// column of the input, or a part of one (inferred).
	elem     value.Type
	inferred bool
}

// param returns the parameter that name means, or nil.
func (b *binder) param(name ast.Ident) *plan.Param {
	for depth, l := range slices.Backward(b.lambdas) {
		for i, own := range l.names {
			if !value.EqualName(own.Name, name.Name) {
				continue
			}
			up := len(b.lambdas) - 1 - depth
			if i > 0 {
				return &plan.Param{Span: name.Span, Name: own.Name, Up: up, Place: true, Typ: value.BigIntType}
			}
			return &plan.Param{Span: name.Span, Name: own.Name, Up: up, Typ: l.elem, Inferred: l.inferred}
		}
	}
	return nil
}

// paramFields binds a dotted run of names whose first is a parameter, as the
// fields of the element, or returns nil for the column that the run starts with
// instead (see the top of this file).
func (b *binder) paramFields(path []ast.Ident) (plan.Expr, error) {
	p := b.param(path[0])
	if p == nil {
		return nil, nil
	}
	if b.within != "WHERE" && b.within != "FROM" && !b.src.Open && b.param(path[len(path)-1]) == nil {
		if col, err := b.named(path[0], path[0].Span); col != nil || err != nil {
			return nil, nil
		}
	}
	var x plan.Expr = p
	for _, name := range path[1:] {
		var err error
		if x, err = b.field(x, name, path[0].Span.Cover(name.Span)); err != nil {
			return nil, err
		}
	}
	return x, nil
}

// mentionsParam reports whether e has a name in it that starts with a parameter
// of a lambda around it.
func (b *binder) mentionsParam(e ast.Expr) bool {
	if len(b.lambdas) == 0 {
		return false
	}
	if ref, ok := e.(*ast.ColumnRef); ok {
		return b.param(ref.Path[0]) != nil
	}
	return slices.ContainsFunc(children(e), b.mentionsParam)
}

// strayLambda is the error for a lambda where no function takes one.
func strayLambda(e *ast.Lambda) error {
	return diag.Errorf(diag.SQLSyntax, "a lambda is the last argument of list_filter or list_transform, and stands nowhere else: write it there, as in list_filter(tags, lambda x: x = 'web')").At(e.Span)
}

// insideLambda is the error for what, which DuckDB refuses in a lambda too, or
// nil outside one.
func (b *binder) insideLambda(at diag.Span, what string) error {
	if len(b.lambdas) == 0 {
		return nil
	}
	return diag.Errorf(diag.SQLSyntax, "a lambda computes one value for an element from that element and the row, and cannot hold %s, in DuckDB either: open the list in FROM, as in from %s, unnest(tags) as t(tag), where each element is a row", what, b.tableText()).At(at)
}

// lambdaOf returns the lambda of the call e of f, which takes a list and a
// lambda.
func lambdaOf(e *ast.Call, f *fn.Func) (*ast.Lambda, error) {
	if len(e.Args) == 2 {
		l, ok := e.Args[1].(*ast.Lambda)
		if _, first := e.Args[0].(*ast.Lambda); ok && !first {
			return l, nil
		}
	}
	return nil, diag.Errorf(diag.TypeMismatch, "%s takes a list and then a lambda, which says what to compute for an element: write the call as %s", f.Name, f.Usage).At(e.Span)
}

// lambdaCall binds a call of a function that computes a lambda for each element
// of a list.
func (b *binder) lambdaCall(e *ast.Call, f *fn.Func) (plan.Expr, error) {
	lambda, err := lambdaOf(e, f)
	if err != nil {
		return nil, err
	}
	names := lambda.Params
	switch {
	case len(names) > 2:
		return nil, diag.Errorf(diag.SQLSyntax, "the lambda of %s names an element and then its place in the list, which counts from 1, and nothing after them: leave out %s", f.Name, textOf(b.sql, names[2].Span)).At(names[2].Span)
	case len(names) == 2 && value.EqualName(names[0].Name, names[1].Name):
		return nil, diag.Errorf(diag.SQLSyntax, "the lambda gives the name %s to an element and to its place in the list: give one of them another name", textOf(b.sql, names[1].Span)).At(names[1].Span)
	}
	list, err := b.operand(e.Args[0])
	if err != nil {
		return nil, err
	}
	scope := &lambdaScope{names: names, elem: value.NullType, inferred: inferred(list)}
	switch t := list.Type(); {
	case t.Kind == value.KindList && t.Elem != nil:
		scope.elem = *t.Elem
	case t.Kind != value.KindNull:
		// The function says what it takes.
		if _, err := f.Bind([]fn.Operand{{Type: t}}); err != nil {
			return nil, located(err, e.Args[0].Pos())
		}
	}
	depth := len(b.lambdas)
	b.lambdas = append(b.lambdas, scope)
	body, err := b.operand(lambda.Body)
	b.lambdas = b.lambdas[:depth]
	if err != nil {
		return nil, err
	}
	impl, err := f.Bind([]fn.Operand{
		{Type: list.Type(), Null: nullConstant(list), Inferred: inferred(list)},
		{Type: body.Type(), Null: nullConstant(body), Inferred: inferred(body)},
	})
	if err != nil {
		return nil, located(err, e.Span)
	}
	if impl.Each == nil || len(impl.Params) != 2 {
		return nil, diag.Errorf(diag.Internal, "%s takes a lambda and is bound to no function of one", f.Name).At(e.Span)
	}
	if list, err = b.convert(list, impl.Params[0], nil); err != nil {
		return nil, err
	}
	if body, err = b.convert(body, impl.Params[1], nil); err != nil {
		return nil, err
	}
	return &plan.Call{Span: e.Span, Func: f, Impl: impl, Args: []plan.Expr{list, &plan.Lambda{Span: lambda.Span, Body: body}}}, nil
}
