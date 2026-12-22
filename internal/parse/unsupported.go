package parse

import (
	"errors"
	"strings"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/keyword"
)

// input is the table that the hints name. The parser accepts any other name;
// package bind refuses it.
const input = "stdin"

// clauseRank holds the clauses this package reads. A clause goes before the
// ones of a higher rank. OFFSET and LIMIT may stand in either order.
var clauseRank = map[string]int{"from": 0, "where": 1, "order": 2, "limit": 3, "offset": 3}

// laterClauses names the clauses that this package does not read, by their
// first word.
var laterClauses = map[string]string{
	"group": "GROUP BY", "having": "HAVING", "window": "WINDOW", "qualify": "QUALIFY", "using": "USING SAMPLE",
	"union": "UNION", "except": "EXCEPT", "intersect": "INTERSECT", "fetch": "FETCH",
}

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
// package does not read, and the marks of its grammar that work like one.
var operators = map[string]string{
	"+": "arithmetic (+)", "-": "arithmetic (-)", "*": "arithmetic (*)", "/": "arithmetic (/)",
	"//": "arithmetic (//)", "%": "arithmetic (%)", "^": "arithmetic (^)", "**": "arithmetic (**)",
	"||": "joining strings (||)",
	"::": "a cast (::)",
	"->": "the operator ->", "->>": "the operator ->>",
	"&&": "the operator && (whether two lists overlap)",
	"@>": "the operator @>", "<@": "the operator <@", "^@": "the operator ^@",
	"&": "the operator &", "|": "the operator |", "<<": "the operator <<", ">>": "the operator >>",
	"@": "the operator @", "!": "the operator ! (factorial)",
	"<->": "the operator <->", "<=>": "the operator <=>",
	"~~": "the operator ~~ (LIKE)", "!~~": "the operator !~~ (NOT LIKE)",
	"~~*": "the operator ~~* (ILIKE)", "!~~*": "the operator !~~* (NOT ILIKE)", "~~~": "the operator ~~~ (GLOB)",
	"~": "a regular expression (~)", "~*": "a regular expression (~*)",
	"!~": "a regular expression (!~)", "!~*": "a regular expression (!~*)",
	":=": "a named argument (:=)", "=>": "a named argument (=>)",
}

// ownSyntax names the constructs that look like a call and take more than
// arguments between their parentheses.
var ownSyntax = map[string]string{
	"cast": "CAST", "try_cast": "TRY_CAST", "exists": "a subquery (EXISTS)", "extract": "EXTRACT", "position": "POSITION",
	"overlay": "OVERLAY", "row": "ROW", "grouping": "GROUPING", "grouping_id": "GROUPING_ID", "columns": "COLUMNS",
	"interval": "INTERVAL", "struct": "the type STRUCT", "tuple": "the type TUPLE", "union": "the type UNION",
	"operator": "OPERATOR", "array": "ARRAY", "unpack": "UNPACK",
}

// afterCall names the constructs that can follow the closing parenthesis of a
// call.
var afterCall = map[string]string{
	"over": "a window function (OVER)", "filter": "FILTER", "within": "WITHIN GROUP", "export_state": "EXPORT_STATE",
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
// opening parenthesis, where values can be a column.
func (p *parser) queryAhead(n int) bool {
	t := p.peekAt(n)
	return t.kind == tokWord && queries[strings.ToLower(t.text)] || t.is("values") && p.peekAt(n+1).isOp("(")
}

// notASelect is the error for a statement that starts with anything but SELECT
// or FROM.
func (p *parser) notASelect(first token) error {
	word := strings.ToLower(first.text)
	switch after := p.peekAt(1); {
	case first.kind == tokWord && commands[word]:
		return diag.Errorf(diag.UnsupportedSyntax, "%s is not supported: quern only reads", strings.ToUpper(word)).At(first.span)
	case startsStatement(first):
		return diag.Unsupported(first.span, strings.ToUpper(word))
	case first.isOp("(") && (p.queryAhead(1) || after.isOp("(")):
		return diag.Unsupported(first.span, "a query in parentheses")
	default:
		if err := p.withoutSelect(first); err != nil {
			return err
		}
		err := diag.Errorf(diag.SQLSyntax, "a query starts with SELECT, not with %s", p.quote(first)).At(first.span)
		if isColumn(first) && (after.isOp(",") || after.is("from")) || first.isOp("*") {
			return err.WithHint(p.rewrite(diag.Span{Offset: first.span.Offset}, "select "))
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
	unsupported := diag.Unsupported(first.span, "a query without SELECT").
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

func (p *parser) expected(t token, want string) error {
	if t.kind == tokEOF {
		return diag.Errorf(diag.SQLSyntax, "the query ends too early: expected %s", want).At(t.span)
	}
	return diag.Errorf(diag.SQLSyntax, "expected %s, found %s", want, p.quote(t)).At(t.span)
}

// operatorError is the error for an operator that DuckDB has and this package
// does not read, or that DuckDB does not have. It is nil for any other token.
func (p *parser) operatorError(t token) error {
	if t.is("operator") && p.peekAt(1).isOp("(") {
		return diag.Unsupported(t.span, "OPERATOR")
	}
	if t.kind != tokOp {
		return nil
	}
	if what := operators[t.text]; what != "" {
		err := diag.Unsupported(t.span, what)
		if t.isOp("&&") {
			err.Message += "; to join two conditions, write AND"
			if !p.peekAt(1).isOp("[") {
				err.Hint = p.rewrite(t.span, "and")
			}
		}
		return err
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

// usedAsName reports that the next token, a word that can be no name without
// quotes, stands where a name would: what follows it could not follow a
// keyword.
func (p *parser) usedAsName() bool {
	after := p.peekAt(1)
	if after.kind == tokOp {
		return after.isOp(",") || after.isOp(")") || after.isOp(".") || comparisons[after.text] != 0
	}
	return after.is("from") || after.is("as") || after.is("is") || after.is("like") || after.is("in") || after.is("desc") || after.is("asc")
}

// noOperand is the error for a token that no expression starts with.
func (p *parser) noOperand(t token) error {
	const want = "a column or a value"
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
	case t.is("not"):
		return diag.Errorf(diag.SQLSyntax, "NOT needs parentheses here: (not …)").At(t.span)
	case t.kind == tokWord:
		word := strings.ToLower(t.text)
		if keyword.Lookup(word) != 0 && (p.usedAsName() || after.kind == tokEOF) {
			return diag.Errorf(diag.SQLSyntax, "%s is a keyword: a column with this name needs double quotes", strings.ToUpper(word)).
				At(t.span).
				WithHint(p.rewrite(t.span, `"`+t.text+`"`))
		}
	}
	return p.expected(t, want)
}
