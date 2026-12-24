package value

import (
	"errors"
	"math"
	"math/big"
	"strconv"
	"strings"
)

var (
	bigOne     = big.NewInt(1)
	bigTen     = big.NewInt(10)
	twoTo64    = new(big.Int).Lsh(bigOne, 64)
	twoTo128   = new(big.Int).Lsh(bigOne, 128)
	minInt128  = new(big.Int).Neg(new(big.Int).Lsh(bigOne, 127))
	maxInt128  = new(big.Int).Sub(new(big.Int).Lsh(bigOne, 127), bigOne)
	maxUint128 = new(big.Int).Sub(twoTo128, bigOne)
)

// maxDecimalWidth is the most digits a DECIMAL holds.
const maxDecimalWidth = 38

// integer returns the number an integer kind holds, or the unscaled number of
// a DECIMAL.
func (v Value) integer() *big.Int {
	switch v.kind {
	case KindBigNum:
		n, _ := new(big.Int).SetString(v.text, 10)
		return n
	case KindUHugeInt:
		hi, lo := v.Uint128()
		n := new(big.Int).SetUint64(hi)
		return n.Add(n.Lsh(n, 64), new(big.Int).SetUint64(lo))
	}
	if v.fitsInt64() {
		return big.NewInt(v.Int64())
	}
	n := big.NewInt(v.hi)
	return n.Add(n.Lsh(n, 64), new(big.Int).SetUint64(v.lo))
}

// fitsInt64 reports whether a signed 128-bit payload is the sign extension of
// its low word.
func (v Value) fitsInt64() bool {
	return v.hi == int64(v.lo)>>63 // #nosec G115 -- two's complement reinterpretation
}

// words splits n, which is in [-2^127, 2^128), into the two words of its
// 128-bit two's complement form.
func words(n *big.Int) (hi int64, lo uint64) {
	if n.IsInt64() {
		return n.Int64() >> 63, uint64(n.Int64()) // #nosec G115 -- two's complement reinterpretation
	}
	m := n
	if n.Sign() < 0 {
		m = new(big.Int).Add(n, twoTo128)
	}
	q, r := new(big.Int).QuoRem(m, twoTo64, new(big.Int))
	return int64(q.Uint64()), r.Uint64() // #nosec G115 -- two's complement reinterpretation
}

// integerOf returns n as an integer of kind k, and false when n is outside
// the range of k.
func integerOf(k Kind, n *big.Int) (Value, bool) {
	switch k {
	case KindInteger:
		if !n.IsInt64() || n.Int64() < math.MinInt32 || n.Int64() > math.MaxInt32 {
			return Null, false
		}
	case KindBigInt:
		if !n.IsInt64() {
			return Null, false
		}
	case KindHugeInt:
		if n.Cmp(minInt128) < 0 || n.Cmp(maxInt128) > 0 {
			return Null, false
		}
	case KindUHugeInt:
		if n.Sign() < 0 || n.Cmp(maxUint128) > 0 {
			return Null, false
		}
	case KindBigNum:
		return BigNum(n.String()), true
	default:
		return Null, false
	}
	hi, lo := words(n)
	return Value{kind: k, hi: hi, lo: lo}, true
}

// decimalOf returns the DECIMAL with the unscaled number n, and false when n
// has more than width digits.
func decimalOf(n *big.Int, width, scale uint8) (Value, bool) {
	if new(big.Int).Abs(n).Cmp(pow10(int(width))) >= 0 {
		return Null, false
	}
	hi, lo := words(n)
	return Decimal(hi, lo, scale), true
}

func pow10(n int) *big.Int {
	return new(big.Int).Exp(bigTen, big.NewInt(int64(n)), nil)
}

// dropDigits returns n without its last places digits, rounded half away from
// zero.
func dropDigits(n *big.Int, places int) *big.Int {
	power := pow10(places)
	half := new(big.Int).Quo(power, big.NewInt(2))
	if n.Sign() < 0 {
		half.Neg(half)
	}
	return half.Quo(half.Add(half, n), power)
}

// isIntegerKind reports whether k is one of the fixed-size integers.
func isIntegerKind(k Kind) bool {
	return k == KindInteger || k == KindBigInt || k == KindHugeInt || k == KindUHugeInt
}

// literalKinds are the types DuckDB tries for an integer literal, in order:
// the first one that holds the number is its type.
var literalKinds = [...]Kind{KindInteger, KindBigInt, KindHugeInt, KindUHugeInt, KindBigNum}

// NumberLiteral returns the value and the type of a number as the query wrote
// it, without a sign: `-1` is NegateLiteral of the literal 1. It reports false
// for text that is not a number.
//
// An integer has the first of INTEGER, BIGINT, HUGEINT, UHUGEINT and BIGNUM
// that holds it. A number with a point is a DECIMAL whose width counts every
// digit written, leading zeros too (00.5 is a DECIMAL(3,1)); past 38 digits it
// is a DOUBLE. A number with an exponent is a DOUBLE.
func NumberLiteral(text string) (Value, Type, bool) {
	digits := strings.ReplaceAll(text, "_", "")
	whole, frac, point := strings.Cut(digits, ".")
	if strings.ContainsAny(digits, "eE") || len(whole)+len(frac) > maxDecimalWidth && point {
		f, err := strconv.ParseFloat(digits, 64)
		// Out of range is not an error: 1e400 is Infinity, as in DuckDB.
		if err != nil && !errors.Is(err, strconv.ErrRange) {
			return Null, NullType, false
		}
		return Double(f), DoubleType, true
	}
	if whole+frac == "" || !allDigits(whole) || !allDigits(frac) {
		return Null, NullType, false
	}
	n, _ := new(big.Int).SetString(whole+frac, 10)
	if point {
		width, scale := uint8(len(whole)+len(frac)), uint8(len(frac)) // #nosec G115 -- at most 38
		hi, lo := words(n)
		return Decimal(hi, lo, scale), DecimalOf(width, scale), true
	}
	for _, k := range literalKinds {
		if v, ok := integerOf(k, n); ok {
			return v, Type{Kind: k}, true
		}
	}
	return Null, NullType, false
}

// NegateLiteral returns the literal -v, for v and t as NumberLiteral returned
// them. DuckDB reads the sign and the digits as one number, and types it by
// what the digits alone would be: -2147483648 fits an INTEGER and is a BIGINT,
// because 2147483648 is one. A negative number past HUGEINT is a BIGNUM.
func NegateLiteral(v Value, t Type) (Value, Type) {
	switch t.Kind {
	case KindDouble:
		return Double(-v.Float64()), t
	case KindDecimal:
		hi, lo := words(new(big.Int).Neg(v.integer()))
		return Decimal(hi, lo, v.scale), t
	}
	n := new(big.Int).Neg(v.integer())
	kinds := literalKinds[1:]
	if t.Kind == KindInteger {
		kinds = literalKinds[:]
	}
	for _, k := range kinds {
		if k == KindUHugeInt {
			continue
		}
		if neg, ok := integerOf(k, n); ok {
			return neg, Type{Kind: k}
		}
	}
	return Null, NullType
}

func allDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// toDouble converts an integer, a DECIMAL or a BIGNUM to the DOUBLE that
// DuckDB's cast gives: the nearest one, except for a BIGNUM (bigNumDouble).
func (v Value) toDouble() float64 {
	switch v.kind {
	case KindDecimal:
		f, _ := strconv.ParseFloat(decimalText(v.hi, v.lo, v.scale), 64)
		return f
	case KindBigNum:
		return bigNumDouble(v.integer())
	}
	f, _ := new(big.Float).SetInt(v.integer()).Float64()
	return f
}

// toNumber converts a number or a BOOLEAN to a value of KindNumber: a HUGEINT
// if it is a whole number in the range of one, and otherwise a DOUBLE. So two
// equal numbers are of one kind, and AppendKey gives them one key.
func (v Value) toNumber() Value {
	switch v.kind {
	case KindDouble:
		return Double(v.Float64()).wholeOrDouble()
	case KindBoolean:
		return HugeInt(0, v.lo)
	case KindDecimal:
		whole, rest := new(big.Int).QuoRem(v.integer(), pow10(int(v.scale)), new(big.Int))
		if rest.Sign() != 0 {
			return Double(v.toDouble()).wholeOrDouble()
		}
		n, _ := integerOf(KindHugeInt, whole) // 38 digits always fit
		return n
	}
	if n, ok := integerOf(KindHugeInt, v.integer()); ok {
		return n
	}
	// Not toDouble, which adds a BIGNUM up as DuckDB does: the same digits in a
	// JSON are the nearest DOUBLE.
	f, _ := new(big.Float).SetInt(v.integer()).Float64()
	return Double(f).wholeOrDouble()
}

// wholeAndDecimal reports whether t is the KindNumber in which a HUGEINT is
// compared with a DECIMAL.
func wholeAndDecimal(t Type) bool {
	return t.Kind == KindNumber && t.Elem != nil && t.Elem.Kind == KindHugeInt
}

// toWideDecimal converts a HUGEINT or a DECIMAL to a value of the KindNumber
// that wholeAndDecimal names: a DECIMAL as it is, and a HUGEINT as a DECIMAL
// with no digit after the point. Such a value may have 39 digits, which no
// DECIMAL type holds. Compare orders two of them by the numbers they are, at any
// scale.
func (v Value) toWideDecimal() Value {
	if v.kind == KindHugeInt {
		return Decimal(v.hi, v.lo, 0)
	}
	return v
}

// wholeOrDouble returns the HUGEINT that is the same number as v, a HUGEINT or
// a DOUBLE, and v itself if there is none.
func (v Value) wholeOrDouble() Value {
	f := v.Float64()
	if v.kind != KindDouble || math.IsNaN(f) || math.IsInf(f, 0) || f != math.Trunc(f) {
		return v
	}
	whole, _ := big.NewFloat(f).Int(nil)
	if n, ok := integerOf(KindHugeInt, whole); ok {
		return n
	}
	return v
}

// compareNumbers orders two values that are each a HUGEINT or a DOUBLE by the
// numbers they hold, without rounding either: 2^53 + 1 is above the DOUBLE
// 2^53. NaN is the same as NaN and after every other number.
func compareNumbers(a, b Value) int {
	if a.kind == b.kind {
		return Compare(a, b)
	}
	if a.kind == KindDouble {
		return -compareNumbers(b, a)
	}
	f := b.Float64()
	if math.IsNaN(f) {
		return -1
	}
	return new(big.Float).SetInt(a.integer()).Cmp(big.NewFloat(f))
}

// bigNumDouble adds the bytes of n from the lowest up, each times its power
// of 256, as DuckDB does. Every step rounds, so the sum is not always the
// nearest double: 2^64 + 2^63 + 5121 comes out one step above it. Past the
// range of a DOUBLE it is an infinity, or NaN when a byte that high is zero.
func bigNumDouble(n *big.Int) float64 {
	bytes := new(big.Int).Abs(n).Bytes()
	f := 0.0
	for i := range bytes {
		f += float64(bytes[len(bytes)-1-i]) * math.Pow(256, float64(i))
	}
	if n.Sign() < 0 {
		return -f
	}
	return f
}
