package bind

import (
	"slices"
	"strconv"
	"strings"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/keyword"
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
// lambda first, as in DuckDB 2.0.1.
//
// A name with a dot after it, as in x.a, whose first name is a parameter and
// also a column or a table of the query, is an error (D-055 in
// docs/duckdb-differences.md). DuckDB 2.0.1 reads it by the part of the query:
//
//   - In FROM, x is the parameter before it is a table or a column: the tables
//     in front of an unnest are those of a lateral join, which DuckDB looks at
//     after the lambda.
//   - In WHERE, x is a table before it is the parameter, and the parameter
//     before it is a column.
//   - In the select list, GROUP BY, HAVING, ORDER BY and an aggregate, DuckDB
//     resolves the names before it binds the lambda
//     (ColumnQualifier::QualifyColumnNames in src/planner/column_qualifier.cpp),
//     and x is a table or a column of the query before it is the parameter.
//     Only a run whose last name is a parameter is left for the lambda.
//
// So the same x.a gave the column in one clause and the element in another, and
// nothing said which. The hint gives the parameter a new name (renamedParam).
// Any other dotted name whose first name is a parameter reads the element, as in
// DuckDB, and so does (x).a after `lambda x:`. A column of a query around the
// query does not count: DuckDB reads the element there in every clause.
//
// # What it cannot hold
//
// DuckDB refuses a query and an unnest in a lambda, and an aggregate that reads
// a parameter. So does quern.

// lambdaScope is a lambda whose expression is being bound, or a list
// comprehension, whose parts are bound as lambdas.
type lambdaScope struct {
	names []ast.Ident
	// elem is the type of an element, with the mark of a value of the input if
	// the list has it on its elements (value.Type.Inferred).
	elem value.Type
	// comprehension says that it is a list comprehension, for a message.
	comprehension bool
}

// what names the scope in a message, and element the name that it gives to an
// element.
func (l *lambdaScope) what() string {
	if l.comprehension {
		return "a list comprehension"
	}
	return "a lambda"
}

func (l *lambdaScope) element() string {
	if l.comprehension {
		return "the name after FOR in a list comprehension"
	}
	return "the parameter of a lambda"
}

// param returns the parameter that name means, or nil.
func (b *binder) param(name ast.Ident) *plan.Param {
	up, l, i := b.scopeOf(name)
	switch {
	case l == nil:
		return nil
	case i > 0:
		return &plan.Param{Span: name.Span, Name: l.names[i].Name, Up: up, Place: true, Typ: value.BigIntType}
	}
	return &plan.Param{Span: name.Span, Name: l.names[i].Name, Up: up, Typ: l.elem}
}

// scopeOf returns the innermost lambda of b.lambdas that gives the name name,
// how many lambdas out it is, and the index of the name in its names. l is nil
// if none gives it.
func (b *binder) scopeOf(name ast.Ident) (up int, l *lambdaScope, at int) {
	for depth, l := range slices.Backward(b.lambdas) {
		for i, own := range l.names {
			if value.EqualName(own.Name, name.Name) {
				return len(b.lambdas) - 1 - depth, l, i
			}
		}
	}
	return 0, nil, -1
}

// clash is the error for path, a dotted run of names whose first is a parameter
// of a lambda around it and also a column or a table of the query, or nil (see
// the top of this file).
func (b *binder) clash(path []ast.Ident) error {
	if len(path) < 2 || len(b.lambdas) == 0 {
		return nil
	}
	_, l, i := b.scopeOf(path[0])
	if l == nil {
		return nil
	}
	what := b.columnOrTable(path[0].Name)
	if what == "" {
		return nil
	}
	at := path[0].Span.Cover(path[len(path)-1].Span)
	first := textOf(b.sql, path[0].Span)
	return diag.Errorf(diag.SQLSyntax, "%s is %s and also a %s of the query, so %s could read either, and DuckDB reads one or the other by the clause: give %s a name that no column or table has",
		first, l.element(), what, textOf(b.sql, at), first).
		At(at).
		WithHint(b.renamedParam(l.names[i].Name))
}

// columnOrTable says what of the query has the name name: "table" for a table of
// FROM, also an UNNEST of FROM, "column" for a column of one, or "". Over an open
// source the columns of the input are not known, and do not count.
func (b *binder) columnOrTable(name string) string {
	if slices.ContainsFunc(b.tables, func(t tableName) bool { return value.EqualName(t[0], name) }) || b.listTable(name) != nil {
		return "table"
	}
	if len(b.listColumns(name)) > 0 {
		return "column"
	}
	if !b.src.Open {
		at, several := find(fieldNames(b.scan.Cols), name)
		named, _ := find(b.src.Names, name)
		if at >= 0 || len(several) > 0 || named >= 0 {
			return "column"
		}
	}
	return ""
}

// renamedParam returns the query with a new name for the parameters called
// old: in front of the colon of each lambda and list comprehension of the query
// that gives the name, and wherever its body reads that parameter. All of them
// change, so that a lambda in GROUP BY stays the same as the one in the select
// list. The new name is old with a number after it that the query does not
// write and that no column or table has.
//
// A name inside an aggregate in such a body keeps its spelling: an aggregate
// cannot read a parameter, so there it means the column, as it does in DuckDB.
func (b *binder) renamedParam(old string) string {
	var spans []diag.Span
	taken := map[string]bool{}
	var walk func(e ast.Expr, bound bool)
	walk = func(e ast.Expr, bound bool) {
		// gives reports whether the body of a lambda that gives names reads the
		// parameter where it reads old.
		gives := func(names []ast.Ident) bool {
			inner := bound
			for _, name := range names {
				taken[lower(name.Name)] = true
				if value.EqualName(name.Name, old) {
					spans = append(spans, name.Span)
					inner = true
				}
			}
			return inner
		}
		switch e := e.(type) {
		case nil:
			return
		case *ast.ColumnRef:
			taken[lower(e.Path[0].Name)] = true
			if bound && value.EqualName(e.Path[0].Name, old) {
				spans = append(spans, e.Path[0].Span)
			}
			return
		case *ast.Lambda:
			walk(e.Body, gives(e.Params))
			return
		case *ast.Comprehension:
			// The list is outside the names that the comprehension gives.
			walk(e.List, bound)
			inner := gives(e.Params)
			walk(e.Result, inner)
			walk(e.If, inner)
			return
		case *ast.Call:
			if b.isAggregate(e) {
				bound = false
			}
		}
		for _, child := range children(e) {
			walk(child, bound)
		}
	}
	q := b.query
	for _, u := range q.Unnests {
		walk(u.List, false)
	}
	for _, item := range q.Select {
		walk(item.Expr, false)
	}
	for _, o := range q.OrderBy {
		walk(o.Expr, false)
	}
	for _, e := range append(slices.Clone(q.GroupBy), q.Where, q.Having, q.Limit, q.Offset) {
		walk(e, false)
	}
	free := func(name string) bool {
		for o := b; o != nil; o = o.outer {
			if o.columnOrTable(name) != "" || o.src.Open && slices.ContainsFunc(o.scan.Cols, func(f value.Field) bool { return value.EqualName(f.Name, name) }) {
				return false
			}
		}
		return !taken[lower(name)]
	}
	name := old
	for n := 1; !free(name); n++ {
		name = old + strconv.Itoa(n)
	}
	slices.SortFunc(spans, func(a, b diag.Span) int { return a.Offset - b.Offset })
	var out strings.Builder
	last := 0
	for _, span := range spans {
		out.WriteString(b.sql[last:span.Offset])
		out.WriteString(keyword.Quote(name))
		last = span.End()
	}
	out.WriteString(b.sql[last:])
	return out.String()
}

// paramFields binds a dotted run of names whose first is a parameter, as the
// fields of the element, or returns nil if the first is no parameter. clash has
// looked at the run already.
func (b *binder) paramFields(path []ast.Ident) (plan.Expr, error) {
	p := b.param(path[0])
	if p == nil {
		return nil, nil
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
// of a lambda around it. A lambda or a list comprehension in e hides those
// parameters behind its own names: in list_filter(sizes, lambda x: x > 0), x is
// no parameter of a lambda x around it.
func (b *binder) mentionsParam(e ast.Expr) bool {
	if len(b.lambdas) == 0 {
		return false
	}
	return b.mentionsParamBehind(e, nil)
}

// mentionsParamBehind is mentionsParam inside lambdas of e that give the names
// own.
func (b *binder) mentionsParamBehind(e ast.Expr, own []ast.Ident) bool {
	in := func(own []ast.Ident) func(ast.Expr) bool {
		return func(e ast.Expr) bool { return b.mentionsParamBehind(e, own) }
	}
	switch e := e.(type) {
	case *ast.ColumnRef:
		name := e.Path[0]
		return !slices.ContainsFunc(own, func(o ast.Ident) bool { return value.EqualName(o.Name, name.Name) }) && b.param(name) != nil
	case *ast.Lambda:
		return in(append(own[:len(own):len(own)], e.Params...))(e.Body)
	case *ast.Comprehension:
		// The list is outside the names that the comprehension gives.
		inner := in(append(own[:len(own):len(own)], e.Params...))
		return in(own)(e.List) || inner(e.Result) || e.If != nil && inner(e.If)
	}
	return slices.ContainsFunc(children(e), in(own))
}

// paramAggregate is the error for the call e of the aggregate f, which reads a
// parameter of the lambda around it, the last of b.lambdas.
//
// A name in it that is also a column or a table is the error of clash instead:
// DuckDB reads the column there.
func (b *binder) paramAggregate(e *ast.Call, f *fn.Func) error {
	if err := b.clashIn(e, nil); err != nil {
		return err
	}
	return diag.Errorf(diag.SQLSyntax, "an aggregate (%s) is computed from the rows, and cannot read %s, which is one element of one list, in DuckDB either: a function of the list, such as list_sum(list) or len(list), computes a value from its elements", f.Name, b.lambdas[len(b.lambdas)-1].element()).At(e.Span)
}

// clashIn is the error of clash for the first dotted run of names in e whose
// first name is a parameter of a lambda around e, or nil. own are the names that
// lambdas in e give, which hide those parameters.
func (b *binder) clashIn(e ast.Expr, own []ast.Ident) error {
	in := func(own []ast.Ident, exprs ...ast.Expr) error {
		for _, e := range exprs {
			if err := b.clashIn(e, own); err != nil {
				return err
			}
		}
		return nil
	}
	switch e := e.(type) {
	case nil:
		return nil
	case *ast.ColumnRef:
		if slices.ContainsFunc(own, func(o ast.Ident) bool { return value.EqualName(o.Name, e.Path[0].Name) }) {
			return nil
		}
		return b.clash(e.Path)
	case *ast.Lambda:
		return in(append(own[:len(own):len(own)], e.Params...), e.Body)
	case *ast.Comprehension:
		// The list is outside the names that the comprehension gives.
		if err := in(own, e.List); err != nil {
			return err
		}
		return in(append(own[:len(own):len(own)], e.Params...), e.Result, e.If)
	}
	return in(own, children(e)...)
}

// paramAggregates is the error for the first aggregate in exprs that reads a
// parameter of a lambda, or of a list comprehension, around it there, or nil.
//
// The query groups its rows because of such an aggregate, and then a column
// beside it has no value for a group. DuckDB says the aggregate first: it looks
// for such columns once the whole select list is bound. So does quern, which
// binds the expressions of a query that groups after this: the hint of the
// other error would leave the aggregate where it cannot run.
func (b *binder) paramAggregates(exprs ...ast.Expr) error {
	in := func(names []ast.Ident, comprehension bool, exprs ...ast.Expr) error {
		depth := len(b.lambdas)
		b.lambdas = append(b.lambdas, &lambdaScope{names: names, elem: value.NullType, comprehension: comprehension})
		defer func() { b.lambdas = b.lambdas[:depth] }()
		return b.paramAggregates(exprs...)
	}
	for _, e := range exprs {
		var err error
		switch e := e.(type) {
		case nil:
		case *ast.Call:
			if f, ok := b.funcs.Lookup(e.Name.Name); ok && b.funcs.Aggregate(f) && b.mentionsParam(e) {
				return b.paramAggregate(e, f)
			}
			err = b.paramAggregates(children(e)...)
		case *ast.Lambda:
			err = in(e.Params, false, e.Body)
		case *ast.Comprehension:
			// The list is outside the names that the comprehension gives.
			if err = b.paramAggregates(e.List); err == nil {
				err = in(e.Params, true, e.Result, e.If)
			}
		default:
			err = b.paramAggregates(children(e)...)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// strayLambda is the error for a lambda where no function takes one.
func strayLambda(e *ast.Lambda) error {
	return diag.Errorf(diag.SQLSyntax, "a lambda is the last argument of list_filter or list_transform, and stands nowhere else: write it there, as in list_filter(tags, lambda x: x = 'web')").At(e.Span)
}

// insideLambda is the error for what, which DuckDB refuses in a lambda and in a
// list comprehension too, or nil outside them.
func (b *binder) insideLambda(at diag.Span, what string) error {
	if len(b.lambdas) == 0 {
		return nil
	}
	return diag.Errorf(diag.SQLSyntax, "%s computes one value for an element from that element and the row, and cannot hold %s, in DuckDB either: open the list in FROM, as in from %s, unnest(tags) as t(tag), where each element is a row", b.lambdas[len(b.lambdas)-1].what(), what, b.tableText()).At(at)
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
	if err := b.paramNames(lambda.Params, "the lambda of "+f.Name, "the lambda"); err != nil {
		return nil, err
	}
	list, err := b.operand(e.Args[0])
	if err != nil {
		return nil, err
	}
	if t := list.Type(); !isList(t) {
		// The function says what it takes.
		if _, err := f.Bind([]fn.Operand{{Type: t}}); err != nil {
			return nil, located(err, e.Args[0].Pos())
		}
	}
	each := eachElement{at: e.Span, list: list}
	bodies, err := b.bodies(each, lambda)
	if err != nil {
		return nil, err
	}
	return b.eachCall(each, f, bodies...)
}

// paramNames is the error for the names that a lambda or a list comprehension
// gives to an element and to its place in the list, or nil. DuckDB refuses a
// third name, and one name for both. of names the lambda or the comprehension in
// the first error, and short in the second.
func (b *binder) paramNames(names []ast.Ident, of, short string) error {
	switch {
	case len(names) > 2:
		return diag.Errorf(diag.SQLSyntax, "%s names an element and then its place in the list, which counts from 1, and nothing after them: leave out %s", of, textOf(b.sql, names[2].Span)).At(names[2].Span)
	case len(names) == 2 && value.EqualName(names[0].Name, names[1].Name):
		return diag.Errorf(diag.SQLSyntax, "%s gives the name %s to an element and to its place in the list: give one of them another name", short, textOf(b.sql, names[1].Span)).At(names[1].Span)
	}
	return nil
}

// isList reports whether t is the type of a list whose elements a lambda can be
// computed for: a list, or the NULL of a column that is null in every row (D-010
// in docs/duckdb-differences.md), which has none.
func isList(t value.Type) bool {
	return t.Kind == value.KindList && t.Elem != nil || t.Kind == value.KindNull
}

// eachElement is what the lambdas of a call are computed over: the list, which
// is bound, and the span of the call. comprehension says that the call is a
// list comprehension.
type eachElement struct {
	at            diag.Span
	list          plan.Expr
	comprehension bool
}

// bodies binds the expressions of lambdas, which have the same names, for the
// elements of each.list: the lambda of a call, or the parts of a list
// comprehension. Each comes back as a plan.Lambda.
func (b *binder) bodies(each eachElement, lambdas ...*ast.Lambda) ([]*plan.Lambda, error) {
	scope := &lambdaScope{names: lambdas[0].Params, elem: value.NullType, comprehension: each.comprehension}
	if t := each.list.Type(); t.Kind == value.KindList && t.Elem != nil {
		scope.elem = *t.Elem
	}
	out := make([]*plan.Lambda, len(lambdas))
	depth := len(b.lambdas)
	for i, lambda := range lambdas {
		b.lambdas = append(b.lambdas, scope)
		body, err := b.operand(lambda.Body)
		b.lambdas = b.lambdas[:depth]
		if err != nil {
			return nil, err
		}
		out[i] = &plan.Lambda{Span: lambda.Span, Body: body}
	}
	return out, nil
}

// eachCall binds f, a function that computes lambdas for each element of a
// list, to each.list and to the lambdas that bodies made.
//
// The result keeps the mark of the values of the input that it carries
// unchanged (value.Type.Inferred), as its type is copied from theirs:
// list_filter keeps elements of the list, and each element of what
// list_transform and a list comprehension give is the value of the lambda, such
// as the element itself, as in [s for s in steps if s.n > 1], or a field of it.
// A value that the lambda makes, such as coalesce(s.due, '-'), has no mark, and
// neither has the result of a function without a lambda (call).
func (b *binder) eachCall(each eachElement, f *fn.Func, lambdas ...*plan.Lambda) (plan.Expr, error) {
	list := each.list
	operands := []fn.Operand{{Type: list.Type(), Null: nullConstant(list)}}
	for _, l := range lambdas {
		operands = append(operands, fn.Operand{Type: l.Body.Type(), Null: nullConstant(l.Body)})
	}
	impl, err := f.Bind(operands)
	if err != nil {
		return nil, located(err, each.at)
	}
	if impl.Each == nil || len(impl.Params) != len(operands) {
		return nil, diag.Errorf(diag.Internal, "%s takes a lambda and is bound to no function of one", f.Name).At(each.at)
	}
	if list, err = b.convert(list, impl.Params[0], nil); err != nil {
		return nil, err
	}
	args := []plan.Expr{list}
	for i, l := range lambdas {
		body, err := b.convert(l.Body, impl.Params[i+1], nil)
		if err != nil {
			return nil, err
		}
		args = append(args, &plan.Lambda{Span: l.Span, Body: body})
	}
	return &plan.Call{Span: each.at, Func: f, Impl: impl, Args: args}, nil
}

// comprehension binds a list comprehension as the calls that DuckDB 2.0.1 makes
// of it. The names after FOR are those of a lambda, and mean what they mean in
// one (see the top of this file):
//
//   - `[v for x in l]` is list_transform(l, lambda x: v).
//   - `[v for x in l if c]` is list_transform(list_filter(l, lambda x: c), lambda
//     x: v), so v is not computed for an element that c drops.
//   - DuckDB computes v for every element, and so stops at a v that fails for an
//     element that c drops, in two cases (fn.Comprehension). One is a
//     comprehension in a lambda or in the value or the condition of another
//     comprehension: its optimizer, which writes the form above, does not look
//     into a lambda. The other is `[v for x, i in l if c]` where v reads i or
//     holds a call with a lambda (everyElement). The place is the one in l.
//
// Measured on 2026-12-31, with a cast in v that fails for a dropped element.
func (b *binder) comprehension(e *ast.Comprehension) (plan.Expr, error) {
	if err := b.paramNames(e.Params, "a list comprehension", "a list comprehension"); err != nil {
		return nil, err
	}
	inLambda := len(b.lambdas) > 0
	list, err := b.operand(e.List)
	if err != nil {
		return nil, err
	}
	if t := list.Type(); !isList(t) {
		// The function says what it takes.
		_, err := fn.Comprehension.Bind([]fn.Operand{{Type: t}})
		return nil, located(err, e.List.Pos())
	}
	transform, err := b.builtin("list_transform", e.Span)
	if err != nil {
		return nil, err
	}
	filter, err := b.builtin("list_filter", e.Span)
	if err != nil {
		return nil, err
	}
	each := eachElement{at: e.Span, list: list, comprehension: true}
	result := &ast.Lambda{Span: e.Result.Pos(), Params: e.Params, Body: e.Result}
	if e.If == nil {
		bodies, err := b.bodies(each, result)
		if err != nil {
			return nil, err
		}
		return b.eachCall(each, transform, bodies...)
	}
	// DuckDB binds the condition in front of the value, so its error comes first.
	bodies, err := b.bodies(each, &ast.Lambda{Span: e.If.Pos(), Params: e.Params, Body: e.If}, result)
	if err != nil {
		return nil, err
	}
	if inLambda || len(e.Params) > 1 && everyElement(bodies[1].Body) {
		return b.eachCall(each, fn.Comprehension, bodies...)
	}
	if each.list, err = b.eachCall(each, filter, bodies[0]); err != nil {
		return nil, err
	}
	return b.eachCall(each, transform, bodies[1])
}

// builtin returns the function name, which a list comprehension is computed
// with. at is the span of the comprehension.
func (b *binder) builtin(name string, at diag.Span) (*fn.Func, error) {
	f, ok := b.funcs.Lookup(name)
	if !ok || !f.Lambda {
		return nil, diag.Errorf(diag.Internal, "a list comprehension needs the function %s, which this build does not have", name).At(at)
	}
	return f, nil
}

// everyElement reports whether DuckDB computes v, the value of a list
// comprehension that names the place of an element, for the elements that the
// condition drops too. Its optimizer leaves the comprehension as the parser wrote
// it if v reads the first value that the lambda is computed from, which is the
// place. A call with a lambda in v reads it too, whatever its lambda reads:
// DuckDB hands such a call every name of the lambdas around it
// (UsesIndexParameter in src/optimizer/rule/list_comprehension_rewrite.cpp, and
// BindLambdaFunction in src/planner/binder/expression/bind_function_expression.cpp).
func everyElement(v plan.Expr) bool {
	found := false
	var see func(x plan.Expr) plan.Expr
	see = func(x plan.Expr) plan.Expr {
		switch x := x.(type) {
		case *plan.Param:
			// No lambda is between v and x: the walk stops at a call with one.
			found = found || x.Place && x.Up == 0
		case *plan.Call:
			found = found || x.Func.Lambda
		}
		if !found {
			rebuilt(x, see)
		}
		return x
	}
	see(v)
	return found
}
