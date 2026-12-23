package value

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// compareCase is one comparison. The SQL that gave want is
//
//	select (<a> <op> <b>)::VARCHAR
//
// with the SQL of the two operands (typed.sql).
type compareCase struct {
	a    typed
	op   string
	b    typed
	want string
}

var comparisons = map[string]func(a, b Value) Value{
	"=": Eq, "<>": Ne, "<": Lt, "<=": Le, ">": Gt, ">=": Ge,
	"IS DISTINCT FROM": Distinct, "IS NOT DISTINCT FROM": NotDistinct,
}

// compare does what the binder and the executor do for a comparison: it finds
// the type the two sides share, casts both, and compares.
func compare(t *testing.T, c compareCase) string {
	t.Helper()
	ordering := strings.ContainsAny(c.op, "<>") && c.op != "<>"
	typ, ok := CompareType(c.a.t, c.b.t, ordering)
	if !ok {
		return "Binder Error"
	}
	var sides [2]Value
	for i, side := range []typed{c.a, c.b} {
		v, err := Cast(side.v, side.t, typ, zoneNamed(t, ""))
		if err != nil {
			return errorClass(t, err)
		}
		sides[i] = v
	}
	return comparisons[c.op](sides[0], sides[1]).Text()
}

func runCompareCases(t *testing.T, cases []compareCase) {
	t.Helper()
	for _, c := range cases {
		sql := "select (" + c.a.sql + " " + c.op + " " + c.b.sql + ")::VARCHAR"
		reference(t, "", "", sql, c.want)
		if got := compare(t, c); got != c.want {
			t.Errorf("%s: got %s, want %s", sql, got, c.want)
		}
	}
}

// A comparison with NULL is NULL, and IS [NOT] DISTINCT FROM never is.
func TestCompare_null(t *testing.T) {
	one := num(t, "1")
	runCompareCases(t, []compareCase{
		{one, "=", null, "NULL"},
		{null, "=", one, "NULL"},
		{null, "=", null, "NULL"},
		{one, "<>", null, "NULL"},
		{null, "<>", null, "NULL"},
		{one, "<", null, "NULL"},
		{null, "<=", one, "NULL"},
		{null, ">", one, "NULL"},
		{null, ">=", null, "NULL"},
		{str("a"), "=", null, "NULL"},
		{list(t, one), "=", null, "NULL"},
		{one, "IS DISTINCT FROM", null, "true"},
		{null, "IS DISTINCT FROM", one, "true"},
		{null, "IS DISTINCT FROM", null, "false"},
		{one, "IS DISTINCT FROM", one, "false"},
		{one, "IS NOT DISTINCT FROM", null, "false"},
		{null, "IS NOT DISTINCT FROM", null, "true"},
		{one, "IS NOT DISTINCT FROM", one, "true"},
		{one, "IS NOT DISTINCT FROM", num(t, "2"), "false"},
	})
}

// Numbers of different types compare in the type that holds both. No digit of
// an integer is lost on the way, whatever its size; a DOUBLE on either side
// makes the comparison one of DOUBLEs, which past 2^53 are not exact.
func TestCompare_numbers(t *testing.T) {
	runCompareCases(t, []compareCase{
		{num(t, "1"), "=", num(t, "1"), "true"},
		{num(t, "1"), "<", num(t, "2"), "true"},
		{num(t, "2"), "<=", num(t, "2"), "true"},
		{num(t, "-1"), ">", num(t, "1"), "false"},
		{num(t, "-1"), ">=", num(t, "-2"), "true"},
		{num(t, "1"), "<>", num(t, "1"), "false"},
		// INTEGER, BIGINT, HUGEINT, UHUGEINT and BIGNUM, mixed.
		{num(t, "2147483647"), "<", num(t, "2147483648"), "true"},
		{num(t, "1"), "=", val(t, "BIGINT", "1"), "true"},
		{val(t, "BIGINT", "9007199254740993"), "=", val(t, "BIGINT", "9007199254740992"), "false"},
		{val(t, "BIGINT", "9007199254740993"), ">", val(t, "BIGINT", "9007199254740992"), "true"},
		{num(t, "9223372036854775807"), "<", num(t, "9223372036854775808"), "true"},
		{num(t, "-9223372036854775808"), ">", num(t, "-9223372036854775809"), "true"},
		{val(t, "BIGINT", "-1"), "<", val(t, "HUGEINT", "18446744073709551616"), "true"},
		{val(t, "HUGEINT", "18446744073709551616"), "=", val(t, "HUGEINT", "18446744073709551617"), "false"},
		{val(t, "HUGEINT", "18446744073709551616"), "<", val(t, "HUGEINT", "18446744073709551617"), "true"},
		{val(t, "HUGEINT", "-18446744073709551616"), "<", val(t, "HUGEINT", "-1"), "true"},
		{
			val(t, "HUGEINT", "-170141183460469231731687303715884105728"), "<",
			val(t, "HUGEINT", "170141183460469231731687303715884105727"), "true",
		},
		{
			val(t, "UHUGEINT", "340282366920938463463374607431768211455"), ">",
			val(t, "UHUGEINT", "170141183460469231731687303715884105728"), "true",
		},
		{
			num(t, "340282366920938463463374607431768211455"), "<",
			num(t, "340282366920938463463374607431768211456"), "true",
		},
		{
			num(t, "340282366920938463463374607431768211456"), "=",
			num(t, "340282366920938463463374607431768211457"), "false",
		},
		{
			num(t, "-340282366920938463463374607431768211457"), "<",
			num(t, "-340282366920938463463374607431768211456"), "true",
		},
		{val(t, "BIGNUM", "-5"), "<", val(t, "BIGNUM", "3"), "true"},
		{val(t, "BIGINT", "5"), "=", val(t, "BIGNUM", "5"), "true"},
		// A signed and an unsigned 128-bit integer have no integer type that
		// holds both, and compare as DOUBLEs: 2^127-1 is not below 2^127.
		{val(t, "HUGEINT", "-1"), "<", val(t, "UHUGEINT", "1"), "true"},
		{
			num(t, "170141183460469231731687303715884105727"), "<",
			num(t, "170141183460469231731687303715884105728"), "false",
		},
		{
			val(t, "HUGEINT", "170141183460469231731687303715884105727"), "=",
			val(t, "UHUGEINT", "170141183460469231731687303715884105728"), "true",
		},
		// DECIMAL: the scales differ and the numbers still compare.
		{num(t, "1.5"), ">", num(t, "1.25"), "true"},
		{num(t, "1.50"), "=", num(t, "1.5"), "true"},
		{num(t, "-0.5"), "<", num(t, "0.25"), "true"},
		{num(t, "1"), "<", num(t, "1.5"), "true"},
		{num(t, "2"), "=", num(t, "2.0"), "true"},
		{val(t, "BIGINT", "9223372036854775807"), "<", num(t, "9223372036854775807.5"), "true"},
		{val(t, "BIGINT", "9223372036854775807"), "=", num(t, "9223372036854775807.0"), "true"},
		// 39 digits are past a DECIMAL, so the literal is a DOUBLE.
		{
			val(t, "HUGEINT", "99999999999999999999999999999999999999"), "=",
			num(t, "99999999999999999999999999999999999999.0"), "true",
		},
		// DOUBLE.
		{val(t, "DOUBLE", "1.5"), "=", num(t, "1.5"), "true"},
		{val(t, "DOUBLE", "0.1"), "=", num(t, "0.1"), "true"},
		{val(t, "DOUBLE", "1"), "=", num(t, "1"), "true"},
		{val(t, "DOUBLE", "0"), "=", val(t, "DOUBLE", "-0"), "true"},
		{val(t, "DOUBLE", "-0"), "<", val(t, "DOUBLE", "0"), "false"},
		{val(t, "DOUBLE", "nan"), "=", val(t, "DOUBLE", "nan"), "true"},
		{val(t, "DOUBLE", "nan"), "=", val(t, "DOUBLE", "-nan"), "true"},
		{val(t, "DOUBLE", "nan"), ">", val(t, "DOUBLE", "inf"), "true"},
		{val(t, "DOUBLE", "nan"), ">", num(t, "1"), "true"},
		{val(t, "DOUBLE", "nan"), "<", num(t, "1"), "false"},
		{val(t, "DOUBLE", "-inf"), "<", val(t, "DOUBLE", "-1e308"), "true"},
		{val(t, "DOUBLE", "inf"), ">", val(t, "DOUBLE", "1e308"), "true"},
		{val(t, "BIGINT", "9007199254740993"), "=", val(t, "DOUBLE", "9007199254740992"), "true"},
		{val(t, "HUGEINT", "18446744073709551617"), "=", val(t, "DOUBLE", "18446744073709551616"), "true"},
		// BOOLEAN.
		{val(t, "BOOLEAN", "true"), ">", val(t, "BOOLEAN", "false"), "true"},
		{val(t, "BOOLEAN", "true"), "=", num(t, "1"), "true"},
		{val(t, "BOOLEAN", "true"), "=", num(t, "2"), "false"},
		{val(t, "BOOLEAN", "false"), "<", num(t, "1"), "true"},
		{val(t, "BOOLEAN", "true"), "=", val(t, "DOUBLE", "1"), "true"},
		{val(t, "BOOLEAN", "true"), "=", val(t, "DOUBLE", "1.5"), "false"},
		{val(t, "BOOLEAN", "true"), "<", val(t, "DOUBLE", "1"), "Binder Error"},
	})
}

// A HUGEINT and a DECIMAL compare as the numbers they are, with every digit of
// both. DuckDB brings the two to DECIMAL(38, scale) and fails for a HUGEINT with
// more digits before the point than that holds. duckdb is its answer where it
// is not want.
func TestCompare_hugeIntAndDecimal(t *testing.T) {
	huge := func(text string) typed { return val(t, "HUGEINT", text) }
	n := func(text string) typed { return num(t, text) }
	const fails = "Conversion Error"
	cases := []struct {
		compareCase
		duckdb string
	}{
		{compareCase{huge("1"), ">", n("0.5"), "true"}, ""},
		{compareCase{huge("0"), ">", n("0.5"), "false"}, ""},
		{compareCase{n("0.5"), "<", huge("1"), "true"}, ""},
		{compareCase{huge("1"), "=", n("1.0"), "true"}, ""},
		{compareCase{huge("1"), "<>", n("1.5"), "true"}, ""},
		{compareCase{huge("2"), "IS DISTINCT FROM", n("2.00"), "false"}, ""},
		{compareCase{huge("-18446744073709551617"), "<", n("-0.5"), "true"}, ""},
		{compareCase{nullOf("HUGEINT", HugeIntType), ">", n("0.5"), "NULL"}, ""},
		// As DOUBLEs, the two sides of each are one number.
		{compareCase{huge("9007199254740992"), "<", n("9007199254740992.5"), "true"}, ""},
		{compareCase{huge("18446744073709551617"), ">", n("18446744073709551616.5"), "true"}, ""},
		// 18 digits before the point are left beside a scale of 20.
		{compareCase{huge("1"), ">", n("0.00000000000000000001"), "true"}, ""},
		{compareCase{huge("1000000000000000000"), ">", n("0.00000000000000000001"), "true"}, fails},
		// 10^37 has 38 digits, and DECIMAL(38,1) holds 37 before the point.
		{compareCase{huge("10000000000000000000000000000000000000"), ">", n("0.5"), "true"}, fails},
		{compareCase{huge("-10000000000000000000000000000000000000"), "<=", n("-0.5"), "true"}, fails},
		{compareCase{huge("170141183460469231731687303715884105727"), ">=", n("9999999999999999999999999999999999999.5"), "true"}, fails},
		{compareCase{huge("170141183460469231731687303715884105727"), "=", n("1.5"), "false"}, fails},
	}
	for _, c := range cases {
		for _, ordering := range [...]bool{false, true} {
			if typ, ok := CompareType(c.a.t, c.b.t, ordering); !ok || typ.Kind != KindNumber {
				t.Errorf("CompareType(%s, %s, %v) = %s, %v, want the type for numbers", c.a.t, c.b.t, ordering, typ, ok)
			}
		}
		sql := "select (" + c.a.sql + " " + c.op + " " + c.b.sql + ")::VARCHAR"
		reference(t, "", "", sql, cmp.Or(c.duckdb, c.want))
		if got := compare(t, c.compareCase); got != c.want {
			t.Errorf("%s: got %s, want %s", sql, got, c.want)
		}
	}
}

// A quoted string takes the type of the other side. A VARCHAR that is not a
// literal does too for =, and is refused for <.
func TestCompare_strings(t *testing.T) {
	varchar := func(s string) typed { return val(t, "VARCHAR", s) }
	runCompareCases(t, []compareCase{
		// Strings compare by their bytes.
		{str("a"), "=", str("a"), "true"},
		{str("a"), "<", str("b"), "true"},
		{str("a"), "<", str("B"), "false"},
		{str("a"), "<", str("ab"), "true"},
		{str(""), "<", str("a"), "true"},
		{str("é"), ">", str("z"), "true"},
		{str("a"), "=", str("A"), "false"},
		{str("a "), "=", str("a"), "false"},
		{str("10"), "<", str("9"), "true"},
		// A quoted string beside a number is a number.
		{num(t, "2"), "=", str("2"), "true"},
		{str("2"), "=", num(t, "2"), "true"},
		{num(t, "2"), "=", str(" 2 "), "true"},
		{num(t, "10"), ">", str("9"), "true"},
		{num(t, "2"), "=", str("2.4"), "true"},
		{num(t, "2"), "=", str("x"), failed},
		{num(t, "2"), "<", str("x"), failed},
		{num(t, "1.5"), "=", str("1.5"), "true"},
		{num(t, "1.5"), "=", str("1.54"), "true"},
		{num(t, "1.5"), "=", str("10.5"), failed},
		{val(t, "DOUBLE", "1.5"), "=", str("1.5"), "true"},
		{val(t, "BOOLEAN", "true"), "=", str("yes"), "true"},
		{val(t, "BOOLEAN", "true"), "=", str("on"), failed},
		// A VARCHAR beside a number converts for = and is refused for <.
		{num(t, "2"), "=", varchar("2"), "true"},
		{varchar("2"), "=", num(t, "2"), "true"},
		{num(t, "2"), "=", varchar("x"), failed},
		{num(t, "2"), "<", varchar("3"), "Binder Error"},
		{varchar("3"), ">=", num(t, "2"), "Binder Error"},
		{varchar("1.5"), "=", val(t, "DOUBLE", "1.5"), "true"},
		{varchar("true"), "=", val(t, "BOOLEAN", "true"), "true"},
		{varchar("a"), "<", str("b"), "true"},
		{varchar("a"), "=", varchar("a"), "true"},
	})
}

func TestCompare_datesAndUUIDs(t *testing.T) {
	date := func(s string) typed { return val(t, "DATE", s) }
	stamp := func(s string) typed { return val(t, "TIMESTAMP", s) }
	instant := func(s string) typed { return val(t, "TIMESTAMPTZ", s) }
	uuid := func(s string) typed { return val(t, "UUID", s) }
	runCompareCases(t, []compareCase{
		{date("2026-12-16"), "<", date("2026-12-17"), "true"},
		{date("2026-12-16"), "=", date("2026-12-16"), "true"},
		{date("0044-03-15 (BC)"), "<", date("0001-01-01"), "true"},
		{date("infinity"), ">", date("5881580-07-10"), "true"},
		{date("-infinity"), "<", date("-5877641-06-25"), "true"},
		{val(t, "TIME", "17:10:00"), "<", val(t, "TIME", "17:10:00.000001"), "true"},
		{val(t, "TIME", "24:00:00"), ">", val(t, "TIME", "23:59:59.999999"), "true"},
		{stamp("2026-12-16 17:10:00"), "<", stamp("2026-12-16 17:10:00.000001"), "true"},
		{stamp("1969-12-31 23:59:59"), "<", stamp("1970-01-01 00:00:00"), "true"},
		{stamp("infinity"), ">", stamp("294247-01-10 04:00:54.775806"), "true"},
		// Two instants are the same whatever offset they were written with.
		{instant("2026-12-16T17:10:00+09:00"), "=", instant("2026-12-16T08:10:00Z"), "true"},
		{instant("2026-12-16T17:10:00+09:00"), "<", instant("2026-12-16T17:10:00Z"), "true"},
		// A quoted string beside a date is a date.
		{date("2026-12-16"), "=", str("2026-12-16"), "true"},
		{date("2026-12-16"), "<", str("2026-12-17"), "true"},
		{date("2026-12-16"), "=", str("2026/12/16"), "true"},
		{date("2026-12-16"), "=", str("yesterday"), failed},
		{stamp("2026-12-16 17:10:00"), "=", str("2026-12-16T17:10:00"), "true"},
		{stamp("2026-12-16 17:10:00"), ">", str("2026-12-16"), "true"},
		{instant("2026-12-16T17:10:00+09:00"), "=", str("2026-12-16T08:10:00Z"), "true"},
		// A DATE beside a TIMESTAMP is the midnight that starts it.
		{date("2026-12-16"), "=", stamp("2026-12-16 00:00:00"), "true"},
		{date("2026-12-16"), "<", stamp("2026-12-16 00:00:00.000001"), "true"},
		{date("2026-12-16"), "=", instant("2026-12-16T00:00:00Z"), "true"},
		{stamp("2026-12-16 17:10:00"), "=", instant("2026-12-16T17:10:00Z"), "true"},
		// A UUID compares as its 128 bits, the first digit weighing most.
		{uuid("00000000-0000-0000-0000-000000000001"), "<", uuid("00000000-0000-0000-0000-000000000002"), "true"},
		{uuid("7fffffff-ffff-ffff-ffff-ffffffffffff"), "<", uuid("80000000-0000-0000-0000-000000000000"), "true"},
		{uuid("ffffffff-ffff-ffff-ffff-ffffffffffff"), ">", uuid("00000000-0000-0000-0000-000000000000"), "true"},
		{uuid("00000000-0000-0000-0001-000000000000"), ">", uuid("00000000-0000-0000-0000-ffffffffffff"), "true"},
		{uuid("550e8400-e29b-41d4-a716-446655440000"), "=", str("550E8400E29B41D4A716446655440000"), "true"},
		// json_test.go has the comparisons of a JSON that differ.
		{val(t, "JSON", `{"a":1}`), "=", val(t, "JSON", `{"a":1}`), "true"},
		{val(t, "JSON", "[1]"), "<", val(t, "JSON", "[2]"), "true"},
		{val(t, "JSON", `{"a":1}`), "=", str(`{"a":1}`), "true"},
	})
}

// Inside a LIST or a STRUCT, NULL is a value: the same as NULL and after
// everything else. Only a NULL at the top makes a comparison NULL.
func TestCompare_nested(t *testing.T) {
	n := func(text string) typed { return num(t, text) }
	runCompareCases(t, []compareCase{
		{list(t, n("1"), n("2")), "=", list(t, n("1"), n("2")), "true"},
		{list(t, n("1"), n("2")), "<", list(t, n("1"), n("3")), "true"},
		{list(t, n("1")), "<", list(t, n("1"), n("2")), "true"},
		{list(t), "<", list(t, n("1")), "true"},
		{list(t, n("2")), ">", list(t, n("1"), n("9")), "true"},
		{list(t, n("1"), null), "=", list(t, n("1"), null), "true"},
		{list(t, n("1"), null), "<>", list(t, n("1"), null), "false"},
		{list(t, n("1"), null), "<", list(t, n("1"), n("2")), "false"},
		{list(t, n("1"), null), ">", list(t, n("1"), n("2")), "true"},
		{list(t, null), "=", list(t, null), "true"},
		{list(t, n("1"), null), "IS DISTINCT FROM", list(t, n("1"), null), "false"},
		{list(t, list(t, n("1")), null), "<", list(t, list(t, n("1")), list(t, n("0"))), "false"},
		// The entries of two lists get one type first.
		{list(t, n("1"), n("2")), "=", list(t, n("1.0"), n("2.0")), "true"},
		{list(t, n("1")), "<", list(t, val(t, "DOUBLE", "1.5")), "true"},
		{list(t, n("1")), "=", list(t, str("1")), "true"},
		{list(t, str("a")), "<", list(t, str("B")), "false"},
		// Entries that are all NULL need no conversion between their types.
		{list(t, nullOf("INTEGER", IntegerType)), "=", list(t, val(t, "TIME", "17:10:00")), "false"},
		{list(t, n("1")), "=", list(t, val(t, "TIME", "17:10:00")), failed},
		{list(t, val(t, "DOUBLE", "nan")), "=", list(t, val(t, "DOUBLE", "nan")), "true"},
		// A STRUCT compares field by field, and the fields pair up by name.
		{row("a", n("1")), "=", row("a", n("1")), "true"},
		{row("a", n("1"), "b", n("2")), "<", row("a", n("1"), "b", n("3")), "true"},
		{row("a", n("1"), "b", n("9")), "<", row("a", n("2"), "b", n("0")), "true"},
		{row("a", null), "=", row("a", null), "true"},
		{row("a", n("1"), "b", null), "<", row("a", n("1"), "b", n("2")), "false"},
		{row("a", n("1"), "b", n("2")), "=", row("b", n("2"), "a", n("1")), "true"},
		{row("a", n("1"), "b", n("2")), "<", row("b", n("3"), "a", n("0")), "false"},
		{row("a", n("1")), "=", row("A", n("1")), "true"},
		{row("a", n("1")), "=", row("b", n("1")), "false"},
		{row("a", n("1")), "=", row("a", n("1"), "b", null), "true"},
		{row("a", n("1")), "=", row("a", val(t, "DOUBLE", "1")), "true"},
		{row("a", list(t, n("1"), null)), "=", row("a", list(t, n("1"), null)), "true"},
		{list(t, row("a", n("1"))), "<", list(t, row("a", n("2"))), "true"},
	})
}

// sortCase is one ORDER BY. The SQL that gave want is
//
//	select x::VARCHAR from (values (<xs[0]>), (<xs[1]>), …) t(x) order by x <order>
//
// and want is the rows in order, joined by semicolons.
type sortCase struct {
	xs    []typed
	order string
	want  string
}

// NULL goes last, ascending or descending, unless the query says NULLS FIRST.
// A NULL inside a LIST or a STRUCT is the greatest value instead, and DESC
// turns it around with the rest.
func TestOrder(t *testing.T) {
	n := func(text string) typed { return num(t, text) }
	double := func(s string) typed { return val(t, "DOUBLE", s) }
	ints := []typed{n("2"), null, n("-1"), n("10"), null, n("0")}
	lists := []typed{
		list(t, n("1"), null), null, list(t, n("2")), list(t), list(t, null, n("1")),
		list(t, n("1"), n("2")), list(t, n("1")),
	}
	rows := []typed{
		row("a", n("1"), "b", null), row("a", null, "b", n("0")), null,
		row("a", n("1"), "b", n("2")), row("a", n("0"), "b", n("9")),
	}
	cases := []sortCase{
		{xs: ints, want: "-1;0;2;10;NULL;NULL"},
		{xs: ints, order: "ASC", want: "-1;0;2;10;NULL;NULL"},
		{xs: ints, order: "DESC", want: "10;2;0;-1;NULL;NULL"},
		{xs: ints, order: "NULLS FIRST", want: "NULL;NULL;-1;0;2;10"},
		{xs: ints, order: "ASC NULLS LAST", want: "-1;0;2;10;NULL;NULL"},
		{xs: ints, order: "DESC NULLS FIRST", want: "NULL;NULL;10;2;0;-1"},
		{xs: ints, order: "DESC NULLS LAST", want: "10;2;0;-1;NULL;NULL"},
		{
			xs:   []typed{double("1"), double("nan"), null, double("-inf"), double("inf"), double("-1.5"), double("0")},
			want: "-inf;-1.5;0.0;1.0;inf;nan;NULL",
		},
		{
			xs:    []typed{double("1"), double("nan"), null, double("-inf"), double("inf"), double("-1.5"), double("0")},
			order: "DESC",
			want:  "nan;inf;1.0;0.0;-1.5;-inf;NULL",
		},
		{
			xs:   []typed{str("b"), str("é"), str("B"), str("a"), null, str(""), str("ab"), str("z"), str("Z")},
			want: ";B;Z;a;ab;b;z;é;NULL",
		},
		{
			xs:    []typed{val(t, "BOOLEAN", "false"), null, val(t, "BOOLEAN", "true")},
			order: "DESC",
			want:  "true;false;NULL",
		},
		// Integers of every size, in one HUGEINT column.
		{
			xs: []typed{
				n("9223372036854775808"), n("-9223372036854775809"), n("9007199254740993"), n("0"),
				n("9007199254740992"), n("170141183460469231731687303715884105727"), n("-1"),
			},
			want: "-9223372036854775809;-1;0;9007199254740992;9007199254740993;" +
				"9223372036854775808;170141183460469231731687303715884105727",
		},
		{
			xs:   []typed{n("1.5"), n("-0.25"), n("10"), n("1.25"), null},
			want: "-0.25;1.25;1.50;10.00;NULL",
		},
		{
			xs: []typed{
				val(t, "DATE", "2026-12-16"), val(t, "DATE", "infinity"), null, val(t, "DATE", "0044-03-15 (BC)"),
				val(t, "DATE", "-infinity"), val(t, "DATE", "1969-12-31"),
			},
			want: "-infinity;0044-03-15 (BC);1969-12-31;2026-12-16;infinity;NULL",
		},
		{
			xs: []typed{
				val(t, "TIMESTAMP", "2026-12-16 17:10:00"), val(t, "TIMESTAMP", "2026-12-16 17:10:00.5"),
				val(t, "TIMESTAMP", "1969-12-31 23:59:59"), null, val(t, "TIMESTAMP", "2026-12-16"),
			},
			order: "DESC",
			want:  "2026-12-16 17:10:00.5;2026-12-16 17:10:00;2026-12-16 00:00:00;1969-12-31 23:59:59;NULL",
		},
		{
			xs: []typed{
				val(t, "UUID", "80000000-0000-0000-0000-000000000000"), val(t, "UUID", "ffffffff-ffff-ffff-ffff-ffffffffffff"),
				val(t, "UUID", "00000000-0000-0000-0000-000000000001"), val(t, "UUID", "7fffffff-ffff-ffff-ffff-ffffffffffff"),
			},
			want: "00000000-0000-0000-0000-000000000001;7fffffff-ffff-ffff-ffff-ffffffffffff;" +
				"80000000-0000-0000-0000-000000000000;ffffffff-ffff-ffff-ffff-ffffffffffff",
		},
		{xs: lists, want: "[];[1];[1, 2];[1, NULL];[2];[NULL, 1];NULL"},
		{xs: lists, order: "DESC", want: "[NULL, 1];[2];[1, NULL];[1, 2];[1];[];NULL"},
		{xs: lists, order: "NULLS FIRST", want: "NULL;[];[1];[1, 2];[1, NULL];[2];[NULL, 1]"},
		{xs: lists, order: "DESC NULLS FIRST", want: "NULL;[NULL, 1];[2];[1, NULL];[1, 2];[1];[]"},
		{
			xs:   rows,
			want: "{'a': 0, 'b': 9};{'a': 1, 'b': 2};{'a': 1, 'b': NULL};{'a': NULL, 'b': 0};NULL",
		},
		{
			xs:    rows,
			order: "DESC",
			want:  "{'a': NULL, 'b': 0};{'a': 1, 'b': NULL};{'a': 1, 'b': 2};{'a': 0, 'b': 9};NULL",
		},
	}
	for _, c := range cases {
		typ, vals, sqls := unify(t, c.xs)
		sql := "select x::VARCHAR from (values (" + strings.Join(sqls, "), (") + ")) t(x) order by x " + c.order
		reference(t, "", "", sql, c.want)

		desc, nullsFirst := strings.HasPrefix(c.order, "DESC"), strings.HasSuffix(c.order, "NULLS FIRST")
		slices.SortStableFunc(vals, func(a, b Value) int { return Order(a, b, desc, nullsFirst) })
		shown := make([]string, len(vals))
		for i, v := range vals {
			shown[i] = show(t, v, typ)
		}
		if got := strings.Join(shown, ";"); got != c.want {
			t.Errorf("%s\n got %s\nwant %s", sql, got, c.want)
		}
	}
}

// groupCase is one GROUP BY. The SQL that gave want is
//
//	select string_agg(i::VARCHAR, ',' order by i)
//	from (values (0, <xs[0]>), (1, <xs[1]>), …) t(i, x) group by x order by min(i)
//
// and want is the positions of the values of each group, the groups joined by
// semicolons.
type groupCase struct {
	xs   []typed
	want string
}

// AppendKey gives the groups of GROUP BY and DISTINCT: NULLs are one group,
// so are the NaNs, and so are 0 and -0.
func TestAppendKey(t *testing.T) {
	n := func(text string) typed { return num(t, text) }
	double := func(s string) typed { return val(t, "DOUBLE", s) }
	cases := []groupCase{
		{xs: []typed{n("1"), n("2"), n("1"), null, n("2"), null}, want: "0,2;1,4;3,5"},
		{
			xs:   []typed{double("nan"), double("0"), double("-nan"), double("-0"), null, double("1"), null, double("1.0")},
			want: "0,2;1,3;4,6;5,7",
		},
		{xs: []typed{str("a"), str("A"), str("a"), str(""), null, str("a "), str("")}, want: "0,2;1;3,6;4;5"},
		{xs: []typed{n("1.5"), n("1.50"), n("-1.5"), n("0.0"), n("0"), n("15")}, want: "0,1;2;3,4;5"},
		{
			xs: []typed{
				n("18446744073709551616"), n("18446744073709551617"), n("18446744073709551616"),
				n("9007199254740993"), n("9007199254740992"), n("-18446744073709551616"),
			},
			want: "0,2;1;3;4;5",
		},
		{
			xs: []typed{
				val(t, "BOOLEAN", "true"), val(t, "BOOLEAN", "false"), null, val(t, "BOOLEAN", "true"),
			},
			want: "0,3;1;2",
		},
		{
			xs: []typed{
				val(t, "TIMESTAMPTZ", "2026-12-16T17:10:00+09:00"), val(t, "TIMESTAMPTZ", "2026-12-16T08:10:00Z"),
				val(t, "TIMESTAMPTZ", "2026-12-16T17:10:00Z"),
			},
			want: "0,1;2",
		},
		{
			xs: []typed{
				list(t, n("1"), null), list(t, n("1")), list(t, n("1"), null), list(t), null, list(t, null),
				list(t, null, n("1")), list(t), null, list(t, n("1"), n("2")),
			},
			want: "0,2;1;3,7;4,8;5;6;9",
		},
		// A list of two strings is not the list of their join.
		{xs: []typed{list(t, str("ab"), str("c")), list(t, str("a"), str("bc")), list(t, str("abc"))}, want: "0;1;2"},
		{
			xs: []typed{
				row("a", n("1"), "b", null), row("a", n("1"), "b", null), row("a", null, "b", n("1")),
				null, row("a", null, "b", null), row("a", null, "b", null),
			},
			want: "0,1;2;3;4,5",
		},
	}
	for _, c := range cases {
		_, vals, sqls := unify(t, c.xs)
		for i := range sqls {
			sqls[i] = "(" + strconv.Itoa(i) + ", " + sqls[i] + ")"
		}
		sql := "select string_agg(i::VARCHAR, ',' order by i) from (values " + strings.Join(sqls, ", ") +
			") t(i, x) group by x order by min(i)"
		reference(t, "", "", sql, c.want)

		var groups []string
		at := map[string]int{}
		for i, v := range vals {
			key := string(v.AppendKey(nil))
			g, seen := at[key]
			if !seen {
				g = len(groups)
				at[key] = g
				groups = append(groups, strconv.Itoa(i))
				continue
			}
			groups[g] += "," + strconv.Itoa(i)
		}
		if got := strings.Join(groups, ";"); got != c.want {
			t.Errorf("%s\n got %s\nwant %s", sql, got, c.want)
		}
	}
}

// Two values of one type share a key exactly when Compare calls them the
// same, whatever the pair.
func TestAppendKey_agreesWithCompare(t *testing.T) {
	n := func(text string) typed { return num(t, text) }
	columns := [][]typed{
		{n("1"), n("2"), null, n("-1"), n("18446744073709551616"), n("18446744073709551617")},
		{val(t, "DOUBLE", "nan"), val(t, "DOUBLE", "-nan"), val(t, "DOUBLE", "0"), val(t, "DOUBLE", "-0"), null},
		{n("1.5"), n("1.50"), n("15"), n("0.0"), n("0")},
		{str("a"), str(""), null, str("a\x00"), str("b")},
		{list(t), list(t, null), list(t, n("1")), list(t, n("1"), null), list(t, null, n("1")), null},
		{row("a", n("1"), "b", null), row("a", null, "b", n("1")), row("a", null, "b", null), null},
	}
	for _, column := range columns {
		_, vals, sqls := unify(t, column)
		for i, a := range vals {
			for j, b := range vals {
				same := string(a.AppendKey(nil)) == string(b.AppendKey(nil))
				if same != (Compare(a, b) == 0) {
					t.Errorf("%s and %s: same key %v, Compare %d", sqls[i], sqls[j], same, Compare(a, b))
				}
			}
		}
	}
}

// The three values of SQL's logic. The SQL that gave want is
//
//	select (<a> AND <b>)::VARCHAR
//	select (<a> OR <b>)::VARCHAR
//	select (NOT <a>)::VARCHAR
func TestLogic(t *testing.T) {
	yes, no := val(t, "BOOLEAN", "true"), val(t, "BOOLEAN", "false")
	cases := []struct {
		a, b    typed
		and, or string
	}{
		{yes, yes, "true", "true"},
		{yes, no, "false", "true"},
		{yes, null, "NULL", "true"},
		{no, yes, "false", "true"},
		{no, no, "false", "false"},
		{no, null, "false", "NULL"},
		{null, yes, "NULL", "true"},
		{null, no, "false", "NULL"},
		{null, null, "NULL", "NULL"},
	}
	for _, c := range cases {
		reference(t, "", "", "select ("+c.a.sql+" AND "+c.b.sql+")::VARCHAR", c.and)
		if got := And(c.a.v, c.b.v).Text(); got != c.and {
			t.Errorf("%s AND %s: got %s, want %s", c.a.sql, c.b.sql, got, c.and)
		}
		reference(t, "", "", "select ("+c.a.sql+" OR "+c.b.sql+")::VARCHAR", c.or)
		if got := Or(c.a.v, c.b.v).Text(); got != c.or {
			t.Errorf("%s OR %s: got %s, want %s", c.a.sql, c.b.sql, got, c.or)
		}
	}
	for _, c := range []struct {
		a    typed
		want string
	}{{yes, "false"}, {no, "true"}, {null, "NULL"}} {
		reference(t, "", "", "select (NOT "+c.a.sql+")::VARCHAR", c.want)
		if got := Not(c.a.v).Text(); got != c.want {
			t.Errorf("NOT %s: got %s, want %s", c.a.sql, got, c.want)
		}
	}
}
