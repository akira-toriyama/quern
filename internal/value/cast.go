package value

import (
	"encoding/json/jsontext"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/akira-toriyama/quern/internal/diag"
)

// castStatus says whether a conversion between two types exists.
type castStatus uint8

const (
	// castRefused: DuckDB refuses the conversion whatever the value is.
	castRefused castStatus = iota
	// castNone: DuckDB has no such conversion, and says so only when it meets a
	// value that is not NULL.
	castNone
	// castNotYet: DuckDB has the conversion, or may have, and Cast does not.
	castNotYet
	castOK
)

// CheckCast reports whether Cast converts a value of the type from to the
// type to. It returns nil when it does. Otherwise the error is a *diag.Error
// with no Span: type-mismatch when DuckDB has no such conversion either, and
// unsupported-syntax when only quern lacks it.
//
// The binder calls it for each cast it plans and stops at unsupported-syntax,
// before a row is read. It leaves type-mismatch to Cast: DuckDB fails only
// when a value that is not NULL has to be converted, so `repos = 3` over no
// rows is an empty result there, and stopping early would be a difference.
func CheckCast(from, to Type) error {
	switch castable(from, to) {
	case castOK:
		return nil
	case castNone, castRefused:
		return diag.Errorf(diag.TypeMismatch, "a %s cannot be converted to %s", from, to)
	}
	return diag.Errorf(diag.UnsupportedSyntax, "converting a %s to %s is not supported yet", from, to)
}

func castable(from, to Type) castStatus {
	if from.Kind == KindNull {
		return castOK
	}
	fromString := from.Kind == KindVarchar || from.Kind == KindStringLiteral
	switch to.Kind {
	case KindVarchar:
		switch from.Kind {
		case KindList, KindStruct, KindMap:
			return castNotYet
		}
		return castOK
	case KindBoolean:
		if fromString || from.Kind == KindBoolean || isIntegerKind(from.Kind) {
			return castOK
		}
	case KindInteger, KindBigInt, KindHugeInt, KindUHugeInt:
		if fromString || from.Kind == KindBoolean || isIntegerKind(from.Kind) {
			return castOK
		}
	case KindDouble:
		if fromString || from.Kind == KindBoolean || isNumeric(from.Kind) || from.Kind == KindBigNum {
			return castOK
		}
	case KindDecimal:
		if fromString || from.Kind == KindBoolean || isIntegerKind(from.Kind) || from.Kind == KindDecimal {
			return castOK
		}
	case KindBigNum:
		if fromString || isIntegerKind(from.Kind) || from.Kind == KindBigNum {
			return castOK
		}
	case KindDate, KindTime:
		if fromString || from.Kind == to.Kind {
			return castOK
		}
	case KindUUID:
		if fromString || from.Kind == KindUUID || from.Kind == KindUHugeInt {
			return castOK
		}
	case KindTimestamp:
		if fromString || from.Kind == KindTimestamp || from.Kind == KindDate {
			return castOK
		}
	case KindTimestampTZ:
		if fromString || from.Kind == KindTimestampTZ || from.Kind == KindTimestamp || from.Kind == KindDate {
			return castOK
		}
	case KindJSON:
		if fromString || from.Kind == KindJSON {
			return castOK
		}
	case KindList:
		if from.Kind == KindList {
			return castable(*from.Elem, *to.Elem)
		}
	case KindMap:
		if from.Kind == KindMap {
			return min(castable(*from.Key, *to.Key), castable(*from.Elem, *to.Elem))
		}
	case KindStruct:
		if from.Kind == KindStruct {
			return castableStruct(from, to)
		}
	}
	if missingInDuckDB(from.Kind, to.Kind) {
		return castNone
	}
	return castNotYet
}

// castableStruct pairs the fields of two STRUCTs by name, in any case. A
// field only the source has is dropped and one only the target has becomes
// NULL, but the two have to share at least one.
func castableStruct(from, to Type) castStatus {
	status, shared := castOK, false
	for _, f := range from.Fields {
		if i := fieldIndex(to, f.Name); i >= 0 {
			status, shared = min(status, castable(f.Type, to.Fields[i].Type)), true
		}
	}
	if !shared {
		return castRefused
	}
	return status
}

func fieldIndex(t Type, name string) int {
	for i, f := range t.Fields {
		if strings.EqualFold(f.Name, name) {
			return i
		}
	}
	return -1
}

// missingInDuckDB lists the conversions DuckDB 2.0.1 refuses with
// "Unimplemented type for cast", as far as a comparison can ask for them: from
// the type with the lower score to the one with the higher (typeScore).
func missingInDuckDB(from, to Kind) bool {
	number := from == KindBoolean || isNumeric(from) || from == KindBigNum
	clock := from == KindDate || from == KindTime || from == KindTimestamp || from == KindTimestampTZ
	switch to {
	case KindTime:
		return number
	case KindDate, KindTimestamp, KindTimestampTZ:
		return number || from == KindTime
	case KindBigNum:
		return from == KindBoolean || from == KindDecimal || clock || from == KindUUID
	case KindUUID:
		return number && from != KindUHugeInt || clock
	case KindList:
		return number || clock || from == KindUUID || from == KindStruct
	case KindStruct:
		return number || clock || from == KindUUID
	case KindMap:
		return number || clock || from == KindUUID || from == KindList
	}
	return false
}

// Cast converts v, a value of the type from, to the type to, as DuckDB 2.0.1
// does. NULL converts to NULL. z is the time zone of the query and may be nil.
//
// The error is a *diag.Error with no Span, for the caller to place: conversion
// when this value does not convert ('x' to a BIGINT), and what CheckCast
// returns when no value of the type does. Where DuckDB has no such conversion
// either, a NULL still converts, and so does a LIST, a STRUCT or a MAP whose
// entries of that type are all NULL.
func Cast(v Value, from, to Type, z *Zone) (Value, error) {
	switch status := castable(from, to); {
	case status == castOK:
	case status == castNone && (v.IsNull() || from.Kind == to.Kind):
		// Of one kind and still castNone: a nested type, whose entries decide.
	default:
		return Null, CheckCast(from, to)
	}
	if v.IsNull() {
		return Null, nil
	}
	fail := func() (Value, error) {
		return Null, diag.Errorf(diag.Conversion, "%s cannot be converted to %s", describe(v, from, z), to)
	}
	switch from.Kind {
	case KindVarchar, KindStringLiteral:
		out, how := castString(v.text, to, z)
		switch how {
		case malformed:
			return fail()
		case notYet:
			return Null, diag.Errorf(diag.UnsupportedSyntax, "converting %s to %s is not supported yet", describe(v, from, z), to)
		}
		return out, nil
	case KindList:
		elems := make([]Value, len(v.elems))
		for i, e := range v.elems {
			out, err := Cast(e, *from.Elem, *to.Elem, z)
			if err != nil {
				return Null, err
			}
			elems[i] = out
		}
		return List(elems), nil
	case KindMap:
		entries := make([]Value, len(v.elems))
		for i, e := range v.elems {
			typ, target := from.Key, to.Key
			if i%2 == 1 {
				typ, target = from.Elem, to.Elem
			}
			out, err := Cast(e, *typ, *target, z)
			if err != nil {
				return Null, err
			}
			entries[i] = out
		}
		return Map(entries), nil
	case KindStruct:
		fields := make([]Value, len(to.Fields))
		for i, f := range from.Fields {
			at := fieldIndex(to, f.Name)
			if at < 0 {
				continue
			}
			out, err := Cast(v.elems[i], f.Type, to.Fields[at].Type, z)
			if err != nil {
				return Null, err
			}
			fields[at] = out
		}
		return Struct(fields), nil
	}
	if to.Kind == KindVarchar {
		return Varchar(castText(v, from, z)), nil
	}
	switch from.Kind {
	case KindBoolean:
		if to.Kind == KindBoolean {
			return v, nil
		}
		n := new(big.Int)
		if v.Bool() {
			n.SetInt64(1)
		}
		if to.Kind == KindDouble {
			return Double(float64(n.Int64())), nil
		}
		return castInteger(n, to, fail)
	case KindInteger, KindBigInt, KindHugeInt, KindUHugeInt:
		switch to.Kind {
		case KindBoolean:
			return Boolean(v.hi != 0 || v.lo != 0), nil
		case KindDouble:
			return Double(v.toDouble()), nil
		case KindUUID:
			// A UUID is the 128 bits of the number.
			return UUID(v.Uint128()), nil
		case from.Kind:
			return v, nil
		}
		return castInteger(v.integer(), to, fail)
	case KindBigNum:
		if to.Kind == KindDouble {
			f := v.toDouble()
			if math.IsInf(f, 0) || math.IsNaN(f) {
				return fail()
			}
			return Double(f), nil
		}
		return v, nil
	case KindDecimal:
		if to.Kind == KindDouble {
			return Double(v.toDouble()), nil
		}
		return castDecimal(v, to, fail)
	case KindDate:
		days := v.Int64()
		infinite := days == dateInfinity || days == -dateInfinity
		switch {
		case to.Kind == KindDate:
			return v, nil
		case infinite:
			return signed(to.Kind, days/dateInfinity*timestampInfinity), nil
		}
		local, ok := stampOf(days, 0)
		if !ok {
			return fail()
		}
		if to.Kind == KindTimestampTZ {
			if local, ok = z.toUTC(local); !ok {
				return fail()
			}
		}
		return signed(to.Kind, local), nil
	case KindTimestamp:
		if to.Kind == KindTimestamp {
			return v, nil
		}
		local := v.Int64()
		if local != timestampInfinity && local != -timestampInfinity {
			utc, ok := z.toUTC(local)
			if !ok {
				return fail()
			}
			return TimestampTZ(utc), nil
		}
		return signed(to.Kind, local), nil
	}
	// What is left converts only to its own type.
	return v, nil
}

// castInteger converts a whole number to an integer type, a DECIMAL or a
// BIGNUM.
func castInteger(n *big.Int, to Type, fail func() (Value, error)) (Value, error) {
	switch to.Kind {
	case KindDecimal:
		// The digits before the point have to fit before the scale is added.
		if new(big.Int).Abs(n).Cmp(pow10(int(to.Width)-int(to.Scale))) >= 0 {
			return fail()
		}
		hi, lo := words(n.Mul(n, pow10(int(to.Scale))))
		return Decimal(hi, lo, to.Scale), nil
	}
	if v, ok := integerOf(to.Kind, n); ok {
		return v, nil
	}
	return fail()
}

// castDecimal converts a DECIMAL to another width and scale. Digits that the
// new scale drops round half away from zero.
func castDecimal(v Value, to Type, fail func() (Value, error)) (Value, error) {
	n := v.integer()
	if shift := int(to.Scale) - int(v.scale); shift >= 0 {
		n.Mul(n, pow10(shift))
	} else {
		half := pow10(-shift)
		half.Quo(half, big.NewInt(2))
		if n.Sign() < 0 {
			half.Neg(half)
		}
		n.Quo(n.Add(n, half), pow10(-shift))
	}
	if out, ok := decimalOf(n, to.Width, to.Scale); ok {
		return out, nil
	}
	return fail()
}

// castString reads a string as a value of the type to.
func castString(s string, to Type, z *Zone) (Value, outcome) {
	switch to.Kind {
	case KindVarchar:
		return Varchar(s), converted
	case KindBoolean:
		return parseBoolean(s)
	case KindInteger, KindBigInt, KindHugeInt, KindUHugeInt:
		return parseInteger(s, to.Kind)
	case KindBigNum:
		return parseBigNum(s)
	case KindDouble:
		return parseDouble(s)
	case KindDecimal:
		return parseDecimal(s, to.Width, to.Scale)
	case KindUUID:
		return parseUUID(s)
	case KindJSON:
		return parseJSON(s)
	case KindDate:
		days, pos, _, ok := parseDate(s)
		if ok && skipSpaces(s, pos) != len(s) {
			// A date with a time after it converts too. The time is dropped, so
			// 24:00:00 does not reach the next day and the date may be past the
			// range of a TIMESTAMP.
			_, _, ok = parseAfterDate(s, pos)
		}
		if !ok {
			return Null, malformed
		}
		return signed(KindDate, days), converted
	case KindTime:
		return castClock(s)
	case KindTimestamp:
		// The offset and the zone name of the string are dropped, not applied.
		st, ok := parseStamp(s)
		if !ok {
			return Null, malformed
		}
		return Timestamp(st.local), converted
	case KindTimestampTZ:
		st, ok := parseStamp(s)
		switch {
		case !ok:
			return Null, malformed
		case st.zone != "" && !strings.EqualFold(st.zone, "UTC"):
			// DuckDB looks the name up among the time zones it knows.
			return Null, notYet
		case st.local == timestampInfinity || st.local == -timestampInfinity:
			return TimestampTZ(st.local), converted
		case st.zone != "" || st.hasOffset:
			utc, ok := minusOffset(st.local, st.offset)
			if !ok {
				return Null, malformed
			}
			return TimestampTZ(utc), converted
		}
		utc, ok := z.toUTC(st.local)
		if !ok {
			return Null, malformed
		}
		return TimestampTZ(utc), converted
	}
	return Null, notYet
}

// castClock reads a TIME: a time of day up to 24:00:00, or a timestamp, whose
// date is dropped. An offset after the time is dropped too, but has to be less
// than 16 hours, which one after a timestamp does not.
func castClock(s string) (Value, outcome) {
	clock, pos, ok := parseClock(s)
	if !ok {
		st, ok := parseStamp(s)
		if !ok || st.local == timestampInfinity || st.local == -timestampInfinity {
			return Null, malformed
		}
		return Time(st.local - floorDiv(st.local, microsPerDay)*microsPerDay), converted
	}
	if pos = skipSpaces(s, pos); pos < len(s) && s[pos] == 'Z' {
		pos++
	} else if offset, end, ok := parseOffset(s, pos); ok {
		if offset <= -16*microsPerHour || offset >= 16*microsPerHour {
			return Null, malformed
		}
		pos = end
	}
	if skipSpaces(s, pos) != len(s) || clock > microsPerDay {
		return Null, malformed
	}
	return Time(clock), converted
}

// parseJSON keeps a string that is JSON as it is written, spaces included:
// two JSON values are the same when their text is.
func parseJSON(s string) (Value, outcome) {
	if !validJSON(s) {
		return Null, malformed
	}
	return JSON(s), converted
}

// validJSON reports whether DuckDB takes s as JSON. Past the JSON of RFC
// 8259, its parser takes nan, inf and infinity in any case as numbers, with a
// minus sign or without, and a comma after the last entry of an array or an
// object. validJSON rewrites those two forms to plain JSON and asks jsontext
// about the rest.
func validJSON(s string) bool {
	plain := make([]byte, 0, len(s))
	last := byte('[') // the last byte of plain that is not a space
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"':
			start := i
			for i++; i < len(s) && s[i] != '"'; i++ {
				if s[i] == '\\' {
					i++
				}
			}
			plain = append(plain, s[start:min(i+1, len(s))]...)
			last = '"'
			continue
		case c == ',':
			next := i + 1
			for next < len(s) && jsonSpace(s[next]) {
				next++
			}
			closes := next < len(s) && (s[next] == ']' || s[next] == '}')
			if closes && !strings.ContainsRune("[{,:", rune(last)) {
				continue
			}
		case lower(c) == 'n' || lower(c) == 'i':
			if n := jsonNonFinite(s, i); n > 0 {
				plain = append(plain, '0')
				last = '0'
				i += n - 1
				continue
			}
		}
		plain = append(plain, c)
		if !jsonSpace(c) {
			last = c
		}
	}
	return jsontext.Value(plain).IsValid(jsontext.AllowDuplicateNames(true))
}

func jsonSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

// jsonNonFinite returns the length of the nan, inf or infinity that stands at
// pos as a whole value, after a minus sign or not, or 0.
func jsonNonFinite(s string, pos int) int {
	start := pos
	if start > 0 && s[start-1] == '-' {
		start--
	}
	// Not 1e-inf, where the minus sign belongs to an exponent.
	if start > 0 && !jsonSpace(s[start-1]) && !strings.ContainsRune("[,:", rune(s[start-1])) {
		return 0
	}
	for _, word := range [...]string{"infinity", "inf", "nan"} {
		end := pos + len(word)
		if end > len(s) || !strings.EqualFold(s[pos:end], word) {
			continue
		}
		if end == len(s) || jsonSpace(s[end]) || strings.ContainsRune(",]}", rune(s[end])) {
			return len(word)
		}
	}
	return 0
}

// describe names a value in an error: the string 'x', the BIGINT value 5.
func describe(v Value, t Type, z *Zone) string {
	switch t.Kind {
	case KindVarchar, KindStringLiteral:
		return "the string '" + strings.ReplaceAll(v.text, "'", "''") + "'"
	case KindList, KindStruct, KindMap:
		return "a " + t.String() + " value"
	}
	return "the " + t.String() + " value " + castText(v, t, z)
}

// castText is CAST(v AS VARCHAR) for a scalar: the canonical form of the
// value, never the string it was read from.
func castText(v Value, t Type, z *Zone) string {
	switch v.kind {
	case KindDouble:
		return doubleText(v.Float64())
	case KindDecimal:
		text := decimalText(v.hi, v.lo, v.scale)
		// A DECIMAL with no digit before the point prints none: .5, not 0.5.
		if t.Kind == KindDecimal && t.Width == t.Scale && t.Scale > 0 {
			text = strings.Replace(text, "0.", ".", 1)
		}
		return text
	case KindDate:
		return dateText(v.Int64())
	case KindTime:
		return clockText(v.Int64())
	case KindTimestamp:
		return timestampText(v.Int64())
	case KindTimestampTZ:
		return timestampTZText(v.Int64(), z)
	}
	if !v.textPayload() {
		v.text = ""
	}
	return v.Text()
}

func twoOrMore(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

// doubleText prints a DOUBLE as DuckDB does: the shortest digits that read
// back as the same number, with a point for a number from 1e-4 up to 1e16 and
// an exponent of at least two digits outside that range.
func doubleText(f float64) string {
	switch {
	case math.IsNaN(f) && math.Signbit(f):
		return "-nan"
	case math.IsNaN(f):
		return "nan"
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	}
	mantissa, exponent, _ := strings.Cut(strconv.FormatFloat(f, 'e', -1, 64), "e")
	exp, _ := strconv.Atoi(exponent)
	sign := ""
	if mantissa[0] == '-' {
		sign, mantissa = "-", mantissa[1:]
	}
	digits := strings.Replace(mantissa, ".", "", 1)
	switch {
	case exp < -4 || exp >= 16:
		text := sign + digits[:1]
		if len(digits) > 1 {
			text += "." + digits[1:]
		}
		if exp < 0 {
			return text + "e-" + twoOrMore(-exp)
		}
		return text + "e+" + twoOrMore(exp)
	case exp < 0:
		return sign + "0." + strings.Repeat("0", -exp-1) + digits
	case exp+1 >= len(digits):
		return sign + digits + strings.Repeat("0", exp+1-len(digits)) + ".0"
	}
	return sign + digits[:exp+1] + "." + digits[exp+1:]
}
