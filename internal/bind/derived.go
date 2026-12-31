package bind

import (
	"errors"
	"slices"
	"strconv"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// This file binds a query whose table is another query: one in parentheses in
// FROM, or one of WITH. A query has one table, so the queries of one SQL text
// that are run stand in a row, from the one that came in to the one that reads
// the input.
//
// # Names
//
// The outer query sees the columns of the result of the inner one, under their
// names there, and nothing else of it: not its table, and not a column that it
// does not select. The table has the alias after the parentheses, or the name
// of the query of WITH, or else unnamed_subquery, as in DuckDB 2.0.1. Two
// columns of one name stay as they are, and a name means the first of them
// (DuckDB renames the second one, D-015 in docs/duckdb-differences.md).
//
// A query of WITH can be the table of the queries after it in the same WITH, of
// the query that the WITH stands in front of, and of the queries inside those.
// Its name goes before the input, so `with stdin as (…)` hides the input from
// the query after it, and not from itself. One that no FROM names is not bound,
// as in DuckDB: a mistake in it stops nothing.
//
// # What is computed
//
// DuckDB computes of the inner query only what the outer one uses, and tests the
// WHERE of the outer query before it computes the select list of the inner one.
// A value that does not convert therefore stops the query only in a column and
// in a row that the result needs. The plan does the same in two ways (joined):
//
//   - An inner query that only selects and filters loses its select list: the
//     outer query computes those expressions itself, where it uses them
//     (plan.Scan.Whole). Not where the outer FROM opens a list, or the outer
//     WHERE holds a query inside an expression: DuckDB computes the inner list
//     first there.
//   - Any other inner query keeps its list, and a column of it that the outer
//     query does not read is NULL in the place of its expression, unless the
//     inner query is SELECT DISTINCT, which compares every column.
//
// DuckDB tests sides of the outer WHERE below an inner query of the second kind
// too: below its ORDER BY, its DISTINCT, its GROUP BY and an unnest of its
// list. The plan keeps the WHERE where it is, and each operator of the inner
// query holds the sides that DuckDB tests below it (plan.Node, Wanted): a row in
// which the operator fails, and which those sides drop, is left out. wanted.go
// has the rules, and bindQuery gives the sides out (want) before the plans of
// the queries are joined.
//
// A query inside an item of the list is the exception: DuckDB computes it for
// each row that reaches the list, also where the outer query reads none of its
// values. After the outer filter over the rows of FROM, so the outer query takes
// it (plan.Filter.Also) only if it has one; else the inner query computes its
// list. That filter is the WHERE, the sides of HAVING that read only what the
// query groups by, which DuckDB tests with the WHERE before it groups, or both.
// Beside such sides, DuckDB computes the FROM and the WHERE of the query inside
// (and its list, if the outer query reads the value) for each row that the
// WHERE keeps, and looks for a second row of it only in
// the rows that those sides keep too. quern computes the whole query in the
// latter rows, so a value that does not convert there stops DuckDB alone in a
// row that only those sides drop (D-049 in docs/duckdb-differences.md).
//
// Of an item that the outer query does not read, DuckDB computes the queries
// inside alone, and not the expression around them, as the cast of
// `cast((select …) as int)`. Of one that it reads, it computes the whole item
// in each row that reaches the list, also where the outer query reads the value
// in a row only after another value, as the second one of coalesce (measured).
// The outer filter takes the one or the other (alsoOf). Where the outer query
// leaves the list of the inner one, the inner query computes such an item whole
// in each row: a value that does not convert around the query inside then stops
// quern alone.
//
// An inner query that only selects, with no WHERE, no unnest and no query
// inside its list, has the rows of its own table, and DuckDB looks through it
// to the query below. So does the plan (through): where the outer query takes
// the list of such a query, it treats the query below as its table too, and
// takes or keeps the list of that one in the same two ways. A query inside that
// list, which the query that only selects had to leave there for want of a
// filter, then goes after the outer filter. Where the inner query has a query
// inside its list, DuckDB computes the list below it in every row, as if the
// outer query had no filter, and so does the plan (measured).
//
// An inner query with a WHERE that took such a list computes the queries inside
// it after that WHERE. Where the outer query takes the list of the inner one in
// turn, DuckDB tests the outer filter with that WHERE, before the list below,
// unless the inner query has a query inside its own list (measured). So the
// outer filter takes those queries from the WHERE, and computes them in the rows
// that both keep: of an item that the inner query reads and the outer one does
// not, only the queries inside (measured).

// unnamed is the name that DuckDB gives a query in FROM without an alias.
const unnamed = "unnamed_subquery"

// level is the plan of one query, for the query around it.
type level struct {
	root plan.Node
	// open says that the columns of the result are not known: the query has a
	// star over a table whose columns are not known.
	open bool
	// table is the level of the query that is the table of this one, or nil
	// where the table is the input.
	table *level
	// inside says that an item of the select list of the query, as it is
	// written, holds a query inside: one of its own, and not one of the list
	// below that it took.
	inside bool
	// b is the binder of the query, which joins its plan with that of table.
	b *binder
}

// tableQuery returns the query that the FROM of q reads in the place of the
// input, or nil. visible are the queries of WITH that q can read, those of q
// itself among them, the last one that was defined last. scope are the ones
// that the query returned can read, and with is the query of WITH that it is.
func tableQuery(q *ast.Query, visible []*ast.With) (inner *ast.Query, scope []*ast.With, with *ast.With) {
	from := q.From
	switch {
	case from == nil:
		return nil, nil, nil
	case from.Query != nil:
		return from.Query, visible, nil
	case len(from.Place) > 0:
		return nil, nil, nil
	}
	for i, w := range slices.Backward(visible) {
		if value.EqualName(w.Name.Name, from.Name.Name) {
			return w.Query, visible[:i], w
		}
	}
	return nil, nil, nil
}

// Base returns the query that reads the input: q, or the query inside it that
// its FROM leads to, through the queries in parentheses and those of WITH.
func Base(q *ast.Query) *ast.Query {
	var visible []*ast.With
	for {
		visible = slices.Concat(visible, q.With)
		inner, scope, _ := tableQuery(q, visible)
		if inner == nil {
			return q
		}
		q, visible = inner, scope
	}
}

// bindQuery binds q, and first the query that is its table, if it has one. It
// returns nil for a query without a FROM.
//
// Every query is bound over the result of the one below it before any two
// plans are joined: what the queries around an operator ask of its rows
// (wanted.go) is said in the columns of the select lists, which joining takes
// away.
func bindQuery(q *ast.Query, src Source, funcs *fn.Table, visible []*ast.With) (*level, error) {
	top, err := bound(q, src, funcs, visible)
	if err != nil || top == nil {
		return top, err
	}
	top.want(asked{})
	top.join()
	return top, nil
}

// join joins the plan of each query with that of the query that is its table,
// the innermost two first (joined).
func (lv *level) join() {
	if lv.table == nil {
		return
	}
	lv.table.join()
	lv.b.joined(lv.root, lv.table)
}

// bound is bindQuery before the plans are joined.
func bound(q *ast.Query, src Source, funcs *fn.Table, visible []*ast.With) (*level, error) {
	if q.From == nil {
		return nil, checkShape(q, src, funcs)
	}
	visible = slices.Concat(visible, q.With)
	b := &binder{query: q, sql: q.Text, funcs: funcs}
	inner, scope, with := tableQuery(q, visible)
	var in *level
	if inner == nil {
		if err := placeOfWith(q, src, visible); err != nil {
			return nil, err
		}
		if err := checkShape(q, src, funcs); err != nil {
			return nil, withQueries(err, visible)
		}
		b.src, b.table, b.from = src, src.Name, src.Name
		b.scan = &plan.Scan{Table: src.Name, Cols: src.Columns}
		b.tables, b.hidden = tableNames(q.From, src.Name)
		if alias := q.From.Alias; alias != nil {
			b.table, b.from = alias.Name, textOf(q.Text, alias.Span)
		} else if place := q.From.Place; len(place) > 0 {
			b.from = textOf(q.Text, q.From.Name.Span.Cover(place[len(place)-1].Span))
		}
	} else {
		var err error
		if in, err = bound(inner, src, funcs, scope); err != nil {
			return nil, err
		}
		if err = b.derive(in, with, src); err != nil {
			return nil, err
		}
	}
	root, err := b.bind(q)
	if err != nil {
		return nil, err
	}
	list, _ := selectList(root)
	inside := list != nil && slices.ContainsFunc(list.Items, func(item plan.Item) bool { return hasSubquery(item.Expr) })
	isStar := func(item ast.SelectItem) bool {
		_, ok := item.Expr.(*ast.Star)
		return ok
	}
	return &level{root: root, open: b.src.Open && slices.ContainsFunc(q.Select, isStar), table: in, inside: inside, b: b}, nil
}

// placeOfWith is the error for a place after the name of a query of WITH, as in
// `from a.b`, or nil. Only the input has places (D-023 in
// docs/duckdb-differences.md), and the name of a query of WITH goes before it.
func placeOfWith(q *ast.Query, src Source, visible []*ast.With) error {
	from := q.From
	if from.Query != nil || len(from.Place) == 0 || !slices.ContainsFunc(visible, func(w *ast.With) bool { return value.EqualName(w.Name.Name, from.Name.Name) }) {
		return nil
	}
	last := from.Place[len(from.Place)-1].Span
	at := from.Name.Span.Cover(last)
	name, place := textOf(q.Text, from.Name.Span), textOf(q.Text, from.Place[0].Span.Cover(last))
	err := diag.Errorf(diag.TableNotFound, "table %q not found: %s is a query of WITH, and only the input has places after a dot, as in from %s.%s. unnest opens a list column of %s, as in from %s, unnest(%s.%s) as t(x)",
		textOf(q.Text, at), name, src.Name, place, name, name, name, place)
	if value.EqualName(from.Name.Name, src.Name) {
		err = diag.Errorf(diag.TableNotFound, "table %q not found: WITH defines %s, which hides the input, and only the input has places after a dot: give the query of WITH another name", textOf(q.Text, at), name)
	}
	return err.At(at)
}

// withOrder is err, unless it is the error for a table that a query of WITH
// reads, and the same WITH defines it after that query, or is that query: it
// then says so, and moves the later one to the front.
func withOrder(root *ast.Query, err error) error {
	de, ok := errors.AsType[*diag.Error](err)
	if !ok || de.Kind != diag.TableNotFound || de.Span == nil {
		return err
	}
	at := *de.Span
	inside := func(outer diag.Span) bool { return outer.Offset <= at.Offset && at.End() <= outer.End() }
	var out error
	var look func(q *ast.Query)
	look = func(q *ast.Query) {
		for i, w := range q.With {
			if !inside(w.Span) {
				continue
			}
			if name := tableAt(w.Query, at); name != nil {
				for j := i; j < len(q.With); j++ {
					if !value.EqualName(q.With[j].Name.Name, name.Name) {
						continue
					}
					if j == i {
						out = diag.Errorf(diag.TableNotFound, "table %q not found: a query of WITH reads only the queries before it, and this one is %s itself", name.Name, written(w.Name.Name)).At(at)
						break
					}
					later, sql := q.With[j], root.Text
					out = diag.Errorf(diag.TableNotFound, "table %q not found: a query of WITH reads only the queries before it, and %s comes after %s: define %s first", name.Name, written(later.Name.Name), written(w.Name.Name), written(later.Name.Name)).
						At(at).
						WithHint(sql[:w.Span.Offset] + textOf(sql, later.Span) + ", " + sql[w.Span.Offset:q.With[j-1].Span.End()] + sql[later.Span.End():])
					break
				}
			}
			look(w.Query)
		}
		if q.From != nil && q.From.Query != nil {
			look(q.From.Query)
		}
	}
	look(root)
	if out == nil {
		return err
	}
	return out
}

// tableAt returns the name of the table of FROM that q, or a query in its FROM
// or WITH, has at at, or nil.
func tableAt(q *ast.Query, at diag.Span) *ast.Ident {
	if from := q.From; from != nil {
		if from.Query == nil && len(from.Place) == 0 && from.Name.Span == at {
			return &from.Name
		}
		if from.Query != nil {
			if name := tableAt(from.Query, at); name != nil {
				return name
			}
		}
	}
	for _, w := range q.With {
		if name := tableAt(w.Query, at); name != nil {
			return name
		}
	}
	return nil
}

// withQueries adds the queries of WITH to the error for a table that is not the
// input: they are the other tables that the query can read.
func withQueries(err error, visible []*ast.With) error {
	de, ok := errors.AsType[*diag.Error](err)
	if !ok || de.Kind != diag.TableNotFound || len(visible) == 0 {
		return err
	}
	out := *de
	out.Message += ", and WITH defines "
	for i, w := range visible {
		if i > 0 {
			out.Message += ", "
		}
		out.Message += written(w.Name.Name)
		out.Candidates = append(out.Candidates, w.Name.Name)
	}
	// The input may not be what was meant, so the query is not corrected.
	out.Hint = ""
	return &out
}

// derive makes the result of the query in the table of b: a query in
// parentheses, or with, the query of WITH that FROM names.
func (b *binder) derive(in *level, with *ast.With, src Source) error {
	from := b.query.From
	cols := slices.Clone(in.root.Columns())
	name, shown, renamed := unnamed, unnamed, from.Columns
	if with != nil {
		name, shown, renamed = with.Name.Name, textOf(b.sql, from.Name.Span), with.Columns
	}
	if len(renamed) > len(cols) {
		// DuckDB refuses more names than columns after an alias, and leaves the
		// names past the last column out after a name of WITH.
		if with == nil {
			at := renamed[len(cols)].Span.Cover(renamed[len(renamed)-1].Span)
			return diag.Errorf(diag.SQLSyntax, "the query has %s, and %d names are given to them: give as many names as it has columns, or fewer", columnsOf(len(cols)), len(renamed)).At(at)
		}
		renamed = renamed[:len(cols)]
	}
	for i, column := range renamed {
		cols[i].Name = column.Name
	}
	b.src = Source{Name: name, Columns: cols, Open: in.open, Zone: src.Zone}
	b.derived = true
	b.table, b.from = name, shown
	b.tables, b.hidden = tableNames(from, name)
	if alias := from.Alias; alias != nil {
		b.table, b.from = alias.Name, textOf(b.sql, alias.Span)
	}
	b.scan = &plan.Scan{Table: b.table, Cols: cols, From: in.root}
	return nil
}

// columnsOf is "1 column" or "n columns".
func columnsOf(n int) string {
	if n == 1 {
		return "1 column"
	}
	return strconv.Itoa(n) + " columns"
}

// joined makes the plan root of b and the plan of the query that is its table
// compute what DuckDB computes of the two (the head of this file). Over a table
// whose columns are not known, the plans stay as they are: no row has a value
// there.
func (b *binder) joined(root plan.Node, in *level) {
	b.join(root, in, b.scan, nil)
}

// join is joined for scan, the Scan in the plan root of b that reads the rows
// of in: b.scan, or one below it where the queries between only select
// (through). above are the Scans from b.scan down to scan, without it. Their
// names (plan.Scan.Names) go with an expression of root that join builds
// again.
func (b *binder) join(root plan.Node, in *level, scan *plan.Scan, above []*plan.Scan) {
	if in.open {
		return
	}
	width := len(scan.Cols)
	list, last := selectList(in.root)
	if list == nil {
		return
	}
	var inside []plan.Expr
	for _, item := range list.Items {
		if hasSubquery(item.Expr) {
			inside = append(inside, item.Expr)
		}
	}
	filter := fromFilter(root)
	pushed := len(b.query.Unnests) == 0 && (filter == nil || !hasSubquery(filter.Cond))
	if last && filtersOnly(list.Input) && (inside == nil || filter != nil) && pushed {
		shift := len(list.Input.Columns()) - width
		used := make([]bool, width)
		changed := map[plan.Expr]plan.Expr{}
		names := map[plan.Expr]diag.Span{}
		var change func(e plan.Expr) plan.Expr
		change = func(e plan.Expr) plan.Expr {
			if out, ok := changed[e]; ok {
				return out
			}
			out := e
			switch col, isColumn := e.(*plan.Column); {
			case !isColumn:
				out = rebuilt(e, change)
			case col.Index < width:
				used[col.Index] = true
				out = list.Items[col.Index].Expr
				if in, ok := out.(*plan.Column); ok {
					// A column under another name stays what the outer query wrote, for
					// the messages about it.
					named := *in
					named.Span, named.Name = col.Span, col.Name
					out = &named
				} else if own := copied(out); own != out {
					names[own], out = col.Span, own
				}
			case shift != 0:
				moved := *col
				moved.Index += shift
				out = &moved
			}
			changed[e] = out
			for _, s := range above {
				if span, ok := s.Names[e]; ok && out != e {
					s.Names[out] = span
				}
			}
			return out
		}
		overRows(root, change)
		if below := filtered(list.Input); filter != nil && below != nil && !in.inside {
			// The WHERE of in took a list below it with a query inside, and in has
			// none of its own: DuckDB tests that WHERE and the filter of root before
			// that list. Every query inside the list of in comes from there, so root
			// computes those of the list below, after both. An item that in read
			// and root does not is only its queries inside now.
			read := map[plan.Expr]bool{}
			for i, item := range list.Items {
				if used[i] {
					for _, s := range subqueries(item.Expr) {
						read[s] = true
					}
				}
			}
			for _, x := range below.Also {
				subs := subqueries(x)
				unread := slices.ContainsFunc(subs, func(s plan.Expr) bool { return !read[s] })
				filter.Also = append(filter.Also, alsoOf(x, subs, !unread)...)
			}
			below.Also = nil
		} else if inside != nil {
			for i, item := range list.Items {
				if subs := subqueries(item.Expr); subs != nil {
					filter.Also = append(filter.Also, alsoOf(item.Expr, subs, used[i])...)
				}
			}
		}
		// What is left of the select list of the inner query says what the outer
		// one reads of its rows (plan.Scan.Whole).
		for i, item := range list.Items {
			if !used[i] {
				list.Items[i].Expr = null(item.Expr.Pos(), item.Expr.Type())
			}
		}
		scan.Cols, scan.From, scan.Whole = list.Input.Columns(), list.Input, in.root
		if len(names) > 0 {
			scan.Names = names
		}
		if inside == nil {
			b.through(root, in, append(slices.Clip(above), scan))
		}
		return
	}
	if hasDistinct(list.Input) {
		return
	}
	used := make([]bool, width)
	var see func(e plan.Expr) plan.Expr
	see = func(e plan.Expr) plan.Expr {
		if col, ok := e.(*plan.Column); ok {
			if col.Index < width {
				used[col.Index] = true
			}
			return e
		}
		rebuilt(e, see)
		return e
	}
	overRows(root, see)
	for i, item := range list.Items {
		// A query inside an item is computed for each row, as in DuckDB.
		if !used[i] && !hasSubquery(item.Expr) {
			list.Items[i].Expr = null(item.Expr.Pos(), item.Expr.Type())
		}
	}
	unusedCalls(list)
}

// through goes on from in, whose select list root has taken, to the query
// below it. join calls it only where the list of in has no query inside. Where
// in only selects, with no WHERE and no unnest below its list, root now reads
// the rows of the table of in, and join treats that query as the table of
// root. Where in took the list of that query already, root has taken
// it too, with the list of in, and goes on to the query below that one in the
// same way. chain are the Scans from b.scan down to the one that reads the rows
// below the list of in, each of which has the columns of the one below it.
func (b *binder) through(root plan.Node, in *level, chain []*plan.Scan) {
	for {
		s, ok := chain[len(chain)-1].From.(*plan.Scan)
		if !ok || in.table == nil {
			return
		}
		if s.Whole == nil {
			b.join(root, in.table, s, chain)
			break
		}
		chain, in = append(chain, s), in.table
	}
	for _, s := range slices.Backward(chain) {
		s.Cols = s.From.Columns()
	}
}

// fromFilter returns the Filter over the rows of the tables of FROM in the plan
// root of a query: its WHERE, the sides of its HAVING that read only what it
// groups by (plan.Filter.Grouped), or both. It is nil if the query has none.
func fromFilter(root plan.Node) *plan.Filter {
	for n := root; ; {
		switch x := n.(type) {
		case *plan.Filter:
			if fromRows(x.Input) {
				return x
			}
			n = x.Input
		case *plan.Limit:
			n = x.Input
		case *plan.Project:
			n = x.Input
		case *plan.Sort:
			n = x.Input
		case *plan.DistinctRows:
			n = x.Input
		case *plan.Aggregate:
			n = x.Input
		case *plan.Unnest:
			n = x.Input
		default:
			return nil
		}
	}
}

// unusedCalls takes the arguments from the calls of aggregates that nothing
// above the Aggregate below list reads any more: DuckDB does not compute an
// aggregate that the outer query leaves out. Such a call then gets a NULL for
// each argument, in every row.
func unusedCalls(list *plan.Project) {
	var readers []plan.Expr
	for _, item := range list.Items {
		readers = append(readers, item.Expr)
	}
	// What the queries around ask of a group reads no aggregate that the list
	// does not read, and it is here so that this holds whatever they ask.
	asked := func(wanted plan.Expr) {
		if wanted != nil {
			readers = append(readers, wanted)
		}
	}
	asked(list.Wanted)
	var agg *plan.Aggregate
	for n := list.Input; agg == nil; {
		switch x := n.(type) {
		case *plan.Aggregate:
			agg = x
		case *plan.Limit:
			n = x.Input
		case *plan.Sort:
			for _, key := range x.Keys {
				readers = append(readers, key.Expr)
			}
			asked(x.Wanted)
			n = x.Input
		case *plan.Filter:
			readers = append(readers, x.Cond)
			asked(x.Wanted)
			n = x.Input
		default:
			return
		}
	}
	used := make([]bool, len(agg.Groups)+len(agg.Calls))
	var see func(e plan.Expr) plan.Expr
	see = func(e plan.Expr) plan.Expr {
		if col, ok := e.(*plan.Column); ok {
			if col.Index < len(used) {
				used[col.Index] = true
			}
			return e
		}
		rebuilt(e, see)
		return e
	}
	for _, e := range readers {
		see(e)
	}
	for i := range agg.Calls {
		if call := &agg.Calls[i]; !used[len(agg.Groups)+i] {
			for j, arg := range call.Args {
				call.Args[j] = null(arg.Pos(), arg.Type())
			}
			call.Filter, call.OrderBy, call.Distinct = nil, nil, false
		}
	}
}

// selectList returns the select list of the plan root of a query, which stands
// at the top or below the LIMIT, and whether it is at the top.
func selectList(root plan.Node) (list *plan.Project, top bool) {
	switch n := root.(type) {
	case *plan.Project:
		return n, true
	case *plan.Limit:
		list, _ = n.Input.(*plan.Project)
	}
	return list, false
}

// filtersOnly reports whether n are the rows of the tables of FROM, with or
// without a WHERE: the rows below the select list of a query that neither groups
// nor sorts nor cuts its rows, and that has no unnest in that list.
func filtersOnly(n plan.Node) bool {
	if f, ok := n.(*plan.Filter); ok && !f.Having && f.Grouped == nil {
		n = f.Input
	}
	return fromRows(n)
}

// filtered returns n if it is a WHERE that computes the queries inside the
// select list of the query below (plan.Filter.Also), or nil.
func filtered(n plan.Node) *plan.Filter {
	if f, ok := n.(*plan.Filter); ok && len(f.Also) > 0 {
		return f
	}
	return nil
}

// alsoOf returns what a filter computes of x for each row that it keeps
// (plan.Filter.Also): x is an item with the queries inside subs, of the select
// list that the query of the filter takes. That is x where the query reads its
// value, which DuckDB computes then in each row that reaches the list, and else
// subs alone: DuckDB computes no item that nothing reads, but still a query
// inside it, which stops where it gives a second row.
func alsoOf(x plan.Expr, subs []plan.Expr, read bool) []plan.Expr {
	if read {
		return []plan.Expr{x}
	}
	return subs
}

// fromRows reports whether n are the rows of the tables of FROM: the input or a
// query in FROM, and the unnests of FROM after it.
func fromRows(n plan.Node) bool {
	for {
		switch x := n.(type) {
		case *plan.Scan:
			return true
		case *plan.Unnest:
			if !x.FromTable {
				return false
			}
			n = x.Input
		default:
			return false
		}
	}
}

// hasDistinct reports whether a SELECT DISTINCT is among n and the operators
// below it, down to the tables of FROM.
func hasDistinct(n plan.Node) bool {
	for {
		switch x := n.(type) {
		case *plan.DistinctRows:
			return true
		case *plan.Sort:
			n = x.Input
		case *plan.Limit:
			n = x.Input
		case *plan.Filter:
			n = x.Input
		case *plan.Project:
			n = x.Input
		default:
			return false
		}
	}
}

// overRows puts change(e) in the place of every expression e of the plan n that
// reads a row of the tables of FROM, or such a row with the elements that the
// calls of unnest in the select list add to it. Those are all the expressions of
// a query that does not group, and in one that does, those of the Aggregate and
// of what stands below it. It reports whether n groups.
func overRows(n plan.Node, change func(plan.Expr) plan.Expr) (groups bool) {
	asked := func(wanted *plan.Expr) {
		if *wanted != nil {
			*wanted = change(*wanted)
		}
	}
	switch n := n.(type) {
	case *plan.Unnest:
		overRows(n.Input, change)
		for i, list := range n.Lists {
			n.Lists[i] = change(list)
		}
		asked(&n.Wanted)
	case *plan.Filter:
		if overRows(n.Input, change) {
			return true
		}
		n.Cond = change(n.Cond)
		if n.Grouped != nil {
			n.Grouped = change(n.Grouped)
		}
		for i, x := range n.Also {
			n.Also[i] = change(x)
		}
		asked(&n.Wanted)
	case *plan.Aggregate:
		overRows(n.Input, change)
		asked(&n.Wanted)
		for i, group := range n.Groups {
			n.Groups[i] = change(group)
		}
		for i := range n.Calls {
			call := &n.Calls[i]
			for j, arg := range call.Args {
				call.Args[j] = change(arg)
			}
			if call.Filter != nil {
				call.Filter = change(call.Filter)
			}
			for j := range call.OrderBy {
				call.OrderBy[j].Expr = change(call.OrderBy[j].Expr)
			}
		}
		return true
	case *plan.DistinctRows:
		if overRows(n.Input, change) {
			return true
		}
		for i, x := range n.Values {
			n.Values[i] = change(x)
		}
		for i, x := range n.Computed {
			n.Computed[i] = change(x)
		}
		asked(&n.Wanted)
	case *plan.Sort:
		if overRows(n.Input, change) {
			return true
		}
		for i := range n.Keys {
			n.Keys[i].Expr = change(n.Keys[i].Expr)
		}
		asked(&n.Wanted)
	case *plan.Limit:
		return overRows(n.Input, change)
	case *plan.Project:
		if overRows(n.Input, change) {
			return true
		}
		for i := range n.Items {
			n.Items[i].Expr = change(n.Items[i].Expr)
		}
		asked(&n.Wanted)
	}
	return false
}

// copied returns a copy of e that shares its operands, for a key of
// plan.Scan.Names. It is e itself for a kind that rebuilt does not copy.
func copied(e plan.Expr) plan.Expr {
	if c, ok := e.(*plan.Const); ok {
		out := *c
		return &out
	}
	return rebuilt(e, func(x plan.Expr) plan.Expr { return x })
}

// rebuilt returns e with change made to each of its operands, in their order.
// A column and a constant have none.
func rebuilt(e plan.Expr, change func(plan.Expr) plan.Expr) plan.Expr {
	all := func(list []plan.Expr) []plan.Expr {
		out := make([]plan.Expr, len(list))
		for i, x := range list {
			out[i] = change(x)
		}
		return out
	}
	switch e := e.(type) {
	case *plan.Field:
		out := *e
		out.X = change(e.X)
		return &out
	case *plan.Element:
		out := *e
		out.X, out.Index = change(e.X), change(e.Index)
		return &out
	case *plan.Slice:
		out := *e
		out.X = change(e.X)
		if e.Begin != nil {
			out.Begin = change(e.Begin)
		}
		if e.End != nil {
			out.End = change(e.End)
		}
		return &out
	case *plan.Cast:
		out := *e
		out.X = change(e.X)
		return &out
	case *plan.Compare:
		out := *e
		out.Left, out.Right = change(e.Left), change(e.Right)
		return &out
	case *plan.Logic:
		out := *e
		out.Left, out.Right = change(e.Left), change(e.Right)
		return &out
	case *plan.Not:
		out := *e
		out.X = change(e.X)
		return &out
	case *plan.IsNull:
		out := *e
		out.X = change(e.X)
		return &out
	case *plan.IsBool:
		out := *e
		out.X = change(e.X)
		return &out
	case *plan.In:
		out := *e
		out.X, out.List = change(e.X), all(e.List)
		return &out
	case *plan.EqualsAny:
		out := *e
		out.X, out.List = change(e.X), change(e.List)
		return &out
	case *plan.Like:
		out := *e
		out.X, out.Pattern = change(e.X), change(e.Pattern)
		if e.Escape != nil {
			out.Escape = change(e.Escape)
		}
		return &out
	case *plan.Call:
		out := *e
		out.Args = all(e.Args)
		return &out
	case *plan.Subquery:
		// Its plan reads its own rows, and Outer what it reads of this one.
		out := *e
		out.Outer = all(e.Outer)
		return &out
	case *plan.Lambda:
		out := *e
		out.Body = change(e.Body)
		return &out
	}
	return e
}
