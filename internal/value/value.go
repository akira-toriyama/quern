package value

import (
	"math"
	"math/big"
	"strconv"
	"strings"
)

// Value is one SQL datum. The zero Value is NULL, so a row made with make
// starts as all NULL and a JSON key that a row lacks needs no assignment.
//
// A Value carries its Kind and its payload, not its full Type: the names of a
// STRUCT's fields and the element type of an empty LIST live only in the Type.
// Code that prints or compares nested values walks the Type beside the Value.
//
// The payload of each kind:
//
//	BOOLEAN                       lo is 0 or 1
//	INTEGER, BIGINT, HUGEINT      hi:lo is the number, two's complement, sign-extended
//	UHUGEINT                      hi:lo is the number, unsigned
//	BIGNUM                        text holds the decimal digits, with "-" when negative
//	DOUBLE                        lo holds the IEEE 754 bits
//	DECIMAL                       hi:lo is the unscaled number, signed; scale says where the point is
//	VARCHAR                       text
//	DATE                          hi:lo is the days since 1970-01-01
//	TIME                          hi:lo is the microseconds since midnight
//	TIMESTAMP, TIMESTAMPTZ        hi:lo is the microseconds since 1970-01-01 00:00:00 UTC
//	UUID                          hi:lo is the 128 bits, big-endian
//	LIST                          elems are the elements
//	STRUCT                        elems are the field values, in the Type's field order
//	MAP                           elems are key, value, key, value, … in entry order
//	JSON                          text is the JSON, on one line
//
// A value of any kind but VARCHAR, JSON and BIGNUM can also keep the text it
// was read from (WithSource); text holds it.
type Value struct {
	kind  Kind
	scale uint8
	hi    int64
	lo    uint64
	text  string
	elems []Value
}

// The two NULLs of the input. They are one value to every operation but one: the
// JSON functions skip a key that is not there (D-031 in
// docs/duckdb-differences.md). Only IsMissing tells the two apart.
//
// A STRUCT that a query makes has every one of its keys, so a NULL in it has to be
// JSONNull.
var (
	// Null is SQL NULL: the zero Value. In a row of the input or a STRUCT of it,
	// it is the NULL of a key that is not there.
	Null Value
	// JSONNull is the NULL of a key whose value is null.
	JSONNull = Null.WithSource("null")
)

func signed(k Kind, n int64) Value {
	return Value{kind: k, hi: n >> 63, lo: uint64(n)} // #nosec G115 -- two's complement reinterpretation
}

// Boolean returns a BOOLEAN.
func Boolean(b bool) Value {
	if b {
		return Value{kind: KindBoolean, lo: 1}
	}
	return Value{kind: KindBoolean}
}

// Integer returns an INTEGER.
func Integer(n int32) Value { return signed(KindInteger, int64(n)) }

// BigInt returns a BIGINT.
func BigInt(n int64) Value { return signed(KindBigInt, n) }

// HugeInt returns the HUGEINT hi*2^64 + lo.
func HugeInt(hi int64, lo uint64) Value { return Value{kind: KindHugeInt, hi: hi, lo: lo} }

// UHugeInt returns the UHUGEINT hi*2^64 + lo.
func UHugeInt(hi, lo uint64) Value {
	return Value{kind: KindUHugeInt, hi: int64(hi), lo: lo} // #nosec G115 -- the kind says the bits are unsigned
}

// BigNum returns a BIGNUM from its decimal digits.
func BigNum(digits string) Value { return Value{kind: KindBigNum, text: digits} }

// Double returns a DOUBLE.
func Double(f float64) Value { return Value{kind: KindDouble, lo: math.Float64bits(f)} }

// Decimal returns the DECIMAL whose unscaled number is hi*2^64 + lo: with
// scale 2, the unscaled 1234 is 12.34.
func Decimal(hi int64, lo uint64, scale uint8) Value {
	return Value{kind: KindDecimal, scale: scale, hi: hi, lo: lo}
}

// Varchar returns a VARCHAR.
func Varchar(s string) Value { return Value{kind: KindVarchar, text: s} }

// Date returns the DATE that many days after 1970-01-01.
func Date(days int32) Value { return signed(KindDate, int64(days)) }

// Time returns the TIME that many microseconds after midnight.
func Time(micros int64) Value { return signed(KindTime, micros) }

// Timestamp returns the TIMESTAMP that many microseconds after the epoch.
func Timestamp(micros int64) Value { return signed(KindTimestamp, micros) }

// TimestampTZ returns the instant that many microseconds after the epoch.
func TimestampTZ(micros int64) Value { return signed(KindTimestampTZ, micros) }

// UUID returns the UUID whose first eight bytes are hi and last eight are lo.
func UUID(hi, lo uint64) Value {
	return Value{kind: KindUUID, hi: int64(hi), lo: lo} // #nosec G115 -- the kind says the bits are unsigned
}

// List returns a LIST of elems. The Value keeps the slice; the caller must not
// change it afterwards.
func List(elems []Value) Value { return Value{kind: KindList, elems: elems} }

// Struct returns a STRUCT whose field values are fields, in the order of the
// Type's fields. The Value keeps the slice.
func Struct(fields []Value) Value { return Value{kind: KindStruct, elems: fields} }

// Map returns a MAP from its entries: key, value, key, value, … The Value
// keeps the slice.
func Map(entries []Value) Value { return Value{kind: KindMap, elems: entries} }

// JSON returns a JSON value from its text, which must be valid JSON on one
// line. JSONText gives the text of a value of the input.
func JSON(text string) Value { return Value{kind: KindJSON, text: text} }

// Document returns a JSON that a query made (KindDocument) from its text: valid
// JSON with no space outside its strings, as DuckDB writes one.
func Document(text string) Value { return Value{kind: KindDocument, text: text} }

// WithSource returns v remembering the text it was read from. A value that
// passes through a query unchanged is printed as that text, so a timestamp keeps
// its offset, 12.50 its last digit, and an object its own keys in their order. A
// value a query computes has no source. s is
//
//   - for a kind that JSON has as a string, the characters of the string
//   - for a number, the number as it is written
//   - for a LIST, a STRUCT or a MAP, its JSON as JSONText returns it
//
// It has no effect on a kind whose payload is already text.
func (v Value) WithSource(s string) Value {
	if !v.textPayload() {
		v.text = s
	}
	return v
}

func (v Value) textPayload() bool {
	return v.kind == KindVarchar || v.kind == KindJSON || v.kind == KindBigNum || v.kind == KindDocument
}

// Kind is the kind of the value; KindNull for NULL.
func (v Value) Kind() Kind { return v.kind }

// IsNull reports whether v is NULL.
func (v Value) IsNull() bool { return v.kind == KindNull }

// IsMissing reports whether v is the NULL of a key that the input does not
// have, and not that of a null. It is a question about a value of the input:
// a NULL that a query computed answers true as well.
func (v Value) IsMissing() bool { return v.kind == KindNull && v.text == "" }

// Bool is the payload of a BOOLEAN.
func (v Value) Bool() bool { return v.lo != 0 }

// Int64 is the payload of an INTEGER, a BIGINT, a DATE, a TIME, a TIMESTAMP or
// a TIMESTAMPTZ.
func (v Value) Int64() int64 {
	return int64(v.lo) // #nosec G115 -- two's complement reinterpretation
}

// Int128 is the payload of a signed integer kind or the unscaled number of a
// DECIMAL: hi*2^64 + lo.
func (v Value) Int128() (hi int64, lo uint64) { return v.hi, v.lo }

// Uint128 is the payload of a UHUGEINT or a UUID.
func (v Value) Uint128() (hi, lo uint64) {
	return uint64(v.hi), v.lo // #nosec G115 -- the kind says the bits are unsigned
}

// Float64 is the payload of a DOUBLE.
func (v Value) Float64() float64 { return math.Float64frombits(v.lo) }

// Scale is the number of digits after the point of a DECIMAL.
func (v Value) Scale() uint8 { return v.scale }

// Str is the payload of a VARCHAR, the text of a JSON or the digits of a
// BIGNUM.
func (v Value) Str() string { return v.text }

// Source returns the text v was read from, when it kept one.
func (v Value) Source() (string, bool) {
	if v.textPayload() || v.text == "" {
		return "", false
	}
	return v.text, true
}

// Elems is the payload of a LIST, a STRUCT or a MAP, as the constructor took
// it. The caller must not change it.
func (v Value) Elems() []Value { return v.elems }

// Text returns a value as text: the text it was read from when it kept one,
// else the form DuckDB's CAST(v AS VARCHAR) gives a scalar. NULL is "NULL". A
// LIST, a STRUCT and a MAP without a source have no text, because their field
// names are in the Type: Text returns "" and the caller walks Elems.
//
// Two things need what Text does not have, and Cast to VARCHAR has both. A
// TIMESTAMPTZ without a source comes out in UTC, because the time zone of the
// query is in the Table. A DECIMAL whose type has no digit before the point
// comes out as 0.5 where DuckDB prints .5, because the width is in the Type.
func (v Value) Text() string {
	if src, ok := v.Source(); ok && !v.IsNull() {
		return src
	}
	switch v.kind {
	case KindNull:
		return "NULL"
	case KindBoolean:
		return strconv.FormatBool(v.Bool())
	case KindInteger, KindBigInt, KindHugeInt:
		return int128Text(v.hi, v.lo)
	case KindUHugeInt:
		hi, lo := v.Uint128()
		return uint128Text(hi, lo)
	case KindDecimal:
		return decimalText(v.hi, v.lo, v.scale)
	case KindVarchar, KindJSON, KindBigNum, KindDocument:
		return v.text
	case KindUUID:
		return uuidText(v.Uint128())
	case KindDouble:
		return doubleText(v.Float64())
	case KindDate:
		return dateText(v.Int64())
	case KindTime:
		return clockText(v.Int64())
	case KindTimestamp:
		return timestampText(v.Int64())
	case KindTimestampTZ:
		return timestampTZText(v.Int64(), nil)
	}
	return ""
}

func int128Text(hi int64, lo uint64) string {
	switch {
	case hi == 0:
		return strconv.FormatUint(lo, 10)
	case hi == -1 && lo>>63 == 1:
		return strconv.FormatInt(int64(lo), 10) // #nosec G115 -- fits: the top 65 bits are all ones
	}
	n := new(big.Int).Lsh(big.NewInt(hi), 64)
	return n.Add(n, new(big.Int).SetUint64(lo)).String()
}

func uint128Text(hi, lo uint64) string {
	if hi == 0 {
		return strconv.FormatUint(lo, 10)
	}
	n := new(big.Int).Lsh(new(big.Int).SetUint64(hi), 64)
	return n.Add(n, new(big.Int).SetUint64(lo)).String()
}

func decimalText(hi int64, lo uint64, scale uint8) string {
	digits := int128Text(hi, lo)
	if scale == 0 {
		return digits
	}
	sign := ""
	if digits[0] == '-' {
		sign, digits = "-", digits[1:]
	}
	// At least one digit stays before the point: 5 at scale 1 is 0.5.
	if pad := int(scale) + 1 - len(digits); pad > 0 {
		digits = strings.Repeat("0", pad) + digits
	}
	point := len(digits) - int(scale)
	return sign + digits[:point] + "." + digits[point:]
}

func uuidText(hi, lo uint64) string {
	const hex = "0123456789abcdef"
	var b [36]byte
	at := 0
	for i := range 16 {
		if i == 4 || i == 6 || i == 8 || i == 10 {
			b[at] = '-'
			at++
		}
		word, shift := hi, 56-8*i
		if i >= 8 {
			word, shift = lo, 56-8*(i-8)
		}
		octet := byte(word >> shift) // #nosec G115 -- the low 8 bits are the octet
		b[at], b[at+1] = hex[octet>>4], hex[octet&0x0f]
		at += 2
	}
	return string(b[:])
}
