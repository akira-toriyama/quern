// Package load reads the JSON input into a value.Table: it finds the rows,
// names the columns after the keys and decides each column's type from every
// value in it. It knows no SQL. A caller can say which columns and which place
// in the input a query uses, and gets the same rows and types as without that.
//
// The whole input is read before any type is decided, so a value in the last
// row counts as much as one in the first. It is read once and never held as a
// whole: only the values of the columns that are kept stay in memory, and the
// names of the keys inside the others.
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
// The types are those that DuckDB 2.0.1 gives to the whole input, except for the
// differences that docs/duckdb-differences.md lists: D-009 for empty arrays and
// objects, D-011 for large whole numbers, D-012 for objects, D-014 for dates and
// D-015 for keys that differ only in case. A nested value is a LIST or a STRUCT,
// and a place where the values are of different kinds is a JSON.
//
// Each value keeps the text that the input has for it, because a query prints a
// value that it does not change as it was written.
package load

import (
	"io"
	"slices"
	"strings"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

// maxKept is how many bytes of memory the values of a query can take, as size.go
// counts them. Measured just below the limit, as the peak memory footprint that
// macOS reports: reading everything and printing it takes 1.5 to 2.6 GB, whether
// the input is one array of 22.5 million numbers, 10.9 million rows of one number
// or 1,480 texts of 1 MB (2026-12-24).
// Two rare inputs take more. One text of 1.5 GB is 3.8 GB to read and 5.3 GB to
// print, because a row is written in one piece. Those texts of 1 MB in an array
// beside a value that is no object are 6.0 GB to read (2026-12-23): arraysAsRows
// writes the array a second time.
const maxKept = 1_500_000_000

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
	// Exclude are the names of columns that the query leaves out of all the
	// others, as in `select * exclude (body)`. Their values are not kept, and the
	// table does not have them. A name stands only for the key with the same
	// spelling, because one in another case is another column. If the rows are
	// not objects, none of them has the key: the table then has no column.
	Exclude []string
	// Limit is how many bytes of memory the values can take, or 0 for 1.5 GB
	// (maxKept). It is there for tests, which cannot fill that much.
	Limit int64
}

// uses reports whether the values of the column with that name are kept.
func (o Options) uses(name string) bool {
	if slices.Contains(o.Exclude, name) {
		return false
	}
	return o.Columns == nil || slices.ContainsFunc(o.Columns, func(used string) bool { return equalFold(used, name) })
}

// Input is what was read.
type Input struct {
	// Table has the columns that Options asks for. A row is there even if
	// it has none of them.
	Table value.Table
	// Names are the names of all columns, in the order in which their keys first
	// appear, also of those that Table leaves out.
	Names []string
	// Inner are the keys inside the columns that Table leaves out, column by
	// column. The keys of one place are in the order in which they first appear,
	// each followed by those inside it. They tell where a name is that is no
	// column: `lane` in the 300 objects of items[], or `phase` in status. The keys
	// inside a column of Table are in its type instead. If the rows are not
	// objects, their keys are inside the column json. With Options.Place, these are
	// the keys below that place alone.
	Inner []InnerKey
	// InnerCut reports that Inner does not have every key, so a name that it does
	// not have can still be in the input. inner.go has the limits. Two rare inputs
	// lose keys too: several arrays that are one row each, and rows of which only
	// some are objects, for the keys inside a column that the query names.
	InnerCut bool
	// Open reports that the input had no rows, so nothing says which columns
	// it has: any name might be one. The binder then accepts every column
	// name and warns that it could not check them.
	Open bool
	// Empty says why there are no rows.
	Empty Empty
	// NoPlace is set if Options.Place leads nowhere. The table is then empty,
	// and Open is not set.
	NoPlace *NoPlace
	// Outer is set if the input is one object, and not an array or several
	// values, and Options.Place is empty: the input is then one row, and Outer
	// says where a list of objects in it is.
	Outer *Outer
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

// Warnings tells an empty array, which is an answer, from an input that has none.
// place is Options.Place.
func (in *Input) Warnings(place []string) []diag.Warning {
	switch in.Empty {
	case NoValue:
		return []diag.Warning{{
			Kind:    diag.InputEmpty,
			Message: "the input is empty, not even an empty JSON array: the command before the pipe found nothing or failed",
			Hint:    "run that command alone and check its exit code",
		}}
	case OnlyNull:
		what := "the input"
		if len(place) > 0 {
			names := make([]string, len(place))
			for i, name := range place {
				names[i] = sqlName(name)
			}
			what = strings.Join(names, ".") + " in the input"
		}
		return []diag.Warning{{Kind: diag.InputNull, Message: what + " is null, which quern reads as no rows"}}
	}
	return nil
}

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
	limit := opts.Limit
	if limit == 0 {
		limit = maxKept
	}
	return newReader(r, opts, limit).input()
}

// input reads all of the input.
func (rd *reader) input() (*Input, error) {
	opts := rd.opts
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
	in, used := &Input{}, opts.uses
	if sheet.others > 0 || len(sheet.names) == 0 {
		if !rd.all {
			in.Inner, in.InnerCut = sheet.innerOfRows()
		}
		sheet = sheet.oneColumn(rd.all)
		used = func(string) bool { return rd.all }
	} else {
		in.Inner, in.InnerCut = sheet.innerOfColumns()
	}
	in.Names = sheet.names
	var err error
	in.Table, err = rd.table(sheet, used)
	if err != nil {
		return nil, err
	}
	if rd.order.values == 1 && rd.order.kind == '{' && len(opts.Place) == 0 {
		in.Outer = outer(sheet, in.Table)
	}
	return in, nil
}

// arraysAsRows returns the sheet in which each of the arrays is one row. The
// rows of sh that are in none of them stay rows. Without all, the text of the
// new rows is empty, because the query does not use it. Like oneColumn and
// table, it takes the rows out of sh, so that their memory is free again.
func (sh *sheet) arraysAsRows(arrays []span, all bool) *sheet {
	joined := &sheet{others: len(sh.rows)}
	// The keys of an element are remembered as those of a row, so the path to them
	// would be wrong now.
	keys, cut := sh.innerOfRows()
	joined.inner.cut = cut || len(keys) > 0
	add := func(rows [][]cell) {
		for i, row := range rows {
			joined.add([]cell{{col: whole, text: sh.text(row, all)}})
			rows[i] = nil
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
			sh.rows[array.from+i] = nil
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
	for i, row := range sh.rows {
		one.add([]cell{{text: sh.text(row, all)}})
		sh.rows[i] = nil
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
func (rd *reader) table(sh *sheet, used func(name string) bool) (value.Table, error) {
	var t value.Table
	var places []*place
	const unused = -1
	slots := make([]int, len(sh.names))
	for col, name := range sh.names {
		slots[col] = unused
		if used(name) {
			slots[col] = len(places)
			places = append(places, &place{kept: &rd.kept})
			t.Columns = append(t.Columns, value.Field{Name: name})
		}
	}
	slot := func(c cell) int {
		if c.col == whole {
			return unused // null, in a table of objects
		}
		return slots[c.col]
	}
	for i, row := range sh.rows {
		for _, c := range row {
			if to := slot(c); to != unused {
				if _, err := places[to].add(c.text, 0, i); err != nil {
					return t, rd.tooManyKeys(t.Columns[to].Name)
				}
			}
		}
	}
	for i, p := range places {
		t.Columns[i].Type = p.decide()
	}
	if err := rd.checkTable(places, t.Columns, len(sh.rows)); err != nil {
		return t, err
	}
	t.Rows = make([][]value.Value, len(sh.rows))
	for i, row := range sh.rows {
		t.Rows[i] = make([]value.Value, len(places))
		for _, c := range row {
			if to := slot(c); to != unused {
				t.Rows[i][to], _ = places[to].build(c.text, 0, i)
			}
		}
		sh.rows[i] = nil
	}
	for _, p := range places {
		t.Seen = append(t.Seen, p.evidence())
	}
	return t, nil
}
