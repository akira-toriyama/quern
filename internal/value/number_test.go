package value

import (
	"errors"
	"math/big"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
)

// The type and the value of a number as a query writes it. The SQL that gave
// want is
//
//	select typeof(<literal>) || '|' || (<literal>)::VARCHAR
func TestNumberLiteral(t *testing.T) {
	cases := []struct{ literal, want string }{
		// An integer has the first type that holds it.
		{"1", "INTEGER|1"},
		{"0", "INTEGER|0"},
		{"01", "INTEGER|1"},
		{"1_000", "INTEGER|1000"},
		{"00000000002147483647", "INTEGER|2147483647"},
		{"2147483647", "INTEGER|2147483647"},
		{"2147483648", "BIGINT|2147483648"},
		{"9007199254740993", "BIGINT|9007199254740993"},
		{"9223372036854775807", "BIGINT|9223372036854775807"},
		{"9223372036854775808", "HUGEINT|9223372036854775808"},
		{"18446744073709551615", "HUGEINT|18446744073709551615"},
		{"18446744073709551616", "HUGEINT|18446744073709551616"},
		{"170141183460469231731687303715884105727", "HUGEINT|170141183460469231731687303715884105727"},
		{"170141183460469231731687303715884105728", "UHUGEINT|170141183460469231731687303715884105728"},
		{"340282366920938463463374607431768211455", "UHUGEINT|340282366920938463463374607431768211455"},
		{"340282366920938463463374607431768211456", "BIGNUM|340282366920938463463374607431768211456"},
		{
			"123456789012345678901234567890123456789012345678901234567890",
			"BIGNUM|123456789012345678901234567890123456789012345678901234567890",
		},
		// The sign is read with the digits, and the type is the one the digits
		// alone would have: -2147483648 fits an INTEGER and is a BIGINT.
		{"-1", "INTEGER|-1"},
		{"-0", "INTEGER|0"},
		{"-2147483647", "INTEGER|-2147483647"},
		{"-2147483648", "BIGINT|-2147483648"},
		{"-2147483649", "BIGINT|-2147483649"},
		{"-9223372036854775808", "BIGINT|-9223372036854775808"},
		{"-9223372036854775809", "HUGEINT|-9223372036854775809"},
		{"-170141183460469231731687303715884105728", "HUGEINT|-170141183460469231731687303715884105728"},
		{"-170141183460469231731687303715884105729", "BIGNUM|-170141183460469231731687303715884105729"},
		{"-340282366920938463463374607431768211455", "BIGNUM|-340282366920938463463374607431768211455"},
		// A point makes a DECIMAL whose width counts every digit written.
		{"1.5", "DECIMAL(2,1)|1.5"},
		{"-1.5", "DECIMAL(2,1)|-1.5"},
		{"0.5", "DECIMAL(2,1)|0.5"},
		{".5", "DECIMAL(1,1)|.5"},
		{"1.", "DECIMAL(1,0)|1"},
		{"100.", "DECIMAL(3,0)|100"},
		{"1.50", "DECIMAL(3,2)|1.50"},
		{"00.5", "DECIMAL(3,1)|0.5"},
		{"000001.5", "DECIMAL(7,1)|1.5"},
		{"0.0", "DECIMAL(2,1)|0.0"},
		{"-0.0", "DECIMAL(2,1)|0.0"},
		{"0.", "DECIMAL(1,0)|0"},
		{".0", "DECIMAL(1,1)|.0"},
		{"1_0.5", "DECIMAL(3,1)|10.5"},
		{"9223372036854775807.5", "DECIMAL(20,1)|9223372036854775807.5"},
		{".12345678901234567890123456789012345678", "DECIMAL(38,38)|.12345678901234567890123456789012345678"},
		{"1234567890123456789012345678901234567.5", "DECIMAL(38,1)|1234567890123456789012345678901234567.5"},
		// Past 38 digits, and with an exponent, it is a DOUBLE.
		{".123456789012345678901234567890123456789", "DOUBLE|0.12345678901234568"},
		{"12345678901234567890123456789012345678.5", "DOUBLE|1.2345678901234568e+37"},
		{"1e3", "DOUBLE|1000.0"},
		{"1E3", "DOUBLE|1000.0"},
		{"-1e3", "DOUBLE|-1000.0"},
		{"1e-3", "DOUBLE|0.001"},
		{"15e-1", "DOUBLE|1.5"},
		{"1.5e3", "DOUBLE|1500.0"},
		{"1e0", "DOUBLE|1.0"},
		{"1e400", "DOUBLE|inf"},
		{"-1e400", "DOUBLE|-inf"},
		{"1e-400", "DOUBLE|0.0"},
	}
	for _, c := range cases {
		reference(t, "", "", "select typeof("+c.literal+") || '|' || ("+c.literal+")::VARCHAR", c.want)
		n := num(t, c.literal)
		if got := n.t.String() + "|" + show(t, n.v, n.t); got != c.want {
			t.Errorf("%s: got %s, want %s", c.literal, got, c.want)
		}
	}
}

func TestNumberLiteral_notANumber(t *testing.T) {
	for _, text := range []string{"", ".", "x", "1e", "e1", "1.2.3", "1x", "0x10", "1 "} {
		if v, typ, ok := NumberLiteral(text); ok {
			t.Errorf("NumberLiteral(%q) = %s of type %s, want no number", text, v.Text(), typ)
		}
	}
}

// An integer keeps every digit: past 2^53, where a DOUBLE starts to skip
// numbers, and past BIGINT. For each number n below and the next one, m,
// DuckDB answers
//
//	select concat_ws('|', (<n>)::VARCHAR, (<m>)::VARCHAR, <n> < <m>, <n> = <m>)     -- n|m|true|false
//
// and quern reads the two literals, which have to print as written, compare
// as different and fall into different groups.
func TestIntegers_keepEveryDigit(t *testing.T) {
	numbers := []string{
		"9007199254740992",                         // 2^53
		"9007199254740993",                         // 2^53 + 1
		"9223372036854775806",                      // 2^63 - 2
		"9223372036854775807",                      // 2^63 - 1, the last BIGINT
		"9223372036854775808",                      // 2^63
		"18446744073709551614",                     // 2^64 - 2
		"18446744073709551615",                     // 2^64 - 1
		"18446744073709551616",                     // 2^64
		"99999999999999999999999999999999999999",   // 38 nines
		"170141183460469231731687303715884105726",  // 2^127 - 2
		"340282366920938463463374607431768211454",  // 2^128 - 2, a UHUGEINT
		"340282366920938463463374607431768211456",  // 2^128, a BIGNUM
		"-9007199254740994",                        // -(2^53 + 2)
		"-9223372036854775809",                     // -(2^63 + 1)
		"-9223372036854775810",                     // -(2^63 + 2)
		"-18446744073709551617",                    // -(2^64 + 1)
		"-170141183460469231731687303715884105728", // -2^127, the first HUGEINT
	}
	for _, text := range numbers {
		n, _ := new(big.Int).SetString(text, 10)
		next := new(big.Int).Add(n, big.NewInt(1)).String()
		reference(t, "", "", "select concat_ws('|', ("+text+")::VARCHAR, ("+next+")::VARCHAR, "+
			text+" < "+next+", "+text+" = "+next+")", text+"|"+next+"|true|false")

		a, b := num(t, text), num(t, next)
		if got := show(t, a.v, a.t); got != text {
			t.Errorf("%s prints as %s", text, got)
		}
		if got := show(t, b.v, b.t); got != next {
			t.Errorf("%s prints as %s", next, got)
		}
		c := compareCase{a: a, op: "<", b: b}
		if got := compare(t, c); got != "true" {
			t.Errorf("%s < %s: got %s", text, next, got)
		}
		c.op = "="
		if got := compare(t, c); got != "false" {
			t.Errorf("%s = %s: got %s", text, next, got)
		}
		_, vals, _ := unify(t, []typed{a, b})
		if string(vals[0].AppendKey(nil)) == string(vals[1].AppendKey(nil)) {
			t.Errorf("%s and %s share a group", text, next)
		}
	}
}

// CheckCast tells a conversion DuckDB does not have from one only quern
// lacks, so that the binder can say which.
func TestCheckCast(t *testing.T) {
	cases := []struct {
		from, to Type
		want     diag.Kind
	}{
		{from: VarcharType, to: BigIntType},
		{from: StringLiteralType, to: DateType},
		{from: NullType, to: ListOf(BigIntType)},
		{from: BigIntType, to: DoubleType},
		{from: ListOf(IntegerType), to: ListOf(DoubleType)},
		{from: JSONType, to: VarcharType},
		{from: JSONType, to: DateType},
		{from: BigIntType, to: JSONType},
		{from: IntegerType, to: DateType, want: diag.TypeMismatch},
		{from: BigIntType, to: ListOf(BigIntType), want: diag.TypeMismatch},
		{from: TimeType, to: TimestampType, want: diag.TypeMismatch},
		{from: ListOf(IntegerType), to: ListOf(DateType), want: diag.TypeMismatch},
		{
			from: StructOf(Field{Name: "a", Type: IntegerType}),
			to:   StructOf(Field{Name: "x", Type: IntegerType}),
			want: diag.TypeMismatch,
		},
		{from: JSONType, to: BigIntType},
		{from: JSONType, to: ListOf(BigIntType), want: diag.UnsupportedSyntax},
		{from: DateType, to: JSONType, want: diag.UnsupportedSyntax},
		{from: VarcharType, to: ListOf(VarcharType), want: diag.UnsupportedSyntax},
		{from: ListOf(VarcharType), to: VarcharType, want: diag.UnsupportedSyntax},
		{from: DoubleType, to: BigIntType},
		{from: DoubleType, to: BigNumType, want: diag.UnsupportedSyntax},
	}
	for _, c := range cases {
		err := CheckCast(c.from, c.to)
		if c.want == "" {
			if err != nil {
				t.Errorf("CheckCast(%s, %s) = %v, want nil", c.from, c.to, err)
			}
			continue
		}
		de, ok := errors.AsType[*diag.Error](err)
		if !ok || de.Kind != c.want {
			t.Errorf("CheckCast(%s, %s) = %v, want a %s error", c.from, c.to, err, c.want)
		}
		// A NULL does not get past a conversion that only quern lacks.
		if _, castErr := Cast(Null, c.from, c.to, nil); castErr == nil && c.want == diag.UnsupportedSyntax {
			t.Errorf("Cast(NULL, %s, %s) passed where CheckCast refuses", c.from, c.to)
		}
	}
}
