package bind

import (
	"slices"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/value"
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
//
// Of a query whose table is another query, these are the names of the one that
// reads the input (Base): no other one reads a column of it.
func Reads(q *ast.Query, table string) []string {
	r := newReads(Base(q), table)
	if r.all {
		return nil
	}
	return r.names
}

// Unread returns the names of the columns that every `*` of q leaves out with
// EXCLUDE and that q has nowhere else, as they are written there. The values of
// a column with one of these spellings are not needed. Like Reads, it looks
// nothing up, and in doubt it leaves a name out.
func Unread(q *ast.Query, table string) []string {
	r := newReads(Base(q), table)
	if len(r.excluded) == 0 {
		return nil
	}
	var unread []string
	for _, name := range r.excluded[0] {
		is := func(other string) bool { return value.EqualName(other, name) }
		everywhere := !slices.ContainsFunc(r.excluded[1:], func(names []string) bool { return !slices.Contains(names, name) })
		if everywhere && !r.row && !slices.ContainsFunc(r.names, is) {
			unread = append(unread, name)
		}
	}
	return unread
}

type reads struct {
	tables []tableName
	names  []string
	// all says that q needs every column but those of excluded, which has the
	// names in the EXCLUDE of each `*` of the table. row says that it needs every
	// column for another reason.
	all, row bool
	excluded [][]string
	// refs are the columns with all of their names.
	refs []*ast.ColumnRef
}

func newReads(q *ast.Query, table string) *reads {
	r := &reads{names: []string{}, tables: []tableName{{table}}}
	if q.From != nil {
		r.tables, _ = tableNames(q.From, table)
	}
	for _, u := range q.Unnests {
		r.expr(u.List)
	}
	for _, item := range q.Select {
		r.expr(item.Expr)
	}
	for _, o := range q.OrderBy {
		if _, all := o.Expr.(*ast.Star); !all { // ORDER BY ALL reads the select list
			r.expr(o.Expr)
		}
	}
	r.exprs(q.GroupBy...)
	for _, x := range []ast.Expr{q.Where, q.Having, q.Limit, q.Offset} {
		if x != nil {
			r.expr(x)
		}
	}
	return r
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
			r.excluded = append(r.excluded, r.columns(e.Exclude))
			return
		}
		r.names = append(r.names, e.Table.Name)
	case *ast.ColumnRef:
		if r.table(e.Path...) {
			r.all, r.row = true, true
			return
		}
		r.refs = append(r.refs, e)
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
	case *ast.Slice:
		r.expr(e.X)
		for _, bound := range []ast.Expr{e.Begin, e.End} {
			if bound != nil {
				r.expr(bound)
			}
		}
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
	case *ast.InList:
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
		for _, o := range e.OrderBy {
			r.expr(o.Expr)
		}
		if e.Filter != nil {
			r.expr(e.Filter)
		}
	case *ast.Subquery:
		r.inside(e.Query)
	case *ast.Lambda:
		// A parameter is read as a column of its name would be: in some parts of
		// a query it is that column (lambda.go).
		r.expr(e.Body)
	case *ast.Comprehension:
		// So is a name after FOR.
		r.exprs(e.Result, e.List)
		if e.If != nil {
			r.expr(e.If)
		}
	default:
		r.all, r.row = true, true
	}
}

// inside adds the names of a query inside an expression (ast.Subquery): any of
// them can be a column of the query around it. Its `*` are its own columns.
func (r *reads) inside(q *ast.Query) {
	for _, u := range q.Unnests {
		r.expr(u.List)
	}
	for _, item := range q.Select {
		if _, ok := item.Expr.(*ast.Star); !ok {
			r.expr(item.Expr)
		}
	}
	for _, o := range q.OrderBy {
		if _, all := o.Expr.(*ast.Star); !all {
			r.expr(o.Expr)
		}
	}
	r.exprs(q.GroupBy...)
	for _, x := range []ast.Expr{q.Where, q.Having, q.Limit, q.Offset} {
		if x != nil {
			r.expr(x)
		}
	}
}

// columns returns the columns that an EXCLUDE names, alone or after the table.
func (r *reads) columns(refs []*ast.ColumnRef) []string {
	var names []string
	for _, ref := range refs {
		last := len(ref.Path) - 1
		if last == 0 || r.table(ref.Path[:last]...) {
			names = append(names, ref.Path[last].Name)
		}
	}
	return names
}

func (r *reads) exprs(list ...ast.Expr) {
	for _, e := range list {
		r.expr(e)
	}
}
