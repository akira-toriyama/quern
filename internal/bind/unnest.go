package bind

import (
	"slices"
	"strconv"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/keyword"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// This file binds unnest, which makes rows out of the elements of a list, in its
// two places: as a table of FROM (`stdin, unnest(tags) as t(tag)`), and as a call
// in the select list (`select id, unnest(tags)`). Both add columns to a row,
// after those of the input: first one for each UNNEST of FROM, and then one for
// each call in the select list (plan.Unnest).
//
// # Names
//
// An UNNEST of FROM is a table with one column, as in DuckDB 2.0.1:
//
//   - `unnest(tags) as t(tag)` is the table t with the column tag.
//   - `unnest(tags) as tag` is the table tag with the column tag, so that `tag` is
//     an element and not a row. The column also keeps the name unnest, which `*`
//     leaves out (ApplyPostgresSetofAliasCompatibility in
//     src/planner/binder/tableref/bind_table_function.cpp).
//   - `unnest(tags)` is the table unnest with the column unnest.
//
// DuckDB compares these names without regard to case. A name alone that is a
// column of two tables is an error there, and here.
//
// # What stops
//
// What DuckDB runs and this file does not bind is unsupported-syntax: a call of
// unnest in a query that groups by something else than the call, in ORDER BY, or
// of an object, and two tables of one name. What DuckDB refuses too is sql-syntax or type-mismatch.

// unnestName is the name that DuckDB gives the table and the column of an UNNEST
// that the query gives none.
const unnestName = "unnest"

// listTable is an UNNEST of FROM, or a json_each of FROM (each.go).
type listTable struct {
	from *ast.Unnest
	// table is the name of the table, and columns are its columns: one for an
	// UNNEST, and those of fn.EachColumns for a json_each.
	table   string
	columns []listColumn
	// ord is the place of the first column among those that the query adds to a
	// row of the input, from 0.
	ord int
	// list is what it opens, over a row of the tables in front of it: a list, or
	// the entries of a json_each.
	list plan.Expr
}

// listColumn is a column of a listTable.
type listColumn struct {
	// name is the name of the column, and other is one more name of it, or "".
	name, other string
	typ         value.Type
}

// has reports whether name is a name of a column of t, and returns the one that
// the result then has, and the place of the column among those of t.
func (t *listTable) has(name string) (as string, at int, ok bool) {
	for i, c := range t.columns {
		switch {
		case value.EqualName(c.name, name):
			return c.name, i, true
		case c.other != "" && value.EqualName(c.other, name):
			return c.other, i, true
		}
	}
	return "", 0, false
}

// names returns the names of the columns of t.
func (t *listTable) names() []string {
	names := make([]string, len(t.columns))
	for i, c := range t.columns {
		names[i] = c.name
	}
	return names
}

// what names the kind of table that t is, for a message.
func (t *listTable) what() string {
	if t.from.Each {
		return "json_each"
	}
	return "UNNEST"
}

// listWidth returns how many columns the tables of FROM after the first one add
// to a row.
func (b *binder) listWidth() int {
	n := 0
	for _, t := range b.lists {
		n += len(t.columns)
	}
	return n
}

// added is a column that an unnest adds to a row, where the plan reads it.
type added struct {
	col *plan.Column
	ord int
}

// unnests binds the UNNESTs of FROM, in their order. Each reads the columns of
// the tables in front of it.
func (b *binder) unnests(q *ast.Query) error {
	for _, u := range q.Unnests {
		t := &listTable{from: u, table: unnestName, ord: b.listWidth()}
		column := listColumn{name: unnestName}
		if u.Each {
			t.table = fn.JSONEach.Name
		}
		if u.Alias != nil {
			t.table, column = u.Alias.Name, listColumn{name: u.Alias.Name, other: unnestName}
		}
		if len(u.Columns) > 0 {
			column = listColumn{name: u.Columns[0].Name}
		}
		at := u.Call
		if u.Alias != nil {
			at = u.Alias.Span
		}
		if b.isTable(ast.Ident{Name: t.table}) || b.listTable(t.table) != nil {
			// DuckDB runs it as long as no name in the query can mean both.
			return cannot(at, "read two tables of one name ("+t.table+")", "give each "+t.what()+" an alias of its own, as in "+choose(u.Each, "json_each(deps) as d", "unnest(tags) as t(tag)"))
		}
		if u.Each {
			if err := b.each(t); err != nil {
				return err
			}
			b.lists = append(b.lists, t)
			continue
		}
		if err := b.perRow("FROM", func() (err error) {
			b.opening++
			t.list, err = b.expr(u.List)
			b.opening--
			return err
		}); err != nil {
			return err
		}
		if err := b.opens(t.list, u.List, true); err != nil {
			return err
		}
		column.typ = plan.ElementType(t.list.Type())
		t.columns = []listColumn{column}
		b.lists = append(b.lists, t)
	}
	return nil
}

// opens is the error for an unnest of x, which the query has as arg, if x has no
// elements to make rows of. inFrom says that the unnest is a table of FROM.
//
// A column that is null in every row is no error: it gives no rows, as a list
// without elements. DuckDB does the same in the select list, and stops in FROM
// (D-010 in docs/duckdb-differences.md).
func (b *binder) opens(x plan.Expr, arg ast.Expr, inFrom bool) error {
	t, text, at := x.Type(), textOf(b.sql, arg.Pos()), arg.Pos()
	switch t.Kind {
	case value.KindList, value.KindNull:
		return nil
	case value.KindJSON:
		// DuckDB reads such a column as JSON, and refuses it in both places.
		return diag.Errorf(diag.TypeMismatch, "unnest makes rows of the elements of a list, and %s is a list in some rows and another value in others: jq opens such a value", text).At(at)
	case value.KindStruct:
		// An object without a key in any row stops as any other object does, with
		// nothing that .* could list (D-009).
		switch {
		case inFrom && t.NoKeys():
			return diag.Errorf(diag.TypeMismatch, "unnest in FROM makes rows of the elements of a list, and %s is an object: %s", text, noKeys(text)).At(at)
		case inFrom:
			return diag.Errorf(diag.TypeMismatch, "unnest in FROM makes rows of the elements of a list, and %s is an object: %s.* in the select list is a column for each of its keys", text, text).At(at)
		case t.NoKeys():
			return cannot(at, "spread the keys of an object over columns with unnest", noKeys(text))
		}
		return cannot(at, "spread the keys of an object over columns with unnest", "write "+text+".* for a column of each key")
	case value.KindVarchar:
		return diag.Errorf(diag.TypeMismatch, "unnest makes rows of the elements of a list, and %s is a text: string_split(%s, ',') makes a list of a text", text, text).At(at)
	}
	return diag.Errorf(diag.TypeMismatch, "unnest makes rows of the elements of a list, and %s is %s", text, a(t)).At(at)
}

// fromRows returns the rows that the tables of FROM give: those of the input, and
// over them the UNNESTs in their order.
func (b *binder) fromRows() plan.Node {
	var rows plan.Node = b.scan
	for _, t := range b.lists {
		rows = &plan.Unnest{
			Input: rows, Lists: []plan.Expr{t.list}, Names: t.names(), Outer: t.from.Left, FromTable: true, Entries: t.from.Each,
			Calls: []diag.Span{t.from.Call}, Keep: "left join " + textOf(b.sql, t.from.Span) + " on true",
		}
	}
	return rows
}

// besideRows returns rows with the calls of unnest in the select list, which
// stand side by side, or rows itself if there is none.
func (b *binder) besideRows(rows plan.Node) plan.Node {
	if len(b.beside) == 0 {
		return rows
	}
	node := &plan.Unnest{Input: rows, Lists: b.beside}
	for _, e := range b.besideCalls {
		node.Names = append(node.Names, label(b.sql, e))
		node.Calls = append(node.Calls, e.Span)
	}
	if len(b.besideCalls) == 1 {
		node.Keep, node.KeepAs = b.keepTable(b.besideCalls[0])
	}
	return node
}

// keepTable returns the UNNEST of FROM that keeps the rows that the call of
// unnest in the select list leaves out, and the name of its column, which the
// select list then reads in the place of the call. The column has the alias of the
// call where the select list gives it one and no table of FROM has the name.
func (b *binder) keepTable(call *ast.Call) (table, column string) {
	taken := func(name string) bool {
		at, _ := find(fieldNames(b.scan.Cols), name)
		named, _ := find(b.src.Names, name)
		return at >= 0 || named >= 0 || len(b.listColumns(name)) > 0 || b.listTable(name) != nil || b.isTable(ast.Ident{Name: name})
	}
	column = ""
	for _, item := range b.query.Select {
		if item.Expr == ast.Expr(call) && item.Alias != nil && keyword.Quote(item.Alias.Name) == item.Alias.Name && !taken(item.Alias.Name) {
			column = item.Alias.Name
		}
	}
	for i := 0; column == ""; i++ {
		if name := "x" + itoaIf(i); !taken(name) {
			column = name
		}
	}
	name := "u"
	for i := 0; taken(name) || value.EqualName(name, column); i++ {
		name = "u" + itoaIf(i+1)
	}
	return "left join " + textOf(b.sql, call.Span) + " as " + name + "(" + column + ") on true", column
}

// itoaIf is the number i, or "" for 0.
func itoaIf(i int) string {
	if i == 0 {
		return ""
	}
	return strconv.Itoa(i)
}

// listTable returns the UNNEST of FROM whose table is called name, or nil.
func (b *binder) listTable(name string) *listTable {
	for _, t := range b.lists {
		if value.EqualName(t.table, name) {
			return t
		}
	}
	return nil
}

// listColumns returns the UNNESTs of FROM whose column is called name.
func (b *binder) listColumns(name string) []*listTable {
	var out []*listTable
	for _, t := range b.lists {
		if _, _, ok := t.has(name); ok {
			out = append(out, t)
		}
	}
	return out
}

// listRef returns the column of the UNNEST t, which the query has as name, with
// its table at start or alone.
func (b *binder) listRef(t *listTable, name ast.Ident, start diag.Span) *plan.Column {
	as, at, _ := t.has(name.Name)
	return b.addedColumn(t.ord+at, start.Cover(name.Span), as, t.columns[at].typ)
}

// addedColumn returns a column that reads what an unnest adds to a row of the
// input, at the place ord after the columns of the scan.
//
// Over an open source the scan gains columns while the query is bound, and so
// does the scan of a query inside an expression (subquery.go), so the column
// gets its index when all of it is bound (place). Until then it is a
// number below 0 that no other column has, which is enough to tell two of them
// apart.
func (b *binder) addedColumn(ord int, span diag.Span, name string, t value.Type) *plan.Column {
	col := &plan.Column{Span: span, Index: len(b.scan.Cols) + ord, Name: name, Typ: t}
	if b.src.Open || b.outer != nil {
		col.Index = -1 - ord
		b.added = append(b.added, added{col: col, ord: ord})
	}
	return col
}

// place gives the columns of addedColumn their index, once the scan has all its
// columns.
func (b *binder) place() {
	for _, a := range b.added {
		a.col.Index = len(b.scan.Cols) + a.ord
	}
	b.added = nil
}

// named returns the column that name means when it stands alone or in front of a
// field: one of the input, or the one of an UNNEST of FROM. start is where the
// column begins. Without one, it is nil. Over an open source it finds only those
// of an UNNEST: any other name can be a column of the input, which the caller
// decides.
func (b *binder) named(name ast.Ident, start diag.Span) (*plan.Column, error) {
	lists := b.listColumns(name.Name)
	var col *plan.Column
	if !b.src.Open {
		var err error
		if col, err = b.column(name, start); err != nil {
			return nil, err
		}
	}
	var tables []string
	if col != nil {
		tables = append(tables, b.from)
	}
	for _, t := range lists {
		tables = append(tables, written(t.table))
	}
	switch {
	case len(tables) > 1:
		as := make([]string, len(tables))
		for i, table := range tables {
			as[i] = table + "." + textOf(b.sql, name.Span)
		}
		return nil, diag.Errorf(diag.ColumnNotFound, "%q could be a column of %s or of %s: write the table in front of it, as in %s",
			name.Name, tables[0], tables[1], as[0]).
			At(name.Span).
			WithCandidates(as...)
	case len(lists) == 1:
		return b.listRef(lists[0], name, start), nil
	}
	return col, nil
}

// isNamed reports whether name alone is a column of a table of FROM. several
// says that it could be more than one key of the input, which differ only in
// case.
func (b *binder) isNamed(name string) (found, several bool) {
	at, keys := find(fieldNames(b.scan.Cols), name)
	return at >= 0 || len(b.listColumns(name)) > 0, len(keys) > 0
}

// wholeList is the error for the table of an UNNEST or of a json_each in the
// place of a value. In DuckDB the row of a json_each has five more columns than
// here, which say where the value is in the document (D-024 in
// docs/duckdb-differences.md).
func (b *binder) wholeList(t *listTable, name ast.Ident) error {
	if t.from.Each {
		return cannot(name.Span, "use a whole row of json_each as one value ("+textOf(b.sql, name.Span)+")", "write its columns, "+writtenList(t.names()))
	}
	return cannot(name.Span, "use a whole row as one value ("+textOf(b.sql, name.Span)+")", "write its column, "+written(t.columns[0].name))
}

// noListColumn is the error for a name after the table of an UNNEST or of a
// json_each that is not a column of it.
func (b *binder) noListColumn(t *listTable, name ast.Ident) error {
	if t.from.Each {
		if err := b.documentColumn(name); err != nil {
			return err
		}
		return diag.Errorf(diag.ColumnNotFound, "the json_each %s has no column %q: its columns are %s", written(t.table), name.Name, writtenList(t.names())).
			At(name.Span).
			WithCandidates(similar(t.names(), lower(name.Name))...)
	}
	return diag.Errorf(diag.ColumnNotFound, "the UNNEST %s has no column %q: its column is %s", written(t.table), name.Name, written(t.columns[0].name)).
		At(name.Span).
		WithCandidates(t.columns[0].name)
}

// isUnnest reports whether e is a call of unnest. DuckDB also has it as unlist.
func isUnnest(e *ast.Call) bool {
	return value.EqualName(e.Name.Name, unnestName) || value.EqualName(e.Name.Name, "unlist")
}

// hasUnnest reports whether e has a call of unnest in it.
func hasUnnest(e ast.Expr) bool {
	if call, ok := e.(*ast.Call); ok && isUnnest(call) {
		return true
	}
	return slices.ContainsFunc(children(e), hasUnnest)
}

// unnestCall binds a call of unnest in an expression. It stands for the column
// that has an element of the list in each row above the plan.Unnest of the select
// list, so only an item of the select list can hold it, and in a query that
// groups, only one that it groups by.
func (b *binder) unnestCall(e *ast.Call) (plan.Expr, error) {
	inFrom := "open the list in FROM, as in from " + b.tableText() + ", unnest(tags) as t(tag)"
	switch {
	case b.opening > 0 && b.within == "FROM":
		// DuckDB opens both lists for one unnest in another, and refuses a third.
		return nil, cannot(e.Span, "open a list inside the list of an UNNEST of FROM", "open the outer list first, and after it the list that each of its elements is, as in from "+b.tableText()+", unnest(lists) as o(list), unnest(list) as t(x)")
	case b.opening > 0:
		// DuckDB: "Nested UNNEST calls are not supported".
		return nil, diag.Errorf(diag.SQLSyntax, "an unnest cannot hold another one: open the outer list in FROM, and after it the list that each of its elements is, as in from %s, unnest(lists) as o(list), unnest(list) as t(x)", b.tableText()).At(e.Span)
	case b.within == "WHERE":
		return nil, diag.Errorf(diag.SQLSyntax, "WHERE is tested for each row, before unnest makes rows of a list, so it cannot hold an unnest: %s, and test tag in WHERE", inFrom).At(e.Span)
	case b.within == "aggregate" || b.within == "FILTER":
		return nil, diag.Errorf(diag.SQLSyntax, "an aggregate cannot hold an unnest: %s, and the aggregate then reads tag", inFrom).At(e.Span)
	case b.agg != nil && b.within == "GROUP BY" && b.agg.all:
		// DuckDB: "Cannot group on an UNNEST or UNLIST clause".
		return nil, diag.Errorf(diag.SQLSyntax, "GROUP BY ALL cannot group by an unnest: name it in GROUP BY, as in select unnest(tags) as tag, count(*) from %s group by tag", b.tableText()).At(e.Span)
	case b.agg != nil && b.within != "GROUP BY":
		// DuckDB opens the list before it groups if the query groups by the call, and
		// after it if the call reads an aggregate or a group. A list of a column that
		// is neither stops both, as any such column does. Its error comes now: it is
		// why the unnest cannot run (strayed).
		if len(e.Args) == 1 && !e.Star && !e.Distinct {
			before := b.agg.stray
			b.agg.stray = nil
			b.opening++
			_, err := b.expr(e.Args[0])
			b.opening--
			stray := b.agg.stray
			b.agg.stray = before
			switch {
			case err != nil:
				return nil, err
			case stray != nil:
				return nil, stray
			}
		}
		if b.hasAggregate(e) {
			return nil, cannot(e.Span, "open a list that an aggregate makes (UNNEST)", inFrom+", and aggregate tag. For anything else, "+elsewhere)
		}
		return nil, cannot(e.Span, "open a list after the query groups (UNNEST)", "group by the unnest, as in select unnest(tags) as tag, count(*) from "+b.tableText()+" group by tag, or "+inFrom+", and group by tag. For anything else, "+elsewhere)
	case b.later == nil && b.within != "GROUP BY":
		// DuckDB runs it in ORDER BY, where it stands beside those of the select list.
		return nil, cannot(e.Span, "open a list outside the select list and FROM (UNNEST)", "make it an item of the select list with an alias, and name the alias here, or "+inFrom)
	}
	switch {
	case e.Star || e.Distinct || len(e.OrderBy) > 0 || e.Filter != nil || len(e.Args) == 0:
		return nil, diag.Errorf(diag.SQLSyntax, "unnest takes a list and nothing else, as in unnest(tags)").At(e.Span)
	case len(e.Args) > 1:
		// DuckDB takes more arguments only by their names: recursive, max_depth.
		return nil, diag.Errorf(diag.SQLSyntax, "unnest takes one list: write one unnest for each list, which then stand side by side").At(e.Args[1].Pos())
	}
	b.opening++
	x, err := b.expr(e.Args[0])
	b.opening--
	if err != nil {
		return nil, err
	}
	if err := b.opens(x, e.Args[0], false); err != nil {
		return nil, err
	}
	b.beside, b.besideCalls = append(b.beside, x), append(b.besideCalls, e)
	return b.addedColumn(b.listWidth()+len(b.beside)-1, e.Span, label(b.sql, e), plan.ElementType(x.Type())), nil
}

// unnestedAlias is the error for the alias of an item with an unnest where a row
// of the input is read: DuckDB puts the expression in the place of the alias, and
// refuses the unnest there. It is nil for any other alias, and where the alias
// may stand.
func (b *binder) unnestedAlias(o output, name ast.Ident) error {
	if o.written == nil || b.within == "" && b.opening == 0 || !hasUnnest(o.written) || b.agg != nil && b.agg.above && b.groupOf(o.written) >= 0 {
		// A group is there for HAVING and ORDER BY too, but not in WHERE or an aggregate.
		return nil
	}
	return diag.Errorf(diag.SQLSyntax, "%s is the alias of an unnest of the select list, %s: open the list in FROM, as in from %s, unnest(tags) as t(tag), and name tag here",
		textOf(b.sql, name.Span), whyNot(b.within), b.tableText()).At(name.Span)
}

// whyNot says why the part of the query that within is cannot read the alias of
// an unnest, for a message. An aggregate and its FILTER read the rows that a
// GROUP BY of the unnest makes too: DuckDB puts the unnest in the place of the
// alias, and the aggregate cannot hold it.
func whyNot(within string) string {
	switch within {
	case "aggregate", "FILTER":
		return "and an aggregate cannot hold an unnest"
	case "FROM", "":
		return "which makes its rows after the list of another unnest is computed"
	}
	return "which makes its rows after " + within + " is computed"
}
