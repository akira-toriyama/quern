//go:build parity

package parity

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/akira-toriyama/quern/test/oracle"
)

// null is a NULL as a cell of quern's TSV. No string is printed like it: a
// backslash in a string is printed twice.
const null = `\N`

// output is what quern did with a query.
type output struct {
	stdout, stderr string
	// kind is the kind of the error, or "" when the query ran.
	kind string
	// columns are the names, with the escapes undone. rows are the cells as they
	// are printed: whether a cell has escapes of TSV depends on its type.
	columns []string
	rows    [][]string
	// broken says how the output is neither a result nor an error.
	broken string
}

func runQuern(ctx context.Context, bin, inputFile, schemaFile, sql string) (*output, error) {
	input, err := os.Open(inputFile)
	if err != nil {
		return nil, err
	}
	defer input.Close()

	args := []string{sql}
	if schemaFile != "" {
		args = []string{"--schema", schemaFile, sql}
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdin = input
	cmd.Env = append(os.Environ(), "TZ="+oracle.Zone)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	got := &output{stdout: stdout.String(), stderr: stderr.String()}
	if err != nil {
		exit, ok := errors.AsType[*exec.ExitError](err)
		if !ok || !exit.Exited() {
			return nil, fmt.Errorf("run quern: %w\n%s", err, got.stderr)
		}
		got.readError(exit.ExitCode())
		return got, nil
	}
	got.readTSV()
	return got, nil
}

func (o *output) readError(exit int) {
	var line struct {
		Error struct {
			Kind string `json:"kind"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(o.stderr), &line); err != nil || line.Error.Kind == "" {
		o.broken = fmt.Sprintf("it exited with %d, and stderr is not one error", exit)
		return
	}
	o.kind = line.Error.Kind
}

var (
	escape   = strings.NewReplacer(`\`, `\\`, "\t", `\t`, "\n", `\n`, "\r", `\r`)
	unescape = strings.NewReplacer(`\\`, `\`, `\t`, "\t", `\n`, "\n", `\r`, "\r")
)

func (o *output) readTSV() {
	// A result without columns prints nothing.
	if o.stdout == "" {
		return
	}
	text, ok := strings.CutSuffix(o.stdout, "\n")
	if !ok {
		o.broken = "stdout does not end in a newline"
		return
	}
	for i, line := range strings.Split(text, "\n") {
		cells := strings.Split(line, "\t")
		if i == 0 {
			for j, name := range cells {
				cells[j] = unescape.Replace(name)
			}
			o.columns = cells
			continue
		}
		if len(cells) != len(o.columns) {
			o.broken = fmt.Sprintf("row %d has %d cells, and the header has %d", i, len(cells), len(o.columns))
			return
		}
		o.rows = append(o.rows, cells)
	}
}

// did says what quern did, for a report.
func (o *output) did() string {
	if o.kind != "" {
		return "stops with " + o.kind
	}
	return "runs the query"
}

// The three functions below write a result as the same kind of text, so that a
// result in a case can be compared with one of quern and one of DuckDB.

func (o *output) text() string { return tableText(o.columns, o.rows) }

func (t *table) text() string {
	rows := make([][]string, len(t.Rows))
	for i, row := range t.Rows {
		rows[i] = cells(row, nil)
	}
	return tableText(t.Columns, rows)
}

func tableText(columns []string, rows [][]string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%q\n", columns)
	for _, row := range rows {
		fmt.Fprintf(&b, "%q\n", row)
	}
	return b.String()
}

// cells returns the values of a row as quern prints them in TSV: a string has
// the escapes of TSV, and JSON has its own. columns are those of DuckDB, or nil
// for a row of "returns". In a column of the type JSON a string is JSON as well.
func cells(row []jsontext.Value, columns []oracle.Column) []string {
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
