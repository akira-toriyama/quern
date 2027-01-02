package value

import (
	"cmp"
	"encoding/binary"
	"math"
	"strings"
)

// Compare orders two values of one type, as DuckDB 2.0.1 does: negative when a
// sorts before b, zero when they are the same value, positive after. The
// binder has brought both sides to one type (CompareType) before any value
// gets here; the result for two different kinds has no meaning, except for a
// HUGEINT and a DOUBLE, the two kinds of a KindNumber, which compare as numbers.
//
// It is a total order, so it has an answer where SQL's comparison has none:
//
//   - NULL is the same as NULL and after every other value. That is how
//     DuckDB treats a NULL inside a LIST or a STRUCT, and how IS NOT DISTINCT
//     FROM, GROUP BY and DISTINCT treat any NULL.
//   - NaN is the same as NaN and after every other DOUBLE, and -0 is 0.
//   - A VARCHAR compares by its bytes: 'B' is before 'a'.
//   - A LIST compares entry by entry, and a shorter list that starts the
//     longer one is before it. A STRUCT compares field by field.
//
// It differs from DuckDB for a JSON, the type of a column that mixes types:
// the kind of the value comes first and then the value (D-013 in
// docs/duckdb-differences.md). DuckDB compares the text.
func Compare(a, b Value) int {
	if a.kind == KindNull || b.kind == KindNull {
		return cmp.Compare(btoi(a.kind == KindNull), btoi(b.kind == KindNull))
	}
	if a.kind != b.kind {
		return compareNumbers(a, b)
	}
	switch a.kind {
	case KindBoolean, KindUHugeInt, KindUUID:
		ah, al := a.Uint128()
		bh, bl := b.Uint128()
		return cmp.Or(cmp.Compare(ah, bh), cmp.Compare(al, bl))
	case KindInteger, KindBigInt, KindHugeInt, KindDate, KindTime, KindTimestamp, KindTimestampTZ:
		return cmp.Or(cmp.Compare(a.hi, b.hi), cmp.Compare(a.lo, b.lo))
	case KindDecimal:
		if a.scale == b.scale {
			return cmp.Or(cmp.Compare(a.hi, b.hi), cmp.Compare(a.lo, b.lo))
		}
		scale := max(a.scale, b.scale)
		x := a.integer()
		y := b.integer()
		return x.Mul(x, pow10(int(scale-a.scale))).Cmp(y.Mul(y, pow10(int(scale-b.scale))))
	case KindBigNum:
		return a.integer().Cmp(b.integer())
	case KindDouble:
		x, y := a.Float64(), b.Float64()
		if math.IsNaN(x) || math.IsNaN(y) {
			return cmp.Compare(btoi(math.IsNaN(x)), btoi(math.IsNaN(y)))
		}
		return cmp.Compare(x, y)
	case KindVarchar, KindDocument:
		return strings.Compare(a.text, b.text)
	case KindJSON:
		return compareJSON(a.text, b.text)
	case KindList, KindStruct, KindMap:
		for i := 0; i < len(a.elems) && i < len(b.elems); i++ {
			if c := Compare(a.elems[i], b.elems[i]); c != 0 {
				return c
			}
		}
		return cmp.Compare(len(a.elems), len(b.elems))
	}
	return 0
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Order is Compare as ORDER BY applies it to one key. desc turns the order of
// the values around, NULLs inside a LIST or a STRUCT included. A NULL key
// itself goes where nullsFirst says and desc does not move it: DuckDB's
// default is last, ascending or descending.
func Order(a, b Value, desc, nullsFirst bool) int {
	if a.kind == KindNull || b.kind == KindNull {
		c := cmp.Compare(btoi(a.kind == KindNull), btoi(b.kind == KindNull))
		if nullsFirst {
			return -c
		}
		return c
	}
	if desc {
		return Compare(b, a)
	}
	return Compare(a, b)
}

// The comparisons of SQL, over two values of one type. Each returns a BOOLEAN,
// or NULL when either side is NULL. A NULL inside a LIST or a STRUCT does not
// make the result NULL: it compares as Compare says.

// Eq is a = b.
func Eq(a, b Value) Value { return compared(a, b, func(c int) bool { return c == 0 }) }

// Ne is a <> b.
func Ne(a, b Value) Value { return compared(a, b, func(c int) bool { return c != 0 }) }

// Lt is a < b.
func Lt(a, b Value) Value { return compared(a, b, func(c int) bool { return c < 0 }) }

// Le is a <= b.
func Le(a, b Value) Value { return compared(a, b, func(c int) bool { return c <= 0 }) }

// Gt is a > b.
func Gt(a, b Value) Value { return compared(a, b, func(c int) bool { return c > 0 }) }

// Ge is a >= b.
func Ge(a, b Value) Value { return compared(a, b, func(c int) bool { return c >= 0 }) }

func compared(a, b Value, holds func(int) bool) Value {
	if a.kind == KindNull || b.kind == KindNull {
		return Null
	}
	return Boolean(holds(Compare(a, b)))
}

// Distinct is a IS DISTINCT FROM b, which is never NULL: two NULLs are not
// distinct, and a NULL is distinct from every other value.
func Distinct(a, b Value) Value { return Boolean(Compare(a, b) != 0) }

// NotDistinct is a IS NOT DISTINCT FROM b.
func NotDistinct(a, b Value) Value { return Boolean(Compare(a, b) == 0) }

// The connectives of SQL's three-valued logic, over BOOLEAN values and NULL.

// And is a AND b: false when either side is false, else NULL when either is
// NULL.
func And(a, b Value) Value {
	switch {
	case a.kind == KindBoolean && !a.Bool(), b.kind == KindBoolean && !b.Bool():
		return Boolean(false)
	case a.kind == KindNull || b.kind == KindNull:
		return Null
	}
	return Boolean(true)
}

// Or is a OR b: true when either side is true, else NULL when either is NULL.
func Or(a, b Value) Value {
	switch {
	case a.kind == KindBoolean && a.Bool(), b.kind == KindBoolean && b.Bool():
		return Boolean(true)
	case a.kind == KindNull || b.kind == KindNull:
		return Null
	}
	return Boolean(false)
}

// Not is NOT a: NULL for NULL.
func Not(a Value) Value {
	if a.kind == KindNull {
		return Null
	}
	return Boolean(!a.Bool())
}

// AppendKey appends to dst a key that two values of one type share exactly
// when Compare says they are the same value. GROUP BY and DISTINCT use it as
// the key of a group: NULL has a key of its own, NaN has one key, and -0 has
// the key of 0. The key has no order.
func (v Value) AppendKey(dst []byte) []byte {
	dst = append(dst, byte(v.kind))
	switch v.kind {
	case KindNull:
	case KindDouble:
		f := v.Float64()
		switch {
		case math.IsNaN(f):
			f = math.NaN()
		case f == 0:
			f = 0
		}
		dst = binary.BigEndian.AppendUint64(dst, math.Float64bits(f))
	case KindDecimal:
		// Two DECIMALs of one type have one scale. The key is still that of
		// the number at any scale: 1.50 and 1.5 share it.
		text := decimalText(v.hi, v.lo, v.scale)
		if v.scale > 0 {
			text = strings.TrimSuffix(strings.TrimRight(text, "0"), ".")
		}
		dst = appendBytes(dst, []byte(text))
	case KindBigNum:
		dst = appendBytes(dst, []byte(v.integer().String()))
	case KindVarchar, KindDocument:
		dst = appendBytes(dst, []byte(v.text))
	case KindJSON:
		dst = appendJSONKey(dst, v.text)
	case KindList, KindStruct, KindMap:
		dst = binary.BigEndian.AppendUint64(dst, uint64(len(v.elems))) // #nosec G115 -- a length is not negative
		for _, e := range v.elems {
			dst = e.AppendKey(dst)
		}
	default:
		hi, lo := v.Uint128()
		dst = binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint64(dst, hi), lo)
	}
	return dst
}

// appendBytes appends b with its length in front, so that a key cannot run
// into the next one.
func appendBytes(dst, b []byte) []byte {
	return append(binary.BigEndian.AppendUint64(dst, uint64(len(b))), b...) // #nosec G115 -- a length is not negative
}
