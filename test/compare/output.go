package compare

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"strings"

	"github.com/akira-toriyama/quern/test/oracle"
)

// null is a NULL as a cell of quern's TSV. No string is printed like it: a
// backslash in a string is printed twice.
const null = `\N`

// Output is what quern did with a query.
type Output struct {
	Stdout, Stderr string
	// Kind is the kind of the error, or "" when the query ran.
	Kind string
	// Columns are the names, with the escapes undone. Rows are the cells as they
	// are printed: whether a cell has escapes of TSV depends on its type.
	Columns []string
	Rows    [][]string
	// Broken says how the output is neither a result nor an error.
	Broken string
}

// Read returns what a process of quern did, from its output and its exit code.
func Read(stdout, stderr string, exit int) *Output {
	o := &Output{Stdout: stdout, Stderr: stderr}
	if exit != 0 {
		o.readError(exit)
	} else {
		o.readTSV()
	}
	return o
}

func (o *Output) readError(exit int) {
	var line struct {
		Error struct {
			Kind string `json:"kind"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(o.Stderr), &line); err != nil || line.Error.Kind == "" {
		o.Broken = fmt.Sprintf("it exited with %d, and stderr is not one error", exit)
		return
	}
	o.Kind = line.Error.Kind
}

var (
	escape   = strings.NewReplacer(`\`, `\\`, "\t", `\t`, "\n", `\n`, "\r", `\r`)
	unescape = strings.NewReplacer(`\\`, `\`, `\t`, "\t", `\n`, "\n", `\r`, "\r")
)

func (o *Output) readTSV() {
	// A result without columns prints nothing.
	if o.Stdout == "" {
		return
	}
	text, ok := strings.CutSuffix(o.Stdout, "\n")
	if !ok {
		o.Broken = "stdout does not end in a newline"
		return
	}
	for i, line := range strings.Split(text, "\n") {
		cells := strings.Split(line, "\t")
		if i == 0 {
			for j, name := range cells {
				cells[j] = unescape.Replace(name)
			}
			o.Columns = cells
			continue
		}
		if len(cells) != len(o.Columns) {
			o.Broken = fmt.Sprintf("row %d has %d cells, and the header has %d", i, len(cells), len(o.Columns))
			return
		}
		o.Rows = append(o.Rows, cells)
	}
}

// Did says what quern did, for a report.
func (o *Output) Did() string {
	if o.Kind != "" {
		return "stops with " + o.Kind
	}
	return "runs the query"
}

// Text is the result in the form of TableText.
func (o *Output) Text() string { return TableText(o.Columns, o.Rows) }

// TableText writes a result as text, one line for the columns and one for each
// row, so that two results can be compared whatever they come from.
func TableText(columns []string, rows [][]string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%q\n", columns)
	for _, row := range rows {
		fmt.Fprintf(&b, "%q\n", row)
	}
	return b.String()
}

// Cells returns the values of a row as quern prints them in TSV: a string has
// the escapes of TSV, and JSON has its own. columns are those of DuckDB, or nil
// if the row does not come from DuckDB. In a column of the type JSON a string is JSON as well.
func Cells(row []jsontext.Value, columns []oracle.Column) []string {
	out := make([]string, len(row))
	for i, v := range row {
		switch {
		case v.Kind() != jsontext.KindString:
			out[i] = cellText(v)
		case columns != nil && columns[i].Type == "JSON":
			out[i] = string(v)
		default:
			out[i] = escape.Replace(cellText(v))
		}
	}
	return out
}

// cellText returns v as a cell before the escapes: a string without its quotes,
// and the JSON of anything else.
func cellText(v jsontext.Value) string {
	switch v.Kind() {
	case jsontext.KindNull:
		return null
	case jsontext.KindString:
		var s string
		// v came from a JSON decoder, so it is a valid string.
		_ = json.Unmarshal(v, &s)
		return s
	default:
		compact := v.Clone()
		_ = compact.Compact()
		return string(compact)
	}
}
