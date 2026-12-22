package jsonschema

import (
	"encoding/json/jsontext"
	"errors"
	"io"
	"math"
	"net/url"
	"strconv"
	"strings"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

// types is a set of the types that JSON Schema tells apart.
type types uint8

const (
	nullType types = 1 << iota
	booleanType
	integerType
	// fractionType is a number that is not an integer.
	fractionType
	stringType
	arrayType
	objectType

	numberType = integerType | fractionType
	anyType    = nullType | booleanType | numberType | stringType | arrayType | objectType
)

var typeNames = map[string]types{
	"null":    nullType,
	"boolean": booleanType,
	"integer": integerType,
	"number":  numberType,
	"string":  stringType,
	"array":   arrayType,
	"object":  objectType,
}

// node is one JSON value of the document.
type node struct {
	at jsontext.Pointer
	// name is the last part of at: the key of an object member, or the index
	// of an array element.
	name string
	// seq numbers the nodes in the order of the document.
	seq  int
	kind jsontext.Kind
	// raw is the text of a value that is not an object or an array.
	raw jsontext.Value
	// kids are the members of an object or the elements of an array.
	kids []*node
}

// anything is the schema that says nothing.
var anything = &node{kind: jsontext.KindTrue}

func (n *node) isTrue() bool   { return n.kind == jsontext.KindTrue }
func (n *node) isFalse() bool  { return n.kind == jsontext.KindFalse }
func (n *node) isObject() bool { return n.kind == jsontext.KindBeginObject }
func (n *node) isArray() bool  { return n.kind == jsontext.KindBeginArray }

// allowsAll reports whether n, as a schema, is true or {}.
func (n *node) allowsAll() bool { return n.isTrue() || n.isObject() && len(n.kids) == 0 }

// kid returns the member or the element called name, or nil.
func (n *node) kid(name string) *node {
	for _, k := range n.kids {
		if k.name == name {
			return k
		}
	}
	return nil
}

// str returns the text of a string.
func (n *node) str() (string, bool) {
	if n.kind != jsontext.KindString {
		return "", false
	}
	// raw is a string that the decoder accepted, so unquoting cannot fail.
	s, _ := jsontext.AppendUnquote(nil, n.raw)
	return string(s), true
}

// typeOf returns the one type that the value n has. 1.0 and 1e2 are integers.
func (n *node) typeOf() types {
	switch n.kind {
	case jsontext.KindNull:
		return nullType
	case jsontext.KindTrue, jsontext.KindFalse:
		return booleanType
	case jsontext.KindString:
		return stringType
	case jsontext.KindBeginArray:
		return arrayType
	case jsontext.KindBeginObject:
		return objectType
	}
	if !strings.ContainsAny(string(n.raw), ".eE") {
		return integerType
	}
	if f, err := strconv.ParseFloat(string(n.raw), 64); err == nil && f == math.Trunc(f) {
		return integerType
	}
	return fractionType
}

// value returns the scalar n as a value of kind, which fits its JSON type.
// ok is false when the number is out of the range of the kind.
func (n *node) value(kind value.Kind) (v value.Value, ok bool) {
	switch kind {
	case value.KindBoolean:
		return value.Boolean(n.isTrue()), true
	case value.KindBigInt:
		if i, err := strconv.ParseInt(string(n.raw), 10, 64); err == nil {
			return value.BigInt(i), true
		}
		// The digits were read above, so that a float64 loses none of them.
		// What is left is written like 1.0 or 1e2, or is out of range. A number
		// just below the range rounds to its lower end, so that end is out too.
		f, err := strconv.ParseFloat(string(n.raw), 64)
		return value.BigInt(int64(f)), err == nil && f > -1<<63 && f < 1<<63
	case value.KindDouble:
		f, err := strconv.ParseFloat(string(n.raw), 64)
		return value.Double(f), err == nil
	default:
		s, ok := n.str()
		return value.Varchar(s), ok
	}
}

// typeNames reads n as the value of the keyword type.
func (n *node) typeNames() (types, error) {
	names := []*node{n}
	if n.isArray() {
		names = n.kids
	}
	var set types
	for _, name := range names {
		s, ok := name.str()
		if !ok {
			return 0, name.errorf("is %s, and type is a name or an array of names", name.describe())
		}
		t, ok := typeNames[s]
		if !ok {
			return 0, name.errorf("is %q, and the types are null, boolean, integer, number, string, array and object", s)
		}
		set |= t
	}
	if set == 0 {
		return 0, n.errorf("is an empty array, which allows no value")
	}
	return set, nil
}

func (n *node) describe() string {
	switch n.kind {
	case jsontext.KindNull:
		return "null"
	case jsontext.KindTrue, jsontext.KindFalse:
		return "a boolean"
	case jsontext.KindString:
		return "a string"
	case jsontext.KindNumber:
		return "a number"
	case jsontext.KindBeginArray:
		if len(n.kids) == 0 {
			return "an empty array"
		}
		return "an array"
	default:
		return "an object"
	}
}

// errorf returns a schema-parse error whose message starts with the place of n.
func (n *node) errorf(format string, args ...any) *diag.Error {
	return diag.Errorf(diag.SchemaParse, "the schema at #%s "+format, append([]any{n.at}, args...)...)
}

// target finds what the value of a $ref names.
func (rd *reader) target(ref *node) (*node, error) {
	s, ok := ref.str()
	if !ok {
		return nil, ref.errorf("is %s, and a $ref is a string", ref.describe())
	}
	fragment, local := strings.CutPrefix(s, "#")
	path, err := url.PathUnescape(fragment)
	at := jsontext.Pointer(path)
	if !local || err != nil || path != "" && path[0] != '/' || !at.IsValid() {
		return nil, ref.errorf("is %q, and quern follows a $ref only to a path in the same file, such as #/$defs/name", s)
	}
	n := rd.root
	for name := range at.Tokens() {
		if n = n.kid(name); n == nil {
			return nil, ref.errorf("is %q, and the schema has nothing there", s)
		}
	}
	return n, nil
}

// parse reads the document.
func parse(r io.Reader) (*node, error) {
	p := parser{dec: jsontext.NewDecoder(r)}
	root, err := p.node("")
	if err == io.EOF {
		return nil, diag.Errorf(diag.SchemaParse, "the schema is empty")
	}
	if err != nil {
		return nil, classify(err)
	}
	if _, err := p.dec.ReadToken(); err == nil {
		return nil, diag.Errorf(diag.SchemaParse, "the schema is more than one JSON value")
	} else if err != io.EOF {
		return nil, classify(err)
	}
	return root, nil
}

type parser struct {
	dec *jsontext.Decoder
	seq int
}

func (p *parser) node(at jsontext.Pointer) (*node, error) {
	n := &node{at: at, name: at.LastToken(), seq: p.seq, kind: p.dec.PeekKind()}
	p.seq++
	var end jsontext.Kind
	switch n.kind {
	case jsontext.KindBeginObject:
		end = jsontext.KindEndObject
	case jsontext.KindBeginArray:
		end = jsontext.KindEndArray
	default:
		raw, err := p.dec.ReadValue()
		// The decoder reuses the buffer behind raw on its next read.
		n.raw = raw.Clone()
		return n, err
	}
	if _, err := p.dec.ReadToken(); err != nil {
		return nil, err
	}
	for p.dec.PeekKind() != end {
		name := strconv.Itoa(len(n.kids))
		if n.isObject() {
			key, err := p.dec.ReadToken()
			if err != nil {
				return nil, err
			}
			name = key.String()
		}
		kid, err := p.node(at.AppendToken(name))
		if err != nil {
			return nil, err
		}
		n.kids = append(n.kids, kid)
	}
	_, err := p.dec.ReadToken()
	return n, err
}

// classify tells a document that is not JSON from a reader that failed.
func classify(err error) error {
	if _, ok := errors.AsType[*jsontext.SyntacticError](err); ok || errors.Is(err, io.ErrUnexpectedEOF) {
		return diag.Errorf(diag.SchemaParse, "the schema is not valid JSON: %s", strings.TrimPrefix(err.Error(), "jsontext: "))
	}
	// The decoder wraps the reader's error in its own; the reader's is the one
	// that says what happened.
	for inner := errors.Unwrap(err); inner != nil; inner = errors.Unwrap(err) {
		err = inner
	}
	return diag.Errorf(diag.Internal, "read the schema: %v", err)
}
