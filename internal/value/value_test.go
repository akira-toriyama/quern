package value

import (
	"math"
	"testing"
)

// A row made with make must read as all NULL: the loader relies on it for the
// keys a row does not have.
func TestValue_ZeroIsNull(t *testing.T) {
	row := make([]Value, 2)
	for i, v := range row {
		if !v.IsNull() || v.Kind() != KindNull {
			t.Errorf("row[%d]: IsNull = %v, Kind = %d, want NULL", i, v.IsNull(), v.Kind())
		}
	}
	if !Null.IsNull() {
		t.Errorf("Null.IsNull() = false")
	}
	if got := Null.Text(); got != "NULL" {
		t.Errorf("Null.Text() = %q, want %q", got, "NULL")
	}
}

// The NULL of a null and that of a missing key are one value to a query.
func TestValue_TwoNulls(t *testing.T) {
	if !Null.IsMissing() || JSONNull.IsMissing() || BigInt(0).IsMissing() {
		t.Errorf("IsMissing = %v for no key, %v for null, %v for 0", Null.IsMissing(), JSONNull.IsMissing(), BigInt(0).IsMissing())
	}
	if !JSONNull.IsNull() || JSONNull.Text() != "NULL" || !NotDistinct(Null, JSONNull).Bool() || Order(JSONNull, BigInt(1), false, false) <= 0 {
		t.Errorf("a null of the input is not NULL")
	}
	if string(Null.AppendKey(nil)) != string(JSONNull.AppendKey(nil)) {
		t.Errorf("the two NULLs are two groups")
	}
	if v, err := Cast(JSONNull, NullType, BigIntType, nil); err != nil || !v.IsNull() || v.IsMissing() {
		t.Errorf("Cast of a null = %v, %v, want the same NULL", v, err)
	}
}

func TestValue_Text(t *testing.T) {
	minusFive := uint64(math.MaxUint64 - 4) // -5 as the low word of a 128-bit number
	cases := []struct {
		name string
		v    Value
		want string
	}{
		{name: "true", v: Boolean(true), want: "true"},
		{name: "false", v: Boolean(false), want: "false"},
		{name: "integer", v: Integer(-2147483648), want: "-2147483648"},
		{name: "bigint", v: BigInt(42), want: "42"},
		{name: "bigint -1", v: BigInt(-1), want: "-1"},
		{name: "bigint min", v: BigInt(math.MinInt64), want: "-9223372036854775808"},
		{name: "bigint max", v: BigInt(math.MaxInt64), want: "9223372036854775807"},
		{name: "past 2^53", v: BigInt(9007199254740993), want: "9007199254740993"},
		{name: "hugeint 2^63", v: HugeInt(0, 1<<63), want: "9223372036854775808"},
		{name: "hugeint 2^64-1", v: HugeInt(0, math.MaxUint64), want: "18446744073709551615"},
		{name: "hugeint 2^64", v: HugeInt(1, 0), want: "18446744073709551616"},
		{name: "hugeint -1", v: HugeInt(-1, math.MaxUint64), want: "-1"},
		{name: "hugeint -2^63-1", v: HugeInt(-1, 1<<63-1), want: "-9223372036854775809"},
		{name: "hugeint -2^64", v: HugeInt(-1, 0), want: "-18446744073709551616"},
		{name: "hugeint min", v: HugeInt(math.MinInt64, 0), want: "-170141183460469231731687303715884105728"},
		{name: "hugeint max", v: HugeInt(math.MaxInt64, math.MaxUint64), want: "170141183460469231731687303715884105727"},
		{name: "uhugeint 2^127", v: UHugeInt(1<<63, 0), want: "170141183460469231731687303715884105728"},
		{name: "uhugeint max", v: UHugeInt(math.MaxUint64, math.MaxUint64), want: "340282366920938463463374607431768211455"},
		{name: "bignum", v: BigNum("340282366920938463463374607431768211456"), want: "340282366920938463463374607431768211456"},
		{name: "decimal 1.5", v: Decimal(0, 15, 1), want: "1.5"},
		{name: "decimal keeps its scale", v: Decimal(0, 150, 2), want: "1.50"},
		{name: "decimal below one", v: Decimal(0, 5, 1), want: "0.5"},
		{name: "decimal below one, small", v: Decimal(0, 5, 3), want: "0.005"},
		{name: "decimal negative", v: Decimal(-1, minusFive, 1), want: "-0.5"},
		{name: "decimal scale 0", v: Decimal(0, 42, 0), want: "42"},
		{name: "varchar", v: Varchar("石臼"), want: "石臼"},
		{name: "empty varchar", v: Varchar(""), want: ""},
		{name: "json", v: JSON(`{"a":[1,"x"]}`), want: `{"a":[1,"x"]}`},
		{name: "uuid", v: UUID(0x0123456789abcdef, 0xfedcba9876543210), want: "01234567-89ab-cdef-fedc-ba9876543210"},
		// Past 2262 the nanoseconds since 1970 no longer fit in 64 bits.
		{name: "timestamp in the year 2300", v: Timestamp(10413792000000000), want: "2300-01-01 00:00:00"},
		{name: "list has no text", v: List([]Value{BigInt(1)}), want: ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.v.Text(); got != c.want {
				t.Fatalf("Text() = %q, want %q", got, c.want)
			}
		})
	}
}

// A value read from a string prints as that string, whatever its payload.
func TestValue_WithSource(t *testing.T) {
	const written = "2026-12-16T17:10:00+09:00"
	v := TimestampTZ(1797408600000000).WithSource(written)

	if got := v.Text(); got != written {
		t.Errorf("Text() = %q, want the source %q", got, written)
	}
	if src, ok := v.Source(); !ok || src != written {
		t.Errorf("Source() = %q, %v, want %q, true", src, ok, written)
	}
	if got := v.Int64(); got != 1797408600000000 {
		t.Errorf("Int64() = %d: the source must not replace the payload", got)
	}
	if _, ok := TimestampTZ(0).Source(); ok {
		t.Errorf("a computed value reports a source")
	}
}

// The text of a VARCHAR is its payload, so a source must not overwrite it.
func TestValue_WithSourceLeavesTextPayloads(t *testing.T) {
	for _, v := range []Value{Varchar("a"), JSON("1"), BigNum("7")} {
		got := v.WithSource("other")
		if got.Str() != v.Str() {
			t.Errorf("kind %d: Str() = %q after WithSource, want %q", v.Kind(), got.Str(), v.Str())
		}
		if _, ok := got.Source(); ok {
			t.Errorf("kind %d: Source() reports a source", v.Kind())
		}
	}
}

func TestValue_Payloads(t *testing.T) {
	if hi, lo := BigInt(-2).Int128(); hi != -1 || lo != math.MaxUint64-1 {
		t.Errorf("BigInt(-2).Int128() = %d, %d, want sign-extended -2", hi, lo)
	}
	if got := Date(-1).Int64(); got != -1 {
		t.Errorf("Date(-1).Int64() = %d, want -1", got)
	}
	if hi, lo := UHugeInt(1<<63, 7).Uint128(); hi != 1<<63 || lo != 7 {
		t.Errorf("UHugeInt.Uint128() = %d, %d", hi, lo)
	}
	if got := Double(1.5).Float64(); got != 1.5 {
		t.Errorf("Double(1.5).Float64() = %v", got)
	}
	if got := Decimal(0, 150, 2).Scale(); got != 2 {
		t.Errorf("Scale() = %d, want 2", got)
	}
	entries := Map([]Value{Varchar("k"), BigInt(1)}).Elems()
	if len(entries) != 2 || entries[0].Str() != "k" || entries[1].Int64() != 1 {
		t.Errorf("Map(...).Elems() = %+v, want key then value", entries)
	}
}
