package fn

import (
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
	{sql: "regexp_matches('a\nb', 'a.b', 'sn')", want: `false`},
	{sql: "regexp_matches('a\nb', '^b', 'm')", want: `false`},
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
	{sql: "regexp_extract(s, 'b(.)', 2)", want: `""`},
	{sql: "regexp_extract(s, 'a(z)?b', 1)", want: `""`},
	{sql: "regexp_extract(s, 'z')", want: `""`},
	{sql: "regexp_extract(s, 'z', 'k')", want: `"abc"`},
	{sql: "regexp_extract(s, 'b', 5, 'k')", want: `"abc"`},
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

func TestRegexpFunctions(t *testing.T) { runCallCases(t, regexpCases) }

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
		`regexp_replace(s, 'b', '\1')`:    `the new text '\1' of regexp_replace has \1, and the pattern has 0 groups`,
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
