package parse

import (
	"slices"
	"strings"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
)

// rows is a FROM that turns the elements of lists into rows, as `stdin, unnest(a)
// as t(x)` and `(select unnest(a) as x from stdin)` do. `from stdin.a as x` is the
// same table, if the query uses nothing else of stdin.
type rows struct {
	// place is what stands after stdin, such as `.data`, and lists are the lists
	// that it opens, each inside the rows of the one before: `.items`.
	place string
	lists []string
	// row names a row of the last list, and names are the other names in scope.
	row   string
	names []string
	// table says that row is the alias of the UNNEST itself, as in `unnest(a) as
	// p`. DuckDB then has a table p with one column, so its `p.*` is that column
	// with the whole element, where `from stdin.a as p` has a column for each key.
	table bool
}

// afterInput is the advice for an UNNEST that does not stand after the table of
// the input.
const afterInput = "write it after the table of the input, as in from " + input + ", unnest(tags) as t(tag)"

// unnestTable reads the next table of FROM if it is an UNNEST, with the comma or
// the join in front of it: `, unnest(tags) as t(tag)` or `left join unnest(tags)
// as t(tag) on true`. It returns nil, and reads nothing, for anything else.
//
// The joins are those that DuckDB takes for a table that reads the row in front
// of it: a comma, CROSS JOIN, JOIN and LEFT JOIN, each with or without LATERAL.
// JOIN and LEFT JOIN need their ON, and this package reads ON TRUE alone.
func (p *parser) unnestTable() (*ast.Unnest, error) {
	at, end := p.at, p.end
	join := p.peek()
	left, on := false, false
	words := 1
	switch {
	case join.isOp(","):
	case join.is("cross") && p.peekAt(1).is("join"):
		words = 2
	case join.is("inner") && p.peekAt(1).is("join"):
		words, on = 2, true
	case join.is("left") && p.peekAt(1).is("outer") && p.peekAt(2).is("join"):
		words, left, on = 3, true, true
	case join.is("left") && p.peekAt(1).is("join"):
		words, left, on = 2, true, true
	case join.is("join"):
		on = true
	default:
		return nil, nil
	}
	for range words {
		p.next()
	}
	lateral := p.peek()
	if p.accept("lateral") && !p.peek().is("unnest") {
		return nil, cannot(lateral.span, "run a query for each row (LATERAL)", "it opens a list for each row with unnest, as in from "+input+", unnest(tags) as t(tag). For a query there, "+elsewhere)
	}
	name := p.peek()
	if !name.is("unnest") || !p.peekAt(1).isOp("(") {
		p.at, p.end = at, end
		return nil, nil
	}
	p.next()
	open := p.next()
	u := &ast.Unnest{Left: left}
	if empty := p.peek(); empty.isOp(")") {
		return nil, diag.Errorf(diag.SQLSyntax, "UNNEST needs a list between its parentheses, as in unnest(tags)").At(name.span.Cover(empty.span))
	}
	var err error
	if u.List, err = p.expr(); err != nil {
		return nil, err
	}
	switch t := p.peek(); {
	case t.isOp(","):
		// DuckDB has no such function: in FROM, unnest takes the list and no more.
		return nil, diag.Errorf(diag.SQLSyntax, "UNNEST in FROM takes one list and nothing else: write one for each list, as in unnest(a) as t(x), unnest(b) as u(y)").At(t.span)
	case !p.acceptOp(")"):
		return nil, p.unclosed(open, t, ")")
	}
	u.Call = p.since(name.span.Offset)
	if t := p.peek(); t.is("with") && p.peekAt(1).is("ordinality") {
		return nil, cannot(t.span.Cover(p.peekAt(1).span), "number the elements of a list (WITH ORDINALITY)", elsewhere)
	}
	as := p.accept("as")
	switch t := p.peek(); {
	case isColumn(t), as && t.kind == tokString:
		alias := p.next().ident()
		u.Alias = &alias
	case as:
		return nil, p.unexpected(t, "a name after AS")
	}
	if inner := p.peek(); u.Alias != nil && p.acceptOp("(") {
		for {
			t := p.peek()
			if !isColumn(t) {
				return nil, p.expected(t, "the name of the column")
			}
			u.Columns = append(u.Columns, p.next().ident())
			if p.acceptOp(")") {
				break
			}
			if t := p.peek(); !p.acceptOp(",") {
				return nil, p.unclosed(inner, t, "a comma or )")
			}
		}
	}
	u.Span = p.since(name.span.Offset)
	if !on {
		return u, nil
	}
	word := p.peek()
	if !p.accept("on") {
		kind := strings.ToUpper(p.sql[join.span.Offset:name.span.Offset])
		kind = strings.Join(strings.Fields(strings.TrimSuffix(strings.TrimSpace(kind), "LATERAL")), " ")
		return nil, diag.Errorf(diag.SQLSyntax, "%s needs ON after its table: write on true, or a comma in the place of the join", kind).
			At(join.span.Cover(p.tokens[p.at-1].span)).
			WithHint(p.rewrite(diag.Span{Offset: p.end}, " on true"))
	}
	start := p.peek().span.Offset
	cond, err := p.expr()
	if err != nil {
		return nil, err
	}
	if lit, ok := cond.(*ast.Literal); !ok || lit.Kind != ast.LiteralBoolean || lit.Text != "true" {
		instead := "write on true, and the condition in WHERE"
		if left {
			instead = "write on true, which keeps a row whose list is empty. A condition in WHERE then tests the elements, and drops such a row. For anything else, " + elsewhere
		}
		return nil, cannot(word.span.Cover(p.since(start)), "join on a condition (ON)", instead)
	}
	return u, nil
}

// opened is the error for the table r. query returns the query with another table
// in its place.
func (p *parser) opened(r rows, at diag.Span, what string, query func(table string) string) *diag.Error {
	last := r.lists[len(r.lists)-1]
	table := input + r.place + last
	if len(r.lists) > 1 {
		table = input + last[strings.LastIndexByte(last, '.'):]
	}
	fixed, reader, stop := p.mended(query(table + " as " + r.row))
	if short := reader.withoutTable(r); short != "" {
		fixed, reader, stop = p.mended(short)
	}
	const lead = "one run opens one list, and the next run opens the list inside it"
	if outside := reader.outside(r); outside != "" {
		reads := "from " + table + " reads the elements of " + last[1:] + " as rows"
		if sql := reader.elements(r); sql != "" && len(r.lists) == 1 {
			return cannot(at, what, p.orElse(reads, "Elements that are no objects are in the column json", sql))
		}
		if len(r.lists) > 1 {
			reads = lead
		}
		return cannot(at, what, reads+", but without what is around them, and this query also uses "+outside+". For both, "+elsewhere)
	}
	// The star of the table of an UNNEST is one column in DuckDB.
	whole := r.table && slices.ContainsFunc(reader.stars, func(star *ast.Star) bool {
		return star.Table != nil && strings.EqualFold(star.Table.Name, strings.Trim(r.row, `"`))
	})
	if len(r.lists) == 1 {
		reads := "from " + table + " reads the elements of " + last[1:] + " as rows"
		if whole && fixed != "" && !isCommand(fixed) {
			return cannot(at, what, reads+". There, "+r.row+".* is a column for each key of an element, and here it is one column with the whole element: "+fixed)
		}
		err := cannot(at, what, reads+afterThat(stop))
		err.Hint = fixed
		return err
	}
	if fixed == "" || isCommand(fixed) || whole {
		return cannot(at, what, lead+afterThat(stop))
	}
	place, runs := r.place, ""
	for i, list := range r.lists[:len(r.lists)-1] {
		if runs != "" {
			runs += " | "
		}
		next := r.lists[i+1]
		runs += "quern --json " + shellQuote("select "+next[1:]+" from "+input+place+list)
		if i == 0 {
			runs += " < input.json"
		}
		place = ""
		if dot := strings.LastIndexByte(next, '.'); dot > 0 {
			r.lists[i+1] = next[dot:]
		}
	}
	return cannot(at, what, lead+": "+runs+" | quern "+shellQuote(fixed))
}

// openRows reads a table that opens lists, and reports false for any other.
// queries are the tables that WITH defines.
func (p *parser) openRows(queries map[string]rows) (r rows, ok bool) {
	r, ok = p.tables(queries)
	return r, ok && len(r.lists) > 0
}

// tables reads stdin, a query of openRows in parentheses or in WITH, and the
// UNNEST after it.
func (p *parser) tables(queries map[string]rows) (r rows, ok bool) {
	switch t := p.next(); {
	case t.isOp("("):
		if r, ok = p.unnestQuery(queries); !ok {
			return r, false
		}
	case t.is(input) && queries[input].lists == nil:
		r.place = p.dotted()
		r.names = append(r.names, t.text)
	default:
		if r, ok = queries[strings.ToLower(t.text)]; !ok || t.kind == tokString {
			return r, false
		}
		r.lists, r.names = slices.Clone(r.lists), append(slices.Clone(r.names), t.text)
	}
	if as := p.accept("as"); as || isColumn(p.peek()) {
		alias := p.next()
		if !isColumn(alias) {
			return r, false
		}
		r.names = append(r.names, alias.text)
	}
	for p.betweenTables() {
		if !p.unnest(&r) {
			return r, false
		}
		p.accept("as")
		alias := p.next()
		if !isColumn(alias) {
			return r, false
		}
		r.row, r.table = p.sql[alias.span.Offset:alias.span.End()], true
		if p.acceptOp("(") {
			column := p.next()
			if !isColumn(column) || !p.acceptOp(")") {
				return r, false
			}
			r.names = append(r.names, alias.text)
			r.row, r.table = p.sql[column.span.Offset:column.span.End()], false
		}
		if p.accept("on") && !p.accept("true") {
			return r, false
		}
	}
	// Any other table after these can use their columns.
	next := p.peek()
	return r, !next.isOp(",") && !joinWords[strings.ToLower(next.text)]
}

// betweenTables reads what stands between a table and an UNNEST.
func (p *parser) betweenTables() bool {
	switch {
	case p.acceptOp(","):
	case p.peek().is("cross") && p.peekAt(1).is("join"), p.peek().is("inner") && p.peekAt(1).is("join"):
		p.next()
		p.next()
	case p.accept("join"):
	default:
		return false
	}
	p.accept("lateral")
	return true
}

// unnestQuery reads `select unnest(a) as x from …)`, after its parenthesis.
func (p *parser) unnestQuery(queries map[string]rows) (r rows, ok bool) {
	if !p.accept("select") {
		return r, false
	}
	list := p.at
	if !p.unnest(&rows{}) {
		return r, false
	}
	p.accept("as")
	alias := p.next()
	if !isColumn(alias) || !p.accept("from") {
		return r, false
	}
	if r, ok = p.tables(queries); !ok {
		return r, false
	}
	// Only now is it known what the names in front of the list stand for.
	end := p.at
	p.at = list
	ok = p.unnest(&r)
	p.at = end
	r.row, r.table = p.sql[alias.span.Offset:alias.span.End()], false
	return r, ok && p.acceptOp(")")
}

// unnest reads `unnest(a.b)` and adds the list to r.
func (p *parser) unnest(r *rows) bool {
	if !p.accept("unnest") || !p.acceptOp("(") {
		return false
	}
	first := p.next()
	if !isColumn(first) {
		return false
	}
	head := p.sql[first.span.Offset:first.span.End()]
	path := p.dotted()
	if !p.acceptOp(")") {
		return false
	}
	if r.row != "" {
		// The names of the rows of stdin are out of reach here, and so is a name
		// that could be a column of either.
		if !strings.EqualFold(head, r.row) || path == "" {
			return false
		}
		r.names = append(r.names, r.row)
		r.lists = append(r.lists, path)
		return true
	}
	if path == "" || !slices.ContainsFunc(r.names, func(name string) bool { return strings.EqualFold(name, first.text) }) {
		path = "." + head + path
	}
	r.lists = append(r.lists, path)
	return true
}

// dotted reads `.a.b`, and returns it.
func (p *parser) dotted() string {
	start := p.end
	for p.peek().isOp(".") && p.peekAt(1).isName() {
		p.next()
		p.next()
	}
	return p.sql[start:p.end]
}

// outside returns a column that p has read and that is not a part of a row of r,
// or "". An alias of the select list may stand alone in ORDER BY. A whole row,
// which is no part of one either, is returned only if there is nothing else: what
// is around the rows is what the other table lacks.
func (p *parser) outside(r rows) string {
	row := strings.Trim(r.row, `"`)
	for _, star := range p.stars {
		if star.Table == nil {
			return "*"
		}
		if !strings.EqualFold(star.Table.Name, row) {
			return star.Table.Name + ".*"
		}
	}
	whole := ""
	for _, ref := range p.columns {
		if len(ref.Path) > 1 && strings.EqualFold(ref.Path[0].Name, row) {
			continue
		}
		if len(ref.Path) == 1 && p.sorts[ref] && slices.ContainsFunc(p.aliases, func(alias string) bool { return strings.EqualFold(alias, ref.Path[0].Name) }) {
			continue
		}
		if r.isRow(ref) {
			if whole == "" {
				whole = p.sql[ref.Span.Offset:ref.Span.End()]
			}
			continue
		}
		return p.sql[ref.Span.Offset:ref.Span.End()]
	}
	return whole
}

// isRow reports whether ref is a whole row of r: its name alone, or after a name
// of its table, as u.t is after `unnest(tags) as u(t)`.
func (r rows) isRow(ref *ast.ColumnRef) bool {
	last := len(ref.Path) - 1
	if last > 1 || !strings.EqualFold(ref.Path[last].Name, strings.Trim(r.row, `"`)) {
		return false
	}
	return last == 0 || slices.ContainsFunc(r.names, func(name string) bool { return strings.EqualFold(name, ref.Path[0].Name) })
}

// elements returns the query of p with the column json in place of a whole row of r.
// That is the name of an element that is no object. It is "" if the query uses
// anything else that is not a part of a row.
func (p *parser) elements(r rows) string {
	inside := *p
	inside.columns = nil
	sql := p.sql
	for _, ref := range slices.Backward(p.columns) {
		if r.isRow(ref) {
			sql = sql[:ref.Span.Offset] + "json" + sql[ref.Span.End():]
		} else {
			inside.columns = append(inside.columns, ref)
		}
	}
	if sql == p.sql || inside.outside(r) != "" {
		return ""
	}
	return sql
}

// withoutTable returns the query of p with the row of r in place of a table and
// the row, as in `t.x.id` after `unnest(a) as t(x)`. It is "" if there is none.
func (p *parser) withoutTable(r rows) string {
	sql, changed := p.sql, false
	for _, ref := range slices.Backward(p.columns) {
		if len(ref.Path) < 3 || !strings.EqualFold(ref.Path[1].Name, strings.Trim(r.row, `"`)) ||
			!slices.ContainsFunc(r.names, func(name string) bool { return strings.EqualFold(name, ref.Path[0].Name) }) {
			continue
		}
		sql, changed = sql[:ref.Span.Offset]+sql[ref.Path[1].Span.Offset:], true
	}
	if !changed {
		return ""
	}
	return sql
}

// queryInFrom is the error for a query in parentheses as the table. from is the
// index of the token FROM.
func (p *parser) queryInFrom(from int) *diag.Error {
	const what = "run a query inside a query"
	open := p.tokens[from+1]
	p.at = from + 1
	if r, ok := p.openRows(nil); ok {
		return p.opened(r, open.span, what, func(table string) string {
			return p.sql[:open.span.Offset] + table + p.sql[p.end:]
		})
	}
	p.at = from + 1
	end := p.skipBrackets(0, "(")
	if end == 0 {
		return cannot(open.span, what, elsewhere)
	}
	inner := p.text(from+2, from+end)
	outer := p.sql[:open.span.Offset] + input + p.sql[p.tokens[from+end].span.End():]
	return cannot(open.span, what, p.inTwoRuns(inner, outer))
}

// inTwoRuns is the advice for a query that reads the result of another one.
func (p *parser) inTwoRuns(inner, outer string) string {
	const lead = "run the inner query first, and the outer one on its result"
	first, _, stop := p.mended(inner)
	if first == "" || isCommand(first) {
		return lead + afterThat(stop)
	}
	second, _, stop := p.mended(outer)
	if second == "" || isCommand(second) {
		return lead + afterThat(stop)
	}
	return lead + ": quern --json " + shellQuote(first) + " < input.json | quern " + shellQuote(second)
}

// with is the error for WITH, the first token of the query. The queries that it
// defines are put in the place of their names, if they only open lists.
func (p *parser) with() *diag.Error {
	const what = "define a query for later use (WITH)"
	with := p.next()
	p.accept("recursive")
	queries := map[string]rows{}
	var name, inner string
	for {
		first := p.next()
		if !isColumn(first) || !p.accept("as") {
			return cannot(with.span, what, elsewhere)
		}
		name = first.text
		if p.accept("not") || p.peek().is("materialized") {
			p.next()
		}
		open := p.at
		end := p.skipBrackets(0, "(")
		if end == 0 {
			return cannot(with.span, what, elsewhere)
		}
		inner = p.text(open+1, open+end-1)
		p.next()
		if r, ok := p.unnestQuery(queries); ok {
			queries[strings.ToLower(name)] = r
		}
		p.at, p.end = open+end, p.tokens[open+end-1].span.End()
		if !p.acceptOp(",") {
			break
		}
		if len(queries) == 0 {
			return cannot(with.span, what, elsewhere)
		}
	}
	main := p.at
	from, ok := p.parts(main, len(p.tokens)-1)["from"]
	table := p.tokens[min(from[0]+1, len(p.tokens)-1)]
	if !ok || !strings.EqualFold(table.text, name) {
		return cannot(with.span, what, elsewhere)
	}
	p.at = from[0] + 1
	query := func(table string) string {
		return p.sql[p.tokens[main].span.Offset:p.tokens[from[0]+1].span.Offset] + table + p.sql[p.end:]
	}
	if r, ok := p.openRows(queries); ok {
		return p.opened(r, with.span, what, query)
	}
	if len(queries) > 1 {
		return cannot(with.span, what, elsewhere)
	}
	p.end = table.span.End()
	return cannot(with.span, what, p.inTwoRuns(inner, query(input)))
}
