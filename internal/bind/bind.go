// Package bind resolves the names and types of a parsed query against the
// columns of the input and returns the plan to run. It is where a column that
// does not exist, a table that is not the input and a comparison between
// types that do not agree are refused, each with the span of the SQL at fault.
//
// It works from the column list alone and never reads a row, so what it
// accepts depends on the shape of the input and not on its contents.
//
// A part of the syntax tree it cannot bind yet is refused with
// unsupported-syntax. This build binds a select list of plain column names or
// `*` over the input table, and nothing else.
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
	Name    string
	Columns []value.Field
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
	b := &binder{src: src, scan: &plan.Scan{Table: src.Name, Cols: src.Columns}}
	var items []plan.Item
	for _, item := range q.Select {
		bound, err := b.selectItem(item)
		if err != nil {
			return nil, nil, err
		}
		items = append(items, bound...)
	}
	var warnings []diag.Warning
	if src.Open {
		warnings = append(warnings, diag.Warning{
			Kind:    diag.ColumnsUnchecked,
			Message: "the input has no rows, so its columns are unknown and the column names in the query were not checked",
		})
	}
	return &plan.Query{SQL: q.Text, Root: &plan.Project{Input: b.scan, Items: items}}, warnings, nil
}

// checkShape refuses the table and the clauses this build does not bind.
func checkShape(q *ast.Query, src Source) error {
	if q.From == nil {
		// FROM goes after the select list, not at the end: the query may go on
		// with WHERE or end with a semicolon.
		at := q.Select[len(q.Select)-1].Span.End()
		return diag.Errorf(diag.UnsupportedSyntax, "the query has no FROM: the input is the table %s", src.Name).
			At(q.Span).
			WithHint(q.Text[:at] + " from " + src.Name + q.Text[at:])
	}
	if err := checkPlace(q, src); err != nil {
		return err
	}
	if table := q.From.Name; !strings.EqualFold(table.Name, src.Name) {
		return diag.Errorf(diag.TableNotFound, "table %q not found: the input is the table %s", table.Name, src.Name).
			At(table.Span).
			WithCandidates(src.Name).
			WithHint(q.Text[:table.Span.Offset] + src.Name + q.Text[table.Span.End():])
	}
	switch {
	case q.From.Alias != nil:
		return diag.Unsupported(q.From.Alias.Span, "a table alias")
	case q.Where != nil:
		return diag.Unsupported(q.Where.Pos(), "WHERE")
	case len(q.OrderBy) > 0:
		return diag.Unsupported(q.OrderBy[0].Span, "ORDER BY")
	case q.Limit != nil:
		return diag.Unsupported(q.Limit.Pos(), "LIMIT")
	case q.Offset != nil:
		return diag.Unsupported(q.Offset.Pos(), "OFFSET")
	}
	return nil
}

// checkPlace refuses a dotted name in FROM. `stdin.tasks` is a place in the
// input, and `main.stdin` is how DuckDB names the table with its schema.
func checkPlace(q *ast.Query, src Source) error {
	place := q.From.Place
	if place == nil {
		return nil
	}
	last := place[len(place)-1]
	at := q.From.Name.Span.Cover(last.Span)
	switch {
	case strings.EqualFold(q.From.Name.Name, src.Name):
		return diag.Unsupported(at, "a place in the input ("+q.Text[at.Offset:at.End()]+")")
	case strings.EqualFold(last.Name, src.Name):
		return diag.Unsupported(at, "a schema in front of the table").
			WithHint(q.Text[:at.Offset] + src.Name + q.Text[at.End():])
	}
	return nil
}

type binder struct {
	src Source
	// scan is the leaf of the plan. Over an Open source it gains a column for
	// each name the query mentions.
	scan *plan.Scan
}

func (b *binder) selectItem(item ast.SelectItem) ([]plan.Item, error) {
	if item.Alias != nil {
		return nil, diag.Unsupported(item.Alias.Span, "a column alias")
	}
	switch e := item.Expr.(type) {
	case *ast.Star:
		if e.Table != nil {
			return nil, diag.Unsupported(e.Span, "a * with a table name")
		}
		if e.Exclude != nil {
			return nil, diag.Unsupported(e.Span, "* EXCLUDE")
		}
		items := make([]plan.Item, len(b.scan.Cols))
		for i, col := range b.scan.Cols {
			items[i] = plan.Item{Span: item.Span, Name: col.Name, Expr: &plan.Column{Span: e.Span, Index: i, Name: col.Name, Typ: col.Type}}
		}
		return items, nil
	case *ast.ColumnRef:
		if len(e.Path) != 1 {
			return nil, diag.Unsupported(e.Span, "a name with a dot")
		}
		col, err := b.column(e.Path[0])
		if err != nil {
			return nil, err
		}
		return []plan.Item{{Span: item.Span, Name: col.Name, Expr: col}}, nil
	default:
		return nil, diag.Unsupported(item.Expr.Pos(), "an expression other than a column name")
	}
}

// column finds the column called name. The name as written wins; failing
// that, the first column that matches without regard to case.
func (b *binder) column(name ast.Ident) (*plan.Column, error) {
	found := -1
	for i, col := range b.scan.Cols {
		if col.Name == name.Name {
			found = i
			break
		}
		if found < 0 && strings.EqualFold(col.Name, name.Name) {
			found = i
		}
	}
	if found < 0 {
		if !b.src.Open {
			return nil, diag.Errorf(diag.ColumnNotFound, "column %q not found in %s", name.Name, b.src.Name).At(name.Span)
		}
		// Nothing says which columns an input without rows has, so the name
		// is taken on trust. No row will ever be read through it.
		found = len(b.scan.Cols)
		b.scan.Cols = append(b.scan.Cols[:found:found], value.Field{Name: name.Name, Type: value.NullType})
	}
	col := b.scan.Cols[found]
	return &plan.Column{Span: name.Span, Index: found, Name: col.Name, Typ: col.Type}, nil
}
