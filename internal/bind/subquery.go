package bind

import (
	"errors"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// This file binds a query inside an expression whose FROM opens lists of the row
// around it and reads no table (ast.Subquery): `exists (select 1 from
// unnest(tags) as t where t = 'a')`, or `(select t.v from unnest(items) as t
// where t.k = 'x')` in the place of a value.
//
// # Names
//
// A name in the inner query means what it means there: a column of one of its
// UNNESTs, or an alias of its select list. Only a name that the inner query does
// not have goes to the query around it, where it means what it would mean in
// the place of the whole Subquery, as in DuckDB 2.0.1. The inner query reads it
// as a column of the one row at the leaf of its plan (plan.Subquery.Outer). A
// name that neither query has is the error of the outer one, which lists its
// columns.
//
// An aggregate whose arguments read columns of the outer query alone, as
// max(id) in `(select max(id) from unnest(tags) as t)`, is one of the outer query
// in DuckDB. That query then groups its rows, and DuckDB stops where it does not
// group by what the rest of it reads, which is everywhere a Subquery may stand
// here: the query refuses it before it runs.
//
// # Where it can stand
//
// It stands where an expression reads one row of the tables of FROM: in WHERE,
// and in the select list and ORDER BY of a query that does not group. DuckDB
// computes it for every row that reaches the operator it stands in, before that
// operator reads it (exec), so a select list that holds one is computed below the
// LIMIT, as with an ORDER BY. Anywhere else it is unsupported-syntax.

// errOuter is what an inner query returns for a name that it does not have,
// which the query around it is then asked for.
var errOuter = errors.New("bind: the name is not one of the query inside")

// subquery binds a query inside an expression.
func (b *binder) subquery(e *ast.Subquery) (plan.Expr, error) {
	if err := b.insideLambda(e.Span, "a query"); err != nil {
		return nil, err
	}
	if err := b.subqueryAllowed(e); err != nil {
		return nil, err
	}
	q := e.Query
	inner := &binder{
		query: q, sql: b.sql, funcs: b.funcs, outer: b, outerCols: map[*plan.Column]bool{},
		src:  Source{Zone: b.src.Zone, Folded: b.src.Folded},
		scan: &plan.Scan{},
	}
	root, err := inner.bind(q)
	if err != nil {
		return nil, err
	}
	list, _ := selectList(root)
	if list == nil {
		return nil, diag.Errorf(diag.Internal, "the query inside the expression has no select list").At(e.Span)
	}
	// No query around it asks anything of its rows, but the sides of its own
	// WHERE and HAVING that read no column do (wanted.go).
	(&level{root: root}).want(asked{}, asked{}, nil)
	out := &plan.Subquery{Span: e.Span, Exists: e.Exists, Outer: inner.params, Root: root, Typ: value.BooleanType}
	if e.Exists {
		// DuckDB does not compute what EXISTS does not read: the select list, and
		// the aggregates that only the list reads (unread.go).
		for i, item := range list.Items {
			list.Items[i].Expr = null(item.Expr.Pos(), item.Expr.Type())
		}
		unusedCalls(list, nil, nil, nil)
		return out, nil
	}
	if n := len(list.Items); n != 1 {
		return nil, diag.Errorf(diag.SQLSyntax, "a query in the place of a value gives one column, and this one selects %d: select one of them, or write one query for each", n).At(q.Select[0].Span.Cover(q.Select[len(q.Select)-1].Span))
	}
	out.Typ, out.Column = list.Items[0].Expr.Type(), textOf(b.sql, q.Select[0].Expr.Pos())
	return out, nil
}

// subqueryAllowed is the error for a Subquery where this package does not bind
// one, or nil.
func (b *binder) subqueryAllowed(e *ast.Subquery) error {
	what := "run a query inside an expression"
	if e.Exists {
		what += " (EXISTS)"
	}
	switch {
	case b.opening > 0:
		return cannot(e.Span, what+" in the list of an unnest", "open the lists in FROM one after another, as in from "+b.tableText()+", unnest(lists) as o(list), unnest(list) as t(x), and test the elements in WHERE")
	case b.within == "aggregate" || b.within == "FILTER":
		aggregate := "sum(x)"
		if e.Exists {
			aggregate = "count(*) filter (where x)"
		}
		return cannot(e.Span, what+" in an aggregate", "compute it as a column of a query in FROM, and aggregate that column, as in select "+aggregate+" from (select "+textOf(b.sql, e.Span)+" as x from "+b.tableText()+")")
	case b.agg != nil && b.within != "WHERE":
		return cannot(e.Span, what+" outside the WHERE of a query that groups", "compute it as a column of a query in FROM, and group the rows of that query")
	case b.within != "WHERE" && (len(b.besideCalls) > 0 || b.later != nil && hasUnnestItem(b.later)):
		return cannot(e.Span, what+" beside an unnest of the select list", "open the list in FROM, as in from "+b.tableText()+", unnest(tags) as t(tag)")
	}
	return nil
}

// hasUnnestItem reports whether an item holds a call of unnest.
func hasUnnestItem(items []ast.SelectItem) bool {
	for _, item := range items {
		if hasUnnest(item.Expr) {
			return true
		}
	}
	return false
}

// outerRef binds ref, which the inner query b does not have, in the query
// around it, and returns the column of the leaf of b that has its value there.
func (b *binder) outerRef(ref *ast.ColumnRef) (plan.Expr, error) {
	x, err := b.outer.operand(ref)
	if err != nil {
		return nil, err
	}
	x = settled(x)
	b.params = append(b.params, x)
	b.scan.Cols = append(b.scan.Cols, value.Field{Type: x.Type()})
	b.outerRefs++
	col := &plan.Column{Span: ref.Span, Index: len(b.params) - 1, Name: label(b.sql, ref), Typ: x.Type()}
	b.outerCols[col] = true
	return col, nil
}

// readsOuterAlone is the error for an aggregate of an inner query whose
// arguments read columns of the outer query and none of its own, or nil. own and
// outer are what b.ownRefs and b.outerRefs were before its arguments were bound.
func (b *binder) readsOuterAlone(e *ast.Call, own, outer int) error {
	if b.outer == nil || b.outerRefs == outer || b.ownRefs != own {
		return nil
	}
	return diag.Errorf(diag.SQLSyntax, "%s reads only columns of the query around this one, which makes it an aggregate of that query, and that query does not group its rows: aggregate a column of the UNNEST, as in count(t), or compute %s in a query in FROM",
		textOf(b.sql, e.Span), textOf(b.sql, e.Span)).At(e.Span)
}

// hasSubquery reports whether a Subquery is among e and its operands. It does
// not look into the plan of one.
func hasSubquery(e plan.Expr) bool {
	found := false
	var see func(x plan.Expr) plan.Expr
	see = func(x plan.Expr) plan.Expr {
		if _, ok := x.(*plan.Subquery); ok {
			found = true
		}
		if !found {
			rebuilt(x, see)
		}
		return x
	}
	see(e)
	return found
}

// subqueries returns the Subqueries among e and its operands, in their order.
// It does not look into the operands of one (plan.Subquery.Outer), which the
// Subquery computes itself.
func subqueries(e plan.Expr) []plan.Expr {
	var found []plan.Expr
	var see func(x plan.Expr) plan.Expr
	see = func(x plan.Expr) plan.Expr {
		if _, ok := x.(*plan.Subquery); ok {
			found = append(found, x)
			return x
		}
		rebuilt(x, see)
		return x
	}
	see(e)
	return found
}
