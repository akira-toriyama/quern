package fn

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
)

var regexpCases = []callCase{
	{sql: "regexp_matches(s, 'b')", want: `true`},
	{sql: "regexp_matches(s, '^b')", want: `false`},
	{sql: "regexp_matches(s, '')", want: `true`},
	{sql: "regexp_matches(s, 'B', 'i')", want: `true`},
	{sql: "regexp_matches(s, 'B|x', 'i')", want: `true`},
	{sql: "regexp_matches(s, 'B', 'ic')", want: `false`},
	{sql: "regexp_matches(s, 'B', ' i\t\n')", want: `true`},
	{sql: "regexp_matches(s, 'b', '')", want: `true`},
	{sql: "regexp_matches('a.c', '.c', 'l')", want: `true`},
	{sql: "regexp_matches(s, '.c', 'l')", want: `false`},
	{sql: "regexp_matches(s, '(', 'l')", want: `false`},
	{sql: "regexp_matches('A.C', '.c', 'li')", want: `true`},
	{sql: "regexp_matches('a\nb', 'a.b')", want: `false`},
	{sql: "regexp_matches('a\nb', 'a.b', 's')", want: `true`},
	{sql: "regexp_matches('a\nb', 'a.b', 'sp')", want: `false`},
	{sql: "regexp_matches('a\nb', '^b', 'p')", want: `false`},
	{sql: "regexp_matches('a\nb', '(?m)^b')", want: `true`},
	{sql: "regexp_matches('é', '^.$')", want: `true`},
	{sql: "regexp_matches('É', 'é', 'i')", want: `true`},
	{sql: "regexp_matches(mixed, '^V')", want: `true`},
	{sql: "regexp_matches(s, s)", want: `true`},
	{sql: "regexp_matches(s, null)", want: `null`},
	{sql: "regexp_matches(none, 'b')", want: `null`},
	{sql: "regexp_matches(none, '(')", fails: diag.SQLSyntax},
	{sql: "regexp_matches(s, '(')", fails: diag.SQLSyntax},
	{sql: "regexp_matches(null, null, 'x')", fails: diag.SQLSyntax},
	{sql: "regexp_matches(s, 'b', 'I')", fails: diag.SQLSyntax},
	{sql: "regexp_matches(s, 'b', 'g')", fails: diag.SQLSyntax},
	{sql: "regexp_matches(s, 'b', 'k')", fails: diag.SQLSyntax},
	{sql: "regexp_matches(s, 'b', s)", fails: diag.TypeMismatch},
	{sql: "regexp_matches(s, 'b', null)", fails: diag.TypeMismatch},
	{sql: "regexp_matches(s, 'b', 5)", fails: diag.TypeMismatch},
	{sql: "regexp_matches(s, 'b', 'i', 'i')", fails: diag.TypeMismatch},
	{sql: "regexp_matches(s)", fails: diag.TypeMismatch},
	{sql: "regexp_matches(n, '5')", fails: diag.TypeMismatch},
	{sql: "regexp_matches(tags, 'a')", fails: diag.TypeMismatch},
	{sql: `regexp_matches(s, '\C')`, fails: diag.UnsupportedSyntax},
	{sql: "regexp_matches(s, '(?P<é>a)')", fails: diag.UnsupportedSyntax},

	{sql: "regexp_extract(s, 'b(.)')", want: `"bc"`},
	{sql: "regexp_extract(s, 'b(.)', 1)", want: `"c"`},
	{sql: "regexp_extract(s, 'a(z)?b', 1)", want: `""`},
	{sql: "regexp_extract(s, s, 1)", want: `""`},
	{sql: "regexp_extract(s, 'b(')", fails: diag.SQLSyntax},
	{sql: "regexp_extract(s, 'b(', 1)", fails: diag.SQLSyntax},
	{sql: "regexp_extract(s, 'z')", want: `""`},
	{sql: "regexp_extract(s, 'z', 'k')", want: `"abc"`},
	{sql: "regexp_extract(s, 'B', 'i')", want: `"b"`},
	{sql: "regexp_extract(s, 'B(.)', 1, 'i')", want: `"c"`},
	{sql: "regexp_extract(s, 'b(.)', null)", want: `""`},
	{sql: "regexp_extract(s, 'b(.)', null, 'k')", want: `"abc"`},
	{sql: "regexp_extract(none, 'b')", want: `null`},
	{sql: "regexp_extract(s, null)", want: `null`},
	{sql: "regexp_extract(s, 'b(.)', 10)", fails: diag.SQLSyntax},
	{sql: "regexp_extract(none, 'b(.)', 10)", fails: diag.SQLSyntax},
	{sql: "regexp_extract(s, 'b(.)', -1)", fails: diag.SQLSyntax},
	{sql: "regexp_extract(s, 'b(.)', '1')", fails: diag.SQLSyntax},
	{sql: "regexp_extract(s, 'b', 'g')", fails: diag.SQLSyntax},
	{sql: "regexp_extract(s, 'b(.)', n)", fails: diag.TypeMismatch},
	{sql: "regexp_extract(s, 'b(.)', 1.5)", fails: diag.TypeMismatch},
	{sql: "regexp_extract(s, 'b(.)', 1, null)", fails: diag.TypeMismatch},
	{sql: "regexp_extract(s, '(b)', tags)", fails: diag.UnsupportedSyntax},

	{sql: "regexp_replace(s, '[ab]', 'X')", want: `"Xbc"`},
	{sql: "regexp_replace(s, '[ab]', 'X', 'g')", want: `"XXc"`},
	{sql: "regexp_replace(s, 'B', 'X', 'gi')", want: `"aXc"`},
	{sql: `regexp_replace(s, '(a)(b)', '\2\1')`, want: `"bac"`},
	{sql: `regexp_replace(s, '(a)(b)', '\0\0')`, want: `"ababc"`},
	{sql: `regexp_replace(s, '(b)', '\10')`, want: `"ab0c"`},
	{sql: `regexp_replace(s, 'b(z)?', '[\1]')`, want: `"a[]c"`},
	{sql: `regexp_replace(s, 'b', '\\')`, want: `"a\\c"`},
	{sql: "regexp_replace(s, 'b', '$1')", want: `"a$1c"`},
	{sql: "regexp_replace(s, 'z', 'X')", want: `"abc"`},
	{sql: "regexp_replace(s, '', '-')", want: `"-abc"`},
	{sql: "regexp_replace(s, '', '-', 'g')", want: `"-a-b-c-"`},
	{sql: "regexp_replace(s, 'b*', '-', 'g')", want: `"-a-c-"`},
	{sql: "regexp_replace('日本', '', '-', 'g')", want: `"-日-本-"`},
	{sql: `regexp_replace('a.c', '.', '\0\0', 'lg')`, want: `"a..c"`},
	{sql: "regexp_replace(s, 'b', null)", want: `null`},
	{sql: "regexp_replace(s, null, 'x')", want: `null`},
	{sql: `regexp_replace(none, 'b', '\n')`, want: `null`},
	{sql: `regexp_replace(s, 'z', '\n')`, fails: diag.SQLSyntax},
	{sql: `regexp_replace(s, 'b', '\')`, fails: diag.SQLSyntax},
	{sql: `regexp_replace(s, '(a)(b)', '\3')`, fails: diag.SQLSyntax},
	{sql: `regexp_replace(s, s, '\1')`, fails: diag.Conversion},
	{sql: "regexp_replace(s, 'b', 'X', 'k')", fails: diag.SQLSyntax},
	{sql: "regexp_replace(s, 'b', 5)", fails: diag.TypeMismatch},
	{sql: "regexp_replace(s, 'b')", fails: diag.TypeMismatch},
}

// quernRegexpCases are calls that DuckDB answers and quern stops at on purpose
// (D-030 in docs/duckdb-differences.md): the options m and n, and a group that the
// pattern does not have.
var quernRegexpCases = []callCase{
	{sql: "regexp_matches(s, '^b', 'm')", fails: diag.SQLSyntax},
	{sql: "regexp_matches(s, '^b', 'n')", fails: diag.SQLSyntax},
	{sql: "regexp_matches(s, '^b', 'ms')", fails: diag.SQLSyntax},
	{sql: "regexp_extract(none, '^b', 'im')", fails: diag.SQLSyntax},
	{sql: "regexp_replace(s, '^b', '', 'gm')", fails: diag.SQLSyntax},
	{sql: "regexp_extract(s, 'b(.)', 2)", fails: diag.SQLSyntax},
	{sql: "regexp_extract(none, 'b', 1)", fails: diag.SQLSyntax},
	{sql: "regexp_extract(s, 'b', 5, 'k')", fails: diag.SQLSyntax},
	{sql: "regexp_extract(s, '(b)', 1, 'l')", fails: diag.SQLSyntax},
}

func TestRegexpFunctions(t *testing.T) { runCallCases(t, slices.Concat(regexpCases, quernRegexpCases)) }

// DuckDB reads the options, the number of the group and a pattern that the query
// writes before any row, and so do the checks of quern. Of two mistakes, the one
// that DuckDB reads first stops: the options, then the group, then the pattern.
// The stops of quern alone (D-030) come after them.
func TestRegexpFunctions_beforeAnyRow(t *testing.T) {
	for sql, want := range map[string]string{
		"regexp_matches(s, 'b', 'z')":    "regexp_matches has no option 'z': there are 'i' (ignore case), 'c' (do not), 's' (. matches a newline), 'l' (no special characters), 'g' in regexp_replace and 'k' in regexp_extract",
		"regexp_matches(s, '(', 'z')":    "regexp_matches has no option 'z': there are 'i' (ignore case), 'c' (do not), 's' (. matches a newline), 'l' (no special characters), 'g' in regexp_replace and 'k' in regexp_extract",
		"regexp_extract(s, s, 12)":       "regexp_extract has no group 12: write 0 for the whole match, or a group from 1 to 9",
		"regexp_extract(s, '(', 12)":     "regexp_extract has no group 12: write 0 for the whole match, or a group from 1 to 9",
		"regexp_extract(s, 'b', 1)":      "the pattern has no group, and regexp_extract asks for group 1: write 0 for the whole match, or put the part to extract in ( )",
		"regexp_extract(s, 'b(.)', 2)":   "the pattern has 1 group, and regexp_extract asks for group 2: write 1 for it, or 0 for the whole match",
		"regexp_extract(s, '(b(', 2)":    "the regular expression '(b(' is not valid: missing closing ): (b(",
		"regexp_matches(s, '^b', 'n')":   "the option 'n' of regexp_matches does not make ^ and $ match at every line, but only keeps . from matching a newline, as it does without the option: start the pattern with (?m) for every line",
		"regexp_matches(s, '(', 'm')":    "the regular expression '(' is not valid: missing closing ): (",
		"regexp_matches(s, '(', 'lm')":   "the option 'm' of regexp_matches does not make ^ and $ match at every line, but only keeps . from matching a newline, as it does without the option: start the pattern with (?m) for every line",
		"regexp_extract(s, '(a)(b)', 3)": "the pattern has 2 groups, and regexp_extract asks for group 3: write a group from 1 to 2, or 0 for the whole match",
		"regexp_matches(s, '(')":         "the regular expression '(' is not valid: missing closing ): (",
		"regexp_matches(s, '(', 'i')":    "the regular expression '(' is not valid: missing closing ): (",
		"regexp_matches(s, ')', 'is')":   "the regular expression ')' is not valid: unexpected ): )",
		"regexp_matches(s, 'a**', 'i')":  "the regular expression 'a**' is not valid: invalid nested repetition operator: **",
		"regexp_matches(none, '(')":      "the regular expression '(' is not valid: missing closing ): (",
		"regexp_matches(null, '[')":      "the regular expression '[' is not valid: missing closing ]: [",
		"regexp_extract(s, '(', null)":   "the regular expression '(' is not valid: missing closing ): (",
		"regexp_extract(s, '(', 'k')":    "the regular expression '(' is not valid: missing closing ): (",
		"regexp_replace(s, '(', null)":   "the regular expression '(' is not valid: missing closing ): (",
		"regexp_replace(s, '*', s, 'g')": "the regular expression '*' is not valid: missing argument to repetition operator: *",
		`regexp_matches(s, '\C')`:        `quern does not match one byte, the \C in the regular expression '\C': write . for one whole character`,
		"regexp_matches(s, '(', 'l')":    "",
		"regexp_matches(s, s)":           "",
		"regexp_matches(s, null)":        "",
	} {
		f, args, _ := parsedCall(t, sql, callColumns)
		got := ""
		_, err := f.Bind(args)
		if err != nil {
			got = err.Error()
		}
		if got != want {
			t.Errorf("Bind of %s:\n got %s\nwant %s", sql, got, want)
		}
		if m, ok := errors.AsType[*Mistake](err); strings.Contains(want, "regular expression") && (!ok || m.Arg != 1) {
			t.Errorf("Bind of %s: the error is %#v, want a Mistake at the pattern", sql, err)
		}
	}
}

func TestRegexpFunctions_messages(t *testing.T) {
	for sql, want := range map[string]string{
		"regexp_matches(s, '(')":          "the regular expression '(' is not valid: missing closing ): (",
		"regexp_matches(s, '(?=a)')":      "the regular expression '(?=a)' is not valid: there is no (?=…): look-ahead, look-behind and other extensions of Perl do not exist",
		"regexp_matches(s, '(?<=a)b')":    "the regular expression '(?<=a)b' is not valid: there is no (?<=…): look-ahead, look-behind and other extensions of Perl do not exist",
		"regexp_matches(s, '(?<x>a)')":    "the regular expression '(?<x>a)' is not valid: a group with a name starts with (?P<",
		`regexp_matches(s, '(a)\1')`:      `the regular expression '(a)\1' is not valid: there is no \1: a pattern cannot refer to its own groups`,
		`regexp_matches(s, '\p{Letter}')`: `the regular expression '\p{Letter}' is not valid: there is no class of characters 'Letter'; there are the categories such as \p{L} and \p{Lu}, and the scripts such as \p{Greek}`,
		"regexp_matches(s, 'b', 'g')":     "regexp_matches has no option 'g': only regexp_replace has it",
		"regexp_matches(s, 'b', s)":       "the options of regexp_matches are letters in quotes in the query, such as 'i': write regexp_matches(text, pattern [, 'options'])",
		"regexp_extract(s, 'b(.)', 10)":   "regexp_extract has no group 10: write 0 for the whole match, or a group from 1 to 9",
		`regexp_replace(s, 'b', '\1')`:    `the new text '\1' of regexp_replace has \1, and the pattern has 0 groups: write a group that it has, or \\ for a backslash`,
		`regexp_replace(s, 'b', '\n')`:    `the new text '\n' of regexp_replace has a \ without a digit: \1 is group 1, \0 the whole match, and \\ a backslash`,
	} {
		_, _, err := runCall(t, sql)
		if err == nil || err.Error() != want {
			t.Errorf("%s:\n got %v\nwant %s", sql, err, want)
		}
	}
}

// A pattern of the input that is not valid is no mistake in the SQL.
func TestRegexpFunctions_patternOfTheInput(t *testing.T) {
	impl, err := regexpFuncs.Funcs[0].Bind(operands(argTypes(t, "regexp_matches(s, s)")...))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		text, pattern, want string
		fails               diag.Kind
	}{
		{text: "abc", pattern: "b", want: "true"},
		{text: "abc", pattern: "^b", want: "false"},
		{text: "abc", pattern: "(", fails: diag.Conversion},
		{text: "abc", pattern: "b", want: "true"},
	} {
		got, err := impl.Scalar(textValues(c.text, c.pattern))
		if c.fails != "" {
			if err == nil || asDiag(t, err).Kind != c.fails {
				t.Errorf("%q: the error is %v, want %s", c.pattern, err, c.fails)
			}
			continue
		}
		if err != nil || got.Text() != c.want {
			t.Errorf("%q: %s, %v, want %s", c.pattern, got.Text(), err, c.want)
		}
	}
}
