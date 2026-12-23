// Package parse turns SQL text into the syntax tree of package ast. It decides
// only what the text says: it knows no column, no type and no function, so the
// same text parses the same way over any input.
//
// It reads the first stage of docs/design.md, "Filter and print", with the
// precedence of DuckDB 2.0.1. The grammar it follows is DuckDB's own
// (src/parser/peg/grammar/statements/select.gram and expression.gram).
//
// It separates two failures, because the caller's next step differs, and it
// reads from left to right and stops at the first of either:
//
//   - unsupported-syntax: a construct that DuckDB has and this package does not
//     read. It is raised where the construct starts, and what follows is not
//     checked, because mending the rest would not make the query run.
//   - sql-syntax: DuckDB would not run the query either. A query that DuckDB
//     runs never gets this kind: testdata/duckdb-runs.sql lists such queries.
//
// An expression nests at most maxDepth levels. A chain of AND or OR does not
// count, as in DuckDB: `a or b or c …` is as deep a tree as it is long.
package parse

import (
	"slices"
	"strconv"
	"strings"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/keyword"
)

// Parse reads one query. The error, if any, is a *diag.Error.
func Parse(sql string) (*ast.Query, error) {
	tokens, err := lex(sql)
	if err != nil {
		return nil, err
	}
	p := &parser{sql: sql, tokens: tokens}
	return p.query()
}

type parser struct {
	sql    string
	tokens []token
	at     int
	// end is the offset just past the last token read.
	end   int
	depth int
	// closing is what closingBrackets returns, once it is needed.
	closing map[int]int
}

func (p *parser) peek() token { return p.peekAt(0) }

// peekAt returns the token n places ahead, or the tokEOF past the end.
func (p *parser) peekAt(n int) token { return p.tokens[min(p.at+n, len(p.tokens)-1)] }

func (p *parser) next() token {
	t := p.peek()
	if t.kind != tokEOF {
		p.at++
		p.end = t.span.End()
	}
	return t
}

// accept reads the next token if it is the keyword word.
func (p *parser) accept(word string) bool {
	if !p.peek().is(word) {
		return false
	}
	p.next()
	return true
}

// acceptOp reads the next token if it is the operator op.
func (p *parser) acceptOp(op string) bool {
	if !p.peek().isOp(op) {
		return false
	}
	p.next()
	return true
}

// since is the span from the offset start to the end of the last token read.
func (p *parser) since(start int) diag.Span { return diag.Span{Offset: start, Length: p.end - start} }

// rewrite returns the query with the text at span replaced.
func (p *parser) rewrite(at diag.Span, text string) string {
	return p.sql[:at.Offset] + text + p.sql[at.End():]
}

func (p *parser) query() (*ast.Query, error) {
	for p.peek().kind == tokSemicolon {
		p.next()
	}
	first := p.peek()
	q := &ast.Query{Text: p.sql}
	var err error
	switch {
	case first.kind == tokEOF:
		return nil, diag.Errorf(diag.SQLSyntax, "the query is empty").
			At(diag.Span{Length: len(p.sql)}).
			WithHint("select * from " + input)
	case first.is("select"):
		if err = p.selectList(q); err == nil && p.peek().is("from") {
			err = p.from(q)
		}
	case first.is("from"):
		// DuckDB reads FROM first, and `from t` alone as `select * from t`.
		if err = p.from(q); err != nil {
			break
		}
		if p.peek().is("select") {
			err = p.selectList(q)
		} else {
			from := p.since(first.span.Offset)
			q.Select = []ast.SelectItem{{Span: from, Expr: &ast.Star{Span: from}}}
		}
	default:
		return nil, p.notASelect(first)
	}
	if err == nil {
		err = p.clauses(q)
	}
	if err != nil {
		return nil, err
	}
	q.Span = p.since(first.span.Offset)
	for p.peek().kind == tokSemicolon {
		p.next()
	}
	if rest := p.peek(); rest.kind != tokEOF {
		if startsStatement(rest) || rest.isOp("(") {
			return nil, diag.Unsupported(rest.span, "more than one statement")
		}
		return nil, p.unexpected(rest, "the end of the query")
	}
	return q, nil
}

// selectList reads SELECT and its entries.
func (p *parser) selectList(q *ast.Query) error {
	word := p.next()
	if t := p.peek(); t.is("distinct") {
		return diag.Unsupported(t.span, "SELECT DISTINCT")
	}
	p.accept("all")
	if t := p.peek(); t.is("from") && !p.usedAsName() || t.kind == tokEOF || t.kind == tokSemicolon {
		return diag.Errorf(diag.SQLSyntax, "SELECT names no column").
			At(word.span).
			WithHint(p.rewrite(diag.Span{Offset: p.end}, " *"))
	}
	var err error
	if q.Select, err = p.selectItems(); err != nil {
		return err
	}
	switch t := p.peek(); {
	case t.is("from") || p.endsList():
		return nil
	case needsAs(t) && q.Select[len(q.Select)-1].Alias == nil:
		return diag.Errorf(diag.SQLSyntax, "%s needs AS in front of it to be a column alias", t.text).
			At(t.span).
			WithHint(p.rewrite(diag.Span{Offset: t.span.Offset}, "as "))
	default:
		return p.unexpected(t, "a comma or FROM")
	}
}

func (p *parser) selectItems() ([]ast.SelectItem, error) {
	var items []ast.SelectItem
	for {
		item, err := p.selectItem()
		if err != nil {
			return nil, err
		}
		items = append(items, item)
		if !p.acceptOp(",") || p.endsList() {
			return items, nil
		}
	}
}

// endsList reports that the next token starts the clause after a list, or ends
// the query. A list may end with a comma, so it is also asked after one. In
// `id, group, lane` the word group starts no clause: it is a name without the
// quotes that it needs.
func (p *parser) endsList() bool {
	t := p.peek()
	if t.kind == tokEOF || t.kind == tokSemicolon {
		return true
	}
	if (t.is("union") || t.is("except") || t.is("intersect")) && p.peekAt(1).is("from") {
		// `select id from a union from b`: the second query starts with FROM.
		return true
	}
	word := strings.ToLower(t.text)
	_, read := clauseRank[word]
	return t.kind == tokWord && (read || laterClauses[word] != "") && !p.usedAsName()
}

func (p *parser) selectItem() (ast.SelectItem, error) {
	start := p.peek().span.Offset
	if star := p.star(); star != nil {
		if err := p.exclude(star); err != nil {
			return ast.SelectItem{}, err
		}
		if err := p.afterStar(star); err != nil {
			return ast.SelectItem{}, err
		}
		return ast.SelectItem{Span: star.Span, Expr: star}, nil
	}
	var item ast.SelectItem
	// DuckDB also takes the alias in front: `x: id`.
	if t := p.peek(); isColumn(t) && p.peekAt(1).isOp(":") {
		alias := p.next().ident()
		p.next()
		item.Alias = &alias
	}
	var err error
	if item.Expr, err = p.expr(); err != nil {
		return item, err
	}
	switch t := p.peek(); {
	case item.Alias != nil:
	case p.accept("as"):
		// Any keyword can stand here, and a string as in MySQL.
		if t = p.peek(); !t.isName() && t.kind != tokString {
			return item, p.unexpected(t, "a name after AS")
		}
		alias := p.next().ident()
		item.Alias = &alias
	case t.is("operator") && p.peekAt(1).isOp("("):
		// `a operator(+) b` is a sum; selectList has the error for it.
	case t.kind == tokQuoted || t.kind == tokWord && keyword.IsBareAlias(t.text):
		alias := p.next().ident()
		item.Alias = &alias
	}
	item.Span = p.since(start)
	return item, nil
}

// star reads `*` or `table.*`, or returns nil and reads nothing.
func (p *parser) star() *ast.Star {
	t := p.peek()
	if t.isOp("*") {
		p.next()
		return &ast.Star{Span: t.span}
	}
	if !isColumn(t) || !p.peekAt(1).isOp(".") || !p.peekAt(2).isOp("*") {
		return nil
	}
	table := p.next().ident()
	p.next()
	p.next()
	return &ast.Star{Span: p.since(t.span.Offset), Table: &table}
}

// exclude reads the columns that EXCLUDE takes out of star, if it is next.
// DuckDB also spells it EXCEPT, which is a set operation if a query follows.
func (p *parser) exclude(star *ast.Star) error {
	open := p.peekAt(1)
	inParens := open.isOp("(")
	switch t := p.peek(); {
	case t.is("exclude"):
	case t.is("except") && (inParens && !p.queryAhead(2) || isColumn(open) || open.kind == tokString):
	default:
		return nil
	}
	p.next()
	if inParens {
		p.next()
	}
	seen := map[string]bool{}
	for {
		column, err := p.excluded()
		if err != nil {
			return err
		}
		var name strings.Builder
		for _, part := range column.Path {
			name.WriteString(strconv.Quote(part.Name))
		}
		if seen[name.String()] {
			return diag.Errorf(diag.SQLSyntax, "EXCLUDE names %s twice", p.sql[column.Span.Offset:column.Span.End()]).At(column.Span)
		}
		seen[name.String()] = true
		star.Exclude = append(star.Exclude, column)
		if !inParens {
			break
		}
		comma := p.acceptOp(",")
		if p.acceptOp(")") {
			break
		}
		if !comma {
			return p.unclosed(open, p.peek(), "a comma or )")
		}
	}
	star.Span = p.since(star.Span.Offset)
	return nil
}

// excluded reads one column of EXCLUDE: a name, a dotted run of names or a
// string.
func (p *parser) excluded() (*ast.ColumnRef, error) {
	first := p.peek()
	if first.kind == tokString {
		if _, err := p.str(); err != nil {
			return nil, err
		}
		return &ast.ColumnRef{Span: first.span, Path: []ast.Ident{first.ident()}}, nil
	}
	if !isColumn(first) {
		return nil, p.expected(first, "a column to leave out")
	}
	column := &ast.ColumnRef{Path: []ast.Ident{p.next().ident()}}
	for p.acceptOp(".") {
		if t := p.peek(); !t.isName() {
			return nil, p.expected(t, "a name after the dot")
		}
		column.Path = append(column.Path, p.next().ident())
	}
	column.Span = p.since(first.span.Offset)
	return column, nil
}

// afterStar refuses what DuckDB allows after a star in the select list and this
// package does not read.
func (p *parser) afterStar(star *ast.Star) error {
	t := p.peek()
	switch {
	case t.is("exclude"):
		return diag.Errorf(diag.SQLSyntax, "one EXCLUDE takes all the columns: exclude (a, b)").At(t.span)
	case t.is("replace"), t.is("rename"):
		return diag.Unsupported(t.span, "* "+strings.ToUpper(t.text))
	case t.is("as"), t.kind == tokQuoted, t.kind == tokWord && keyword.IsBareAlias(t.text):
		return diag.Unsupported(star.Span.Cover(t.span), "an alias for *")
	case t.isOp("::"), t.isOp("."), t.isOp("["), t.kind == tokOp && isOperator(t.text[0]), t.kind == tokWord && continuesExpr[strings.ToLower(t.text)]:
		return diag.Unsupported(star.Span.Cover(t.span), "* in an expression")
	}
	return nil
}

// from reads FROM and the one table.
func (p *parser) from(q *ast.Query) error {
	p.next()
	name := p.peek()
	after := p.peekAt(1)
	switch {
	case name.kind == tokString:
		return p.file(name.span, name.text)
	case name.isOp("("):
		if p.queryAhead(1) {
			return diag.Unsupported(name.span, "a subquery in FROM")
		}
		return diag.Unsupported(name.span, "a parenthesis in FROM")
	case name.is("lateral"):
		return diag.Unsupported(name.span, "LATERAL")
	case name.is("values") && after.isOp("("):
		return diag.Unsupported(name.span, "VALUES")
	case name.isName() && after.isOp("(") && (name.kind == tokQuoted || keyword.IsFunction(name.text)):
		return diag.Unsupported(name.span, "a function in FROM")
	case isColumn(name) && after.isOp(":"):
		return diag.Unsupported(name.span.Cover(after.span), "a table alias in front of the table")
	case !isColumn(name):
		if name.kind == tokEOF || name.kind == tokSemicolon || p.endsList() {
			return diag.Errorf(diag.SQLSyntax, "FROM names no table").
				At(name.span).
				WithHint(p.rewrite(diag.Span{Offset: p.end}, " "+input))
		}
		return p.unexpected(name, "the table "+input)
	}
	p.next()
	table := &ast.TableRef{Name: name.ident()}
	q.From = table
	for p.acceptOp(".") {
		if t := p.peek(); !t.isName() {
			return p.expected(t, "a name after the dot")
		}
		table.Place = append(table.Place, p.next().ident())
	}
	if table.Place != nil && p.peek().isOp("(") {
		return diag.Unsupported(p.since(name.span.Offset), "a function in FROM")
	}
	if name, ok := fileName(table); ok {
		return p.file(p.since(table.Name.Span.Offset), name)
	}

	as := p.accept("as")
	switch t := p.peek(); {
	case isColumn(t), as && t.kind == tokString:
		alias := p.next().ident()
		table.Alias = &alias
	case as:
		return p.unexpected(t, "a name after AS")
	}
	table.Span = p.since(name.span.Offset)

	t := p.peek()
	word := strings.ToLower(t.text)
	switch {
	case t.kind == tokWord && joinWords[word]:
		return diag.Unsupported(t.span, "JOIN")
	case t.is("tablesample"), t.is("pivot"), t.is("unpivot"):
		return diag.Unsupported(t.span, strings.ToUpper(word))
	case t.is("at") && p.peekAt(1).isOp("("):
		return diag.Unsupported(t.span, "AT in FROM")
	case t.isOp("(") && table.Alias != nil:
		return diag.Unsupported(t.span, "a list of column names after a table alias")
	case p.acceptOp(",") && !p.endsList() && !p.peek().is("select"):
		if second := p.peek(); second.is("unnest") {
			return diag.Unsupported(second.span, "UNNEST in FROM")
		}
		return diag.Unsupported(p.peek().span, "a second table in FROM")
	}
	return nil
}

// fileName returns the name of a table that DuckDB opens as a file of JSON:
// "tasks.json", or tasks.json without the quotes. In stdin.json, json is a place
// in the input.
func fileName(table *ast.TableRef) (name string, ok bool) {
	name = table.Name.Name
	if strings.EqualFold(name, input) {
		return "", false
	}
	for _, part := range table.Place {
		name += "." + part.Name
	}
	dot := strings.LastIndexByte(name, '.')
	return name, dot >= 0 && slices.Contains([]string{".json", ".jsonl", ".ndjson"}, strings.ToLower(name[dot:]))
}

// file is the error for a file as the table. The hint is a command, because the
// shell opens the file and not quern. It cannot open a URL or several files.
func (p *parser) file(at diag.Span, name string) error {
	err := diag.Unsupported(at, "a file as the table (quern reads the JSON from standard input)")
	if strings.Contains(name, "://") || strings.ContainsAny(name, "*?[") {
		return err
	}
	return err.WithHint("quern " + shellQuote(p.rewrite(at, input)) + " < " + shellWord(name))
}

// shellWord returns s as one word of a POSIX shell, in quotes only if it needs
// them.
func shellWord(s string) string {
	special := func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune("./_-~", r)
	}
	if s == "" || strings.ContainsFunc(s, special) {
		return shellQuote(s)
	}
	return s
}

// shellQuote returns s in the quotes of a POSIX shell: in double ones, as the
// help of quern writes a query, unless s has a character that they do not keep.
func shellQuote(s string) string {
	if !strings.ContainsAny(s, "\"$`\\!") {
		return `"` + s + `"`
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// clauses reads what follows the select list and FROM.
func (p *parser) clauses(q *ast.Query) error {
	var seen []token
	want := "WHERE, ORDER BY, LIMIT or the end of the query"
	if q.From != nil {
		seen = append(seen, token{text: "from"})
	}
	for {
		t := p.peek()
		if t.kind == tokEOF || t.kind == tokSemicolon {
			return nil
		}
		word := strings.ToLower(t.text)
		rank, ok := clauseRank[word]
		switch {
		case t.kind == tokWord && laterClauses[word] != "":
			return diag.Unsupported(t.span, laterClauses[word])
		case t.is("select"):
			return diag.Errorf(diag.SQLSyntax, "SELECT goes at the start of the query, or right after FROM").At(t.span)
		case t.kind != tokWord || !ok:
			return p.unexpected(t, want)
		}
		for _, c := range seen {
			if t.is(c.text) {
				message := "the query has " + clauseName(word) + " twice"
				if word == "where" {
					message += ": join the conditions with AND"
				}
				return diag.Errorf(diag.SQLSyntax, "%s", message).At(t.span)
			}
		}
		end := p.end
		if err := p.clause(q, word); err != nil {
			return err
		}
		for _, c := range seen {
			if clauseRank[strings.ToLower(c.text)] > rank {
				return p.misplaced(t, c, end)
			}
		}
		seen = append(seen, t)
		switch word {
		case "where":
			want = "an operator, AND, OR or the next clause"
		case "order":
			want = "a comma, ASC, DESC or the next clause"
		default:
			want = "the next clause or the end of the query"
		}
	}
}

// clauseName returns the clause that starts with word as a message names it.
func clauseName(word string) string {
	if strings.EqualFold(word, "order") {
		return "ORDER BY"
	}
	return strings.ToUpper(word)
}

// misplaced is the error for the clause that starts at t and ends at p.end, and
// that belongs in front of the clause that starts at before. end is the end of
// the last token in front of t: a comment after it stays out of the hint, where
// it could swallow what follows.
func (p *parser) misplaced(t, before token, end int) error {
	fixed := p.sql[:before.span.Offset] + p.sql[t.span.Offset:p.end] + " " +
		p.sql[before.span.Offset:end] + p.sql[p.end:]
	return diag.Errorf(diag.SQLSyntax, "%s goes before %s", clauseName(t.text), clauseName(before.text)).
		At(t.span).
		WithHint(fixed)
}

// clause reads the clause that starts with word.
func (p *parser) clause(q *ast.Query, word string) (err error) {
	if word == "from" {
		return p.from(q)
	}
	start := p.next().span.Offset
	if word == "limit" || word == "offset" {
		defer func() {
			if q.Paging.Length == 0 {
				q.Paging = p.since(start)
			}
			q.Paging = q.Paging.Cover(p.since(start))
		}()
	}
	switch word {
	case "where":
		q.Where, err = p.expr()
	case "order":
		err = p.orderBy(q)
	case "limit":
		if p.accept("all") {
			return nil
		}
		if t := p.peekAt(1); p.peek().kind == tokNumber && t.isOp("%") {
			return diag.Unsupported(t.span, "LIMIT with a percentage")
		}
		q.Limit, err = p.expr()
		if err != nil {
			return err
		}
		if t := p.peek(); t.is("percent") {
			return diag.Unsupported(t.span, "LIMIT with a percentage")
		}
		if comma := p.peek(); p.acceptOp(",") {
			return p.limitWithComma(q.Limit, start, comma)
		}
	case "offset":
		q.Offset, err = p.expr()
		if err == nil && !p.accept("row") {
			p.accept("rows")
		}
	}
	return err
}

// limitWithComma is the error for `limit 20, 10` of MySQL, which skips 20 rows.
func (p *parser) limitWithComma(skip ast.Expr, start int, comma token) error {
	err := diag.Errorf(diag.SQLSyntax, "LIMIT takes one number: the rows to skip go in OFFSET").At(comma.span)
	from := p.peek().span.Offset
	if _, bad := p.expr(); bad != nil {
		return err
	}
	at := skip.Pos()
	return err.WithHint(p.rewrite(p.since(start), "limit "+p.sql[from:p.end]+" offset "+p.sql[at.Offset:at.End()]))
}

func (p *parser) orderBy(q *ast.Query) error {
	if t := p.peek(); !p.accept("by") {
		return p.unexpected(t, "BY after ORDER")
	}
	if t := p.peek(); t.is("all") {
		return diag.Unsupported(t.span, "ORDER BY ALL")
	}
	for {
		start := p.peek().span.Offset
		x, err := p.expr()
		if err != nil {
			return err
		}
		item := ast.OrderItem{Expr: x}
		switch t := p.peek(); {
		case t.is("desc"), t.is("descending"):
			item.Desc = true
			p.next()
		case t.is("asc"), t.is("ascending"):
			p.next()
		}
		if p.accept("nulls") {
			switch t := p.next(); {
			case t.is("first"):
				item.Nulls = ast.NullsFirst
			case t.is("last"):
				item.Nulls = ast.NullsLast
			default:
				return p.unexpected(t, "FIRST or LAST after NULLS")
			}
		}
		item.Span = p.since(start)
		q.OrderBy = append(q.OrderBy, item)
		if !p.acceptOp(",") || p.endsList() {
			return nil
		}
	}
}

// needsAs reports a word that is the alias of a column only after AS.
func needsAs(t token) bool {
	return t.kind == tokWord && keyword.IsColumn(t.text) && !keyword.IsBareAlias(t.text)
}

// isColumn reports a token that can name a column, a table or a table alias.
func isColumn(t token) bool {
	return t.kind == tokQuoted || t.kind == tokWord && keyword.IsColumn(t.text)
}
