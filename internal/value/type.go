// Package value holds quern's SQL types and values: Type says what a column or
// an expression is, Value is one datum, and Table is the rows under named,
// typed columns. Every stage of a query passes these to the next, so the
// layout here is the contract between them.
//
// The types are DuckDB's, and the set is the one a query can reach by reading
// JSON, writing a literal and comparing: a kind that only a CAST produces is
// added together with the CAST.
//
// What the values mean is DuckDB 2.0.1's too, and lives here so that every
// stage agrees on it:
//
//   - NumberLiteral and NegateLiteral type a number as the query wrote it.
//   - MixType and CompareType give the one type that two types are brought to,
//     for values that share a place and for the two sides of a comparison.
//   - CheckCast says whether a conversion exists and Cast converts one value,
//     reading and printing times in the query's zone (Zone).
//   - Eq, Lt and the rest compare two values of one type with SQL's NULL; And,
//     Or and Not are its logic; Order is ORDER BY; Value.AppendKey gives the
//     groups of GROUP BY and DISTINCT.
//
// A column that mixes types is where quern differs (json.go).
//
// A conversion that DuckDB has and this package lacks is an error that says
// so (diag.UnsupportedSyntax), never another answer. The tests state what
// DuckDB answered and the SQL that gave it; duckdb_test.go says how to
// measure again.
//
// It does no I/O and knows no SQL syntax.
package value

import (
	"slices"
	"strings"

	"github.com/akira-toriyama/quern/internal/keyword"
)

// Kind is the family of a Type, and the tag that says which payload a Value
// carries.
type Kind uint8

// The kinds, under their DuckDB names. KindNull is the zero Kind, so the zero
// Type is the type of a bare NULL and the zero Value is SQL NULL.
const (
	// KindNull is DuckDB's "NULL" type: the type of the NULL literal and of a
	// JSON key that is null in every row.
	KindNull Kind = iota
	KindBoolean
	// KindInteger is the 32-bit INTEGER. JSON never infers it; an integer
	// literal that fits has it.
	KindInteger
	KindBigInt
	// KindHugeInt is the signed 128-bit integer. A JSON column that mixes
	// negative and non-negative integers, or holds one past BIGINT, has it.
	// Type.DoubleInDuckDB marks the columns that are a DOUBLE in DuckDB.
	KindHugeInt
	// KindUHugeInt is the unsigned 128-bit integer: only a literal from 2^127
	// up has it.
	KindUHugeInt
	// KindBigNum is the unbounded integer: only a literal from 2^128 up has it.
	KindBigNum
	KindDouble
	// KindDecimal is DECIMAL(width, scale): the type of a literal with a
	// decimal point and no exponent.
	KindDecimal
	KindVarchar
	KindDate
	KindTime
	KindTimestamp
	// KindTimestampTZ is TIMESTAMP WITH TIME ZONE: an instant, without the
	// offset it was written with.
	KindTimestampTZ
	KindUUID
	KindList
	KindStruct
	KindMap
	// KindJSON is a value kept as JSON text: a column whose rows disagree on
	// their type has it.
	KindJSON
	// KindStringLiteral is the type of a quoted string in the query until the
	// expression around it settles one. DuckDB converts such a string to the
	// type it meets where it refuses a VARCHAR: coalesce(n, '5') is a BIGINT,
	// and coalesce(n, id) is an error. Only name and type resolution uses it:
	// a string that meets no other type is a VARCHAR, and no plan, Value or
	// Table column has this kind.
	KindStringLiteral
	// KindNumber is the type in which a JSON is compared with a number or a
	// BOOLEAN: every number, unrounded. DuckDB has no such type and rounds the
	// JSON to the type of the other side. Only CompareType returns it, and no
	// Table column has it. A value cast to it is a HUGEINT if it is a whole
	// number in the range of one, and otherwise a DOUBLE. Elem is BOOLEAN if the
	// other side is one, and then a string such as "true" is converted too.
	//
	// Elem is HUGEINT where a HUGEINT is compared with a DECIMAL. A value cast
	// to that one is a DECIMAL with every digit of the number, also past the 38
	// that a DECIMAL type holds, so neither side is rounded and none fails.
	//
	// Without an Elem it is also the type in which a text of the input is
	// compared with a HUGEINT that DuckDB has as a DOUBLE (Type.DoubleInDuckDB).
	KindNumber
	// KindDocument is a JSON that a query makes: what to_json, json_extract and
	// -> return. It is the type JSON of DuckDB, as KindJSON is, and a kind of its
	// own because its rules are DuckDB's, where those of a column that mixes
	// types are quern's (D-013 in docs/duckdb-differences.md). As a text it is
	// its JSON, with the quotes of a string. A null in it is a value and no NULL.
	// It shares a place with another one and with a NULL, and with no other type.
	//
	// The binder lets a query do with it only what has the answer of DuckDB under
	// the rules that a query of quern knows, so nothing compares two of them.
	// Compare and AppendKey still do what DuckDB does, and go by the text.
	KindDocument
)

// Type is a SQL type. Compare two with Equal, not ==.
type Type struct {
	Kind Kind
	// Elem is the element type of a LIST and the value type of a MAP. KindNumber
	// says what it means there. In a JSON it is what the arrays hold, for the
	// Fields of the objects in them, or nil.
	Elem *Type
	// Key is the key type of a MAP.
	Key *Type
	// Fields are the fields of a STRUCT, in their order.
	//
	// In a JSON that a column of the input has, they are the keys of all objects
	// at that place: each with the spelling of the input, in the order in which
	// they first appear, with the type JSON and its own Fields and Elem. A name in
	// a query is then resolved once for the column and not in each row. They are
	// not part of the type: Equal and String ignore them.
	Fields []Field
	// Width and Scale are the digits of a DECIMAL: in all, and after the point.
	Width, Scale uint8
	// Allowed is the closed set of values a schema declares for this position,
	// or nil when none is declared. It is not part of the type: Equal ignores
	// it. It rides on the type so that it follows a nested field or a list
	// element through name resolution without a second tree.
	Allowed []Value
	// DoubleInDuckDB marks a HUGEINT that DuckDB has as a DOUBLE: a place of the
	// input with a whole number outside 64 bits, which is 2^64 or more, or below
	// -2^63 (D-011 in docs/duckdb-differences.md). The values keep every digit,
	// and the rules of rules.go bring the type to what a DOUBLE comes to in
	// DuckDB wherever that is not a whole number. It is not part of the type:
	// Equal and String ignore it, and no cast looks at it.
	DoubleInDuckDB bool
	// NullInDuckDB marks a NULL that DuckDB has as a "NULL" too: a place of the
	// input that is null in every row, a NULL that the query writes, and what
	// DuckDB makes of those without giving it a type, as closed.owner,
	// list_min(closed) and tags[null]. DuckDB knows from the type that such a
	// value is NULL, so nothing that reads it converts a value, and a place in
	// it is a NULL before a row is read.
	//
	// A NULL without the mark is something else in DuckDB. It may be a JSON: a
	// key of an object that has no key in any row (NoKeys), what a list holds that
	// has no element in any row, and a place in either (D-009 in
	// docs/duckdb-differences.md). DuckDB reads such a value in each row, and
	// converts it wherever it is compared or given to a function, which can fail.
	// It may be a VARCHAR: an element of a NULL, as closed[1] (D-010). Or DuckDB
	// refuses it, as date_trunc, which cannot choose a form for a NULL.
	//
	// Package load sets the mark, and so does the binder for a NULL that the query
	// writes. A type that is copied keeps it, as that of a field and of a column of
	// a query in FROM. Two NULLs that share a place keep it where both have it
	// (MixType), and a function gives it to a result that DuckDB has as a "NULL"
	// (package fn). Any other NULL is without it, which is the side that stops
	// nothing in quern that stops DuckDB. It is not part of the type: Equal and
	// String ignore it, and no cast looks at it. The binder looks at it for where
	// DuckDB tests a condition (bind/wanted.go) and for what a place in the value
	// reads, and median for its type: a DOUBLE of a "NULL", as in DuckDB, and of
	// any other NULL that NULL.
	NullInDuckDB bool
	// Inferred marks a value of the input, which has the type that the values of
	// the input gave it, as no schema declares one: a date there was a string in
	// the JSON (D-022 in docs/duckdb-differences.md). Package load sets it on the
	// type of each place, also inside a list or an object, and a type that is
	// copied keeps it: that of a field, an element or a slice of such a value,
	// and of a column of a query in FROM that carries it unchanged. The binder
	// gives it to what a function returns of it unchanged, as max, list_max and
	// list_sort do (fn.Keep). A value that the query makes has a type without it
	// (Made). It is not part of the type: Equal and String ignore it, and no cast
	// looks at it.
	Inferred bool
	// Written marks a VARCHAR that coalesce made of a date, a time or a UUID of
	// the input and a text beside it: each value is the string that the input
	// has, or that text (D-022 in docs/duckdb-differences.md). DuckDB has the
	// value as the date, and stops at the text or refuses the call. So a query
	// only prints such a value, tests it with IS NULL and passes it on, as it
	// does with a JSON that it made (bind/passed.go). Package fn sets the mark on
	// what coalesce returns, and a type that is copied keeps it: that of an
	// element of a list of them, and of a column of a query in FROM. It is not
	// part of the type: Equal and String ignore it, and no cast looks at it.
	Written bool
}

// Made returns t as the type of a value that the query makes, such as the
// result of a function: without the mark Inferred, also on the types inside it.
// A t without the mark comes back as it is.
func (t Type) Made() Type {
	if !t.inferredInside() {
		return t
	}
	t.Inferred = false
	if t.Elem != nil {
		elem := t.Elem.Made()
		t.Elem = &elem
	}
	if t.Key != nil {
		key := t.Key.Made()
		t.Key = &key
	}
	if t.Fields != nil {
		fields := make([]Field, len(t.Fields))
		for i, f := range t.Fields {
			fields[i] = Field{Name: f.Name, Type: f.Type.Made()}
		}
		t.Fields = fields
	}
	return t
}

// inferredInside reports whether t or a type inside it has the mark Inferred.
func (t Type) inferredInside() bool {
	return t.Inferred ||
		t.Elem != nil && t.Elem.inferredInside() ||
		t.Key != nil && t.Key.inferredInside() ||
		slices.ContainsFunc(t.Fields, func(f Field) bool { return f.Type.inferredInside() })
}

// Field is a named, typed member: a field of a STRUCT or a column of a Table.
type Field struct {
	Name string
	Type Type
}

// EqualName reports whether two names of columns or fields are the same without
// regard to case. Only the case of ASCII letters is ignored, as in DuckDB: É and
// é are two names. A caller looks for the same spelling first (D-015 in
// docs/duckdb-differences.md).
func EqualName(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		if a[i] != b[i] && lower(a[i]) != lower(b[i]) {
			return false
		}
	}
	return true
}

// pairFields returns the index in b of the partner of each field of a, or -1.
// Fields with the same spelling pair up first, and then those whose names differ
// only in case. No field has two partners.
func pairFields(a, b []Field) []int {
	pairs, used := make([]int, len(a)), make([]bool, len(b))
	for i := range pairs {
		pairs[i] = -1
	}
	for _, same := range [...]func(a, b string) bool{func(a, b string) bool { return a == b }, EqualName} {
		for i, f := range a {
			for j := 0; j < len(b) && pairs[i] < 0; j++ {
				if !used[j] && same(f.Name, b[j].Name) {
					pairs[i], used[j] = j, true
				}
			}
		}
	}
	return pairs
}

// The types that take no parameter.
var (
	NullType          = Type{Kind: KindNull}
	BooleanType       = Type{Kind: KindBoolean}
	IntegerType       = Type{Kind: KindInteger}
	BigIntType        = Type{Kind: KindBigInt}
	HugeIntType       = Type{Kind: KindHugeInt}
	UHugeIntType      = Type{Kind: KindUHugeInt}
	BigNumType        = Type{Kind: KindBigNum}
	DoubleType        = Type{Kind: KindDouble}
	VarcharType       = Type{Kind: KindVarchar}
	DateType          = Type{Kind: KindDate}
	TimeType          = Type{Kind: KindTime}
	TimestampType     = Type{Kind: KindTimestamp}
	TimestampTZType   = Type{Kind: KindTimestampTZ}
	UUIDType          = Type{Kind: KindUUID}
	JSONType          = Type{Kind: KindJSON}
	DocumentType      = Type{Kind: KindDocument}
	StringLiteralType = Type{Kind: KindStringLiteral}
)

// NullIn returns the type of what a value of the type t holds where t is a NULL,
// which has no row with a value to say it: a place in it, or an element of it.
// It is a NULL, and a "NULL" in DuckDB too where t is one (NullInDuckDB).
func NullIn(t Type) Type {
	return Type{Kind: KindNull, NullInDuckDB: t.Kind == KindNull && t.NullInDuckDB}
}

// HoldsDocument reports whether t is a JSON that a query makes (KindDocument),
// or has one in it: in a list, in a field or in a map.
func (t Type) HoldsDocument() bool {
	switch t.Kind {
	case KindDocument:
		return true
	case KindList:
		return t.Elem.HoldsDocument()
	case KindMap:
		return t.Key.HoldsDocument() || t.Elem.HoldsDocument()
	case KindStruct:
		return slices.ContainsFunc(t.Fields, func(f Field) bool { return f.Type.HoldsDocument() })
	}
	return false
}

// HoldsWritten reports whether t is a text that a query only prints and passes
// on (Written), or has one in it: in a list, in a field or in a map.
func (t Type) HoldsWritten() bool {
	switch t.Kind {
	case KindVarchar:
		return t.Written
	case KindList:
		return t.Elem.HoldsWritten()
	case KindMap:
		return t.Key.HoldsWritten() || t.Elem.HoldsWritten()
	case KindStruct:
		return slices.ContainsFunc(t.Fields, func(f Field) bool { return f.Type.HoldsWritten() })
	}
	return false
}

// WrittenAs returns t, the type of a value that is one of the values of the
// type from, with the mark Written wherever from has it at the same place: on
// itself, or inside a list, a map or the field of the same name. What passes a
// value on, as coalesce does, gives its result the marks of each argument so.
func (t Type) WrittenAs(from Type) Type {
	if t.Kind != from.Kind || !from.HoldsWritten() {
		return t
	}
	t.Written = t.Written || from.Written
	if t.Elem != nil && from.Elem != nil {
		elem := t.Elem.WrittenAs(*from.Elem)
		t.Elem = &elem
	}
	if t.Key != nil && from.Key != nil {
		key := t.Key.WrittenAs(*from.Key)
		t.Key = &key
	}
	if t.Kind == KindStruct {
		fields := slices.Clone(t.Fields)
		for i, j := range pairFields(fields, from.Fields) {
			if j >= 0 {
				fields[i].Type = fields[i].Type.WrittenAs(from.Fields[j].Type)
			}
		}
		t.Fields = fields
	}
	return t
}

// NotWritten returns t without the mark Written, also on the types inside it:
// the type to which a value is converted, which is no value that is passed on.
func (t Type) NotWritten() Type {
	if !t.HoldsWritten() {
		return t
	}
	t.Written = false
	if t.Elem != nil {
		elem := t.Elem.NotWritten()
		t.Elem = &elem
	}
	if t.Key != nil {
		key := t.Key.NotWritten()
		t.Key = &key
	}
	if t.Fields != nil {
		fields := slices.Clone(t.Fields)
		for i := range fields {
			fields[i].Type = fields[i].Type.NotWritten()
		}
		t.Fields = fields
	}
	return t
}

// NoKeys reports whether t is the type of an object that has no key in any row
// of the input: a STRUCT without fields. It is an object as any other, so what
// refuses an object refuses it, and it is equal to another one without a key.
// Nothing says what a key of it would hold, so a field of it is a NULL that fits
// any type, as an element of a list that is empty in every row is (D-009 in
// docs/duckdb-differences.md). DuckDB has such an object as a JSON. Only a place
// of the input has the type, and what the query makes of such places alone.
func (t Type) NoKeys() bool {
	return t.Kind == KindStruct && len(t.Fields) == 0
}

// DecimalOf returns DECIMAL(width, scale).
func DecimalOf(width, scale uint8) Type {
	return Type{Kind: KindDecimal, Width: width, Scale: scale}
}

// ListOf returns the type of a list of elem.
func ListOf(elem Type) Type {
	return Type{Kind: KindList, Elem: &elem}
}

// StructOf returns the STRUCT with the given fields, in that order.
func StructOf(fields ...Field) Type {
	return Type{Kind: KindStruct, Fields: fields}
}

// MapOf returns MAP(key, val).
func MapOf(key, val Type) Type {
	return Type{Kind: KindMap, Key: &key, Elem: &val}
}

// Equal reports whether t and u are the same type. Allowed, DoubleInDuckDB,
// NullInDuckDB, Inferred and Written do not count, and neither do the Fields and
// the Elem of a JSON.
func (t Type) Equal(u Type) bool {
	if t.Kind != u.Kind {
		return false
	}
	switch t.Kind {
	case KindDecimal:
		return t.Width == u.Width && t.Scale == u.Scale
	case KindList:
		return t.Elem.Equal(*u.Elem)
	case KindMap:
		return t.Key.Equal(*u.Key) && t.Elem.Equal(*u.Elem)
	case KindStruct:
		if len(t.Fields) != len(u.Fields) {
			return false
		}
		for i, f := range t.Fields {
			if f.Name != u.Fields[i].Name || !f.Type.Equal(u.Fields[i].Type) {
				return false
			}
		}
	}
	return true
}

var scalarNames = [...]string{
	KindNull:          `"NULL"`,
	KindBoolean:       "BOOLEAN",
	KindInteger:       "INTEGER",
	KindBigInt:        "BIGINT",
	KindHugeInt:       "HUGEINT",
	KindUHugeInt:      "UHUGEINT",
	KindBigNum:        "BIGNUM",
	KindDouble:        "DOUBLE",
	KindVarchar:       "VARCHAR",
	KindDate:          "DATE",
	KindTime:          "TIME",
	KindTimestamp:     "TIMESTAMP",
	KindTimestampTZ:   "TIMESTAMP WITH TIME ZONE",
	KindUUID:          "UUID",
	KindJSON:          "JSON",
	KindStringLiteral: "STRING_LITERAL",
	KindNumber:        "number",
	KindDocument:      "JSON",
}

// String returns the type as DuckDB's DESCRIBE prints it, for example
// STRUCT(id BIGINT, tags VARCHAR[]).
func (t Type) String() string {
	var b strings.Builder
	t.write(&b)
	return b.String()
}

func (t Type) write(b *strings.Builder) {
	switch t.Kind {
	case KindDecimal:
		b.WriteString("DECIMAL(")
		writeUint8(b, t.Width)
		b.WriteByte(',')
		writeUint8(b, t.Scale)
		b.WriteByte(')')
	case KindList:
		t.Elem.write(b)
		b.WriteString("[]")
	case KindMap:
		b.WriteString("MAP(")
		t.Key.write(b)
		b.WriteString(", ")
		t.Elem.write(b)
		b.WriteByte(')')
	case KindStruct:
		b.WriteString("STRUCT(")
		for i, f := range t.Fields {
			if i > 0 {
				b.WriteString(", ")
			}
			writeFieldName(b, f.Name)
			b.WriteByte(' ')
			f.Type.write(b)
		}
		b.WriteByte(')')
	default:
		if int(t.Kind) < len(scalarNames) {
			b.WriteString(scalarNames[t.Kind])
		}
	}
}

func writeUint8(b *strings.Builder, n uint8) {
	if n >= 100 {
		b.WriteByte('0' + n/100)
	}
	if n >= 10 {
		b.WriteByte('0' + n/10%10)
	}
	b.WriteByte('0' + n%10)
}

// writeFieldName quotes a name that is not a plain identifier or that is a
// keyword of any class, reserved or not ("type", "value"), as DuckDB does.
func writeFieldName(b *strings.Builder, name string) {
	if isPlainIdentifier(name) && keyword.Lookup(name) == 0 {
		b.WriteString(name)
		return
	}
	b.WriteByte('"')
	b.WriteString(strings.ReplaceAll(name, `"`, `""`))
	b.WriteByte('"')
}

func isPlainIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		letter := c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		if !letter && (i == 0 || c < '0' || c > '9') {
			return false
		}
	}
	return true
}
