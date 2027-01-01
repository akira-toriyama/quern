package bind

import (
	"fmt"
	"strings"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/keyword"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// This file stops at conditions that DuckDB runs and reads in another way than
// they look. Each shows in the query and the types of the columns alone, hardly
// anyone means what DuckDB does with it, and there is one way to correct it
// (docs/duckdb-differences.md):
//
//   - D-020: a quoted value that the type of the other side changes: n > '2.5',
//     or t = '2026-12-16T10:00:00Z' for times without an offset.
//   - D-044: a comparison with a written NULL: n = null, or n in (null).
//   - D-045: \_ and \% in a pattern without ESCAPE.
//   - D-046: the name of a column in single quotes: 'lane' = 'ready'.
//   - D-047: a date or a time that is looked for in a list that mixes types, or a
//     value that mixes types in a list of dates: due = any(marks).
//
// Only what the query writes counts. A value that comes from a row is compared as
// in DuckDB.

// beside is what a quoted string is compared with, for the error of changed.
type beside struct {
	// is says what it is: "n is a BIGINT".
	is string
	// asInstant is how the query writes it as a TIMESTAMPTZ, t::timestamptz, and ""
	// if no cast does that, as for the elements of a list.
	asInstant string
}

// changed is the error of D-020 for a quoted string that the conversion to the
// type common changes, or nil. lit is the string, which the query has at at, x is
// lit after the conversion, and other is what lit is compared with.
func (b *binder) changed(lit *plan.Const, at ast.Expr, x plan.Expr, common value.Type, other beside) error {
	how, instead := value.ChangeIn(lit.Value.Str(), common)
	text := quotedText(lit.Value.Str())
	var message string
	switch how {
	case value.Unchanged:
		return nil
	case value.OffsetDropped:
		// The query can mean the time as it is written, or the instant. Only its
		// writer knows which, so there is no hint.
		what := "offset"
		if written, _ := value.TimestampOffset(lit.Value.Str()); written == "" {
			what = "time zone"
		}
		message = "a TIMESTAMP cannot hold the " + what + " of " + text + ", which would be left out: write " + quotedText(instead)
		if other.asInstant == "" {
			message += " to look for the time as it is written"
		} else {
			message += " to compare the times as they are written. To compare the instants, write " + other.asInstant +
				", which reads the times without an offset in the time zone of the query"
		}
		return diag.Errorf(diag.TypeMismatch, "%s, and %s", other.is, message).At(at.Pos())
	case value.Rounded:
		message = a(common) + " cannot hold " + text + ", which would be rounded"
		if c, ok := x.(*plan.Const); ok {
			message += " to " + c.Value.Text()
		}
		message += ": write the number without quotes"
	case value.ShortYear:
		message = "quern does not guess a century, so " + text + " would be a date in the year " + yearOf(lit.Value.Str()) + ": write the year with four digits"
		instead = quotedText(instead)
	case value.TimeDropped:
		message = "a DATE cannot hold the time of " + text + ", which would be left out: write the date alone"
		instead = quotedText(instead)
	}
	span := at.Pos()
	before, after := b.sql[:span.Offset], b.sql[span.End():]
	if instead[0] == '-' && strings.ContainsAny(before[len(before)-1:], "=<>") {
		instead = " " + instead // =- is one operator
	}
	// Quotes end the word in front of them and start the one after them, and a
	// number does neither: from'2.5'and.
	if instead[0] != '\'' && isWordByte(before[len(before)-1]) {
		instead = " " + instead
	}
	if instead[len(instead)-1] != '\'' && after != "" && isWordByte(after[0]) {
		instead += " "
	}
	return diag.Errorf(diag.TypeMismatch, "%s, and %s", other.is, message).At(span).WithHint(rewrite(b.sql, span, instead))
}

// yearOf is the year of a date, as the text s has it.
func yearOf(s string) string {
	s = strings.TrimSpace(s)
	digits := strings.IndexFunc(s[1:], func(r rune) bool { return r < '0' || r > '9' })
	return s[:digits+1]
}

func quotedText(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// writtenNull reports whether the query has the word NULL at e. An alias and a
// cast of a NULL are none.
func writtenNull(e ast.Expr) bool {
	lit, ok := e.(*ast.Literal)
	return ok && lit.Kind == ast.LiteralNull
}

// withNull is the error of D-044 for = and <> beside a written NULL, or nil.
func (b *binder) withNull(e *ast.Binary) error {
	x, test, finds := e.Left, "is null", "without a value"
	switch e.Op {
	case ast.OpEq:
	case ast.OpNe:
		test, finds = "is not null", "with one"
	default:
		return nil
	}
	if !writtenNull(e.Right) {
		if !writtenNull(e.Left) {
			return nil
		}
		x = e.Right
	}
	instead := b.operandText(x) + " " + test
	return diag.Errorf(diag.SQLSyntax, "%s is never true, because a comparison with NULL gives NULL: %s finds the rows %s",
		textOf(b.sql, e.Span), instead, finds).
		At(e.Span).
		WithHint(rewrite(b.sql, e.Span, instead))
}

// inNull is the error of D-044 for `x IN list` at span, or `x NOT IN list` if
// not is set, with a written NULL in list, or nil. list is the values in
// parentheses, as in n not in ('done', null), or the one value in place of
// them, as in n not in null: the parentheses do not change that no row is kept.
// NOT IN stops at any written NULL in list. IN stops only where every entry is
// one, as in n in (null), which is n = null: beside another value, as in
// n in ('done', null), it finds that value.
func (b *binder) inNull(span diag.Span, not bool, x ast.Expr, list ...ast.Expr) error {
	var rest []string
	for _, entry := range list {
		if !writtenNull(entry) {
			rest = append(rest, textOf(b.sql, entry.Pos()))
		}
	}
	if len(rest) == len(list) || !not && rest != nil {
		return nil
	}
	var instead, do string
	switch {
	case rest != nil:
		instead, do = b.operandText(x)+" not in ("+strings.Join(rest, ", ")+")", "leave out the NULL"
	case not:
		instead, do = b.operandText(x)+" is not null", "IS NOT NULL finds the rows with a value"
	default:
		instead, do = b.operandText(x)+" is null", "IS NULL finds the rows without a value"
	}
	return diag.Errorf(diag.SQLSyntax, "%s is never true, because a comparison with NULL gives NULL: %s", textOf(b.sql, span), do).
		At(span).
		WithHint(rewrite(b.sql, span, instead))
}

// timeAmongMixed is the error of D-047, or nil: x is looked for in list, and one
// of the two is a date or a time while the other mixes types. DuckDB compares the
// JSON texts of both, so what it finds depends on how the input writes a date, and
// = ANY and list_contains do not agree. quern converts the mixed side to the date
// and stops at the first value that is none.
//
// word is what looks, for the message, and with returns the comparison with
// another text in place of x. span is the whole comparison.
func (b *binder) timeAmongMixed(span diag.Span, word string, x, list side, with func(sought string) string) error {
	xt, lt := x.x.Type(), list.x.Type()
	if lt.Kind != value.KindList {
		return nil
	}
	elem, xText, listText := *lt.Elem, b.text(x), b.text(list)
	switch {
	case literalOf(xt) != "" && elem.Kind == value.KindJSON:
		e := diag.Errorf(diag.TypeMismatch, "%s is %s, and %s is a list that mixes types: %s does not compare values of these types",
			xText, a(xt), listText, word).At(span)
		asText := b.operandText(x.at) + "::varchar"
		if xt.Kind == value.KindDate {
			e.Message += ". " + asText + " is the date as a text, which is compared with the texts of the list"
			return e.WithHint(rewrite(b.sql, x.at.Pos(), asText))
		}
		// The text of a time has a space where the input often has a T, and an offset
		// where it has a Z. So there is no hint: it would find nothing and say nothing.
		printed, written := timeForms(xt)
		e.Message += ". " + asText + " is a text such as " + printed + ", which is often not how the input writes the time. Look for the text that the input has, as in " +
			with(written)
		return e
	case xt.Kind == value.KindJSON && literalOf(elem) != "":
		tried := "try_cast(" + xText + " as " + strings.ToLower(elem.String()) + ")"
		return diag.Errorf(diag.TypeMismatch, "%s is a value of a column that mixes types, and %s is a list of %s: %s does not compare values of these types. %s is %s where the value holds one, and NULL for any other value",
			xText, listText, elem, word, tried, valueOf(elem)).
			At(span).
			WithHint(rewrite(b.sql, x.at.Pos(), tried))
	}
	return nil
}

// timeForms are one time as ::varchar writes it and as JSON often has it, for a
// type that literalOf knows and that is no DATE.
func timeForms(t value.Type) (printed, written string) {
	switch t.Kind {
	case value.KindTime:
		return "'12:30:00'", "'12:30'"
	case value.KindTimestampTZ:
		return "'2026-12-31 12:30:00+00'", "'2026-12-31T12:30:00Z'"
	}
	return "'2026-12-31 12:30:00'", "'2026-12-31T12:30:00'"
}

// quotedName is the error of D-046, or nil: left is the name of a column in
// single quotes, and what it is compared with are strings too. Nothing is
// compared with a column then. span is the whole condition.
func (b *binder) quotedName(span diag.Span, left ast.Expr, others ...ast.Expr) error {
	text, ok := left.(*ast.Literal)
	if !ok || text.Kind != ast.LiteralString || text.Text == "" {
		return nil
	}
	for _, other := range others {
		if lit, ok := other.(*ast.Literal); !ok || lit.Kind != ast.LiteralString {
			return nil
		}
	}
	names := b.names()
	at, _ := find(names, text.Text)
	if at < 0 {
		return nil
	}
	name := keyword.Quote(names[at])
	return diag.Errorf(diag.SQLSyntax, "%s is the same for every row, because %s in single quotes is a text and not a column: the column is %s",
		textOf(b.sql, span), textOf(b.sql, text.Span), name).
		At(text.Span).
		WithHint(rewrite(b.sql, text.Span, name))
}

// backslash is the error of D-045 for a pattern without ESCAPE in which a \ stands
// before a wildcard, or nil.
func (b *binder) backslash(e *ast.Like, word, pattern string) error {
	at := strings.IndexByte(pattern, '\\')
	for at >= 0 && (at+1 == len(pattern) || pattern[at+1] != '_' && pattern[at+1] != '%') {
		next := strings.IndexByte(pattern[at+1:], '\\')
		if next < 0 {
			return nil
		}
		at += 1 + next
	}
	if at < 0 {
		return nil
	}
	wildcard, means := pattern[at+1:at+2], "any one character"
	if wildcard == "%" {
		means = "any text"
	}
	other := `and write \\ for a backslash`
	if start := pattern[:len(pattern)-1]; !e.IgnoreCase && at+2 == len(pattern) && wildcard == "%" && !strings.ContainsAny(start, "_%") {
		// The pattern reads as one for a text that begins with the backslash and
		// what is in front of it.
		other = "starts_with(" + textOf(b.sql, e.X.Pos()) + ", " + quotedText(start) + ") to look for the backslash"
		if e.Not {
			other = "not " + other
		}
		other = "or " + other
	}
	end := e.Span.End()
	run := 1
	for at-run >= 0 && pattern[at-run] == '\\' {
		run++
	}
	message := fmt.Sprintf(`%s has no escape character without ESCAPE, so \%s in the pattern is a backslash and then %s: add escape '\' to look for %s itself, %s`,
		word, wildcard, means, wildcard, other)
	if run%2 == 0 {
		// With ESCAPE, each pair is one backslash, and the wildcard stays one.
		other = strings.Replace(strings.TrimPrefix(other, `and write \\ for a backslash`), "the backslash", "all of them", 1)
		message = fmt.Sprintf(`%s has no escape character without ESCAPE, so %s in the pattern is %d backslashes and then %s: add escape '\' to make each \\ one backslash%s`,
			word, strings.Repeat(`\`, run)+wildcard, run, means, strings.Replace(other, "or ", ", or ", 1))
	}
	return diag.Errorf(diag.SQLSyntax, "%s", message).
		At(e.Pattern.Pos()).
		WithHint(b.sql[:end] + ` escape '\'` + b.sql[end:])
}

// isWordByte reports whether c can be part of a name, a keyword or a number.
func isWordByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// operandText is e as the query wrote it, in parentheses if an operator after it
// could take only a part of it.
func (b *binder) operandText(e ast.Expr) string {
	text := textOf(b.sql, e.Pos())
	switch e.(type) {
	case *ast.ColumnRef, *ast.Field, *ast.Index, *ast.Slice, *ast.Call, *ast.Cast, *ast.Literal, *ast.Comprehension:
		return text
	}
	return "(" + text + ")"
}
