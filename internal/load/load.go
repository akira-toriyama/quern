// Package load reads the JSON input into a value.Table: it finds the rows,
// names the columns after the keys and decides each column's type from every
// value in it. It knows no SQL: what a query asks for does not change what is
// loaded.
//
// The whole input is read before any type is decided, so a value in the last
// row counts as much as one in the first.
//
// This build infers four types: VARCHAR for a column of strings, BIGINT for
// integers that fit in 64 bits, BOOLEAN for true and false, and DuckDB's
// "NULL" type for a key that is null in every row. Any other column (nested,
// fractional or mixed) is JSON, kept as text. Rows must be objects.
package load

import (
	"encoding/json/jsontext"
	"errors"
	"io"
	"strconv"
	"strings"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

// Input is what was read.
type Input struct {
	Table value.Table
	// Open reports that the input had no rows, so nothing says which columns
	// it has: any name might be one. The binder then accepts every column
	// name and warns that it could not check them.
	Open bool
}

// Read reads rows until r ends. The input is a JSON array of objects, one
// object, or objects one after another (NDJSON). A column is created for each
// key in the order the keys first appear, and a row without the key has NULL
// there.
//
// The error is a *diag.Error: input-parse when the text is not JSON,
// unsupported-syntax when it is JSON this build does not read, and internal
// when r itself fails.
func Read(r io.Reader) (*Input, error) {
	rd := &reader{dec: jsontext.NewDecoder(r), index: map[string]int{}}
	if err := rd.readAll(); err != nil {
		return nil, classify(err)
	}
	in := &Input{Open: len(rd.rows) == 0}
	in.Table.Columns = make([]value.Field, len(rd.names))
	in.Table.Rows = make([][]value.Value, len(rd.rows))
	for i := range in.Table.Rows {
		in.Table.Rows[i] = make([]value.Value, len(rd.names))
	}
	for col, name := range rd.names {
		typ, convert := rd.infer(col)
		in.Table.Columns[col] = value.Field{Name: name, Type: typ}
		for i, raw := range rd.rows {
			if col < len(raw) && raw[col] != nil && raw[col].Kind() != jsontext.KindNull {
				in.Table.Rows[i][col] = convert(raw[col])
			}
		}
	}
	return in, nil
}

type reader struct {
	dec   *jsontext.Decoder
	names []string
	index map[string]int
	// rows holds the raw value of each cell, by column. A row read before a
	// later column appeared is shorter than names, and a key the row lacks is
	// nil.
	rows [][]jsontext.Value
}

func (rd *reader) readAll() error {
	for {
		switch rd.dec.PeekKind() {
		case jsontext.KindBeginArray:
			if _, err := rd.dec.ReadToken(); err != nil {
				return err
			}
			for rd.dec.PeekKind() != jsontext.KindEndArray {
				if err := rd.row(); err != nil {
					return err
				}
			}
			if _, err := rd.dec.ReadToken(); err != nil {
				return err
			}
		case jsontext.KindInvalid:
			// The end of the input, or text that is not JSON: reading the
			// token says which.
			if _, err := rd.dec.ReadToken(); err != io.EOF {
				return err
			}
			return nil
		default:
			if err := rd.row(); err != nil {
				return err
			}
		}
	}
}

func (rd *reader) row() error {
	switch kind := rd.dec.PeekKind(); kind {
	case jsontext.KindBeginObject:
	case jsontext.KindBeginArray, jsontext.KindString, jsontext.KindNumber,
		jsontext.KindNull, jsontext.KindTrue, jsontext.KindFalse:
		return diag.Errorf(diag.UnsupportedSyntax,
			"row %d of the input is %s: this build reads only rows that are objects", len(rd.rows)+1, describe(kind))
	default:
		// Not the start of a value: the input ends inside an array, or the
		// text is not JSON. Reading the token gives the decoder's error.
		if _, err := rd.dec.ReadToken(); err != nil {
			return err
		}
		return diag.Errorf(diag.InputParse, "the input is not valid JSON")
	}
	if _, err := rd.dec.ReadToken(); err != nil {
		return err
	}
	row := make([]jsontext.Value, len(rd.names))
	for rd.dec.PeekKind() != jsontext.KindEndObject {
		key, err := rd.dec.ReadToken()
		if err != nil {
			return err
		}
		// The decoder's next read voids key, so its name is taken first.
		name := key.String()
		val, err := rd.dec.ReadValue()
		if err != nil {
			return err
		}
		col, ok := rd.index[name]
		if !ok {
			col = len(rd.names)
			rd.index[name] = col
			rd.names = append(rd.names, name)
			row = append(row, nil)
		}
		// The decoder reuses the buffer behind val on its next read.
		row[col] = val.Clone()
	}
	if _, err := rd.dec.ReadToken(); err != nil {
		return err
	}
	rd.rows = append(rd.rows, row)
	return nil
}

func describe(kind jsontext.Kind) string {
	switch kind {
	case jsontext.KindBeginArray:
		return "an array"
	case jsontext.KindString:
		return "a string"
	case jsontext.KindNumber:
		return "a number"
	case jsontext.KindNull:
		return "null"
	default:
		return "a boolean"
	}
}

// infer decides the type of column col from every row, and returns how to
// convert one of its values that is not null.
func (rd *reader) infer(col int) (value.Type, func(jsontext.Value) value.Value) {
	strs, ints, bools, others := 0, 0, 0, 0
	for _, raw := range rd.rows {
		if col >= len(raw) || raw[col] == nil {
			continue
		}
		switch raw[col].Kind() {
		case jsontext.KindNull:
		case jsontext.KindString:
			strs++
		case jsontext.KindTrue, jsontext.KindFalse:
			bools++
		case jsontext.KindNumber:
			if _, ok := bigInt(raw[col]); ok {
				ints++
			} else {
				others++
			}
		default:
			others++
		}
	}
	switch total := strs + ints + bools + others; {
	case total == 0:
		return value.NullType, nil
	case strs == total:
		return value.VarcharType, func(raw jsontext.Value) value.Value {
			// raw is a string the decoder accepted, so unquoting cannot fail.
			s, _ := jsontext.AppendUnquote(nil, raw)
			return value.Varchar(string(s))
		}
	case ints == total:
		return value.BigIntType, func(raw jsontext.Value) value.Value {
			n, _ := bigInt(raw)
			return value.BigInt(n)
		}
	case bools == total:
		return value.BooleanType, func(raw jsontext.Value) value.Value {
			return value.Boolean(raw.Kind() == jsontext.KindTrue)
		}
	default:
		return value.JSONType, func(raw jsontext.Value) value.Value {
			// raw is a value the decoder accepted, so compacting cannot fail.
			_ = raw.Compact()
			return value.JSON(string(raw))
		}
	}
}

// bigInt reads a JSON number that is written as an integer and fits in 64
// bits. It reads the digits, never a float64, so no digit is lost.
func bigInt(raw jsontext.Value) (int64, bool) {
	s := string(raw)
	if strings.ContainsAny(s, ".eE") {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}

func classify(err error) error {
	if de, ok := errors.AsType[*diag.Error](err); ok {
		return de
	}
	if _, ok := errors.AsType[*jsontext.SyntacticError](err); ok || errors.Is(err, io.ErrUnexpectedEOF) {
		return diag.Errorf(diag.InputParse, "the input is not valid JSON: %s", strings.TrimPrefix(err.Error(), "jsontext: "))
	}
	// The decoder wraps the reader's error in its own; the reader's is the one
	// that says what happened.
	for inner := errors.Unwrap(err); inner != nil; inner = errors.Unwrap(err) {
		err = inner
	}
	return diag.Errorf(diag.Internal, "read the input: %v", err)
}
