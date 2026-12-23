// Package bind resolves the names and types of a parsed query against the
// columns of the input and returns the plan to run. It is where a column that
// does not exist, a table that is not the input and a comparison between
// types that do not agree are refused, each with the span of the SQL at fault.
//
// It works from the column list alone and never reads a row, so what it
// accepts depends on the shape of the input and not on its contents.
//
// # Names
//
// A name means the key with the same spelling, or else the only key that
// differs from it in nothing but case (find). That goes for the columns, for the
// fields under them and for the names after EXCLUDE. Where several things can
// have a name, the order is that of DuckDB 2.0.1:
//
//   - `a.b` is the column b of the table a, or else the field b of the column a.
//   - In the select list, a column goes before the alias of an earlier item.
//   - In ORDER BY, `x` and `alias.x` go to the columns of the result first
//     (output). Inside a larger expression they mean what they mean in the select
//     list.
//
// # What it does not bind
//
// A part of the syntax tree it cannot bind yet is refused with
// unsupported-syntax. This build binds a select list of columns, of places in
// them (`facet.tags[1]`) and of `*`, with ORDER BY, LIMIT and OFFSET.
package bind

import (
	"strings"
	"time"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// Source is the one table a query can read.
type Source struct {
	// Name is what the query calls the table: stdin.
	Name string
	// Columns are the columns that the query can read: at least every one that
	// Reads names.
	Columns []value.Field
	// Names are the names of all columns of the input, also of those that are not
	// in Columns. They are what a misspelled name is compared with.
	Names []string
	// Open reports that the column list is unknown rather than empty (the
	// input had no rows and no schema). Every column name then binds, to a
	// column of the NULL type, and Bind warns that it checked none.
	Open bool
	// Zone is the time zone of the query, as value.Table has it: a literal
	// without an offset that meets a TIMESTAMPTZ is read in it.
	Zone *time.Location
}

// Bind returns the plan for q over src. Function calls are resolved against
// the table in the third argument; this build binds no call, so it is unused.
// The error is a *diag.Error.
func Bind(q *ast.Query, src Source, _ *fn.Table) (*plan.Query, []diag.Warning, error) {
	if err := checkShape(q, src); err != nil {
		return nil, nil, err
	}
	b := &binder{sql: q.Text, src: src, table: src.Name, from: src.Name, scan: &plan.Scan{Table: src.Name, Cols: src.Columns}}
	if alias := q.From.Alias; alias != nil {
		b.table, b.from = alias.Name, textOf(q.Text, alias.Span)
	} else if place := q.From.Place; len(place) > 0 {
		b.from = textOf(q.Text, q.From.Name.Span.Cover(place[len(place)-1].Span))
	}
	var items []plan.Item
	for i, item := range q.Select {
		b.later = q.Select[i:]
		bound, err := b.selectItem(item)
		if err != nil {
			return nil, nil, err
		}
		items = append(items, bound...)
	}
	b.later = nil
	if len(items) == 0 && !src.Open {
		return nil, nil, diag.Errorf(diag.SQLSyntax, "the result has no columns: EXCLUDE leaves out every one").At(q.Select[0].Span)
	}
	rows, err := b.sorted(q, items)
	if err != nil {
		return nil, nil, err
	}
	if rows, err = b.limited(q, rows); err != nil {
		return nil, nil, err
	}
	var warnings []diag.Warning
	if src.Open {
		warnings = append(warnings, diag.Warning{
			Kind:    diag.ColumnsUnchecked,
			Message: "the input has no rows, so its columns are unknown and the column names in the query were not checked",
		})
	}
	return &plan.Query{SQL: q.Text, Root: &plan.Project{Input: rows, Items: items}}, warnings, nil
}

// checkShape refuses a table that is not the input, and the clauses this build
// does not bind.
func checkShape(q *ast.Query, src Source) error {
	if q.From == nil {
		// FROM goes after the select list, not at the end: the query may go on
		// with WHERE or end with a semicolon.
		at := q.Select[len(q.Select)-1].Span.End()
		return diag.Errorf(diag.UnsupportedSyntax, "the query has no FROM: the input is the table %s", src.Name).
			At(q.Span).
			WithHint(q.Text[:at] + " from " + src.Name + q.Text[at:])
	}
	if table := q.From.Name; !value.EqualName(table.Name, src.Name) {
		if place := q.From.Place; len(place) > 0 && value.EqualName(place[len(place)-1].Name, src.Name) {
			// `main.stdin` is how DuckDB names the table with its schema.
			return schemaInFront(q.Text, table.Span, place[len(place)-1])
		}
		return diag.Errorf(diag.TableNotFound, "table %q not found: the input is the table %s", table.Name, src.Name).
			At(table.Span).
			WithCandidates(src.Name).
			WithHint(rewrite(q.Text, table.Span, src.Name))
	}
	if q.Where != nil {
		return diag.Unsupported(q.Where.Pos(), "WHERE")
	}
	return nil
}

// schemaInFront is the error for a table with the schema of DuckDB in front of
// it. The names begin at first.
func schemaInFront(sql string, first diag.Span, table ast.Ident) error {
	return diag.Unsupported(first.Cover(table.Span), "a schema in front of the table").
		WithHint(sql[:first.Offset] + sql[table.Span.Offset:])
}

// PlaceNotFound is the error for a place in FROM that the input does not have,
// such as `stdin.taks`. depth is the index in q.From.Place of the first name
// that is no key, and keys are the keys that the input has there.
func PlaceNotFound(q *ast.Query, depth int, keys []string) error {
	name := q.From.Place[depth]
	above := q.From.Name.Span
	if depth > 0 {
		above = above.Cover(q.From.Place[depth-1].Span)
	}
	parent := textOf(q.Text, above)
	switch _, several := find(keys, name.Name); {
	case len(several) > 0:
		return ambiguous(name, "keys of "+parent, several)
	case len(keys) == 0:
		return diag.Errorf(diag.ColumnNotFound, "%s is no object in any row, so it has no key %q", parent, name.Name).At(name.Span)
	}
	return diag.Errorf(diag.ColumnNotFound, "%s has no key %q", parent, name.Name).
		At(name.Span).
		WithCandidates(similar(keys, lower(name.Name))...)
}

type binder struct {
	sql string
	src Source
	// table is what the query calls the table. Its own name no longer counts if
	// it has an alias, as in DuckDB.
	table string
	// from is the table for a message: its alias, or what FROM says.
	from string
	// scan is the leaf of the plan. Over an Open source it gains a column for
	// each name the query mentions.
	scan *plan.Scan
	// outputs are the columns of the result so far that a name can mean, in the
	// order of the select list.
	outputs []output
	// later is the item being bound and the ones after it.
	later []ast.SelectItem
}

// output is a column of the result: one with an alias, or a column of the input
// under its own name. DuckDB finds no other by its name: after `select s.k`,
// `order by k` is an error.
type output struct {
	name    string
	isAlias bool
	expr    plan.Expr
}

func (b *binder) selectItem(item ast.SelectItem) ([]plan.Item, error) {
	if star, ok := item.Expr.(*ast.Star); ok {
		return b.star(item, star)
	}
	x, err := b.expr(item.Expr)
	if err != nil {
		return nil, err
	}
	name := label(b.sql, item.Expr)
	if item.Alias != nil {
		name = item.Alias.Name
		b.outputs = append(b.outputs, output{name: name, isAlias: true, expr: x})
	} else if col, ok := x.(*plan.Column); ok && col.Span == item.Expr.Pos() {
		// Behind an alias, the column has the span of the place where the alias
		// was given, and the name is the alias as written.
		// As in DuckDB, a column written in another case has its own name as an alias.
		b.outputs = append(b.outputs, output{name: col.Name, isAlias: name != col.Name, expr: x})
		name = col.Name
	}
	return []plan.Item{{Span: item.Span, Name: name, Expr: x}}, nil
}

// expr binds an expression over the columns of the input.
func (b *binder) expr(e ast.Expr) (plan.Expr, error) {
	switch e := e.(type) {
	case *ast.ColumnRef:
		return b.ref(e)
	case *ast.Field:
		x, err := b.expr(e.X)
		if err != nil {
			return nil, err
		}
		return b.field(x, e.Name, e.Span)
	case *ast.Index:
		x, err := b.expr(e.X)
		if err != nil {
			return nil, err
		}
		return b.element(x, e)
	}
	return nil, diag.Unsupported(e.Pos(), "an expression other than a column or a place in one")
}

// textOf is the part of the query at span.
func textOf(sql string, span diag.Span) string { return sql[span.Offset:span.End()] }

// rewrite is the query with text in place of the part at span.
func rewrite(sql string, span diag.Span, text string) string {
	return sql[:span.Offset] + text + sql[span.End():]
}

func fieldNames(fields []value.Field) []string {
	names := make([]string, len(fields))
	for i, f := range fields {
		names[i] = f.Name
	}
	return names
}

// quoted lists names for a message.
func quoted(names []string) string { return `"` + strings.Join(names, `", "`) + `"` }
