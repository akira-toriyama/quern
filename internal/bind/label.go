package bind

import (
	"strings"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/keyword"
)

// label is the name that DuckDB 2.0.1 gives to the column of e when the query
// gives it no alias: the last name of a place such as `facet.tags`, and for
// anything else the expression as DuckDB prints it, `(n != 3)`. The names in it
// keep the spelling of the query, unlike the name of a column alone, which has
// the spelling of the input. sql is the text of the query.
func label(sql string, e ast.Expr) string {
	if ref, ok := e.(*ast.ColumnRef); ok {
		return ref.Path[len(ref.Path)-1].Name
	}
	p := printer{sql: sql}
	p.expr(e)
	return p.out.String()
}

// printer writes a tree as DuckDB does: with parentheses around every operator,
// with the operators that LIKE, IS TRUE and the like stand for, and with a
// number as it was written.
type printer struct {
	sql string
	out strings.Builder
}

var binaryText = map[ast.BinaryOp]string{
	ast.OpEq: "=", ast.OpNe: "!=", ast.OpLt: "<", ast.OpLe: "<=", ast.OpGt: ">", ast.OpGe: ">=",
	ast.OpDistinct: "IS DISTINCT FROM", ast.OpNotDistinct: "IS NOT DISTINCT FROM",
	ast.OpAnd: "AND", ast.OpOr: "OR",
}

// write writes its arguments in turn: a string as it is, an expression with
// expr, and a list of them with commas.
func (p *printer) write(parts ...any) {
	for _, part := range parts {
		switch part := part.(type) {
		case string:
			p.out.WriteString(part)
		case ast.Expr:
			p.expr(part)
		case []ast.Expr:
			for i, x := range part {
				if i > 0 {
					p.write(", ")
				}
				p.expr(x)
			}
		}
	}
}

func (p *printer) expr(e ast.Expr) {
	switch e := e.(type) {
	case *ast.ColumnRef:
		for i, name := range e.Path {
			if i > 0 {
				p.write(".")
			}
			p.write(keyword.Quote(name.Name))
		}
	case *ast.Field:
		p.write("(", e.X, ").", keyword.Quote(e.Name.Name))
	case *ast.Index:
		p.write(e.X, "[", e.Index, "]")
	case *ast.Slice:
		p.write(e.X, "[")
		if e.Begin != nil {
			p.write(e.Begin)
		}
		p.write(":")
		if e.End != nil {
			p.write(e.End)
		}
		p.write("]")
	case *ast.Literal:
		p.write(literalText(e))
	case *ast.Unary:
		p.unary(e)
	case *ast.Binary:
		p.write("(")
		p.binary(e)
		p.write(")")
	case *ast.IsNull:
		p.write("(", e.X, choose(e.Not, " IS NOT NULL)", " IS NULL)"))
	case *ast.IsBool:
		p.write("(CAST(", e.X, " AS BOOLEAN) ", choose(e.Not, "IS DISTINCT FROM ", "IS NOT DISTINCT FROM "), choose(e.Value, "true)", "false)"))
	case *ast.In:
		p.not(e.Not, "(", e.X, " IN (", e.List, "))")
	case *ast.InText:
		p.not(e.Not, "contains(", e.Text, ", ", e.X, ")")
	case *ast.EqualsAny:
		p.write("(", e.X, " = ANY(SELECT unnest(", e.List, ")))")
	case *ast.Like:
		if e.Escape != nil {
			p.not(e.Not, choose(e.IgnoreCase, "ilike_escape(", "like_escape("), e.X, ", ", e.Pattern, ", ", e.Escape, ")")
			break
		}
		p.write("(", e.X, choose(e.Not, " !~~", " ~~"), choose(e.IgnoreCase, "* ", " "), e.Pattern, ")")
	case *ast.Cast:
		p.write(choose(e.Try, "TRY_CAST(", "CAST("), e.X, " AS ", typeText(p.sql, e.Type), ")")
	case *ast.Call:
		p.call(e)
	case *ast.InList:
		// DuckDB names it as the call that it is.
		p.write(choose(e.Not, "(NOT ", ""), "contains(", e.List, ", ", e.X, ")", choose(e.Not, ")", ""))
	}
}

// countsRows reports whether a call is count(*), which DuckDB also reads count()
// as.
func countsRows(e *ast.Call) bool {
	return e.Star || lower(e.Name.Name) == "count" && len(e.Args) == 0
}

// call writes a call. DuckDB has a name of its own for count(*) and count(), and
// writes what an aggregate takes besides its arguments in capitals.
func (p *printer) call(e *ast.Call) {
	if countsRows(e) {
		p.write("count_star()")
	} else {
		p.write(callText(e.Name), "(", choose(e.Distinct, "DISTINCT ", ""), e.Args)
		for i, o := range e.OrderBy {
			p.write(choose(i == 0, " ORDER BY ", ", "), o.Expr, choose(o.Desc, " DESC", ""), choose(o.Asc, " ASC", ""),
				choose(o.Nulls == ast.NullsFirst, " NULLS FIRST", ""), choose(o.Nulls == ast.NullsLast, " NULLS LAST", ""))
		}
		p.write(")")
	}
	if e.Filter != nil {
		p.write(" FILTER (WHERE ", e.Filter, ")")
	}
}

func choose(cond bool, yes, no string) string {
	if cond {
		return yes
	}
	return no
}

func literalText(l *ast.Literal) string {
	switch l.Kind {
	case ast.LiteralNull:
		return "NULL"
	case ast.LiteralString:
		return "'" + strings.ReplaceAll(l.Text, "'", "''") + "'"
	}
	return l.Text
}

// unary writes a number with its sign, because DuckDB reads the two as one
// constant: -(-1) is 1.
func (p *printer) unary(e *ast.Unary) {
	if e.Op == ast.OpNot {
		p.write("(NOT ", e.X, ")")
	} else if n, minus := number(e); n != nil {
		p.write(choose(minus, "-", ""), n.Text)
	} else {
		p.write("(-(", e.X, "))")
	}
}

// number returns the number that e is, with whether its signs make it negative,
// or nil if e is anything else.
func number(e ast.Expr) (n *ast.Literal, minus bool) {
	for {
		switch x := e.(type) {
		case *ast.Literal:
			if x.Kind == ast.LiteralNumber {
				return x, minus
			}
			return nil, false
		case *ast.Unary:
			if x.Op != ast.OpNeg {
				return nil, false
			}
			e, minus = x.X, !minus
		default:
			return nil, false
		}
	}
}

// binary writes an operator without the parentheses around it. DuckDB keeps a
// run of ANDs as one, however it was grouped, and a run of ORs too.
func (p *printer) binary(e *ast.Binary) {
	side := func(x ast.Expr) {
		same, ok := x.(*ast.Binary)
		if ok && same.Op == e.Op && (e.Op == ast.OpAnd || e.Op == ast.OpOr) {
			p.binary(same)
			return
		}
		p.expr(x)
	}
	side(e.Left)
	p.write(" ", binaryText[e.Op], " ")
	side(e.Right)
}

func (p *printer) not(not bool, parts ...any) {
	if not {
		p.write("(NOT ")
	}
	p.write(parts...)
	if not {
		p.write(")")
	}
}

func callText(name ast.Ident) string {
	fn := lower(name.Name)
	if !name.Quoted && (fn == "coalesce" || fn == "ifnull") {
		return "COALESCE"
	}
	return keyword.Quote(fn)
}

// typeText is the type of a cast as DuckDB prints it. It writes the names that
// are keywords in capitals, one for each type, and keeps any other as written.
func typeText(sql string, t ast.TypeName) string {
	text := sql[t.Span.Offset:t.Span.End()]
	if quoted, ok := strings.CutPrefix(text, `"`); ok {
		name, _, _ := strings.Cut(quoted, `"`)
		return name + t.Digits
	}
	switch word := lower(text); {
	case t.Kind == ast.TypeDecimal:
		return "DECIMAL" + t.Digits
	case t.Kind == ast.TypeTime:
		return "TIME"
	case t.Kind == ast.TypeTimestamp && word != "datetime" && word != "timestamp_us":
		return "TIMESTAMP"
	case t.Kind == ast.TypeTimestampTZ && word != "timestamptz":
		return "TIMESTAMP WITH TIME ZONE"
	case t.Kind == ast.TypeDouble && word != "double" && word != "float8":
		return "DOUBLE"
	case word == "int":
		return "INTEGER"
	case strings.HasPrefix(word, "char"): // CHARACTER VARYING too
		return "VARCHAR"
	case word == "varchar", word == "boolean", word == "integer", word == "bigint":
		return strings.ToUpper(word)
	}
	return text
}
