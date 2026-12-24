package value

import "testing"

func TestChangeIn(t *testing.T) {
	for _, c := range []struct {
		in      string
		to      Type
		how     Change
		instead string
	}{
		// A fraction that a whole number does not have.
		{"2.5", BigIntType, Rounded, "2.5"},
		{"2.4", IntegerType, Rounded, "2.4"},
		{" +2.5\t", BigIntType, Rounded, "2.5"},
		{"-.5", HugeIntType, Rounded, "-.5"},
		{"25e-1", BigIntType, Rounded, "25e-1"},
		{"25e-1. ", BigIntType, Rounded, "25e-1"},
		{"1_000.25e1", BigIntType, Rounded, "1000.25e1"},
		{"2.00000000000000000001", BigIntType, Rounded, "2.00000000000000000001"},
		{"2.0", BigIntType, Unchanged, ""},
		{" 2 ", BigIntType, Unchanged, ""},
		{"2.", BigIntType, Unchanged, ""},
		{"25e1", BigIntType, Unchanged, ""},
		{"2.5e1", BigIntType, Unchanged, ""},
		{"20e-1", BigIntType, Unchanged, ""},
		{"0.0e-3", BigIntType, Unchanged, ""},
		{"0x1F", BigIntType, Unchanged, ""},
		{"1_000", BigIntType, Unchanged, ""},
		{"x", BigIntType, Unchanged, ""},
		{"", BigIntType, Unchanged, ""},
		// A DOUBLE and a DECIMAL have one.
		{"2.5", DoubleType, Unchanged, ""},
		{"2.55", DecimalOf(3, 1), Unchanged, ""},
		// A year of two digits, read as strptime reads a %y.
		{"26-12-16", DateType, ShortYear, "2026-12-16"},
		{"26-12-16", TimestampType, ShortYear, "2026-12-16"},
		{"26-12-16 10:00", TimestampType, ShortYear, "2026-12-16 10:00"},
		{" 26/1/6T10:00:00Z", TimestampTZType, ShortYear, "2026/1/6T10:00:00Z"},
		{"68-12-16", DateType, ShortYear, "2068-12-16"},
		{"69-12-16", DateType, ShortYear, "1969-12-16"},
		// Any other short year is the one that it says.
		{"226-12-16", DateType, ShortYear, "0226-12-16"},
		{"6-12-16", DateType, ShortYear, "0006-12-16"},
		{"-26-12-16", DateType, ShortYear, "-0026-12-16"},
		{"26-12-16 (BC)", DateType, ShortYear, "0026-12-16 (BC)"},
		{"0026-12-16", DateType, Unchanged, ""},
		{"12026-12-16", DateType, Unchanged, ""},
		{"2026/12/16", DateType, Unchanged, ""},
		{"2026-1-6", TimestampTZType, Unchanged, ""},
		{"infinity", DateType, Unchanged, ""},
		{"-inf", TimestampType, Unchanged, ""},
		{"epoch", DateType, Unchanged, ""},
		{"12-16", DateType, Unchanged, ""},
		{"26-13-16", DateType, Unchanged, ""},
		{"", DateType, Unchanged, ""},
		// What a DATE leaves out.
		{"2026-12-16T23:00:00-10:00", DateType, TimeDropped, "2026-12-16"},
		{" 2026/12/16 23:00", DateType, TimeDropped, "2026/12/16"},
		{"2026-12-16T00:00:00Z", DateType, TimeDropped, "2026-12-16"},
		{"2026-12-16 00:00:00+00", DateType, TimeDropped, "2026-12-16"},
		{"2026-12-16 00:00:00 UTC", DateType, TimeDropped, "2026-12-16"},
		{"2026-12-16 24:00:00", DateType, TimeDropped, "2026-12-16"},
		{"2026-12-16 (BC) 10:00", DateType, TimeDropped, "2026-12-16 (BC)"},
		{"26-12-16T23:00:00Z", DateType, ShortYear, "2026-12-16"},
		{"2026-12-16 00:00:00", DateType, Unchanged, ""},
		{" 2026-12-16 ", DateType, Unchanged, ""},
		// The digits below a microsecond are left to DuckDB.
		{"2026-12-16 00:00:00.0000009", DateType, Unchanged, ""},
		// What a TIMESTAMP leaves out.
		{"2026-12-16T23:00:00-10:00", TimestampType, OffsetDropped, "2026-12-16T23:00:00"},
		{"2026-12-16T00:00:00Z", TimestampType, OffsetDropped, "2026-12-16T00:00:00"},
		{" 2026/12/16 23:00+00 ", TimestampType, OffsetDropped, "2026/12/16 23:00"},
		{"2026-12-16 23:00:00.5 +09:00", TimestampType, OffsetDropped, "2026-12-16 23:00:00.5"},
		{"2026-12-16 23:00:00 Asia/Tokyo", TimestampType, OffsetDropped, "2026-12-16 23:00:00"},
		{"2026-12-16 (BC) 10:00 UTC", TimestampType, OffsetDropped, "2026-12-16 (BC) 10:00"},
		{"2026-12-16T23:00:00", TimestampType, Unchanged, ""},
		{"2026-12-16", TimestampType, Unchanged, ""},
		{"2026-12-16T23:00:00-10:00", TimestampTZType, Unchanged, ""},
		// A short year goes first, and keeps the offset: it has one correction.
		{"26-12-16T23:00:00Z", TimestampType, ShortYear, "2026-12-16T23:00:00Z"},
		{"10:00:00.5", TimeType, Unchanged, ""},
		{"2.5", VarcharType, Unchanged, ""},
	} {
		how, instead := ChangeIn(c.in, c.to)
		if how != c.how || instead != c.instead {
			t.Errorf("ChangeIn(%q, %s) = %d, %q, want %d, %q", c.in, c.to, how, instead, c.how, c.instead)
		}
		if how == Unchanged || how == Rounded {
			continue
		}
		if again, _ := ChangeIn(instead, c.to); again != Unchanged && (c.to.Kind != KindTimestamp || how != ShortYear) {
			t.Errorf("ChangeIn(%q, %s) = %d for what it says to write", instead, c.to, again)
		}
		if _, err := Cast(Varchar(instead), VarcharType, c.to, nil); err != nil {
			t.Errorf("%q, which ChangeIn says to write, is no %s: %v", instead, c.to, err)
		}
	}
}
