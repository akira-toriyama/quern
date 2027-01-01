package gen

import (
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// value is a JSON value. text is that of a scalar as it is written, so that the
// spelling of a number stays what the generator chose.
type value struct {
	kind    byte // one of the constants below
	text    string
	list    []value
	members []member
}

type member struct {
	key   string
	value value
}

const (
	nullValue   = 'n'
	boolValue   = 'b'
	numberValue = '0'
	stringValue = '"'
	listValue   = '['
	objectValue = '{'
)

var null = value{kind: nullValue, text: "null"}

// beyondDouble reports whether v holds a whole number of more than 53 bits,
// also as the digits of a string, which a cast reads. A DOUBLE does not hold all
// of those, and a sum of them is the same: DuckDB's average of whole numbers
// depends on the machine there (D-042 in docs/duckdb-differences.md).
func beyondDouble(v value) bool {
	switch v.kind {
	case numberValue, stringValue:
		digits := strings.TrimPrefix(v.text, "-")
		return len(digits) >= 16 && strings.Trim(digits, "0123456789") == ""
	case listValue:
		return slices.ContainsFunc(v.list, beyondDouble)
	case objectValue:
		return slices.ContainsFunc(v.members, func(m member) bool { return beyondDouble(m.value) })
	}
	return false
}

func boolean(b bool) value      { return value{kind: boolValue, text: strconv.FormatBool(b)} }
func number(text string) value  { return value{kind: numberValue, text: text} }
func text(s string) value       { return value{kind: stringValue, text: s} }
func list(vs ...value) value    { return value{kind: listValue, list: vs} }
func object(ms ...member) value { return value{kind: objectValue, members: ms} }
func (v value) isNull() bool    { return v.kind == nullValue }
func (v value) nested() bool    { return v.kind == listValue || v.kind == objectValue }
func (v value) get(k string) value {
	for _, m := range v.members {
		if m.key == k {
			return m.value
		}
	}
	return null
}

// at is the element n of a list, which counts from 1, or from the end if n is
// negative.
func (v value) at(n int) value {
	if n < 0 {
		n += len(v.list) + 1
	}
	if n < 1 || n > len(v.list) {
		return null
	}
	return v.list[n-1]
}

// json writes v without spaces.
func (v value) json() string {
	var b strings.Builder
	v.write(&b)
	return b.String()
}

func (v value) write(b *strings.Builder) {
	switch v.kind {
	case stringValue:
		b.WriteString(quoteJSON(v.text))
	case listValue:
		b.WriteByte('[')
		for i, e := range v.list {
			if i > 0 {
				b.WriteByte(',')
			}
			e.write(b)
		}
		b.WriteByte(']')
	case objectValue:
		b.WriteByte('{')
		for i, m := range v.members {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(quoteJSON(m.key) + ":")
			m.value.write(b)
		}
		b.WriteByte('}')
	default:
		b.WriteString(v.text)
	}
}

var jsonEscapes = strings.NewReplacer(`"`, `\"`, `\`, `\\`, "\n", `\n`, "\t", `\t`, "\r", `\r`)

func quoteJSON(s string) string { return `"` + jsonEscapes.Replace(s) + `"` }

// kind is what the grammar has to know of a type. It is the type that DuckDB
// infers, except where a listed difference makes it another one in quern.
type kind uint8

const (
	kNull kind = iota // no value: null in every row, or below an empty list or object
	kBool
	kInt  // BIGINT
	kHuge // whole numbers that DuckDB reads as HUGEINT
	kDouble
	kText
	kDate
	kTime
	kStamp
	kStampTZ
	kUUID
	kList
	kStruct
	kMixed // a column that mixes types: JSON
	// No column is inferred as the kinds below. Only a cast has them.
	kDecimal
)

// typ is the type of an expression.
type typ struct {
	kind   kind
	elem   *typ    // of a kList: kNull if it is empty in every row
	fields []field // of a kStruct, and the keys of the objects in a kMixed
	// numeric: every string is a whole number, in a kText and a kMixed.
	numeric bool
	// deep: a kMixed holds a list or an object.
	deep bool
}

type field struct {
	name string
	typ  *typ
}

func scalar(k kind) *typ { return &typ{kind: k} }

func (t *typ) equal(u *typ) bool {
	if t == nil || u == nil {
		return t == u
	}
	return t.kind == u.kind && t.numeric == u.numeric && t.deep == u.deep && t.elem.equal(u.elem) &&
		slices.EqualFunc(t.fields, u.fields, func(a, b field) bool { return a.name == b.name && a.typ.equal(b.typ) })
}

// plain reports that no part of t is of a kind that DuckDB treats in its own way:
// a mix, or a list or an object that is empty in every row.
func (t *typ) plain() bool {
	switch t.kind {
	case kMixed:
		return false
	case kList:
		return t.elem.kind != kNull && t.elem.plain()
	case kStruct:
		for _, f := range t.fields {
			if !f.typ.plain() {
				return false
			}
		}
		return len(t.fields) > 0
	}
	return true
}

// The forms of a string that the generator writes and that DuckDB reads as a type
// of its own. Any other string is a text for both.
var stringForms = []struct {
	kind kind
	form *regexp.Regexp
}{
	{kDate, regexp.MustCompile(`^\d{4}-\d\d-\d\d$`)},
	{kTime, regexp.MustCompile(`^\d\d:\d\d(:\d\d)?$`)},
	{kStamp, regexp.MustCompile(`^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d$`)},
	{kStamp, regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d$`)},
	{kStampTZ, regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?(Z|[+-]\d\d:\d\d)$`)},
	{kUUID, regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)},
}

var digits = regexp.MustCompile(`^\d+$`)

// infer returns the type of a column with these values. It is the rule of DuckDB
// for the values that the generator writes, and not for any value.
func infer(values []value) *typ {
	values = slices.DeleteFunc(slices.Clone(values), value.isNull)
	if len(values) == 0 {
		return scalar(kNull)
	}
	first := values[0].kind
	if slices.ContainsFunc(values, func(v value) bool { return v.kind != first }) {
		return inferMixed(values)
	}
	switch first {
	case boolValue:
		return scalar(kBool)
	case numberValue:
		return inferNumber(values)
	case stringValue:
		return inferString(values)
	case listValue:
		var all []value
		for _, v := range values {
			all = append(all, v.list...)
		}
		return &typ{kind: kList, elem: infer(all)}
	default:
		return &typ{kind: kStruct, fields: inferFields(values, infer)}
	}
}

func inferNumber(values []value) *typ {
	negative, other := false, false
	limit := new(big.Int).Lsh(big.NewInt(1), 63)
	for _, v := range values {
		n, ok := new(big.Int).SetString(v.text, 10)
		switch {
		case !ok:
			return scalar(kDouble)
		case n.Sign() < 0:
			negative = true
		default:
			other = true
			if n.Cmp(limit) >= 0 {
				return scalar(kHuge)
			}
		}
	}
	if negative && other {
		return scalar(kHuge)
	}
	return scalar(kInt)
}

func inferString(values []value) *typ {
	for _, f := range stringForms {
		if !slices.ContainsFunc(values, func(v value) bool { return !f.form.MatchString(v.text) || !onCalendar(v.text) }) {
			return scalar(f.kind)
		}
	}
	return &typ{kind: kText, numeric: allDigits(values)}
}

var startsWithDay = regexp.MustCompile(`^\d{4}-\d\d-\d\d`)

// onCalendar is false for a text that starts with a day that does not exist.
func onCalendar(s string) bool {
	day := startsWithDay.FindString(s)
	if day == "" {
		return true
	}
	_, err := time.Parse(time.DateOnly, day)
	return err == nil
}

// allDigits reports that every string in values is a whole number.
func allDigits(values []value) bool {
	return !slices.ContainsFunc(values, func(v value) bool { return v.kind == stringValue && !digits.MatchString(v.text) })
}

// inferMixed is the type of values that share a place and have no type in common.
// The keys of an object in it have the type JSON too, whatever their values are.
func inferMixed(values []value) *typ {
	return &typ{
		kind:    kMixed,
		numeric: allDigits(values),
		deep:    slices.ContainsFunc(values, value.nested),
		fields:  inferFields(values, inferMixed),
	}
}

// inferFields returns the keys of the objects in values, in the order in which
// they first appear.
func inferFields(values []value, infer func([]value) *typ) []field {
	var names []string
	held := map[string][]value{}
	for _, v := range values {
		for _, m := range v.members {
			if _, ok := held[m.key]; !ok {
				names = append(names, m.key)
			}
			held[m.key] = append(held[m.key], m.value)
		}
	}
	var fields []field
	for _, name := range names {
		fields = append(fields, field{name: name, typ: infer(slices.DeleteFunc(held[name], value.isNull))})
	}
	return fields
}
