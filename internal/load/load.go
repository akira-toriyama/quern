// Package load reads the JSON input into a value.Table: it finds the rows,
// names the columns after the keys and decides each column's type from every
// value in it. It knows no SQL. A caller can say which columns and which place
// in the input a query uses, and gets the same rows and types as without that.
//
// The whole input is read before any type is decided, so a value in the last
// row counts as much as one in the first. It is read once and never held as a
// whole: only the values of the columns that are kept stay in memory.
//
// # Rows
//
//   - One array: its elements are the rows. One object is one row.
//   - Several values one after another, with or without line breaks between
//     them: if each is an object, an array of objects or an empty array, all of
//     the objects are rows. Otherwise each value is one row, as in DuckDB.
//   - Nothing, only null, or only empty arrays: no rows. Input.Empty says which.
//
// A row is an object, and each of its keys is a column, or it is null, and NULL
// in every column. If any row is something else, or no row has a key, the table
// has one column, json, which holds the rows themselves.
//
// # The text of a value
//
// A nested value and a value of a column that mixes types are JSON, kept as
// text in one spelling: on one line, with only the escapes that JSON needs, and
// with every digit of a number. Three words in it are not JSON, because DuckDB
// reads them: NaN, Infinity and -Infinity stand for a number.
//
// # Types
//
// This build infers four types: VARCHAR for a column of strings, BIGINT for
// integers that fit in 64 bits, BOOLEAN for true and false, and DuckDB's
// "NULL" type for a key that is null in every row. Any other column (nested,
// fractional or mixed) is JSON.
package load

import (
	"encoding/json/jsontext"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

// maxKept is how many bytes the text of the kept values can have in total:
// 1 GB, until it is set from a measurement of the memory that a query takes.
const maxKept = 1_000_000_000

// inputTooLarge is the kind of the error for an input that passes a limit.
// Package diag does not have it yet.
const inputTooLarge diag.Kind = "input-too-large"

// Options say which part of the input a query uses. The zero value is all of
// it.
type Options struct {
	// Place are the keys that lead to the rows: data and items for
	// `from stdin.data.items`. Read then returns what it would return for the
	// value there alone. If the input has several rows, the rows of their values
	// follow one another, and a null or a missing value has none. A key is found
	// by its spelling, or else in another case if only one key matches.
	Place []string
	// Columns are the names of the columns that the query uses, or nil for all
	// of them. The table has the columns whose name is one of these in any case,
	// so that the caller can choose between two that differ only in case.
	Columns []string
}

func (o Options) uses(name string) bool {
	return slices.ContainsFunc(o.Columns, func(used string) bool { return equalFold(used, name) })
}

// Input is what was read.
type Input struct {
	// Table has the columns that Options.Columns asks for. A row is there even if
	// it has none of them.
	Table value.Table
	// Names are the names of all columns, in the order in which their keys first
	// appear, also of those that Table leaves out.
	Names []string
	// Open reports that the input had no rows, so nothing says which columns
	// it has: any name might be one. The binder then accepts every column
	// name and warns that it could not check them.
	Open bool
	// Empty says why there are no rows.
	Empty Empty
	// NoPlace is set if Options.Place leads nowhere. The table is then empty,
	// and Open is not set.
	NoPlace *NoPlace
}

// Empty is what an input without rows was.
type Empty uint8

// The reasons for no rows. They differ in what a caller should be told: a
// command that found nothing prints an empty array or null, and one that failed
// often prints nothing at all.
const (
	// NotEmpty: there are rows.
	NotEmpty Empty = iota
	// NoValue: the input has no bytes, or only white space.
	NoValue
	// OnlyNull: the input is null, or the place holds null in every row.
	OnlyNull
	// EmptyArray: the input or the place holds empty arrays.
	EmptyArray
)

// NoPlace says where Options.Place stops matching the input.
type NoPlace struct {
	// Depth is the index in Place of the first name that is not a key.
	Depth int
	// Keys are the keys that the input has at that point, in the order in which
	// they first appear. If two or more of them match the name in another case,
	// it is not clear which one is meant. There are none if no value at that
	// point is an object.
	Keys []string
}

// Read reads all of r. The error is a *diag.Error: input-parse when the text is
// not JSON, input-too-large when the values that Options asks for or their
// nesting pass a limit, and internal when r itself fails.
func Read(r io.Reader, opts Options) (*Input, error) {
	return read(r, opts, maxKept)
}

func read(r io.Reader, opts Options, limit int64) (*Input, error) {
	rd := newReader(r, opts, limit)
	if err := rd.readAll(); err != nil {
		return nil, err
	}
	sheet, null := &rd.root.sheet, rd.order.onlyNull()
	switch {
	case rd.order.values == 0:
		return &Input{Open: true, Empty: NoValue}, nil
	case null:
		sheet.rows = nil
	case len(opts.Place) > 0 && rd.rows > 0:
		place, missing := rd.place()
		if missing != nil {
			return &Input{NoPlace: missing}, nil
		}
		sheet, null = &place.sheet, place.null && !place.array
	case rd.order.oneArrayPerRow():
		sheet = sheet.arraysAsRows(rd.order.arrays, rd.all)
	}
	if len(sheet.rows) == 0 {
		empty := EmptyArray
		if null {
			empty = OnlyNull
		}
		return &Input{Open: true, Empty: empty}, nil
	}
	if sheet.others > 0 || len(sheet.names) == 0 {
		sheet = sheet.oneColumn(rd.all)
	}
	in := &Input{Names: sheet.names}
	in.Table = sheet.table(func(name string) bool { return opts.Columns == nil || opts.uses(name) })
	return in, nil
}

// arraysAsRows returns the sheet in which each of the arrays is one row. The
// rows of sh that are in none of them stay rows. Without all, the text of the
// new rows is empty, because the query does not use it.
func (sh *sheet) arraysAsRows(arrays []span, all bool) *sheet {
	joined := &sheet{others: len(sh.rows)}
	add := func(rows [][]cell) {
		for _, row := range rows {
			joined.add([]cell{{col: whole, text: sh.text(row, all)}})
		}
	}
	at := 0
	for _, array := range arrays {
		add(sh.rows[at:array.from])
		var b strings.Builder
		b.WriteByte('[')
		for i, row := range sh.rows[array.from:array.to] {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(sh.text(row, all))
		}
		b.WriteByte(']')
		joined.add([]cell{{col: whole, text: b.String()}})
		at = array.to
	}
	add(sh.rows[at:])
	return joined
}

// oneColumn returns the sheet with the rows of sh in the column json.
func (sh *sheet) oneColumn(all bool) *sheet {
	one := &sheet{names: []string{valuesColumn}}
	for _, row := range sh.rows {
		one.add([]cell{{text: sh.text(row, all)}})
	}
	return one
}

// text returns a row as JSON, or "" if its values were not kept.
func (sh *sheet) text(row []cell, all bool) string {
	if len(row) == 1 && row[0].col == whole {
		return row[0].text
	}
	if !all {
		return ""
	}
	var b strings.Builder
	b.WriteByte('{')
	for i, c := range row {
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(quote([]byte(sh.names[c.col])))
		b.WriteByte(':')
		b.WriteString(c.text)
	}
	b.WriteByte('}')
	return b.String()
}

// table returns the columns of sh that used accepts, with their types.
func (sh *sheet) table(used func(name string) bool) value.Table {
	var t value.Table
	const unused = -1
	slots := make([]int, len(sh.names))
	for col, name := range sh.names {
		slots[col] = unused
		if used(name) {
			slots[col] = len(t.Columns)
			t.Columns = append(t.Columns, value.Field{Name: name})
		}
	}
	tallies := make([]tally, len(t.Columns))
	for _, row := range sh.rows {
		for _, c := range row {
			if c.col != whole && slots[c.col] != unused {
				tallies[slots[c.col]].add(c.text)
			}
		}
	}
	converts := make([]func(string) value.Value, len(t.Columns))
	for i, n := range tallies {
		t.Columns[i].Type, converts[i] = n.infer()
	}
	t.Rows = make([][]value.Value, len(sh.rows))
	for i, row := range sh.rows {
		t.Rows[i] = make([]value.Value, len(t.Columns))
		for _, c := range row {
			if c.col != whole && slots[c.col] != unused && c.text != "null" {
				t.Rows[i][slots[c.col]] = converts[slots[c.col]](c.text)
			}
		}
	}
	return t
}

// tally counts the values of a column by what they are.
type tally struct{ strs, ints, bools, others int }

func (n *tally) add(text string) {
	switch text[0] {
	case 'n':
	case '"':
		n.strs++
	case 't', 'f':
		n.bools++
	default:
		if _, ok := bigInt(text); ok {
			n.ints++
		} else {
			n.others++
		}
	}
}

// infer decides the type of the column, and returns how to convert the text of
// one of its values that is not null.
func (n tally) infer() (value.Type, func(string) value.Value) {
	switch total := n.strs + n.ints + n.bools + n.others; total {
	case 0:
		return value.NullType, nil
	case n.strs:
		return value.VarcharType, func(text string) value.Value {
			if !strings.Contains(text, `\`) {
				return value.Varchar(text[1 : len(text)-1])
			}
			// The scanner wrote text, so unquoting cannot fail.
			s, _ := jsontext.AppendUnquote(nil, text)
			return value.Varchar(string(s))
		}
	case n.ints:
		return value.BigIntType, func(text string) value.Value {
			i, _ := bigInt(text)
			return value.BigInt(i)
		}
	case n.bools:
		return value.BooleanType, func(text string) value.Value { return value.Boolean(text == "true") }
	default:
		return value.JSONType, value.JSON
	}
}

// bigInt reads a JSON number that is written as an integer and fits in 64
// bits. It reads the digits, never a float64, so no digit is lost.
func bigInt(text string) (int64, bool) {
	n, err := strconv.ParseInt(text, 10, 64)
	return n, err == nil
}
