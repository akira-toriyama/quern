package parse

import (
	"strconv"
	"strings"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
)

// afterInput is the advice for an UNNEST that does not stand after the table of
// the input, and eachAfterInput that for a json_each.
const (
	afterInput     = "write it after the table of the input, as in from " + input + ", unnest(tags) as t(tag)"
	eachAfterInput = "write it after the table of the input, as in from " + input + ", json_each(deps)"
)

// jsonEach is the name of the table that has a row for each key of an object,
// and eachColumns are its columns, eachWidth of them (D-024 in
// docs/duckdb-differences.md).
const (
	jsonEach    = "json_each"
	eachColumns = "key, value and type"
	eachWidth   = 3
)

// opensRows reports whether t and the token after it start a table that makes
// rows of a value of the row in front of it: unnest(…) or json_each(…).
func opensRows(t, after token) bool {
	return (t.is("unnest") || t.is(jsonEach)) && after.isOp("(")
}

// unnestTable reads the next table of FROM if it is an UNNEST or a json_each,
// with the comma or the join in front of it: `, unnest(tags) as t(tag)` or `left
// join unnest(tags) as t(tag) on true`. It returns nil, and reads nothing, for
// anything else.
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
	if p.accept("lateral") && !opensRows(p.peek(), p.peekAt(1)) {
		if name := p.peek(); name.is(jsonTree) && p.peekAt(1).isOp("(") {
			return nil, treeTable(name.span)
		}
		return nil, cannot(lateral.span, "run a query for each row (LATERAL)", "it opens a list for each row with unnest, as in from "+input+", unnest(tags) as t(tag), and an object with json_each. For a query there, "+elsewhere)
	}
	if !opensRows(p.peek(), p.peekAt(1)) {
		p.at, p.end = at, end
		return nil, nil
	}
	return p.unnest(join, left, on)
}

// unnest reads an UNNEST or a json_each of FROM, which is next, from its name to
// its ON. join is the first token of the join in front of it, which left and on
// describe: none for the first table of FROM.
func (p *parser) unnest(join token, left, on bool) (*ast.Unnest, error) {
	name := p.next()
	open := p.next()
	u := &ast.Unnest{Left: left, Each: name.is(jsonEach)}
	if empty := p.peek(); empty.isOp(")") {
		at := name.span.Cover(empty.span)
		if u.Each {
			return nil, diag.Errorf(diag.SQLSyntax, "json_each needs a value between its parentheses, as in json_each(deps)").At(at)
		}
		return nil, diag.Errorf(diag.SQLSyntax, "UNNEST needs a list between its parentheses, as in unnest(tags)").At(at)
	}
	var err error
	if u.List, err = p.expr(); err != nil {
		return nil, err
	}
	switch t := p.peek(); {
	case t.isOp(",") && u.Each:
		// DuckDB takes a path there, and opens what the value has at it.
		return nil, cannot(t.span, "open what a value has at a path with json_each", "write the place in the value itself, as in json_each(meta.deps)")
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
			if u.Each && len(u.Columns) > eachWidth {
				// In DuckDB the next names are those of atom, id, parent, fullkey and path.
				return nil, cannot(u.Columns[eachWidth].Span, "name more than the "+strconv.Itoa(eachWidth)+" columns of json_each", "it has "+eachColumns+", and not the columns of DuckDB that say where a value is in the document")
			}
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

// maxQueries is how deep a query can stand inside other queries. DuckDB counts
// a query in FROM as a level of an expression, and stops at 1000 of them
// (maxDepth).
const maxQueries = maxDepth

// tableQuery reads a query in parentheses that stands as the table of FROM:
// `(select … from stdin)`. The parenthesis is next. Its alias is read by from.
func (p *parser) tableQuery() (*ast.TableRef, error) {
	open := p.peek()
	q, err := p.inParens()
	if err != nil {
		return nil, err
	}
	return &ast.TableRef{Query: q, Name: ast.Ident{Span: p.since(open.span.Offset)}}, nil
}

// inParens reads a query and the parentheses around it. The opening one is next.
func (p *parser) inParens() (*ast.Query, error) {
	open := p.next()
	if p.inner >= maxQueries {
		return nil, diag.Errorf(diag.SQLSyntax, "the query stands inside more than %d other queries, where quern stops reading: write it with fewer queries in FROM", maxQueries).At(open.span)
	}
	p.inner++
	q, err := p.selectQuery()
	p.inner--
	if err != nil {
		return nil, err
	}
	if t := p.peek(); !p.acceptOp(")") {
		return nil, p.unclosed(open, t, "a clause of the query or )")
	}
	return q, nil
}

// names reads the names of columns in parentheses, as in `t(a, b)`. The
// parenthesis is next.
func (p *parser) names() ([]ast.Ident, error) {
	open := p.next()
	var names []ast.Ident
	for {
		t := p.peek()
		if !isColumn(t) {
			return nil, p.expected(t, "the name of the column")
		}
		names = append(names, p.next().ident())
		if p.acceptOp(")") {
			return names, nil
		}
		if t := p.peek(); !p.acceptOp(",") {
			return nil, p.unclosed(open, t, "a comma or )")
		}
	}
}

// with reads WITH, which is next, and the queries that it defines for q.
func (p *parser) with(q *ast.Query) error {
	p.next()
	if t := p.peek(); t.is("recursive") {
		// Without a query that reads its own rows, the word changes nothing in DuckDB.
		return cannot(t.span, "run a query that reads its own rows (WITH RECURSIVE)", "a query of WITH that reads only the input and the queries before it runs without the word").
			WithHint(strings.TrimRight(p.sql[:t.span.Offset], " \t\r\n") + " " + strings.TrimLeft(p.sql[t.span.End():], " \t\r\n"))
	}
	for {
		name := p.peek()
		if !isColumn(name) {
			return p.expected(name, "the name of a query after WITH")
		}
		p.next()
		w := &ast.With{Name: name.ident()}
		for _, other := range q.With {
			if strings.EqualFold(other.Name.Name, w.Name.Name) {
				return diag.Errorf(diag.SQLSyntax, "WITH names the query %s twice: give each one a name of its own", p.sql[name.span.Offset:name.span.End()]).At(name.span)
			}
		}
		if p.peek().isOp("(") {
			var err error
			if w.Columns, err = p.names(); err != nil {
				return err
			}
		}
		if t := p.peek(); !p.accept("as") {
			return p.unexpected(t, "AS after the name of the query")
		}
		switch t := p.peek(); {
		case t.is("materialized"):
			// DuckDB then computes rows of the query that the rest does not use, as
			// those after the LIMIT of the outer query, so a value that does not
			// convert stops it there. Most queries have the same result without the
			// word.
			return cannot(t.span, "keep the rows of a query of WITH (MATERIALIZED)", "write the query without the word").
				WithHint(strings.TrimRight(p.sql[:t.span.Offset], " \t\r\n") + " " + strings.TrimLeft(p.sql[t.span.End():], " \t\r\n"))
		case t.is("not") && p.peekAt(1).is("materialized"):
			p.next()
			p.next()
		}
		open := p.peek()
		if !open.isOp("(") {
			return p.unexpected(open, "the query in parentheses after AS")
		}
		var err error
		if w.Query, err = p.inParens(); err != nil {
			return err
		}
		w.Span = p.since(name.span.Offset)
		q.With = append(q.With, w)
		if !p.acceptOp(",") || p.peek().is("select") || p.peek().is("from") {
			return nil
		}
	}
}
