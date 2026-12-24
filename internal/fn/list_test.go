package fn

import (
	"slices"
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

	// DuckDB runs these.
	{"array_to_string(lists, ',')", "", diag.UnsupportedSyntax},
	{"array_to_string(objs, ',')", "", diag.UnsupportedSyntax},
	{"array_to_string(s, ',')", "", diag.UnsupportedSyntax},
	{"array_to_string('[a, b]', ',')", "", diag.UnsupportedSyntax},
}

// quernListCases are calls that differ in DuckDB on purpose: the elements that
// mix types compare and print without the quotes of JSON (D-013), a number and a
// boolean find only an element of their own type (D-035), a list that is empty in
// every row has no type (D-009), and list_distinct has an order (D-007).
var quernListCases = []callCase{
	{"list_min(mx)", "JSON [1,null,null]", ""},
	{"list_sort(mx)", `JSON[] [[1,"a",{"z":1.5},null],[],null]`, ""},
	{"list_sort(mx, 'desc', 'nulls first')", `JSON[] [[null,{"z":1.5},"a",1],[],null]`, ""},
	{"array_to_string(mx, ' ')", `VARCHAR ["1 a {\"z\":1.50}","",null]`, ""},
	{"array_to_string(mixed, ',')", "", diag.UnsupportedSyntax},
	{"list_sum(e)", "HUGEINT [null,null,null]", ""},
	{"list_max(e)", `"NULL" [null,null,null]`, ""},
	{"list_sort(e)", `"NULL"[] [[],[],null]`, ""},
	{"list_sum(eo)", `"NULL" [null,null,null]`, ""},
	{"list_max(eo)", `"NULL" [null,null,null]`, ""},
	{"list_sort(eo)", `"NULL" [null,null,null]`, ""},
	{"list_contains(eo, 1)", "BOOLEAN [null,null,null]", ""},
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
	{"list_distinct(eo)", `"NULL" [null,null,null]`, ""},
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
		"list_sum(tags)":              "list_sum adds numbers and booleans, and the elements of this list have the type VARCHAR. quern cannot convert the elements of a list in this version: use jq or DuckDB",
		"list_max(s)":                 "list_max does not take (VARCHAR): write list_max(list)",
		"list_sort(nums, 'up')":       "the order in list_sort is 'asc' or 'desc', and not 'up'",
		"list_sort(nums, s)":          "the order in list_sort cannot be a column: it has to be a string in the query, as in list_sort(list, 'desc', 'nulls first')",
		"list_sort(nums, '', '')":     "the order in list_sort is 'asc' or 'desc', and not ''",
		"array_to_string(tags, s)":    "the separator in array_to_string cannot be a column: it has to be a string in the query, as in array_to_string(list, ', ')",
		"array_to_string(tags)":       "array_to_string does not take (VARCHAR[]): write array_to_string(list, ', ')",
		"array_to_string(s, ',')":     "quern cannot read a text as a list in this version: array_to_string joins the elements of a list, as in array_to_string(tags, ', ')",
		"array_to_string(mixed, ',')": "quern cannot read a column that mixes types as a list in this version: array_to_string joins the elements of a list, as in array_to_string(tags, ', ')",
	} {
		_, _, err := runCall(t, sql)
		if err == nil || err.Error() != want {
			t.Errorf("%s: the error is %v, want %s", sql, err, want)
		}
	}
	_, err := bind(t, "array_to_string", []Operand{column(value.ListOf(value.VarcharType)), computed(value.VarcharType)})
	const want = "quern cannot calculate the separator in array_to_string in this version: write it as one string in the query, as in array_to_string(list, ', ')"
	if err == nil || err.Error() != want || asDiag(t, err).Kind != diag.UnsupportedSyntax {
		t.Errorf("a calculated separator: the error is %v, want %s", err, want)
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
	for sql, want := range map[string]string{"list_min(l)": "1e0", "list_max(l)": "2.50"} {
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
