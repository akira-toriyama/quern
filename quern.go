// Package quern runs one SQL query over JSON and returns the result. It is the
// library behind the quern command: another program that wants to query JSON
// with SQL calls Run and writes the Result where it likes.
//
// It joins the stages (parse the SQL, load the input, bind names and types,
// execute, render). The one thing it does itself is to pass the hint of an error
// to the stages after the one that wrote it (suggest.go), which no stage can do.
// It knows nothing of a process: no arguments, no standard streams, no exit
// codes. Those belong to the command-line adapter in internal/cli.
package quern

import (
	"io"
	"slices"
	"time"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/bind"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/exec"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/load"
	"github.com/akira-toriyama/quern/internal/parse"
	"github.com/akira-toriyama/quern/internal/plan"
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

// Options are the settings of one Run.
type Options struct {
	// Zone is the time zone in which a time without an offset is read and a
	// computed time is printed. nil is UTC.
	Zone *time.Location

	// limit is load.Options.Limit, for the tests.
	limit int64
}

// Result is what a query returned.
type Result struct {
	// Warnings are in the order the stages raised them.
	Warnings []Warning
	// Rows is the number of rows in the result, Matched is what it was before
	// LIMIT and OFFSET, and Read is the number of rows of the input.
	Rows, Matched, Read int
	// Limit and Offset are those of the query. Without them, HasLimit is false
	// and Offset is 0.
	Limit, Offset int64
	HasLimit      bool

	// zoneUsed says that a time was read or converted in the time zone.
	zoneUsed bool
	table    value.Table
	query    *ast.Query
	plan     *plan.Query
	// again binds another query over the same input, for the hint of Render.
	again binding
}

// Format says how a result is written. The zero value is tab-separated lines,
// the column names first.
type Format = render.Format

// Output is a result as text that is not written yet, with what the text does
// not say. Its ZoneUsed covers the query as well.
type Output = render.Output

// Render makes the text of the result. The error is that JSON cannot have two
// columns of one name.
func (r *Result) Render(f Format) (*Output, error) {
	if f.JSON {
		if err := bind.DuplicateColumn(r.query, r.plan); err != nil {
			return nil, afterRender(err, r)
		}
	}
	out := render.Render(r.table, f)
	out.ZoneUsed = out.ZoneUsed || r.zoneUsed
	return out, nil
}

// Run reads all of input as JSON and runs sql over it. The SQL is parsed
// first, so a query that cannot be read fails without reading the input.
func Run(input io.Reader, sql string, opts Options) (*Result, error) {
	funcs := fn.Builtins()
	query, err := parse.WithFunctions(sql, refusing(funcs))
	if err != nil {
		return nil, afterParse(err, sql, input, opts, funcs)
	}
	rows := place(query)
	var read loaded
	in, err := read.read(input, query, opts)
	if err != nil {
		return nil, err
	}
	if in.NoPlace != nil {
		return nil, bind.PlaceNotFound(query, in.NoPlace.Depth, in.NoPlace.Keys)
	}
	bound, unchecked, err := bind.Bind(query, read.src, funcs)
	if err != nil {
		return nil, afterBind(err, &read, funcs)
	}
	rowsRead := len(in.Table.Rows)
	res, err := exec.Execute(bound, in.Table, opts.Zone)
	if err != nil {
		return nil, err
	}
	about := in.Warnings(rows)
	if len(about) > 0 {
		// The input is empty or null: one cause, so one warning. Without rows, no
		// name in the query changes the answer, and an input with rows checks them.
		unchecked = slices.DeleteFunc(unchecked, func(w diag.Warning) bool { return w.Kind == diag.ColumnsUnchecked })
	}
	out := &Result{
		Warnings: slices.Concat(about, unchecked, res.Warnings),
		Rows:     len(res.Table.Rows),
		Matched:  res.Matched,
		Read:     rowsRead,
		zoneUsed: res.ZoneUsed,
		table:    res.Table,
		query:    query,
		plan:     bound,
		again:    read.binding(funcs),
	}
	if l := res.Limit; l != nil {
		out.Limit, out.HasLimit, out.Offset = l.Count, l.HasCount, l.Offset
	}
	return out, nil
}

// innerKeys passes on what load found inside the columns that the query leaves
// out.
func innerKeys(found []load.InnerKey) []bind.InnerKey {
	keys := make([]bind.InnerKey, len(found))
	for i, key := range found {
		keys[i] = bind.InnerKey{Has: key.Has, Objects: key.Objects}
		for _, step := range key.Path {
			keys[i].Path = append(keys[i].Path, bind.Step(step))
		}
	}
	return keys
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
