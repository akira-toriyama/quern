package parse

import (
	"fmt"
	"strings"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
)

// dump writes a query with every operator in front of its operands, so that a
// test shows which operand belongs to which operator:
//
//	select (= lane 'ready') as x | from stdin | where … | order … | limit …
func dump(q *ast.Query) string {
	var items []string
	for _, item := range q.Select {
		items = append(items, dumpExpr(item.Expr)+dumpAlias(item.Alias))
	}
	distinct := ""
	if q.Distinct {
		distinct = "distinct "
	}
	var out []string
	for _, w := range q.With {
		text := "with " + dumpIdent(w.Name)
		if len(w.Columns) > 0 {
			text += " (" + dumpPath(w.Columns) + ")"
		}
		out = append(out, text+" [ "+dump(w.Query)+" ]")
	}
	out = append(out, "select "+distinct+strings.Join(items, ", "))
	switch from := q.From; {
	case from == nil:
	case from.Query != nil:
		text := "from [ " + dump(from.Query) + " ]" + dumpAlias(from.Alias)
		if len(from.Columns) > 0 {
			text += " (" + dumpPath(from.Columns) + ")"
		}
		out = append(out, text)
	default:
		out = append(out, "from "+dumpPath(append([]ast.Ident{from.Name}, from.Place...))+dumpAlias(from.Alias))
	}
	for _, u := range q.Unnests {
		text := "unnest " + dumpExpr(u.List) + dumpAlias(u.Alias)
		if u.Each {
			text = "each " + dumpExpr(u.List) + dumpAlias(u.Alias)
		}
		if u.Left {
			text = "left " + text
		}
		if len(u.Columns) > 0 {
			text += " (" + dumpPath(u.Columns) + ")"
		}
		out = append(out, text)
	}
	if q.Where != nil {
		out = append(out, "where "+dumpExpr(q.Where))
	}
	if q.GroupByAll {
		out = append(out, "group all")
	}
	if len(q.GroupBy) > 0 {
		items = nil
		for _, entry := range q.GroupBy {
			items = append(items, dumpExpr(entry))
		}
		out = append(out, "group "+strings.Join(items, ", "))
	}
	if q.Having != nil {
		out = append(out, "having "+dumpExpr(q.Having))
	}
	if len(q.OrderBy) > 0 {
		out = append(out, "order "+dumpOrder(q.OrderBy))
	}
	if q.Limit != nil {
		out = append(out, "limit "+dumpExpr(q.Limit))
	}
	if q.Offset != nil {
		out = append(out, "offset "+dumpExpr(q.Offset))
	}
	return strings.Join(out, " | ")
}

func dumpOrder(order []ast.OrderItem) string {
	var items []string
	for _, item := range order {
		s := dumpExpr(item.Expr)
		if item.Desc {
			s += " desc"
		}
		items = append(items, s+[]string{"", " nulls first", " nulls last"}[item.Nulls])
	}
	return strings.Join(items, ", ")
}

func dumpAlias(alias *ast.Ident) string {
	if alias == nil {
		return ""
	}
	return " as " + dumpIdent(*alias)
}

func dumpIdent(name ast.Ident) string {
	if name.Quoted {
		return `"` + name.Name + `"`
	}
	return name.Name
}

func dumpPath(path []ast.Ident) string {
	var parts []string
	for _, part := range path {
		parts = append(parts, dumpIdent(part))
	}
	return strings.Join(parts, ".")
}

var typeNamesOf = map[ast.TypeKind]string{
	ast.TypeVarchar: "varchar", ast.TypeBoolean: "boolean", ast.TypeInteger: "integer", ast.TypeBigInt: "bigint",
	ast.TypeHugeInt: "hugeint", ast.TypeDouble: "double", ast.TypeDecimal: "decimal", ast.TypeDate: "date", ast.TypeTime: "time",
	ast.TypeTimestamp: "timestamp", ast.TypeTimestampTZ: "timestamptz", ast.TypeUUID: "uuid",
}

var opNames = map[ast.BinaryOp]string{
	ast.OpEq: "=", ast.OpNe: "!=", ast.OpLt: "<", ast.OpLe: "<=", ast.OpGt: ">", ast.OpGe: ">=",
	ast.OpDistinct: "distinct", ast.OpNotDistinct: "same", ast.OpAnd: "and", ast.OpOr: "or",
	ast.OpArrow: "->", ast.OpArrowText: "->>",
}

func dumpExpr(x ast.Expr) string {
	list := func(name string, not bool, xs ...ast.Expr) string {
		if not {
			name = "not-" + name
		}
		for _, x := range xs {
			name += " " + dumpExpr(x)
		}
		return "(" + name + ")"
	}
	switch n := x.(type) {
	case *ast.Star:
		star := "*"
		if n.Table != nil {
			star = dumpIdent(*n.Table) + ".*"
		}
		if n.Exclude == nil {
			return star
		}
		var names []string
		for _, column := range n.Exclude {
			names = append(names, dumpExpr(column))
		}
		return "(" + star + " without " + strings.Join(names, " ") + ")"
	case *ast.ColumnRef:
		return dumpPath(n.Path)
	case *ast.Field:
		return "(field " + dumpExpr(n.X) + " " + dumpIdent(n.Name) + ")"
	case *ast.Index:
		return list("index", false, n.X, n.Index)
	case *ast.Literal:
		switch n.Kind {
		case ast.LiteralNull:
			return "null"
		case ast.LiteralString:
			return "'" + n.Text + "'"
		}
		return n.Text
	case *ast.Unary:
		return list(map[ast.UnaryOp]string{ast.OpNot: "not", ast.OpNeg: "neg"}[n.Op], false, n.X)
	case *ast.Binary:
		return list(opNames[n.Op], false, n.Left, n.Right)
	case *ast.IsNull:
		return list("null?", n.Not, n.X)
	case *ast.IsBool:
		return list(fmt.Sprintf("%t?", n.Value), n.Not, n.X)
	case *ast.In:
		return list("in", n.Not, append([]ast.Expr{n.X}, n.List...)...)
	case *ast.InText:
		return list("in-text", n.Not, n.X, n.Text)
	case *ast.InList:
		return list("in-list", n.Not, n.X, n.List)
	case *ast.EqualsAny:
		return list("=any", false, n.X, n.List)
	case *ast.Like:
		name := "like"
		if n.IgnoreCase {
			name = "ilike"
		}
		if n.Escape != nil {
			return list(name, n.Not, n.X, n.Pattern, n.Escape)
		}
		return list(name, n.Not, n.X, n.Pattern)
	case *ast.Cast:
		name := "cast"
		if n.Try {
			name = "try-cast"
		}
		typ := typeNamesOf[n.Type.Kind]
		if n.Type.Kind == ast.TypeDecimal {
			typ += fmt.Sprintf("(%d,%d)", n.Type.Width, n.Type.Scale)
		}
		return list(name+" "+typ, false, n.X)
	case *ast.Call:
		name := "call " + dumpIdent(n.Name)
		if n.Star {
			name += " *"
		}
		if n.Distinct {
			name += " distinct"
		}
		out := list(name, false, n.Args...)
		if len(n.OrderBy) > 0 {
			out = strings.TrimSuffix(out, ")") + " order " + dumpOrder(n.OrderBy) + ")"
		}
		if n.Filter != nil {
			out = "(filter " + out + " " + dumpExpr(n.Filter) + ")"
		}
		return out
	case *ast.Subquery:
		if n.Exists {
			return "(exists [ " + dump(n.Query) + " ])"
		}
		return "[ " + dump(n.Query) + " ]"
	case *ast.Lambda:
		out := "(lambda"
		for _, name := range n.Params {
			out += " " + name.Name
		}
		return out + ": " + dumpExpr(n.Body) + ")"
	case *ast.Comprehension:
		out := "(each"
		for _, name := range n.Params {
			out += " " + dumpIdent(name)
		}
		out += " in " + dumpExpr(n.List)
		if n.If != nil {
			out += " if " + dumpExpr(n.If)
		}
		return out + ": " + dumpExpr(n.Result) + ")"
	}
	return fmt.Sprintf("<%T>", x)
}

// children returns the nodes and names directly under x, in the order of the
// text.
func children(x ast.Expr) (exprs []ast.Expr, spans []diag.Span) {
	switch n := x.(type) {
	case *ast.Star:
		if n.Table != nil {
			spans = append(spans, n.Table.Span)
		}
		for _, column := range n.Exclude {
			exprs = append(exprs, column)
		}
	case *ast.ColumnRef:
		for _, part := range n.Path {
			spans = append(spans, part.Span)
		}
	case *ast.Field:
		exprs, spans = []ast.Expr{n.X}, []diag.Span{n.Name.Span}
	case *ast.Index:
		exprs = []ast.Expr{n.X, n.Index}
	case *ast.Unary:
		exprs = []ast.Expr{n.X}
	case *ast.Binary:
		exprs, spans = []ast.Expr{n.Left, n.Right}, []diag.Span{n.OpSpan}
	case *ast.IsNull:
		exprs = []ast.Expr{n.X}
	case *ast.IsBool:
		exprs = []ast.Expr{n.X}
	case *ast.In:
		exprs = append([]ast.Expr{n.X}, n.List...)
	case *ast.InText:
		exprs = []ast.Expr{n.X, n.Text}
	case *ast.InList:
		exprs, spans = []ast.Expr{n.X, n.List}, []diag.Span{n.In}
	case *ast.EqualsAny:
		exprs = []ast.Expr{n.X, n.List}
	case *ast.Cast:
		exprs, spans = []ast.Expr{n.X}, []diag.Span{n.Type.Span}
	case *ast.Like:
		exprs = []ast.Expr{n.X, n.Pattern}
		if n.Escape != nil {
			exprs = append(exprs, n.Escape)
		}
	case *ast.Call:
		exprs, spans = n.Args, []diag.Span{n.Name.Span}
	case *ast.Lambda:
		exprs = []ast.Expr{n.Body}
		for _, name := range n.Params {
			spans = append(spans, name.Span)
		}
	case *ast.Comprehension:
		exprs = []ast.Expr{n.Result, n.List}
		if n.If != nil {
			exprs = append(exprs, n.If)
		}
		for _, name := range n.Params {
			spans = append(spans, name.Span)
		}
	}
	return exprs, spans
}

// roots returns the expressions of q that are under no other expression.
func roots(q *ast.Query) []ast.Expr {
	var out []ast.Expr
	for _, item := range q.Select {
		out = append(out, item.Expr)
	}
	for _, u := range q.Unnests {
		out = append(out, u.List)
	}
	for _, item := range q.OrderBy {
		out = append(out, item.Expr)
	}
	for _, x := range []ast.Expr{q.Where, q.Limit, q.Offset} {
		if x != nil {
			out = append(out, x)
		}
	}
	return out
}
