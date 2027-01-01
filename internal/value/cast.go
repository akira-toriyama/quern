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
		next := ""
		if castable(from, VarcharType) == castOK && to.Kind != KindVarchar {
			next = ", and ::varchar gives the value as a text"
		}
		return diag.Errorf(diag.TypeMismatch, "%s cannot be converted to %s: DuckDB has no such conversion either%s", withArticle(from), to, next)
	}
	instead := diag.Elsewhere
	if from.Kind == KindDocument {
		instead = "->> reads a value of a JSON as a text, and a text converts as any other. DuckDB converts the value of the JSON there, which differs for a few values: the number 2.5 becomes 2 where the text '2.5' becomes 3, true becomes 1, and a time without an offset is read in UTC"
	}
	if from.Kind == KindList && to.Kind == KindVarchar {
		instead = "concat_ws(', ', list) joins the texts of a list. For the list as one text, " + diag.Elsewhere
	}
	return diag.Errorf(diag.UnsupportedSyntax, "quern cannot convert %s to %s in this version: %s", withArticle(from), to, instead)
}

// withArticle is the name of the type t with its article: "an INTEGER".
func withArticle(t Type) string {
	name := t.String()
	if name != "" && strings.ContainsRune("AEIO", rune(name[0])) {
		return "an " + name
	}
	return "a " + name
}

func castable(from, to Type) castStatus {
	if from.Kind == KindNull {
		return castOK
	}
	fromString := from.Kind == KindVarchar || from.Kind == KindStringLiteral
	if from.Kind == KindJSON {
		return castableJSON(to)
	}
	if from.Kind == KindDocument || to.Kind == KindDocument {
		// DuckDB converts a JSON to most types, and most types to one. Its rules
		// for that are not those of a text: it reads a time without an offset as
		// UTC, and true as 1.
		if from.Kind == to.Kind || to.Kind == KindVarchar {
			return castOK
		}
		return castNotYet
	}
	switch to.Kind {
	case KindVarchar:
		switch from.Kind {
		case KindList, KindStruct, KindMap:
			return castNotYet
		}
		return castOK
	case KindBoolean, KindDecimal:
		if fromString || from.Kind == KindBoolean || isNumeric(from.Kind) {
			return castOK
		}
	case KindInteger, KindBigInt, KindHugeInt, KindUHugeInt, KindDouble:
		if fromString || from.Kind == KindBoolean || isNumeric(from.Kind) || from.Kind == KindBigNum {
			return castOK
		}
	case KindBigNum:
		if fromString || isIntegerKind(from.Kind) || from.Kind == KindBigNum {
			return castOK
		}
	case KindDate:
		if fromString || from.Kind == KindDate || from.Kind == KindTimestamp || from.Kind == KindTimestampTZ {
			return castOK
		}
	case KindTime:
		if fromString || from.Kind == KindTime || from.Kind == KindTimestamp {
			return castOK
		}
	case KindUUID:
		if fromString || from.Kind == KindUUID || from.Kind == KindUHugeInt {
			return castOK
		}
	case KindTimestamp:
		if fromString || from.Kind == KindTimestamp || from.Kind == KindTimestampTZ || from.Kind == KindDate {
			return castOK
		}
	case KindTimestampTZ:
		if fromString || from.Kind == KindTimestampTZ || from.Kind == KindTimestamp || from.Kind == KindDate {
			return castOK
		}
	case KindJSON:
		if fromString || from.Kind == KindBoolean || isNumeric(from.Kind) || from.Kind == KindBigNum {
			return castOK
		}
	case KindNumber:
		if wholeAndDecimal(to) {
			// Only the two kinds that CompareType pairs in it.
			if from.Kind == KindHugeInt || from.Kind == KindDecimal {
				return castOK
			}
			break
		}
		if from.Kind == KindBoolean || isNumeric(from.Kind) || from.Kind == KindBigNum {
			return castOK
		}
		if fromString && to.Elem == nil {
			// A text of the input beside a HUGEINT that DuckDB has as a DOUBLE.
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

// castableJSON has the conversions of a JSON. DuckDB has the others too: to a
// LIST, a STRUCT, a MAP, a UHUGEINT and a BIGNUM.
func castableJSON(to Type) castStatus {
	switch to.Kind {
	case KindList, KindStruct, KindMap, KindUHugeInt, KindBigNum:
		return castNotYet
	}
	return castOK
}

// castableStruct pairs the fields of two STRUCTs by name (pairFields). A
// field only the source has is dropped and one only the target has becomes
// NULL, but the two have to share at least one. An object that has no key in
// any row (Type.NoKeys) has none to share, and converts to any STRUCT: each
// field of the target is NULL (D-009 in docs/duckdb-differences.md).
func castableStruct(from, to Type) castStatus {
	if from.NoKeys() {
		return castOK
	}
	status, shared := castOK, false
	for i, at := range pairFields(from.Fields, to.Fields) {
		if at >= 0 {
			status, shared = min(status, castable(from.Fields[i].Type, to.Fields[at].Type)), true
		}
	}
	if !shared {
		return castRefused
	}
	return status
}

// keepsEntries reports whether a cast between two nested types leaves every
// entry as it is, so that the text of the value still holds. The cast may add
// fields, which are NULL.
func keepsEntries(from, to Type) bool {
	switch {
	case from.Kind == KindNull:
		return true
	case from.Kind != to.Kind:
		return false
	}
	switch from.Kind {
	case KindList:
		return keepsEntries(*from.Elem, *to.Elem)
	case KindMap:
		return keepsEntries(*from.Key, *to.Key) && keepsEntries(*from.Elem, *to.Elem)
	case KindStruct:
		for i, at := range pairFields(from.Fields, to.Fields) {
			if at < 0 || !keepsEntries(from.Fields[i].Type, to.Fields[at].Type) {
				return false
			}
		}
		return true
	}
	return from.Equal(to)
}

// missingInDuckDB lists the conversions DuckDB 2.0.1 refuses with
// "Unimplemented type for cast". A string and a JSON convert to every type, and
// every type to a string and a JSON.
func missingInDuckDB(from, to Kind) bool {
	number := from == KindBoolean || isNumeric(from) || from == KindBigNum
	clock := from == KindDate || from == KindTime || from == KindTimestamp || from == KindTimestampTZ
	nested := from == KindList || from == KindStruct || from == KindMap
	switch to {
	case KindBoolean, KindDecimal:
		return clock || nested || from == KindUUID || from == KindBigNum
	case KindInteger, KindBigInt, KindHugeInt, KindDouble:
		return clock || nested || from == KindUUID
	case KindUHugeInt:
		return clock || nested
	case KindBigNum:
		return clock || nested || from == KindUUID || from == KindBoolean || from == KindDecimal
	case KindTime:
		return number || nested || from == KindUUID || from == KindDate || from == KindTimestampTZ
	case KindDate, KindTimestamp, KindTimestampTZ:
		return number || nested || from == KindUUID || from == KindTime
	case KindUUID:
		return number && from != KindUHugeInt || clock || nested
	case KindList, KindStruct:
		return number || clock || from == KindUUID || nested && from != to
	case KindMap:
		return number || clock || from == KindUUID || from == KindList
	}
	return false
}

// Cast converts v, a value of the type from, to the type to, as DuckDB 2.0.1
// does. NULL converts to NULL. z is the time zone of the query and may be nil.
//
// A value that the cast does not change keeps its source, and so does a LIST, a
// STRUCT or a MAP whose entries it does not change.
//
// Three conversions of a JSON are not those of DuckDB (castJSON). To VARCHAR it
// gives the text inside: 10 for the string "10" as well as for the number. To
// TIMESTAMPTZ it reads a time without an offset in the zone z.
// KindNumber takes a JSON, a number or a BOOLEAN, and where it stands for a
// HUGEINT beside a DECIMAL, those two. Without an Elem it takes a string too,
// which is read as a string inside a JSON is (parseNumber).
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
	if v.IsNull() || from.Equal(to) {
		return v, nil
	}
	if from.Kind == KindNull {
		// Every value of the type is NULL.
		return Null, nil
	}
	fail := func() (Value, error) {
		target := to.String()
		if to.Kind == KindNumber {
			target = "a number"
		}
		return Null, diag.Errorf(diag.Conversion, "%s cannot be converted to %s", describe(v, from, z), target)
	}
	// nested is a LIST, a STRUCT or a MAP after the cast of its entries.
	nested := func(out Value) (Value, error) {
		if src, ok := v.Source(); ok && keepsEntries(from, to) {
			out = out.WithSource(src)
		}
		return out, nil
	}
	switch from.Kind {
	case KindDocument:
		return Varchar(v.text), nil // the only type that castable lets it become
	case KindJSON, KindVarchar, KindStringLiteral:
		var out Value
		var how outcome
		if from.Kind == KindJSON {
			out, how = castJSON(v.text, to, z)
		} else {
			out, how = castString(v.text, to, z)
		}
		switch how {
		case malformed:
			return fail()
		case notYet:
			return Null, diag.Errorf(diag.UnsupportedSyntax, "quern cannot convert %s to %s in this version: %s", describe(v, from, z), to, diag.Elsewhere)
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
		return nested(List(elems))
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
		return nested(Map(entries))
	case KindStruct:
		fields := make([]Value, len(to.Fields))
		for i, at := range pairFields(from.Fields, to.Fields) {
			if at < 0 {
				continue
			}
			out, err := Cast(v.elems[i], from.Fields[i].Type, to.Fields[at].Type, z)
			if err != nil {
				return Null, err
			}
			fields[at] = out
		}
		return nested(Struct(fields))
	}
	switch to.Kind {
	case KindVarchar:
		return Varchar(castText(v, from, z)), nil
	case KindJSON:
		return castToJSON(v, from), nil
	case KindNumber:
		if wholeAndDecimal(to) {
			return v.toWideDecimal(), nil
		}
		return v.toNumber(), nil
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
		return castInteger(v.integer(), to, fail)
	case KindDecimal:
		switch to.Kind {
		case KindBoolean:
			return Boolean(v.hi != 0 || v.lo != 0), nil
		case KindDouble:
			return Double(v.toDouble()), nil
		}
		return castDecimal(v, to, fail)
	case KindDouble:
		return castDouble(v.Float64(), to, fail)
	case KindDate:
		days := v.Int64()
		infinite := days == dateInfinity || days == -dateInfinity
		switch {
		case to.Kind == KindDate:
			return v, nil
		case infinite:
			return signed(to.Kind, days/dateInfinity*timestampInfinity), nil
		}
		// A day becomes the instant that it starts at, the first at which the clocks
		// show its midnight or a later time (D-054).
		local, ok := stampOf(days, 0)
		if ok && to.Kind == KindTimestampTZ {
			local, ok = z.firstShown(local)
		}
		if !ok {
			return fail()
		}
		return signed(to.Kind, local), nil
	case KindTimestamp, KindTimestampTZ:
		return castTimestamp(v.Int64(), from, to, z, fail)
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

// castDecimal converts a DECIMAL to another width and scale or to an integer
// type. Digits that the target has no place for round half away from zero.
func castDecimal(v Value, to Type, fail func() (Value, error)) (Value, error) {
	n := v.integer()
	if shift := int(to.Scale) - int(v.scale); shift >= 0 {
		n.Mul(n, pow10(shift))
	} else {
		n = dropDigits(n, -shift)
	}
	out, ok := integerOf(to.Kind, n)
	if to.Kind == KindDecimal {
		out, ok = decimalOf(n, to.Width, to.Scale)
	}
	if ok {
		return out, nil
	}
	return fail()
}

// castDouble converts a DOUBLE to another type. DuckDB rounds half to even for
// an integer and half away from zero for a DECIMAL, so 2.5 is 2 as a BIGINT and
// 3 as a DECIMAL(1,0). It multiplies by the power of ten of the scale in
// DOUBLE, where 1.005 times 100 is a little less than 100.5.
func castDouble(f float64, to Type, fail func() (Value, error)) (Value, error) {
	switch to.Kind {
	case KindDouble:
		return Double(f), nil
	case KindBoolean:
		return Boolean(f != 0), nil
	case KindDecimal:
		scale, _ := new(big.Float).SetInt(pow10(int(to.Scale))).Float64()
		f = math.Round(f * scale)
	default:
		f = math.RoundToEven(f)
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return fail()
	}
	n, _ := big.NewFloat(f).Int(nil)
	out, ok := integerOf(to.Kind, n)
	if to.Kind == KindDecimal {
		limit, _ := new(big.Float).SetInt(pow10(int(to.Width))).Float64()
		if math.Abs(f) < limit {
			out, ok = decimalOf(n, to.Width, to.Scale)
		}
	}
	if ok {
		return out, nil
	}
	return fail()
}

// castTimestamp converts a TIMESTAMP or a TIMESTAMPTZ to the types of a date
// and a time. A TIMESTAMPTZ becomes the wall-clock time in the zone, and a
// TIMESTAMP the first instant at which the clocks there show it or a later time.
func castTimestamp(micros int64, from, to Type, z *Zone, fail func() (Value, error)) (Value, error) {
	switch {
	case from.Kind == to.Kind:
	case micros == timestampInfinity || micros == -timestampInfinity:
		switch to.Kind {
		case KindTime:
			return fail()
		case KindDate:
			micros = micros / timestampInfinity * dateInfinity
		}
	case to.Kind == KindTime:
		micros -= floorDiv(micros, microsPerDay) * microsPerDay
	case to.Kind == KindDate:
		// In seconds, because the wall-clock time may be past the range of a
		// TIMESTAMP where its date is not past that of a DATE.
		seconds := floorDiv(micros, microsPerSecond)
		if from.Kind == KindTimestampTZ {
			seconds += z.offsetAt(micros) / microsPerSecond
		}
		micros = floorDiv(seconds, microsPerDay/microsPerSecond)
	default:
		var ok bool
		if to.Kind == KindTimestampTZ {
			micros, ok = z.firstShown(micros)
		} else {
			micros, ok = minusOffset(micros, -z.offsetAt(micros))
		}
		if !ok {
			return fail()
		}
	}
	return signed(to.Kind, micros), nil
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
	case KindNumber:
		if n, ok := parseNumber(s); ok {
			return n, converted
		}
		return Null, malformed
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
		// A time without an offset, and a date alone, which is its midnight, is the
		// first instant at which the clocks show it or a later time (D-054).
		utc, ok := z.firstShown(st.local)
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
	} else if offset, end, ok := ParseOffset(s, pos); ok {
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

// parseJSON keeps a string that is JSON as it is written, spaces included, as
// DuckDB does. compareJSON does not look at the spaces.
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
		return "the string " + Shown(v.text)
	case KindList, KindStruct, KindMap:
		return withArticle(t) + " value"
	case KindJSON:
		switch rankJSON(strings.TrimFunc(v.text, isJSONSpace)) {
		case jsonText:
			return describe(castJSONText(v.text), VarcharType, z)
		case jsonArray:
			return "an array"
		case jsonObject:
			return "an object"
		}
		return "the value " + v.text
	}
	return "the " + t.String() + " value " + castText(v, t, z)
}

// shownRunes is how much of a text a message shows.
const shownRunes = 60

// Shown is text in quotes for a message, as a query writes it. Of a long text it
// is the start, with the length: a value of the input can be a whole document,
// and the reader needs only enough of it to find the value.
func Shown(text string) string {
	runes := []rune(text)
	if len(runes) <= shownRunes {
		return "'" + strings.ReplaceAll(text, "'", "''") + "'"
	}
	return "'" + strings.ReplaceAll(string(runes[:shownRunes]), "'", "''") + "…' (" + strconv.Itoa(len(runes)) + " characters)"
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
