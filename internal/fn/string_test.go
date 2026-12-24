package fn

import (
	"slices"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
)

var stringCases = []callCase{
	{sql: "lower('ÀB c')", want: `"àb c"`},
	{sql: "lower('')", want: `""`},
	{sql: "lower(null)", want: `null`},
	{sql: "lower(none)", want: `null`},
	{sql: "lower(mixed)", want: `"v-1"`},
	{sql: "lower('ΑΣ')", want: `"ασ"`},
	{sql: "lower(n)", fails: diag.TypeMismatch},
	{sql: "lower(day)", fails: diag.TypeMismatch},
	{sql: "lower(tags)", fails: diag.TypeMismatch},
	{sql: "lower()", fails: diag.TypeMismatch},
	{sql: "lower(s, s)", fails: diag.TypeMismatch},
	{sql: "upper('àb c')", want: `"ÀB C"`},
	{sql: "upper('straße')", want: `"STRAẞE"`},
	{sql: "upper(none)", want: `null`},

	{sql: "trim('  a b ')", want: `"a b"`},
	{sql: "trim(' \t\na ')", want: `"\t\na"`},
	{sql: "trim('\u00a0a\u3000')", want: `"a"`},
	{sql: "trim('\u200ba')", want: "\"\u200ba\""},
	{sql: "trim('xyaxy', 'yx')", want: `"a"`},
	{sql: "trim('日a日', '日')", want: `"a"`},
	{sql: "trim(' a ', '')", want: `" a "`},
	{sql: "trim(s, null)", want: `null`},
	{sql: "trim(s, n)", fails: diag.TypeMismatch},
	{sql: "ltrim('  a ')", want: `"a "`},
	{sql: "ltrim('xax', 'x')", want: `"ax"`},
	{sql: "rtrim('  a ')", want: `"  a"`},
	{sql: "rtrim('xax', 'x')", want: `"xa"`},

	{sql: "length('🤦🏼‍♂️é')", want: `6`},
	{sql: "length('')", want: `0`},
	{sql: "length(none)", want: `null`},
	{sql: "length(tags)", want: `2`},
	{sql: "length(nums)", want: `3`},
	{sql: "length(n)", fails: diag.TypeMismatch},
	{sql: "length(o)", fails: diag.TypeMismatch},
	{sql: "length()", fails: diag.TypeMismatch},

	{sql: "left('🤦🏼‍♂️é', 2)", want: `"🤦🏼"`},
	{sql: "left('日本語', 0)", want: `""`},
	{sql: "left('日本語', -1)", want: `"日本"`},
	{sql: "left('日本語', -9)", want: `""`},
	{sql: "left('日本語', 9)", want: `"日本語"`},
	{sql: "left('', 1)", want: `""`},
	{sql: "left(s, '2')", want: `"ab"`},
	{sql: "left(s, 'x')", fails: diag.Conversion},
	{sql: "left(s, n)", want: `"abc"`},
	{sql: "left(s, none)", want: `null`},
	{sql: "left(mixed, 1)", want: `"V"`},
	{sql: "left(s, 4294967295)", want: `"abc"`},
	{sql: "left(s, 4294967296)", fails: diag.Conversion},
	{sql: "left(s, -9223372036854775808)", want: `""`},
	{sql: "left(s, 9223372036854775808)", fails: diag.TypeMismatch},
	{sql: "left(s, 2.5)", fails: diag.TypeMismatch},
	{sql: "left(s, x)", fails: diag.TypeMismatch},
	{sql: "left(s, s)", fails: diag.TypeMismatch},
	{sql: "left(s, b)", fails: diag.TypeMismatch},
	{sql: "left(day, 4)", fails: diag.TypeMismatch},
	{sql: "left(s)", fails: diag.TypeMismatch},
	{sql: "right('日本語', 2)", want: `"本語"`},
	{sql: "right('日本語', -1)", want: `"本語"`},
	{sql: "right('日本語', -9)", want: `""`},
	{sql: "right('日本語', 0)", want: `""`},
	{sql: "right(s, 9223372036854775807)", want: `"abc"`},
	{sql: "right(s, -9223372036854775808)", want: `""`},

	{sql: "substring('日本語', 2)", want: `"本語"`},
	{sql: "substring('日本語', 2, 1)", want: `"本"`},
	{sql: "substr('日本語', 2, 1)", want: `"本"`},
	{sql: "substring(s, 0)", want: `"abc"`},
	{sql: "substring(s, 1, 0)", want: `""`},
	{sql: "substring(s, zero, 2)", want: `"a"`},
	{sql: "substring(s, -2, 1)", want: `"b"`},
	{sql: "substring(s, -5, 3)", want: `"a"`},
	{sql: "substring(s, 3, -2)", want: `"ab"`},
	{sql: "substring(s, 9)", want: `""`},
	{sql: "substring(s, 1, null)", want: `null`},
	{sql: "substring(s, 4294967295)", want: `""`},
	{sql: "substring(s, 4294967296)", fails: diag.Conversion},
	{sql: "substring(s, -4294967296)", want: `"ab"`},
	{sql: "substring(s, -4294967297)", fails: diag.Conversion},
	{sql: "substring(s, 1, 4294967296)", fails: diag.Conversion},
	{sql: "substring(s)", fails: diag.TypeMismatch},

	{sql: "replace('aaa', 'aa', 'b')", want: `"ba"`},
	{sql: "replace(s, 'B', 'x')", want: `"abc"`},
	{sql: "replace(s, '', 'x')", want: `"abc"`},
	{sql: "replace(s, 'b', '')", want: `"ac"`},
	{sql: "replace(s, 'b', null)", want: `null`},
	{sql: "replace(s, 'b', 5)", fails: diag.TypeMismatch},

	{sql: "split_part('a,b,c', ',', 2)", want: `"b"`},
	{sql: "split_part('a,b,c', ',', -1)", want: `"c"`},
	{sql: "split_part('a,b,c', ',', -3)", want: `"a"`},
	{sql: "split_part('a,b,c', ',', -4)", want: `""`},
	{sql: "split_part('a,b,c', ',', 4)", want: `""`},
	{sql: "split_part('a,b,c', ',', zero)", want: `""`},
	{sql: "split_part('a,b,c', ',', -9223372036854775808)", want: `""`},
	{sql: "split_part(s, '', 2)", want: `"b"`},
	{sql: "split_part('', '', 1)", want: `""`},
	{sql: "split_part(s, null, 1)", want: `null`},
	{sql: "split_part(s, 'b', null)", want: `null`},
	{sql: "split_part(s, 'b', '1')", want: `"a"`},
	{sql: "split_part(s, 'b', 1.5)", fails: diag.TypeMismatch},
	{sql: "split_part(s, 'b')", fails: diag.TypeMismatch},

	{sql: "string_split('a,,b,', ',')", want: `["a","","b",""]`},
	{sql: "string_split('', ',')", want: `[""]`},
	{sql: "string_split('', '')", want: `[]`},
	{sql: "string_split('日本', '')", want: `["日","本"]`},
	{sql: "string_split(s, null)", want: `["abc"]`},
	{sql: "string_split(null, ',')", want: `null`},
	{sql: "string_split(none, none)", want: `null`},
	{sql: "string_split(mixed, '-')", want: `["V","1"]`},
	{sql: "string_split(n, ',')", fails: diag.TypeMismatch},

	{sql: "starts_with(s, 'ab')", want: `true`},
	{sql: "starts_with(s, 'AB')", want: `false`},
	{sql: "starts_with(s, '')", want: `true`},
	{sql: "starts_with(s, none)", want: `null`},
	{sql: "starts_with(mixed, 'V')", want: `true`},
	{sql: "starts_with(day, '2026')", fails: diag.TypeMismatch},
	{sql: "ends_with(s, 'bc')", want: `true`},
	{sql: "ends_with(s, 'abcd')", want: `false`},
	{sql: "contains(s, 'b')", want: `true`},
	{sql: "contains(s, '')", want: `true`},
	{sql: "contains(s, 'B')", want: `false`},
	{sql: "contains(none, 'a')", want: `null`},
	{sql: "contains(s, n)", fails: diag.TypeMismatch},
	{sql: "contains(tags, 'a')", fails: diag.UnsupportedSyntax},

	{sql: "concat(s, n, x, b, day)", want: `"abc52.5true2026-01-02"`},
	{sql: "concat(s, null, 'x')", want: `"abcx"`},
	{sql: "concat(none, none)", want: `""`},
	{sql: "concat(1.50, 'x')", want: `"1.50x"`},
	{sql: "concat(mixed, 'x')", want: `"V-1x"`},
	{sql: "concat(tags, tags)", want: `["a","b","a","b"]`},
	{sql: "concat(none, tags)", want: `["a","b"]`},
	{sql: "concat(tags)", want: `["a","b"]`},
	{sql: "concat(tags, 'c')", fails: diag.TypeMismatch},
	{sql: "concat(tags, nums)", fails: diag.TypeMismatch},
	{sql: "concat()", fails: diag.TypeMismatch},
	{sql: "concat(o, 'x')", fails: diag.UnsupportedSyntax},

	{sql: "concat_ws('-', s, null, n)", want: `"abc-5"`},
	{sql: "concat_ws(',', '', '')", want: `","`},
	{sql: "concat_ws(',', null)", want: `""`},
	{sql: "concat_ws(null, 'a', 'b')", want: `null`},
	{sql: "concat_ws(',', tags, nums, 'c')", want: `"a,b,1,2,c"`},
	{sql: "concat_ws(',', none, 'a')", want: `"a"`},
	{sql: "concat_ws(',', lists)", fails: diag.TypeMismatch},
	{sql: "concat_ws(n, 'a', 'b')", fails: diag.TypeMismatch},
	{sql: "concat_ws(',')", fails: diag.TypeMismatch},
}

// quernStringCases are calls that DuckDB answers and quern stops at on purpose:
// a 0 in the query as a place that counts from 1 (D-005 in
// docs/duckdb-differences.md).
var quernStringCases = []callCase{
	{sql: "split_part(s, 'b', 0)", fails: diag.ZeroIndex},
	{sql: "split_part(s, 'b', -0)", fails: diag.ZeroIndex},
	{sql: "split_part(s, 'b', '0')", fails: diag.ZeroIndex},
	{sql: "split_part(none, 'b', 0)", fails: diag.ZeroIndex},
	{sql: "substring(s, 0, 2)", fails: diag.ZeroIndex},
	{sql: "substr(s, 0, n)", fails: diag.ZeroIndex},
}

func TestStringFunctions(t *testing.T) { runCallCases(t, slices.Concat(stringCases, quernStringCases)) }

// DuckDB counts the characters of the JSON text (D-013 in
// docs/duckdb-differences.md).
func TestLength_refusesMixedTypes(t *testing.T) {
	runCallCases(t, []callCase{{sql: "length(mixed)", fails: diag.TypeMismatch}})
}

func TestStringFunctions_messages(t *testing.T) {
	for sql, want := range map[string]string{
		"left(day, 4)":              "left does not take (DATE, INTEGER): write left(text, count); write ::varchar after a value that is not a text",
		"lower(tags)":               "lower does not take (VARCHAR[]): write lower(text)",
		"lower()":                   "lower needs arguments: write lower(text)",
		"replace(s, 'b', 5)":        "replace does not take (VARCHAR, VARCHAR, INTEGER): write replace(text, part, new); write ::varchar after a value that is not a text",
		"substring(s, 5000000000)":  "the start 5000000000 is out of range: it is from -4294967296 to 4294967295",
		"concat(tags, 'c')":         "concat does not join a list and a VARCHAR: give it only lists, or write concat_ws(separator, list, value) for a text",
		"concat(tags, nums)":        "concat does not join a list of VARCHAR and a list of BIGINT: give it lists of one type",
		"contains(tags, 'a')":       "quern cannot look in a list with contains in this version: list_contains(list, value) is another way to write it",
		"length(mixed)":             "length does not take a column that mixes types: it counts the characters of a text or the elements of a list. json_type tells what a value of the column is",
		"concat_ws(',', lists)":     "concat_ws does not take a list of lists (VARCHAR[][]): give it texts and lists of texts",
		"split_part(s, 'b', false)": "split_part does not take (VARCHAR, VARCHAR, BOOLEAN): write split_part(text, separator, n)",
		"split_part(s, 'b', 0)":     "split_part counts from 1, so there is no part 0: 1 is the first part, and -1 the last",
		"substr(s, 0, 2)":           "substr counts from 1, so with a start of 0 the result has one character less than the length: 1 is the first character, and left(text, length) needs no start",
	} {
		_, _, err := runCall(t, sql)
		if err == nil || err.Error() != want {
			t.Errorf("%s: the error is %v, want %s", sql, err, want)
		}
	}
}
