package value

import (
	"math/big"
	"reflect"
	"strings"
	"testing"
)

// castCase is one row of the cast tables: the string in, cast through the
// types of via, prints want. The SQL that gave want is
//
//	select ('<in>'::<via>)::VARCHAR
//
// run with TimeZone set to zone (UTC when empty). A want of "Conversion
// Error" is the class of DuckDB's error. notYet marks a row where DuckDB
// gives want and quern stops with unsupported-syntax instead.
type castCase struct {
	via, in, want string
	zone          string
	notYet        bool
}

func (c castCase) sql() string {
	return "select (" + quote(c.in) + "::" + c.via + ")::VARCHAR"
}

// castChain does what the SQL of a castCase does: it casts the string through
// each type, and prints the result as a cast to VARCHAR does.
func castChain(t *testing.T, c castCase) string {
	t.Helper()
	z := zoneNamed(t, c.zone)
	v, typ := Varchar(c.in), VarcharType
	for name := range strings.SplitSeq(c.via, "::") {
		to := typeNamed(t, name)
		out, err := Cast(v, typ, to, z)
		if err != nil {
			return errorClass(t, err)
		}
		v, typ = out, to
	}
	if typ.Kind == KindJSON {
		// DuckDB prints the text of the JSON, where Cast gives the text inside
		// (TestCast_fromJSON).
		return v.Str()
	}
	out, err := Cast(v, typ, VarcharType, z)
	if err != nil {
		return errorClass(t, err)
	}
	if out.IsNull() {
		return "NULL"
	}
	return out.Str()
}

func runCastCases(t *testing.T, cases []castCase) {
	t.Helper()
	for _, c := range cases {
		reference(t, c.zone, "", c.sql(), c.want)
		want := c.want
		if c.notYet {
			want = "unsupported"
		}
		if got := castChain(t, c); got != want {
			t.Errorf("%s: got %s, want %s", c.sql(), got, want)
		}
	}
}

const failed = "Conversion Error"

func TestCast_stringToInteger(t *testing.T) {
	runCastCases(t, []castCase{
		// Spaces around the number, a sign, leading zeros.
		{via: "BIGINT", in: "12", want: "12"},
		{via: "BIGINT", in: " 12 ", want: "12"},
		{via: "BIGINT", in: "\t12\n", want: "12"},
		{via: "BIGINT", in: "+5", want: "5"},
		{via: "BIGINT", in: "-5", want: "-5"},
		{via: "BIGINT", in: "00012", want: "12"},
		{via: "BIGINT", in: "-0", want: "0"},
		{via: "BIGINT", in: "+0", want: "0"},
		{via: "BIGINT", in: "", want: failed},
		{via: "BIGINT", in: " ", want: failed},
		{via: "BIGINT", in: "12abc", want: failed},
		{via: "BIGINT", in: "- 1", want: failed},
		{via: "BIGINT", in: "1 2", want: failed},
		{via: "BIGINT", in: "--1", want: failed},
		{via: "BIGINT", in: "true", want: failed},
		{via: "BIGINT", in: "１", want: failed},
		// A fraction rounds half away from zero.
		{via: "BIGINT", in: "1.5", want: "2"},
		{via: "BIGINT", in: "2.5", want: "3"},
		{via: "BIGINT", in: "-1.5", want: "-2"},
		{via: "BIGINT", in: "-0.5", want: "-1"},
		{via: "BIGINT", in: "0.4", want: "0"},
		{via: "BIGINT", in: ".5", want: "1"},
		{via: "BIGINT", in: "5.", want: "5"},
		{via: "BIGINT", in: ".", want: failed},
		{via: "BIGINT", in: ". 5", want: failed},
		// An exponent moves the point before the rounding.
		{via: "BIGINT", in: "1e3", want: "1000"},
		{via: "BIGINT", in: "1E3", want: "1000"},
		{via: "BIGINT", in: "1e+2", want: "100"},
		{via: "BIGINT", in: "1.e2", want: "100"},
		{via: "BIGINT", in: "1e-1", want: "0"},
		{via: "BIGINT", in: "15e-1", want: "2"},
		{via: "BIGINT", in: "1.5e1", want: "15"},
		{via: "BIGINT", in: "1.25e1", want: "13"},
		{via: "BIGINT", in: "0.5e0", want: "1"},
		{via: "BIGINT", in: "1e18", want: "1000000000000000000"},
		{via: "BIGINT", in: "1e19", want: failed},
		{via: "BIGINT", in: "1e2.", want: "100"},
		{via: "BIGINT", in: "1e2. ", want: "100"},
		{via: "BIGINT", in: "1e2.5", want: failed},
		{via: "BIGINT", in: "1e.", want: failed},
		{via: "BIGINT", in: "1e 2", want: failed},
		{via: "BIGINT", in: "1e", want: failed},
		{via: "BIGINT", in: "1e+", want: failed},
		{via: "BIGINT", in: "1e1e1", want: failed},
		{via: "BIGINT", in: "e1", want: failed},
		// The exponent itself has to fit 16 bits, even for a zero.
		{via: "BIGINT", in: "0e5", want: "0"},
		{via: "BIGINT", in: "0e32767", want: "0"},
		{via: "BIGINT", in: "0e99999", want: failed},
		{via: "BIGINT", in: "1e-32768", want: "0"},
		{via: "BIGINT", in: "1e-99999", want: failed},
		{via: "BIGINT", in: "1e32767", want: failed},
		{via: "BIGINT", in: "1e32768", want: failed},
		// One underscore between two digits.
		{via: "BIGINT", in: "1_000", want: "1000"},
		{via: "BIGINT", in: "1_0e1_0", want: "100000000000"},
		{via: "BIGINT", in: "1.5_5", want: "2"},
		{via: "BIGINT", in: "1__0", want: failed},
		{via: "BIGINT", in: "_1", want: failed},
		{via: "BIGINT", in: "1_", want: failed},
		{via: "BIGINT", in: "1._5", want: failed},
		// Hexadecimal and binary, without a sign.
		{via: "BIGINT", in: "0x1F", want: "31"},
		{via: "BIGINT", in: "0X1f", want: "31"},
		{via: "BIGINT", in: "0x1_F", want: "31"},
		{via: "BIGINT", in: "0x7FFFFFFFFFFFFFFF", want: "9223372036854775807"},
		{via: "BIGINT", in: "0xFFFFFFFFFFFFFFFF", want: failed},
		{via: "BIGINT", in: "-0x1F", want: failed},
		{via: "BIGINT", in: "0x", want: failed},
		{via: "BIGINT", in: "0b11", want: "3"},
		{via: "BIGINT", in: "0b", want: failed},
		{via: "BIGINT", in: "0b2", want: failed},
		// The range of each type. The digits before the point have to fit on
		// their own, whatever the exponent does to them afterwards.
		{via: "BIGINT", in: "9223372036854775807", want: "9223372036854775807"},
		{via: "BIGINT", in: "9223372036854775808", want: failed},
		{via: "BIGINT", in: "-9223372036854775808", want: "-9223372036854775808"},
		{via: "BIGINT", in: "-9223372036854775809", want: failed},
		{via: "BIGINT", in: "9223372036854775807.4", want: "9223372036854775807"},
		{via: "BIGINT", in: "9223372036854775807.5", want: failed},
		{via: "BIGINT", in: "92233720368547758070e-1", want: failed},
		{via: "INTEGER", in: "21474836470e-1", want: "2147483647"},
		{via: "INTEGER", in: "92233720368547758070e-15", want: failed},
		{via: "INTEGER", in: "2147483647", want: "2147483647"},
		{via: "INTEGER", in: "2147483648", want: failed},
		{via: "INTEGER", in: "2147483647.5", want: failed},
		{via: "INTEGER", in: "-2147483648", want: "-2147483648"},
		{via: "INTEGER", in: "-2147483648.4", want: "-2147483648"},
		{via: "INTEGER", in: "-2147483648.5", want: failed},
		{via: "INTEGER", in: "-0.4", want: "0"},
		{via: "HUGEINT", in: "170141183460469231731687303715884105727", want: "170141183460469231731687303715884105727"},
		{via: "HUGEINT", in: "170141183460469231731687303715884105728", want: failed},
		{via: "HUGEINT", in: "-170141183460469231731687303715884105728", want: "-170141183460469231731687303715884105728"},
		{via: "HUGEINT", in: "-170141183460469231731687303715884105729", want: failed},
		{via: "HUGEINT", in: "1e30", want: "1000000000000000000000000000000"},
		// Digits after the point that do not fit are dropped, except in 128 bits.
		{via: "BIGINT", in: "1." + strings.Repeat("4", 40), want: "1"},
		{via: "HUGEINT", in: "1." + strings.Repeat("4", 38), want: "1"},
		{via: "HUGEINT", in: "1." + strings.Repeat("4", 40), want: failed},
		{via: "HUGEINT", in: "1." + strings.Repeat("4", 40) + "e-1", want: "0"},
		{via: "UHUGEINT", in: "1." + strings.Repeat("4", 40), want: failed},
		{via: "UHUGEINT", in: "340282366920938463463374607431768211455", want: "340282366920938463463374607431768211455"},
		{via: "UHUGEINT", in: "340282366920938463463374607431768211456", want: failed},
		{via: "UHUGEINT", in: "0.5", want: "1"},
		// An unsigned type takes a minus sign only before zeros.
		{via: "UHUGEINT", in: "-1", want: failed},
		{via: "UHUGEINT", in: "-0", want: "0"},
		{via: "UHUGEINT", in: " -0", want: "0"},
		{via: "UHUGEINT", in: "-00", want: "0"},
		{via: "UHUGEINT", in: "-0 ", want: failed},
		{via: "UHUGEINT", in: "-0.0", want: failed},
		{via: "UHUGEINT", in: "-0.4", want: failed},
		{via: "UHUGEINT", in: "-0e5", want: failed},
		{via: "UHUGEINT", in: "-0_0", want: failed},
		// A BIGNUM takes a sign, digits and a fraction, and nothing else.
		{via: "BIGNUM", in: "-5", want: "-5"},
		{via: "BIGNUM", in: "+7", want: "7"},
		{via: "BIGNUM", in: "007", want: "7"},
		{via: "BIGNUM", in: "-0", want: "0"},
		{via: "BIGNUM", in: "1.5", want: "2"},
		{via: "BIGNUM", in: "1.49", want: "1"},
		{via: "BIGNUM", in: "-1.5", want: "-2"},
		{via: "BIGNUM", in: "-0.5", want: "-1"},
		{via: "BIGNUM", in: ".5", want: "1"},
		{via: "BIGNUM", in: "5.", want: "5"},
		{
			via: "BIGNUM", in: "12345678901234567890123456789012345678901234567890.5",
			want: "12345678901234567890123456789012345678901234567891",
		},
		{via: "BIGNUM", in: ".", want: failed},
		{via: "BIGNUM", in: "-", want: failed},
		{via: "BIGNUM", in: "", want: failed},
		{via: "BIGNUM", in: " 7", want: failed},
		{via: "BIGNUM", in: "7 ", want: failed},
		{via: "BIGNUM", in: "1e3", want: failed},
		{via: "BIGNUM", in: "0x10", want: failed},
		{via: "BIGNUM", in: "1_0", want: failed},
	})
}

func TestCast_stringToDouble(t *testing.T) {
	runCastCases(t, []castCase{
		{via: "DOUBLE", in: " 1.5 ", want: "1.5"},
		{via: "DOUBLE", in: "+1.5", want: "1.5"},
		{via: "DOUBLE", in: "+-1", want: "-1.0"},
		{via: "DOUBLE", in: "-+1", want: failed},
		{via: "DOUBLE", in: "+ 1", want: failed},
		{via: "DOUBLE", in: "- 1.5", want: failed},
		{via: "DOUBLE", in: ".5", want: "0.5"},
		{via: "DOUBLE", in: "-.5", want: "-0.5"},
		{via: "DOUBLE", in: "5.", want: "5.0"},
		{via: "DOUBLE", in: "00.1", want: "0.1"},
		{via: "DOUBLE", in: "-0", want: "-0.0"},
		{via: "DOUBLE", in: ".", want: failed},
		{via: "DOUBLE", in: "-", want: failed},
		{via: "DOUBLE", in: "+", want: failed},
		{via: "DOUBLE", in: "", want: failed},
		{via: "DOUBLE", in: "0x10", want: failed},
		{via: "DOUBLE", in: "1,5", want: failed},
		{via: "DOUBLE", in: "1.5f", want: failed},
		{via: "DOUBLE", in: "1d", want: failed},
		// The exponent.
		{via: "DOUBLE", in: "1e5 ", want: "100000.0"},
		{via: "DOUBLE", in: "1E5", want: "100000.0"},
		{via: "DOUBLE", in: "1e+5", want: "100000.0"},
		{via: "DOUBLE", in: "1.e5", want: "100000.0"},
		{via: "DOUBLE", in: ".e5", want: failed},
		{via: "DOUBLE", in: "1e5.0", want: failed},
		{via: "DOUBLE", in: "1e", want: failed},
		{via: "DOUBLE", in: "e1", want: failed},
		// One underscore between two digits, in the exponent too.
		{via: "DOUBLE", in: "1_0", want: "10.0"},
		{via: "DOUBLE", in: "1_0.5", want: "10.5"},
		{via: "DOUBLE", in: "1.5_5", want: "1.55"},
		{via: "DOUBLE", in: "1_0e1", want: "100.0"},
		{via: "DOUBLE", in: "1e1_0", want: "10000000000.0"},
		{via: "DOUBLE", in: "1e+1_0", want: "10000000000.0"},
		{via: "DOUBLE", in: "1__0", want: failed},
		{via: "DOUBLE", in: "1_", want: failed},
		{via: "DOUBLE", in: "1e1__0", want: failed},
		{via: "DOUBLE", in: "1e_1", want: failed},
		{via: "DOUBLE", in: "1e1_", want: failed},
		// The names of what is not a number, in any case.
		{via: "DOUBLE", in: "nan", want: "nan"},
		{via: "DOUBLE", in: "NaN", want: "nan"},
		{via: "DOUBLE", in: " nan ", want: "nan"},
		{via: "DOUBLE", in: "+nan", want: "nan"},
		{via: "DOUBLE", in: "-nan", want: "-nan"},
		{via: "DOUBLE", in: "-NAN", want: "-nan"},
		{via: "DOUBLE", in: "inf", want: "inf"},
		{via: "DOUBLE", in: "INF", want: "inf"},
		{via: "DOUBLE", in: "+inf", want: "inf"},
		{via: "DOUBLE", in: "-inf", want: "-inf"},
		{via: "DOUBLE", in: "Infinity", want: "inf"},
		{via: "DOUBLE", in: "-infinity", want: "-inf"},
		{via: "DOUBLE", in: "infini", want: failed},
		{via: "DOUBLE", in: "nanx", want: failed},
		{via: "DOUBLE", in: "infx", want: failed},
		{via: "DOUBLE", in: "- nan", want: failed},
		// Past the range is an infinity, and too small is zero or the smallest.
		{via: "DOUBLE", in: "1e400", want: "inf"},
		{via: "DOUBLE", in: "-1e400", want: "-inf"},
		{via: "DOUBLE", in: "1.7976931348623159e308", want: "inf"},
		{via: "DOUBLE", in: "1e-400", want: "0.0"},
		{via: "DOUBLE", in: "2.5e-324", want: "5e-324"},
	})
}

// The digits of a DOUBLE: the shortest that read back as the same number, with
// a point from 1e-4 up to 1e16 and an exponent outside.
func TestCast_doubleToString(t *testing.T) {
	runCastCases(t, []castCase{
		{via: "DOUBLE", in: "1", want: "1.0"},
		{via: "DOUBLE", in: "0", want: "0.0"},
		{via: "DOUBLE", in: "0.1", want: "0.1"},
		{via: "DOUBLE", in: "-2.5", want: "-2.5"},
		{via: "DOUBLE", in: "123456.789", want: "123456.789"},
		{via: "DOUBLE", in: "1e15", want: "1000000000000000.0"},
		{via: "DOUBLE", in: "2.5e15", want: "2500000000000000.0"},
		{via: "DOUBLE", in: "1234567890123456.8", want: "1234567890123456.8"},
		{via: "DOUBLE", in: "9999999999999998", want: "9999999999999998.0"},
		{via: "DOUBLE", in: "1e16", want: "1e+16"},
		{via: "DOUBLE", in: "12345678901234568", want: "1.2345678901234568e+16"},
		{via: "DOUBLE", in: "123456789012345678901", want: "1.2345678901234568e+20"},
		{via: "DOUBLE", in: "1e20", want: "1e+20"},
		{via: "DOUBLE", in: "1e100", want: "1e+100"},
		{via: "DOUBLE", in: "1e300", want: "1e+300"},
		{via: "DOUBLE", in: "-1e300", want: "-1e+300"},
		{via: "DOUBLE", in: "1.7976931348623157e308", want: "1.7976931348623157e+308"},
		{via: "DOUBLE", in: "0.0001", want: "0.0001"},
		{via: "DOUBLE", in: "0.00012345", want: "0.00012345"},
		{via: "DOUBLE", in: "0.00001", want: "1e-05"},
		{via: "DOUBLE", in: "1.5e-7", want: "1.5e-07"},
		{via: "DOUBLE", in: "1e-10", want: "1e-10"},
		{via: "DOUBLE", in: "1e-100", want: "1e-100"},
		{via: "DOUBLE", in: "5e-324", want: "5e-324"},
		// Past 2^53 a DOUBLE does not hold every integer.
		{via: "DOUBLE", in: "9007199254740993", want: "9007199254740992.0"},
	})
}

func TestCast_stringToDecimal(t *testing.T) {
	runCastCases(t, []castCase{
		// Digits past the scale round half away from zero.
		{via: "DECIMAL(2,1)", in: "1.5", want: "1.5"},
		{via: "DECIMAL(2,1)", in: " 1.5 ", want: "1.5"},
		{via: "DECIMAL(2,1)", in: "+1.5", want: "1.5"},
		{via: "DECIMAL(2,1)", in: "1.25", want: "1.3"},
		{via: "DECIMAL(2,1)", in: "1.35", want: "1.4"},
		{via: "DECIMAL(2,1)", in: "1.249", want: "1.2"},
		{via: "DECIMAL(2,1)", in: "0.05", want: "0.1"},
		{via: "DECIMAL(2,1)", in: "-0.05", want: "-0.1"},
		{via: "DECIMAL(2,1)", in: "0.04", want: "0.0"},
		{via: "DECIMAL(2,1)", in: "-0.04", want: "0.0"},
		{via: "DECIMAL(2,1)", in: ".5", want: "0.5"},
		{via: "DECIMAL(2,1)", in: "5.", want: "5.0"},
		{via: "DECIMAL(2,1)", in: "5", want: "5.0"},
		// The width is a limit after the rounding.
		{via: "DECIMAL(2,1)", in: "9.94", want: "9.9"},
		{via: "DECIMAL(2,1)", in: "9.95", want: failed},
		{via: "DECIMAL(2,1)", in: "-9.95", want: failed},
		{via: "DECIMAL(2,1)", in: "10", want: failed},
		{via: "DECIMAL(2,1)", in: "99", want: failed},
		{via: "DECIMAL(2,1)", in: "", want: failed},
		{via: "DECIMAL(2,1)", in: ".", want: failed},
		{via: "DECIMAL(2,1)", in: "x", want: failed},
		{via: "DECIMAL(2,1)", in: "0x1", want: failed},
		{via: "DECIMAL(2,1)", in: "true", want: failed},
		// One underscore between two digits.
		{via: "DECIMAL(5,2)", in: "1_0", want: "10.00"},
		{via: "DECIMAL(5,2)", in: " -1_0.0_0_5 ", want: "-10.01"},
		{via: "DECIMAL(5,2)", in: "1__0", want: failed},
		{via: "DECIMAL(5,2)", in: "1_", want: failed},
		{via: "DECIMAL(5,2)", in: "_1", want: failed},
		{via: "DECIMAL(5,2)", in: "1._5", want: failed},
		{via: "DECIMAL(20,1)", in: "9223372036854775807", want: "9223372036854775807.0"},
		{via: "DECIMAL(20,1)", in: "1234567890123456789.25", want: "1234567890123456789.3"},
		{via: "DECIMAL(20,1)", in: "12345678901234567890", want: failed},
		{
			via: "DECIMAL(38,0)", in: "99999999999999999999999999999999999999",
			want: "99999999999999999999999999999999999999",
		},
		{via: "DECIMAL(38,0)", in: "99999999999999999999999999999999999999.5", want: failed},
		// A DECIMAL with no digit before the point prints none.
		{via: "DECIMAL(1,1)", in: "0.5", want: ".5"},
		{via: "DECIMAL(1,1)", in: "-0.5", want: "-.5"},
		{via: "DECIMAL(3,3)", in: "0.05", want: ".050"},
		{via: "DECIMAL(3,3)", in: "-0.05", want: "-.050"},
		{via: "DECIMAL(1,1)", in: "1", want: failed},
		{via: "DECIMAL(3,0)", in: "100", want: "100"},
		{via: "DECIMAL(3,2)", in: "1.5", want: "1.50"},
		// An exponent moves the point. The digits before the point have to fit
		// before it does: 15e-1 is refused where 1.5e0 is taken.
		{via: "DECIMAL(2,1)", in: "1e0", want: "1.0"},
		{via: "DECIMAL(2,1)", in: "1.5e0", want: "1.5"},
		{via: "DECIMAL(2,1)", in: "15e-1", want: failed},
		{via: "DECIMAL(3,1)", in: "15e-1", want: "1.5"},
		{via: "DECIMAL(3,1)", in: "-1E1", want: "-10.0"},
		{via: "DECIMAL(5,1)", in: " 1e+2 ", want: "100.0"},
		{via: "DECIMAL(5,1)", in: "1e2.", want: "100.0"},
		{via: "DECIMAL(5,1)", in: "5.e1", want: "50.0"},
		{via: "DECIMAL(5,1)", in: ".5e1", want: "5.0"},
		{via: "DECIMAL(12,0)", in: "1e1_0", want: "10000000000"},
		{via: "DECIMAL(5,1)", in: ".e1", want: failed},
		{via: "DECIMAL(5,1)", in: "e1", want: failed},
		{via: "DECIMAL(5,1)", in: "1e", want: failed},
		{via: "DECIMAL(5,1)", in: "1.5e1_", want: failed},
		{via: "DECIMAL(5,1)", in: "1e2 x", want: failed},
		{via: "DECIMAL(20,1)", in: "1e18", want: "1000000000000000000.0"},
		{via: "DECIMAL(5,0)", in: "1e4", want: "10000"},
		{via: "DECIMAL(5,0)", in: "1e5", want: failed},
		{via: "DECIMAL(5,0)", in: "1e40000", want: failed},
		{via: "DECIMAL(2,1)", in: "0e5", want: "0.0"},
		{via: "DECIMAL(2,1)", in: "0.001e3", want: "1.0"},
		{via: "DECIMAL(2,1)", in: "0.0001e3", want: "0.1"},
		{via: "DECIMAL(1,1)", in: "0.05e0", want: ".1"},
		{via: "DECIMAL(1,1)", in: "0.04999e1", want: ".5"},
		{via: "DECIMAL(1,1)", in: "1e-1", want: failed},
		{via: "DECIMAL(1,1)", in: "0.99e0", want: failed},
		// The rounding is on the digits that DuckDB kept, half away from zero.
		{via: "DECIMAL(4,1)", in: "1.25e0", want: "1.3"},
		{via: "DECIMAL(4,1)", in: "1.25e1", want: "12.5"},
		{via: "DECIMAL(4,1)", in: "1.255e1", want: "12.6"},
		{via: "DECIMAL(4,1)", in: "123.45e0", want: "123.5"},
		{via: "DECIMAL(4,1)", in: "1.5e-1", want: "0.2"},
		{via: "DECIMAL(4,1)", in: "1e-5", want: "0.0"},
		{via: "DECIMAL(4,1)", in: "9e-32768", want: "0.0"},
		{via: "DECIMAL(3,0)", in: "-15e-1", want: "-2"},
		{via: "DECIMAL(3,0)", in: "4.5e-1", want: "0"},
		{via: "DECIMAL(3,0)", in: "99.5e-1", want: "10"},
		{via: "DECIMAL(2,1)", in: "9.95e0", want: failed},
		{via: "DECIMAL(3,1)", in: "9.95e1", want: "99.5"},
		{via: "DECIMAL(3,0)", in: "9.99e2", want: "999"},
		{via: "DECIMAL(3,0)", in: "9.996e2", want: failed},
		{via: "DECIMAL(5,1)", in: "1.55555e2", want: "155.6"},
		// Past the digits that DuckDB's integer for the width holds, none counts.
		{via: "DECIMAL(38,36)", in: "1.2345678901234567890123456789012345678999e1", want: "12.345678901234567890123456789012345678"},
	})
}

func TestCast_stringToBoolean(t *testing.T) {
	runCastCases(t, []castCase{
		{via: "BOOLEAN", in: "true", want: "true"},
		{via: "BOOLEAN", in: "t", want: "true"},
		{via: "BOOLEAN", in: "1", want: "true"},
		{via: "BOOLEAN", in: "yes", want: "true"},
		{via: "BOOLEAN", in: "y", want: "true"},
		{via: "BOOLEAN", in: "TRUE", want: "true"},
		{via: "BOOLEAN", in: "True", want: "true"},
		{via: "BOOLEAN", in: "T", want: "true"},
		{via: "BOOLEAN", in: "Yes", want: "true"},
		{via: "BOOLEAN", in: "false", want: "false"},
		{via: "BOOLEAN", in: "f", want: "false"},
		{via: "BOOLEAN", in: "0", want: "false"},
		{via: "BOOLEAN", in: "no", want: "false"},
		{via: "BOOLEAN", in: "n", want: "false"},
		{via: "BOOLEAN", in: "FALSE", want: "false"},
		// Nothing around the word, and no other word.
		{via: "BOOLEAN", in: " true ", want: failed},
		{via: "BOOLEAN", in: " 1", want: failed},
		{via: "BOOLEAN", in: "on", want: failed},
		{via: "BOOLEAN", in: "off", want: failed},
		{via: "BOOLEAN", in: "2", want: failed},
		{via: "BOOLEAN", in: "01", want: failed},
		{via: "BOOLEAN", in: "1.0", want: failed},
		{via: "BOOLEAN", in: "-1", want: failed},
		{via: "BOOLEAN", in: "tr", want: failed},
		{via: "BOOLEAN", in: "", want: failed},
	})
}

func TestCast_stringToUUID(t *testing.T) {
	const id = "550e8400-e29b-41d4-a716-446655440000"
	runCastCases(t, []castCase{
		{via: "UUID", in: id, want: id},
		{via: "UUID", in: "550E8400-E29B-41D4-A716-446655440000", want: id},
		{via: "UUID", in: "550e8400e29b41d4a716446655440000", want: id},
		{via: "UUID", in: "{" + id + "}", want: id},
		// A hyphen may stand anywhere.
		{via: "UUID", in: "-550e-8400e29b41d4a71644665544--0000-", want: id},
		{via: "UUID", in: "ffffffff-ffff-ffff-ffff-ffffffffffff", want: "ffffffff-ffff-ffff-ffff-ffffffffffff"},
		{via: "UUID", in: "00000000-0000-0000-0000-000000000000", want: "00000000-0000-0000-0000-000000000000"},
		{via: "UUID", in: "{" + id, want: failed},
		{via: "UUID", in: id + "}", want: failed},
		{via: "UUID", in: " " + id, want: failed},
		{via: "UUID", in: id + " ", want: failed},
		{via: "UUID", in: "550e8400-e29b-41d4-a716-44665544000", want: failed},
		{via: "UUID", in: "550e8400-e29b-41d4-a716-4466554400000", want: failed},
		{via: "UUID", in: "g50e8400-e29b-41d4-a716-446655440000", want: failed},
		{via: "UUID", in: "", want: failed},
		{via: "UUID", in: "{}", want: failed},
	})
}

func TestCast_stringToJSON(t *testing.T) {
	runCastCases(t, []castCase{
		// The text stays as it is written.
		{via: "JSON", in: `{"a":1}`, want: `{"a":1}`},
		{via: "JSON", in: ` {"a": 1} `, want: ` {"a": 1} `},
		{via: "JSON", in: `{"a":1,"a":2}`, want: `{"a":1,"a":2}`},
		{via: "JSON", in: "1", want: "1"},
		{via: "JSON", in: "-0", want: "-0"},
		{via: "JSON", in: "1E5", want: "1E5"},
		{via: "JSON", in: "1e999", want: "1e999"},
		{via: "JSON", in: "123456789012345678901234567890", want: "123456789012345678901234567890"},
		{via: "JSON", in: "true", want: "true"},
		{via: "JSON", in: "null", want: "null"},
		{via: "JSON", in: `"\u00e9"`, want: `"\u00e9"`},
		{via: "JSON", in: `"nan"`, want: `"nan"`},
		{via: "JSON", in: "", want: failed},
		{via: "JSON", in: " ", want: failed},
		{via: "JSON", in: "x", want: failed},
		{via: "JSON", in: "01", want: failed},
		{via: "JSON", in: "1.", want: failed},
		{via: "JSON", in: ".5", want: failed},
		{via: "JSON", in: "+1", want: failed},
		{via: "JSON", in: "-", want: failed},
		{via: "JSON", in: "TRUE", want: failed},
		{via: "JSON", in: "NULL", want: failed},
		{via: "JSON", in: "nul", want: failed},
		{via: "JSON", in: "'a'", want: failed},
		{via: "JSON", in: "{a:1}", want: failed},
		{via: "JSON", in: "[1", want: failed},
		{via: "JSON", in: "1 2", want: failed},
		{via: "JSON", in: `"a" x`, want: failed},
		{via: "JSON", in: "/* c */ 1", want: failed},
		{via: "JSON", in: `"\x41"`, want: failed},
		{via: "JSON", in: `"\ud800"`, want: failed},
		{via: "JSON", in: "\"a\nb\"", want: failed},
		// Past RFC 8259: nan and inf in any case as numbers.
		{via: "JSON", in: "NaN", want: "NaN"},
		{via: "JSON", in: "nan", want: "nan"},
		{via: "JSON", in: "-nan", want: "-nan"},
		{via: "JSON", in: "inf", want: "inf"},
		{via: "JSON", in: "iNf", want: "iNf"},
		{via: "JSON", in: "-Inf", want: "-Inf"},
		{via: "JSON", in: "Infinity", want: "Infinity"},
		{via: "JSON", in: "-Infinity", want: "-Infinity"},
		{via: "JSON", in: "[nan]", want: "[nan]"},
		{via: "JSON", in: `{"a":inf}`, want: `{"a":inf}`},
		{via: "JSON", in: "[ -inf]", want: "[ -inf]"},
		{via: "JSON", in: "1e-inf", want: failed},
		{via: "JSON", in: "[1e-nan]", want: failed},
		{via: "JSON", in: "+inf", want: failed},
		{via: "JSON", in: "--inf", want: failed},
		{via: "JSON", in: "- inf", want: failed},
		{via: "JSON", in: "infini", want: failed},
		{via: "JSON", in: "infinityy", want: failed},
		{via: "JSON", in: "infnan", want: failed},
		{via: "JSON", in: "nanx", want: failed},
		{via: "JSON", in: "nan(1)", want: failed},
		{via: "JSON", in: "1nan", want: failed},
		{via: "JSON", in: "infe5", want: failed},
		{via: "JSON", in: "inf.5", want: failed},
		// Past RFC 8259: a comma after the last entry.
		{via: "JSON", in: "[1,]", want: "[1,]"},
		{via: "JSON", in: "[1 ,\r\n\t]", want: "[1 ,\r\n\t]"},
		{via: "JSON", in: "[[1,],]", want: "[[1,],]"},
		{via: "JSON", in: "[inf,nan,]", want: "[inf,nan,]"},
		{via: "JSON", in: `{"a":1,}`, want: `{"a":1,}`},
		{via: "JSON", in: `["a,]",]`, want: `["a,]",]`},
		{via: "JSON", in: "[,]", want: failed},
		{via: "JSON", in: "{,}", want: failed},
		{via: "JSON", in: "[1,,]", want: failed},
		{via: "JSON", in: "1,", want: failed},
		{via: "JSON", in: `{"a":,}`, want: failed},
		{via: "JSON", in: `{"a",}`, want: failed},
	})
}

func TestCast_stringToDate(t *testing.T) {
	runCastCases(t, []castCase{
		{via: "DATE", in: "2026-12-16", want: "2026-12-16"},
		{via: "DATE", in: " 2026-12-16 ", want: "2026-12-16"},
		{via: "DATE", in: "2026-9-1", want: "2026-09-01"},
		{via: "DATE", in: "2026/12/16", want: "2026-12-16"},
		{via: "DATE", in: "2026 12 16", want: "2026-12-16"},
		{via: "DATE", in: `2026\12\16`, want: "2026-12-16"},
		{via: "DATE", in: "2026-12/16", want: failed},
		// Two digits are the year 26, where the JSON reader would not read a
		// date at all.
		{via: "DATE", in: "26-12-16", want: "0026-12-16"},
		{via: "DATE", in: "20261216", want: failed},
		{via: "DATE", in: "12-16-2026", want: failed},
		{via: "DATE", in: "2026-13-01", want: failed},
		{via: "DATE", in: "2026-02-29", want: failed},
		{via: "DATE", in: "2028-02-29", want: "2028-02-29"},
		{via: "DATE", in: "2026-02-30", want: failed},
		{via: "DATE", in: "2026-12-161", want: failed},
		{via: "DATE", in: "2026-12-16abc", want: failed},
		{via: "DATE", in: "2026-12-16 abc", want: failed},
		{via: "DATE", in: "+2026-12-16", want: failed},
		{via: "DATE", in: "", want: failed},
		// A time after the date is dropped; an offset alone is not a time.
		{via: "DATE", in: "2026-12-16 17:10:00", want: "2026-12-16"},
		{via: "DATE", in: "2026-12-16T17:10:00", want: "2026-12-16"},
		{via: "DATE", in: "2026-12-16T17:10:00+09:00", want: "2026-12-16"},
		{via: "DATE", in: "2026-12-16T23:30:00-09:00", want: "2026-12-16"},
		{via: "DATE", in: "2026-12-16 24:00:00", want: "2026-12-16"},
		{via: "DATE", in: "2026-12-16 24:00:01", want: failed},
		{via: "DATE", in: "300000-01-01 17:10:00", want: "300000-01-01"},
		{via: "DATE", in: "0044-03-15 (BC) 17:10:00", want: "0044-03-15 (BC)"},
		{via: "DATE", in: "0044-03-15 (BC) (BC)", want: failed},
		{via: "DATE", in: "2026-12-16T", want: failed},
		{via: "DATE", in: "2026-12-16Z", want: failed},
		{via: "DATE", in: "2026-12-16+09", want: failed},
		// Years before 1 and past 9999.
		{via: "DATE", in: "0044-03-15 (BC)", want: "0044-03-15 (BC)"},
		{via: "DATE", in: "0044-03-15 (bc)", want: "0044-03-15 (BC)"},
		{via: "DATE", in: "-0043-03-15", want: "0044-03-15 (BC)"},
		{via: "DATE", in: "0000-01-01", want: "0001-01-01 (BC)"},
		{via: "DATE", in: "0-1-1", want: "0001-01-01 (BC)"},
		{via: "DATE", in: "2026-12-16(BC)", want: failed},
		{via: "DATE", in: "12345-06-07", want: "12345-06-07"},
		{via: "DATE", in: "5881580-07-10", want: "5881580-07-10"},
		{via: "DATE", in: "5881580-07-11", want: failed},
		{via: "DATE", in: "-5877641-06-25", want: "5877642-06-25 (BC)"},
		{via: "DATE", in: "-5877641-06-24", want: failed},
		{via: "DATE", in: "100000000-1-1", want: failed},
		// The named dates.
		{via: "DATE", in: "epoch", want: "1970-01-01"},
		{via: "DATE", in: "Epoch ", want: "1970-01-01"},
		{via: "DATE", in: "infinity", want: "infinity"},
		{via: "DATE", in: "inf", want: "infinity"},
		{via: "DATE", in: "-infinity", want: "-infinity"},
		{via: "DATE", in: "-inf", want: "-infinity"},
		{via: "DATE", in: "infini", want: failed},
		{via: "DATE", in: "infinityx", want: failed},
		{via: "DATE", in: "epochx", want: failed},
	})
}

func TestCast_stringToTime(t *testing.T) {
	runCastCases(t, []castCase{
		{via: "TIME", in: "17:10:00", want: "17:10:00"},
		{via: "TIME", in: "17:10", want: "17:10:00"},
		{via: "TIME", in: "7:5", want: "07:05:00"},
		{via: "TIME", in: "1:2:3", want: "01:02:03"},
		{via: "TIME", in: "017:10", want: "17:10:00"},
		{via: "TIME", in: "17:", want: "17:00:00"},
		{via: "TIME", in: "17:10:", want: "17:10:00"},
		{via: "TIME", in: "17:10:00.", want: "17:10:00"},
		{via: "TIME", in: " 17:10:00 ", want: "17:10:00"},
		{via: "TIME", in: "17", want: failed},
		{via: "TIME", in: "17.5", want: failed},
		{via: "TIME", in: "-1:00", want: failed},
		{via: "TIME", in: "17:10:00 x", want: failed},
		{via: "TIME", in: "5:10 PM", want: failed},
		{via: "TIME", in: "", want: failed},
		// Microseconds; further digits are cut, not rounded.
		{via: "TIME", in: "17:10:00.5", want: "17:10:00.5"},
		{via: "TIME", in: "17:10:00.123456", want: "17:10:00.123456"},
		{via: "TIME", in: "17:10:00.1234567", want: "17:10:00.123456"},
		{via: "TIME", in: "17:10:00.1234569", want: "17:10:00.123456"},
		{via: "TIME", in: "17:10:00.000100", want: "17:10:00.0001"},
		// The range ends at 24:00:00 exactly.
		{via: "TIME", in: "23:59:59.999999", want: "23:59:59.999999"},
		{via: "TIME", in: "24:00:00", want: "24:00:00"},
		{via: "TIME", in: "24:00:01", want: failed},
		{via: "TIME", in: "25:00", want: failed},
		{via: "TIME", in: "3000000000:00:00", want: failed},
		{via: "TIME", in: "5124095577:00:00", want: failed},
		{via: "TIME", in: "99:00:00", want: failed},
		{via: "TIME", in: "17:60", want: failed},
		{via: "TIME", in: "17:10:60", want: failed},
		// An offset is dropped, and so is the date of a timestamp.
		{via: "TIME", in: "17:10:00Z", want: "17:10:00"},
		{via: "TIME", in: "17:10:00+09", want: "17:10:00"},
		{via: "TIME", in: "17:10:00+09:00", want: "17:10:00"},
		{via: "TIME", in: "17:10:00 +09", want: "17:10:00"},
		{via: "TIME", in: "17:10:00 Z ", want: "17:10:00"},
		{via: "TIME", in: "17:10:00 UTC", want: failed},
		{via: "TIME", in: "17:10:00-15:59:59", want: "17:10:00"},
		{via: "TIME", in: "17:10:00-16", want: failed},
		{via: "TIME", in: "17:10:00+16", want: failed},
		{via: "TIME", in: "2026-12-16 17:10:00+16", want: "17:10:00"},
		{via: "TIME", in: "2026-12-16 17:10:00", want: "17:10:00"},
		{via: "TIME", in: "2026-12-16T17:10:00.25+09:00", want: "17:10:00.25"},
		{via: "TIME", in: "2026-12-16", want: "00:00:00"},
		{via: "TIME", in: "1969-12-31 17:10:00", want: "17:10:00"},
	})
}

// A TIMESTAMP has no zone: the offset and the zone name of the string are
// read and dropped, not applied.
func TestCast_stringToTimestamp(t *testing.T) {
	runCastCases(t, []castCase{
		{via: "TIMESTAMP", in: "2026-12-16 17:10:00", want: "2026-12-16 17:10:00"},
		{via: "TIMESTAMP", in: "2026-12-16T17:10:00", want: "2026-12-16 17:10:00"},
		{via: "TIMESTAMP", in: "2026-12-16  17:10:00", want: "2026-12-16 17:10:00"},
		{via: "TIMESTAMP", in: " 2026-12-16 17:10:00 ", want: "2026-12-16 17:10:00"},
		{via: "TIMESTAMP", in: "2026-12-16t17:10:00", want: failed},
		{via: "TIMESTAMP", in: "2026-12-16", want: "2026-12-16 00:00:00"},
		{via: "TIMESTAMP", in: "2026-12-16 17:10", want: "2026-12-16 17:10:00"},
		{via: "TIMESTAMP", in: "2026-12-16 17:", want: "2026-12-16 17:00:00"},
		{via: "TIMESTAMP", in: "2026-12-16 17", want: failed},
		{via: "TIMESTAMP", in: "17:10:00", want: failed},
		{via: "TIMESTAMP", in: "", want: failed},
		{via: "TIMESTAMP", in: "2026-12-16 17:10:00.5", want: "2026-12-16 17:10:00.5"},
		{via: "TIMESTAMP", in: "2026-12-16 17:10:00.1234567", want: "2026-12-16 17:10:00.123456"},
		{via: "TIMESTAMP", in: "2026-12-16 24:00:00", want: "2026-12-17 00:00:00"},
		{via: "TIMESTAMP", in: "2026-12-16 24:00:01", want: failed},
		{via: "TIMESTAMP", in: "2026-12-16 5124095577:00:00", want: failed},
		// What follows the time.
		{via: "TIMESTAMP", in: "2026-12-16T17:10:00Z", want: "2026-12-16 17:10:00"},
		{via: "TIMESTAMP", in: "2026-12-16T17:10:00+09:00", want: "2026-12-16 17:10:00"},
		{via: "TIMESTAMP", in: "2026-12-16T17:10:00+09", want: "2026-12-16 17:10:00"},
		{via: "TIMESTAMP", in: "2026-12-16T17:10:00-0330", want: "2026-12-16 17:10:00"},
		{via: "TIMESTAMP", in: "2026-12-16T17:10:00+09:30:15", want: "2026-12-16 17:10:00"},
		{via: "TIMESTAMP", in: "2026-12-16 17:10:00 +09", want: "2026-12-16 17:10:00"},
		{via: "TIMESTAMP", in: "2026-12-16 17:10:00 UTC", want: "2026-12-16 17:10:00"},
		{via: "TIMESTAMP", in: "2026-12-16 17:10:00 Asia/Tokyo", want: "2026-12-16 17:10:00"},
		{via: "TIMESTAMP", in: "2026-12-16 17:10:00 x", want: "2026-12-16 17:10:00"},
		{via: "TIMESTAMP", in: "2026-12-16T17:10:00+9", want: failed},
		{via: "TIMESTAMP", in: "2026-12-16T17:10:00+", want: failed},
		{via: "TIMESTAMP", in: "2026-12-16T17:10:00z", want: failed},
		// Years before 1, the named times and the end of the range.
		{via: "TIMESTAMP", in: "0044-03-15 (BC) 12:00:00", want: "0044-03-15 (BC) 12:00:00"},
		{via: "TIMESTAMP", in: "1969-12-31 23:59:59.999999", want: "1969-12-31 23:59:59.999999"},
		{via: "TIMESTAMP", in: "epoch", want: "1970-01-01 00:00:00"},
		{via: "TIMESTAMP", in: "infinity", want: "infinity"},
		{via: "TIMESTAMP", in: "-infinity", want: "-infinity"},
		{via: "TIMESTAMP", in: "294247-01-10 04:00:54.775806", want: "294247-01-10 04:00:54.775806"},
		{via: "TIMESTAMP", in: "294247-01-10 04:00:54.775807", want: failed},
		{via: "TIMESTAMP", in: "294248-01-01", want: failed},
		{via: "TIMESTAMP", in: "290309-12-21 (BC) 19:59:05.224194", want: "290309-12-21 (BC) 19:59:05.224194"},
		{via: "TIMESTAMP", in: "290309-12-21 (BC) 19:59:05.224193", want: failed},
	})
}

// A TIMESTAMPTZ is an instant. A string without an offset is a time on the
// wall of the query's zone; one with an offset names the instant itself. The
// result prints in the query's zone.
func TestCast_stringToTimestampTZ(t *testing.T) {
	const tokyo, newYork = "GMT+09:00", "America/New_York"
	runCastCases(t, []castCase{
		{via: "TIMESTAMPTZ", in: "2026-12-16 17:10:00", want: "2026-12-16 17:10:00+00"},
		{via: "TIMESTAMPTZ", in: "2026-12-16T17:10:00+09:00", want: "2026-12-16 08:10:00+00"},
		{via: "TIMESTAMPTZ", in: "2026-12-16 17:10:00", zone: tokyo, want: "2026-12-16 17:10:00+09"},
		{via: "TIMESTAMPTZ", in: "2026-12-16", zone: tokyo, want: "2026-12-16 00:00:00+09"},
		{via: "TIMESTAMPTZ", in: "2026-12-16T17:10:00Z", zone: tokyo, want: "2026-12-17 02:10:00+09"},
		{via: "TIMESTAMPTZ", in: "2026-12-16T17:10:00+09:00", zone: tokyo, want: "2026-12-16 17:10:00+09"},
		{via: "TIMESTAMPTZ", in: "2026-12-16T17:10:00+09", zone: tokyo, want: "2026-12-16 17:10:00+09"},
		{via: "TIMESTAMPTZ", in: "2026-12-16T17:10:00-0330", zone: tokyo, want: "2026-12-17 05:40:00+09"},
		{via: "TIMESTAMPTZ", in: "2026-12-16T17:10:00+09:30:15", zone: tokyo, want: "2026-12-16 16:39:45+09"},
		{via: "TIMESTAMPTZ", in: "2026-12-16T17:10:00.5+05:45", zone: tokyo, want: "2026-12-16 20:25:00.5+09"},
		{via: "TIMESTAMPTZ", in: "2026-12-16T17:10:00+25", zone: tokyo, want: "2026-12-16 01:10:00+09"},
		{via: "TIMESTAMPTZ", in: "2026-12-16 17:10:00 UTC", zone: tokyo, want: "2026-12-17 02:10:00+09"},
		{via: "TIMESTAMPTZ", in: "2026-12-16T17:10:00+9", zone: tokyo, want: failed},
		{via: "TIMESTAMPTZ", in: "", zone: tokyo, want: failed},
		{via: "TIMESTAMPTZ", in: "epoch", zone: tokyo, want: "1970-01-01 09:00:00+09"},
		{via: "TIMESTAMPTZ", in: "infinity", zone: tokyo, want: "infinity"},
		{via: "TIMESTAMPTZ", in: "-infinity", zone: tokyo, want: "-infinity"},
		// The offset prints with as many parts as it has.
		{via: "TIMESTAMPTZ", in: "2026-12-16T17:10:00Z", zone: "GMT-03:30", want: "2026-12-16 13:40:00-03:30"},
		{via: "TIMESTAMPTZ", in: "2026-12-16T17:10:00Z", zone: "Asia/Kolkata", want: "2026-12-16 22:40:00+05:30"},
		// A zone with daylight saving time: the offset is the one in force at
		// the instant. Where the clocks skip a wall time or show it twice:
		// TestCast_timeIsTheFirstInstantShown.
		{via: "TIMESTAMPTZ", in: "2026-07-01 12:00:00", zone: newYork, want: "2026-07-01 12:00:00-04"},
		{via: "TIMESTAMPTZ", in: "2026-12-16 12:00:00", zone: newYork, want: "2026-12-16 12:00:00-05"},
		{via: "TIMESTAMPTZ", in: "2026-03-08 01:59:59", zone: newYork, want: "2026-03-08 01:59:59-05"},
		{via: "TIMESTAMPTZ", in: "2026-03-08 03:00:00", zone: newYork, want: "2026-03-08 03:00:00-04"},
		{via: "TIMESTAMPTZ", in: "2026-11-01 00:59:59", zone: newYork, want: "2026-11-01 00:59:59-04"},
		{via: "TIMESTAMPTZ", in: "2026-11-01 02:00:00", zone: newYork, want: "2026-11-01 02:00:00-05"},
		// DuckDB looks a zone name up among the zones it knows. quern takes
		// only UTC.
		{
			via: "TIMESTAMPTZ", in: "2026-12-16 17:10:00 Asia/Tokyo", zone: tokyo,
			want: "2026-12-16 17:10:00+09", notYet: true,
		},
		{via: "TIMESTAMPTZ", in: "2026-12-16 17:10:00 x", zone: tokyo, want: failed, notYet: true},
		{via: "TIMESTAMPTZ", in: "2026-12-16 17:10:00 +09", zone: tokyo, want: failed, notYet: true},
		// The ends of the range: the instant has to fit, not the wall time.
		{via: "TIMESTAMPTZ", in: "294247-01-10 04:00:54.775806", want: "294247-01-10 04:00:54.775806+00"},
		{via: "TIMESTAMPTZ", in: "294247-01-09 23:00:54.775806", zone: "GMT-05:00", want: "294247-01-09 23:00:54.775806-05"},
		{via: "TIMESTAMPTZ", in: "294247-01-09 23:00:54.775807", zone: "GMT-05:00", want: failed},
		{via: "TIMESTAMPTZ", in: "294247-01-10 04:00:54.775806", zone: "GMT-05:00", want: failed},
		{via: "TIMESTAMPTZ", in: "294247-01-10 04:00:54.775806+00", zone: "GMT-05:00", want: "294247-01-09 23:00:54.775806-05"},
		{via: "TIMESTAMPTZ", in: "294247-01-10 04:00:54.775806-00:00:01", want: failed},
		{via: "TIMESTAMPTZ", in: "294247-01-10 04:00:54.775806+00:00:01", want: "294247-01-10 04:00:53.775806+00"},
		{via: "TIMESTAMPTZ", in: "290309-12-21 (BC) 19:59:05.224194+00", want: "290309-12-21 (BC) 19:59:05.224194+00"},
		{via: "TIMESTAMPTZ", in: "290309-12-21 (BC) 19:59:05.224194+00:00:01", want: failed},
		{via: "TIMESTAMPTZ", in: "290309-12-22 (BC) 09:00:00", zone: tokyo, want: "290309-12-22 (BC) 09:00:00+09"},
		{via: "TIMESTAMPTZ", in: "290309-12-22 (BC) 00:00:00", zone: tokyo, want: failed},
	})
}

// Casts between the types that are not strings. The string at the head of
// each chain only makes the value to cast.
func TestCast_betweenTypes(t *testing.T) {
	const tokyo = "GMT+09:00"
	runCastCases(t, []castCase{
		// Integers: every wider type holds the narrower one, and a number that
		// does not fit is an error.
		{via: "INTEGER::BIGINT", in: "-5", want: "-5"},
		{via: "BIGINT::INTEGER", in: "2147483647", want: "2147483647"},
		{via: "BIGINT::INTEGER", in: "2147483648", want: failed},
		{via: "BIGINT::INTEGER", in: "-2147483649", want: failed},
		{via: "BIGINT::HUGEINT", in: "-9223372036854775808", want: "-9223372036854775808"},
		{via: "HUGEINT::BIGINT", in: "9223372036854775807", want: "9223372036854775807"},
		{via: "HUGEINT::BIGINT", in: "9223372036854775808", want: failed},
		{via: "HUGEINT::BIGINT", in: "-9223372036854775809", want: failed},
		{via: "BIGINT::UHUGEINT", in: "5", want: "5"},
		{via: "BIGINT::UHUGEINT", in: "-1", want: failed},
		{via: "HUGEINT::UHUGEINT", in: "170141183460469231731687303715884105727", want: "170141183460469231731687303715884105727"},
		{via: "UHUGEINT::HUGEINT", in: "170141183460469231731687303715884105727", want: "170141183460469231731687303715884105727"},
		{via: "UHUGEINT::HUGEINT", in: "170141183460469231731687303715884105728", want: failed},
		{via: "UHUGEINT::BIGINT", in: "18446744073709551616", want: failed},
		{via: "INTEGER::BIGNUM", in: "-5", want: "-5"},
		{via: "UHUGEINT::BIGNUM", in: "340282366920938463463374607431768211455", want: "340282366920938463463374607431768211455"},
		{via: "HUGEINT::BIGNUM", in: "-170141183460469231731687303715884105728", want: "-170141183460469231731687303715884105728"},
		// BOOLEAN and the numbers.
		{via: "BOOLEAN::INTEGER", in: "true", want: "1"},
		{via: "BOOLEAN::BIGINT", in: "false", want: "0"},
		{via: "BOOLEAN::HUGEINT", in: "true", want: "1"},
		{via: "BOOLEAN::UHUGEINT", in: "true", want: "1"},
		{via: "BOOLEAN::DOUBLE", in: "true", want: "1.0"},
		{via: "BOOLEAN::DECIMAL(2,1)", in: "true", want: "1.0"},
		{via: "BOOLEAN::DECIMAL(1,1)", in: "true", want: failed},
		{via: "BOOLEAN::DECIMAL(1,1)", in: "false", want: ".0"},
		{via: "INTEGER::BOOLEAN", in: "5", want: "true"},
		{via: "BIGINT::BOOLEAN", in: "0", want: "false"},
		{via: "HUGEINT::BOOLEAN", in: "-18446744073709551616", want: "true"},
		{via: "UHUGEINT::BOOLEAN", in: "18446744073709551616", want: "true"},
		// An integer to a DECIMAL: the digits before the point have to fit.
		{via: "INTEGER::DECIMAL(2,1)", in: "9", want: "9.0"},
		{via: "INTEGER::DECIMAL(2,1)", in: "-9", want: "-9.0"},
		{via: "INTEGER::DECIMAL(2,1)", in: "10", want: failed},
		{via: "INTEGER::DECIMAL(11,1)", in: "2147483647", want: "2147483647.0"},
		{via: "BIGINT::DECIMAL(20,1)", in: "9223372036854775807", want: "9223372036854775807.0"},
		{via: "BIGINT::DECIMAL(20,1)", in: "-9223372036854775808", want: "-9223372036854775808.0"},
		{via: "HUGEINT::DECIMAL(38,0)", in: "99999999999999999999999999999999999999", want: "99999999999999999999999999999999999999"},
		{via: "HUGEINT::DECIMAL(38,0)", in: "100000000000000000000000000000000000000", want: failed},
		{via: "HUGEINT::DECIMAL(38,1)", in: "9999999999999999999999999999999999999", want: "9999999999999999999999999999999999999.0"},
		{via: "HUGEINT::DECIMAL(38,1)", in: "10000000000000000000000000000000000000", want: failed},
		{via: "UHUGEINT::DECIMAL(38,1)", in: "1", want: "1.0"},
		// A DECIMAL to another width and scale rounds half away from zero.
		{via: "DECIMAL(3,2)::DECIMAL(2,1)", in: "1.25", want: "1.3"},
		{via: "DECIMAL(3,2)::DECIMAL(2,1)", in: "-1.25", want: "-1.3"},
		{via: "DECIMAL(3,2)::DECIMAL(2,1)", in: "1.24", want: "1.2"},
		{via: "DECIMAL(3,2)::DECIMAL(2,1)", in: "9.95", want: failed},
		{via: "DECIMAL(3,2)::DECIMAL(3,1)", in: "0.05", want: "0.1"},
		{via: "DECIMAL(2,1)::DECIMAL(11,1)", in: "1.5", want: "1.5"},
		{via: "DECIMAL(2,1)::DECIMAL(4,3)", in: "1.5", want: "1.500"},
		{via: "DECIMAL(3,1)::DECIMAL(4,3)", in: "99.5", want: failed},
		{via: "DECIMAL(38,1)::DECIMAL(38,2)", in: "9999999999999999999999999999999999999.9", want: failed},
		{via: "DECIMAL(38,2)::DECIMAL(38,0)", in: "999999999999999999999999999999999999.50", want: "1000000000000000000000000000000000000"},
		// To a DOUBLE: the nearest one, except from a BIGNUM, whose bytes are
		// added one by one and can end a step away.
		{via: "INTEGER::DOUBLE", in: "-5", want: "-5.0"},
		{via: "BIGINT::DOUBLE", in: "9007199254740993", want: "9007199254740992.0"},
		{via: "BIGINT::DOUBLE", in: "9223372036854775807", want: "9.223372036854776e+18"},
		{via: "HUGEINT::DOUBLE", in: "27670116110564332545", want: "2.767011611056433e+19"},
		{via: "HUGEINT::DOUBLE", in: "-27670116110564332545", want: "-2.767011611056433e+19"},
		{via: "UHUGEINT::DOUBLE", in: "27670116110564332545", want: "2.767011611056433e+19"},
		{via: "BIGNUM::DOUBLE", in: "27670116110564332545", want: "2.7670116110564336e+19"},
		{via: "HUGEINT::DOUBLE", in: "170141183460469231731687303715884105727", want: "1.7014118346046923e+38"},
		{via: "UHUGEINT::DOUBLE", in: "340282366920938463463374607431768211455", want: "3.402823669209385e+38"},
		{via: "BIGNUM::DOUBLE", in: "1" + strings.Repeat("0", 308), want: "1e+308"},
		{via: "BIGNUM::DOUBLE", in: "1" + strings.Repeat("0", 400), want: failed},
		{via: "BIGNUM::DOUBLE", in: new(big.Int).Lsh(bigOne, 2048).String(), want: failed},
		{via: "DECIMAL(2,1)::DOUBLE", in: "0.1", want: "0.1"},
		{via: "DECIMAL(2,1)::DOUBLE", in: "-1.5", want: "-1.5"},
		{via: "DECIMAL(38,1)::DOUBLE", in: "27670116110564332545.0", want: "2.767011611056433e+19"},
		{via: "DECIMAL(38,9)::DOUBLE", in: "12345678901234567890.123456789", want: "1.2345678901234567e+19"},
		// A UUID is the 128 bits of a UHUGEINT.
		{via: "UHUGEINT::UUID", in: "1", want: "00000000-0000-0000-0000-000000000001"},
		{via: "UHUGEINT::UUID", in: "170141183460469231731687303715884105728", want: "80000000-0000-0000-0000-000000000000"},
		{via: "UHUGEINT::UUID", in: "340282366920938463463374607431768211455", want: "ffffffff-ffff-ffff-ffff-ffffffffffff"},
		// A DATE is the midnight that starts it, and as a TIMESTAMPTZ the first
		// instant of the day in the query's zone (TestCast_dateIsTheStartOfTheDay).
		{via: "DATE::TIMESTAMP", in: "2026-12-16", want: "2026-12-16 00:00:00"},
		{via: "DATE::TIMESTAMP", in: "infinity", want: "infinity"},
		{via: "DATE::TIMESTAMP", in: "-infinity", want: "-infinity"},
		{via: "DATE::TIMESTAMP", in: "5881580-07-10", want: failed},
		{via: "DATE::TIMESTAMP", in: "294247-01-10", want: "294247-01-10 00:00:00"},
		{via: "DATE::TIMESTAMP", in: "294247-01-11", want: failed},
		{via: "DATE::TIMESTAMP", in: "290309-12-22 (BC)", want: "290309-12-22 (BC) 00:00:00"},
		{via: "DATE::TIMESTAMP", in: "290309-12-21 (BC)", want: failed},
		{via: "DATE::TIMESTAMPTZ", in: "294247-01-09", zone: "GMT-05:00", want: "294247-01-09 00:00:00-05"},
		{via: "DATE::TIMESTAMPTZ", in: "294247-01-10", zone: "GMT-05:00", want: failed},
		{via: "TIMESTAMP::TIMESTAMPTZ", in: "294247-01-10 04:00:54.775806", zone: "GMT-05:00", want: failed},
		{via: "DATE::TIMESTAMPTZ", in: "2026-12-16", zone: tokyo, want: "2026-12-16 00:00:00+09"},
		{via: "DATE::TIMESTAMPTZ", in: "-infinity", zone: tokyo, want: "-infinity"},
		{via: "TIMESTAMP::TIMESTAMPTZ", in: "2026-12-16 17:10:00", zone: tokyo, want: "2026-12-16 17:10:00+09"},
		{via: "TIMESTAMP::TIMESTAMPTZ", in: "infinity", zone: tokyo, want: "infinity"},
		{via: "TIMESTAMPTZ::VARCHAR::TIMESTAMPTZ", in: "2026-12-16T17:10:00Z", zone: tokyo, want: "2026-12-17 02:10:00+09"},
	})
}

// A time without an offset that becomes a TIMESTAMPTZ, a TIMESTAMP or a text, is
// the first instant at which the clocks of the query's zone show it or a later
// time: where they show it twice, the earlier of the two instants, and where they
// skip it, the change of the clocks that skips it. A date, a DATE or a text of the
// date alone, is its midnight, and so the first instant of the day, and for a day
// that the clocks skip, the first instant of the next one. DuckDB gives the later
// instant of two, and where the clocks skip a time, what they show the gap after
// it (D-054 in docs/duckdb-differences.md). duckdb is what DuckDB gives where
// quern differs.
func TestCast_timeIsTheFirstInstantShown(t *testing.T) {
	for _, c := range []struct{ zone, via, in, want, duckdb string }{
		// The clocks go back from 01:00 to midnight.
		{zone: "Atlantic/Azores", via: "DATE::TIMESTAMPTZ", in: "2026-10-25", want: "2026-10-25 00:00:00+00", duckdb: "2026-10-25 00:00:00-01"},
		{zone: "Atlantic/Azores", via: "TIMESTAMPTZ", in: "2026-10-25", want: "2026-10-25 00:00:00+00", duckdb: "2026-10-25 00:00:00-01"},
		{zone: "Atlantic/Azores", via: "TIMESTAMPTZ", in: "2026/10/25", want: "2026-10-25 00:00:00+00", duckdb: "2026-10-25 00:00:00-01"},
		{zone: "Atlantic/Azores", via: "TIMESTAMPTZ", in: "2026 10 25", want: "2026-10-25 00:00:00+00", duckdb: "2026-10-25 00:00:00-01"},
		{zone: "Atlantic/Azores", via: "DATE::TIMESTAMPTZ", in: "2026-10-26", want: "2026-10-26 00:00:00-01"},
		{zone: "Atlantic/Azores", via: "TIMESTAMPTZ", in: "2026-10-25 00:00:00", want: "2026-10-25 00:00:00+00", duckdb: "2026-10-25 00:00:00-01"},
		{zone: "Atlantic/Azores", via: "TIMESTAMPTZ", in: "2026-10-25 00:00", want: "2026-10-25 00:00:00+00", duckdb: "2026-10-25 00:00:00-01"},
		{zone: "Atlantic/Azores", via: "TIMESTAMPTZ", in: "2026-10-24 24:00:00", want: "2026-10-25 00:00:00+00", duckdb: "2026-10-25 00:00:00-01"},
		{zone: "Atlantic/Azores", via: "TIMESTAMP::TIMESTAMPTZ", in: "2026-10-25", want: "2026-10-25 00:00:00+00", duckdb: "2026-10-25 00:00:00-01"},
		{zone: "Atlantic/Azores", via: "TIMESTAMP::TIMESTAMPTZ", in: "2026-10-25 00:59:59.999999", want: "2026-10-25 00:59:59.999999+00", duckdb: "2026-10-25 00:59:59.999999-01"},
		{zone: "Atlantic/Azores", via: "TIMESTAMP::TIMESTAMPTZ", in: "2026-10-25 01:00:00", want: "2026-10-25 01:00:00-01"},
		{zone: "America/Havana", via: "DATE::TIMESTAMPTZ", in: "2015-11-01", want: "2015-11-01 00:00:00-04", duckdb: "2015-11-01 00:00:00-05"},
		{zone: "Asia/Amman", via: "DATE::TIMESTAMPTZ", in: "2021-10-29", want: "2021-10-29 00:00:00+03", duckdb: "2021-10-29 00:00:00+02"},
		{zone: "Asia/Tokyo", via: "DATE::TIMESTAMPTZ", in: "1948-09-12", want: "1948-09-12 00:00:00+10", duckdb: "1948-09-12 00:00:00+09"},
		// A minute after midnight, back into the day before.
		{zone: "America/Goose_Bay", via: "DATE::TIMESTAMPTZ", in: "2006-10-29", want: "2006-10-29 00:00:00-03", duckdb: "2006-10-29 00:00:00-04"},
		{zone: "America/Goose_Bay", via: "TIMESTAMPTZ", in: "2006-10-29", want: "2006-10-29 00:00:00-03", duckdb: "2006-10-29 00:00:00-04"},
		{zone: "America/Goose_Bay", via: "TIMESTAMPTZ", in: "2006-10-28 23:30:00", want: "2006-10-28 23:30:00-03", duckdb: "2006-10-28 23:30:00-04"},
		// Back by a day: the clocks show the day twice.
		{zone: "America/Juneau", via: "DATE::TIMESTAMPTZ", in: "1867-10-19", want: "1867-10-19 00:00:00+15:02:19", duckdb: "1867-10-19 00:00:00-08:57:41"},
		// Forward from 23:30 to 00:30.
		{zone: "America/Montreal", via: "DATE::TIMESTAMPTZ", in: "1919-03-31", want: "1919-03-31 00:30:00-04", duckdb: "1919-03-31 01:00:00-04"},
		{zone: "America/Montreal", via: "TIMESTAMPTZ", in: "1919-03-31", want: "1919-03-31 00:30:00-04", duckdb: "1919-03-31 01:00:00-04"},
		{zone: "America/Montreal", via: "TIMESTAMPTZ", in: "1919-03-31 00:00:00", want: "1919-03-31 00:30:00-04", duckdb: "1919-03-31 01:00:00-04"},
		{zone: "America/Montreal", via: "TIMESTAMPTZ", in: "1919-03-30 23:45:00", want: "1919-03-31 00:30:00-04", duckdb: "1919-03-31 00:45:00-04"},
		{zone: "America/Montreal", via: "TIMESTAMPTZ", in: "1919-03-31 00:30:00", want: "1919-03-31 00:30:00-04"},
		// Forward from midnight, and by a whole day.
		{zone: "Africa/Cairo", via: "DATE::TIMESTAMPTZ", in: "2026-04-24", want: "2026-04-24 01:00:00+03"},
		{zone: "Africa/Cairo", via: "TIMESTAMPTZ", in: "2026-04-24 00:30:00", want: "2026-04-24 01:00:00+03", duckdb: "2026-04-24 01:30:00+03"},
		{zone: "Pacific/Apia", via: "DATE::TIMESTAMPTZ", in: "2011-12-30", want: "2011-12-31 00:00:00+14"},
		{zone: "Pacific/Apia", via: "TIMESTAMPTZ", in: "2011-12-30", want: "2011-12-31 00:00:00+14"},
		{zone: "Pacific/Apia", via: "TIMESTAMP::TIMESTAMPTZ", in: "2011-12-30 12:00:00", want: "2011-12-31 00:00:00+14", duckdb: "2011-12-31 12:00:00+14"},
		// Where the clocks change at another time of day: back from 02:00 to 01:00,
		// and forward from 02:00 to 03:00.
		{zone: "America/New_York", via: "DATE::TIMESTAMPTZ", in: "2026-11-01", want: "2026-11-01 00:00:00-04"},
		{zone: "America/New_York", via: "TIMESTAMPTZ", in: "2026-11-01 01:00:00", want: "2026-11-01 01:00:00-04", duckdb: "2026-11-01 01:00:00-05"},
		{zone: "America/New_York", via: "TIMESTAMPTZ", in: "2026-11-01 01:30:00", want: "2026-11-01 01:30:00-04", duckdb: "2026-11-01 01:30:00-05"},
		{zone: "America/New_York", via: "TIMESTAMP::TIMESTAMPTZ", in: "2026-11-01 01:30:00", want: "2026-11-01 01:30:00-04", duckdb: "2026-11-01 01:30:00-05"},
		{zone: "America/New_York", via: "TIMESTAMPTZ", in: "2026-11-01 01:59:59.999999", want: "2026-11-01 01:59:59.999999-04", duckdb: "2026-11-01 01:59:59.999999-05"},
		{zone: "America/New_York", via: "TIMESTAMPTZ", in: "2026-03-08 02:00:00", want: "2026-03-08 03:00:00-04"},
		{zone: "America/New_York", via: "TIMESTAMPTZ", in: "2026-03-08 02:30:00", want: "2026-03-08 03:00:00-04", duckdb: "2026-03-08 03:30:00-04"},
		{zone: "America/New_York", via: "TIMESTAMP::TIMESTAMPTZ", in: "2026-03-08 02:30:00", want: "2026-03-08 03:00:00-04", duckdb: "2026-03-08 03:30:00-04"},
		{zone: "America/New_York", via: "TIMESTAMPTZ", in: "2026-03-08 02:59:59.999999", want: "2026-03-08 03:00:00-04", duckdb: "2026-03-08 03:59:59.999999-04"},
		// Back by half an hour, from 02:00 to 01:30.
		{zone: "Australia/Lord_Howe", via: "TIMESTAMPTZ", in: "2026-04-05 01:45:00", want: "2026-04-05 01:45:00+11", duckdb: "2026-04-05 01:45:00+10:30"},
		{zone: "Australia/Lord_Howe", via: "TIMESTAMPTZ", in: "2026-04-05 01:29:59", want: "2026-04-05 01:29:59+11"},
	} {
		cast := castCase{via: c.via, in: c.in, zone: c.zone}
		duckdb := c.want
		if c.duckdb != "" {
			duckdb = c.duckdb
		}
		reference(t, cast.zone, "", cast.sql(), duckdb)
		if got := castChain(t, cast); got != c.want {
			t.Errorf("%s in %s: got %s, want %s", cast.sql(), c.zone, got, c.want)
		}
	}
	// A date in a JSON is the day too: neither its later midnight (05:00 UTC) nor
	// the midnight in UTC, which DuckDB reads (D-013).
	havana := zoneNamed(t, "America/Havana")
	if got, err := Cast(JSON(`"2015-11-01"`), JSONType, TimestampTZType, havana); err != nil || got.Int64() != 16740*microsPerDay+4*microsPerHour {
		t.Errorf(`"2015-11-01" as a TIMESTAMPTZ in America/Havana: %d (%v), want 04:00 UTC`, got.Int64(), err)
	}
	// The instant depends on the zone, also where its clocks never change.
	for _, from := range []Type{DateType, VarcharType} {
		zone := zoneNamed(t, "GMT+09:00")
		v, _ := Cast(Varchar("2026-12-16"), VarcharType, from, nil)
		if got, err := Cast(v, from, TimestampTZType, zone); err != nil || !zone.Used || got.Int64() != 20803*microsPerDay-9*microsPerHour {
			t.Errorf("2026-12-16 from a %s as a TIMESTAMPTZ: %d (%v), and the zone counts as used: %v", from, got.Int64(), err, zone.Used)
		}
	}
}

// The conversions that only a CAST asks for: to a type that holds less.
func TestCast_toNarrowerTypes(t *testing.T) {
	const tokyo, newYork = "GMT+09:00", "America/New_York"
	runCastCases(t, []castCase{
		// A DOUBLE rounds half to even to an integer, before the range counts.
		{via: "DOUBLE::BIGINT", in: "2.5", want: "2"},
		{via: "DOUBLE::BIGINT", in: "3.5", want: "4"},
		{via: "DOUBLE::BIGINT", in: "-2.5", want: "-2"},
		{via: "DOUBLE::INTEGER", in: "0.5", want: "0"},
		{via: "DOUBLE::INTEGER", in: "0.49999999999999994", want: "0"},
		{via: "DOUBLE::INTEGER", in: "2147483647.4", want: "2147483647"},
		{via: "DOUBLE::INTEGER", in: "2147483647.5", want: failed},
		{via: "DOUBLE::INTEGER", in: "-2147483648.5", want: "-2147483648"},
		{via: "DOUBLE::INTEGER", in: "-2147483648.6", want: failed},
		{via: "DOUBLE::BIGINT", in: "9223372036854774784", want: "9223372036854774784"},
		{via: "DOUBLE::BIGINT", in: "9223372036854775807", want: failed},
		{via: "DOUBLE::BIGINT", in: "-9223372036854775808", want: "-9223372036854775808"},
		{via: "DOUBLE::HUGEINT", in: "1e38", want: "99999999999999997748809823456034029568"},
		{via: "DOUBLE::HUGEINT", in: "1.8e38", want: failed},
		{via: "DOUBLE::HUGEINT", in: "-1.7014118346046923e38", want: "-170141183460469231731687303715884105728"},
		{via: "DOUBLE::BIGINT", in: "nan", want: failed},
		{via: "DOUBLE::HUGEINT", in: "inf", want: failed},
		{via: "DOUBLE::UHUGEINT", in: "-0.4", want: "0"},
		// Every number but 0 is true, NaN too.
		{via: "DOUBLE::BOOLEAN", in: "0.1", want: "true"},
		{via: "DOUBLE::BOOLEAN", in: "-0", want: "false"},
		{via: "DOUBLE::BOOLEAN", in: "nan", want: "true"},
		{via: "DECIMAL(2,1)::BOOLEAN", in: "0.4", want: "true"},
		{via: "DECIMAL(2,1)::BOOLEAN", in: "0.0", want: "false"},
		// A DOUBLE rounds half away from zero to a DECIMAL, after a
		// multiplication that rounds too.
		{via: "DOUBLE::DECIMAL(3,1)", in: "1.25", want: "1.3"},
		{via: "DOUBLE::DECIMAL(3,1)", in: "-1.25", want: "-1.3"},
		{via: "DOUBLE::DECIMAL(5,2)", in: "1.005", want: "1.00"},
		{via: "DOUBLE::DECIMAL(5,2)", in: "0.285", want: "0.28"},
		{via: "DOUBLE::DECIMAL(5,0)", in: "0.49999999999999994", want: "0"},
		{via: "DOUBLE::DECIMAL(20,0)", in: "4503599627370497.5", want: "4503599627370498"},
		{via: "DOUBLE::DECIMAL(38,5)", in: "123456789012345678", want: "123456789012345677.41440"},
		{via: "DOUBLE::DECIMAL(38,34)", in: "0.1", want: "0.0999999999999999945575230987042816"},
		{via: "DOUBLE::DECIMAL(3,1)", in: "99.94", want: "99.9"},
		{via: "DOUBLE::DECIMAL(3,1)", in: "99.95", want: failed},
		{via: "DOUBLE::DECIMAL(38,0)", in: "1e38", want: failed},
		{via: "DOUBLE::DECIMAL(3,1)", in: "nan", want: failed},
		{via: "DOUBLE::DECIMAL(3,1)", in: "-inf", want: failed},
		{via: "DOUBLE::DECIMAL(38,10)", in: "1.7e308", want: failed},
		// A DECIMAL rounds half away from zero.
		{via: "DECIMAL(2,1)::INTEGER", in: "2.5", want: "3"},
		{via: "DECIMAL(2,1)::INTEGER", in: "-2.5", want: "-3"},
		{via: "DECIMAL(2,1)::HUGEINT", in: "0.4", want: "0"},
		{via: "DECIMAL(38,38)::INTEGER", in: "0.99999999999999999999999999999999999999", want: "1"},
		{via: "DECIMAL(12,1)::INTEGER", in: "99999999999.5", want: failed},
		{via: "DECIMAL(20,1)::BIGINT", in: "9223372036854775807.4", want: "9223372036854775807"},
		{via: "DECIMAL(20,1)::BIGINT", in: "9223372036854775807.5", want: failed},
		{via: "DECIMAL(38,1)::HUGEINT", in: "9999999999999999999999999999999999999.5", want: "10000000000000000000000000000000000000"},
		{via: "DECIMAL(2,1)::UHUGEINT", in: "-0.5", want: failed},
		{via: "BIGNUM::INTEGER", in: "99999999999", want: failed},
		{via: "BIGNUM::BIGINT", in: "99999999999", want: "99999999999"},
		{via: "BIGNUM::HUGEINT", in: "170141183460469231731687303715884105728", want: failed},
		{via: "BIGNUM::UHUGEINT", in: "-1", want: failed},
		// The date and the time of a TIMESTAMP, and of a TIMESTAMPTZ in the zone.
		{via: "TIMESTAMP::DATE", in: "2026-12-16 17:10:00.5", want: "2026-12-16"},
		{via: "TIMESTAMP::DATE", in: "1969-12-31 17:10:00", want: "1969-12-31"},
		{via: "TIMESTAMP::DATE", in: "-infinity", want: "-infinity"},
		{via: "TIMESTAMP::TIME", in: "1969-12-31 17:10:00.25", want: "17:10:00.25"},
		{via: "TIMESTAMP::TIME", in: "infinity", want: failed},
		{via: "TIMESTAMPTZ::DATE", in: "2026-12-16 17:10:00Z", zone: tokyo, want: "2026-12-17"},
		{via: "TIMESTAMPTZ::DATE", in: "2026-11-01 04:30:00Z", zone: newYork, want: "2026-11-01"},
		{via: "TIMESTAMPTZ::DATE", in: "2026-11-01 03:59:59.999999Z", zone: newYork, want: "2026-10-31"},
		{via: "TIMESTAMPTZ::DATE", in: "infinity", zone: tokyo, want: "infinity"},
		{via: "TIMESTAMPTZ::DATE", in: "294247-01-10 04:00:54.775806Z", zone: tokyo, want: "294247-01-10"},
		{via: "TIMESTAMPTZ::DATE", in: "290309-12-22 (BC) 00:00:00Z", zone: newYork, want: "290309-12-21 (BC)"},
		{via: "TIMESTAMPTZ::TIMESTAMP", in: "2026-12-16 17:10:00.5Z", zone: tokyo, want: "2026-12-17 02:10:00.5"},
		{via: "TIMESTAMPTZ::TIMESTAMP", in: "2026-03-08 07:30:00Z", zone: newYork, want: "2026-03-08 03:30:00"},
		{via: "TIMESTAMPTZ::TIMESTAMP", in: "2026-11-01 06:30:00Z", zone: newYork, want: "2026-11-01 01:30:00"},
		{via: "TIMESTAMPTZ::TIMESTAMP", in: "-infinity", zone: tokyo, want: "-infinity"},
		{via: "TIMESTAMPTZ::TIMESTAMP", in: "294247-01-10 04:00:54.775806Z", zone: tokyo, want: failed},
		{via: "TIMESTAMPTZ::TIMESTAMP", in: "290309-12-22 (BC) 00:00:00Z", zone: newYork, want: failed},
	})
}

// castTargets are the types that a cast in a query can name.
var castTargets = [...]string{
	"BOOLEAN", "INTEGER", "BIGINT", "HUGEINT", "DOUBLE", "DECIMAL(4,2)", "VARCHAR",
	"DATE", "TIME", "TIMESTAMP", "TIMESTAMPTZ", "UUID",
}

// castGrid is what one value of each type, a column of pairView, converts to for
// each of castTargets. The SQL is
//
//	select (<column>::<target>)::VARCHAR from t
var castGrid = map[string][len(castTargets)]string{
	"b":   {"true", "1", "1", "1", "1.0", "1.00", "true", failed, failed, failed, failed, failed},
	"i4":  {"true", "1", "1", "1", "1.0", "1.00", "1", failed, failed, failed, failed, failed},
	"i8":  {"true", "1", "1", "1", "1.0", "1.00", "1", failed, failed, failed, failed, failed},
	"i16": {"true", "1", "1", "1", "1.0", "1.00", "1", failed, failed, failed, failed, failed},
	"u16": {"true", "1", "1", "1", "1.0", "1.00", "1", failed, failed, failed, failed, "00000000-0000-0000-0000-000000000001"},
	"bn":  {failed, "1", "1", "1", "1.0", failed, "1", failed, failed, failed, failed, failed},
	"f8":  {"true", "2", "2", "2", "1.5", "1.50", "1.5", failed, failed, failed, failed, failed},
	"d":   {"true", "2", "2", "2", "1.5", "1.50", "1.5", failed, failed, failed, failed, failed},
	"s":   {"true", "1", "1", "1", "1.0", "1.00", "1", failed, failed, failed, failed, failed},
	"dt": {
		failed, failed, failed, failed, failed, failed, "2026-12-16",
		"2026-12-16", failed, "2026-12-16 00:00:00", "2026-12-16 00:00:00+00", failed,
	},
	"tm": {failed, failed, failed, failed, failed, failed, "17:10:00", failed, "17:10:00", failed, failed, failed},
	"ts": {
		failed, failed, failed, failed, failed, failed, "2026-12-16 17:10:00",
		"2026-12-16", "17:10:00", "2026-12-16 17:10:00", "2026-12-16 17:10:00+00", failed,
	},
	"tz": {
		failed, failed, failed, failed, failed, failed, "2026-12-16 08:10:00+00",
		"2026-12-16", failed, "2026-12-16 08:10:00", "2026-12-16 08:10:00+00", failed,
	},
	"u": {
		failed, failed, failed, failed, failed, failed, "550e8400-e29b-41d4-a716-446655440000",
		failed, failed, failed, failed, "550e8400-e29b-41d4-a716-446655440000",
	},
	"l":  {failed, failed, failed, failed, failed, failed, "[x]", failed, failed, failed, failed, failed},
	"st": {failed, failed, failed, failed, failed, failed, "{'a': x}", failed, failed, failed, failed, failed},
	"m":  {failed, failed, failed, failed, failed, failed, "{k=x}", failed, failed, failed, failed, failed},
	"j":  {failed, failed, failed, failed, failed, failed, `{"a":1}`, failed, failed, failed, failed, failed},
}

func TestCast_everyPair(t *testing.T) {
	zone, seen := zoneNamed(t, ""), 0
	for _, x := range pairOperands(t) {
		wants, ok := castGrid[x.sql]
		if !ok {
			continue // a literal or a NULL
		}
		seen++
		for i, name := range castTargets {
			sql, want := "select ("+x.sql+"::"+name+")::VARCHAR from t", wants[i]
			reference(t, "", pairView, sql, want)
			if k := x.typ.Kind; name == "VARCHAR" && (k == KindList || k == KindStruct || k == KindMap) {
				want = "unsupported"
			}
			got, to := "", typeNamed(t, name)
			if v, err := Cast(x.val, x.typ, to, zone); err != nil {
				got = errorClass(t, err)
			} else {
				got = castText(v, to, zone)
			}
			if got != want {
				t.Errorf("%s: got %s, want %s", sql, got, want)
			}
		}
	}
	if seen != len(castGrid) {
		t.Errorf("%d of the %d rows of castGrid have an operand", seen, len(castGrid))
	}
}

// A LIST, a STRUCT and a MAP convert entry by entry. The SQL that gave want is
//
//	select (<x>::<to>)::VARCHAR
//
// with the SQL of the value and the type as Type.String prints it. quern is
// what quern answers where that is not want.
func TestCast_nested(t *testing.T) {
	n := func(text string) typed { return num(t, text) }
	field := func(name string, typ Type) Field { return Field{Name: name, Type: typ} }
	cases := []struct {
		x           typed
		to          Type
		want, quern string
	}{
		{x: list(t, n("1"), n("2")), to: ListOf(DoubleType), want: "[1.0, 2.0]"},
		{x: list(t, n("1"), null), to: ListOf(DoubleType), want: "[1.0, NULL]"},
		{x: list(t), to: ListOf(DoubleType), want: "[]"},
		{x: list(t, list(t, n("1")), null), to: ListOf(ListOf(DoubleType)), want: "[[1.0], NULL]"},
		{x: list(t, str("7"), str(" 8 ")), to: ListOf(BigIntType), want: "[7, 8]"},
		{x: list(t, str("7"), str("x")), to: ListOf(BigIntType), want: failed},
		{x: list(t, n("1"), n("300")), to: ListOf(DecimalOf(3, 1)), want: failed},
		{x: null, to: ListOf(DoubleType), want: "NULL"},
		// A conversion DuckDB does not have fails at a value and not at a NULL,
		// at any depth.
		{x: n("1"), to: ListOf(IntegerType), want: failed},
		{x: nullOf("DATE", DateType), to: ListOf(IntegerType), want: "NULL"},
		{x: list(t, nullOf("INTEGER", IntegerType)), to: ListOf(TimeType), want: "[NULL]"},
		{x: list(t, n("1"), null), to: ListOf(TimeType), want: failed},
		{
			x:    row("a", nullOf("INTEGER", IntegerType), "b", n("1")),
			to:   StructOf(field("a", ListOf(TimeType)), field("b", DoubleType)),
			want: "{'a': NULL, 'b': 1.0}",
		},
		// The fields of a STRUCT pair up by name, in any case and any order. One
		// that only the source has is dropped; one that only the target has is
		// NULL; and the two have to share at least one.
		{
			x:    row("a", n("1"), "b", str("x")),
			to:   StructOf(field("b", VarcharType), field("a", DoubleType)),
			want: "{'b': x, 'a': 1.0}",
		},
		{x: row("A", n("1")), to: StructOf(field("a", DoubleType)), want: "{'a': 1.0}"},
		{
			x:    row("a", n("1")),
			to:   StructOf(field("a", IntegerType), field("b", VarcharType)),
			want: "{'a': 1, 'b': NULL}",
		},
		{x: row("a", n("1"), "c", n("2")), to: StructOf(field("a", IntegerType)), want: "{'a': 1}"},
		{
			x:    row("a", n("1"), "c", n("2")),
			to:   StructOf(field("x", IntegerType)),
			want: "Binder Error", quern: failed,
		},
		{x: row("a", str("x")), to: StructOf(field("a", IntegerType)), want: failed},
		{x: row("a", null), to: StructOf(field("a", IntegerType)), want: "{'a': NULL}"},
		{
			x:    row("a", list(t, n("1"))),
			to:   StructOf(field("a", ListOf(DoubleType))),
			want: "{'a': [1.0]}",
		},
		{
			x:    mapOf(t, str("k"), n("1"), str("l"), null),
			to:   MapOf(VarcharType, DoubleType),
			want: "{k=1.0, l=NULL}",
		},
		{x: mapOf(t, n("1"), str("2")), to: MapOf(DoubleType, BigIntType), want: "{1.0=2}"},
		{x: mapOf(t, str("k"), str("x")), to: MapOf(VarcharType, BigIntType), want: failed},
		// DuckDB prints these as text; quern does not yet.
		{x: list(t, n("1"), n("2")), to: VarcharType, want: "[1, 2]", quern: "unsupported"},
		{x: row("a", n("1")), to: VarcharType, want: "{'a': 1}", quern: "unsupported"},
	}
	for _, c := range cases {
		sql := "select (" + c.x.sql + "::" + c.to.String() + ")::VARCHAR"
		reference(t, "", "", sql, c.want)
		want := c.want
		if c.quern != "" {
			want = c.quern
		}
		got := ""
		if v, err := Cast(c.x.v, c.x.t, c.to, zoneNamed(t, "")); err != nil {
			got = errorClass(t, err)
		} else {
			got = show(t, v, c.to)
		}
		if got != want {
			t.Errorf("%s: got %s, want %s", sql, got, want)
		}
	}
}

// A cast to the type a value already has changes nothing, so the value still
// prints as the input wrote it (D-006 in docs/duckdb-differences.md).
func TestCast_sameTypeKeepsSource(t *testing.T) {
	for name, text := range map[string]string{
		"BIGINT": "1", "DOUBLE": "1.5", "UUID": "550E8400-E29B-41D4-A716-446655440000",
		"DATE": "2026/12/16", "TIME": "17:10", "TIMESTAMP": "2026-12-16T17:10", "TIMESTAMPTZ": "2026-12-16T17:10+09",
	} {
		typ := typeNamed(t, name)
		v := fromString(t, text, typ, nil).WithSource(text)
		same, err := Cast(v, typ, typ, nil)
		if err != nil {
			t.Fatalf("%s to itself: %v", name, err)
		}
		if got, ok := same.Source(); !ok || got != text {
			t.Errorf("%s to itself: source %q, want %q", name, got, text)
		}
	}
}

// A nested value keeps its text through a cast that changes none of its entries,
// such as the one of coalesce(meta, other) that adds the fields of other.
func TestCast_nestedKeepsSource(t *testing.T) {
	field := func(name string, typ Type) Field { return Field{Name: name, Type: typ} }
	meta := StructOf(field("owner", VarcharType), field("n", DoubleType))
	const text = `{"n":1.50,"owner":"ann"}`
	v := Struct([]Value{Varchar("ann"), Double(1.5).WithSource("1.50")}).WithSource(text)
	tags := List([]Value{BigInt(1), Null}).WithSource("[1,null]")
	cases := []struct {
		name     string
		v        Value
		from, to Type
		// want is the source after the cast, or "" for none.
		want string
	}{
		{name: "the same type", v: v, from: meta, to: meta, want: text},
		{name: "a field more, in another order", v: v, from: meta, to: StructOf(field("team", VarcharType), field("N", DoubleType), field("owner", VarcharType)), want: text},
		{name: "a field less", v: v, from: meta, to: StructOf(field("owner", VarcharType)), want: ""},
		{name: "another type of a field", v: v, from: meta, to: StructOf(field("owner", VarcharType), field("n", JSONType)), want: ""},
		{name: "a list to itself", v: tags, from: ListOf(BigIntType), to: ListOf(BigIntType), want: "[1,null]"},
		{name: "a list of another type", v: tags, from: ListOf(BigIntType), to: ListOf(DoubleType), want: ""},
		{name: "an empty list", v: List(nil).WithSource("[]"), from: ListOf(NullType), to: ListOf(BigIntType), want: "[]"},
		{name: "a list of objects", v: List([]Value{v}).WithSource("[" + text + "]"), from: ListOf(meta), to: ListOf(StructOf(field("owner", VarcharType), field("n", DoubleType), field("x", DateType))), want: "[" + text + "]"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Cast(c.v, c.from, c.to, nil)
			if err != nil {
				t.Fatal(err)
			}
			if src, _ := got.Source(); src != c.want {
				t.Errorf("source = %q, want %q", src, c.want)
			}
		})
	}
}

// Two fields that differ only in case are two fields, and each pairs up with the
// one of its own spelling. Only the case of ASCII letters is ignored.
func TestCast_fieldsThatDifferInCase(t *testing.T) {
	field := func(name string) Field { return Field{Name: name, Type: BigIntType} }
	from := StructOf(field("ID"), field("id"), field("É"))
	to := StructOf(field("id"), field("é"), field("Id"))
	got, err := Cast(Struct([]Value{BigInt(1), BigInt(2), BigInt(3)}), from, to, nil)
	if err != nil {
		t.Fatal(err)
	}
	if show(t, got, to) != "{'id': 2, 'é': NULL, 'Id': 1}" {
		t.Errorf("cast = %s", show(t, got, to))
	}
	joined, ok := MixType(from, to)
	if want := `STRUCT(ID BIGINT, id BIGINT, "É" BIGINT, "é" BIGINT)`; !ok || joined.String() != want {
		t.Errorf("MixType = %s, %v, want %s", joined, ok, want)
	}
}

// An object that is empty in every row is a STRUCT without fields (D-009). It
// converts as any other object does: to a STRUCT, each of whose fields is then
// NULL, and to nothing that no object converts to.
func TestCast_EmptyObject(t *testing.T) {
	empty := Struct(nil).WithSource("{}")
	for _, c := range []struct {
		to   Type
		want Value
	}{
		{StructOf(), empty},
		{StructOf(Field{Name: "a", Type: BigIntType}), Struct([]Value{Null}).WithSource("{}")},
	} {
		got, err := Cast(empty, StructOf(), c.to, nil)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("to %s: %#v, %v, want %#v", c.to, got, err, c.want)
		}
	}
	for _, to := range []Type{VarcharType, JSONType, BigIntType, BooleanType, DateType, ListOf(BigIntType)} {
		if err := CheckCast(StructOf(), to); err == nil {
			t.Errorf("to %s: no error, want one as for an object with a key", to)
		}
		if got, want := CheckCast(StructOf(), to) == nil, CheckCast(StructOf(Field{Name: "a", Type: BigIntType}), to) == nil; got != want {
			t.Errorf("to %s: converts = %t, and an object with a key = %t", to, got, want)
		}
	}
}
