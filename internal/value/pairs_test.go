package value

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

// pairView gives each operand of TestPairs as a column of one row, so that a
// column and not a constant meets the rules. The last three operands are the
// literals themselves.
const pairView = `create view t as select null as n, true as b, 1::INTEGER as i4, 1::BIGINT as i8, ` +
	`1::HUGEINT as i16, 1::UHUGEINT as u16, 1::BIGNUM as bn, 1.5::DOUBLE as f8, 1.5::DECIMAL(2,1) as d, ` +
	`'1'::VARCHAR as s, DATE '2026-12-16' as dt, TIME '17:10:00' as tm, TIMESTAMP '2026-12-16 17:10:00' as ts, ` +
	`TIMESTAMPTZ '2026-12-16 17:10:00+09' as tz, '550e8400-e29b-41d4-a716-446655440000'::UUID as u, ` +
	`['x'] as l, {'a': 'x'} as st, MAP {'k': 'x'} as m, '{"a":1}'::JSON as j`

type operand struct {
	sql string
	typ Type
	val Value
}

func pairOperands(t *testing.T) []operand {
	utc := zoneNamed(t, "")
	return []operand{
		{"n", NullType, Null},
		{"b", BooleanType, Boolean(true)},
		{"i4", IntegerType, Integer(1)},
		{"i8", BigIntType, BigInt(1)},
		{"i16", HugeIntType, HugeInt(0, 1)},
		{"u16", UHugeIntType, UHugeInt(0, 1)},
		{"bn", BigNumType, BigNum("1")},
		{"f8", DoubleType, Double(1.5)},
		{"d", DecimalOf(2, 1), Decimal(0, 15, 1)},
		{"s", VarcharType, Varchar("1")},
		{"dt", DateType, fromString(t, "2026-12-16", DateType, utc)},
		{"tm", TimeType, fromString(t, "17:10:00", TimeType, utc)},
		{"ts", TimestampType, fromString(t, "2026-12-16 17:10:00", TimestampType, utc)},
		{"tz", TimestampTZType, fromString(t, "2026-12-16 17:10:00+09", TimestampTZType, utc)},
		{"u", UUIDType, fromString(t, "550e8400-e29b-41d4-a716-446655440000", UUIDType, utc)},
		{"l", ListOf(VarcharType), List([]Value{Varchar("x")})},
		{"st", StructOf(Field{Name: "a", Type: VarcharType}), Struct([]Value{Varchar("x")})},
		{"m", MapOf(VarcharType, VarcharType), Map([]Value{Varchar("k"), Varchar("x")})},
		{"j", JSONType, JSON(`{"a":1}`)},
		{"1", IntegerType, Integer(1)},
		{"'x'", StringLiteralType, Varchar("x")},
		{"null", NullType, Null},
	}
}

// pairGaps are the pairs where quern knowingly answers something else than
// DuckDB, with quern's answer. In the first two, DuckDB gives an integer literal
// that fits the type of a UHUGEINT beside it, and MixType does not know a
// literal from a column (the comment at the top of rules.go). In the others, a
// JSON is a VARCHAR beside a string and a number beside a BIGNUM (D-013 in
// docs/duckdb-differences.md).
var pairGaps = map[string]string{
	"mix 1, u16": "BIGINT",
	"mix u16, 1": "BIGINT",

	"mix s, j": "VARCHAR", "mix j, s": "VARCHAR", "mix 'x', j": "VARCHAR", "mix j, 'x'": "VARCHAR",
	"j = 'x'": "false", "'x' = j": "false", "j < 'x'": "false", "'x' < j": "true",
	"bn = j": failed, "j = bn": failed, "bn < j": failed, "j < bn": failed,
}

// TestPairs holds MixType, CompareType, CheckCast, Cast and the comparisons
// against DuckDB for every ordered pair of kinds. The query behind a cell of
// pairAnswers is one of
//
//	select typeof(coalesce(x, y)) from t
//	select (x = y)::VARCHAR from t
//	select (x < y)::VARCHAR from t
//
// over pairView, with the operands' SQL for x and y.
func TestPairs(t *testing.T) {
	ops := pairOperands(t)
	if len(pairAnswers) != len(ops) {
		t.Fatalf("pairAnswers has %d rows for %d operands", len(pairAnswers), len(ops))
	}
	notYet := map[string]bool{}
	for i, x := range ops {
		answers := pairAnswers[i]
		if answers.x != x.sql {
			t.Fatalf("row %d of pairAnswers is for %s, want %s", i, answers.x, x.sql)
		}
		mix, eq, lt := strings.Split(answers.mix, "|"), strings.Split(answers.eq, "|"), strings.Split(answers.lt, "|")
		for j, y := range ops {
			check := func(name, sql, got, duckdb string) {
				t.Helper()
				reference(t, "", pairView, sql, duckdb)
				want := duckdb
				if gap, ok := pairGaps[name]; ok {
					want = gap
				}
				if got == "unsupported" {
					notYet[min(x.sql, y.sql)+" with "+max(x.sql, y.sql)] = true
					return
				}
				if got != want {
					t.Errorf("%s: got %s, want %s (%s)", name, got, want, sql)
				}
			}

			got := "Binder Error"
			if typ, ok := MixType(x.typ, y.typ); ok {
				got = typ.String()
			}
			check("mix "+x.sql+", "+y.sql, "select typeof(coalesce("+x.sql+", "+y.sql+")) from t", got, mix[j])
			check(x.sql+" = "+y.sql, "select ("+x.sql+" = "+y.sql+")::VARCHAR from t", comparePair(t, x, y, false), eq[j])
			check(x.sql+" < "+y.sql, "select ("+x.sql+" < "+y.sql+")::VARCHAR from t", comparePair(t, x, y, true), lt[j])
		}
	}
	got := slices.Sorted(maps.Keys(notYet))
	if !slices.Equal(got, pairsNotYet) {
		t.Errorf("the pairs quern does not compare yet changed:\n%s", strings.Join(got, "\n"))
	}
}

// comparePair is what the binder and the executor do for `x = y` or `x < y`:
// find the type, cast both sides, compare.
func comparePair(t *testing.T, x, y operand, ordering bool) string {
	t.Helper()
	typ, ok := CompareType(x.typ, y.typ, ordering)
	if !ok {
		return "Binder Error"
	}
	var sides [2]Value
	for _, side := range []operand{x, y} {
		// The binder stops at a conversion that only quern lacks. Cast reports
		// the others.
		if err := CheckCast(side.typ, typ); err != nil && errorClass(t, err) == "unsupported" {
			return "unsupported"
		}
	}
	for i, side := range []operand{x, y} {
		v, err := Cast(side.val, side.typ, typ, zoneNamed(t, ""))
		if err != nil {
			return errorClass(t, err)
		}
		sides[i] = v
	}
	if ordering {
		return Lt(sides[0], sides[1]).Text()
	}
	return Eq(sides[0], sides[1]).Text()
}

// pairsNotYet lists the pairs of TestPairs that DuckDB compares, or refuses
// for the values at hand, and quern refuses as not supported yet. They are
// three conversions that Cast lacks: from a LIST, a STRUCT or a MAP to JSON,
// from a string to one of the three, and from a STRUCT to a MAP. A conversion
// added to Cast takes its pairs out of here.
var pairsNotYet = []string{
	"'x' with l", "'x' with m", "'x' with st",
	"j with l", "j with m", "j with st",
	"l with s", "m with s", "m with st", "s with st",
}
