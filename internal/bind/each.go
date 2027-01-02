package bind

import (
	"slices"
	"strings"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// This file binds json_each, a table of FROM that has a row for each key of an
// object: `from stdin, json_each(deps)`. It is a listTable as an UNNEST of FROM
// is one (unnest.go), so every rule of such a table is the same for both: the
// names, the joins, the rows that it leaves out and the WHERE over them. What
// differs is what it opens and the columns that it adds. It opens the entries of
// a value, which fn.JSONEach makes, and adds the three columns of
// fn.EachColumns, which `as j(k, v)` renames from the first on.
//
// DuckDB 2.0.1 has five more columns, which say where a value is in the
// document: atom, id, parent, fullkey and path. They are not here, so that `id`
// alone is the id of the input (D-024 in docs/duckdb-differences.md), and a
// query that names one of them after the table stops (documentColumn).

// documentColumns are the columns of json_each in DuckDB that quern does not
// have, with `json`, the document itself, which `*` leaves out there.
var documentColumns = []string{"atom", "id", "parent", "fullkey", "path", "json"}

// each binds the json_each that t is: what it opens, and its columns.
func (b *binder) each(t *listTable) error {
	u := t.from
	var arg plan.Expr
	if err := b.perRow("FROM", func() (err error) {
		b.opening++
		arg, err = b.operand(u.List)
		b.opening--
		return err
	}); err != nil {
		return err
	}
	operand := fn.Operand{Type: arg.Type(), Null: nullConstant(arg), PerRow: !foldable(arg)}
	if c, ok := arg.(*plan.Const); ok {
		operand.Const = &c.Value
	}
	impl, err := fn.JSONEach.Bind([]fn.Operand{operand})
	if err != nil {
		return located(err, u.List.Pos())
	}
	if arg, err = b.convert(arg, impl.Params[0], nil); err != nil {
		return err
	}
	t.list = &plan.Call{Span: u.Call, Func: fn.JSONEach, Impl: impl, Args: []plan.Expr{arg}}
	entry := plan.ElementType(impl.Result)
	t.columns = make([]listColumn, len(entry.Fields))
	for i, f := range entry.Fields {
		t.columns[i] = listColumn{name: f.Name, typ: f.Type}
		if i < len(u.Columns) {
			t.columns[i].name = u.Columns[i].Name
		}
	}
	for i, c := range t.columns {
		if slices.ContainsFunc(t.columns[:i], func(d listColumn) bool { return value.EqualName(c.name, d.name) }) {
			return diag.Errorf(diag.SQLSyntax, "the json_each %s has two columns called %s: give each column a name of its own", written(t.table), written(c.name)).At(u.Span)
		}
	}
	return nil
}

// holdsLists reports whether the call of f is len or length of a column that
// mixes types and holds lists, as a list of names or one name alone (D-013 in
// docs/duckdb-differences.md). Its count is then a json_each of the value:
// `(select count(*) from json_each(needs))` has the number of elements of a
// list, and 1 for a text.
func holdsLists(f *fn.Func, operands []fn.Operand) bool {
	return (f.Name == "len" || f.Name == "length") && len(operands) == 1 &&
		operands[0].Type.Kind == value.KindJSON && operands[0].Type.Elem != nil
}

// entriesText says what a json_each of a value of the type t, a column that mixes
// types, has a row for.
func entriesText(t value.Type) string {
	if len(t.Fields) > 0 {
		return "the elements of a list and the keys of an object, 1 for any other value"
	}
	return "the elements of a list, 1 for any other value"
}

// documentColumn is the error for name after the table of a json_each, if it is
// a column that only DuckDB has there, and nil for any other name.
func (b *binder) documentColumn(name ast.Ident) *diag.Error {
	if !slices.Contains(documentColumns, lower(name.Name)) {
		return nil
	}
	return cannot(name.Span, "say where a value is in the document (the column "+lower(name.Name)+" of json_each)",
		"json_each has the columns "+writtenList(fn.EachColumns[:])+". The key of an entry is key, and a json_each of value opens what is inside it")
}

// writtenList lists names for a message, each as a query writes it: "a, b and c".
func writtenList(names []string) string {
	list := make([]string, len(names))
	for i, name := range names {
		list[i] = written(name)
	}
	if n := len(list); n > 1 {
		return strings.Join(list[:n-1], ", ") + " and " + list[n-1]
	}
	return strings.Join(list, "")
}

// wholeRow binds the table in the place of a value: the row as one STRUCT, with
// a field for each column that the table has, as in to_json(stdin) and `select s
// from stdin as s`. The plan makes it of the columns (fn.Row), so what reads a
// column of a row reads it here too.
func (b *binder) wholeRow(table []ast.Ident) (plan.Expr, error) {
	at := table[0].Span.Cover(table[len(table)-1].Span)
	cols := b.scan.Cols
	for i, c := range cols {
		if slices.ContainsFunc(cols[:i], func(d value.Field) bool { return d.Name == c.Name }) {
			// Only a query in FROM or in WITH has two columns of one name. They
			// keep their names in quern, and DuckDB calls the second one id_1
			// (D-015 in docs/duckdb-differences.md).
			return nil, diag.Errorf(diag.DuplicateColumn, "quern cannot make one object of a row with two columns named %s (%s): an object keeps one value for each name. Give one of them another name in the query that %s reads",
				written(c.Name), textOf(b.sql, at), textOf(b.sql, at)).At(at)
		}
	}
	args := make([]plan.Expr, len(cols))
	for i := range cols {
		args[i] = b.columnAt(i, at)
	}
	return &plan.Call{Span: at, Func: fn.Row, Impl: fn.RowOf(cols, b.derived), Args: args}, nil
}

// isRow reports whether x is the whole row of the table as one value (wholeRow).
func isRow(x plan.Expr) bool {
	call, ok := x.(*plan.Call)
	return ok && call.Func == fn.Row
}

// liftedRow returns x, the whole row of the table, as an expression over a row
// of the plan.Aggregate (lifted): the group that it is. A query that does not
// group by the row has no value of it for a group, as it has none of a column.
func (b *binder) liftedRow(x plan.Expr, at diag.Span) (plan.Expr, error) {
	g := b.agg
	name := textOf(b.sql, at)
	found := -1
	if !g.all || !g.mixes {
		found = b.placeOf(x)
	}
	switch {
	case found >= 0:
	case g.all && g.having:
		found = g.add(nil, x, name)
	default:
		return g.strayed(x, b.ungrouped(&plan.Column{Name: name}, at))
	}
	return g.ref(found, at, name), nil
}
