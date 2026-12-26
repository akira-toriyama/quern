package value

import (
	"cmp"
	"strings"
	"testing"
)

// marked is a HUGEINT that DuckDB has as a DOUBLE: a place of the input with a
// whole number outside 64 bits.
func marked() Type {
	typ := HugeIntType
	typ.DoubleInDuckDB = true
	return typ
}

// asDuckDB names the type t as DuckDB has it.
func asDuckDB(t Type) string {
	if t.DoubleInDuckDB {
		return DoubleType.String()
	}
	return t.String()
}

// doubleAnswers is what DuckDB 2.0.1 answers for the DOUBLE column w beside
// every operand of pairOperands and beside itself, in the form of pairAnswers:
// w first, and then w second.
var doubleAnswers = [2]struct{ mix, eq, lt string }{
	{
		mix: "DOUBLE|Binder Error|DOUBLE|DOUBLE|DOUBLE|DOUBLE|DOUBLE|DOUBLE|DOUBLE|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|JSON|DOUBLE|DOUBLE|DOUBLE|DOUBLE",
		eq:  "NULL|false|false|false|false|false|false|false|false|false|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|false|Conversion Error|NULL|true",
		lt:  "NULL|Binder Error|false|false|false|false|false|false|false|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Conversion Error|false|Conversion Error|NULL|false",
	},
	{
		mix: "DOUBLE|Binder Error|DOUBLE|DOUBLE|DOUBLE|DOUBLE|DOUBLE|DOUBLE|DOUBLE|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|JSON|DOUBLE|DOUBLE|DOUBLE|DOUBLE",
		eq:  "NULL|false|false|false|false|false|false|false|false|false|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|false|Conversion Error|NULL|true",
		lt:  "NULL|Binder Error|true|true|true|true|true|true|true|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Conversion Error|true|Conversion Error|NULL|false",
	},
}

// A HUGEINT with the mark is what a DOUBLE column is in DuckDB: beside every
// kind, MixType gives the type of DuckDB, where the HUGEINT with the mark
// stands for the DOUBLE, and the two compare as in DuckDB or are refused as
// there. The queries are those of TestPairs, over a view with the DOUBLE
// column w, which holds 2.
func TestPairs_hugeIntThatDuckDBHasAsDouble(t *testing.T) {
	view := pairView + ", 2::DOUBLE as w"
	w := operand{"w", marked(), HugeInt(0, 2)}
	ops := append(pairOperands(t), w)
	for side, answers := range doubleAnswers {
		mix, eq, lt := strings.Split(answers.mix, "|"), strings.Split(answers.eq, "|"), strings.Split(answers.lt, "|")
		if len(mix) != len(ops) || len(eq) != len(ops) || len(lt) != len(ops) {
			t.Fatalf("doubleAnswers[%d] has %d, %d and %d answers for %d operands", side, len(mix), len(eq), len(lt), len(ops))
		}
		for i, other := range ops {
			x, y := w, other
			if side == 1 {
				x, y = other, w
			}
			check := func(sql, got, want string) {
				t.Helper()
				reference(t, "", view, sql, want)
				if got != want {
					t.Errorf("got %s, want %s (%s)", got, want, sql)
				}
			}
			got := "Binder Error"
			if typ, ok := MixType(x.typ, y.typ); ok {
				got = asDuckDB(typ)
			}
			check("select typeof(coalesce("+x.sql+", "+y.sql+")) from t", got, mix[i])
			check("select ("+x.sql+" = "+y.sql+")::VARCHAR from t", comparePair(t, x, y, false), eq[i])
			check("select ("+x.sql+" < "+y.sql+")::VARCHAR from t", comparePair(t, x, y, true), lt[i])
		}
	}
}

// The numbers of a HUGEINT with the mark beside a text of the input and beside
// a DECIMAL: both sides keep every digit, where DuckDB rounds both to a DOUBLE.
// duckdb is its answer where it is not want. The SQL has the HUGEINT as a
// DOUBLE, which is what DuckDB reads there.
func TestCompare_hugeIntThatDuckDBHasAsDouble(t *testing.T) {
	huge := func(text string) typed {
		return typed{v: fromString(t, text, HugeIntType, zoneNamed(t, "")), t: marked(), sql: text + "::DOUBLE"}
	}
	text := func(s string) typed { return val(t, "VARCHAR", s) }
	n := func(text string) typed { return num(t, text) }
	const fails, refused = "Conversion Error", "Binder Error"
	cases := []struct {
		compareCase
		duckdb string
	}{
		// A text of the input is read as the number it shows. As a HUGEINT,
		// '0.5' would be 1.
		{compareCase{huge("1"), "=", text("0.5"), "false"}, ""},
		{compareCase{text("0.5"), "=", huge("1"), "false"}, ""},
		{compareCase{huge("1"), "<>", text("0.5"), "true"}, ""},
		{compareCase{huge("1"), "=", text("1.0"), "true"}, ""},
		{compareCase{huge("10"), "=", text(" 1e1 "), "true"}, ""},
		{compareCase{huge("0"), "=", text("-0.0"), "true"}, ""},
		{compareCase{huge("1"), "IS DISTINCT FROM", text("1"), "false"}, ""},
		{compareCase{huge("1"), "IS NOT DISTINCT FROM", text("1.5"), "false"}, ""},
		{compareCase{huge("1"), "=", text("inf"), "false"}, ""},
		{compareCase{huge("1"), "=", text("nan"), "false"}, ""},
		{compareCase{huge("1"), "=", nullOf("VARCHAR", VarcharType), "NULL"}, ""},
		{compareCase{huge("1"), "=", text("one"), fails}, ""},
		{compareCase{huge("1"), "=", text(""), fails}, ""},
		{compareCase{huge("1"), "=", text("0x1"), fails}, ""},
		// DuckDB does not order a DOUBLE and a text either.
		{compareCase{huge("1"), "<", text("0.5"), refused}, ""},
		{compareCase{text("0.5"), ">=", huge("1"), refused}, ""},
		// As DOUBLEs, the two sides of each are one number.
		{compareCase{huge("18446744073709551617"), "=", text("18446744073709551617"), "true"}, ""},
		{compareCase{huge("18446744073709551617"), "=", text("18446744073709551616"), "false"}, "true"},
		{compareCase{huge("18446744073709551617"), "<>", text("18446744073709551616.5"), "true"}, "false"},
		// A DECIMAL: no value fails in DuckDB, which has no DECIMAL(38, scale) here.
		{compareCase{huge("1"), ">", n("0.5"), "true"}, ""},
		{compareCase{huge("0"), ">", n("0.5"), "false"}, ""},
		{compareCase{huge("10000000000000000000000000000000000000"), ">", n("0.5"), "true"}, ""},
		{compareCase{huge("170141183460469231731687303715884105727"), "=", n("1.5"), "false"}, ""},
		{compareCase{huge("18446744073709551617"), ">", n("18446744073709551616.5"), "true"}, "false"},
		// A whole number: the HUGEINT that it is.
		{compareCase{huge("18446744073709551617"), "=", n("18446744073709551617"), "true"}, ""},
		{compareCase{huge("18446744073709551617"), "=", n("18446744073709551616"), "false"}, "true"},
		{compareCase{huge("18446744073709551617"), ">", val(t, "BIGINT", "5"), "true"}, ""},
		// A DOUBLE: as DOUBLEs, as in DuckDB.
		{compareCase{huge("18446744073709551617"), "=", val(t, "DOUBLE", "18446744073709551616"), "true"}, ""},
		{compareCase{huge("1"), "<", val(t, "DOUBLE", "1.5"), "true"}, ""},
	}
	for _, c := range cases {
		sql := "select (" + c.a.sql + " " + c.op + " " + c.b.sql + ")::VARCHAR"
		reference(t, "", "", sql, cmp.Or(c.duckdb, c.want))
		if got := compare(t, c.compareCase); got != c.want {
			t.Errorf("%s: got %s, want %s", sql, got, c.want)
		}
	}
	// Without the mark, DuckDB has a HUGEINT too, and rounds the text to one.
	plain := compareCase{val(t, "HUGEINT", "1"), "=", text("0.5"), "true"}
	runCompareCases(t, []compareCase{plain})
}

// The mark stays on the type that two whole numbers have together, also inside
// a list and a field, and a type without it gets none.
func TestMixType_keepsTheMarkOfADouble(t *testing.T) {
	plain, lit := HugeIntType, StringLiteralType
	cases := []struct {
		name string
		a, b Type
		want bool
	}{
		{"two HUGEINTs, the first marked", marked(), plain, true},
		{"two HUGEINTs, the second marked", plain, marked(), true},
		{"two HUGEINTs, both marked", marked(), marked(), true},
		{"two HUGEINTs without it", plain, plain, false},
		{"a BIGINT", marked(), BigIntType, true},
		{"an INTEGER before it", IntegerType, marked(), true},
		{"a NULL", NullType, marked(), true},
		{"a quoted string", marked(), lit, true},
		{"a BIGINT and a HUGEINT without it", BigIntType, plain, false},
	}
	for _, c := range cases {
		for _, wrap := range []struct {
			name string
			of   func(Type) Type
			in   func(Type) Type
		}{
			{"", func(t Type) Type { return t }, func(t Type) Type { return t }},
			{" in a list", ListOf, func(t Type) Type { return *t.Elem }},
			{" in a field", func(t Type) Type { return StructOf(Field{Name: "a", Type: t}) }, func(t Type) Type { return t.Fields[0].Type }},
		} {
			a, b := wrap.of(c.a), wrap.of(c.b)
			if wrap.name != "" && (c.a.Kind == KindStringLiteral || c.b.Kind == KindStringLiteral) {
				continue // a quoted string inside a list is a VARCHAR by then
			}
			for _, rule := range []struct {
				name string
				typ  func() (Type, bool)
			}{
				{"MixType", func() (Type, bool) { return MixType(a, b) }},
				{"CompareType for =", func() (Type, bool) { return CompareType(a, b, false) }},
				{"CompareType for <", func() (Type, bool) { return CompareType(a, b, true) }},
			} {
				typ, ok := rule.typ()
				if !ok {
					t.Errorf("%s%s: %s refuses %s and %s", c.name, wrap.name, rule.name, a, b)
					continue
				}
				if got := wrap.in(typ); got.Kind != KindHugeInt || got.DoubleInDuckDB != c.want {
					t.Errorf("%s%s: %s gives %s with the mark %t, want a HUGEINT with %t", c.name, wrap.name, rule.name, got, got.DoubleInDuckDB, c.want)
				}
			}
		}
	}
	if !marked().Equal(plain) || marked().String() != plain.String() {
		t.Errorf("the mark is part of the type: Equal %t, String %s", marked().Equal(plain), marked())
	}
}

// What a quoted string is beside a HUGEINT with the mark: the DOUBLE that DuckDB
// reads, unless it is a whole number that the HUGEINT holds.
func TestDoubleBeside(t *testing.T) {
	for _, c := range []struct {
		text string
		want string // the DOUBLE, or "" for a string that takes the type of the HUGEINT
	}{
		{"0.5", "0.5"},
		{" 0.5 ", "0.5"},
		{"-0.5", "-0.5"},
		{"1e-1", "0.1"},
		{"18446744073709551616.5", "1.8446744073709552e+19"},
		{"inf", "inf"},
		{"-Infinity", "-inf"},
		{"nan", "nan"},
		{"1e400", "inf"},
		// Past the range of a HUGEINT, the number is only a DOUBLE.
		{"170141183460469231731687303715884105728", "1.7014118346046923e+38"},
		// Whole numbers keep every digit, as a number without quotes does.
		{"1", ""},
		{" 1 ", ""},
		{"1.0", ""},
		{"1e2", ""},
		{"-18446744073709551617", ""},
		{"170141183460469231731687303715884105727", ""},
		// No number: the conversion to HUGEINT says so.
		{"high", ""},
		{"", ""},
		{"true", ""},
		{"0x10", ""},
	} {
		d, ok := DoubleBeside(c.text, marked())
		switch {
		case !ok && c.want == "":
		case !ok:
			t.Errorf("DoubleBeside(%q) is no DOUBLE, want %s", c.text, c.want)
		case d.Kind() != KindDouble || d.Text() != c.want:
			t.Errorf("DoubleBeside(%q) = %s (a DOUBLE: %t), want the DOUBLE %q", c.text, d.Text(), d.Kind() == KindDouble, c.want)
		}
	}
	for _, typ := range []Type{HugeIntType, BigIntType, DoubleType, DecimalOf(2, 1), VarcharType, ListOf(marked())} {
		if d, ok := DoubleBeside("0.5", typ); ok {
			t.Errorf("DoubleBeside('0.5') beside %s = %s, want the string as it is", typ, d.Text())
		}
	}
}

// A text converts to a number of KindNumber as a string inside a JSON does, and
// only where no HUGEINT stands for the other side.
func TestCast_stringToNumber(t *testing.T) {
	number := Type{Kind: KindNumber}
	for _, c := range []struct{ text, same string }{
		{"10", "10"}, {" 10 ", "10"}, {"10.0", "10"}, {"1e1", "10"}, {"+10", "10"}, {"1_0", "10"},
		{"0.5", "0.5"}, {"-0.0", "0"},
		{"18446744073709551617", "18446744073709551617"},
	} {
		got, err := Cast(Varchar(c.text), VarcharType, number, nil)
		if err != nil {
			t.Errorf("%q: %v", c.text, err)
			continue
		}
		want, err := Cast(JSON(c.same), JSONType, number, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.same, err)
		}
		if Compare(got, want) != 0 {
			t.Errorf("%q is the number %s, want %s", c.text, got.Text(), want.Text())
		}
	}
	for _, text := range []string{"one", "", "0x1", "1 0"} {
		if v, err := Cast(Varchar(text), VarcharType, number, nil); err == nil {
			t.Errorf("%q is the number %s, want an error", text, v.Text())
		}
	}
	for _, elem := range []*Type{&HugeIntType, &BooleanType} {
		if err := CheckCast(VarcharType, Type{Kind: KindNumber, Elem: elem}); err == nil {
			t.Errorf("a text converts to the number beside a %s", elem)
		}
	}
}
