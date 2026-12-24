package fn

import (
	"slices"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

var jsonCases = []callCase{
	{"json_keys(o)", `VARCHAR[] [["a","b","d","ts","p","q","z"],["a","b","d","ts","p","q","z"],null]`, ""},
	{"json_keys(o, '$.b')", `VARCHAR[] [["c"],["c"],null]`, ""},
	{"json_keys(o, '/b')", `VARCHAR[] [["c"],["c"],null]`, ""},
	{"json_keys(o, 'b')", `VARCHAR[] [["c"],["c"],null]`, ""},
	{"json_keys(o, '$.a')", "VARCHAR[] [[],[],null]", ""},
	{"json_keys(o, '$.y')", "VARCHAR[] [null,null,null]", ""},
	{"json_keys(o, null)", "VARCHAR[] [null,null,null]", ""},
	{"json_keys(o, '$.*')", `VARCHAR[][] [[[],["c"],[],[],[],[],[]],[[],["c"],[],[],[],[],[]],null]`, ""},
	{"json_keys(js)", `VARCHAR[] [["a","a","A"],[],null]`, ""},
	{"json_keys(js, '$.a[2]')", `VARCHAR[] [["b"],null,null]`, ""},
	{"json_keys(js, '$.a[*]')", `VARCHAR[][] [[[],[],["b"]],[],null]`, ""},
	{"json_keys(tags)", "VARCHAR[] [[],[],null]", ""},
	{"json_keys(n)", "VARCHAR[] [[],null,null]", ""},
	{"json_keys(x)", "VARCHAR[] [[],null,null]", ""},
	{"json_keys(b)", "VARCHAR[] [[],null,null]", ""},
	{"json_keys(eo)", "VARCHAR[] [[],[],null]", ""},
	{"json_keys(e)", "VARCHAR[] [[],[],null]", ""},
	{"json_keys(mo)", `VARCHAR[] [["a","b"],[],null]`, ""},
	{"json_keys(none)", "VARCHAR[] [null,null,null]", ""},
	{"json_keys(null)", "VARCHAR[] [null,null,null]", ""},
	{`json_keys('{"a": 1, "a": 2, "": 3}')`, `VARCHAR[] [["a","a",""],["a","a",""],["a","a",""]]`, ""},
	{"json_keys(objs, '$[*]')", `VARCHAR[][] [[["k"],["k"]],[],null]`, ""},
	{"json_keys(s)", "", diag.Conversion},
	{"json_keys(day)", "VARCHAR[] [[],null,null]", ""},
	{"json_keys('{')", "", diag.Conversion},
	{"json_keys(5)", "", diag.TypeMismatch},
	{"json_keys(o, 1)", "", diag.TypeMismatch},
	{"json_keys()", "", diag.TypeMismatch},
	{"json_keys(o, '$.a', '$.b')", "", diag.TypeMismatch},
	{"json_type(o)", `VARCHAR ["OBJECT","OBJECT",null]`, ""},
	{"json_type(o, '$.a')", `VARCHAR ["UBIGINT","NULL",null]`, ""},
	{"json_type(o, '$.b')", `VARCHAR ["OBJECT","OBJECT",null]`, ""},
	{"json_type(o, '$.b.c')", `VARCHAR ["VARCHAR","NULL",null]`, ""},
	{"json_type(o, '$.d')", `VARCHAR ["VARCHAR","NULL",null]`, ""},
	{"json_type(o, '$.p')", `VARCHAR ["DOUBLE","NULL",null]`, ""},
	{"json_type(o, '$.y')", "VARCHAR [null,null,null]", ""},
	{"json_type(o, '$.*')", `VARCHAR[] [["UBIGINT","OBJECT","VARCHAR","VARCHAR","DOUBLE","VARCHAR","NULL"],["NULL","OBJECT","NULL","NULL","NULL","NULL","ARRAY"],null]`, ""},
	{"json_type(o, '$.z[0]')", `VARCHAR [null,"UBIGINT",null]`, ""},
	{"json_type(js)", `VARCHAR ["OBJECT","ARRAY",null]`, ""},
	{"json_type(js, '$.a[1]')", `VARCHAR ["DOUBLE",null,null]`, ""},
	{"json_type(js, '$[0]')", `VARCHAR [null,"BIGINT",null]`, ""},
	{"json_type(js, '$.a[*]')", `VARCHAR[] [["UBIGINT","DOUBLE","OBJECT"],[],null]`, ""},
	{"json_type(tags)", `VARCHAR ["ARRAY","ARRAY",null]`, ""},
	{"json_type(n)", `VARCHAR ["UBIGINT",null,null]`, ""},
	{"json_type(neg)", `VARCHAR ["BIGINT","UBIGINT",null]`, ""},
	{"json_type(x)", `VARCHAR ["DOUBLE",null,null]`, ""},
	{"json_type(b)", `VARCHAR ["BOOLEAN",null,null]`, ""},
	{"json_type(mixed)", `VARCHAR ["VARCHAR","DOUBLE",null]`, ""},
	{"json_type(mo)", `VARCHAR ["OBJECT","VARCHAR",null]`, ""},
	{"json_type(mo, '$.b[0]')", `VARCHAR ["UBIGINT",null,null]`, ""},
	{"json_type(eo)", `VARCHAR ["OBJECT","OBJECT",null]`, ""},
	{"json_type(none)", "VARCHAR [null,null,null]", ""},
	{"json_type(null)", "VARCHAR [null,null,null]", ""},
	{"json_type(1.5)", `VARCHAR ["DOUBLE","DOUBLE","DOUBLE"]`, ""},
	{"json_type(true)", `VARCHAR ["BOOLEAN","BOOLEAN","BOOLEAN"]`, ""},
	{"json_type('null')", `VARCHAR ["NULL","NULL","NULL"]`, ""},
	{"json_type('-0')", `VARCHAR ["BIGINT","BIGINT","BIGINT"]`, ""},
	{"json_type('18446744073709551615')", `VARCHAR ["UBIGINT","UBIGINT","UBIGINT"]`, ""},
	{"json_type('18446744073709551616')", `VARCHAR ["DOUBLE","DOUBLE","DOUBLE"]`, ""},
	{"json_type('-9223372036854775809')", `VARCHAR ["DOUBLE","DOUBLE","DOUBLE"]`, ""},
	{"json_type('NaN')", `VARCHAR ["DOUBLE","DOUBLE","DOUBLE"]`, ""},
	{"json_type(5)", "", diag.TypeMismatch},
	{"json_type(o, 0)", "", diag.TypeMismatch},
	{"json_type(o, n)", "", diag.TypeMismatch},
	{"json_type(s)", "", diag.Conversion},
	{"json_extract_string(o, '$')", `VARCHAR ["{\"a\":1,\"b\":{\"c\":\"x\"},\"d\":\"2026-01-02\",\"ts\":\"2026-01-02 12:04:05+09\",\"p\":12.5,\"q\":\"it's \\\"q\\\"\",\"z\":null}","{\"a\":null,\"b\":{\"c\":null},\"d\":null,\"ts\":null,\"p\":null,\"q\":null,\"z\":[1]}",null]`, ""},
	{"json_extract_string(o, '')", `VARCHAR ["{\"a\":1,\"b\":{\"c\":\"x\"},\"d\":\"2026-01-02\",\"ts\":\"2026-01-02 12:04:05+09\",\"p\":12.5,\"q\":\"it's \\\"q\\\"\",\"z\":null}","{\"a\":null,\"b\":{\"c\":null},\"d\":null,\"ts\":null,\"p\":null,\"q\":null,\"z\":[1]}",null]`, ""},
	{"json_extract_string(o, '$.a')", `VARCHAR ["1",null,null]`, ""},
	{"json_extract_string(o, 'a')", `VARCHAR ["1",null,null]`, ""},
	{"json_extract_string(o, '/a')", `VARCHAR ["1",null,null]`, ""},
	{"json_extract_string(o, '$.b.c')", `VARCHAR ["x",null,null]`, ""},
	{"json_extract_string(o, '/b/c')", `VARCHAR ["x",null,null]`, ""},
	{"json_extract_string(o, '/b/c/d')", "VARCHAR [null,null,null]", ""},
	{`json_extract_string(o, '$."b"."c"')`, `VARCHAR ["x",null,null]`, ""},
	{"json_extract_string(o, '$.b')", `VARCHAR ["{\"c\":\"x\"}","{\"c\":null}",null]`, ""},
	{"json_extract_string(o, '$.d')", `VARCHAR ["2026-01-02",null,null]`, ""},
	{"json_extract_string(o, '$.ts')", `VARCHAR ["2026-01-02 12:04:05+09",null,null]`, ""},
	{"json_extract_string(o, '$.p')", `VARCHAR ["12.5",null,null]`, ""},
	{"json_extract_string(o, '$.q')", `VARCHAR ["it's \"q\"",null,null]`, ""},
	{"json_extract_string(o, '$.A')", "VARCHAR [null,null,null]", ""},
	{"json_extract_string(o, '$.*')", `VARCHAR[] [["1","{\"c\":\"x\"}","2026-01-02","2026-01-02 12:04:05+09","12.5","it's \"q\"",null],[null,"{\"c\":null}",null,null,null,null,"[1]"],null]`, ""},
	{"json_extract_string(o, '$.z')", `VARCHAR [null,"[1]",null]`, ""},
	{"json_extract_string(o, '$.z[0]')", `VARCHAR [null,"1",null]`, ""},
	{"json_extract_string(o, null)", "VARCHAR [null,null,null]", ""},
	{"json_extract_string(o, s)", "VARCHAR [null,null,null]", ""},
	{"json_extract_string(tags, '$[0]')", `VARCHAR ["b",null,null]`, ""},
	{"json_extract_string(tags, '/1')", `VARCHAR ["a",null,null]`, ""},
	{"json_extract_string(tags, '$[-1]')", `VARCHAR ["a",null,null]`, ""},
	{"json_extract_string(tags, '$[#-2]')", `VARCHAR ["b",null,null]`, ""},
	{"json_extract_string(tags, '$[#]')", "VARCHAR [null,null,null]", ""},
	{"json_extract_string(tags, '$[*]')", `VARCHAR[] [["b","a"],[],null]`, ""},
	{"json_extract_string(tags, 0)", `VARCHAR ["b",null,null]`, ""},
	{"json_extract_string(tags, -1)", `VARCHAR ["a",null,null]`, ""},
	{"json_extract_string(nums, n)", "VARCHAR [null,null,null]", ""},
	{"json_extract_string(nums, neg)", "", diag.TypeMismatch},
	{"json_extract_string(nums, '0')", "VARCHAR [null,null,null]", ""},
	{"json_extract_string(tags, '$')", `VARCHAR ["[\"b\",\"a\"]","[]",null]`, ""},
	{"json_extract_string(days, '$')", `VARCHAR ["[\"2026-01-02\",\"2025-01-01\"]","[]",null]`, ""},
	{"json_extract_string(ts, '$')", `VARCHAR ["2026-01-02 12:04:05+09",null,null]`, ""},
	{"json_extract_string(day, '$')", `VARCHAR ["2026-01-02",null,null]`, ""},
	{"json_extract_string(t, '$')", `VARCHAR ["03:04:05",null,null]`, ""},
	{"json_extract_string(u, '$')", `VARCHAR ["550e8400-e29b-41d4-a716-446655440000",null,null]`, ""},
	{"json_extract_string(objs, '$[*].k')", `VARCHAR[] [["2","1"],[],null]`, ""},
	{"json_extract_string(objs, '$[1]')", `VARCHAR ["{\"k\":1}",null,null]`, ""},
	{"json_extract_string(js, '$')", `VARCHAR ["{\"a\":[1,2.5,{\"b\":null}],\"a\":2,\"A\":3}","[-1]",null]`, ""},
	{"json_extract_string(js, '$.a')", `VARCHAR ["[1,2.5,{\"b\":null}]",null,null]`, ""},
	{"json_extract_string(js, '$.A')", `VARCHAR ["3",null,null]`, ""},
	{"json_extract_string(js, '$.a[1]')", `VARCHAR ["2.5",null,null]`, ""},
	{"json_extract_string(js, '$.a[2].b')", "VARCHAR [null,null,null]", ""},
	{"json_extract_string(js, '$.a[*].b')", "VARCHAR[] [[null],[],null]", ""},
	{"json_extract_string(js, '$[0]')", `VARCHAR [null,"-1",null]`, ""},
	{"json_extract_string(x, '$')", `VARCHAR ["2.5",null,null]`, ""},
	{"json_extract_string(b, '$')", `VARCHAR ["true",null,null]`, ""},
	{"json_extract_string(n, '$')", `VARCHAR ["5",null,null]`, ""},
	{"json_extract_string(neg, '$')", `VARCHAR ["-3","4",null]`, ""},
	{"json_extract_string(eo, '$')", `VARCHAR ["{}","{}",null]`, ""},
	{"json_extract_string(e, '$')", `VARCHAR ["[]","[]",null]`, ""},
	{"json_extract_string(none, '$')", "VARCHAR [null,null,null]", ""},
	{"json_extract_string(null, '$')", "VARCHAR [null,null,null]", ""},
	{"json_extract_string(mixed, '$')", `VARCHAR ["V-1","7.5",null]`, ""},
	{"json_extract_string(mo, '$')", `VARCHAR ["{\"a\":1.5,\"b\":[1]}","text",null]`, ""},
	{"json_extract_string(mo, '$.a')", `VARCHAR ["1.5",null,null]`, ""},
	{"json_extract_string(1.50, '$')", `VARCHAR ["1.5","1.5","1.5"]`, ""},
	{"json_extract_string(true, '$')", `VARCHAR ["true","true","true"]`, ""},
	{"json_extract_string(5, '$')", "", diag.TypeMismatch},
	{"json_extract_string(o)", "", diag.TypeMismatch},
	{"json_extract_string(o, 1.5)", "", diag.TypeMismatch},
	{"json_extract_string(o, x)", "", diag.TypeMismatch},
	{"json_extract_string(o, true)", "", diag.TypeMismatch},
	{"json_extract_string(o, day)", "", diag.TypeMismatch},
	{"json_extract_string(o, tags)", "", diag.UnsupportedSyntax},
	{"json_extract_string(o, '$.')", "", diag.SQLSyntax},
	{"json_extract_string(o, '$x')", "", diag.SQLSyntax},
	{"json_extract_string(o, '$.a[')", "", diag.SQLSyntax},
	{"json_extract_string(o, '$.a[x]')", "", diag.SQLSyntax},
	{`json_extract_string(o, '$.""')`, "", diag.SQLSyntax},
	{"json_extract_string(s, '$')", "", diag.Conversion},

	// DuckDB runs these.
	{"json_extract_string(o, '$..a')", "", diag.UnsupportedSyntax},
	{"json_extract_string(o, '$.**')", "", diag.UnsupportedSyntax},
	{"json_type(340282366920938463463374607431768211456)", "", diag.UnsupportedSyntax},
}

// quernJSONCases are calls that differ in DuckDB on purpose: an object has only
// the keys that its row has (D-031 in docs/duckdb-differences.md), and a path in
// the query that would name one key with dots in it stops (D-032).
var quernJSONCases = []callCase{
	{"json_keys(gap)", `VARCHAR[] [["a","b"],["b","z"],null]`, ""},
	{"json_keys(gap, '$.b')", `VARCHAR[] [["c","d"],[],null]`, ""},
	{"json_keys(gap, '$.*')", `VARCHAR[][] [[[],["c","d"]],[[],[]],null]`, ""},
	{"json_keys(gap, '$.z[*]')", `VARCHAR[][] [[],[["x"],["y"]],null]`, ""},
	{"json_type(gap, '$.a')", `VARCHAR ["UBIGINT",null,null]`, ""},
	{"json_type(gap, '$.b.c')", `VARCHAR ["NULL",null,null]`, ""},
	{"json_type(gap, '$.*')", `VARCHAR[] [["UBIGINT","OBJECT"],["OBJECT","ARRAY"],null]`, ""},
	{"json_extract_string(gap, '$')", `VARCHAR ["{\"a\":1,\"b\":{\"c\":null,\"d\":2}}","{\"b\":{},\"z\":[{\"x\":1},{\"y\":null}]}",null]`, ""},
	{"json_extract_string(gap, '$.*')", `VARCHAR[] [["1","{\"c\":null,\"d\":2}"],["{}","[{\"x\":1},{\"y\":null}]"],null]`, ""},
	{"json_extract_string(gap, '$.z[0].x')", `VARCHAR [null,"1",null]`, ""},

	{"json_extract_string(o, 'b.c')", "", diag.SQLSyntax},
	{"json_extract_string(o, '.a')", "", diag.SQLSyntax},
	{"json_type(tags, 'a[0]')", "", diag.SQLSyntax},
	{"json_keys(none, '[0]')", "", diag.SQLSyntax},
	{"json_extract_string(o, 'a b')", "VARCHAR [null,null,null]", ""},
}

// mixedListCases look into a list that mixes types and has a null. DuckDB 2.0.1
// has a bug there: it puts the four letters NULL into the JSON, and cannot read
// that.
var mixedListCases = []callCase{
	{"json_type(mx)", `VARCHAR ["ARRAY","ARRAY",null]`, ""},
	{"json_type(mx, '$[*]')", `VARCHAR[] [["UBIGINT","VARCHAR","NULL","OBJECT"],[],null]`, ""},
	{"json_extract_string(mx, '$')", `VARCHAR ["[1,\"a\",null,{\"z\":1.5}]","[]",null]`, ""},
	{"json_extract_string(mx, '$[3].z')", `VARCHAR ["1.5",null,null]`, ""},
	{"json_extract_string(mx, 2)", "VARCHAR [null,null,null]", ""},
	{"json_keys(mx, '$[-1]')", `VARCHAR[] [["z"],null,null]`, ""},
}

func TestJSONFunctions(t *testing.T) {
	runLoadedCases(t, slices.Concat(jsonCases, quernJSONCases, mixedListCases))
}

func TestJSONFunctions_messages(t *testing.T) {
	columns := map[string]callColumn{
		"o":     callColumns["o"],
		"tags":  callColumns["tags"],
		"title": {value.VarcharType, value.Varchar("Paint the sign")},
		"wrong": {value.VarcharType, value.Varchar("$.a[")},
		"star":  {value.VarcharType, value.Varchar("$.*")},
		"deep":  {value.VarcharType, value.Varchar("$..a")},
	}
	for sql, want := range map[string]struct {
		kind    diag.Kind
		message string
	}{
		"json_keys()":     {diag.TypeMismatch, "json_keys needs an argument: write json_keys(json), or json_keys(json, '$.a[0]')"},
		"json_type(o, 0)": {diag.TypeMismatch, "json_type does not take (STRUCT(a BIGINT), INTEGER): write json_type(json), or json_type(json, '$.a[0]')"},
		"json_extract_string(o)": {diag.TypeMismatch,
			"json_extract_string does not take (STRUCT(a BIGINT)): write json_extract_string(json, '$.a[0]')"},
		"json_extract_string(o, 'a.b')": {diag.SQLSyntax,
			`the path 'a.b' does not start with $: write '$.a.b', or '$."a.b"' for the key with this whole name`},
		"json_extract_string(o, '[0]')": {diag.SQLSyntax,
			`the path '[0]' does not start with $: write '$[0]', or '$."[0]"' for the key with this whole name`},
		`json_extract_string(o, 'it''s "a..b"')`: {diag.SQLSyntax,
			`the path 'it''s "a..b"' does not start with $: a path is written as '$.a.b[0]', and '$."it''s \"a..b\""' is the key with this whole name`},
		"json_extract_string(o, '$a')": {diag.SQLSyntax,
			"the path '$a' cannot be read from 'a' on: write .key or [index]"},
		"json_extract_string(o, '$.a.')": {diag.SQLSyntax,
			`the path '$.a.' cannot be read from '.' on: a key has to follow the dot, as in .name or ."a.b"`},
		`json_extract_string(o, '$."a')`: {diag.SQLSyntax,
			`the path '$."a' cannot be read from '."a' on: a key in quotes needs a character and a second quote, as in ."a.b"`},
		"json_extract_string(o, '$.a[x].b')": {diag.SQLSyntax,
			"the path '$.a[x].b' cannot be read from '[x].b' on: an index is a number as in [0], [-1] for the last element, or [*]"},
		`json_extract_string(o, 'a\')`: {diag.SQLSyntax,
			`the path 'a\' cannot be read: write \\ for a backslash at the end of a key`},
		"json_extract_string(o, '$.b..a')": {diag.UnsupportedSyntax,
			"quern cannot look at every depth of a JSON in this version, as the path '$.b..a' does from '..a' on: name each key, or write * for every one"},
		"json_extract_string(o, tags)": {diag.UnsupportedSyntax,
			"quern cannot read a list of paths with json_extract_string in this version: call it once for each path"},
		"json_type(title)": {diag.Conversion, "the string 'Paint the sign' cannot be converted to JSON"},
		"json_type(o, wrong)": {diag.Conversion,
			"the path '$.a[' cannot be read from '[' on: an index is a number as in [0], [-1] for the last element, or [*]"},
		"json_type(o, star)": {diag.Conversion,
			"the path '$.*' finds several values, so it has to be a string in the query: the type of the result depends on it"},
		"json_type(o, deep)": {diag.UnsupportedSyntax,
			"quern cannot look at every depth of a JSON in this version, as the path '$..a' does from '..a' on: name each key, or write * for every one"},
	} {
		_, _, err := evalCall(t, sql, columns)
		if err == nil {
			t.Errorf("%s: no error, want %s", sql, want.message)
		} else if de := asDiag(t, err); de.Kind != want.kind || de.Message != want.message {
			t.Errorf("%s: the error is %s: %s\nwant %s: %s", sql, de.Kind, de.Message, want.kind, want.message)
		}
	}
}

// Only a literal can have a *, and only a literal whole number is refused as the
// JSON itself.
func TestJSONFunctions_argumentsWithoutAConstant(t *testing.T) {
	number := []Operand{computed(value.IntegerType)}
	impl, err := bind(t, "json_type", number)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := impl.Scalar(Values{value.BigInt(5)}); err != nil || v.Str() != "UBIGINT" {
		t.Errorf("json_type(5::integer) = %q, %v, want UBIGINT", v.Str(), err)
	}
	if _, err := bind(t, "json_type", []Operand{column(value.Type{Kind: value.KindMap})}); err == nil || asDiag(t, err).Kind != diag.UnsupportedSyntax {
		t.Errorf("json_type of a MAP: %v, want an %s error", err, diag.UnsupportedSyntax)
	}
}
