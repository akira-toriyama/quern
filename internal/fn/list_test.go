package fn

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

var listCases = []callCase{
	{"list_sum(nums)", "HUGEINT [3,null,null]", ""},
	{"list_sum(xs)", "DOUBLE [3.5,null,null]", ""},
	{"list_sum(bs)", "HUGEINT [1,null,null]", ""},
	{"list_sum(nn)", "HUGEINT [null,null,null]", ""},
	{"list_sum(none)", `"NULL" [null,null,null]`, ""},
	{"list_sum(null)", `"NULL" [null,null,null]`, ""},
	{"list_sum(tags)", "", diag.TypeMismatch},
	{"list_sum(days)", "", diag.TypeMismatch},
	{"list_sum(lists)", "", diag.TypeMismatch},
	{"list_sum(objs)", "", diag.TypeMismatch},
	{"list_sum(mx)", "", diag.TypeMismatch},
	{"list_sum(s)", "", diag.TypeMismatch},
	// An object without a key in any row is an object, and no list.
	{"list_sum(eo)", "", diag.TypeMismatch},
	{"list_max(eo)", "", diag.TypeMismatch},
	{"list_sort(eo)", "", diag.TypeMismatch},
	{"list_contains(eo, 1)", "", diag.TypeMismatch},
	{"list_distinct(eo)", "", diag.TypeMismatch},
	{"list_sum('[1, 2]')", "", diag.TypeMismatch},
	{"list_sum(n)", "", diag.TypeMismatch},
	{"list_sum(o)", "", diag.TypeMismatch},
	{"list_sum()", "", diag.TypeMismatch},
	{"list_sum(nums, 1)", "", diag.TypeMismatch},
	{"list_min(nums)", "BIGINT [1,null,null]", ""},
	{"list_max(nums)", "BIGINT [2,null,null]", ""},
	{"list_min(xs)", "DOUBLE [1.5,null,null]", ""},
	{"list_max(xs)", "DOUBLE [2.0,null,null]", ""},
	{"list_min(bs)", "BOOLEAN [false,null,null]", ""},
	{"list_max(tags)", `VARCHAR ["b",null,null]`, ""},
	{"list_min(tags)", `VARCHAR ["a",null,null]`, ""},
	{"list_min(days)", `DATE ["2025-01-01",null,null]`, ""},
	{"list_max(days)", `DATE ["2026-01-02",null,null]`, ""},
	{"list_max(lists)", `VARCHAR[] [["b"],null,null]`, ""},
	{"list_min(objs)", `STRUCT(k BIGINT) [{"k":1},null,null]`, ""},
	{"list_max(nn)", `"NULL" [null,null,null]`, ""},
	{"list_min(none)", `"NULL" [null,null,null]`, ""},
	{"list_min(s)", "", diag.TypeMismatch},
	{"list_max(n)", "", diag.TypeMismatch},
	{"list_max(mixed)", "", diag.TypeMismatch},
	{"list_contains(tags, 'a')", "BOOLEAN [true,false,null]", ""},
	{"list_contains(nums, null)", "BOOLEAN [null,false,null]", ""},
	{"list_contains(nums, 3)", "BOOLEAN [false,false,null]", ""},
	{"list_sort(nums)", "BIGINT[] [[1,2,null],[],null]", ""},
	{"list_sort(nums, 'desc')", "BIGINT[] [[2,1,null],[],null]", ""},
	{"list_sort(nums, 'DESC', 'Nulls First')", "BIGINT[] [[null,2,1],[],null]", ""},
	{"list_sort(nums, 'asc', 'nulls_first')", "BIGINT[] [[null,1,2],[],null]", ""},
	{"list_sort(nums, 'default', 'default')", "BIGINT[] [[1,2,null],[],null]", ""},
	{"list_sort(nums, 'descending', 'nulls last')", "BIGINT[] [[2,1,null],[],null]", ""},
	{"list_sort(tags)", `VARCHAR[] [["a","b"],[],null]`, ""},
	{"list_sort(xs, 'desc')", "DOUBLE[] [[2.0,1.5],[],null]", ""},
	{"list_sort(days)", `DATE[] [["2025-01-01","2026-01-02"],[],null]`, ""},
	{"list_sort(bs)", "BOOLEAN[] [[false,true],[],null]", ""},
	{"list_sort(lists)", `VARCHAR[][] [[[],["b"]],[],null]`, ""},
	{"list_sort(objs)", `STRUCT(k BIGINT)[] [[{"k":1},{"k":2}],[],null]`, ""},
	{"list_sort(nn)", `"NULL"[] [[null,null],[],null]`, ""},
	{"list_sort(none)", `"NULL" [null,null,null]`, ""},
	{"list_sort(null)", `"NULL" [null,null,null]`, ""},
	{"list_sort(nums, null)", `"NULL" [null,null,null]`, ""},
	{"list_sort(nums, 'asc', null)", `"NULL" [null,null,null]`, ""},
	// An order or a place of the NULLs that is a column of nulls is the NULL that
	// the query writes (D-010).
	{"list_sort(nums, none)", `"NULL" [null,null,null]`, ""},
	{"list_sort(nums, 'desc', none)", `"NULL" [null,null,null]`, ""},
	{"list_sort(nums, none, 'nulls first')", `"NULL" [null,null,null]`, ""},
	{"list_sort(nums, 'up', none)", `"NULL" [null,null,null]`, ""},
	{"list_sort(none, none)", `"NULL" [null,null,null]`, ""},
	{"list_sort(nums, 'up')", "", diag.SQLSyntax},
	{"list_sort(nums, 'order default')", "", diag.SQLSyntax},
	{"list_sort(nums, 'asc', 'first')", "", diag.SQLSyntax},
	{"list_sort(nums, 1)", "", diag.TypeMismatch},
	{"list_sort(nums, day)", "", diag.TypeMismatch},
	{"list_sort(nums, 'asc', 'nulls last', 1)", "", diag.TypeMismatch},
	{"list_sort()", "", diag.TypeMismatch},
	{"list_sort(s)", "", diag.TypeMismatch},
	{"list_sort(n)", "", diag.TypeMismatch},
	{"list_distinct(same)", "DOUBLE[] [[1.0],[],null]", ""},
	{"list_distinct(nn)", `"NULL"[] [[],[],null]`, ""},
	{"list_distinct(none)", `"NULL" [null,null,null]`, ""},
	{"list_distinct(null)", `"NULL" [null,null,null]`, ""},
	{"list_distinct(s)", "", diag.TypeMismatch},
	{"list_distinct(tags, 1)", "", diag.TypeMismatch},
	{"list_distinct()", "", diag.TypeMismatch},
	{"array_to_string(tags, ', ')", `VARCHAR ["b, a","",null]`, ""},
	{"array_to_string(tags, '')", `VARCHAR ["ba","",null]`, ""},
	{"array_to_string(tags, null)", `VARCHAR ["b,a","",null]`, ""},
	{"array_to_string(nums, '-')", `VARCHAR ["2-1","",null]`, ""},
	{"array_to_string(xs, ' ')", `VARCHAR ["1.5 2.0","",null]`, ""},
	{"array_to_string(bs, ' ')", `VARCHAR ["true false","",null]`, ""},
	{"array_to_string(days, ' ')", `VARCHAR ["2026-01-02 2025-01-01","",null]`, ""},
	{"array_to_string(nn, ',')", `VARCHAR [null,"",null]`, ""},
	{"array_to_string(e, ',')", `VARCHAR ["","",null]`, ""},
	{"array_to_string(none, ',')", "VARCHAR [null,null,null]", ""},
	{"array_to_string(null, ',')", "VARCHAR [null,null,null]", ""},
	{"array_to_string(tags, n)", "", diag.TypeMismatch},
	{"array_to_string(tags, day)", "", diag.TypeMismatch},
	{"array_to_string(tags, 1)", "", diag.TypeMismatch},
	{"array_to_string(tags)", "", diag.TypeMismatch},
	{"array_to_string(tags, ',', ',')", "", diag.TypeMismatch},
	{"array_to_string(n, ',')", "", diag.TypeMismatch},
	{"array_to_string(o, ',')", "", diag.TypeMismatch},
	{"array_to_string(day, ',')", "", diag.TypeMismatch},

	{"list_extract(tags, 1)", `VARCHAR ["b",null,null]`, ""},
	{"list_extract(tags, -1)", `VARCHAR ["a",null,null]`, ""},
	{"list_extract(tags, 3)", "VARCHAR [null,null,null]", ""},
	{"list_extract(tags, -3)", "VARCHAR [null,null,null]", ""},
	{"list_extract(tags, '2')", `VARCHAR ["a",null,null]`, ""},
	{"list_extract(nums, 2)", "BIGINT [null,null,null]", ""},
	{"list_extract(nums, -1)", "BIGINT [1,null,null]", ""},
	{"list_extract(days, 1)", `DATE ["2026-01-02",null,null]`, ""},
	{"list_extract(lists, 1)", `VARCHAR[] [["b"],null,null]`, ""},
	{"list_extract(objs, 2)", `STRUCT(k BIGINT) [{"k":1},null,null]`, ""},
	{"list_extract(mx, 2)", `JSON ["a",null,null]`, ""},
	{"list_extract(nn, 1)", `"NULL" [null,null,null]`, ""},
	{"list_extract(s, 2)", `VARCHAR ["b",null,null]`, ""},
	{"list_extract(s, -1)", `VARCHAR ["c",null,null]`, ""},
	{"list_extract(s, 9)", `VARCHAR ["",null,null]`, ""},
	{"list_extract(s, -9)", `VARCHAR ["",null,null]`, ""},
	{"list_extract('héllo', 2)", `VARCHAR ["é","é","é"]`, ""},
	{"list_extract(tags, null)", `"NULL" [null,null,null]`, ""},
	{"list_extract(s, null)", "VARCHAR [null,null,null]", ""},
	{"list_extract(s, 4294967296)", "", diag.Conversion},
	{"list_extract(tags, 'x')", "", diag.Conversion},
	{"list_extract(tags, 1.5)", "", diag.TypeMismatch},
	{"list_extract(tags, x)", "", diag.TypeMismatch},
	{"list_extract(tags, s)", "", diag.TypeMismatch},
	{"list_extract(tags, b)", "", diag.TypeMismatch},
	{"list_extract(s, neg)", "", diag.TypeMismatch},
	{"list_extract(tags, 99999999999999999999)", "", diag.TypeMismatch},
	{"list_extract(n, 1)", "", diag.TypeMismatch},
	{"list_extract(day, 1)", "", diag.TypeMismatch},
	{"list_extract(o, 1)", "", diag.TypeMismatch},
	{"list_extract(o, 'a')", "", diag.TypeMismatch},
	{"list_extract(tags)", "", diag.TypeMismatch},
	{"list_extract(tags, 1, 2)", "", diag.TypeMismatch},

	// DuckDB runs these.
	{"array_to_string(lists, ',')", "", diag.UnsupportedSyntax},
	{"array_to_string(objs, ',')", "", diag.UnsupportedSyntax},
	{"array_to_string(s, ',')", "", diag.UnsupportedSyntax},
	{"array_to_string('[a, b]', ',')", "", diag.UnsupportedSyntax},
	{"list_extract(tags, n)", "", diag.UnsupportedSyntax},
	{"list_extract(s, n)", "", diag.UnsupportedSyntax},
}

// quernListCases are calls that differ in DuckDB on purpose: the elements that
// mix types compare and print without the quotes of JSON (D-013), a number and a
// boolean find only an element of their own type (D-035), a list that is empty in
// every row has no type (D-009), and list_distinct has an order (D-007).
// list_extract is list[n]: a position 0 is an error (D-005), a column that mixes
// types is one too, where DuckDB takes a character of its JSON text (D-013), as
// is an object without a key in any row, which DuckDB has as a JSON (D-009), and
// the element of a NULL is a NULL of no type (D-009, D-010), where DuckDB has a
// VARCHAR.
var quernListCases = []callCase{
	{"list_extract(tags, 0)", "", diag.ZeroIndex},
	{"list_extract(tags, '0')", "", diag.ZeroIndex},
	{"list_extract(s, 0)", "", diag.ZeroIndex},
	{"list_extract(nn, 0)", "", diag.ZeroIndex},
	{"list_extract(e, 0)", "", diag.ZeroIndex},
	{"list_extract(mixed, 1)", "", diag.TypeMismatch},
	{"list_extract(eo, 1)", "", diag.TypeMismatch},
	{"list_extract(e, 1)", `"NULL" [null,null,null]`, ""},
	{"list_extract(none, 1)", `"NULL" [null,null,null]`, ""},
	{"list_extract(null, 1)", `"NULL" [null,null,null]`, ""},
	{"list_extract(null, 0)", `"NULL" [null,null,null]`, ""},
	{"list_min(mx)", "JSON [1,null,null]", ""},
	{"list_sort(mx)", `JSON[] [[1,"a",{"z":1.5},null],[],null]`, ""},
	{"list_sort(mx, 'desc', 'nulls first')", `JSON[] [[null,{"z":1.5},"a",1],[],null]`, ""},
	{"array_to_string(mx, ' ')", `VARCHAR ["1 a {\"z\":1.50}","",null]`, ""},
	{"array_to_string(mixed, ',')", "", diag.UnsupportedSyntax},
	{"list_sum(e)", "HUGEINT [null,null,null]", ""},
	{"list_max(e)", `"NULL" [null,null,null]`, ""},
	{"list_sort(e)", `"NULL"[] [[],[],null]`, ""},
	{"list_contains(two, 1)", "BOOLEAN [true,false,null]", ""},
	{"list_contains(two, 1.0)", "BOOLEAN [true,false,null]", ""},
	{"list_contains(two, 0)", "BOOLEAN [false,false,null]", ""},
	{"list_contains(two, true)", "BOOLEAN [true,false,null]", ""},
	{"list_contains(two, false)", "BOOLEAN [false,false,null]", ""},
	{"list_contains(two, '1')", "BOOLEAN [true,false,null]", ""},
	{"list_contains(two, x)", "BOOLEAN [false,null,null]", ""},
	{"list_contains(mx, x)", "BOOLEAN [false,false,null]", ""},
	{"list_contains(nums, x)", "BOOLEAN [false,false,null]", ""},
	{"list_distinct(tags)", `VARCHAR[] [["b","a"],[],null]`, ""},
	{"list_distinct(nums)", "BIGINT[] [[2,1],[],null]", ""},
	{"list_distinct(bs)", "BOOLEAN[] [[true,false],[],null]", ""},
	{"list_distinct(two)", `JSON[] [[true,1,"1"],["x"],null]`, ""},
	{"list_distinct(e)", `"NULL"[] [[],[],null]`, ""},
}

// The elements that a value can be equal to, where one of the two is of a column
// that mixes types: those of its own type, and the NULLs.
func TestOfOneType(t *testing.T) {
	number := value.Type{Kind: value.KindNumber}
	boolean := value.Type{Kind: value.KindNumber, Elem: &value.BooleanType}
	ints := value.List([]value.Value{value.BigInt(1), value.Null, value.BigInt(10)})
	bools := value.List([]value.Value{value.Boolean(true)})
	mixes := value.List([]value.Value{value.JSON("1"), value.JSON(`"1"`), value.JSON("true"), value.JSONNull})
	for _, c := range []struct {
		list     value.Value
		elem     value.Type
		x        value.Value
		xType    value.Type
		common   value.Type
		contains string
		elems    int
	}{
		{ints, value.BigIntType, value.JSON("10.0"), value.JSONType, number, "true", 3},
		{ints, value.BigIntType, value.JSON("7"), value.JSONType, number, "false", 3},
		{ints, value.BigIntType, value.JSON(`"10"`), value.JSONType, number, "false", 1},
		{ints, value.BigIntType, value.JSON(`"a"`), value.JSONType, number, "false", 1},
		{ints, value.BigIntType, value.JSON("true"), value.JSONType, number, "false", 1},
		{ints, value.BigIntType, value.JSON("[10]"), value.JSONType, number, "false", 1},
		{ints, value.BigIntType, value.JSON(`{"k":10}`), value.JSONType, number, "false", 1},
		{ints, value.BigIntType, value.JSONNull, value.JSONType, number, "NULL", 3},
		{bools, value.BooleanType, value.JSON("true"), value.JSONType, boolean, "true", 1},
		{bools, value.BooleanType, value.JSON("false"), value.JSONType, boolean, "false", 1},
		{bools, value.BooleanType, value.JSON("1"), value.JSONType, boolean, "false", 0},
		{bools, value.BooleanType, value.JSON(`"true"`), value.JSONType, boolean, "false", 0},
		{mixes, value.JSONType, value.BigInt(1), value.BigIntType, number, "true", 2},
		{mixes, value.JSONType, value.Boolean(true), value.BooleanType, boolean, "true", 2},
		{value.List(nil), value.BigIntType, value.JSONNull, value.JSONType, number, "false", 0},
		{value.Null, value.BigIntType, value.JSON("1"), value.JSONType, number, "NULL", 0},
	} {
		elems, x := OfOneType(c.list, c.x, value.ListOf(c.elem), c.xType, c.common)
		got := "NULL"
		if v := contains(elems, x); !v.IsNull() {
			got = v.Text()
		}
		if got != c.contains {
			t.Errorf("%s in the %s[] %s = %s, want %s", c.x.Text(), c.elem, c.list.Text(), got, c.contains)
		}
		if !elems.IsNull() && len(elems.Elems()) != c.elems {
			t.Errorf("%s in the %s[] %s: %d elements are left, want %d", c.x.Text(), c.elem, c.list.Text(), len(elems.Elems()), c.elems)
		}
	}
}

func TestListFunctions(t *testing.T) { runLoadedCases(t, slices.Concat(listCases, quernListCases)) }

func TestListFunctions_messages(t *testing.T) {
	for sql, want := range map[string]string{
		"list_sum(tags)":                  "list_sum adds numbers and booleans, and the elements of this list have the type VARCHAR. quern cannot convert the elements of a list in this version: use jq or DuckDB",
		"list_max(s)":                     "list_max does not take (VARCHAR): write list_max(list)",
		"list_sort(nums, 'up')":           "the order in list_sort is 'asc' or 'desc', and not 'up'",
		"list_sort(nums, s)":              "the order in list_sort has to be one string for all the rows, and this one has a value for each row: write it in quotes, as in list_sort(list, 'desc', 'nulls first')",
		"list_sort(nums, 'desc', s)":      "the place of the NULLs in list_sort has to be one string for all the rows, and this one has a value for each row: write it in quotes, as in list_sort(list, 'desc', 'nulls first')",
		"list_sort(nums, upper(s))":       "the order in list_sort has to be one string for all the rows, and this one has a value for each row: write it in quotes, as in list_sort(list, 'desc', 'nulls first')",
		"list_sort(nums, '', '')":         "the order in list_sort is 'asc' or 'desc', and not ''",
		"array_to_string(tags, s)":        "the separator in array_to_string has to be one string for all the rows, and this one has a value for each row: write it in quotes, as in array_to_string(list, ', ')",
		"array_to_string(tags, upper(s))": "the separator in array_to_string has to be one string for all the rows, and this one has a value for each row: write it in quotes, as in array_to_string(list, ', ')",
		"array_to_string(tags)":           "array_to_string does not take (VARCHAR[]): write array_to_string(list, ', ')",
		"array_to_string(s, ',')":         "quern cannot read a text as a list in this version: array_to_string joins the elements of a list, as in array_to_string(tags, ', ')",
		"array_to_string(mixed, ',')":     "quern cannot read a column that mixes types as a list in this version: array_to_string joins the elements of a list, as in array_to_string(tags, ', ')",
	} {
		_, _, err := runCall(t, sql)
		if err == nil || err.Error() != want {
			t.Errorf("%s: the error is %v, want %s", sql, err, want)
		}
	}
	// The same for a value of each row that is no column of the input, as one
	// that a query in FROM makes, and one of an input without rows. Only a
	// constant that DuckDB computes is one that quern does not.
	for _, c := range []struct {
		name string
		sep  Operand
		kind diag.Kind
		want string
	}{
		{"a value of each row", Operand{Type: value.VarcharType, PerRow: true}, diag.TypeMismatch,
			"the separator in array_to_string has to be one string for all the rows, and this one has a value for each row: write it in quotes, as in array_to_string(list, ', ')"},
		{"a NULL of no type of each row", Operand{Type: value.NullType, PerRow: true}, diag.TypeMismatch,
			"the separator in array_to_string has to be one string for all the rows, and this one has a value for each row: write it in quotes, as in array_to_string(list, ', ')"},
		{"a constant that DuckDB computes", computed(value.VarcharType), diag.UnsupportedSyntax,
			"quern cannot calculate the separator in array_to_string in this version: write it as one string in the query, as in array_to_string(list, ', ')"},
	} {
		_, err := bind(t, "array_to_string", []Operand{column(value.ListOf(value.VarcharType)), c.sep})
		if err == nil || err.Error() != c.want || asDiag(t, err).Kind != c.kind {
			t.Errorf("%s: the error is %v, want %s", c.name, err, c.want)
		}
		// The binder puts the error at the separator.
		if m, ok := errors.AsType[*Mistake](err); !ok || m.Arg != 1 {
			t.Errorf("%s: the error is no Mistake at the separator: %#v", c.name, err)
		}
	}
	// A value of each row that is NULL before any row is read is NULL, as in
	// DuckDB, which computes left(sep, NULL) first.
	impl, err := bind(t, "array_to_string", []Operand{column(value.ListOf(value.VarcharType)), {Type: value.VarcharType, PerRow: true, Null: true}})
	if err != nil {
		t.Fatal(err)
	}
	tags := value.List([]value.Value{value.Varchar("a"), value.Varchar("b")})
	if v, err := impl.Scalar(Values{tags, value.Null}); err != nil || v.Str() != "a,b" {
		t.Errorf("a NULL separator: array_to_string = %v, %v, want a,b", v, err)
	}
}

// A function of a list has no type to give where the list is NULL in every row.
// DuckDB 2.0.1 has the call as a "NULL" where it has the list as one, so the
// result keeps the mark of the list (value.Type.NullInDuckDB), which makes its
// median a DOUBLE there. DuckDB refuses a list that it has as a JSON or a
// VARCHAR, which is a NULL without the mark. list_sort is a "NULL" there also
// for an order that is one, whatever the list, and the list of a concat holds
// one where every argument is a list of them or one itself.
func TestListFunctions_KeepTheMarkOfANull(t *testing.T) {
	inDuckDB := value.Type{NullInDuckDB: true}
	columns := map[string]callColumn{
		"tags":    callColumns["tags"],
		"none":    {inDuckDB, value.Null},
		"empty":   {value.NullType, value.Null},
		"nones":   {value.ListOf(inDuckDB), value.List([]value.Value{value.Null})},
		"empties": {value.ListOf(value.NullType), value.List(nil)},
	}
	const null, other = `a "NULL" in DuckDB too`, `a NULL in quern alone`
	name := func(t value.Type) string {
		switch {
		case t.Kind == value.KindList && t.Elem.Kind == value.KindNull:
			return "a list of " + map[bool]string{true: null, false: other}[t.Elem.NullInDuckDB]
		case t.Kind != value.KindNull:
			return t.String()
		}
		return map[bool]string{true: null, false: other}[t.NullInDuckDB]
	}
	for sql, want := range map[string]string{
		"list_min(none)": null, "list_max(none)": null, "list_sum(none)": null, "list_sort(none)": null, "list_distinct(none)": null,
		"list_min(empty)": other, "list_max(empty)": other, "list_sum(empty)": other, "list_sort(empty)": other, "list_distinct(empty)": other,
		"list_min(nones)": null, "list_max(nones)": null, "list_min(empties)": other,
		"list_sort(nones)": "a list of " + null, "list_distinct(empties)": "a list of " + other,
		"list_sort(none, 'desc')": null, "list_sort(tags, null)": null, "list_sort(tags, 'desc', null)": null, "list_sort(nones, null)": null,
		"list_sort(empty, null)": other, "list_sort(empty, 'desc')": other,
		"list_sort(tags, null::varchar)": "VARCHAR[]", "list_sort(tags, 'desc', null::varchar)": "VARCHAR[]", "list_sort(none, null::varchar)": null,
		// A column of nulls as the order, and an element of one, which DuckDB has as
		// a VARCHAR.
		"list_sort(tags, none)": null, "list_sort(tags, 'desc', none)": null, "list_sort(tags, empty)": "VARCHAR[]", "list_sort(empty, empty)": other,
		"concat(nones, nones)": "a list of " + null, "concat(nones, none)": "a list of " + null, "concat(none, nones)": "a list of " + null,
		"concat(nones, empties)": "a list of " + other, "concat(empties, nones)": "a list of " + other, "concat(empties, none)": "a list of " + other,
		"concat(nones, empty)": "a list of " + other, "concat(empty, nones, none)": "a list of " + other, "concat(tags, empty)": "VARCHAR[]", "concat(none, tags)": "VARCHAR[]",
	} {
		v, typ, err := evalCall(t, sql, columns)
		if err != nil {
			t.Errorf("%s: %v", sql, err)
			continue
		}
		if got := name(typ); got != want {
			t.Errorf("%s is %s, want %s", sql, got, want)
		}
		if typ.Kind == value.KindNull && !v.IsNull() {
			t.Errorf("%s = %v, want NULL", sql, v)
		}
	}
}

// Sorting must not change the list of the input, which other calls still read.
func TestListSort_leavesItsArgument(t *testing.T) {
	impl, err := bind(t, "list_sort", []Operand{column(value.ListOf(value.BigIntType))})
	if err != nil {
		t.Fatal(err)
	}
	list := value.List([]value.Value{value.BigInt(2), value.BigInt(1)})
	if _, err := impl.Scalar(Values{list}); err != nil {
		t.Fatal(err)
	}
	if first := list.Elems()[0]; first.Int64() != 2 {
		t.Errorf("the first element of the argument is %d after list_sort, want 2", first.Int64())
	}
}

// An element is not computed, so it is printed as the input wrote it.
func TestListFunctions_keepTheTextOfTheInput(t *testing.T) {
	list := map[string]callColumn{"l": {value.ListOf(value.DoubleType), value.List([]value.Value{
		value.Double(2.5).WithSource("2.50"), value.Double(1).WithSource("1e0"),
	})}}
	for sql, want := range map[string]string{"list_min(l)": "1e0", "list_max(l)": "2.50", "list_extract(l, 1)": "2.50", "list_extract(l, -1)": "1e0"} {
		v, _, err := evalCall(t, sql, list)
		if src, _ := v.Source(); err != nil || src != want {
			t.Errorf("%s has the text %q (%v), want %q", sql, src, err, want)
		}
	}
	v, _, err := evalCall(t, "list_sort(l)", list)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range v.Elems() {
		src, _ := e.Source()
		got = append(got, src)
	}
	if want := []string{"1e0", "2.50"}; !slices.Equal(got, want) {
		t.Errorf("list_sort has the texts %q, want %q", got, want)
	}
}

// The hidden function of a list comprehension computes the condition for every
// element, then the value for every element, each with the place of the element
// in the list, and keeps the values where the condition is true. So a value that
// fails stops it, also for an element that the condition drops.
func TestComprehension(t *testing.T) {
	ints := value.ListOf(value.BigIntType)
	impl, err := Comprehension.Bind([]Operand{column(ints), computed(value.BigIntType), text("x")})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := impl.Result.String(), "VARCHAR[]"; got != want {
		t.Errorf("the result is a %s, want %s", got, want)
	}
	if got := impl.Params; len(got) != 3 || got[1].Kind != value.KindBoolean || got[2].Kind != value.KindVarchar {
		t.Errorf("the parameters are %v, want the list, a BOOLEAN and a VARCHAR", got)
	}

	list := value.List([]value.Value{value.BigInt(5), value.BigInt(6), value.BigInt(7), value.BigInt(8)})
	var calls []string
	cond := func(elem value.Value, place int64) (value.Value, error) {
		calls = append(calls, fmt.Sprintf("if %d@%d", elem.Int64(), place))
		if elem.Int64() == 7 {
			return value.Null, nil
		}
		return value.Boolean(elem.Int64() != 6), nil
	}
	val := func(elem value.Value, place int64) (value.Value, error) {
		calls = append(calls, fmt.Sprintf("value %d@%d", elem.Int64(), place))
		return value.BigInt(elem.Int64() * place), nil
	}
	got, err := impl.Each(list, cond, val)
	if err != nil {
		t.Fatal(err)
	}
	// 6 is dropped by a false and 7 by a NULL. 8 keeps the place 4 that it has in
	// the list.
	if kept := got.Elems(); len(kept) != 2 || kept[0].Int64() != 5 || kept[1].Int64() != 32 {
		t.Errorf("the result is %v, want [5, 32]", kept)
	}
	want := "if 5@1, if 6@2, if 7@3, if 8@4, value 5@1, value 6@2, value 7@3, value 8@4"
	if got := strings.Join(calls, ", "); got != want {
		t.Errorf("the lambdas ran as %s, want %s", got, want)
	}

	stop := errors.New("stop")
	_, err = impl.Each(list, cond, func(elem value.Value, _ int64) (value.Value, error) {
		if elem.Int64() == 6 {
			return value.Null, stop
		}
		return elem, nil
	})
	if !errors.Is(err, stop) {
		t.Errorf("a value that fails for an element that the condition drops: the error is %v, want the one of the value", err)
	}
	if _, err = impl.Each(list, func(value.Value, int64) (value.Value, error) { return value.Null, stop }, val); !errors.Is(err, stop) {
		t.Errorf("a condition that fails: the error is %v, want the one of the condition", err)
	}

	if got, err := impl.Each(value.Null, cond, val); err != nil || !got.IsNull() {
		t.Errorf("a NULL list gives %v, %v, want NULL", got, err)
	}
	if got, err := impl.Each(value.List(nil), cond, val); err != nil || got.IsNull() || len(got.Elems()) != 0 {
		t.Errorf("an empty list gives %v, %v, want []", got, err)
	}

	// A NULL instead of the list, and a column that is null in every row.
	null, err := Comprehension.Bind([]Operand{column(value.NullType), computed(value.BooleanType), computed(value.BigIntType)})
	if err != nil || !null.Null || len(null.Params) != 3 {
		t.Fatalf("a list that is null in every row: %+v, %v, want an Impl that is NULL", null, err)
	}
	if got, err := null.Each(value.Null, cond, val); err != nil || !got.IsNull() {
		t.Errorf("a list that is null in every row gives %v, %v, want NULL", got, err)
	}

	for _, c := range []struct {
		args []Operand
		want string
	}{
		{[]Operand{column(value.BigIntType)}, "a list comprehension does not take (BIGINT): it takes a list after IN, as in [x.name for x in labels if x.n > 1]"},
		{[]Operand{column(value.VarcharType), computed(value.BooleanType), computed(value.BigIntType)}, "a list comprehension does not take (VARCHAR): it takes a list after IN, as in [x.name for x in labels if x.n > 1]"},
		{[]Operand{column(ints), computed(value.BooleanType)}, "a list comprehension does not take (BIGINT[], BOOLEAN): it takes a list after IN, as in [x.name for x in labels if x.n > 1]"},
	} {
		if _, err := Comprehension.Bind(c.args); err == nil || err.Error() != c.want {
			t.Errorf("Bind(%v): the error is %v, want %s", c.args, err, c.want)
		}
	}
	if _, ok := Builtins().Lookup(Comprehension.Name); ok {
		t.Errorf("the table has a function %q, which a query could call", Comprehension.Name)
	}
}
