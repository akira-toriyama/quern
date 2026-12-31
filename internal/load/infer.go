package load

import (
	"encoding/json/jsontext"
	"math/bits"
	"slices"
	"strconv"
	"strings"

	"github.com/akira-toriyama/quern/internal/value"
)

// place is one place in the values that are read: a column, a field of the
// objects at another place, or the elements of its arrays. add has to see every
// value there before decide can give the place its type, and build then makes
// the values.
//
// The text of a value is the one that the scanner wrote, so it has no white
// space and no error.
type place struct {
	// kept counts the memory of the places.
	kept *store
	seen value.Seen
	// first is the kind of the first value that is not null, or 0.
	first   kind
	numbers numberSet
	// missed are the forms of value.Seen.Readings that did not read some string.
	missed formSet
	// zoned says that a time with an offset was read.
	zoned bool

	// names and fields are the keys of the objects in the order in which they
	// first appear, and what they hold.
	names  []string
	index  map[string]int
	fields []*place
	// elem is there if there is an array.
	elem *place
	// made has the values of a place that is the elem of another, for all arrays
	// there one after another. Each LIST is a part of it.
	made []value.Value

	typ value.Type
}

// numberSet is what the numbers of a place are.
type numberSet uint8

const (
	negative    numberSet = 1 << iota // a whole number with a minus sign, also -0
	notNegative                       // a whole number without one
	pastBigInt                        // a whole number that only a HUGEINT holds
	past64Bits                        // one of those outside 64 bits: 2^64 or more, or below -2^63
	double                            // a number that no integer type holds
)

// add counts the value that begins at text[at], in the row with that index, and
// returns where the value ends. The error is errTooLarge, for too many places.
func (p *place) add(text string, at, row int) (end int, err error) {
	k := kindAt(text, at)
	switch k {
	case 'n':
		p.seen.Nulls++
		return at + len("null"), nil
	case '[':
		p.seen.Lists++
		end, err = p.addArray(text, at, row)
	case '{':
		p.seen.Objects++
		end, err = p.addObject(text, at, row)
	default:
		end = scalarEnd(text, at)
		switch k {
		case 't':
			p.seen.Booleans++
		case '0':
			p.seen.Numbers++
			p.numbers |= numberOf(text[at:end])
		case '"':
			p.seen.Strings++
			p.addString(text[at:end], row)
		}
	}
	if err != nil {
		return 0, err
	}
	if p.first == 0 {
		p.first = k
	} else if p.first != k && p.seen.Mixed == nil {
		p.seen.Mixed = &value.Example{Row: row, Text: text[at:end]}
	}
	return end, nil
}

func (p *place) addArray(text string, at, row int) (end int, err error) {
	if p.elem == nil {
		p.elem = &place{kept: p.kept}
		if err = p.kept.addPlace(); err != nil {
			return 0, err
		}
	}
	for at++; text[at] != ']'; {
		if text[at] == ',' {
			at++
		}
		if at, err = p.elem.add(text, at, row); err != nil {
			return 0, err
		}
	}
	return at + 1, nil
}

func (p *place) addObject(text string, at, row int) (end int, err error) {
	next := 0
	for at++; text[at] != '}'; {
		if text[at] == ',' {
			at++
		}
		end := scalarEnd(text, at)
		known := len(p.fields)
		field := p.field(text[at:end], next)
		next = field + 1
		if len(p.fields) > known {
			if err = p.kept.addPlace(); err != nil {
				return 0, err
			}
		}
		if at, err = p.fields[field].add(text, end+1, row); err != nil {
			return 0, err
		}
	}
	return at + 1, nil
}

// kindAt is the kind of the value that begins at text[at]: true and false are
// 't', and every number is '0', NaN and the infinities as well.
func kindAt(text string, at int) kind {
	switch c := text[at]; c {
	case 'n', '"', '[', '{':
		return kind(c)
	case 't', 'f':
		return 't'
	}
	return '0'
}

// scalarEnd returns where the string, the number or the word ends that begins
// at text[at].
func scalarEnd(text string, at int) int {
	if text[at] == '"' {
		for at++; ; at++ {
			at += strings.IndexByte(text[at:], '"')
			slashes := 0
			for text[at-1-slashes] == '\\' {
				slashes++
			}
			if slashes%2 == 0 {
				return at + 1
			}
		}
	}
	for at < len(text) && text[at] != ',' && text[at] != ']' && text[at] != '}' {
		at++
	}
	return at
}

// unquote returns the characters of a JSON string.
func unquote(text string) string {
	if !strings.Contains(text, `\`) {
		return text[1 : len(text)-1]
	}
	// The scanner wrote text, so unquoting cannot fail.
	s, _ := jsontext.AppendUnquote(nil, text)
	return string(s)
}

// field returns the number of the field with a key, which is a JSON string and
// probably the one of the field guess.
func (p *place) field(quoted string, guess int) int {
	name := unquote(quoted)
	if guess < len(p.names) && p.names[guess] == name {
		return guess
	}
	i, ok := p.index[name]
	if !ok {
		i = len(p.names)
		if p.index == nil {
			p.index = map[string]int{}
		}
		p.index[name] = i
		p.names = append(p.names, name)
		p.fields = append(p.fields, &place{kept: p.kept})
	}
	return i
}

// maxOffsets is how many different offsets value.Seen names.
const maxOffsets = 10

// addString counts a string as a date, a time or a UUID.
func (p *place) addString(text string, row int) {
	seen := &p.seen
	if seen.Readings == nil {
		seen.Readings = make([]value.Reading, formCount)
		for f, known := range forms {
			seen.Readings[f].Kind, seen.Readings[f].Format = known.typ.Kind, known.format
		}
	}
	w := readForms(unquote(text))
	missed := allForms &^ w.forms
	var example *value.Example
	if missed&^p.missed != 0 {
		example = &value.Example{Row: row, Text: text}
	}
	for f := range formCount {
		reading := &seen.Readings[f]
		if w.forms.has(f) {
			reading.Count++
		} else if reading.Missed == nil {
			reading.Missed = example
		}
	}
	p.missed |= missed
	if w.offset != "" {
		p.zoned = true
		if len(seen.Offsets) < maxOffsets && !slices.Contains(seen.Offsets, w.offset) {
			seen.Offsets = append(seen.Offsets, w.offset)
		}
	}
}

// numberOf says what a JSON number is. It reads the digits and never a float64,
// so no digit is lost.
func numberOf(text string) numberSet {
	digits, sign := text, notNegative
	bigInt, hugeInt := "9223372036854775807", "170141183460469231731687303715884105727"
	// No type of 64 bits holds a negative number past BIGINT.
	in64Bits := "18446744073709551615"
	if text[0] == '-' {
		digits, sign = text[1:], negative
		bigInt, hugeInt = "9223372036854775808", "170141183460469231731687303715884105728"
		in64Bits = bigInt
	}
	// JSON has no 0 in front of a number, so the longer one is the larger one.
	within := func(most string) bool {
		return len(digits) < len(most) || len(digits) == len(most) && digits <= most
	}
	switch {
	case !isWhole(text), !within(hugeInt):
		return double
	case !within(in64Bits):
		return sign | pastBigInt | past64Bits
	case !within(bigInt):
		return sign | pastBigInt
	}
	return sign
}

// isWhole reports whether a JSON number is written with digits alone.
func isWhole(text string) bool {
	digits := strings.TrimPrefix(text, "-")
	return strings.Trim(digits, "0123456789") == ""
}

// decide gives the place and the places inside it their types, each with the
// mark of a type that the values gave (value.Type.Inferred).
func (p *place) decide() value.Type {
	p.typ = p.infer()
	p.typ.Inferred = true
	return p.typ
}

func (p *place) infer() value.Type {
	if p.seen.Mixed != nil {
		return p.mixed()
	}
	switch p.first {
	case 't':
		return value.BooleanType
	case '0':
		switch {
		case p.numbers&double != 0:
			return value.DoubleType
		case p.numbers == negative, p.numbers == notNegative:
			return value.BigIntType
		}
		// DuckDB reads whole numbers as a DOUBLE as soon as one is outside 64
		// bits (D-011 in docs/duckdb-differences.md).
		typ := value.HugeIntType
		typ.DoubleInDuckDB = p.numbers&past64Bits != 0
		return typ
	case '"':
		for f := range formCount {
			if !p.missed.has(f) && (f != formZoned || p.zoned) {
				return forms[f].typ
			}
		}
		return value.VarcharType
	case '[':
		return value.ListOf(p.elem.decide())
	case '{':
		if len(p.fields) == 0 {
			break
		}
		fields := make([]value.Field, len(p.fields))
		for i, field := range p.fields {
			fields[i] = value.Field{Name: p.names[i], Type: field.decide()}
		}
		return value.StructOf(fields...)
	}
	// The place has no value that says a type: every value is null, or an object
	// without a key, or the place holds the elements of lists that have none. Only
	// the first is a "NULL" in DuckDB too, which reads the other two as JSON.
	typ := value.NullType
	typ.NullInDuckDB = p.first == 0 && p.seen.Nulls > 0
	return typ
}

// mixed returns the type of a place that mixes types: JSON, with the keys that
// its objects have and what its arrays hold.
func (p *place) mixed() value.Type {
	typ := value.JSONType
	typ.Inferred = true
	for i, field := range p.fields {
		typ.Fields = append(typ.Fields, value.Field{Name: p.names[i], Type: field.mixed()})
	}
	if p.elem != nil {
		elem := p.elem.mixed()
		typ.Elem = &elem
	}
	return typ
}

// evidence returns what was seen at the place and inside it.
func (p *place) evidence() value.Seen {
	seen := p.seen
	for _, field := range p.fields {
		seen.Fields = append(seen.Fields, field.evidence())
	}
	if p.elem != nil {
		elem := p.elem.evidence()
		seen.Elem = &elem
	}
	return seen
}

// build returns the value that begins at text[at], in the row with that index,
// and where it ends. The place has its type.
func (p *place) build(text string, at, row int) (value.Value, int) {
	start := at
	if text[at] == 'n' {
		return value.JSONNull, at + len("null")
	}
	switch p.typ.Kind {
	case value.KindList:
		// A long list that grew as it was read would take several times its memory.
		elem := p.elem
		if elem.made == nil {
			elem.made = make([]value.Value, 0, elem.count())
		}
		from := len(elem.made)
		for at++; text[at] != ']'; {
			if text[at] == ',' {
				at++
			}
			var v value.Value
			v, at = elem.build(text, at, row)
			elem.made = append(elem.made, v)
		}
		return value.List(slices.Clip(elem.made[from:])).WithSource(text[start : at+1]), at + 1
	case value.KindStruct:
		fields := make([]value.Value, len(p.fields))
		next := 0
		for at++; text[at] != '}'; {
			if text[at] == ',' {
				at++
			}
			end := scalarEnd(text, at)
			field := p.field(text[at:end], next)
			next = field + 1
			fields[field], at = p.fields[field].build(text, end+1, row)
		}
		return value.Struct(fields).WithSource(text[start : at+1]), at + 1
	case value.KindNull:
		// An object without a key in any row.
		return value.Struct(nil).WithSource("{}"), at + len("{}")
	case value.KindJSON:
		end := valueEnd(text, at)
		return value.JSON(text[start:end]), end
	}
	end := scalarEnd(text, at)
	return p.scalar(text[start:end], row), end
}

// valueEnd returns where the value ends that begins at text[at].
func valueEnd(text string, at int) int {
	depth := 0
	for {
		switch text[at] {
		case '{', '[':
			depth++
			at++
		case '}', ']':
			depth--
			at++
		case ',', ':':
			at++
			continue
		case '"':
			at = scalarEnd(text, at)
		default:
			at = scalarEnd(text, at)
		}
		if depth == 0 {
			return at
		}
	}
}

// scalar returns a value that is not null, nested or mixed.
func (p *place) scalar(text string, row int) value.Value {
	switch p.typ.Kind {
	case value.KindBoolean:
		return value.Boolean(text == "true")
	case value.KindBigInt:
		n, _ := strconv.ParseInt(text, 10, 64)
		return value.BigInt(n).WithSource(text)
	case value.KindHugeInt:
		return hugeInt(text).WithSource(text)
	case value.KindDouble:
		// The error is about a number past the range, which becomes an infinity.
		f, _ := strconv.ParseFloat(text, 64)
		if text == "-0" {
			f = 0 // a whole number has no negative zero
		} else if isWhole(text) && strconv.FormatFloat(f, 'f', 0, 64) != text {
			p.seen.Rounded++
			if p.seen.FirstRounded == nil {
				p.seen.FirstRounded = &value.Example{Row: row, Text: text}
			}
		}
		return value.Double(f).WithSource(text)
	}
	s := unquote(text)
	if p.typ.Kind == value.KindVarchar {
		return value.Varchar(s)
	}
	// readForms has seen that the cast reads it.
	v, _ := value.Cast(value.Varchar(trim(s)), value.VarcharType, p.typ, nil)
	return v.WithSource(s)
}

// hugeInt reads a whole number in the range of a HUGEINT.
func hugeInt(text string) value.Value {
	var hi, lo uint64
	for _, c := range []byte(strings.TrimPrefix(text, "-")) {
		over, low := bits.Mul64(lo, 10)
		sum, carry := bits.Add64(low, uint64(c-'0'), 0)
		hi, lo = hi*10+over+carry, sum
	}
	if text[0] == '-' {
		var borrow uint64
		lo, borrow = bits.Sub64(0, lo, 0)
		hi, _ = bits.Sub64(0, hi, borrow)
	}
	return value.HugeInt(int64(hi), lo) // #nosec G115 -- two's complement reinterpretation
}
