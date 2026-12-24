package bind

import (
	"slices"

	"github.com/akira-toriyama/quern/internal/ast"
)

// Reads returns the names that q may read a column by, over the table that it
// calls table unless it gives it an alias. It is nil if q needs every column:
// for `*` and for the whole row. A query that needs none gives an empty list
// that is not nil.
//
// Nothing is looked up yet, so the list also has names that turn out to be an
// alias or the table. Each name is there at least once, and none that q does not
// have. A part of the tree that this function does not know makes it nil, so
// that a column cannot go missing without a word.
func Reads(q *ast.Query, table string) []string {
	r := reads{names: []string{}, tables: []tableName{{table}}}
	if q.From != nil {
		r.tables, _ = tableNames(q.From, table)
	}
	for _, item := range q.Select {
		r.expr(item.Expr)
	}
	for _, o := range q.OrderBy {
		r.expr(o.Expr)
	}
	for _, x := range []ast.Expr{q.Where, q.Limit, q.Offset} {
		if x != nil {
			r.expr(x)
		}
	}
	if r.all {
		return nil
	}
	return r.names
}

type reads struct {
	tables []tableName
	names  []string
	all    bool
}

// table reports whether path is a name of the table and no more.
func (r *reads) table(path ...ast.Ident) bool {
	return slices.ContainsFunc(r.tables, func(t tableName) bool { return len(t) == len(path) && t.starts(path) })
}

func (r *reads) expr(e ast.Expr) {
	switch e := e.(type) {
	case *ast.Star:
		if e.Table == nil || r.table(*e.Table) {
			r.all = true
			return
		}
		r.names = append(r.names, e.Table.Name)
	case *ast.ColumnRef:
		if r.table(e.Path...) {
			r.all = true
			return
		}
		// The first name is a column, or else it is a table and the second one is.
		for _, name := range e.Path[:min(len(e.Path), 2)] {
			r.names = append(r.names, name.Name)
		}
		for _, table := range r.tables {
			if n := len(table); n > 1 && n < len(e.Path) && table.starts(e.Path) {
				r.names = append(r.names, e.Path[n].Name)
			}
		}
	case *ast.Literal:
	case *ast.Field:
		r.expr(e.X)
	case *ast.Index:
		r.exprs(e.X, e.Index)
	case *ast.Unary:
		r.expr(e.X)
	case *ast.Binary:
		r.exprs(e.Left, e.Right)
	case *ast.IsNull:
		r.expr(e.X)
	case *ast.IsBool:
		r.expr(e.X)
	case *ast.In:
		r.expr(e.X)
		r.exprs(e.List...)
	case *ast.InText:
		r.expr(e.X)
	case *ast.EqualsAny:
		r.exprs(e.X, e.List)
	case *ast.Like:
		r.exprs(e.X, e.Pattern)
		if e.Escape != nil {
			r.expr(e.Escape)
		}
	case *ast.Cast:
		r.expr(e.X)
	case *ast.Call:
		r.exprs(e.Args...)
	default:
		r.all = true
	}
}

func (r *reads) exprs(list ...ast.Expr) {
	for _, e := range list {
		r.expr(e)
	}
}
