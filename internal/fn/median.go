package fn

import (
	"math"
	"math/bits"
	"slices"

	"github.com/akira-toriyama/quern/internal/value"
)

// bindMedian binds the middle one of the sorted values. An even number of values
// has two in the middle. The median is then halfway between them for numbers and
// times, and the lower one for every other type.
func bindMedian(args []value.Type) (*Impl, error) {
	t, err := oneArgument("median", args)
	if err != nil {
		return nil, err
	}
	kind := t.Kind
	if kind == value.KindNull && t.NullInDuckDB {
		// The median of a "NULL" is a DOUBLE in DuckDB, as that of a column that
		// is null in every row. Any other NULL is a JSON or a VARCHAR there, or
		// nothing that DuckDB reads, and its median is one of the values, as a
		// min is: it keeps the type of the argument, a NULL that fits every
		// function (D-009 and D-010 in docs/duckdb-differences.md).
		kind = value.KindDouble
	}
	param, result := t, t
	var halfway func(a, b value.Value) value.Value
	switch kind {
	case value.KindInteger, value.KindBigInt, value.KindHugeInt, value.KindUHugeInt, value.KindDouble:
		param, result = value.DoubleType, value.DoubleType
		halfway = func(a, b value.Value) value.Value { return value.Double(halfwayDouble(a.Float64(), b.Float64())) }
	case value.KindDecimal:
		halfway = func(a, b value.Value) value.Value { return halfwayDecimal(a, b, t.Width) }
	case value.KindDate, value.KindTimestamp:
		// The dates stay dates until Result, because one outside the range of a
		// TIMESTAMP is an error only in the middle.
		result = value.TimestampType
		halfway = func(a, b value.Value) value.Value { return value.Timestamp(halfwayMicros(a.Int64(), b.Int64())) }
	case value.KindTimestampTZ:
		halfway = func(a, b value.Value) value.Value { return value.TimestampTZ(halfwayMicros(a.Int64(), b.Int64())) }
	case value.KindTime:
		halfway = func(a, b value.Value) value.Value { return value.Time(halfwayMicros(a.Int64(), b.Int64())) }
	}
	return &Impl{Params: []value.Type{param}, Result: result, Aggregate: func() Accumulator {
		return &median{param: param, result: result, halfway: halfway}
	}}, nil
}

type median struct {
	param, result value.Type
	// halfway returns the middle of two values of the type result, of which the
	// first is not above the second. It is nil for a type that has none.
	halfway func(a, b value.Value) value.Value
	vals    []value.Value
}

func (m *median) Step(args []value.Value) error {
	if !args[0].IsNull() {
		m.vals = append(m.vals, args[0])
	}
	return nil
}

func (m *median) Result() (value.Value, error) {
	n := len(m.vals)
	if n == 0 {
		return value.Null, nil
	}
	slices.SortStableFunc(m.vals, value.Compare)
	low := m.vals[(n-1)/2]
	if m.halfway == nil {
		// This is a value of the input, so of equal ones it is the first (D-006 in
		// docs/duckdb-differences.md).
		first, _ := slices.BinarySearchFunc(m.vals, low, value.Compare)
		return m.vals[first], nil
	}
	low, err := value.Cast(low, m.param, m.result, nil)
	if err != nil {
		return value.Null, err
	}
	if n%2 == 1 {
		// Without the text of the input: the form of a median must not depend on
		// whether the number of values is odd.
		return low.WithSource(""), nil
	}
	high, err := value.Cast(m.vals[n/2], m.param, m.result, nil)
	if err != nil {
		return value.Null, err
	}
	return m.halfway(low, high), nil
}

// The functions below round where DuckDB does (InterpolateOperator in
// src/function/scalar/operator/arithmetic.cpp).

// halfwayDouble is infinite only if a or b is, because it halves them first.
func halfwayDouble(a, b float64) float64 { return a*0.5 + b*0.5 }

// halfwayMicros rounds half a microsecond up. It does not know infinity, which
// is the number next to the limit of 64 bits: halfway from 2026 to infinity is
// the year 148136.
func halfwayMicros(a, b int64) int64 {
	distance := b - a
	if distance < 0 { // it needs more than 64 bits
		return int64(math.Round(halfwayDouble(float64(a), float64(b))))
	}
	return a + int64(math.Round(float64(distance)*0.5))
}

// halfwayDecimal drops half a unit of the last digit. Up to 18 digits, DuckDB
// calculates with the values as DOUBLE, so digits after the 15th can change:
// halfway from 999999999999999999 to itself is 1000000000000000000. Above that,
// only the distance between the two is a DOUBLE, if it fits in 128 bits.
func halfwayDecimal(a, b value.Value, width uint8) value.Value {
	aHi, aLo := a.Int128()
	bHi, bLo := b.Int128()
	x, y := int128Double(aHi, aLo), int128Double(bHi, bLo)
	distance := int128Sum{bHi, bLo}
	fits := distance.add(negate(aHi, aLo))
	var sum int128Sum
	switch {
	case width <= 18:
		sum.addDouble(x + (y-x)*0.5)
	case fits:
		sum.add(aHi, aLo)
		sum.addDouble(int128Double(distance.hi, distance.lo) * 0.5)
	default:
		sum.addDouble(halfwayDouble(x, y))
	}
	return value.Decimal(sum.hi, sum.lo, a.Scale())
}

func int128Double(hi int64, lo uint64) float64 {
	v, _ := value.Cast(value.HugeInt(hi, lo), value.HugeIntType, value.DoubleType, nil) // every HUGEINT converts
	return v.Float64()
}

func negate(hi int64, lo uint64) (int64, uint64) {
	low, borrow := bits.Sub64(0, lo, 0)
	high, _ := bits.Sub64(0, uint64(hi), borrow) // #nosec G115 -- two's complement reinterpretation
	return int64(high), low                      // #nosec G115 -- two's complement reinterpretation
}

// addDouble adds f without its fraction. f is inside the range of 128 bits.
func (s *int128Sum) addDouble(f float64) {
	const word = 1 << 64
	size := math.Abs(f)
	high := math.Floor(size / word)
	hi, lo := int64(high), uint64(size-high*word)
	if f < 0 {
		hi, lo = negate(hi, lo)
	}
	s.add(hi, lo)
}
