package value

import "testing"

// MixType beyond the pairs of TestPairs: the width of a DECIMAL beside an
// integer, literals of every size, and nested types. The SQL that gave want is
//
//	select typeof(coalesce(<a>, <b>))
//
// A value written as '…'::TYPE stands for a column of that type: it is not a
// literal, so DuckDB does not look at the number.
func TestMixType(t *testing.T) {
	n := func(text string) typed { return num(t, text) }
	cases := []struct {
		a, b typed
		want string
	}{
		// An integer beside a DECIMAL needs room for all of its digits: 10 for
		// an INTEGER, 19 for a BIGINT, and all 38 for a HUGEINT.
		{val(t, "DECIMAL(2,1)", "1.5"), n("100"), "DECIMAL(11,1)"},
		{n("100"), val(t, "DECIMAL(2,1)", "1.5"), "DECIMAL(11,1)"},
		{val(t, "DECIMAL(4,2)", "1.5"), n("100"), "DECIMAL(12,2)"},
		{val(t, "DECIMAL(2,1)", "1.5"), n("2147483648"), "DECIMAL(20,1)"},
		{val(t, "DECIMAL(2,1)", "1.5"), n("9223372036854775808"), "DECIMAL(38,1)"},
		{val(t, "DECIMAL(38,37)", "1.5"), n("1"), "DECIMAL(38,37)"},
		{val(t, "DECIMAL(12,1)", "1.5"), n("1"), "DECIMAL(12,1)"},
		{val(t, "INTEGER", "1"), n("1.5"), "DECIMAL(11,1)"},
		{val(t, "BIGINT", "1"), n("2.5"), "DECIMAL(20,1)"},
		{val(t, "BOOLEAN", "true"), n("1.5"), "Binder Error"},
		// Two DECIMALs: the digits before the point of one and after it of the
		// other, cut at 38 from the scale.
		{n("1.5"), n("1.25"), "DECIMAL(3,2)"},
		{n("100.5"), n("1.25"), "DECIMAL(5,2)"},
		{val(t, "DECIMAL(38,1)", "1.5"), val(t, "DECIMAL(38,37)", "1.5"), "DECIMAL(38,1)"},
		{val(t, "DECIMAL(20,10)", "1.5"), val(t, "DECIMAL(30,25)", "1.5"), "DECIMAL(35,25)"},
		// Integers: the wider of the two.
		{val(t, "BIGINT", "1"), n("100"), "BIGINT"},
		{val(t, "BIGINT", "1"), n("9223372036854775808"), "HUGEINT"},
		{val(t, "INTEGER", "1"), n("2147483648"), "BIGINT"},
		{val(t, "HUGEINT", "1"), n("2"), "HUGEINT"},
		{val(t, "UHUGEINT", "1"), n("-2"), "BIGINT"},
		{val(t, "BOOLEAN", "true"), n("2"), "INTEGER"},
		{val(t, "DOUBLE", "1.5"), n("2"), "DOUBLE"},
		{val(t, "DOUBLE", "1.5"), n("2.5"), "DOUBLE"},
		{n("1"), n("1e0"), "DOUBLE"},
		{n("340282366920938463463374607431768211456"), n("1"), "BIGNUM"},
		{n("340282366920938463463374607431768211456"), val(t, "DOUBLE", "1.5"), "DOUBLE"},
		// Strings: a quoted one takes the other side's type, a VARCHAR does not.
		{str("a"), str("b"), "VARCHAR"},
		{val(t, "VARCHAR", "a"), str("b"), "VARCHAR"},
		{n("1"), str("5"), "INTEGER"},
		{val(t, "BIGINT", "1"), str("5"), "BIGINT"},
		{val(t, "BIGINT", "1"), val(t, "VARCHAR", "5"), "Binder Error"},
		{val(t, "DATE", "2026-12-16"), str("2026-12-17"), "DATE"},
		{val(t, "DATE", "2026-12-16"), val(t, "VARCHAR", "2026-12-17"), "Binder Error"},
		{null, str("-"), "VARCHAR"},
		{null, n("0"), "INTEGER"},
		{null, null, `"NULL"`},
		// Dates and times.
		{val(t, "DATE", "2026-12-16"), val(t, "TIMESTAMP", "2026-12-16 17:10:00"), "TIMESTAMP"},
		{val(t, "DATE", "2026-12-16"), val(t, "TIMESTAMPTZ", "2026-12-16 17:10:00Z"), "TIMESTAMP WITH TIME ZONE"},
		{val(t, "TIMESTAMP", "2026-12-16 17:10:00"), val(t, "TIMESTAMPTZ", "2026-12-16 17:10:00Z"), "TIMESTAMP WITH TIME ZONE"},
		{val(t, "DATE", "2026-12-16"), val(t, "TIME", "17:10:00"), "Binder Error"},
		// JSON wins over everything, in quern except over a string (TestJSON_types).
		{val(t, "JSON", `{"a":1}`), n("1"), "JSON"},
		{list(t, n("1")), val(t, "JSON", "[1]"), "JSON"},
		// Nested types join entry by entry and field by field. The fields of
		// two STRUCTs pair up by name, and the result has the fields of both.
		{list(t, n("1")), list(t, n("2.5")), "DECIMAL(11,1)[]"},
		// A quoted string inside a list is a VARCHAR by the time the lists meet.
		{list(t, n("1")), list(t, str("x")), "Binder Error"},
		{list(t, n("1"), str("2")), list(t, n("3")), "INTEGER[]"},
		{list(t, n("1")), n("1"), "Binder Error"},
		{list(t, list(t, n("1"))), list(t, list(t, val(t, "DOUBLE", "1.5"))), "DOUBLE[][]"},
		{list(t, null), list(t, n("1")), "INTEGER[]"},
		{row("a", n("1")), row("a", n("2.5")), "STRUCT(a DECIMAL(11,1))"},
		{row("a", n("1")), row("b", str("x")), "STRUCT(a INTEGER, b VARCHAR)"},
		{row("a", n("1"), "b", n("2")), row("b", n("2"), "a", n("1")), "STRUCT(a INTEGER, b INTEGER)"},
		{row("a", n("1")), row("A", val(t, "DOUBLE", "1.5")), "STRUCT(a DOUBLE)"},
		{row("a", n("1")), row("a", val(t, "VARCHAR", "x")), "Binder Error"},
		{row("a", n("1")), list(t, n("1")), "Binder Error"},
		{mapOf(t, str("k"), n("1")), mapOf(t, str("k"), n("2.5")), "MAP(VARCHAR, DECIMAL(11,1))"},
		{mapOf(t, str("k"), n("1")), row("k", n("1")), "Binder Error"},
	}
	for _, c := range cases {
		sql := "select typeof(coalesce(" + c.a.sql + ", " + c.b.sql + "))"
		reference(t, "", "", sql, c.want)
		got := "Binder Error"
		if typ, ok := MixType(c.a.t, c.b.t); ok {
			if typ.Kind == KindStringLiteral {
				typ = VarcharType
			}
			got = typ.String()
		}
		if got != c.want {
			t.Errorf("%s: got %s, want %s", sql, got, c.want)
		}
	}
}

// A NULL that DuckDB has as a VARCHAR keeps the mark beside a NULL, on either
// side, as the VARCHAR does in DuckDB: the median of coalesce(closed[1], null) is
// a VARCHAR there (testdata/parity/aggregate.json). Beside a quoted string it is
// a VARCHAR.
func TestMixType_KeepsVarcharInDuckDB(t *testing.T) {
	text := NullType
	text.VarcharInDuckDB = true
	for _, c := range []struct {
		a, b Type
		want Type
		mark bool
	}{
		{text, NullType, NullType, true},
		{NullType, text, NullType, true},
		{text, text, NullType, true},
		{NullType, NullType, NullType, false},
		{text, StringLiteralType, VarcharType, false},
	} {
		got, ok := MixType(c.a, c.b)
		if !ok || !got.Equal(c.want) || got.VarcharInDuckDB != c.mark {
			t.Errorf("MixType(%s with the mark %t, %s with the mark %t) = %s with the mark %t, %t; want %s with the mark %t",
				c.a, c.a.VarcharInDuckDB, c.b, c.b.VarcharInDuckDB, got, got.VarcharInDuckDB, ok, c.want, c.mark)
		}
	}
}

// Two NULLs are a "NULL" in DuckDB only where each of them is one: a JSON beside
// a NULL is a JSON there, as coalesce(meta, closed) is for an object without
// keys and a column of nulls (testdata/parity/subquery.json). NullIn gives what a
// NULL holds the mark of the NULL.
func TestMixType_KeepsNullInDuckDB(t *testing.T) {
	null := Type{NullInDuckDB: true}
	for _, c := range []struct {
		a, b Type
		mark bool
	}{
		{null, null, true},
		{null, NullType, false},
		{NullType, null, false},
		{NullType, NullType, false},
	} {
		got, ok := MixType(c.a, c.b)
		if !ok || got.Kind != KindNull || got.NullInDuckDB != c.mark {
			t.Errorf("MixType(a NULL with the mark %t, one with the mark %t) = %s with the mark %t, %t; want a NULL with the mark %t",
				c.a.NullInDuckDB, c.b.NullInDuckDB, got, got.NullInDuckDB, ok, c.mark)
		}
	}
	if got, ok := MixType(null, BigIntType); !ok || !got.Equal(BigIntType) || got.NullInDuckDB {
		t.Errorf("MixType(a NULL with the mark, BIGINT) = %s with the mark %t, %t; want BIGINT without it", got, got.NullInDuckDB, ok)
	}
	for _, c := range []struct {
		of   Type
		mark bool
	}{
		{null, true},
		{NullType, false},
		{ListOf(null), false},
		{BigIntType, false},
	} {
		if got := NullIn(c.of); got.Kind != KindNull || got.NullInDuckDB != c.mark {
			t.Errorf("NullIn(%s with the mark %t) = %s with the mark %t, want a NULL with the mark %t", c.of, c.of.NullInDuckDB, got, got.NullInDuckDB, c.mark)
		}
	}
}
