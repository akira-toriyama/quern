// Package render writes a result table as text: tab-separated lines (TSV) or
// a JSON array (JSON). It decides the output format and nothing else: it knows
// no SQL, and what it is given to print is already the final result.
//
// The text never depends on where it goes: no colour, no alignment, no row
// left out, whether the writer is a terminal or a pipe. ShortTSV and ShortJSON
// cut long cells, and return what they cut for the caller to report.
//
// Both formats print a value the same way:
//
//   - A value that kept the string it was read from is that string.
//   - A computed TIMESTAMPTZ is RFC 3339 in the time zone of the table. A
//     computed TIMESTAMP has no offset, so it is RFC 3339 without one:
//     2026-12-16T17:10:00.
//   - A LIST, a STRUCT or a MAP is JSON on one line, with null for a NULL
//     inside it.
//   - Any other value is value.Value.Text.
package render

import (
	"bytes"
	"encoding/json/jsontext"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/akira-toriyama/quern/internal/value"
)

// ShortWidth is how many characters ShortTSV and ShortJSON keep of a cell that
// has more. A character is a Unicode code point. 40 stands until it is measured
// on real output.
const ShortWidth = 40

// Clipped is what ShortTSV or ShortJSON cut.
type Clipped struct {
	// Cells is the number of cells that were cut.
	Cells int
	// Columns names each column with a cut cell, in the order of the table.
	Columns []string
}

// TSV writes t as tab-separated lines: the column names, then one line per
// row. NULL is written NULL. Inside a name or a value, a tab, a newline, a
// carriage return and a backslash are written \t, \n, \r and \\ (the escapes
// of jq's @tsv), so a line break always ends a row and a tab always ends a
// cell. A table with no columns writes nothing.
//
// The whole text reaches w in one Write, so a failure leaves w with all of the
// result or none of it. The error is the writer's own.
func TSV(w io.Writer, t value.Table) error {
	_, err := writeTSV(w, t, 0)
	return err
}

// ShortTSV is TSV with each cell of more than ShortWidth characters cut to its
// first ShortWidth and ended with "…". The characters are counted before the
// escapes, so a cut never splits one. The column names are not cut.
func ShortTSV(w io.Writer, t value.Table) (Clipped, error) {
	return writeTSV(w, t, ShortWidth)
}

// JSON writes t as one JSON array with an object per row, one row per line.
// Like TSV, it makes one Write and returns the writer's own error.
//
// The form of a number is that of DuckDB 2.0.1 with -json. A column of HUGEINT,
// UHUGEINT, BIGNUM or DECIMAL is written as strings, and the same types inside
// a LIST, a STRUCT or a MAP as numbers. A DOUBLE that is not finite is NaN,
// Infinity or -Infinity, which strict JSON parsers reject. The digits and the
// exponent of any other DOUBLE are those of value.Value.Text.
func JSON(w io.Writer, t value.Table) error {
	_, err := writeJSON(w, t, 0)
	return err
}

// ShortJSON is JSON with the cells cut that ShortTSV cuts. A cut cell is a
// string whatever its type, so the output stays JSON: a long list becomes the
// first ShortWidth characters of its text and "…".
func ShortJSON(w io.Writer, t value.Table) (Clipped, error) {
	return writeJSON(w, t, ShortWidth)
}

func writeTSV(w io.Writer, t value.Table, width int) (Clipped, error) {
	if len(t.Columns) == 0 {
		return Clipped{}, nil
	}
	p := newPrinter(t, width)
	var out bytes.Buffer
	for i, col := range t.Columns {
		writeCell(&out, i, col.Name)
	}
	out.WriteByte('\n')
	for _, row := range t.Rows {
		for i, v := range row {
			text, _ := p.clip(i, p.text(t.Columns[i].Type, v))
			writeCell(&out, i, text)
		}
		out.WriteByte('\n')
	}
	if _, err := w.Write(out.Bytes()); err != nil {
		return Clipped{}, err
	}
	return p.clipped(), nil
}

var escapes = strings.NewReplacer(`\`, `\\`, "\t", `\t`, "\n", `\n`, "\r", `\r`)

func writeCell(out *bytes.Buffer, i int, text string) {
	if i > 0 {
		out.WriteByte('\t')
	}
	out.WriteString(escapes.Replace(text))
}

func writeJSON(w io.Writer, t value.Table, width int) (Clipped, error) {
	p := newPrinter(t, width)
	out := []byte{'['}
	for r, row := range t.Rows {
		if r > 0 {
			out = append(out, ",\n"...)
		}
		out = append(out, '{')
		for i, v := range row {
			if i > 0 {
				out = append(out, ',')
			}
			out = appendString(out, t.Columns[i].Name)
			out = append(out, ':')
			out = p.appendCell(out, i, v)
		}
		out = append(out, '}')
	}
	out = append(out, "]\n"...)
	if _, err := w.Write(out); err != nil {
		return Clipped{}, err
	}
	return p.clipped(), nil
}

// printer turns the values of one table into text.
type printer struct {
	columns []value.Field
	zone    *time.Location
	// width is the number of characters after which a cell is cut, or 0 to cut
	// none.
	width int
	// cuts counts the cells that were cut, by column.
	cuts []int
}

func newPrinter(t value.Table, width int) *printer {
	zone := t.Zone
	if zone == nil {
		zone = time.UTC
	}
	return &printer{columns: t.Columns, zone: zone, width: width, cuts: make([]int, len(t.Columns))}
}

// clip cuts the text of a cell in column col and reports whether it did.
func (p *printer) clip(col int, text string) (string, bool) {
	if p.width == 0 {
		return text, false
	}
	n := 0
	for at := range text {
		if n == p.width {
			p.cuts[col]++
			return text[:at] + "…", true
		}
		n++
	}
	return text, false
}

func (p *printer) clipped() Clipped {
	var c Clipped
	for col, n := range p.cuts {
		if n > 0 {
			c.Cells += n
			c.Columns = append(c.Columns, p.columns[col].Name)
		}
	}
	return c
}

// text is v as a cell of TSV shows it, before the escapes and the cut.
func (p *printer) text(typ value.Type, v value.Value) string {
	switch v.Kind() {
	case value.KindList, value.KindStruct, value.KindMap:
		return string(p.appendNested(nil, typ, v))
	case value.KindTimestamp, value.KindTimestampTZ:
		if _, ok := v.Source(); !ok {
			return p.rfc3339(v)
		}
	case value.KindDecimal:
		// DuckDB leaves out the 0 before the point when the type has no digit
		// there: .5 is a DECIMAL(1,1). A Value does not know its width.
		if typ.Width == typ.Scale {
			return strings.Replace(v.Text(), "0.", ".", 1)
		}
	}
	return v.Text()
}

func (p *printer) rfc3339(v value.Value) string {
	at := time.UnixMicro(v.Int64()).UTC()
	if v.Kind() == value.KindTimestamp {
		return at.Format("2006-01-02T15:04:05.999999")
	}
	// An offset in RFC 3339 has no seconds. DuckDB reads one that has them, so
	// a table can have such a zone: in UTC the instant stays right.
	if _, offset := at.In(p.zone).Zone(); offset%60 == 0 {
		at = at.In(p.zone)
	}
	return at.Format(time.RFC3339Nano)
}

// appendCell appends a cell of JSON: a value that is not inside another one.
func (p *printer) appendCell(out []byte, col int, v value.Value) []byte {
	typ := p.columns[col].Type
	if p.width > 0 {
		if text, cut := p.clip(col, p.text(typ, v)); cut {
			return appendString(out, text)
		}
	}
	switch v.Kind() {
	case value.KindHugeInt, value.KindUHugeInt, value.KindBigNum, value.KindDecimal:
		return appendString(out, p.text(typ, v))
	}
	return p.appendNested(out, typ, v)
}

// appendNested appends v as DuckDB's to_json writes it, which is also how a
// value is written inside a LIST, a STRUCT or a MAP.
func (p *printer) appendNested(out []byte, typ value.Type, v value.Value) []byte {
	switch v.Kind() {
	case value.KindNull:
		return append(out, "null"...)
	case value.KindBoolean, value.KindInteger, value.KindBigInt, value.KindHugeInt,
		value.KindUHugeInt, value.KindBigNum, value.KindJSON:
		return append(out, v.Text()...)
	case value.KindDouble:
		return appendDouble(out, v)
	case value.KindDecimal:
		// to_json converts a DECIMAL of up to 15 digits, which a DOUBLE holds
		// exactly, and keeps the digits of a longer one: 1.50 is 1.5 as a
		// DECIMAL(15,2) and 1.50 as a DECIMAL(16,2).
		if typ.Width > 15 {
			return append(out, v.Text()...)
		}
		f, _ := strconv.ParseFloat(v.Text(), 64) // the text of a DECIMAL is always a number
		return appendDouble(out, value.Double(f))
	case value.KindList:
		out = append(out, '[')
		for i, elem := range v.Elems() {
			if i > 0 {
				out = append(out, ',')
			}
			out = p.appendNested(out, *typ.Elem, elem)
		}
		return append(out, ']')
	case value.KindStruct:
		out = append(out, '{')
		for i, field := range v.Elems() {
			if i > 0 {
				out = append(out, ',')
			}
			out = appendString(out, typ.Fields[i].Name)
			out = append(out, ':')
			out = p.appendNested(out, typ.Fields[i].Type, field)
		}
		return append(out, '}')
	case value.KindMap:
		out = append(out, '{')
		entries := v.Elems()
		for i := 0; i < len(entries); i += 2 {
			if i > 0 {
				out = append(out, ',')
			}
			out = appendString(out, p.text(*typ.Key, entries[i]))
			out = append(out, ':')
			out = p.appendNested(out, *typ.Elem, entries[i+1])
		}
		return append(out, '}')
	}
	return appendString(out, p.text(typ, v))
}

func appendDouble(out []byte, v value.Value) []byte {
	switch f := v.Float64(); {
	case math.IsNaN(f):
		return append(out, "NaN"...)
	case math.IsInf(f, 1):
		return append(out, "Infinity"...)
	case math.IsInf(f, -1):
		return append(out, "-Infinity"...)
	}
	return append(out, v.Text()...)
}

// appendString appends s as a JSON string. The error of AppendQuote only says
// that it replaced bytes that are not UTF-8, which JSON cannot hold.
func appendString(out []byte, s string) []byte {
	out, _ = jsontext.AppendQuote(out, s)
	return out
}
