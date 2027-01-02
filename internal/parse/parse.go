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

// Parse reads one query. The error, if any, is a *diag.Error. This package reads
// the Hint of one that is unsupported-syntax, if it has one.
func Parse(sql string) (*ast.Query, error) { return WithFunctions(sql, nil) }

// WithFunctions is Parse for a caller that knows which functions run. refuse returns
// the error for the name of one that does not, or nil. The errors of this package
// then suggest no SQL that calls it. A call in sql itself is left to the caller.
func WithFunctions(sql string, refuse func(name ast.Ident) *diag.Error) (*ast.Query, error) {
	return WithColumns(sql, refuse, nil)
}

// WithColumns is WithFunctions for a caller that has read the input since. absent
// reports that no column has a name. A query is the same query with any columns,
// but one error is not: after IS, a word that is no column and is close to NULL
// was meant to be NULL, and the same word is a column to compare with if the
// input has it.
func WithColumns(sql string, refuse func(name ast.Ident) *diag.Error, absent func(name string) bool) (*ast.Query, error) {
	p, q, err := read(sql, known{refuse: refuse, absent: absent}, 0)
	if err != nil {
		return nil, p.settled(err)
	}
	return q, nil
}

// known is what the caller of this package has told it.
type known struct {
	// refuse is that of WithFunctions, and absent that of WithColumns.
	refuse func(name ast.Ident) *diag.Error
	absent func(name string) bool
}

// read is WithColumns with the hint as it was first made, and with the parser.
// nested is the field of the parser.
func read(sql string, told known, nested int) (*parser, *ast.Query, error) {
	p := &parser{sql: sql, known: told, nested: nested}
	var err error
	if p.tokens, err = lex(sql); err != nil {
		return p, nil, err
	}
	q, err := p.query()
	return p, q, err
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

	// inner counts the queries that the one being read stands inside.
	inner int
	// listsAt is the inner of the query of a Subquery that is being read, whose
	// FROM starts with an UNNEST, or 0.
	listsAt int
	// calls are the names of the functions that the query has called so far.
	calls []ast.Ident
	known
	// nested is 0 for the query that came in, and one more for each suggestion that
	// this one is a part of.
	nested int
	// undated is the error for a date without its quotes, once the query has one.
	undated *diag.Error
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
	if first := p.peek(); first.kind == tokEOF {
		return nil, diag.Errorf(diag.SQLSyntax, "the query is empty: a shell variable that is empty or not set leaves this").
			At(diag.Span{Length: len(p.sql)}).
			WithHint("select * from " + input)
	}
	q, err := p.selectQuery()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokSemicolon {
		p.next()
	}
	if rest := p.peek(); rest.kind != tokEOF {
		if startsStatement(rest) || rest.isOp("(") {
			return nil, cannot(rest.span, "run two queries at once", "run each query by itself")
		}
		return nil, p.unexpected(rest, "the end of the query")
	}
	return q, nil
}

// selectQuery reads one query: the queries of WITH, SELECT and FROM in either
// order, and the clauses after them. It stops in front of what ends the query:
// the end of the text, a semicolon, or the parenthesis that closes an inner one.
func (p *parser) selectQuery() (*ast.Query, error) {
	start := p.peek()
	q := &ast.Query{Text: p.sql}
	if start.is("with") {
		if err := p.with(q); err != nil {
			return nil, err
		}
	}
	first := p.peek()
	var err error
	switch {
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
	case p.inner > 0 || q.With != nil:
		if first.kind == tokWord && commands[strings.ToLower(first.text)] || startsStatement(first) {
			return nil, p.notASelect(first)
		}
		return nil, p.expected(first, "SELECT")
	default:
		return nil, p.notASelect(first)
	}
	if err == nil {
		err = p.clauses(q)
	}
	if err != nil {
		return nil, err
	}
	q.Span = p.since(start.span.Offset)
	return q, nil
}

// ends reports that t ends the query being read: the end of the text, a
// semicolon, or the parenthesis that closes an inner query.
func (p *parser) ends(t token) bool {
	return t.kind == tokEOF || t.kind == tokSemicolon || p.inner > 0 && t.isOp(")")
}

// selectList reads SELECT and its entries.
func (p *parser) selectList(q *ast.Query) error {
	word := p.next()
	if t := p.peek(); p.keywordAt("distinct") {
		if p.peekAt(1).is("on") {
			return cannot(t.span, "keep one row for each value (DISTINCT ON)",
				elsewhere+". The rows of each value are next to each other if the query sorts by it")
		}
		p.next()
		q.Distinct = true
	} else if p.keywordAt("all") {
		p.next()
	}
	if t := p.peek(); t.is("from") && !p.usedAsName(0) || p.ends(t) {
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
	case t.kind == tokNumber && len(q.Select) == 1 && isTop(q.Select[0]):
		// SQL Server and others.
		err := diag.Errorf(diag.SQLSyntax, "TOP is not SQL that DuckDB reads: LIMIT at the end of the query keeps the first rows, as in limit %s", t.text).At(p.since(q.Select[0].Span.Offset).Cover(t.span))
		top := q.Select[0].Span.Cover(t.span)
		if fixed, _, _ := p.mended(strings.TrimRight(p.sql[:top.Offset]+strings.TrimLeft(p.sql[top.End():], " \t\r\n"), " \t\r\n;") + " limit " + t.text); fixed != "" && !isCommand(fixed) {
			err.Hint = fixed
		}
		return err
	default:
		return p.unexpected(t, "a comma or FROM")
	}
}

// isTop reports whether item is the name top alone.
func isTop(item ast.SelectItem) bool {
	ref, ok := item.Expr.(*ast.ColumnRef)
	return ok && item.Alias == nil && len(ref.Path) == 1 && !ref.Path[0].Quoted && strings.EqualFold(ref.Path[0].Name, "top")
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
	if p.ends(t) {
		return true
	}
	if (t.is("union") || t.is("except") || t.is("intersect")) && p.peekAt(1).is("from") {
		// `select id from a union from b`: the second query starts with FROM.
		return true
	}
	word := strings.ToLower(t.text)
	_, read := clauseRank[word]
	return t.kind == tokWord && (read || laterClauses[word]) && !p.usedAsName(0)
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
			return diag.Errorf(diag.SQLSyntax, "EXCLUDE names %s twice: name it once", p.sql[column.Span.Offset:column.Span.End()]).At(column.Span)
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
		return cannot(t.span, "change a column inside * ("+strings.ToUpper(t.text)+")", columnByColumn)
	case t.is("as"), t.kind == tokQuoted, t.kind == tokWord && keyword.IsBareAlias(t.text):
		return cannot(star.Span.Cover(t.span), "give one alias to all the columns of *", columnByColumn)
	case t.isOp("::"), t.isOp("."), t.isOp("["), t.kind == tokOp && isOperator(t.text[0]), t.kind == tokWord && continuesExpr[strings.ToLower(t.text)]:
		return cannot(star.Span.Cover(t.span), "calculate with *", columnByColumn)
	}
	return nil
}

// columnByColumn is the advice for what DuckDB does to every column of a star.
const columnByColumn = "write the columns one by one, as in select id, lane as status"

// from reads FROM and the one table: a name, or a query in parentheses.
func (p *parser) from(q *ast.Query) error {
	p.next()
	name := p.peek()
	after := p.peekAt(1)
	switch {
	case name.kind == tokString:
		return p.file(name.span, name.text)
	case name.isOp("(") && p.queryAhead(1):
	case name.isOp("(") && after.isOp("(") && p.queryAhead(2):
		return cannot(name.span, "read a query in two pairs of parentheses", "write one pair, as in from (select id from "+input+")")
	case name.isOp("("):
		err := cannot(name.span, "read a table in parentheses", "write the table without them, as in from "+input)
		if isColumn(after) && p.peekAt(2).isOp(")") {
			err.Hint = p.rewrite(name.span.Cover(p.peekAt(2).span), after.text)
		}
		return err
	case opensRows(name, after) && p.listsAt == p.inner && p.inner > 0:
		return p.listTables(q)
	case name.is(jsonEach) && after.isOp("("):
		return cannot(name.span, "read a json_each as the first table of FROM", eachAfterInput)
	case name.is("unnest") && after.isOp("("):
		return cannot(name.span, "read an UNNEST as the first table of FROM", afterInput)
	case name.is("lateral"):
		return cannot(name.span, "run a query for each row (LATERAL)", elsewhere)
	case name.is("values") && after.isOp("("):
		return cannot(name.span, "read rows that the query itself has (VALUES)", "it reads JSON from standard input, which the query calls "+input)
	case name.isName() && after.isOp("(") && (name.kind == tokQuoted || keyword.IsFunction(name.text)):
		return p.tableFunction(name)
	case isColumn(name) && after.isOp(":"):
		err := cannot(name.span.Cover(after.span), "read the alias of a table in front of it", "write it after the table, as in from "+input+" as t")
		if table := p.peekAt(2); isColumn(table) {
			err.Hint = p.rewrite(name.span.Cover(table.span), table.text+" as "+p.sql[name.span.Offset:name.span.End()])
		}
		return err
	case !isColumn(name):
		if p.endsList() {
			return diag.Errorf(diag.SQLSyntax, "FROM names no table").
				At(name.span).
				WithHint(p.rewrite(diag.Span{Offset: p.end}, " "+input))
		}
		return p.unexpected(name, "the table "+input)
	}
	var table *ast.TableRef
	if name.isOp("(") {
		var err error
		if table, err = p.tableQuery(); err != nil {
			return err
		}
		q.From = table
	} else {
		p.next()
		table = &ast.TableRef{Name: name.ident()}
		q.From = table
		for p.acceptOp(".") {
			if t := p.peek(); !t.isName() {
				return p.expected(t, "a name after the dot")
			}
			table.Place = append(table.Place, p.next().ident())
		}
		if table.Place != nil && p.peek().isOp("(") {
			return cannot(p.since(name.span.Offset), "call a function as the table", readsInput)
		}
		if name, ok := fileName(table); ok {
			return p.file(p.since(table.Name.Span.Offset), name)
		}
	}

	as := p.accept("as")
	switch t := p.peek(); {
	case isColumn(t), as && t.kind == tokString:
		alias := p.next().ident()
		table.Alias = &alias
	case as:
		return p.unexpected(t, "a name after AS")
	}
	if table.Query != nil && table.Alias != nil && p.peek().isOp("(") {
		var err error
		if table.Columns, err = p.names(); err != nil {
			return err
		}
	}
	table.Span = p.since(name.span.Offset)
	return p.restOfFrom(q, table.Alias != nil)
}

// listTables reads the tables of the FROM of the query of a Subquery, which
// starts with an UNNEST of the row around it. The UNNEST is next.
func (p *parser) listTables(q *ast.Query) error {
	u, err := p.unnest(token{}, false, false)
	if err != nil {
		return err
	}
	q.Unnests = append(q.Unnests, u)
	return p.restOfFrom(q, false)
}

// restOfFrom reads the UNNESTs after the first table of FROM, and refuses what
// DuckDB has after them and this package does not read. aliased says that the
// first table has an alias, after which a parenthesis would rename its columns.
func (p *parser) restOfFrom(q *ast.Query, aliased bool) error {
	for {
		u, err := p.unnestTable()
		if err != nil {
			return err
		}
		if u == nil {
			break
		}
		q.Unnests = append(q.Unnests, u)
	}
	t := p.peek()
	word := strings.ToLower(t.text)
	switch {
	case t.kind == tokWord && joinWords[word]:
		return p.secondTable(t.span, "join tables (JOIN)")
	case t.is("tablesample"):
		return cannot(t.span, "take rows at random (TABLESAMPLE)", "limit 10 gives the first 10 rows")
	case t.is("pivot"), t.is("unpivot"):
		return cannot(t.span, "turn rows into columns or columns into rows ("+strings.ToUpper(word)+")", elsewhere)
	case t.is("at") && p.peekAt(1).isOp("("):
		return cannot(t.span, "read an older version of a table (AT)", readsInput)
	case t.isOp("(") && aliased:
		return cannot(t.span, "rename the columns of a table after its alias", "give each column its new name in the select list, as in select id as key")
	case p.acceptOp(",") && !p.endsList() && !p.peek().is("select"):
		return p.secondTable(p.peek().span, "read a second table in FROM")
	}
	return nil
}

// readsInput is the advice for a table that is not stdin.
const readsInput = "it reads the JSON on standard input, as in from " + input + " or from " + input + ".tasks"

// tableFunction is the error for a function as the table.
func (p *parser) tableFunction(name token) *diag.Error {
	const file = "open a file: it reads the JSON on standard input"
	word := strings.ToLower(name.text)
	switch arg := p.peekAt(2); {
	case strings.HasPrefix(word, "read_") && arg.kind == tokString:
		p.at++
		end := p.skipBrackets(0, "(")
		if end > 0 {
			return p.file(name.span.Cover(p.peekAt(end-1).span), arg.text)
		}
		return cannot(name.span, file, `quern "…" < file.json`)
	case word == jsonTree:
		return treeTable(name.span)
	}
	return cannot(name.span, "call a function as the table ("+word+")", readsInput)
}

// jsonTree is the table of DuckDB that has a row for every value at every depth
// of a JSON.
const jsonTree = "json_tree"

// treeTable is the error for json_tree as a table. It searches every depth,
// which stays with jq (docs/design.md), and what a reader wants of it is mostly
// the shape of the input.
func treeTable(at diag.Span) *diag.Error {
	return cannot(at, "look at every depth of a JSON (json_tree)",
		"quern --describe < input.json lists every place of the input with its type, and json_each opens one object, as in from "+input+", json_each(deps). For a search at every depth, use jq, whose .. does it, or DuckDB")
}

// secondTable is the error for the table at span, which is not the first one.
func (p *parser) secondTable(at diag.Span, what string) *diag.Error {
	if slices.ContainsFunc(p.tokens[p.at:], func(t token) bool { return t.is(jsonTree) }) {
		return treeTable(at)
	}
	return cannot(at, what, "it reads one input, which is one table. Use jq or DuckDB to put two together")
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

// decompressors are the commands that write a compressed file to standard
// output, by the end of its name. quern reads none of these forms itself.
var decompressors = map[string]string{
	".gz": "gzip -dc", ".zst": "zstd -dc", ".zstd": "zstd -dc", ".bz2": "bzip2 -dc", ".xz": "xz -dc",
}

// notJSON are the ends of the names of files that hold something else than JSON.
var notJSON = []string{".csv", ".tsv", ".parquet", ".xlsx", ".xls", ".duckdb", ".db", ".sqlite", ".avro", ".orc", ".arrow"}

// file is the error for a file as the table. The hint is a command, because the
// shell opens the file and not quern. It cannot open a URL or several files.
func (p *parser) file(at diag.Span, name string) *diag.Error {
	const what = "quern cannot open a file or a URL: it reads the JSON on standard input"
	err := diag.Errorf(diag.UnsupportedSyntax, what).At(at)
	if strings.Contains(name, "://") {
		err.Message += ", as in curl " + shellWord(name) + " | quern \"…\""
		return err
	}
	lowered := strings.ToLower(name)
	unpack := decompressors[lowered[max(strings.LastIndexByte(lowered, '.'), 0):]]
	if unpack != "" {
		lowered = lowered[:strings.LastIndexByte(lowered, '.')]
	}
	if dot := strings.LastIndexByte(lowered, '.'); dot >= 0 && slices.Contains(notJSON, lowered[dot:]) {
		err.Message = "quern cannot read " + name + ": it reads JSON, and only on standard input. For a file of another kind, use DuckDB"
		return err
	}
	sql, _, stop := p.mended(p.rewrite(at, input))
	run := func(query string) string {
		if unpack != "" {
			return unpack + " " + shellWord(name) + " | quern " + query
		}
		return "quern " + query + " < " + shellWord(name)
	}
	switch {
	case strings.ContainsAny(name, "*?["):
		err.Message += ". cat puts several files into one input: cat a.json b.json | quern \"…\""
		return err
	case sql == "" || isCommand(sql):
		err.Message += ", as in " + run("\"…\"") + afterThat(stop)
		return err
	}
	return err.WithHint(run(shellQuote(sql)))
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
	want := "WHERE, GROUP BY, ORDER BY, LIMIT or the end of the query"
	if q.From != nil {
		seen = append(seen, token{text: "from"})
	}
	for {
		t := p.peek()
		if p.ends(t) {
			return nil
		}
		word := strings.ToLower(t.text)
		rank, ok := clauseRank[word]
		switch {
		case t.kind == tokWord && laterClauses[word]:
			return p.laterClause(t)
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
		case "where", "having":
			want = "an operator, AND, OR or the next clause"
		case "group":
			want = "a comma or the next clause"
			if q.GroupByAll {
				want = "the next clause"
			}
		case "order":
			want = "a comma, ASC, DESC or the next clause"
			if _, all := q.OrderBy[0].Expr.(*ast.Star); all {
				want = "ASC, DESC or the next clause"
			}
		default:
			want = "the next clause or the end of the query"
		}
	}
}

// clauseName returns the clause that starts with word as a message names it.
func clauseName(word string) string {
	if strings.EqualFold(word, "order") || strings.EqualFold(word, "group") {
		return strings.ToUpper(word) + " BY"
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
	case "group":
		err = p.groupBy(q)
		q.Grouping = p.since(start)
	case "having":
		q.Having, err = p.expr()
	case "order":
		err = p.orderBy(q)
	case "limit":
		if p.allAt() {
			p.next()
			return nil
		}
		if t := p.peekAt(1); p.peek().kind == tokNumber && t.isOp("%") {
			return cannot(t.span, "take a percentage of the rows (LIMIT)", "limit takes a number of rows, as in limit 10. The line \"rows:\" on stderr has the number of all of them")
		}
		q.Limit, err = p.expr()
		if err != nil {
			return err
		}
		if t := p.peek(); t.is("percent") {
			return cannot(t.span, "take a percentage of the rows (LIMIT)", "limit takes a number of rows, as in limit 10. The line \"rows:\" on stderr has the number of all of them")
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
	if t := p.peek(); p.allAt() {
		return p.orderByAll(q, t)
	}
	var err error
	q.OrderBy, err = p.orderItems(true)
	return err
}

// orderByAll reads ORDER BY ALL, whose ALL is next, and its direction. As in
// DuckDB, nothing can stand beside it.
func (p *parser) orderByAll(q *ast.Query, all token) error {
	p.next()
	item := ast.OrderItem{Expr: &ast.Star{Span: all.span}}
	if err := p.direction(&item); err != nil {
		return err
	}
	item.Span = p.since(all.span.Offset)
	q.OrderBy = []ast.OrderItem{item}
	if t := p.peek(); t.isOp(",") {
		return diag.Errorf(diag.SQLSyntax, "ORDER BY ALL sorts by every column of the result, so nothing can stand beside it: sort by all of them, or name each one").At(t.span)
	}
	return nil
}

// orderItems reads the entries of an ORDER BY, whose BY is already read. ofQuery
// says that it is the one of the query, and not one inside a call.
func (p *parser) orderItems(ofQuery bool) ([]ast.OrderItem, error) {
	var items []ast.OrderItem
	for {
		start := p.peek().span.Offset
		x, err := p.expr()
		if err != nil {
			return nil, err
		}
		item := ast.OrderItem{Expr: x}
		if err := p.direction(&item); err != nil {
			return nil, err
		}
		item.Span = p.since(start)
		items = append(items, item)
		if !p.acceptOp(",") || ofQuery && p.endsList() {
			return items, nil
		}
	}
}

// direction reads what follows the expression of an entry of ORDER BY: ASC or
// DESC, and NULLS FIRST or NULLS LAST.
func (p *parser) direction(item *ast.OrderItem) error {
	switch t := p.peek(); {
	case t.is("desc"), t.is("descending"):
		item.Desc = true
		p.next()
	case t.is("asc"), t.is("ascending"):
		item.Asc = true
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
	return nil
}

// groupBy reads the entries of GROUP BY, or its ALL.
func (p *parser) groupBy(q *ast.Query) error {
	if t := p.peek(); !p.accept("by") {
		return p.unexpected(t, "BY after GROUP")
	}
	if p.allAt() {
		p.next()
		q.GroupByAll = true
		return nil
	}
	for {
		const severalWays = "group in one way in each run"
		switch t, after := p.peek(), p.peekAt(1); {
		case (t.is("rollup") || t.is("cube")) && after.isOp("("):
			return cannot(t.span, "group rows in several ways at once ("+strings.ToUpper(t.text)+")", severalWays)
		case t.is("grouping") && after.is("sets"):
			return cannot(t.span.Cover(after.span), "group rows in several ways at once (GROUPING SETS)", severalWays)
		}
		x, err := p.expr()
		if err != nil {
			return err
		}
		q.GroupBy = append(q.GroupBy, x)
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
