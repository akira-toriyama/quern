package value

import (
	"cmp"
	"encoding/binary"
	"encoding/json/jsontext"
	"iter"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
)

// This file reads JSON text: the payload of a JSON value and the source of a
// nested one. The text is always valid for DuckDB (validJSON), which takes more
// than RFC 8259 does: NaN and the infinities in several spellings, and a comma
// after the last entry. jsontext refuses both, so the text is walked here.
//
// The values of a column that mixes types are JSON. They compare by rules of
// quern's own (D-013 in docs/duckdb-differences.md):
//
//   - with a string as text: Cast to VARCHAR gives the text inside the JSON.
//   - with a number or a BOOLEAN as numbers: Cast to the type of KindNumber.
//   - with each other by kind first: Compare, Order and AppendKey.
//
// A cast that the query asks for follows DuckDB instead (castJSON), but for the
// one to VARCHAR and the time zone of a TIMESTAMPTZ.
//
// JSONField and JSONElement look inside one.

// JSONText returns JSON as a nested value keeps it (Value.WithSource) and as
// JSON takes it: on one line without the spaces between its parts, and with
// each escape in a string replaced by its character where JSON allows that.
// Numbers, the keys and their order stay as they are written. raw is valid JSON
// or one of the forms that DuckDB takes besides. The text has no comma after a
// last entry, and keeps the spelling of NaN and the infinities.
func JSONText(raw string) string {
	var out []byte
	for pos := skipJSONSpace(raw, 0); pos < len(raw); pos = skipJSONSpace(raw, pos) {
		end := pos + 1
		switch c := raw[pos]; c {
		case '"':
			end = skipJSON(raw, pos)
			if quoted := raw[pos:end]; strings.Contains(quoted, `\`) {
				out, _ = jsontext.AppendQuote(out, jsonString(quoted))
			} else {
				out = append(out, quoted...)
			}
		case ',':
			if next := skipJSONSpace(raw, end); next < len(raw) && (raw[next] == ']' || raw[next] == '}') {
				break
			}
			out = append(out, c)
		case '[', ']', '{', '}', ':':
			out = append(out, c)
		default:
			end = skipJSON(raw, pos)
			out = append(out, raw[pos:end]...)
		}
		pos = end
	}
	return string(out)
}

// JSONWords returns each number, true, false and null in JSON text with its
// offset, and each NaN and infinity. The strings, keys included, are left out.
func JSONWords(text string) iter.Seq2[int, string] {
	return func(yield func(int, string) bool) {
		for pos := 0; pos < len(text); {
			switch c := text[pos]; {
			case c == '"':
				pos = skipJSON(text, pos)
			case jsonSpace(c) || strings.IndexByte("[]{},:", c) >= 0:
				pos++
			default:
				end := skipJSON(text, pos)
				if !yield(pos, text[pos:end]) {
					return
				}
				pos = end
			}
		}
	}
}

// JSONNonFinite returns the DOUBLE that a word of JSONWords stands for if that
// is NaN or an infinity written by name, and false for every other word. 1e400
// is a number of JSON, though a DOUBLE holds it as an infinity.
func JSONNonFinite(word string) (float64, bool) {
	name, negative := strings.CutPrefix(word, "-")
	f := math.Inf(1)
	switch strings.ToLower(name) {
	case "nan":
		f = math.NaN()
	case "inf", "infinity":
	default:
		return 0, false
	}
	if negative {
		f = math.Copysign(f, -1)
	}
	return f, true
}

func skipJSONSpace(s string, pos int) int {
	for pos < len(s) && jsonSpace(s[pos]) {
		pos++
	}
	return pos
}

// skipJSON returns the end of the JSON value that starts at pos.
func skipJSON(s string, pos int) int {
	depth := 0
	for pos < len(s) {
		switch s[pos] {
		case '"':
			for pos++; pos < len(s) && s[pos] != '"'; pos++ {
				if s[pos] == '\\' {
					pos++
				}
			}
			pos = min(pos+1, len(s))
		case '[', '{':
			depth++
			pos++
			continue
		case ']', '}':
			depth--
			pos++
		default:
			start := pos
			for pos < len(s) && !jsonSpace(s[pos]) && strings.IndexByte("[]{},:\"", s[pos]) < 0 {
				pos++
			}
			if pos == start { // a space, a comma or a colon
				pos++
				continue
			}
		}
		if depth <= 0 {
			return pos
		}
	}
	return pos
}

// jsonString returns the characters of a JSON string, from its text.
func jsonString(quoted string) string {
	if !strings.Contains(quoted, `\`) {
		return quoted[1 : len(quoted)-1]
	}
	// The text is valid, so there is nothing to report.
	s, _ := jsontext.AppendUnquote(nil, quoted)
	return string(s)
}

// jsonRank is the kind of a JSON value, in the order in which the kinds sort.
type jsonRank uint8

const (
	jsonFalse jsonRank = iota
	jsonTrue
	jsonNumber
	jsonText
	jsonArray
	jsonObject
	jsonNull
)

// rankJSON returns the kind of a JSON value from its text, which starts with
// the value.
func rankJSON(text string) jsonRank {
	switch {
	case text[0] == '"':
		return jsonText
	case text[0] == '[':
		return jsonArray
	case text[0] == '{':
		return jsonObject
	case text == "true":
		return jsonTrue
	case text == "false":
		return jsonFalse
	case text == "null":
		return jsonNull
	}
	return jsonNumber
}

// jsonEntry is an element of an array, without a key, or a member of an object.
type jsonEntry struct{ key, text string }

// jsonEntries returns what the text of an array or an object holds. The members
// of an object come in the order of their keys, because the order in which an
// object is written means nothing.
func jsonEntries(text string) []jsonEntry {
	entries := slices.Collect(walkJSON(text))
	if text[0] == '{' {
		slices.SortStableFunc(entries, func(a, b jsonEntry) int { return strings.Compare(a.key, b.key) })
	}
	return entries
}

// walkJSON returns the entries of an array or an object as they are written.
func walkJSON(text string) iter.Seq[jsonEntry] {
	return func(yield func(jsonEntry) bool) {
		object := text[0] == '{'
		for pos := 1; ; {
			for pos < len(text) && (jsonSpace(text[pos]) || text[pos] == ',') {
				pos++
			}
			if pos >= len(text) || text[pos] == ']' || text[pos] == '}' {
				return
			}
			var e jsonEntry
			if object {
				end := skipJSON(text, pos)
				e.key = jsonString(text[pos:end])
				pos = skipJSONSpace(text, skipJSONSpace(text, end)+1) // past the colon
			}
			end := skipJSON(text, pos)
			e.text, pos = text[pos:end], end
			if !yield(e) {
				return
			}
		}
	}
}

// JSONField returns what an object of a column that mixes types has under name,
// as a JSON. The name has to match in upper and lower case. It returns NULL when
// the object does not have the key and when text is no object.
//
// A null in the object is NULL too, as it is in an object of a column that does
// not mix types (D-013 in docs/duckdb-differences.md). In DuckDB it is a JSON
// that is not NULL, so that `v.o is null` would depend on the other rows.
func JSONField(text, name string) Value {
	text = strings.TrimFunc(text, isJSONSpace)
	if rankJSON(text) != jsonObject {
		return Null
	}
	for e := range walkJSON(text) {
		if e.key == name {
			return inside(e.text)
		}
	}
	return Null
}

// inside is what JSONField and JSONElement return for the text of a value that
// they found.
func inside(text string) Value {
	if text == "null" {
		return Null
	}
	return JSON(text)
}

// JSONElement returns element n of an array of a column that mixes types, as a
// JSON. It counts from 1, and from the end when n is negative, as in a LIST
// (D-013 in docs/duckdb-differences.md); DuckDB counts from 0 here. It returns
// NULL when there is no such element, when text is no array, and for an element
// that is null, as JSONField does.
func JSONElement(text string, n int64) Value {
	text = strings.TrimFunc(text, isJSONSpace)
	if rankJSON(text) != jsonArray || n == 0 {
		return Null
	}
	if n < 0 {
		for range walkJSON(text) {
			n++
		}
		if n++; n <= 0 {
			return Null
		}
	}
	for e := range walkJSON(text) {
		if n--; n == 0 {
			return inside(e.text)
		}
	}
	return Null
}

// readJSONNumber returns a number of JSON as a value of KindNumber. A whole
// number without a point or an exponent keeps every digit that a HUGEINT holds,
// and any other number is read as a DOUBLE first.
func readJSONNumber(text string) Value {
	if digits := strings.TrimPrefix(text, "-"); allDigits(digits) {
		if n, err := strconv.ParseInt(text, 10, 64); err == nil {
			return signed(KindHugeInt, n)
		}
		n, _ := new(big.Int).SetString(text, 10)
		if v, ok := integerOf(KindHugeInt, n); ok {
			return v
		}
	}
	if f, ok := JSONNonFinite(text); ok {
		return Double(f)
	}
	f, _ := strconv.ParseFloat(text, 64) // out of range is an infinity or 0
	return Double(f).wholeOrDouble()
}

// compareJSON orders the text of two JSON values: false, true, numbers,
// strings, arrays, objects, null. Numbers compare as numbers, so 1 and 1.0 are
// the same value. Arrays compare entry by entry. Objects compare first by their
// keys and then by the values, both in the order of the keys, as in jq.
func compareJSON(a, b string) int {
	if a == b {
		return 0
	}
	a, b = strings.TrimFunc(a, isJSONSpace), strings.TrimFunc(b, isJSONSpace)
	rank := rankJSON(a)
	if c := cmp.Compare(rank, rankJSON(b)); c != 0 {
		return c
	}
	switch rank {
	case jsonNumber:
		return compareNumbers(readJSONNumber(a), readJSONNumber(b))
	case jsonText:
		return strings.Compare(jsonString(a), jsonString(b))
	case jsonArray, jsonObject:
		x, y := jsonEntries(a), jsonEntries(b)
		if rank == jsonObject {
			if c := slices.CompareFunc(x, y, func(e, f jsonEntry) int { return strings.Compare(e.key, f.key) }); c != 0 {
				return c
			}
		}
		return slices.CompareFunc(x, y, func(e, f jsonEntry) int { return compareJSON(e.text, f.text) })
	}
	return 0
}

func isJSONSpace(r rune) bool { return r == ' ' || r == '\t' || r == '\n' || r == '\r' }

// appendJSONKey appends a key that two JSON values share exactly when
// compareJSON says they are the same value.
func appendJSONKey(dst []byte, text string) []byte {
	text = strings.TrimFunc(text, isJSONSpace)
	rank := rankJSON(text)
	dst = append(dst, byte(rank))
	switch rank {
	case jsonNumber:
		return readJSONNumber(text).AppendKey(dst)
	case jsonText:
		return appendBytes(dst, []byte(jsonString(text)))
	case jsonArray, jsonObject:
		entries := jsonEntries(text)
		dst = binary.BigEndian.AppendUint64(dst, uint64(len(entries))) // #nosec G115 -- a length is not negative
		for _, e := range entries {
			dst = appendJSONKey(appendBytes(dst, []byte(e.key)), e.text)
		}
	}
	return dst
}

// castJSONText is the VARCHAR of a JSON value: the characters of a string, and
// anything else as it is written. The null of JSON is NULL.
func castJSONText(text string) Value {
	text = strings.TrimFunc(text, isJSONSpace)
	switch rankJSON(text) {
	case jsonNull:
		return Null
	case jsonText:
		return Varchar(jsonString(text))
	case jsonArray, jsonObject:
		return Varchar(JSONText(text))
	}
	return Varchar(text)
}

// castJSON converts the text of a JSON to another type than JSON. It does what
// DuckDB does, but for a comparison (castJSONNumber) and for VARCHAR
// (castJSONText).
//
// A number is an integer or a DOUBLE, so 2.5 is 2 as a BIGINT. Only a DECIMAL is
// read from the digits as the input wrote them. true and false are BOOLEANs. A
// string is read as a VARCHAR is, but for strictInJSON. The types of dates and
// times and UUID are read from nothing but a string. A time without an offset is
// in the time zone of the query, as it is in a column of strings alone, and not in
// UTC as in DuckDB (D-013 in docs/duckdb-differences.md).
func castJSON(text string, to Type, z *Zone) (Value, outcome) {
	switch to.Kind {
	case KindVarchar:
		return castJSONText(text), converted
	case KindNumber:
		n, ok := castJSONNumber(text, to.Elem != nil && to.Elem.Kind == KindBoolean)
		if !ok {
			return Null, malformed
		}
		return n, converted
	}
	text = strings.TrimFunc(text, isJSONSpace)
	rank := rankJSON(text)
	switch rank {
	case jsonNull:
		return Null, converted
	case jsonArray, jsonObject:
		return Null, malformed
	case jsonText:
		s := jsonString(text)
		if !strictInJSON(s, to.Kind) {
			return Null, malformed
		}
		v, how := castString(s, to, z)
		if how == notYet {
			// The name of a time zone. DuckDB knows none here but UTC.
			how = malformed
		}
		return v, how
	}
	switch to.Kind {
	case KindDate, KindTime, KindTimestamp, KindTimestampTZ, KindUUID:
		return Null, malformed
	}
	from, v := BooleanType, Boolean(rank == jsonTrue)
	if rank == jsonNumber {
		if to.Kind == KindDecimal {
			return parseDecimal(text, to.Width, to.Scale)
		}
		var ok bool
		if from, v, ok = typedJSONNumber(text, to.Kind); !ok {
			return Null, malformed
		}
	}
	out, err := Cast(v, from, to, nil)
	if err != nil {
		return Null, malformed // the only error left: a number out of range
	}
	return out, converted
}

// typedJSONNumber returns a number of JSON as DuckDB types it to convert it to
// the kind to: a whole number is an integer, and any other a DOUBLE. It reports
// false where there is no such conversion. DuckDB keeps some numbers as text and
// reads that as a string: a whole one past 64 bits, which is then no BOOLEAN,
// and 1e400 and NaN, which are only DOUBLEs.
func typedJSONNumber(text string, to Kind) (Type, Value, bool) {
	whole := allDigits(strings.TrimPrefix(text, "-"))
	if whole {
		n, _ := new(big.Int).SetString(text, 10)
		if v, ok := integerOf(KindHugeInt, n); ok && (to != KindBoolean || n.IsInt64() || n.IsUint64()) {
			return HugeIntType, v, true
		}
	}
	f, named := JSONNonFinite(text)
	if !named {
		f, _ = strconv.ParseFloat(text, 64) // out of range is an infinity or 0
	}
	return DoubleType, Double(f), to == KindDouble || !whole && !math.IsNaN(f) && !math.IsInf(f, 0)
}

// strictInJSON reports whether DuckDB reads s, a string inside a JSON, as a value
// of kind k where castString does. For a number, it refuses there a plus sign
// and a zero in front, an underscore, and spaces after a DOUBLE, and it reads a
// fraction and an exponent only for a DOUBLE. For a BOOLEAN it refuses 1, 0, y
// and n.
func strictInJSON(s string, k Kind) bool {
	switch k {
	case KindBoolean:
		return !strings.EqualFold(s, "y") && !strings.EqualFold(s, "n") && s != "1" && s != "0"
	case KindInteger, KindBigInt, KindHugeInt, KindDouble:
	default:
		return true
	}
	s = s[skipSpaces(s, 0):]
	switch {
	case s == "" || s[0] == '+' || len(s) > 1 && s[0] == '0' && isDigit(s[1]):
		return false
	case k == KindDouble:
		return !strings.Contains(s, "_") && !isSpace(s[len(s)-1])
	case len(s) > 1 && s[0] == '0' && strings.IndexByte("xXbB", s[1]) >= 0:
		return true
	}
	return !strings.ContainsAny(s, "._eE")
}

// castJSONNumber is the number of a JSON value in a comparison, and false when
// it has none: true is 1, false is 0, and a string is read as one. words says
// that the string may also be a word for true or false, because the other side
// is a BOOLEAN. The null of JSON is NULL.
func castJSONNumber(text string, words bool) (Value, bool) {
	text = strings.TrimFunc(text, isJSONSpace)
	switch rankJSON(text) {
	case jsonNull:
		return Null, true
	case jsonFalse:
		return HugeInt(0, 0), true
	case jsonTrue:
		return HugeInt(0, 1), true
	case jsonNumber:
		return readJSONNumber(text), true
	case jsonText:
		s := jsonString(text)
		if b, how := parseBoolean(s); words && how == converted {
			return HugeInt(0, b.lo), true
		}
		return parseNumber(s)
	}
	return Null, false
}

// parseNumber reads a string as a cast to DOUBLE does, into a value of
// KindNumber, and keeps every digit of a whole number that a HUGEINT holds.
func parseNumber(s string) (Value, bool) {
	start := skipSpaces(s, 0)
	negative := start < len(s) && s[start] == '-'
	if negative || start < len(s) && s[start] == '+' {
		start++
	}
	if digits, end, ok := digitRun(s, start); ok && digits != "" && skipSpaces(s, end) == len(s) {
		if v, ok := integerOf(KindHugeInt, signedDigits(digits, negative)); ok {
			return v, true
		}
	}
	v, how := parseDouble(s)
	return v.wholeOrDouble(), how == converted
}

// castToJSON is the JSON of a number or a BOOLEAN. A number of the input stays as
// it is written, and any other has the spelling of DuckDB, which makes a DOUBLE of
// a DECIMAL that a 64-bit integer holds.
func castToJSON(v Value, from Type) Value {
	if src, ok := v.Source(); ok {
		return JSON(src)
	}
	if v.kind == KindDecimal && from.Width <= 18 {
		v = Double(v.toDouble())
	}
	if v.kind == KindDouble {
		return JSON(jsonDouble(v.Float64()))
	}
	return JSON(v.Text())
}

// jsonDouble returns a DOUBLE as DuckDB writes it inside a JSON. The number is
// that of the cast to VARCHAR, and an exponent starts later: 1e+20 is
// 100000000000000000000.0 here, and 1e+21 is 1e21.
func jsonDouble(f float64) string {
	switch abs := math.Abs(f); {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 0):
		return strings.TrimPrefix(strconv.FormatFloat(f, 'f', -1, 64), "+") + "inity"
	case abs == 0 || abs >= 1e-6 && abs < 1e21:
		s := strconv.FormatFloat(f, 'f', -1, 64)
		if !strings.Contains(s, ".") {
			s += ".0"
		}
		return s
	}
	digits, exponent, _ := strings.Cut(strconv.FormatFloat(f, 'e', -1, 64), "e")
	n, _ := strconv.Atoi(exponent) // drops the plus sign and the zeros in front
	return digits + "e" + strconv.Itoa(n)
}
