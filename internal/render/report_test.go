package render

import (
	"math"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/value"
)

// A number that a 64-bit float may not keep is counted, and shown with what the
// float makes of it. The Float of each case is what JSON.parse of Node 24 gives
// back for Written.
func TestReport_Imprecise(t *testing.T) {
	const most = 1 << 53
	cases := []struct {
		name string
		typ  value.Type
		v    value.Value
		// imprecise is whether the cell counts, and float what a 64-bit float
		// makes of the number, or "" when it keeps it.
		imprecise bool
		float     string
	}{
		{name: "2^53", typ: value.BigIntType, v: value.BigInt(most)},
		{name: "2^53 as a HUGEINT", typ: value.HugeIntType, v: value.HugeInt(0, most)},
		{name: "-2^53", typ: value.BigIntType, v: value.BigInt(-most)},
		{name: "2^53+1", typ: value.BigIntType, v: value.BigInt(most + 1), imprecise: true, float: "9007199254740992"},
		{name: "-2^53-1", typ: value.BigIntType, v: value.BigInt(-most - 1), imprecise: true, float: "-9007199254740992"},
		{name: "2^53+2, which a float keeps", typ: value.BigIntType, v: value.BigInt(most + 2), imprecise: true},
		{name: "2^60, which a float holds and prints otherwise", typ: value.BigIntType, v: value.BigInt(1 << 60), imprecise: true, float: "1152921504606847000"},
		{name: "a long HUGEINT", typ: value.HugeIntType, v: value.HugeInt(1, 0), imprecise: true, float: "18446744073709552000"},
		{name: "a long BIGNUM", typ: value.BigNumType, v: value.BigNum("1" + strings.Repeat("0", 399) + "1"), imprecise: true, float: "Infinity"},
		{name: "a decimal of 15 digits", typ: value.DecimalOf(15, 5), v: value.Decimal(0, 123456789012345, 5)},
		{name: "a decimal of 16 digits, which a float keeps", typ: value.DecimalOf(16, 6), v: value.Decimal(0, 1234567890123456, 6)},
		{name: "a decimal of 16 digits, which a float changes", typ: value.DecimalOf(16, 1), v: value.Decimal(0, 9007199254740993, 1), imprecise: true, float: "900719925474099.2"},
		{name: "a decimal of 19 digits", typ: value.DecimalOf(19, 6), v: value.Decimal(0, 1234567890123456789, 6), imprecise: true, float: "1234567890123.4568"},
		{name: "a long decimal with few digits", typ: value.DecimalOf(38, 20), v: value.Decimal(8, 2426047410323587072, 20)},
		{name: "a decimal with no fraction past 2^53", typ: value.DecimalOf(18, 1), v: value.Decimal(0, (most+1)*10, 1), imprecise: true, float: "9007199254740992"},
		{name: "a DOUBLE is a float already", typ: value.DoubleType, v: value.Double(1e300)},
		{name: "1/3", typ: value.DoubleType, v: value.Double(1.0 / 3)},
		{name: "1/3 in JSON", typ: value.JSONType, v: value.JSON(`{"ratio":0.3333333333333333}`)},
		{name: "0.1 written with 17 digits", typ: value.JSONType, v: value.JSON("0.10000000000000001")},
		{name: "0.1 written with 20 decimals", typ: value.JSONType, v: value.JSON("0.10000000000000000555")},
		{name: "a DOUBLE of the input with more digits", typ: value.DoubleType, v: value.Double(most).WithSource("9007199254740993"), imprecise: true, float: "9007199254740992"},
		{name: "a DOUBLE of the input past the largest float", typ: value.DoubleType, v: value.Double(math.Inf(1)).WithSource("1e400"), imprecise: true, float: "Infinity"},
		{name: "a DOUBLE of the input", typ: value.DoubleType, v: value.Double(12.5).WithSource("12.50")},
		{name: "in a list of the input", typ: value.ListOf(value.DoubleType), v: value.List([]value.Value{value.Double(most)}).WithSource("[9007199254740993]"), imprecise: true, float: "9007199254740992"},
		{name: "a string of digits", typ: value.VarcharType, v: value.Varchar("9007199254740993")},
		{name: "in JSON", typ: value.JSONType, v: value.JSON(`{"9007199254740993":["9007199254740993",9007199254740993]}`), imprecise: true, float: "9007199254740992"},
		{name: "JSON without one", typ: value.JSONType, v: value.JSON(`{"9007199254740993":["9007199254740993",1e22,-0.0e5]}`)},
		{name: "JSON past the largest float", typ: value.JSONType, v: value.JSON("-1e400"), imprecise: true, float: "-Infinity"},
		{name: "JSON below the smallest float", typ: value.JSONType, v: value.JSON("1e-400"), imprecise: true, float: "0"},
		{name: "JSON with an exponent and many digits", typ: value.JSONType, v: value.JSON("1.23456789012345678e+30"), imprecise: true, float: "1.2345678901234568e+30"},
		{name: "a value of a MAP", typ: value.MapOf(value.BigIntType, value.BigIntType), v: value.Map([]value.Value{value.BigInt(1), value.BigInt(most + 1)}), imprecise: true, float: "9007199254740992"},
		{name: "a key of a MAP is a string", typ: value.MapOf(value.BigIntType, value.BigIntType), v: value.Map([]value.Value{value.BigInt(most + 1), value.BigInt(1)})},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tab := table(c.typ, c.v)
			text, got := render(t, JSON, tab)
			if (got.Imprecise.Count == 1) != c.imprecise {
				t.Errorf("Imprecise = %+v for %s, want a count: %v", got.Imprecise, text, c.imprecise)
			}
			switch {
			case c.float == "" && got.Rounded != nil:
				t.Errorf("Rounded = %+v, want nil", *got.Rounded)
			case c.float != "" && got.Rounded == nil:
				t.Errorf("Rounded = nil, want the float %s", c.float)
			case c.float != "":
				if r := *got.Rounded; r.Column != "v" || r.Float != c.float || !strings.Contains(text, r.Written) {
					t.Errorf("Rounded = %+v, want column v, a number in %s and the float %s", r, text, c.float)
				}
			}
			// TSV has numbers only in the cells that hold JSON.
			want := Report{}
			if isJSON(c.v) {
				want = got
			}
			_, inTSV := render(t, TSV, tab)
			checkReport(t, "TSV", inTSV, want)
		})
	}
}

// Each part counts cells, not values, and names its columns in the order of the
// table. TSV counts the cells that hold JSON.
func TestReport(t *testing.T) {
	inf, big := value.Double(math.Inf(1)), value.BigInt(1<<53+1)
	doubles, ints := value.ListOf(value.DoubleType), value.ListOf(value.BigIntType)
	long := make([]value.Value, 10)
	for i := range long {
		long[i] = big
	}
	tab := value.Table{
		Columns: []value.Field{{Name: "id", Type: value.BigIntType}, {Name: "ratio", Type: value.DoubleType}, {Name: "ratios", Type: doubles}, {Name: "ids", Type: ints}},
		Rows: [][]value.Value{
			{value.BigInt(1<<53 + 2), nan, value.List([]value.Value{nan, inf, value.Double(1.5)}), value.List([]value.Value{big, big})},
			{value.BigInt(1), value.Double(1.5), value.List([]value.Value{value.Double(1.5)}), value.List(long)},
			{value.Null, inf, value.Null, value.Null},
		},
	}
	nonFinite := Cells{Count: 3, Columns: []string{"ratio", "ratios"}}
	inLists := Cells{Count: 1, Columns: []string{"ratios"}}
	cut := Cells{Count: 1, Columns: []string{"ids"}}
	rounded := &Rounded{Column: "ids", Written: "9007199254740993", Float: "9007199254740992"}
	for _, c := range []struct {
		name  string
		write writer
		want  Report
	}{
		{name: "TSV", write: TSV, want: Report{NonFinite: inLists, Imprecise: Cells{Count: 2, Columns: []string{"ids"}}, Rounded: rounded}},
		{name: "ShortTSV", write: ShortTSV, want: Report{Clipped: cut, NonFinite: inLists, Imprecise: cut, Rounded: rounded}},
		{name: "JSON", write: JSON, want: Report{NonFinite: nonFinite, Imprecise: Cells{Count: 3, Columns: []string{"id", "ids"}}, Rounded: rounded}},
		{name: "ShortJSON, where a cut cell is a string", write: ShortJSON, want: Report{Clipped: cut, NonFinite: nonFinite, Imprecise: Cells{Count: 2, Columns: []string{"id", "ids"}}, Rounded: rounded}},
	} {
		t.Run(c.name, func(t *testing.T) {
			text, got := render(t, c.write, tab)
			checkReport(t, text, got, c.want)
		})
	}
}
