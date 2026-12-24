package value

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// mixed is a column that mixes types, as the loader makes it: each value is the
// JSON of the input, and null is NULL.
func mixed(texts ...string) []Value {
	column := make([]Value, len(texts))
	for i, text := range texts {
		if column[i] = JSON(text); text == "null" {
			column[i] = JSONNull
		}
	}
	return column
}

func texts(column []Value) string {
	out := make([]string, len(column))
	for i, v := range column {
		out[i] = v.Text()
	}
	return strings.Join(out, " ")
}

// where returns the rows for which `v <op> <b>` is true, as the binder and the
// executor find them, or the class of the error.
func where(t *testing.T, column []Value, op string, b typed) string {
	t.Helper()
	typ, ok := CompareType(JSONType, b.t, strings.ContainsAny(op, "<>") && op != "<>")
	if !ok {
		return "Binder Error"
	}
	right, err := Cast(b.v, b.t, typ, nil)
	if err != nil {
		return errorClass(t, err)
	}
	var rows []Value
	for _, v := range column {
		left, err := Cast(v, JSONType, typ, nil)
		if err != nil {
			return errorClass(t, err)
		}
		if comparisons[op](left, right).Bool() {
			rows = append(rows, v)
		}
	}
	return texts(rows)
}

// The two columns with which the rules of D-013 were settled.
var (
	columnA = []string{"100", "9", `"n/a"`, "2.5", `"100"`, "10.0", "10", `"10"`, "true", "null"}
	columnB = []string{"10.5", `"10"`, "10", "9.5", "10.4", "10.0"}
)

// A comparison follows the type of the other side. Where DuckDB has an SQL with
// the same meaning, duckdb is the condition, and the reference runs it: ->>'$'
// is the text inside a JSON.
func TestJSON_comparesByTheOtherSide(t *testing.T) {
	big := []string{"9007199254740993", "9007199254740992", "9007199254740992.0", "170141183460469231731687303715884105727", "1e400"}
	n := func(text string) typed { return num(t, text) }
	cases := []struct {
		column []string
		op     string
		b      typed
		want   string
		duckdb string
	}{
		// With a string, as text.
		{column: columnA, op: "=", b: str("10"), want: `10 "10"`, duckdb: "v->>'$' = '10'"},
		{column: columnA, op: "=", b: val(t, "VARCHAR", "10"), want: `10 "10"`, duckdb: "v->>'$' = '10'"},
		{column: columnA, op: "=", b: str("n/a"), want: `"n/a"`, duckdb: "v->>'$' = 'n/a'"},
		{column: columnA, op: "=", b: str("true"), want: "true", duckdb: "v->>'$' = 'true'"},
		{column: columnA, op: ">", b: str("50"), want: `9 "n/a" true`, duckdb: "v->>'$' > '50'"},
		{column: []string{`""`, "0", "[]"}, op: "=", b: str(""), want: `""`, duckdb: "v->>'$' = ''"},
		{column: []string{`[1,2]`, `"[1,2]"`, "12"}, op: "=", b: str("[1,2]"), want: `[1,2] "[1,2]"`, duckdb: "v->>'$' = '[1,2]'"},
		{column: []string{`"a\nb"`, `"\u65e5"`, `"日"`}, op: "=", b: str("日"), want: `"\u65e5" "日"`, duckdb: "v->>'$' = '日'"},
		// DuckDB rewrites these numbers, and quern does not.
		{column: []string{"1.50", "1.5", `"1.50"`}, op: "=", b: str("1.50"), want: `1.50 "1.50"`},
		{column: []string{"1e3", "1000", "1000.0"}, op: "=", b: str("1e3"), want: "1e3"},

		// With a number, as numbers, without rounding.
		{column: columnB, op: "=", b: n("10"), want: `"10" 10 10.0`, duckdb: "try_cast(v->>'$' as double) = 10"},
		{column: columnB, op: ">", b: n("10"), want: "10.5 10.4", duckdb: "try_cast(v->>'$' as double) > 10"},
		{column: columnB, op: ">", b: n("9.9"), want: `10.5 "10" 10 10.4 10.0`, duckdb: "try_cast(v->>'$' as double) > 9.9"},
		{column: columnB, op: "<=", b: val(t, "DOUBLE", "10"), want: `"10" 10 9.5 10.0`, duckdb: "try_cast(v->>'$' as double) <= 10"},
		{column: []string{"9", "2.5", "10.0", "10", `"10"`}, op: ">", b: n("2"), want: `9 2.5 10.0 10 "10"`, duckdb: "try_cast(v->>'$' as double) > 2"},
		{column: columnA, op: ">", b: n("50"), want: failed},
		{column: []string{"1", "[1]"}, op: "=", b: n("1"), want: failed},
		{column: []string{"1", `{"a":1}`}, op: "=", b: n("1"), want: failed},
		{column: []string{"1", `""`}, op: "=", b: n("1"), want: failed},
		{column: []string{"1", `"true"`}, op: "=", b: n("1"), want: failed},
		{column: []string{" 1 ", `" 1 "`, `"1.0"`, `"1e0"`, "true", "false", "null"}, op: "=", b: n("1"), want: ` 1  " 1 " "1.0" "1e0" true`},
		{column: []string{"0", "-0", "-0.0", "false", `"0"`}, op: "=", b: n("0"), want: `0 -0 -0.0 false "0"`},
		{column: []string{"NaN", "-inf", "1"}, op: ">", b: n("0"), want: "NaN 1"},
		{column: big, op: "=", b: n("9007199254740993"), want: "9007199254740993"},
		{column: big, op: "=", b: n("9007199254740993.0"), want: "9007199254740993"},
		{column: big, op: "=", b: val(t, "DOUBLE", "9007199254740992"), want: "9007199254740992 9007199254740992.0"},
		{column: big, op: ">", b: val(t, "DOUBLE", "9007199254740992"), want: "9007199254740993 170141183460469231731687303715884105727 1e400"},
		{column: big, op: "<", b: n("170141183460469231731687303715884105728"), want: "9007199254740993 9007199254740992 9007199254740992.0 170141183460469231731687303715884105727"},
		{column: []string{"123456789012345678.9", "340282366920938463463374607431768211457"}, op: "=", b: n("123456789012345678.9"), want: "123456789012345678.9"},
		{column: []string{"27670116110564332545", "340282366920938463463374607431768211457"}, op: "=", b: val(t, "BIGNUM", "340282366920938463463374607431768211457"), want: "340282366920938463463374607431768211457"},
		{column: []string{`"9007199254740993"`, `"9007199254740992"`}, op: "=", b: n("9007199254740993"), want: `"9007199254740993"`},

		// With a BOOLEAN, as numbers too.
		{column: []string{"true", "1", "10", "false", `"true"`, `"T"`, `"no"`, "1.0", "null"}, op: "=", b: val(t, "BOOLEAN", "true"), want: `true 1 "true" "T" 1.0`},
		{column: []string{"true", "[1]"}, op: "=", b: val(t, "BOOLEAN", "true"), want: failed},
		{column: []string{"true", `"n/a"`}, op: "=", b: val(t, "BOOLEAN", "true"), want: failed},

		// With a date or a time, as in DuckDB.
		{column: []string{`"2026-12-16"`, `"2026-9-1"`, "null"}, op: "<", b: val(t, "DATE", "2026-12-01"), want: `"2026-9-1"`, duckdb: "v < DATE '2026-12-01'"},
		{column: []string{`"2026-12-16"`, "20261216"}, op: "=", b: val(t, "DATE", "2026-12-16"), want: failed, duckdb: "v = DATE '2026-12-16'"},
		{column: []string{`"550e8400-e29b-41d4-a716-446655440000"`, "1", `"x"`}, op: "=", b: val(t, "UUID", "550e8400-e29b-41d4-a716-446655440000"), want: `"550e8400-e29b-41d4-a716-446655440000"`, duckdb: "v = '550e8400-e29b-41d4-a716-446655440000'::UUID"},
		{column: []string{"1", "null"}, op: "=", b: null, want: "", duckdb: "v = NULL"},
	}
	for _, c := range cases {
		if got := where(t, mixed(c.column...), c.op, c.b); got != c.want {
			t.Errorf("%v: v %s %s: got %s, want %s", c.column, c.op, c.b.sql, got, c.want)
		}
		if c.duckdb != "" {
			rows := make([]string, len(c.column))
			for i, text := range c.column {
				if rows[i] = "(" + quote(text) + "::JSON)"; text == "null" {
					rows[i] = "(NULL)"
				}
			}
			reference(t, "", "", "select coalesce(string_agg(v::VARCHAR, ' '), '') from (values "+strings.Join(rows, ", ")+") t(v) where "+c.duckdb, c.want)
		}
	}
}

// Between each other the values sort by kind, and numbers of every spelling are
// one sequence. DuckDB sorts the text.
func TestJSON_order(t *testing.T) {
	cases := []struct {
		name   string
		column []string
		want   string
	}{
		{name: "column A", column: columnA, want: `true 2.5 9 10.0 10 100 "10" "100" "n/a" NULL`},
		{name: "column B", column: columnB, want: `9.5 10 10.0 10.4 10.5 "10"`},
		{name: "whole and decimal numbers", column: []string{"10", "-3", "1.0", "100", "-1.5", "0", "2.5", "1", "0.5"}, want: "-3 -1.5 0 0.5 1.0 1 2.5 10 100"},
		{name: "every kind", column: []string{`{"a":1}`, "[1]", `"a"`, "1", "true", "false", "null"}, want: `false true 1 "a" [1] {"a":1} NULL`},
		{
			name:   "large numbers",
			column: []string{"NaN", "1e400", "9007199254740993", "9007199254740992.0", "-1e400", "170141183460469231731687303715884105728", "170141183460469231731687303715884105727"},
			want:   "-1e400 9007199254740992.0 9007199254740993 170141183460469231731687303715884105727 170141183460469231731687303715884105728 1e400 NaN",
		},
		{name: "strings by their characters", column: []string{`"b"`, `"\u0061"`, `"B"`, `""`, `"日"`}, want: `"" "B" "\u0061" "b" "日"`},
		{name: "arrays by element", column: []string{"[2]", "[1,2]", "[1]", "[]", "[1,null]", `[1,"a"]`, "[1.0,1]"}, want: `[] [1] [1.0,1] [1,2] [1,"a"] [1,null] [2]`},
		{name: "objects by key and then by value", column: []string{`{"b":1}`, `{"a":2}`, `{"a":1,"b":0}`, `{"a":1}`, `{}`}, want: `{} {"a":1} {"a":2} {"a":1,"b":0} {"b":1}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			column := mixed(c.column...)
			slices.SortStableFunc(column, func(a, b Value) int { return Order(a, b, false, false) })
			if got := texts(column); got != c.want {
				t.Errorf("ascending\n got %s\nwant %s", got, c.want)
			}
		})
	}
}

// GROUP BY and DISTINCT: 1 and 1.0 are one value, 10 and "10" are two.
func TestJSON_groups(t *testing.T) {
	cases := []struct {
		column []string
		want   string
	}{
		{column: columnA, want: `100 | 9 | "n/a" | 2.5 | "100" | 10.0 10 | "10" | true | NULL`},
		{column: columnB, want: `10.5 | "10" | 10 10.0 | 9.5 | 10.4`},
		{column: []string{"1", "true", "1.0", "1e0", `"1"`, "10e-1"}, want: `1 1.0 1e0 10e-1 | true | "1"`},
		{column: []string{"0", "-0", "-0.0", "false", `""`}, want: `0 -0 -0.0 | false | ""`},
		{column: []string{"9007199254740992", "9007199254740993", "9007199254740992.0"}, want: "9007199254740992 9007199254740992.0 | 9007199254740993"},
		{column: []string{"0.1", "0.10", "0.2", "1e400", "Infinity", "nan", "NaN"}, want: "0.1 0.10 | 0.2 | 1e400 Infinity | nan NaN"},
		{column: []string{`"\u0061"`, `"a"`, `"A"`}, want: `"\u0061" "a" | "A"`},
		{column: []string{"[1,2]", "[1, 2.0]", "[12]", "[2,1]", "[[1],2]"}, want: "[1,2] [1, 2.0] | [12] | [2,1] | [[1],2]"},
		{column: []string{`{"a":1,"b":[]}`, `{"b":[],"a":1.0}`, `{"a":1}`, `{"a":1,"b":null}`, `{"\u0061":1}`}, want: `{"a":1,"b":[]} {"b":[],"a":1.0} | {"a":1} {"\u0061":1} | {"a":1,"b":null}`},
	}
	for _, c := range cases {
		column := mixed(c.column...)
		var groups []string
		at := map[string]int{}
		for _, v := range column {
			key := string(v.AppendKey(nil))
			if g, seen := at[key]; seen {
				groups[g] += " " + v.Text()
				continue
			}
			at[key] = len(groups)
			groups = append(groups, v.Text())
		}
		if got := strings.Join(groups, " | "); got != c.want {
			t.Errorf("groups\n got %s\nwant %s", got, c.want)
		}
		for i, a := range column {
			for _, b := range column[i:] {
				same := string(a.AppendKey(nil)) == string(b.AppendKey(nil))
				if c, d := Compare(a, b), Compare(b, a); same != (c == 0) || c != -d {
					t.Errorf("%s and %s: Compare = %d and %d, one key: %v", a.Text(), b.Text(), c, d, same)
				}
			}
		}
	}
}

// Both sides of a comparison with a number are of KindNumber, however they were
// written: two of its values share a key exactly when they are the same number.
func TestCast_numbersShareAKey(t *testing.T) {
	number := Type{Kind: KindNumber}
	var numbers []typed
	for _, text := range []string{
		"10", "10.0", "1e1", `"10"`, `"10.0"`, `" 1e1 "`, "10.5", `"10.5"`, "0", "-0.0", `"-0"`, "true", "1", "NaN", `"nan"`, "1e400",
		"9007199254740992.0", "9007199254740993", `"9007199254740993"`, "170141183460469231731687303715884105728", "1.7014118346046923e38",
		"9007199254740993.5", "-170141183460469231731687303715884105729",
	} {
		numbers = append(numbers, typed{v: JSON(text), t: JSONType})
	}
	for _, text := range []string{"10", "10.0", "1e1", "10.50", "340282366920938463463374607431768211457", "9007199254740993.5", "-170141183460469231731687303715884105729"} {
		numbers = append(numbers, num(t, text))
	}
	numbers = append(numbers, val(t, "DOUBLE", "10"), val(t, "DOUBLE", "inf"), val(t, "BOOLEAN", "true"))
	cast := make([]Value, len(numbers))
	for i, n := range numbers {
		v, err := Cast(n.v, n.t, number, nil)
		if err != nil {
			t.Fatalf("%s: %v", n.v.Text(), err)
		}
		cast[i] = v
	}
	for i, a := range cast {
		for j, b := range cast {
			if same := string(a.AppendKey(nil)) == string(b.AppendKey(nil)); same != (Compare(a, b) == 0) {
				t.Errorf("%s %s and %s %s: Compare = %d, one key: %v", numbers[i].t, numbers[i].v.Text(), numbers[j].t, numbers[j].v.Text(), Compare(a, b), same)
			}
		}
	}
}

// The types that a JSON is brought to, where they are not those of DuckDB.
func TestJSON_types(t *testing.T) {
	for _, c := range []struct {
		other        Type
		mix, compare string
	}{
		{other: VarcharType, mix: "VARCHAR", compare: "VARCHAR"},
		{other: StringLiteralType, mix: "VARCHAR", compare: "VARCHAR"},
		{other: IntegerType, mix: "JSON", compare: "number"},
		{other: DecimalOf(2, 1), mix: "JSON", compare: "number"},
		{other: BooleanType, mix: "JSON", compare: "number"},
		{other: DateType, mix: "JSON", compare: "DATE"},
		{other: UUIDType, mix: "JSON", compare: "VARCHAR"},
		{other: NullType, mix: "JSON", compare: "JSON"},
		{other: JSONType, mix: "JSON", compare: "JSON"},
	} {
		for _, pair := range [][2]Type{{JSONType, c.other}, {c.other, JSONType}} {
			mix, ok := MixType(pair[0], pair[1])
			if !ok || mix.String() != c.mix {
				t.Errorf("MixType(%s, %s) = %s, %v, want %s", pair[0], pair[1], mix, ok, c.mix)
			}
			for _, ordering := range []bool{false, true} {
				typ, ok := CompareType(pair[0], pair[1], ordering)
				if !ok || typ.String() != c.compare {
					t.Errorf("CompareType(%s, %s, %v) = %s, %v, want %s", pair[0], pair[1], ordering, typ, ok, c.compare)
				}
			}
		}
	}
	// The elements of a list follow the same rule.
	if typ, _ := CompareType(ListOf(JSONType), ListOf(VarcharType), false); !typ.Equal(ListOf(VarcharType)) {
		t.Errorf("a list of JSON and one of strings compare as %s", typ)
	}
}

// Cast from a JSON to VARCHAR gives the text inside: a number as the input wrote
// it, and a string without its quotes and escapes. DuckDB writes numbers anew.
func TestCast_fromJSON(t *testing.T) {
	for _, c := range []struct {
		text, want string
		duckdb     string
	}{
		{text: `"10"`, want: "10"},
		{text: "10", want: "10"},
		{text: "10.0", want: "10.0"},
		{text: "1.50", want: "1.50", duckdb: "1.5"},
		{text: "1e3", want: "1e3", duckdb: "1000.0"},
		{text: "-0", want: "-0", duckdb: "0"},
		{text: "true", want: "true"},
		{text: "null", want: "NULL"},
		{text: `""`, want: ""},
		{text: `"a\"b\n\u65e5\/"`, want: "a\"b\n日/"},
		{text: "[1, 2]", want: "[1,2]"},
		{text: `{"a": "\u65e5"}`, want: `{"a":"日"}`},
	} {
		duckdb := c.duckdb
		if duckdb == "" {
			duckdb = c.want
		}
		reference(t, "", "", "select "+quote(c.text)+"::JSON->>'$'", duckdb)
		v, err := Cast(JSON(c.text), JSONType, VarcharType, nil)
		if err != nil || v.Text() != c.want {
			t.Errorf("%s as VARCHAR = %q, %v, want %q", c.text, v.Text(), err, c.want)
		}
	}
}

// coalesce(v, 0) of a column that mixes types is a JSON.
func TestCast_toJSON(t *testing.T) {
	n := func(text string) typed { return num(t, text) }
	double := func(text string) typed { return val(t, "DOUBLE", text) }
	for _, c := range []struct {
		x    typed
		want string
	}{
		{x: n("0"), want: "0"},
		{x: n("18446744073709551617"), want: "18446744073709551617"},
		{x: n("1.50"), want: "1.5"},
		{x: n("8.00"), want: "8.0"},
		{x: n("12345678901234567.50"), want: "12345678901234567.50"},
		{x: val(t, "BOOLEAN", "true"), want: "true"},
		{x: double("1.5"), want: "1.5"},
		{x: double("8"), want: "8.0"},
		{x: double("-0"), want: "-0.0"},
		{x: double("1e20"), want: "100000000000000000000.0"},
		{x: double("1e21"), want: "1e21"},
		{x: double("1.5e300"), want: "1.5e300"},
		{x: double("1e-6"), want: "0.000001"},
		{x: double("-1.5e-7"), want: "-1.5e-7"},
		{x: double("nan"), want: "NaN"},
		{x: double("inf"), want: "Infinity"},
		{x: double("-inf"), want: "-Infinity"},
		{x: typed{v: Double(12.5).WithSource("12.50"), t: DoubleType}, want: "12.50"},
	} {
		if c.x.sql != "" {
			reference(t, "", "", "select coalesce(NULL::JSON, "+c.x.sql+")::VARCHAR", c.want)
		}
		v, err := Cast(c.x.v, c.x.t, JSONType, nil)
		if err != nil || v.Kind() != KindJSON || v.Str() != c.want {
			t.Errorf("%s as JSON = %q, %v, want %q", c.x.v.Text(), v.Text(), err, c.want)
		}
	}
}

// A cast of a JSON to a type that is no text takes the value for what the JSON
// is: the number 2.5 is 2 as a BIGINT, and the string "2.5" is none.
func TestCast_JSONToScalar(t *testing.T) {
	runCastCases(t, []castCase{
		// A string is read as a VARCHAR is, but by stricter rules.
		{via: "JSON::BIGINT", in: `"2"`, want: "2"},
		{via: "JSON::BIGINT", in: `" 2 "`, want: "2"},
		{via: "JSON::BIGINT", in: `"-007"`, want: "-7"},
		{via: "JSON::BIGINT", in: `"0x1_F"`, want: "31"},
		{via: "JSON::INTEGER", in: `"0b11"`, want: "3"},
		{via: "JSON::BIGINT", in: `"-0"`, want: "0"},
		{via: "JSON::BIGINT", in: `"2.5"`, want: failed},
		{via: "JSON::BIGINT", in: `"2."`, want: failed},
		{via: "JSON::HUGEINT", in: `"1e3"`, want: failed},
		{via: "JSON::BIGINT", in: `"+2"`, want: failed},
		{via: "JSON::HUGEINT", in: `"007"`, want: failed},
		{via: "JSON::BIGINT", in: `"1_000"`, want: failed},
		{via: "JSON::BIGINT", in: `""`, want: failed},
		{via: "JSON::BIGINT", in: `"-"`, want: failed},
		{via: "JSON::BIGINT", in: `"-0x1F"`, want: failed},
		{via: "JSON::INTEGER", in: `"2147483648"`, want: failed},
		{via: "JSON::DOUBLE", in: `"2.5"`, want: "2.5"},
		{via: "JSON::DOUBLE", in: `"1e3"`, want: "1000.0"},
		{via: "JSON::DOUBLE", in: `".5"`, want: "0.5"},
		{via: "JSON::DOUBLE", in: `"-007.5"`, want: "-7.5"},
		{via: "JSON::DOUBLE", in: `" 2"`, want: "2.0"},
		{via: "JSON::DOUBLE", in: `"-nan"`, want: "-nan"},
		{via: "JSON::DOUBLE", in: `" inf"`, want: "inf"},
		{via: "JSON::DOUBLE", in: `"1e400"`, want: "inf"},
		{via: "JSON::DOUBLE", in: `"2 "`, want: failed},
		{via: "JSON::DOUBLE", in: `"+2.5"`, want: failed},
		{via: "JSON::DOUBLE", in: `"00.5"`, want: failed},
		{via: "JSON::DOUBLE", in: `"1_0.5"`, want: failed},
		{via: "JSON::DOUBLE", in: `"web"`, want: failed},
		{via: "JSON::DOUBLE", in: `""`, want: failed},
		{via: "JSON::BOOLEAN", in: `"t"`, want: "true"},
		{via: "JSON::BOOLEAN", in: `"No"`, want: "false"},
		{via: "JSON::BOOLEAN", in: `"1"`, want: failed},
		{via: "JSON::BOOLEAN", in: `"0"`, want: failed},
		{via: "JSON::BOOLEAN", in: `"y"`, want: failed},
		{via: "JSON::BOOLEAN", in: `"N"`, want: failed},
		{via: "JSON::BOOLEAN", in: `" true"`, want: failed},
		// But not for a DECIMAL.
		{via: "JSON::DECIMAL(3,1)", in: `" +2.55 "`, want: "2.6"},
		{via: "JSON::DECIMAL(3,1)", in: `"1e1"`, want: "10.0"},
		{via: "JSON::DECIMAL(3,1)", in: `"0x1"`, want: failed},
		// A number is an integer or a DOUBLE.
		{via: "JSON::BIGINT", in: "2.5", want: "2"},
		{via: "JSON::HUGEINT", in: "3.5", want: "4"},
		{via: "JSON::INTEGER", in: "1e3", want: "1000"},
		{via: "JSON::INTEGER", in: "2147483648", want: failed},
		{via: "JSON::BIGINT", in: "9223372036854775808", want: failed},
		{via: "JSON::HUGEINT", in: "9223372036854775808", want: "9223372036854775808"},
		{via: "JSON::HUGEINT", in: "-170141183460469231731687303715884105729", want: failed},
		{via: "JSON::HUGEINT", in: "1e30", want: "1000000000000000019884624838656"},
		{via: "JSON::HUGEINT", in: "1e39", want: failed},
		{via: "JSON::HUGEINT", in: "1e400", want: failed},
		{via: "JSON::BIGINT", in: "nan", want: failed},
		{via: "JSON::DOUBLE", in: "8", want: "8.0"},
		{via: "JSON::DOUBLE", in: "-0", want: "0.0"},
		{via: "JSON::DOUBLE", in: "-0.0", want: "-0.0"},
		{via: "JSON::DOUBLE", in: "18446744073709551617", want: "1.8446744073709552e+19"},
		{via: "JSON::DOUBLE", in: "999999999999999999999999999999999999999999", want: "1e+42"},
		{via: "JSON::DOUBLE", in: "1e400", want: "inf"},
		{via: "JSON::DOUBLE", in: "-nan", want: "-nan"},
		{via: "JSON::BOOLEAN", in: "2", want: "true"},
		{via: "JSON::BOOLEAN", in: "0.0", want: "false"},
		{via: "JSON::BOOLEAN", in: "0.1", want: "true"},
		{via: "JSON::BOOLEAN", in: "18446744073709551615", want: "true"},
		{via: "JSON::BOOLEAN", in: "18446744073709551616", want: failed},
		{via: "JSON::BOOLEAN", in: "-9223372036854775809", want: failed},
		{via: "JSON::BOOLEAN", in: "1e400", want: failed},
		{via: "JSON::BOOLEAN", in: "nan", want: failed},
		// And for a DECIMAL it is the digits that the input wrote.
		{via: "JSON::DECIMAL(5,2)", in: "1.005", want: "1.01"},
		{via: "JSON::DECIMAL(3,1)", in: "15e-1", want: "1.5"},
		{via: "JSON::DECIMAL(2,1)", in: "15e-1", want: failed},
		{via: "JSON::DECIMAL(38,1)", in: "12345678901234567890123.5", want: "12345678901234567890123.5"},
		{via: "JSON::DECIMAL(3,1)", in: "99.95", want: failed},
		{via: "JSON::DECIMAL(3,1)", in: "nan", want: failed},
		// true and false are 1 and 0.
		{via: "JSON::BIGINT", in: "true", want: "1"},
		{via: "JSON::DOUBLE", in: "false", want: "0.0"},
		{via: "JSON::DECIMAL(3,1)", in: "true", want: "1.0"},
		{via: "JSON::DECIMAL(1,1)", in: "true", want: failed},
		{via: "JSON::BOOLEAN", in: "false", want: "false"},
		// A date, a time and a UUID are only read from a string.
		{via: "JSON::DATE", in: `"2026-12-16"`, want: "2026-12-16"},
		{via: "JSON::TIME", in: `"17:10:00"`, want: "17:10:00"},
		{via: "JSON::TIMESTAMPTZ", in: `"2026-12-16T00:00:00Z"`, want: "2026-12-16 00:00:00+00"},
		{via: "JSON::TIMESTAMPTZ", in: `"2026-12-16 10:00:00+09"`, zone: "Asia/Tokyo", want: "2026-12-16 10:00:00+09"},
		{via: "JSON::TIMESTAMPTZ", in: `"2026-12-16 10:00:00 Asia/Tokyo"`, zone: "Asia/Tokyo", want: failed},
		{via: "JSON::UUID", in: `"550e8400-e29b-41d4-a716-446655440000"`, want: "550e8400-e29b-41d4-a716-446655440000"},
		{via: "JSON::UUID", in: `"x"`, want: failed},
		{via: "JSON::DATE", in: "inf", want: failed},
		{via: "JSON::DATE", in: "20261216", want: failed},
		{via: "JSON::TIME", in: "true", want: failed},
		{via: "JSON::TIMESTAMP", in: "5", want: failed},
		{via: "JSON::UUID", in: "12345678901234567890123456789012", want: failed},
		// An array and an object are no scalar, and null is NULL.
		{via: "JSON::BIGINT", in: "[1]", want: failed},
		{via: "JSON::DOUBLE", in: "{}", want: failed},
		{via: "JSON::BOOLEAN", in: "[1]", want: failed},
		{via: "JSON::DECIMAL(3,1)", in: "[1]", want: failed},
		{via: "JSON::DATE", in: "[1]", want: failed},
		{via: "JSON::BIGINT", in: "null", want: "NULL"},
		{via: "JSON::DECIMAL(3,1)", in: "null", want: "NULL"},
		{via: "JSON::UUID", in: "null", want: "NULL"},
	})
}

// A string without an offset is a time in the zone of the query, as it is in a
// column of strings alone. DuckDB takes it for UTC (D-013 in
// docs/duckdb-differences.md).
func TestCast_JSONWithoutOffset(t *testing.T) {
	for _, c := range []struct{ in, want, duckdb string }{
		{`"2026-12-16 10:00:00"`, "2026-12-16 10:00:00+09", "2026-12-16 19:00:00+09"},
		{`"2026-12-16"`, "2026-12-16 00:00:00+09", "2026-12-16 09:00:00+09"},
	} {
		cast := castCase{via: "JSON::TIMESTAMPTZ", in: c.in, zone: "Asia/Tokyo"}
		reference(t, cast.zone, "", cast.sql(), c.duckdb)
		if got := castChain(t, cast); got != c.want {
			t.Errorf("%s as a TIMESTAMPTZ = %s, want %s", c.in, got, c.want)
		}
		zone := zoneNamed(t, cast.zone)
		if _, err := Cast(JSON(c.in), JSONType, TimestampTZType, zone); err != nil || !zone.Used {
			t.Errorf("%s as a TIMESTAMPTZ: %v, and the zone counts as used: %v", c.in, err, zone.Used)
		}
	}
}

func TestCast_JSONErrors(t *testing.T) {
	for _, c := range []struct {
		text string
		to   Type
		want string
	}{
		{text: `"it's"`, to: Type{Kind: KindNumber}, want: "the string 'it''s' cannot be converted to a number"},
		{text: `[1,2]`, to: Type{Kind: KindNumber}, want: "an array cannot be converted to a number"},
		{text: `{"a":1}`, to: Type{Kind: KindNumber}, want: "an object cannot be converted to a number"},
		{text: "5", to: DateType, want: "the value 5 cannot be converted to DATE"},
		{text: `"web"`, to: DoubleType, want: "the string 'web' cannot be converted to DOUBLE"},
		{text: "1e10", to: IntegerType, want: "the value 1e10 cannot be converted to INTEGER"},
	} {
		_, err := Cast(JSON(c.text), JSONType, c.to, nil)
		if err == nil || err.Error() != c.want {
			t.Errorf("%s as %s: %v, want %s", c.text, c.to, err, c.want)
		}
	}
}

func TestJSONText(t *testing.T) {
	for _, c := range []struct{ raw, want string }{
		{raw: ` { "b" : [ 1.50 , 1e3 , -0 ] , "a" : { } } `, want: `{"b":[1.50,1e3,-0],"a":{}}`},
		{raw: `{"\u65e5":"\/ \u0041 \" \\ \n \u0001 a, b"}`, want: `{"日":"/ A \" \\ \n \u0001 a, b"}`},
		{raw: "18446744073709551617", want: "18446744073709551617"},
		{raw: `"a  b"`, want: `"a  b"`},
		{raw: "[NaN, -Infinity,\n null , true,]", want: "[NaN,-Infinity,null,true]"},
		{raw: `[{"a":[1,],},]`, want: `[{"a":[1]}]`},
		{raw: `["],",","]`, want: `["],",","]`},
	} {
		if got := JSONText(c.raw); got != c.want {
			t.Errorf("JSONText(%s) = %s, want %s", c.raw, got, c.want)
		}
	}
}

func TestJSONWords(t *testing.T) {
	const text = `{"a 1":[1.50,"2,3",-inf], "b":null,"c\"4":true}`
	var got []string
	for at, word := range JSONWords(text) {
		if !strings.HasPrefix(text[at:], word) {
			t.Errorf("%s is not at %d", word, at)
		}
		got = append(got, word)
	}
	if want := []string{"1.50", "-inf", "null", "true"}; !slices.Equal(got, want) {
		t.Errorf("JSONWords = %q, want %q", got, want)
	}
	for word, want := range map[string]float64{"inf": math.Inf(1), "-Infinity": math.Inf(-1), "NaN": math.NaN(), "null": 0, "1e400": 0} {
		f, ok := JSONNonFinite(word)
		if ok != (want != 0) || ok && Compare(Double(f), Double(want)) != 0 {
			t.Errorf("JSONNonFinite(%s) = %v, %v", word, f, ok)
		}
	}
}

// A null inside the value is NULL, and in DuckDB a JSON (D-013).
func TestJSONField(t *testing.T) {
	cases := []struct{ text, name, want string }{
		{`{"a":1,"b":[1,{"a":2}]}`, "b", `[1,{"a":2}]`},
		{`{"a":1,"A":"x y"}`, "A", `"x y"`},
		{`{"a":1}`, "A", "NULL"},
		{`{"a":{"b":1}}`, "b", "NULL"},
		{`{"\u0061\"":1}`, `a"`, "1"},
		{`{"":0}`, "", "0"},
		{`{"$.a":1,"a":2}`, "$.a", "1"},
		{`{"a":null}`, "a", "NULL"},
		{`{ "a" : null , "b" : [null] }`, "a", "NULL"},
		{`{"a":[null]}`, "a", "[null]"},
		{`{"a":"null"}`, "a", `"null"`},
		{`{ "a" : [ ] , "b" : 1 }`, "b", "1"},
		{`{}`, "a", "NULL"},
		{`[{"a":1}]`, "a", "NULL"},
		{`"a"`, "a", "NULL"},
	}
	for _, c := range cases {
		t.Run(c.text+" "+c.name, func(t *testing.T) {
			got := JSONField(c.text, c.name)
			if got.Text() != c.want {
				t.Errorf("JSONField = %s, want %s", got.Text(), c.want)
			}
			if !got.IsNull() && got.Kind() != KindJSON {
				t.Errorf("the kind is %d, want a JSON", got.Kind())
			}
			if c.name == "" || strings.Contains(c.name, `"`) {
				// DuckDB cannot write the path to such a key, and stops.
				return
			}
			reference(t, "", "", "select nullif(("+quote(c.text)+"::json)["+quote(c.name)+"], 'null'::json)::varchar", c.want)
		})
	}
}

// DuckDB counts the elements from 0, and from the end as quern does. An element
// that is null is NULL, and in DuckDB a JSON (D-013).
func TestJSONElement(t *testing.T) {
	cases := []struct {
		text string
		n    int64
		want string
	}{
		{`[1,"x",[2,3],null]`, 1, "1"},
		{`[1,"x",[2,3],null]`, 3, "[2,3]"},
		{`[1,"x",[2,3],null]`, 4, "NULL"},
		{`[1,"x",[2,3],null]`, 5, "NULL"},
		{`[1,"x",[2,3],null]`, -1, "NULL"},
		{`[ null , [null], "null" ]`, 1, "NULL"},
		{`[ null , [null], "null" ]`, 2, "[null]"},
		{`[ null , [null], "null" ]`, 3, `"null"`},
		{`[1,"x",[2,3],null]`, -4, "1"},
		{`[1,"x",[2,3],null]`, -5, "NULL"},
		{`[ 1 , "a,b" ]`, 2, `"a,b"`},
		{`[]`, 1, "NULL"},
		{`[]`, -1, "NULL"},
		{`{"a":1}`, 1, "NULL"},
		{`"abc"`, 1, "NULL"},
	}
	for _, c := range cases {
		t.Run(c.text+" "+strconv.FormatInt(c.n, 10), func(t *testing.T) {
			if got := JSONElement(c.text, c.n); got.Text() != c.want {
				t.Errorf("JSONElement = %s, want %s", got.Text(), c.want)
			}
			at := c.n
			if at > 0 {
				at--
			}
			reference(t, "", "", "select nullif(("+quote(c.text)+"::json)["+strconv.FormatInt(at, 10)+"], 'null'::json)::varchar", c.want)
		})
	}
	// No element has the number 0, which the binder refuses when it is written.
	if got := JSONElement("[1]", 0); !got.IsNull() {
		t.Errorf("JSONElement 0 = %s, want NULL", got.Text())
	}
}
