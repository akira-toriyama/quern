// Package render writes a result table as text: tab-separated lines (TSV) or
// a JSON array (JSON). It decides the output format and nothing else: it knows
// no SQL, and what it is given to print is already the final result.
//
// The text never depends on where it goes: no colour, no alignment, no row
// left out, whether the writer is a terminal or a pipe. What a reader cannot
// tell from the text alone is in the Output that Render returns, before any of
// the text is written.
//
// Both formats print a value the same way:
//
//   - A value that kept the text it was read from is that text. So a number has
//     the digits, and an object the keys, that the input gave it.
//   - A computed TIMESTAMPTZ is RFC 3339 in the time zone of the table. A
//     computed TIMESTAMP has no offset, so it is RFC 3339 without one:
//     2026-12-16T17:10:00.
//   - A LIST, a STRUCT, a MAP or a JSON is standard JSON on one line, with null
//     for a NULL inside it. It is the same in both formats, so a DOUBLE that is
//     not finite has two spellings in TSV: the "NaN", "Infinity" or "-Infinity"
//     of JSON inside such a value, whatever the input wrote, and
//     value.Value.Text in a cell of its own.
//   - Any other value is value.Value.Text, with one exception: a DECIMAL that
//     has no digit before the point is .5 in TSV, as in DuckDB, and 0.5 in
//     JSON, which has no other form.
package render

import (
	"encoding/json/jsontext"
	"io"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/akira-toriyama/quern/internal/value"
)

// ShortWidth is how many characters Format.Short keeps of a cell that has more. A
// character is a Unicode code point. 40 stands until it is measured on real output.
const ShortWidth = 40

// Format says how a table is written. The zero value is TSV.
//
// TSV has a line with the column names, then one line per row. NULL is written
// \N, as in PostgreSQL's COPY. A line break always ends a row and a tab always
// ends a cell: inside a name or a string, a tab, a newline, a carriage return
// and a backslash are written \t, \n, \r and \\, the escapes of jq's @tsv, so
// no string is written \N. The JSON of a LIST, a STRUCT, a MAP or a JSON is
// written as it is, so that `cut -f2 | jq .` reads it: JSON has those escapes
// itself, and value.JSON is on one line. A table with no columns writes
// nothing.
type Format struct {
	// JSON writes one JSON array with an object per row, one row per line. A
	// table with two columns of one name gives objects that have a key twice, so
	// the caller refuses such a table first.
	//
	// The output is always standard JSON (RFC 8259), so it differs from what
	// DuckDB 2.0.1 prints with -json:
	//
	//   - A number of any type is a JSON number with all of its digits, and the
	//     Report counts those that a reader may round. With -json, a column of
	//     HUGEINT, UHUGEINT, BIGNUM or DECIMAL is strings, and sum(n) is a HUGEINT:
	//     jq would compare it as text.
	//   - A DOUBLE that is not finite is the string "NaN", "Infinity" or
	//     "-Infinity", and the Report counts its cell. -json writes the bare word.
	//     A number of the input that no DOUBLE holds, such as 1e400, stays a number.
	//   - A NULL in a list of JSON is null. -json writes NULL.
	JSON bool
	// Short cuts each cell of more than ShortWidth characters to its first
	// ShortWidth and ends it with "…". The characters are counted before the
	// escapes of TSV, so a cut never splits one of those. In JSON a cut cell is a
	// string whatever its type, so the output stays JSON: a long list becomes the
	// first ShortWidth characters of its text and "…". The column names are not
	// cut.
	Short bool
}

// chunkSize is how much text is put together before it is written. A row is
// never split, so a chunk with a long row is larger.
const chunkSize = 1 << 20

// Output is a table as text that is not written yet.
type Output struct {
	Report Report
	Size   Size
	// ZoneUsed says that the text has a computed TIMESTAMPTZ, which is printed in
	// the time zone of the table.
	ZoneUsed bool

	table  value.Table
	format Format
	// text is all of the text if it fits in one chunk, and otherwise nil.
	text []byte
}

// Size is how long the text is.
type Size struct {
	Bytes, Characters int64
	// Column is the name of the column that takes the most of the text, and
	// InColumn how many bytes that is, in JSON with the name in each row.
	Column   string
	InColumn int64
}

// Render makes the text of t and says what is in it. A text that is longer than
// chunkSize is not kept, because it can take as much memory as the table: Write
// then makes it a second time, piece by piece.
func Render(t value.Table, f Format) *Output {
	p := newPrinter(t, f)
	var text []byte
	kept := true
	_ = p.table(t, func(chunk []byte, last bool) error {
		p.size.Bytes += int64(len(chunk))
		p.size.Characters += int64(utf8.RuneCount(chunk))
		kept = kept && last
		text = chunk
		return nil
	})
	if !kept {
		text = nil
	}
	for i, bytes := range p.inColumn {
		if i == 0 || bytes > p.size.InColumn {
			p.size.Column, p.size.InColumn = t.Columns[i].Name, bytes
		}
	}
	return &Output{Report: p.report(), Size: p.size, ZoneUsed: p.zoneUsed, table: t, format: f, text: text}
}

// Write writes the text to w. The only thing that can fail is w, and the error
// is its own. A text of up to chunkSize reaches w in one call, and a longer one
// in several that each end with a row.
func (o *Output) Write(w io.Writer) error {
	write := func(chunk []byte, _ bool) error {
		_, err := w.Write(chunk)
		return err
	}
	switch {
	case o.Size.Bytes == 0:
		return nil
	case o.text != nil:
		return write(o.text, true)
	}
	return newPrinter(o.table, o.format).table(o.table, write)
}

// table makes the text of t and passes it to flush in chunks, which are valid
// until flush returns. last marks the end.
func (p *printer) table(t value.Table, flush func(chunk []byte, last bool) error) error {
	row, end := p.tsvRow, ""
	var out []byte
	if p.format.JSON {
		row, end = p.jsonRow, "]\n"
		out = append(out, '[')
	} else {
		if len(t.Columns) == 0 {
			return nil
		}
		for i, col := range t.Columns {
			out = append(tab(out, i), escapes.Replace(col.Name)...)
		}
		out = append(out, '\n')
	}
	for i, cells := range t.Rows {
		out = row(out, i, cells)
		if len(out) >= chunkSize && i < len(t.Rows)-1 {
			if err := flush(out, false); err != nil {
				return err
			}
			out = out[:0]
		}
	}
	return flush(append(out, end...), true)
}

// tab begins the cell of column i.
func tab(out []byte, i int) []byte {
	if i > 0 {
		out = append(out, '\t')
	}
	return out
}

func (p *printer) tsvRow(out []byte, _ int, row []value.Value) []byte {
	for i, v := range row {
		out = tab(out, i)
		from := len(out)
		out = p.tsvCell(out, i, v)
		p.inColumn[i] += int64(len(out) - from)
	}
	return append(out, '\n')
}

func (p *printer) tsvCell(out []byte, col int, v value.Value) []byte {
	typ := p.columns[col].Type
	switch {
	case v.IsNull():
		return append(out, `\N`...)
	case !isJSON(v):
		text, _ := p.clip(col, p.text(typ, v))
		return append(out, escapes.Replace(text)...)
	case p.format.Short:
		if text, cut := p.clip(col, p.text(typ, v)); cut {
			return append(out, text...)
		}
	}
	p.inspect(col, v)
	return p.appendValue(out, typ, v)
}

func (p *printer) jsonRow(out []byte, r int, row []value.Value) []byte {
	if r > 0 {
		out = append(out, ",\n"...)
	}
	out = append(out, '{')
	for i, v := range row {
		if i > 0 {
			out = append(out, ',')
		}
		from := len(out)
		out = append(appendString(out, p.columns[i].Name), ':')
		out = p.jsonCell(out, i, v)
		p.inColumn[i] += int64(len(out) - from)
	}
	return append(out, '}')
}

var escapes = strings.NewReplacer(`\`, `\\`, "\t", `\t`, "\n", `\n`, "\r", `\r`)

// isJSON reports whether a cell of TSV holds v as JSON.
func isJSON(v value.Value) bool {
	switch v.Kind() {
	case value.KindList, value.KindStruct, value.KindMap, value.KindJSON:
		return true
	}
	return false
}

// printer turns the values of one table into text.
type printer struct {
	columns []value.Field
	zone    *time.Location
	format  Format

	size Size
	// inColumn is how many bytes each column takes.
	inColumn []int64
	zoneUsed bool
	// The parts of the Report.
	clipped, nonFinite, imprecise tally
	rounded                       *Rounded
}

func newPrinter(t value.Table, f Format) *printer {
	zone := t.Zone
	if zone == nil {
		zone = time.UTC
	}
	return &printer{
		columns: t.Columns, zone: zone, format: f,
		inColumn: make([]int64, len(t.Columns)),
		clipped:  make(tally, len(t.Columns)), nonFinite: make(tally, len(t.Columns)), imprecise: make(tally, len(t.Columns)),
	}
}

// clip cuts the text of a cell in column col and reports whether it did.
func (p *printer) clip(col int, text string) (string, bool) {
	if !p.format.Short {
		return text, false
	}
	n := 0
	for at := range text {
		if n == ShortWidth {
			p.clipped[col]++
			return text[:at] + "…", true
		}
		n++
	}
	return text, false
}

func (p *printer) report() Report {
	return Report{
		Clipped:   p.clipped.cells(p.columns),
		NonFinite: p.nonFinite.cells(p.columns),
		Imprecise: p.imprecise.cells(p.columns),
		Rounded:   p.rounded,
	}
}

// text is v as a cell of TSV shows it, before the escapes and the cut.
func (p *printer) text(typ value.Type, v value.Value) string {
	switch v.Kind() {
	case value.KindList, value.KindStruct, value.KindMap, value.KindJSON:
		return string(p.appendValue(nil, typ, v))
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
	p.zoneUsed = true
	// An offset in RFC 3339 has no seconds. DuckDB reads one that has them, so
	// a table can have such a zone: in UTC the instant stays right.
	if _, offset := at.In(p.zone).Zone(); offset%60 == 0 {
		at = at.In(p.zone)
	}
	return at.Format(time.RFC3339Nano)
}

func (p *printer) jsonCell(out []byte, col int, v value.Value) []byte {
	typ := p.columns[col].Type
	if p.format.Short {
		if text, cut := p.clip(col, p.text(typ, v)); cut {
			return appendString(out, text)
		}
	}
	p.inspect(col, v)
	return p.appendValue(out, typ, v)
}

// inspect counts a cell of column col that is written as JSON for the Report.
func (p *printer) inspect(col int, v value.Value) {
	var found numbers
	found.inspect(v)
	if found.nonFinite {
		p.nonFinite[col]++
	}
	if found.imprecise {
		p.imprecise[col]++
	}
	if found.written != "" && p.rounded == nil {
		p.rounded = &Rounded{Column: p.columns[col].Name, Written: found.written, Float: found.float}
	}
}

// appendValue appends v as JSON, the same way as a cell and inside a LIST, a
// STRUCT or a MAP.
func (p *printer) appendValue(out []byte, typ value.Type, v value.Value) []byte {
	if text, ok := writtenJSON(v); ok {
		return appendJSON(out, text)
	}
	switch v.Kind() {
	case value.KindNull:
		return append(out, "null"...)
	case value.KindBoolean, value.KindInteger, value.KindBigInt, value.KindHugeInt,
		value.KindUHugeInt, value.KindBigNum, value.KindDecimal:
		return append(out, v.Text()...)
	case value.KindDouble:
		if name, ok := nonFinite(v.Float64()); ok {
			return appendString(out, name)
		}
		return append(out, v.Text()...)
	case value.KindList:
		out = append(out, '[')
		for i, elem := range v.Elems() {
			if i > 0 {
				out = append(out, ',')
			}
			out = p.appendValue(out, *typ.Elem, elem)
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
			out = p.appendValue(out, typ.Fields[i].Type, field)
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
			out = p.appendValue(out, *typ.Elem, entries[i+1])
		}
		return append(out, '}')
	}
	return appendString(out, p.text(typ, v))
}

// writtenJSON returns the JSON that v was read from, and false for a value that
// a query computed and for one that the input has as a string.
func writtenJSON(v value.Value) (string, bool) {
	switch v.Kind() {
	case value.KindJSON:
		return v.Str(), true
	case value.KindDouble, value.KindList, value.KindStruct, value.KindMap:
		return v.Source()
	}
	return "", false
}

// appendJSON appends the JSON of the input as standard JSON: NaN and the
// infinities, which some programs write as bare words, become strings.
func appendJSON(out []byte, text string) []byte {
	done := 0
	for at, word := range value.JSONWords(text) {
		if f, ok := value.JSONNonFinite(word); ok {
			name, _ := nonFinite(f)
			out = appendString(append(out, text[done:at]...), name)
			done = at + len(word)
		}
	}
	return append(out, text[done:]...)
}

// nonFinite returns the string that stands for NaN or an infinity in JSON, and
// false for any other number.
func nonFinite(f float64) (string, bool) {
	switch {
	case math.IsNaN(f):
		return "NaN", true
	case math.IsInf(f, 1):
		return "Infinity", true
	case math.IsInf(f, -1):
		return "-Infinity", true
	}
	return "", false
}

// appendString appends s as a JSON string. The error of AppendQuote only says
// that it replaced bytes that are not UTF-8, which JSON cannot hold.
func appendString(out []byte, s string) []byte {
	out, _ = jsontext.AppendQuote(out, s)
	return out
}
