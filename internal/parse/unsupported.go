package parse

import (
	"errors"
	"math"
	"regexp"
	"strings"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/hint"
	"github.com/akira-toriyama/quern/internal/keyword"
)

// input is the table that the hints name. The parser accepts any other name;
// package bind refuses it.
const input = "stdin"

// clauseRank holds the clauses this package reads. A clause goes before the
// ones of a higher rank. OFFSET and LIMIT may stand in either order.
var clauseRank = map[string]int{"from": 0, "where": 1, "group": 2, "having": 3, "order": 4, "limit": 5, "offset": 5}

// laterClauses are the first words of the clauses that this package does not
// read: laterClause has their errors.
var laterClauses = words("window qualify using union except intersect fetch")

// joinWords are the words that can start a join.
var joinWords = words("join left right full inner cross natural positional asof semi anti")

// queries are the words that start a query. VALUES is one more, but it is also
// a name.
var queries = words("select with from table describe desc show summarize pivot pivot_wider pivot_longer unpivot")

// commands are the words that start a statement that is not a query.
var commands = words(`
abort alter analyse analyze attach begin call checkpoint comment commit connect copy create
deallocate delete destroy detach disconnect drop end execute explain export force import insert
install load merge pragma prepare register reset rollback set start truncate update use vacuum
`)

// continuesExpr are the words that go on with the expression in front of them.
var continuesExpr = words("and or is isnull notnull not in like ilike between glob similar collate at")

// typeNames are the names that duckdb_types() lists in DuckDB 2.0.1, without
// the two of more than one word. Each can stand in front of a string:
// `date '2026-12-16'`.
var typeNames = words(`
array bigint bignum binary bit bitstring blob bool boolean bpchar bytea char date datetime dec
decimal double enum float float4 float8 geometry guid hugeint int int1 int128 int16 int2 int32 int4
int64 int8 integer integral interval json list logical long map null numeric nvarchar oid
parquet_variant real row short signed smallint string struct text time time_ns timestamp
timestamp_ms timestamp_ns timestamp_s timestamp_us timestamptz timestamptz_ns timetz tinyint tuple
type ubigint uhugeint uint128 uint16 uint32 uint64 uint8 uinteger union usmallint utinyint uuid
varbinary varchar variant varint character national nchar setof
`)

// operators are the ones of duckdb_functions() in DuckDB 2.0.1 that this
// package does not read, and the marks of its grammar that work like one, with
// what they do.
var operators = map[string]string{
	"+": "calculate (+)", "-": "calculate (-)", "*": "calculate (*)", "/": "calculate (/)",
	"//": "calculate (//)", "%": "calculate (%)", "^": "calculate (^)", "**": "calculate (**)",
	"&": "calculate with bits (&)", "|": "calculate with bits (|)", "<<": "calculate with bits (<<)", ">>": "calculate with bits (>>)",
	"@": "calculate (@)", "!": "calculate (!)",
	"||": "join texts with ||",
	"->": "read a value with ->", "->>": "read a value with ->>",
	"&&": "test whether two lists overlap (&&)", "@>": "test whether a list holds all of another (@>)",
	"<@": "test whether a list holds all of another (<@)", "^@": "test how a text starts with ^@",
	"<->": "calculate a distance (<->)", "<=>": "calculate a distance (<=>)",
	"~~": "read ~~", "!~~": "read !~~", "~~*": "read ~~*", "!~~*": "read !~~*", "~~~": "match with ~~~ (GLOB)",
	"~": "match a regular expression with ~", "~*": "match a regular expression with ~*",
	"!~": "match a regular expression with !~", "!~*": "match a regular expression with !~*",
	":=": "name an argument (:=)", "=>": "name an argument (=>)",
}

// likeSigns are the operators that are another spelling of LIKE.
var likeSigns = map[string]string{"~~": "like", "!~~": "not like", "~~*": "ilike", "!~~*": "not ilike"}

// ownSyntax are the constructs that look like a call and take more than
// arguments between their parentheses: what they do, and what to do instead.
var ownSyntax = map[string][2]string{
	"exists":  {"run a query inside a query (EXISTS)", insideAnother},
	"extract": {"take a part out of a date (EXTRACT)", datePart}, "position": {"find the place of a part of a text (POSITION)", "contains(text, part) tells whether the text has it"},
	"overlay": {"write over a part of a text (OVERLAY)", "replace(text, part, new) puts a text in place of another"},
	"row":     {"make a row of values (ROW)", rowOfValues}, "grouping": {"tell apart the ways in which ROLLUP groups (GROUPING)", elsewhere}, "grouping_id": {"tell apart the ways in which ROLLUP groups (GROUPING_ID)", elsewhere},
	"columns":  {"choose columns by a pattern (COLUMNS)", "write the columns one by one. select * from stdin limit 1 shows their names"},
	"interval": {"calculate with a length of time (INTERVAL)", timeSpan}, "struct": {"make an object (STRUCT)", makeJSON}, "tuple": {"make an object (TUPLE)", makeJSON}, "union": {"make a value of the type UNION", elsewhere},
	"operator": {"name an operator (OPERATOR)", "write the operator alone, as in a = b"}, "array": {"make a list (ARRAY)", makeList}, "unpack": {"spread a list over several arguments (UNPACK)", "write the arguments one by one"},
}

// What to do instead, for more than one construct.
const (
	insideAnother = innerFirst + ". If it needs the row of the outer one, " + listsOfTheRow
	// listsOfTheRow is the advice for a query inside an expression that needs the
	// row of the outer one.
	listsOfTheRow = "quern runs one that reads the lists of that row, as in exists (select 1 from unnest(tags) as t where t = 'a'). For anything else, " + elsewhere
	innerFirst    = "run the inner query first, and write its result into the outer one, as in id in ('a', 'b')"
	datePart      = "date_part('year', due) takes the same part, and year(due) is another way to write it"
	rowOfValues   = "compare the columns one by one, as in id = 'a' and lane = 'ready'"
	timeSpan      = "write the date itself, as in due < '2026-12-31'"
	makeJSON      = "print the values as columns, or use jq to build JSON"
	makeList      = "in ('a', 'b') compares with several values, and 'a' = any(tags) looks into a list. For the rest, " + elsewhere
	aroundIt      = elsewhere + ". The rows of a group are next to each other if the query sorts by it"
	withLambda    = "list_filter(labels, lambda x: x.name = 'bug') keeps the elements of a list that the condition after LAMBDA holds for, and list_transform(labels, lambda x: x.name) takes a value from each"
)

// afterCall are the constructs that can follow the closing parenthesis of a
// call.
var afterCall = map[string][2]string{
	"over":   {"compare a row with the rows around it (OVER)", aroundIt},
	"within": {"sort the rows of a group after the call (WITHIN GROUP)", "write the ORDER BY inside the call, as in list(id order by due)"}, "export_state": {"keep the state of an aggregate (EXPORT_STATE)", elsewhere},
}

func words(list string) map[string]bool {
	m := map[string]bool{}
	for word := range strings.FieldsSeq(list) {
		m[word] = true
	}
	return m
}

func startsStatement(t token) bool {
	word := strings.ToLower(t.text)
	return t.kind == tokWord && (queries[word] || commands[word] || word == "values")
}

// queryAhead reports that a query starts n tokens ahead. It is asked after an
// opening parenthesis, where values can be a column, and so can the other words
// of queries where usedAsName says so: (from). SELECT starts a query before
// anything but what goes on with a value (keywordBefore), even before FROM, as in
// `(select from stdin)`, whose list is missing. DuckDB reads DESC, DESCRIBE and
// SHOW alone as a query that lists the tables: (desc).
func (p *parser) queryAhead(n int) bool {
	t, word := p.peekAt(n), strings.ToLower(p.peekAt(n).text)
	switch {
	case t.kind != tokWord:
		return false
	case word == "values":
		return p.peekAt(n + 1).isOp("(")
	case word == "select":
		return p.keywordBefore(n + 1)
	case wholeQueries[word] && p.peekAt(n+1).isOp(")"):
		return true
	}
	return queries[word] && !p.usedAsName(n)
}

// wholeQueries are the words of queries that are a whole query by themselves.
var wholeQueries = words("desc describe show")

// notASelect is the error for a statement that starts with anything but SELECT
// or FROM.
func (p *parser) notASelect(first token) error {
	word := strings.ToLower(first.text)
	switch after := p.peekAt(1); {
	case first.kind == tokWord && commands[word]:
		return diag.Errorf(diag.UnsupportedSyntax, "quern cannot run %s: it only reads, and a query starts with SELECT", strings.ToUpper(word)).At(first.span)
	case startsStatement(first):
		return p.otherQuery(first)
	case first.isOp("(") && (p.queryAhead(1) || after.isOp("(")):
		err := cannot(first.span, "read a query in parentheses", "write it without them")
		if end := p.skipBrackets(0, "("); end > 0 && (p.peekAt(end).kind == tokEOF || p.peekAt(end).kind == tokSemicolon) {
			err.Hint = p.text(1, end-1)
		}
		return err
	default:
		if err := p.withoutSelect(first); err != nil {
			return err
		}
		err := diag.Errorf(diag.SQLSyntax, "a query starts with SELECT, not with %s", p.quote(first)).At(first.span)
		if first.isOp(".") {
			err.Message += ": quern reads SQL and not a filter of jq, as in select id from stdin where id = 'a'"
		}
		if isColumn(first) && (after.isOp(",") || after.is("from")) || first.isOp("*") {
			return err.WithHint(p.rewrite(diag.Span{Offset: first.span.Offset}, "select "))
		}
		if first.kind == tokWord && hint.OneSlip(strings.ToLower(first.text), "select") {
			if fixed, _, _ := p.mended(p.rewrite(first.span, "select")); fixed != "" && !isCommand(fixed) {
				return err.WithHint(fixed)
			}
		}
		return err
	}
}

// withoutSelect is the error for a select list alone, which DuckDB runs: `1 + 1`
// is `select 1 + 1`, and a name is a table. It is nil if the query is none.
func (p *parser) withoutSelect(first token) error {
	depth := 0
	for i, t := range p.tokens {
		switch {
		case t.isOp("("):
			depth++
		case t.isOp(")"):
			depth--
		case t.is("from") && depth == 0 && !p.tokens[max(i-1, 0)].is("distinct"):
			// This is no select list alone, but a query whose SELECT is missing or
			// misspelled.
			return nil
		}
	}
	items, err := p.selectItems()
	unsupported := cannot(first.span, "read a query without SELECT", "write SELECT in front").
		WithHint(p.rewrite(diag.Span{Offset: first.span.Offset}, "select "))
	if err != nil {
		if de, ok := errors.AsType[*diag.Error](err); ok && de.Kind == diag.UnsupportedSyntax {
			return unsupported
		}
		return nil
	}
	if t := p.peek(); t.kind != tokEOF && t.kind != tokSemicolon {
		return nil
	}
	if _, ok := items[0].Expr.(*ast.ColumnRef); ok && len(items) == 1 && items[0].Alias == nil {
		unsupported.Hint = p.rewrite(diag.Span{Offset: first.span.Offset}, "select * from ")
	}
	return unsupported
}

// quote returns the token as the query has it, in a form that a message can
// hold.
func (p *parser) quote(t token) string {
	const most = 40
	text := p.sql[t.span.Offset:t.span.End()]
	if runes := []rune(text); len(runes) > most {
		text = string(runes[:most]) + "…"
	}
	return "`" + text + "`"
}

// unexpected is the error for a token that nothing the parser reads allows at
// its place, which is after an expression or a name. want says what would be
// right there.
func (p *parser) unexpected(t token, want string) error {
	if err := p.operatorError(t); err != nil {
		return err
	}
	return p.expected(t, want)
}

// expected is the error for the token t where want should stand. The message has
// the part of the query in front of t, as it arrived: a shell can have changed it
// on the way.
func (p *parser) expected(t token, want string) error {
	at, after := p.indexOf(t), ""
	if at > 0 && !strings.Contains(want, " after ") {
		after = " after " + p.arrived(at)
	}
	if t.isOp(`\`) {
		return p.backslash(t, at)
	}
	var err *diag.Error
	if t.kind == tokEOF {
		err = diag.Errorf(diag.SQLSyntax, "the query ends%s: expected %s", after, want).At(t.span)
	} else {
		err = diag.Errorf(diag.SQLSyntax, "expected %s%s, found %s", want, after, p.quote(t)).At(t.span)
	}
	if word, meant, fixed := p.misspelled(at); len(meant) > 0 {
		err.Message += ". " + p.quote(word) + " is close to " + strings.Join(meant, " and ")
		err.Hint = fixed
		return err
	}
	if want == operand && at > 0 && (t.kind == tokEOF || t.kind == tokSemicolon || t.isOp(")") || t.kind == tokWord && endsOperand[strings.ToLower(t.text)]) {
		err.Message += ". A shell variable that is empty or not set leaves a query like this"
	}
	return err
}

// operand is what an expression starts with, in a message.
const operand = "a column or a value"

// endsOperand are the words that stand after a value, and never where one starts.
var endsOperand = words("and or order limit offset group having from where as")

// indexOf returns the place of the token t among the tokens, or -1.
func (p *parser) indexOf(t token) int {
	for i := min(p.at, len(p.tokens)-1); i >= 0 && i < len(p.tokens); i++ {
		if p.tokens[i].span == t.span && p.tokens[i].kind == t.kind {
			return i
		}
	}
	return -1
}

// arrived returns the two tokens in front of the token at at as the query has
// them, in a form that a message can hold.
func (p *parser) arrived(at int) string {
	const most = 40
	text := p.sql[p.tokens[max(at-2, 0)].span.Offset:p.tokens[at-1].span.End()]
	if runes := []rune(text); len(runes) > most {
		text = "…" + string(runes[len(runes)-most:])
	}
	return "`" + text + "`"
}

// spelled are the words that a query is made of. A name that is one slip of the
// keyboard away from one of them, where the query stops, was probably meant to
// be it.
var spelled = []string{"select", "from", "where", "order", "limit", "offset", "and", "not", "like", "ilike", "between", "asc", "desc", "exclude", "null"}

// misspelled looks for a word of the query that is close to a keyword: the token
// in front of the one at at, which the parser has read as a name, and then the
// one at at, where the query stops. It returns the word, and what slipOf says of
// it. Of the two, it is the one with which the query is read further.
func (p *parser) misspelled(at int) (word token, meant []string, fixed string) {
	furthest := 0
	for _, i := range []int{at - 1, at} {
		if i < 0 || i >= len(p.tokens) {
			continue
		}
		if near, sql, reach := p.slipOf(p.tokens[i], spelled); len(near) > 0 && reach > furthest {
			word, meant, fixed, furthest = p.tokens[i], near, sql, reach
		}
	}
	return word, meant, fixed
}

// wholeQuery is the reach of a word with which the query is read to its end.
const wholeQuery = math.MaxInt

// slipOf returns the keywords, in upper case, that the name word is one slip of
// the keyboard away from, and with which this package reads the query. fixed is
// the query with the keyword, and "" if there is more than one: `dsc` is as
// close to ASC as to DESC, and the two give other results. A word of one or two
// letters is close to too many others.
//
// reach is wholeQuery then. If the query is read with none of them, the query
// has one more mistake after this one, and a reader who corrects the word finds
// that one next: meant are the keywords with which the query gets furthest past
// the word, reach is the offset in the query where it then stops, and fixed is
// "".
func (p *parser) slipOf(word token, keywords []string) (meant []string, fixed string, reach int) {
	text := strings.ToLower(word.text)
	if word.kind != tokWord || len(text) < 3 || keyword.Lookup(text) != 0 {
		return nil, "", 0
	}
	var further []string
	for _, k := range keywords {
		if !hint.OneSlip(text, k) {
			continue
		}
		with := p.rewrite(word.span, k)
		if sql, _, _ := p.mended(with); sql != "" && !isCommand(sql) {
			meant, fixed = append(meant, strings.ToUpper(k)), sql
			continue
		}
		// The offset in with, as one in the query.
		stops := p.stops(with) - len(k) + word.span.Length
		switch {
		case len(meant) > 0 || stops < word.span.End() || stops < reach:
		case stops > reach:
			further, reach = []string{strings.ToUpper(k)}, stops
		default:
			further = append(further, strings.ToUpper(k))
		}
	}
	switch len(meant) {
	case 0:
		return further, "", reach
	case 1:
		return meant, fixed, wholeQuery
	}
	return meant, "", wholeQuery
}

// backslash is the error for a \ outside a string, the token t at at. SQL has
// none there. bash puts one in front of a ! inside double quotes, and leaves the
// one that a query in single quotes has in front of a quote.
func (p *parser) backslash(t token, at int) error {
	next := p.tokens[min(at+1, len(p.tokens)-1)]
	adjacent := at >= 0 && next.span.Offset == t.span.End()
	switch {
	case adjacent && next.isOp("!="):
		return diag.Errorf(diag.SQLSyntax, "the query arrived with a \\ in front of !=, which bash puts there when the query is in double quotes: write <>, which means the same").
			At(t.span.Cover(next.span)).
			WithHint(p.rewrite(t.span.Cover(next.span), "<>"))
	case adjacent && next.kind == tokOp && strings.HasPrefix(next.text, "!"):
		return diag.Errorf(diag.SQLSyntax, "the query arrived with a \\ in front of %s, which bash puts there when the query is in double quotes: put the query in single quotes, or write NOT", next.text).
			At(t.span.Cover(next.span))
	}
	return diag.Errorf(diag.SQLSyntax, "the query arrived with a \\ %s, and SQL has none outside a text: the shell left it there, so write the query without it",
		strings.TrimPrefix(p.around(at), " ")).At(t.span)
}

// around says where the token at at stands: after the two tokens in front of it.
func (p *parser) around(at int) string {
	if at <= 0 {
		return "at its start"
	}
	return "after " + p.arrived(at)
}

// operatorError is the error for an operator that DuckDB has and this package
// does not read, or that DuckDB does not have. It is nil for any other token.
func (p *parser) operatorError(t token) error {
	if t.is("operator") && p.peekAt(1).isOp("(") {
		return cannot(t.span, ownSyntax["operator"][0], ownSyntax["operator"][1])
	}
	if t.kind != tokOp {
		return nil
	}
	if what := operators[t.text]; what != "" {
		return p.unreadOperator(t, what)
	}
	if !isOperator(t.text[0]) || comparisons[t.text] != 0 {
		return nil
	}
	err := diag.Errorf(diag.SQLSyntax, "there is no operator %s", t.text).At(t.span)
	if fixed := knownOperator(t.text); fixed != "" {
		return err.WithHint(p.rewrite(t.span, fixed))
	}
	return err
}

// knownOperator returns what an operator that does not exist was meant to be,
// or "". A sign belongs to the number after it: SQL reads the `!=-` of `n!=-1`
// as one operator.
func knownOperator(op string) string {
	switch op {
	case "===":
		return "="
	case "!==":
		return "!="
	}
	for _, sign := range []string{"-", "+"} {
		if rest, ok := strings.CutSuffix(op, sign); ok && (comparisons[rest] != 0 || operators[rest] != "") {
			return rest + " " + sign
		}
	}
	return ""
}

// A keyword is a name that lacks its quotes where what follows it can only
// follow a value, and the keyword does not take it after it. Where a value has
// to be, no keyword takes anything, and followsValue is the test, for the error
// that asks for the quotes. Where the keyword can stand, usedAsName,
// keywordBefore, allAt, quantifierAhead and negated are it, each with what its
// keywords take.

// followsValue reports that the token n ahead can follow a value: it ends the
// value in front of it (endsAt), goes on with it (goesOn), or goes on with it and
// can also start one (bothWaysAt). A keyword that stands where a value has to be
// is a name before such a token, as at in `order by at nulls first`. A name is
// no such token: in `select at x from stdin`, x is an alias, but many keywords
// take a name after them, as FROM does.
func (p *parser) followsValue(n int) bool {
	return p.bothWaysAt(n) || p.endsAt(n) || p.goesOn(n)
}

// bothWaysAt reports that the token n ahead can start a value and can also go on
// with the value in front of it: a mark of bothWays, the NOT of NOT NULL or of
// NOT BETWEEN, which is also NOT in front of NULL or of a column named between,
// as in `where not not null` and `where not not between`, or BETWEEN or ESCAPE,
// which can be a column too (columnOperator). So a keyword that takes no value
// is a name before them, whatever follows them, as at is in `where at between
// -1 and 1`. After a keyword that takes a value, goesOn tells which they are.
func (p *parser) bothWaysAt(n int) bool {
	t, after := p.peekAt(n), p.peekAt(n+1)
	return t.kind == tokOp && bothWays[t.text] || t.is("not") && (after.is("null") || after.is("between")) || columnOperator(t)
}

// columnOperator reports that t is BETWEEN or ESCAPE, the words that go on with
// a value and can be a column without quotes, as in `where not between`.
func columnOperator(t token) bool {
	word := strings.ToLower(t.text)
	return t.kind == tokWord && isColumn(t) && (continuesExpr[word] || word == "escape")
}

// usedAsName reports that the word n tokens ahead, a keyword that can be no
// name without quotes, is a name at a place where the keyword can stand: what
// follows it can follow a value (followsValue), and the keyword does not take it
// after it, as FROM takes a name, BOTH takes FROM, and CASE takes the WHEN that
// follows it (whenAhead), as in `case if + 1 when 2 then 'two' end`. The places
// that read a keyword followed by one of the words of endsValue, as `select from
// stdin` and `is distinct from 1` are, read it before they ask.
func (p *parser) usedAsName(n int) bool {
	word, after := strings.ToLower(p.peekAt(n).text), p.peekAt(n+1)
	switch {
	case takesName[word] && isColumn(after), trimSides[word] && after.is("from"), word == "case" && p.whenAhead(n):
		return false
	case p.bothWaysAt(n+1) && valueAfter[word], trimSides[word] && columnOperator(after):
		// The value after the keyword starts with the mark. It goes on after the
		// brackets, as the condition of `where [x for x in tags] = tags` does.
		// Where it ends there, the brackets are a part of a name, as in `select
		// id, where[1] from stdin`. BETWEEN and ESCAPE start it where they do not
		// go on with the keyword (goesOn), as in `where between = 2`, and make the
		// keyword a name before a value, as in `select case between 1 and 2 from
		// stdin`. So do they after BOTH, LEADING and TRAILING, which take the
		// characters that TRIM takes off, as in `trim(leading escape from s)`.
		// Those are a text, which starts with no mark: before one, the keyword is
		// a name, as in `coalesce(both - 1)`.
		return after.isOp("[") && p.endsAt(p.closes(p.at+n+1)-p.at+1) || p.goesOn(n+1)
	}
	return p.followsValue(n + 1)
}

// whenAhead reports that a WHEN follows the CASE n tokens ahead, before what
// ends the expression: a comma, a closing bracket, the end of the query, or a
// word of endsValue that can be no name, as THEN and FROM are. A WHEN inside
// brackets, or of a CASE that comes after, is none. WHEN stands only in a CASE,
// so the CASE is the keyword, whatever its value starts with, as in `case not
// between when true then 1 end`. Where no WHEN follows, what follows CASE tells,
// as in `order by case nulls first`.
func (p *parser) whenAhead(n int) bool {
	depth, cases := 0, 0
	for i := n + 1; ; i++ {
		t := p.peekAt(i)
		word := strings.ToLower(t.text)
		switch {
		case t.kind == tokEOF, t.kind == tokSemicolon:
			return false
		case t.isOp("("), t.isOp("["):
			depth++
		case t.isOp(")"), t.isOp("]"):
			if depth == 0 {
				return false
			}
			depth--
		case depth > 0 || t.kind != tokWord && !t.isOp(","):
		case word == "case":
			cases++
		case word == "end" && cases > 0:
			cases--
		case cases > 0:
		case word == "when":
			return true
		case t.isOp(","), endsValue[word] && !isColumn(t):
			return false
		}
	}
}

// valueAfter are the keywords that a value follows which can start with what
// bothWaysAt reports: the [ of a list, as in `where [x for x in tags] = tags`,
// or the - of a number, as in `having -count(*) < -2`. LIMIT and OFFSET are not
// among them: their count starts with no list and no sign in a query that anyone
// writes, and limit and offset are keys of many inputs, as in `select id,
// offset[1] = 0 from stdin`.
var valueAfter = words("where having qualify case")

// takesName are the keywords that a name follows, as a table follows FROM and a
// parameter follows LAMBDA. A word of endsAt that can be a name is one after
// them: `from nulls first` reads the table nulls, whose alias is first.
var takesName = words("from table with window for desc describe show summarize pivot pivot_wider pivot_longer unpivot lambda")

// trimSides are the keywords that FROM follows in TRIM: `trim(both from s)` trims
// s.
var trimSides = words("both leading trailing")

// bothWays are the marks that can start a value and can also go on with the
// value in front of them: `[1]` and `tags[1]`, `-n` and `n - 1`. The * of
// `select *` and of `count(*)` is no value, and a ! in front of one calls a
// function that DuckDB does not have, so both go on with a value (goesOn).
var bothWays = words("[ - + ~")

// endsValue are the words that end a value, as the next clause does. NULLS,
// IGNORE and RESPECT end one only before the words that they take: endsAt has
// them.
var endsValue = words(`
as asc ascending desc descending for if then else end
from where group having qualify window order limit offset fetch union except intersect using
`)

// notBefore are the words in front of which NOT goes on with the value before
// it, as in `at not in (1)`. In front of any other word but NULL and BETWEEN,
// NOT starts a value. In front of those it does both (bothWaysAt).
var notBefore = words("in like ilike glob similar between")

// endsAt reports that the token n ahead ends the value in front of it: the end
// of the query, a comma, a closing bracket, or a word of endsValue.
func (p *parser) endsAt(n int) bool {
	t, word := p.peekAt(n), strings.ToLower(p.peekAt(n).text)
	switch {
	case t.kind == tokEOF, t.kind == tokSemicolon, t.isOp(","), t.isOp(")"), t.isOp("]"):
		return true
	case t.kind != tokWord:
		return false
	case word == "nulls":
		return p.peekAt(n+1).is("first") || p.peekAt(n+1).is("last")
	case word == "ignore" || word == "respect":
		return p.peekAt(n + 1).is("nulls")
	}
	return endsValue[word]
}

// goesOn reports that the token n ahead goes on with the value in front of it,
// and that no value starts with it: an operator, a test such as IS NULL, or the
// . and :: after a value. What bothWaysAt reports also starts a value, and the
// => of a named argument follows a name, so they are left out, but for BETWEEN
// and ESCAPE before a value.
func (p *parser) goesOn(n int) bool {
	t, word := p.peekAt(n), strings.ToLower(p.peekAt(n).text)
	switch {
	case t.kind == tokOp:
		// A \ is what bash leaves in front of a !, as in `order \!= 1`. The : ends
		// the first place of a slice: tags[at:2].
		if bothWays[t.text] || t.text == "@" || t.text == "=>" {
			return false
		}
		return t.text == "." || t.text == "::" || t.text == ":" || t.text == `\` || isOperator(t.text[0])
	case t.kind != tokWord:
		return false
	case columnOperator(t):
		// After a keyword that takes a value, BETWEEN and ESCAPE are a column
		// before what follows a value, as DuckDB reads `where not between`,
		// `count(distinct escape)` and `where not between - 1 > 0`, and before a
		// value, they go on with the word in front of them, which is then a name,
		// as in `count(distinct between 1 and 2)`.
		return !p.followsValue(n + 1)
	case word == "not":
		// In front of BETWEEN, NOT goes on where BETWEEN does, as in `count(distinct
		// not between 1 and 2)`, and elsewhere stands in front of a column named
		// between, as in `where not not between`.
		after := p.peekAt(n + 1)
		return after.kind == tokWord && notBefore[strings.ToLower(after.text)] && (!columnOperator(after) || p.goesOn(n+1))
	case word == "at":
		return p.peekAt(n + 1).is("time")
	case word == "isnull" || word == "notnull":
		// Before a ( it calls a function of that name, as DuckDB reads `not
		// isnull(n)`, which has no such function.
		return !p.peekAt(n + 1).isOp("(")
	}
	return continuesExpr[word] || word == "escape"
}

// allAt reports that ALL is next, and that it is the keyword of ORDER BY ALL,
// GROUP BY ALL or LIMIT ALL. No value follows that keyword, but what ends one
// does, as in `order by all desc`. So ALL is a name before what goes on with a
// value, what bothWaysAt reports included, as in `order by all + 1` and `group
// by all[1]`.
func (p *parser) allAt() bool {
	return p.peek().is("all") && (p.endsAt(1) || !p.followsValue(1))
}

// keywordAt reports that the next token is word, and that it is the keyword
// (keywordBefore).
func (p *parser) keywordAt(word string) bool {
	return p.peek().is(word) && p.keywordBefore(1)
}

// keywordBefore reports that the token n ahead leaves the word in front of it
// the keyword, where the word is one that DuckDB reads in front of values: ALL
// and DISTINCT in front of the values of SELECT or of a call, and SELECT at the
// start of a query in parentheses. A value that follows such a keyword can start
// with what bothWaysAt reports, as in `count(all -n)`, and a * follows it, as in
// `select distinct *`. What ends a value follows it where the values are
// missing, as a shell variable that is empty leaves them in `select distinct
// $columns from stdin`: the error says so. So the word is a name only before
// what goes on with a value, as in `select distinct = 1`.
func (p *parser) keywordBefore(n int) bool {
	return p.peekAt(n).isOp("*") || !p.goesOn(n)
}

// noOperand is the error for a token that no expression starts with.
func (p *parser) noOperand(t token) error {
	const want = operand
	switch after := p.peekAt(1); {
	case t.isOp("!"):
		return diag.Errorf(diag.SQLSyntax, "there is no operator ! in front of a value: write NOT").
			At(t.span).
			WithHint(p.rewrite(t.span, "not "))
	case t.isOp(".") && after.isName() && t.span.End() == after.span.Offset:
		return diag.Errorf(diag.SQLSyntax, "a column has no dot in front of it").
			At(t.span).
			WithHint(p.rewrite(t.span, ""))
	case t.isOp("?"), t.isOp("$"):
		at := t.span
		if (after.kind == tokWord || after.kind == tokNumber) && after.span.Offset == at.End() {
			at = at.Cover(after.span)
		}
		return diag.Errorf(diag.SQLSyntax, "a parameter (%s) has no value: write the value itself", p.sql[at.Offset:at.End()]).At(at)
	case t.is("not") && !p.goesOn(1):
		return diag.Errorf(diag.SQLSyntax, "NOT needs parentheses here: (not …)").At(t.span)
	case t.kind == tokWord:
		word := strings.ToLower(t.text)
		// No value starts with this word, and the keyword has no place where a
		// value has to be, so it takes nothing after it here: a [ goes on with it
		// even after WHERE, as in `where limit[1] > 0`, and so does the NULLS of
		// `order by desc nulls first`.
		if keyword.Lookup(word) != 0 && p.followsValue(1) {
			return diag.Errorf(diag.SQLSyntax, "%s is a keyword: a column with this name needs double quotes", strings.ToUpper(word)).
				At(t.span).
				WithHint(p.rewrite(t.span, `"`+t.text+`"`))
		}
	}
	return p.expected(t, want)
}

// otherQuery is the error for a statement that reads and is no SELECT.
func (p *parser) otherQuery(first token) *diag.Error {
	word := strings.ToUpper(first.text)
	switch table := p.peekAt(1); {
	case first.is("table"):
		err := cannot(first.span, "read TABLE as a query", "write select * from "+input)
		if isColumn(table) {
			err.Hint = p.rewrite(first.span, "select * from")
		}
		return err
	case first.is("values"):
		return cannot(first.span, "read rows that the query itself has (VALUES)", readsInput)
	case first.is("pivot"), first.is("pivot_wider"), first.is("pivot_longer"), first.is("unpivot"):
		return cannot(first.span, "turn rows into columns or columns into rows ("+word+")", elsewhere)
	}
	err := cannot(first.span, "describe a table ("+word+")", "quern --describe lists every column and every place inside one, with its type and its values")
	if p.nested > 0 || p.inner > 0 || len(p.tokens) > 0 && p.tokens[0].span != first.span {
		return err // a part of another query, which the command does not correct
	}
	err.Hint = "quern --describe"
	if place := strings.TrimSpace(strings.TrimRight(p.sql[first.span.End():], "; \t\n")); describedPlace.MatchString(place) {
		err.Hint += " " + place
	}
	return err
}

// describedPlace is a place inside the input, which quern --describe takes as it
// is: stdin.tasks.
var describedPlace = regexp.MustCompile(`^(?i:stdin)(?:\.[A-Za-z_][A-Za-z0-9_]*)+$`)

// unreadOperator is the error for the operator t, which is next, where the
// operand in front of it is not known. operatorAfter has the hints.
func (p *parser) unreadOperator(t token, what string) *diag.Error {
	switch t.text {
	case "||":
		return cannot(t.span, what, "concat(a, b) joins texts, but leaves out a NULL where || gives NULL")
	case "->", "->>":
		if p.isLambda() {
			return cannot(t.span, "run an expression for each element of a list (x -> …)", withLambda)
		}
		return cannot(t.span, what, "json_extract_string(meta, '$.owner') is another way to write meta->>'owner', and meta.owner reads the key of an object")
	case "&&":
		return cannot(t.span, what, "'a' = any(tags) or 'b' = any(tags) does. To join two conditions, write AND")
	case "@>", "<@":
		return cannot(t.span, what, "'a' = any(tags) and 'b' = any(tags) does")
	case "^@":
		return cannot(t.span, what, "starts_with(a, b) is another way to write a ^@ b")
	case "~", "!~", "~*", "!~*":
		return cannot(t.span, what, matches[t.text])
	case "~~", "!~~", "~~*", "!~~*":
		return cannot(t.span, what, likeSigns[t.text]+" is another way to write it").WithHint(p.rewrite(t.span, " "+likeSigns[t.text]+" "))
	case "~~~":
		return cannot(t.span, what, globs)
	case ":=", "=>":
		return cannot(t.span, what, "write the arguments in their order, without their names")
	}
	return cannot(t.span, what, elsewhere)
}

const globs = "like has % for * and _ for ?, and regexp_matches(a, '^[ab]') reads a set of characters"

// matches says how to write an operator for a regular expression.
var matches = map[string]string{
	"~":   "regexp_matches(a, b) is another way to write a ~ b",
	"!~":  "not regexp_matches(a, b) is another way to write a !~ b",
	"~*":  "regexp_matches(a, b, 'i') is another way to write a ~* b",
	"!~*": "not regexp_matches(a, b, 'i') is another way to write a !~* b",
}

// operatorAfter is operatorError after an operand, which starts at start and ends
// at p.end.
func (p *parser) operatorAfter(start int) error {
	t := p.peek()
	bad := p.operatorError(t)
	err, ok := bad.(*diag.Error)
	if !ok || err == nil || err.Kind != diag.UnsupportedSyntax || t.kind != tokOp {
		return bad
	}
	switch t.text {
	case "||":
		parts := []string{p.after(start)}
		for p.peek().isOp("||") {
			p.next()
			from := p.peek().span.Offset
			if _, bad := p.primary(); bad != nil {
				return err
			}
			parts = append(parts, p.after(from))
		}
		sql := p.asCall(p.since(start), false, "concat", parts...)
		err.Message = p.orElse(err.Message, "With it", sql)
	case "->", "->>":
		if !p.isLambda() {
			return p.arrows(start, err)
		}
		// The name in front of the arrow is a parameter, not a column.
	case "-", "+":
		if word := p.clock(); word != "" {
			err.Message = cannot(t.span, operators[t.text]+" or tell the time ("+word+")", timeSpan).Message
		} else if t.isOp("-") && !p.unquotedDate(err) {
			p.dashed(err)
		}
	case "~", "!~", "~*", "!~*", "^@":
		left, right, at, ok := p.operands(start)
		if !ok {
			return err
		}
		args := []string{left, right}
		name := "regexp_matches"
		switch {
		case t.isOp("^@"):
			name = "starts_with"
		case strings.HasSuffix(t.text, "*"):
			args = append(args, "'i'")
		}
		err.Hint = p.asCall(at, t.text[0] == '!', name, args...)
	case "&&":
		if !p.peekAt(1).isOp("[") {
			err.Hint = p.rewrite(t.span, "and")
		}
	}
	return err
}

// isLambda tells whether the next token is the arrow of `x -> x.a`. After the
// arrow of `meta -> 'owner'` stands a key.
func (p *parser) isLambda() bool {
	key := p.peekAt(1)
	return p.peek().isOp("->") && key.kind != tokString && key.kind != tokNumber
}

// arrows is err with the hint for `a -> 'b' ->> 'c'` after the operand that starts
// at start.
func (p *parser) arrows(start int, err *diag.Error) error {
	left, path, last := p.after(start), "$", ""
	for p.peek().isOp("->") || p.peek().isOp("->>") {
		if last == "->>" {
			return err // the operand would be a text
		}
		last = p.next().text
		key, bad := p.primary()
		if bad != nil {
			return err
		}
		step, ok := jsonPath(key)
		if literal, isText := key.(*ast.Literal); !ok && isText && path == "$" && last == "->>" && literal.Kind == ast.LiteralString && literal.Text != "" {
			// A path of its own: '$.a' or '/a/b'.
			err.Hint = p.asCall(p.since(start), false, "json_extract_string", left, quoteString(literal.Text))
			return err
		}
		if !ok {
			return err
		}
		path += step
	}
	if last == "->>" {
		err.Hint = p.asCall(p.since(start), false, "json_extract_string", left, quoteString(path))
	}
	return err
}

// clock returns the word for the time of the run that stands in front of the next
// token, as in `current_date - 7` and `now() - interval 1 day`, or "". Without
// it, the message would send the reader to a tool that calculates, and the day
// that the query needs is one that the reader can write.
func (p *parser) clock() string {
	i := p.at - 1
	if i >= 2 && p.tokens[i].isOp(")") && p.tokens[i-1].isOp("(") {
		i -= 2
	}
	if i < 0 || p.tokens[i].kind != tokWord {
		return ""
	}
	switch word := strings.ToLower(p.tokens[i].text); word {
	case "current_date", "current_timestamp", "localtimestamp", "now", "today":
		return word
	}
	return ""
}

// unquotedDate makes err, the error for the - that is next, one about a date
// without its quotes, as in `due < 2026-12-31`, and reports whether it is one.
// DuckDB computes 2026 minus 12 minus 31 there, which nobody means, so the
// message says nothing of a calculation that another tool could do. The query
// that it ends with has the quotes around every such date: the next one would
// stop it again.
func (p *parser) unquotedDate(err *diag.Error) bool {
	year := p.at - 1
	at, ok := p.bareDate(year)
	if !ok {
		return false
	}
	sql := p.sql
	for i := len(p.tokens) - 1; i >= 0; i-- {
		if date, ok := p.bareDate(i); ok {
			sql = sql[:date.Offset] + quoteString(sql[date.Offset:date.End()]) + sql[date.End():]
		}
	}
	err.Message = p.orElse(cannot(p.peek().span, operators["-"], p.sql[at.Offset:at.End()]+" without quotes is "+p.tokens[year].text+" minus "+p.tokens[year+2].text+" minus "+p.tokens[year+4].text+
		". A date is in single quotes").Message, "With them", sql)
	p.undated = err
	return true
}

// bareDate returns the place of a date without quotes, as 2026-12-31, whose year
// is the token at index year.
func (p *parser) bareDate(year int) (at diag.Span, ok bool) {
	part := func(i, most int) bool {
		if i < 1 || i >= len(p.tokens) || p.tokens[i-1].span.End() != p.tokens[i].span.Offset {
			return false
		}
		t := p.tokens[i]
		if most == 0 {
			return t.isOp("-")
		}
		return t.kind == tokNumber && len(t.text) <= most && strings.Trim(t.text, "0123456789") == ""
	}
	if year < 0 || year >= len(p.tokens) || p.tokens[year].kind != tokNumber || len(p.tokens[year].text) != 4 || strings.Trim(p.tokens[year].text, "0123456789") != "" ||
		!part(year+1, 0) || !part(year+2, 2) || !part(year+3, 0) || !part(year+4, 2) {
		return at, false
	}
	return p.tokens[year].span.Cover(p.tokens[year+4].span), true
}

// dashed adds to err, the error for the - that is next, that it can be a part of a
// key, as in `dist-tags`.
func (p *parser) dashed(err *diag.Error) {
	joined := func(i int) bool {
		return i > 0 && i < len(p.tokens) && p.tokens[i-1].span.End() == p.tokens[i].span.Offset
	}
	part := func(i int) bool { return p.tokens[i].kind == tokWord || p.tokens[i].kind == tokNumber }
	first, last := p.at, p.at
	for joined(first) && part(first-1) {
		first--
		if !joined(first) || !p.tokens[first-1].isOp("-") {
			break
		}
		first--
	}
	for joined(last+1) && part(last+1) {
		last++
		if !joined(last+1) || !p.tokens[last+1].isOp("-") {
			break
		}
		last++
	}
	if first == p.at || last == p.at || p.tokens[first].kind != tokWord || !part(last) {
		return
	}
	key := p.text(first, last+1)
	err.Message = p.orElse(err.Message+". If "+key+" is one key, it needs double quotes", "With them",
		p.rewrite(p.tokens[first].span.Cover(p.tokens[last].span), `"`+key+`"`))
}
