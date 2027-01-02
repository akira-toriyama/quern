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
//     The table has up to three names (tableNames), and the longest that fits
//     goes first. An UNNEST of FROM is one more table, with one column
//     (unnest.go).
//   - In the select list, a column goes before the alias of an earlier item.
//   - In ORDER BY, `x` and `alias.x` go to the columns of the result first
//     (output). Inside a larger expression they mean what they mean in the select
//     list.
//
// # Types
//
// Every expression of the plan has its type, and every conversion that the
// query did not write is a Cast in it. The rules are those of DuckDB 2.0.1
// (value.CompareType, value.MixType, and fn.Func.Bind for a call). A quoted
// string has a type of its own until it meets what decides it (operand), and no
// plan keeps that type.
//
// Where a conversion can fail, the question is when. DuckDB fails when a row
// needs the value, and so does the plan, with two exceptions for the sides of a
// comparison, which stop here (D-020 in docs/duckdb-differences.md): two types
// that have no conversion, and a quoted string that is no value of the type of
// the other side, or that becomes another value there. silent.go has the other
// conditions that stop although DuckDB runs them.
//
// # The order of the operators
//
// From the input: Scan, an Unnest for each UNNEST of FROM, Filter (WHERE), an
// Unnest for the calls of unnest in the select list, DistinctRows (SELECT
// DISTINCT), Sort (ORDER BY), Limit, Project. The Project is below the Limit
// where DuckDB computes the select list for every row before it cuts, so that a
// conversion error in a row that the result leaves out stops the query too:
// with an ORDER BY, and with an OFFSET unless LIMIT is below limitFirst.
// DistinctRows computes the select list for every row in any case, as DuckDB
// does, and the Project computes it again for the rows that are kept.
//
// The rows of the UNNESTs of FROM are the rows that everything above reads: a
// WHERE tests the elements, and a GROUP BY groups them. The calls of unnest in
// the select list make their rows after the WHERE, as in DuckDB. A query that
// groups can hold them only where it groups by them, and the groups then read
// their rows (unnest.go).
//
// A query that groups its rows has an Aggregate above the Filter of WHERE, and a
// Filter for HAVING above that. Sort, Limit and Project then read the groups.
// The sides of the ANDs of a HAVING that read nothing but what the query groups
// by are tested on the rows, in the Filter below the Aggregate, as in DuckDB
// (group.go), unless the query groups by an unnest of the select list.
//
// # What it does not bind
//
// A part of the syntax tree it cannot bind yet is refused with
// unsupported-syntax: a function of DuckDB that the table does not have,
// arithmetic, and a conversion that package value lacks.
package bind

import (
	"fmt"
	"slices"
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
	// Rows is how many rows the input has. Inner are the keys inside the columns
	// that are not in Columns, and InnerCut reports that there are more of them.
	// All three are only for the errors about a key that no row has.
	Rows     int
	Inner    []InnerKey
	InnerCut bool
	// Zone is the time zone of the query, as value.Table has it: a literal
	// without an offset that meets a TIMESTAMPTZ is read in it.
	Zone *time.Location
	// Folded returns an expression as DuckDB has it once it has computed the
	// parts that read no column: each one that has a value is a constant, and
	// one without a value stays (exec.Folded, in Zone). The binder asks it
	// where DuckDB decides by what is left of an expression (wanted.go). It
	// computes such a part as the executor does, so a part has the same value
	// in both. Bind needs it.
	Folded func(plan.Expr) plan.Expr
}

// Bind returns the plan for q over src. Function calls are resolved against
// funcs. The error is a *diag.Error.
//
// A query whose table is another query is bound after that one, over the
// columns of its result (derived.go). src is the table of the innermost one.
func Bind(q *ast.Query, src Source, funcs *fn.Table) (*plan.Query, []diag.Warning, error) {
	top, err := bindQuery(q, src, funcs, nil)
	if err != nil {
		return nil, nil, withOrder(q, err)
	}
	var warnings []diag.Warning
	if src.Open {
		warnings = append(warnings, diag.Warning{
			Kind:    diag.ColumnsUnchecked,
			Message: "the input has no rows, so its columns are unknown and the column names in the query were not checked",
		})
	}
	return &plan.Query{SQL: q.Text, Root: top.root}, warnings, nil
}

// bind returns the plan of q over the table of b, which is b.scan.
func (b *binder) bind(q *ast.Query) (plan.Node, error) {
	src := b.src
	if err := b.unnests(q); err != nil {
		return nil, err
	}
	if b.groups(q) {
		b.agg = &grouping{all: q.GroupByAll, made: map[*plan.Column]bool{}, fields: map[*plan.Column]bool{}}
		if err := b.groupBy(q); err != nil {
			return nil, err
		}
		// Before a column that the query does not group by.
		exprs := []ast.Expr{q.Having}
		for _, item := range q.Select {
			exprs = append(exprs, item.Expr)
		}
		for _, o := range q.OrderBy {
			exprs = append(exprs, o.Expr)
		}
		if err := b.paramAggregates(exprs...); err != nil {
			return nil, err
		}
		b.agg.above = true
	}
	var items []plan.Item
	for i, item := range q.Select {
		b.later = q.Select[i:]
		bound, err := b.selectItem(item)
		if err != nil {
			return nil, err
		}
		items = append(items, bound...)
	}
	b.later = nil
	if b.agg != nil {
		b.agg.mixes = false
	}
	if len(items) == 0 && !src.Open {
		return nil, diag.Errorf(diag.SQLSyntax, "the result has no columns, because EXCLUDE leaves out every one: take a column out of EXCLUDE").At(q.Select[0].Span)
	}
	var where plan.Expr
	if q.Where != nil {
		// Every alias of the select list is known here, and a column goes before
		// one of them.
		if err := b.perRow("WHERE", func() (err error) {
			where, err = b.condition(q.Where)
			return err
		}); err != nil {
			return nil, err
		}
	}
	rows := b.fromRows()
	var grouped *plan.Aggregate
	if b.agg == nil {
		if where != nil {
			rows = &plan.Filter{Input: rows, Cond: where}
		}
		rows = b.besideRows(rows)
	} else {
		var before, after plan.Expr
		if q.Having != nil {
			var err error
			if before, after, err = b.having(q.Having); err != nil {
				return nil, err
			}
		}
		switch {
		case where != nil:
			rows = &plan.Filter{Input: rows, Cond: where, Grouped: before}
		case before != nil:
			rows = &plan.Filter{Input: rows, Cond: before, Having: true}
		}
		// The calls of unnest that the query groups by make their rows after the
		// WHERE, as in DuckDB, and the groups read those rows.
		rows = b.besideRows(rows)
		grouped = &plan.Aggregate{Input: rows}
		rows = grouped
		if after != nil {
			rows = &plan.Filter{Input: rows, Cond: after, Having: true}
		}
	}
	var distinct *plan.DistinctRows
	if q.Distinct {
		distinct = &plan.DistinctRows{Input: rows}
		for _, item := range items {
			if err := b.unordered(item.Expr.Pos(), item.Expr, "tell apart rows by"); err != nil {
				return nil, err
			}
			distinct.Values = append(distinct.Values, item.Expr)
		}
		rows = distinct
	}
	rows, err := b.sorted(q, rows, items)
	if err != nil {
		return nil, err
	}
	if sort, ok := rows.(*plan.Sort); ok && distinct != nil {
		for _, key := range sort.Keys {
			if !slices.Contains(distinct.Values, key.Expr) {
				distinct.Computed = append(distinct.Computed, key.Expr)
			}
		}
	}
	if rows, err = b.limited(q, rows, items); err != nil {
		return nil, err
	}
	if b.agg != nil && b.agg.stray != nil {
		// A column that has no value for a group is told after every other
		// mistake of the query, as DuckDB looks for one after it binds the select
		// list and ORDER BY (strayed). The hint of the other mistake then tells
		// this one after "After that,".
		return nil, b.agg.stray
	}
	if grouped != nil {
		b.agg.finish(grouped)
		for _, group := range grouped.Groups {
			// Every group ends here, also those of GROUP BY ALL.
			if err := b.unordered(group.Pos(), group, "group by"); err != nil {
				return nil, err
			}
		}
	}
	b.place()
	return rows, nil
}

// checkShape refuses a query without the input as its table.
func checkShape(q *ast.Query, src Source, funcs *fn.Table) error {
	if q.From == nil {
		return withoutFrom(q, src, funcs)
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
	return nil
}

// withoutFrom is the error for a query without FROM, which DuckDB computes over
// one row that has no columns. The hint reads the input instead, where that
// gives the same answer:
//
//   - A query that reads a column is an error in DuckDB, and its FROM was
//     forgotten. The hint adds it.
//   - A query that computes the same values for each row of the input gives one
//     row of them with limit 1, if the input has a row. One that aggregates or
//     groups them, opens a list with unnest, or has a LIMIT or OFFSET of its
//     own, has no such hint.
func withoutFrom(q *ast.Query, src Source, funcs *fn.Table) error {
	err := cannot(q.Span, "run a query without FROM", "the input is the table "+src.Name)
	// FROM goes after the select list, not at the end: the query may go on with
	// WHERE. LIMIT goes at the end of the query, before a semicolon or the ) of
	// a query in FROM.
	at, end := q.Select[len(q.Select)-1].Span.End(), q.Span.End()
	from := q.Text[:at] + " from " + src.Name + q.Text[at:end]
	exprs := []ast.Expr{q.Having}
	for _, item := range q.Select {
		exprs = append(exprs, item.Expr)
	}
	for _, o := range q.OrderBy {
		exprs = append(exprs, o.Expr)
	}
	switch {
	case newReads(q, src.Name).all || readsAColumn(q, src, funcs):
		return err.WithHint(from + q.Text[end:])
	case src.Rows == 0 || q.Limit != nil || q.Offset != nil || q.GroupBy != nil || q.GroupByAll ||
		slices.ContainsFunc(exprs, func(e ast.Expr) bool { return aggregates(e, funcs) || hasUnnest(e) }):
		return err
	}
	return err.WithHint(from + " limit 1" + q.Text[end:])
}

// readsAColumn reports whether q, a query without FROM, reads a column: a name
// that is not an alias of its select list, nor a name of a query, a lambda or a
// list comprehension inside it, such as the u of `exists (select 1 from
// unnest(…) as u where u = 'b')`. Reads cannot tell these apart, so q is bound
// over the one row without columns that DuckDB has there, and such a name stops
// it as a column that is not found.
func readsAColumn(q *ast.Query, src Source, funcs *fn.Table) bool {
	b := &binder{query: q, sql: q.Text, funcs: funcs, src: Source{Zone: src.Zone, Folded: src.Folded}, scan: &plan.Scan{}}
	_, err := b.bind(q)
	return err != nil && kindOf(err) == diag.ColumnNotFound
}

// aggregates reports whether e calls an aggregate, outside the queries in it.
func aggregates(e ast.Expr, funcs *fn.Table) bool {
	if call, ok := e.(*ast.Call); ok {
		if f, ok := funcs.Lookup(call.Name.Name); ok && funcs.Aggregate(f) {
			return true
		}
	}
	return slices.ContainsFunc(children(e), func(x ast.Expr) bool { return aggregates(x, funcs) })
}

// schemaInFront is the error for a table with the schema of DuckDB in front of
// it. The names begin at first.
func schemaInFront(sql string, first diag.Span, table ast.Ident) error {
	return cannot(first.Cover(table.Span), "read a schema in front of the table", "it has one table, "+table.Name).
		WithHint(sql[:first.Offset] + sql[table.Span.Offset:])
}

// PlaceNotFound is the error for a place in FROM that the input does not have,
// such as `stdin.taks`. depth is the index in q.From.Place of the first name
// that is no key, and keys are the keys that the input has there. The FROM is
// that of the query that reads the input (Base).
func PlaceNotFound(q *ast.Query, depth int, keys []string) error {
	q = Base(q)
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
		return diag.Errorf(diag.ColumnNotFound, "%s is no object in any row, so it has no key %q%s", parent, name.Name, ifList(q, depth)).At(name.Span)
	}
	return diag.Errorf(diag.ColumnNotFound, "%s has no key %q%s", parent, name.Name, keysText("Its keys are", "Its only key is", keys)).
		At(name.Span).
		WithCandidates(similar(keys, lower(name.Name))...)
}

// ifList says what to do if the place in front of the one at depth is a list. A
// place goes through objects only, and one more run goes through the list.
func ifList(q *ast.Query, depth int) string {
	place := q.From.Place
	if depth == 0 {
		return ""
	}
	above := textOf(q.Text, q.From.Name.Span.Cover(place[depth-1].Span))
	name, last := textOf(q.Text, place[depth].Span), place[len(place)-1]
	rest := textOf(q.Text, place[depth].Span.Cover(last.Span))
	outer := rewrite(q.Text, q.From.Name.Span.Cover(last.Span), textOf(q.Text, q.From.Name.Span)+"."+rest)
	return fmt.Sprintf(". If it is a list, one run opens it and the next run opens %s: quern --json %s < input.json | quern %s",
		name, shellQuote("select "+name+" from "+above), shellQuote(outer))
}

// shellQuote returns sql in the quotes of a POSIX shell: in double ones, as the
// help of quern writes a query, unless it has a character that they do not keep.
func shellQuote(sql string) string {
	if !strings.ContainsAny(sql, "\"$`\\!") {
		return `"` + sql + `"`
	}
	return "'" + strings.ReplaceAll(sql, "'", `'\''`) + "'"
}

type binder struct {
	query *ast.Query
	sql   string
	// src is the table of the query: the input, or over the result of another
	// query, which derived says, the columns of that result.
	src     Source
	derived bool
	// above says that the query is the table of another, in its FROM or of the
	// WITH that its FROM names: the query above reads the rows of this one.
	above bool
	funcs *fn.Table
	// table is what the query calls the table: its alias, or else the name of the
	// input.
	table string
	// tables are the names that the table goes by in front of a column, and hidden
	// those that it no longer has because of its alias.
	tables, hidden []tableName
	// from is the table for a message: its alias, or what FROM says.
	from string
	// scan is the leaf of the plan. Over an Open source it gains a column for
	// each name the query mentions.
	scan *plan.Scan
	// below is the query in FROM or of WITH that is the table, as it is bound,
	// or nil over the input.
	below *level
	// outputs are the columns of the result so far that a name can mean, in the
	// order of the select list.
	outputs []output
	// later is the item being bound and the ones after it.
	later []ast.SelectItem
	// agg is there for a query that groups its rows.
	agg *grouping
	// within names the part of the query being bound, if it reads a row of the
	// input and can therefore hold no aggregate (perRow).
	within string
	// aliasing are the aliases whose expressions are being bound again, for the
	// place where their names stand (aliased).
	aliasing []string
	// lists are the UNNESTs of FROM, in their order, and beside the lists that the
	// calls of unnest in the select list open, with those calls (unnest.go). added
	// are the columns that read what they add to a row, over an open source.
	// opening counts the lists of an unnest that are being bound.
	lists       []*listTable
	beside      []plan.Expr
	besideCalls []*ast.Call
	added       []added
	opening     int
	// outer is the query around this one, for a query inside an expression
	// (subquery.go), whose table is then the one row of params: what it reads of
	// the row of the outer query, and outerCols are the columns that read them.
	// ownRefs and outerRefs count the names that it found in itself and in the
	// outer query.
	outer              *binder
	params             []plan.Expr
	outerCols          map[*plan.Column]bool
	ownRefs, outerRefs int
	// lambdas are the lambdas around the expression being bound, the innermost
	// last (lambda.go).
	lambdas []*lambdaScope
	// whole is the expression that the one being bound is a part of, and nil for
	// one that is a part of no other (operand).
	whole ast.Expr
	// nullFields are the NULLs that field made of a field of what is null in
	// every row, with what they are a field of. A query that groups finds the
	// column in it (lifted).
	nullFields map[*plan.Const]nullField
	// spelled are the names of the fields of an object as the query writes them.
	// A plan.Field has the name as the object has it, and a query that groups
	// compares the written one (samePlace).
	spelled map[*plan.Field]ast.Ident
}

// nullField is what a field of a value that is null in every row is the field
// of, and its name as the query writes it.
type nullField struct {
	x    plan.Expr
	name ast.Ident
}

// output is a column of the result: one with an alias, or a column of the input
// under its own name. DuckDB finds no other by its name: after `select s.k`,
// `order by k` is an error.
type output struct {
	name    string
	isAlias bool
	// expr is what operand returns. DuckDB puts the expression in the place of
	// the alias, so a quoted string takes its type there: `a < n` is a comparison
	// of numbers after `select '1' as a`.
	expr plan.Expr
	// written is the expression of an alias as the query has it. A query that
	// groups binds it again where the alias is used, because the same alias reads
	// a row of the input in WHERE and a group in HAVING.
	written ast.Expr
}

func (b *binder) selectItem(item ast.SelectItem) ([]plan.Item, error) {
	if star, ok := item.Expr.(*ast.Star); ok {
		from := len(b.outputs)
		items, err := b.star(item, star)
		if err != nil || b.agg == nil {
			return items, err
		}
		return b.starGroups(items, from)
	}
	if g := b.agg; g != nil && g.all {
		before := b.query.Select[:len(b.query.Select)-len(b.later)]
		if g.mixes = b.hasAggregate(item.Expr); !g.mixes && b.readsInput(item.Expr, before) {
			if err := b.addGroup(item.Expr); err != nil {
				return nil, err
			}
		}
	}
	open, err := b.operand(item.Expr)
	if err != nil {
		return nil, err
	}
	x := settled(open)
	name := label(b.sql, item.Expr)
	if item.Alias != nil {
		name = item.Alias.Name
		b.outputs = append(b.outputs, output{name: name, isAlias: true, expr: open, written: item.Expr})
	} else if col, ok := x.(*plan.Column); ok && col.Span == item.Expr.Pos() && isName(item.Expr) && (b.agg == nil || !b.agg.fields[col]) {
		// Behind an alias, the column has the span of the place where the alias
		// was given, and the name is the alias as written. A group that is a field
		// keeps the name that label gives it, as the field does.
		// As in DuckDB, a column written in another case has its own name as an alias.
		b.outputs = append(b.outputs, output{name: col.Name, isAlias: name != col.Name, expr: x})
		name = col.Name
	}
	return []plan.Item{{Span: item.Span, Name: name, Expr: x}}, nil
}

// isName reports whether e is a name, and not an expression that a group stands
// for.
func isName(e ast.Expr) bool {
	_, ok := e.(*ast.ColumnRef)
	return ok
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
