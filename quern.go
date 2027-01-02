// Package quern runs one SQL query over JSON and returns the result. It is the
// library behind the quern command: another program that wants to query JSON
// with SQL calls Run and writes the Result where it likes, and one that wants to
// know what the JSON holds before it writes a query calls Describe.
//
// It joins the stages (parse the SQL, load the input, bind names and types,
// execute, render). The one thing it does itself is to put the hint of an error
// or of a warning through the parser and the binder (suggest.go), which no stage
// can do: a stage does not call another one.
// It knows nothing of a process: no arguments, no standard streams, no exit
// codes. Those belong to the command-line adapter in internal/cli.
package quern

import (
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/bind"
	"github.com/akira-toriyama/quern/internal/describe"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/exec"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/keyword"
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

// Result is what a query returned, or the list of Describe.
type Result struct {
	// Warnings are in the order the stages raised them.
	Warnings []Warning
	// Rows is the number of rows in the result, Matched is what it was before
	// LIMIT and OFFSET, and Read is the number of rows of the input. In the list
	// of Describe, a row is a place.
	Rows, Matched, Read int
	// Limit and Offset are those of the query. Without them, HasLimit is false
	// and Offset is 0.
	Limit, Offset int64
	HasLimit      bool
	// Inside is, in the list of Describe for an input of one row, the command that
	// describes the objects of the longest list in it, and InsideRows how many
	// there are. It is "" if the row holds no list of objects.
	Inside     string
	InsideRows int

	// zoneUsed says that a time was read or converted in the time zone.
	zoneUsed bool
	table    value.Table
	// query and plan are nil in the list of Describe.
	query *ast.Query
	plan  *plan.Query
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
	if f.JSON && r.plan != nil {
		if err := bind.DuplicateColumn(r.query, r.plan); err != nil {
			return nil, afterRender(err, r)
		}
	}
	out := render.Render(r.table, f)
	out.ZoneUsed = out.ZoneUsed || r.zoneUsed
	return out, nil
}

// folding is the Folded of bind.Source for a query in zone: the binder asks the
// executor what DuckDB computes of a part that reads no column, so that a part
// has one value in both.
func folding(zone *time.Location) func(plan.Expr) plan.Expr {
	return func(e plan.Expr) plan.Expr { return exec.Folded(e, zone) }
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
		return nil, afterBind(err, &read, funcs)
	}
	again := read.binding(funcs)
	about := in.Warnings(rows)
	if len(about) > 0 {
		// The input is empty or null: one cause, so one warning. Without rows, no
		// name in the query changes the answer, and an input with rows checks them.
		unchecked = slices.DeleteFunc(unchecked, func(w diag.Warning) bool { return w.Kind == diag.ColumnsUnchecked })
	}
	out := &Result{
		Warnings: slices.Concat(about, unchecked, oneObject(in.Outer, query, bound, read.columns), checkedHints(res.Warnings, sql, again)),
		Rows:     len(res.Table.Rows),
		Matched:  res.Matched,
		Read:     rowsRead,
		zoneUsed: res.ZoneUsed,
		table:    res.Table,
		query:    query,
		plan:     bound,
		again:    again,
	}
	if l := res.Limit; l != nil {
		out.Limit, out.HasLimit, out.Offset = l.Count, l.HasCount, l.Offset
	}
	return out, nil
}

// oneObject returns the warning single-object: count(*) counted all rows of an
// input that is one object, which is one row, and a list in the object holds
// objects, which are probably the rows that were meant. It is about the table of
// FROM, and its hint reads that list in place of stdin if the query reads no
// column (columns is loaded.columns). A column of the outer object would not be
// in the list.
func oneObject(outer *load.Outer, query *ast.Query, bound *plan.Query, columns []string) []diag.Warning {
	// With an UNNEST in FROM, count(*) counts the elements that it opens, and over
	// another query, the rows of that one.
	if outer == nil || outer.List == nil || len(query.Unnests) > 0 || bind.Base(query) != query || !countsAll(bound.Root) {
		return nil
	}
	names := make([]string, len(outer.List))
	for i, key := range outer.List {
		names[i] = keyword.Quote(key)
	}
	list := strings.Join(names, ".")
	objects := strconv.Itoa(outer.Objects) + " objects"
	if outer.Objects == 1 {
		objects = "1 object"
	}
	at := query.From.Name.Span
	w := diag.Warning{
		Kind:    diag.SingleObject,
		Message: "count(*) counts rows, and the input is one object, which is one row. The list " + list + " in it holds " + objects + ", and from " + Input + "." + list + " reads them as rows.",
		Span:    &at,
	}
	if columns != nil && len(columns) == 0 {
		w.Hint = Input + "." + list
	}
	return []diag.Warning{w}
}

// countsAll reports whether a query has count(*), or count(), in an aggregate of
// all rows, without GROUP BY.
func countsAll(node plan.Node) bool {
	for {
		switch n := node.(type) {
		case *plan.Limit:
			node = n.Input
		case *plan.Sort:
			node = n.Input
		case *plan.Project:
			node = n.Input
		case *plan.DistinctRows:
			node = n.Input
		case *plan.Filter:
			node = n.Input
		case *plan.Aggregate:
			return len(n.Groups) == 0 && slices.ContainsFunc(n.Calls, func(c plan.AggCall) bool {
				return c.Func.Name == "count" && len(c.Args) == 0
			})
		default:
			return false
		}
	}
}

// Describe reads all of input as JSON and lists what its rows hold, so that a
// query can be written without guessing: a row for each column and for each
// place inside one, with its type, how many of its values are missing, null or
// empty, which values there are, and a note. Package describe says what the
// columns hold and where a cell is cut.
//
// at is where the rows are, as a query writes it after FROM: stdin.tasks, or ""
// for stdin. The list is a Result like that of a query: Rows is the number of
// places, and Read the number of rows of the input. An input without rows has no
// place, and the warning input-empty or input-null where one of them applies.
//
// A place that the input does not have, or another table, is the error of a
// query that reads it, with the position in at. Anything else in at is the
// error usage. Only the first of these needs the input.
func Describe(input io.Reader, at string, opts Options) (*Result, error) {
	query, err := described(at)
	if err != nil {
		return nil, err
	}
	keys := place(query)
	in, err := load.Read(input, load.Options{Place: keys, Limit: opts.limit})
	if err != nil {
		return nil, tooLargeToDescribe(err, query)
	}
	if in.NoPlace != nil {
		return nil, aboutPlace(bind.PlaceNotFound(query, in.NoPlace.Depth, in.NoPlace.Keys), query, in.NoPlace.Depth)
	}
	list := describe.Table(in.Table)
	out := &Result{
		Warnings: in.Warnings(keys),
		Rows:     len(list.Rows),
		Matched:  len(list.Rows),
		Read:     len(in.Table.Rows),
		table:    list,
	}
	if len(in.Table.Rows) == 1 {
		out.Inside, out.InsideRows = rowsInside(list)
	}
	return out, nil
}

// rowsInside returns of an input of one row the command that describes the
// objects of the longest list in it, which are probably the rows that were meant,
// and how many they are. The list is in an object, perhaps inside another one, as
// tasks or meta.runs, and not inside a list.
func rowsInside(list value.Table) (command string, rows int) {
	at := func(name string) int {
		return slices.IndexFunc(list.Columns, func(f value.Field) bool { return f.Name == name })
	}
	name, typ, count, nulls := at("name"), at("type"), at("count"), at("nulls")
	if name < 0 || typ < 0 || count < 0 || nulls < 0 {
		return "", 0
	}
	for _, row := range list.Rows {
		place, isList := strings.CutSuffix(row[name].Str(), "[]")
		if !isList || row[typ].Str() != "STRUCT" || strings.ContainsAny(place, "[{") {
			continue
		}
		// The elements that are null are no objects.
		n, err := strconv.Atoi(row[count].Text())
		null, errNull := strconv.Atoi(row[nulls].Text())
		if err == nil && errNull == nil && n-null > rows {
			command, rows = describeCommand(Input+"."+place), n-null
		}
	}
	return command, rows
}

// readPlace is the query that Describe reads a place with: what follows is the
// place.
const readPlace = "select * from "

// described returns the query that reads the place at, which has to be the table
// stdin, perhaps with a place in the input after it, and nothing else.
//
// A position counts in at as it is given, also where it begins with spaces.
func described(at string) (*ast.Query, error) {
	const spaces = " \t\r\n\f\v"
	at = strings.TrimRight(at, spaces)
	shown := strings.TrimLeft(at, spaces)
	if shown == "" {
		at, shown = Input, Input
	}
	lead := len(at) - len(shown)
	if q, err := parse.Parse(shown); err == nil {
		next := describeCommand(Input)
		if q.From != nil && value.EqualName(q.From.Name.Name, Input) {
			next = describeCommand(fromText(q))
		}
		return nil, diag.Errorf(diag.Usage, "quern --describe takes the place of the rows, as FROM writes it, and not a query").WithHint(next)
	}
	query, err := parse.Parse(readPlace + at)
	if err != nil {
		de := asError(err)
		return nil, notAPlace(shown, placeReason(de.Message), de.Span)
	}
	switch start, place := query.From.Name.Span.Offset, fromText(query); {
	case query.From.Query != nil:
		return nil, notAPlace(shown, ": it reads as a query", &diag.Span{Offset: start, Length: 1})
	case start != len(readPlace)+lead:
		return nil, notAPlace(shown, "", nil) // a comment in front of it
	case start+len(place) != len(query.Text):
		// Words after the place, such as an alias or WHERE.
		end := start + len(place)
		err := notAPlace(shown, "", &diag.Span{Offset: end, Length: len(query.Text) - end})
		if value.EqualName(query.From.Name.Name, Input) {
			err.Hint = describeCommand(place)
		}
		return nil, err
	}
	// The binder tells another table from stdin, and main.stdin from both.
	if _, _, err := bind.Bind(query, bind.Source{Name: Input, Open: true, Folded: folding(nil)}, fn.Builtins()); err != nil {
		return nil, aboutPlace(err, query, -1)
	}
	return query, nil
}

// placeReason goes on with why the parser stops at the argument of --describe,
// which it reads after readPlace. What it says of the part that quern wrote, or of
// the clauses that may follow a table in a query, is not about the argument.
func placeReason(why string) string {
	if strings.Contains(why, "* from") {
		return ": it reads as a query"
	}
	return ": " + strings.Replace(why, "WHERE, GROUP BY, ORDER BY, LIMIT or the end of the query", "the end of the place", 1)
}

// notAPlace is the error for an argument of --describe that is no place. why goes
// on with the reason of the parser, and at is where it is in the query of
// readPlace.
func notAPlace(arg, why string, at *diag.Span) *diag.Error {
	de := diag.Errorf(diag.Usage, "quern --describe takes the place of the rows, as FROM writes it, such as stdin.tasks, and %s is not one%s", shellArg(arg), why).
		WithHint(describeCommand(Input))
	de.Span = shifted(at)
	return de
}

// aboutPlace makes an error of the query that Describe reads with into one about
// the place: its position counts from the start of the place, and a query in it
// is the command that describes the place of that query. depth is that of the
// error of bind.PlaceNotFound, whose message has such a query, and -1 for any
// other error.
func aboutPlace(err error, query *ast.Query, depth int) error {
	de, ok := errors.AsType[*diag.Error](err)
	if !ok {
		return err
	}
	out := *de
	out.Span = shifted(de.Span)
	switch rest, ok := strings.CutPrefix(de.Hint, readPlace); {
	case ok:
		out.Hint = describeCommand(rest)
	case !isCommand(de.Hint):
		out.Hint = ""
	}
	if depth > 0 {
		// The message ends with two runs if the place before is a list: one opens it
		// and the next reads the place after it, which the run of --describe does.
		names := query.From.Place
		inner := query.Text[query.From.Name.Span.Offset:query.From.Name.Span.End()] + "." +
			query.Text[names[depth].Span.Offset:names[len(names)-1].Span.End()]
		out.Message = strings.Replace(out.Message, "| quern "+shellQuote(readPlace+inner), "| "+describeCommand(inner), 1)
	}
	return &out
}

// shifted returns a position in the query of readPlace as one in the place, or
// nil for one before it.
func shifted(at *diag.Span) *diag.Span {
	if at == nil || at.Offset < len(readPlace) {
		return nil
	}
	return &diag.Span{Offset: at.Offset - len(readPlace), Length: at.Length}
}

// fromText returns the table of a query and the place after it, as written.
func fromText(q *ast.Query) string {
	from := q.From
	end := from.Name.Span.End()
	if n := len(from.Place); n > 0 {
		end = from.Place[n-1].Span.End()
	}
	return q.Text[from.Name.Span.Offset:end]
}

// describeCommand returns the command that describes a place.
func describeCommand(place string) string {
	return "quern --describe " + shellArg(place)
}

// shellArg returns a word for a POSIX shell: as it is if no character in it means
// something there, and otherwise in quotes.
func shellArg(word string) string {
	if word != "" && strings.Trim(word, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_.-") == "" {
		return word
	}
	return shellQuote(word)
}

// shellQuote returns a text in the quotes of a POSIX shell, as package bind
// writes a query in a message: in double ones, unless it has a character that
// they do not keep.
func shellQuote(text string) string {
	if !strings.ContainsAny(text, "\"$`\\!") {
		return `"` + text + `"`
	}
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}

// tooLargeToDescribe gives the error of the loader for values that take too much
// memory the next steps that --describe has. The loader says that a query can
// leave out a column, and --describe keeps every one of them.
func tooLargeToDescribe(err error, query *ast.Query) error {
	const uses = "the columns that the query uses take more"
	de, ok := errors.AsType[*diag.Error](err)
	if !ok || de.Kind != diag.InputTooLarge || !strings.Contains(de.Message, uses) {
		return err
	}
	out := *de
	out.Message = strings.Replace(de.Message, uses, "all the columns, which --describe keeps, take more", 1)
	columns := "<columns>"
	if name, ok := strings.CutPrefix(de.Hint, "leave out "); ok {
		if name, _, ok = strings.Cut(name, ", filter the input before the pipe"); ok {
			columns = "* exclude (" + name + ")"
		}
	}
	from := fromText(query)
	out.Hint = "keep fewer rows before the pipe, or select fewer columns: quern " + shellQuote("select "+columns+" from "+from)
	if len(query.From.Place) == 0 {
		out.Hint = "name the place of the rows, as " + describeCommand(Input+".items") + " does, " + out.Hint
	}
	return &out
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

// place is the way to the rows in `from stdin.data.items`, in the query that
// reads the input. Names after another table are none of the input's keys, and
// bind refuses that table.
func place(query *ast.Query) []string {
	query = bind.Base(query)
	if query.From == nil || !value.EqualName(query.From.Name.Name, Input) {
		return nil
	}
	var keys []string
	for _, name := range query.From.Place {
		keys = append(keys, name.Name)
	}
	return keys
}
