// Package quern runs one SQL query over JSON and returns the result. It is the
// library behind the quern command: another program that wants to query JSON
// with SQL calls Run and writes the Result where it likes.
//
// It joins the stages (parse the SQL, load the input, bind names and types,
// execute, render) and holds no logic of its own. It knows nothing of a
// process: no arguments, no standard streams, no exit codes. Those belong to
// the command-line adapter in internal/cli.
package quern

import (
	"io"
	"time"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/bind"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/exec"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/load"
	"github.com/akira-toriyama/quern/internal/parse"
	"github.com/akira-toriyama/quern/internal/render"
	"github.com/akira-toriyama/quern/internal/value"
)

// Error is why a query did not run: its kind, its message, and where known
// the position in the SQL, the names that were probably meant and a corrected
// fragment. Every error Run returns is an *Error.
type Error = diag.Error

// Warning is something a successful query did that its result does not show,
// such as rows dropped by a comparison with NULL.
type Warning = diag.Warning

// Input is the name a query gives the JSON it reads: `select … from stdin`.
const Input = "stdin"

// Options are the settings of one Run. There are none yet.
type Options struct{}

// Result is what a query returned.
type Result struct {
	// Warnings are in the order the stages raised them.
	Warnings []Warning
	table    value.Table
}

// Rows is the number of rows in the result.
func (r *Result) Rows() int { return len(r.table.Rows) }

// WriteTSV writes the result as tab-separated lines, the column names first.
func (r *Result) WriteTSV(w io.Writer) error {
	_, err := render.TSV(w, r.table)
	return err
}

// Run reads all of input as JSON and runs sql over it. The SQL is parsed
// first, so a query that cannot be read fails without reading the input.
func Run(input io.Reader, sql string, _ Options) (*Result, error) {
	query, err := parse.Parse(sql)
	if err != nil {
		return nil, err
	}
	in, err := load.Read(input, load.Options{Place: place(query), Columns: bind.Reads(query, Input)})
	if err != nil {
		return nil, err
	}
	if in.NoPlace != nil {
		return nil, bind.PlaceNotFound(query, in.NoPlace.Depth, in.NoPlace.Keys)
	}
	// TZ, or else the zone of the machine: a time without an offset in the query
	// is read in it, and a computed time is printed in it.
	in.Table.Zone = time.Local
	src := bind.Source{Name: Input, Columns: in.Table.Columns, Names: in.Names, Open: in.Open, Zone: in.Table.Zone}
	bound, warnings, err := bind.Bind(query, src, fn.Builtins())
	if err != nil {
		return nil, err
	}
	table, more, err := exec.Run(bound, in.Table)
	if err != nil {
		return nil, err
	}
	return &Result{Warnings: append(warnings, more...), table: table}, nil
}

// place is the way to the rows in `from stdin.data.items`. Names after another
// table are none of the input's keys, and bind refuses that table.
func place(query *ast.Query) []string {
	if query.From == nil || !value.EqualName(query.From.Name.Name, Input) {
		return nil
	}
	var keys []string
	for _, name := range query.From.Place {
		keys = append(keys, name.Name)
	}
	return keys
}
