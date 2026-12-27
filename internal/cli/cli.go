// Package cli is quern's command-line adapter: it reads the arguments, hands
// the query and standard input to package quern, writes the result to stdout
// and the diagnostics to stderr, and maps the outcome to the exit-code
// contract. It holds no SQL and no JSON logic. main is just
// os.Exit(cli.Execute()).
//
// The arguments are parsed by hand because the shipped binary has no
// dependencies, so there is no CLI framework here.
package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"

	"github.com/akira-toriyama/quern"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/render"
	"github.com/akira-toriyama/quern/internal/version"
)

// quern's exit-code contract. `quern --help` prints it: usage takes the codes
// from these constants, so the help cannot drift from them.
const (
	codeOK = 0
	// codeRejected: the query, the input or the arguments are wrong. Running
	// the same command again fails the same way; the caller changes one of
	// them.
	codeRejected = 2
	// codeInternal: quern itself failed, or a stream could not be read or
	// written. Nothing the caller wrote is at fault.
	codeInternal = 3
)

// docs is where the pages are that the help names.
const docs = "https://github.com/akira-toriyama/quern/blob/main/docs/"

const usageHelp = `quern runs one SQL query over the JSON on standard input.

  gh pr list --json number,title,author | quern "select number, title, author.login from stdin"
  gh pr list --json number,title,author | quern --describe
  gh api repos/cli/cli/actions/runs | quern "select id, name from stdin.workflow_runs limit 5"
  quern --json "select id, title from stdin where 'web' = any(tags) order by due" < tasks.json

Usage:
  quern [--json] [--short] "<query>"
  quern --describe [--json] [--short] [stdin.<place>]
  quern --help
  quern --version

  The query is one argument, so quote all of it. A flag can stand before or after it.

Flags:
  --describe      In place of a query, list every column and every place inside one: see Describe
  --json          Print one JSON array with an object per row, one row per line
  --short         Cut each cell to its first %d characters and end it with "…"
  -h, --help      Print this help
  -v, --version   Print the build identity on one line

Input:
  A JSON array of objects, one object, or objects one after another, as in newline-delimited JSON. The
  query calls it stdin: each object is a row, and each key is a column. If the rows are in the array
  tasks of an outer object, write from stdin.tasks.
`

const describeHelp = `Describe:
  quern --describe lists what the input holds, to write a query without guessing: a row for each column
  and for each place inside one, in the order in which they first appear, printed as the result of a
  query. quern --describe stdin.tasks lists the rows in tasks. The columns:

    name     the place, as a query writes it. tags[] is any element of the list tags: tags[1] in a query.
             days{} is the value of any key of days, if the keys are data such as dates or paths. A name
             with {} is no SQL, and its note has the keys.
    type     its type. A STRUCT has no fields here, because they have rows of their own.
    count    how many values there can be: the rows for a column, the objects for a key in them, the
             elements for []
    missing  of those, how many have no such key
    nulls    how many are null
    empty    how many are '', [] or {}
    values   the values and how often each is there, the most frequent first: 'done' (12). Where they
             are many: how many different ones, and the smallest and the largest, or 3 of them.
    note     what the type does not say: why a column of dates is text, which types are mixed, a key
             that differs only in case, whole numbers that a DOUBLE rounds

  A text in a cell has at most 40 characters, and a cell about 400. A query can read the list too:

    <command> | quern --describe --json | quern "select name, type from stdin where nulls > 0"
`

const differenceHelp = `Differences from DuckDB:
  The SQL above gives the result of DuckDB 2.0.1, and CI compares the two. Three things are not the same:

  - The results on a list of more than 40 differences, each with its reason. For example, [] is no rows
    and not an error, 22-12-2026 is a text and not a date, and tags[0] and lane in 'ready' are errors.
    ` + docs + `duckdb-differences.md
  - SQL that this build does not run yet. It stops with the error unsupported-syntax, and never gives
    another result.
  - What quern does not do because it is not a database. See Limits.
`

const limitHelp = `Limits:
  quern is not a database. It reads the JSON on standard input once and answers one query.

  - It opens no file. Write quern "select ..." < a.json, not from 'a.json'.
  - It reads one input. cat a.json b.json | quern "..." reads two arrays of objects as one table.
  - It answers when the input ends, also with limit. An error in the query can wait for that too. After
    tail -f it never does.
  - The values of the columns that the query uses can take 1.5 GB of memory. Select fewer columns if they
    take more. The size of the input does not count.
  - Only YYYY-MM-DD is read as a date, alone or in front of a time. Any other form is a text, which
    strptime(d, '%d/%m/%Y') reads.
  - Whole numbers are exact below 2^127. In a column that also has a decimal number, those above 2^53 are
    rounded before they are compared.
  - JSON has no NaN and no infinity, so --json writes them as the strings "NaN" and "Infinity". It writes
    every digit of a number, but JavaScript and others read only about 16: cast(id as varchar) gives them
    a string.
  All of them: ` + docs + `limits.md
`

const outputHelp = `Output:
  The result goes to stdout as tab-separated lines, the column names first. NULL is written \N. An array
  or an object is JSON on one line. In any other value, a tab, a newline or a backslash is written \t, \n
  or \\. A value that the query does not change is printed as the input wrote it.
  In a column that holds both "10" and 10, the text keeps its quotes.

Notes:
  These lines are on stderr, before the first line of the result:

    rows: 5 of 232, cut by limit 5 (read 1391)
        always: the rows of the result, and the rows that arrived. Compare "read" with what you expect.
        A producer may stop at a limit of its own, as gh pr list does at 30, and newline-delimited JSON
        that is cut off between two lines looks complete.
    places: 29 (read 1391 rows)
        in place of that line with --describe: the rows of the list, one for each place, and the rows
        that arrived
    time zone: Asia/Tokyo, from this machine (set TZ to change it)
        if another time zone could give another result. TZ takes a name.
    output: 143 KB, 72%% of it in title; ...
        if stdout is longer than %[1]d characters
    still reading after %.0[2]f s: 12.0 MB so far; ...
        if the input takes longer than that to end
    {"warning":{"kind":"...","message":"...","hint":"..."}}
        if something else about the result is easy to miss. The kinds:
        rows-dropped-by-null  a NULL made a condition drop rows that were probably meant to stay
        no-rows-matched       no row passed where; it names the values that the column does have
        compared-as-text      numbers or dates in a text column were compared or sorted as text
        columns-unchecked     the input has no rows, so nothing checked the column names
        input-empty           the input has no bytes: the command before the pipe may have failed
        input-null            the input is only null, which is read as no rows
        clipped               --short cut cells

Errors:
  An error is one line of JSON on stderr, and stdout stays empty:

    {"error":{"kind":"column-not-found","retryable":false,"exit":%[4]d,"message":"..."}}

  Branch on "kind". "position" (the byte offset and length in the query), "candidates" and "hint" are
  present when quern knows them. sql-syntax means that the SQL is wrong. unsupported-syntax means that it is
  right and this build does not run it: write it another way, or use jq or DuckDB. All kinds:
  ` + docs + `design.md#errors

Exit codes:
  %[3]d  ok
  %[4]d  the query, the input or the arguments are wrong
  %[5]d  internal or I/O error
`

// usage is the help. It is put together only when somebody asks for it, so that
// a query does not pay for it.
func usage() string {
	return strings.Join([]string{
		fmt.Sprintf(usageHelp, render.ShortWidth),
		sqlText(),
		describeHelp,
		differenceHelp,
		limitHelp,
		fmt.Sprintf(outputHelp, shownWhole, patience.Seconds(), codeOK, codeRejected, codeInternal),
	}, "\n")
}

func usageErr(format string, a ...any) *diag.Error {
	return diag.Errorf(diag.Usage, format, a...)
}

// Execute runs quern on the process streams and returns its exit code. The
// body is execute, which takes the streams as parameters so the exit-code
// mapping is testable without swapping os.*.
func Execute() int {
	return execute(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
}

func execute(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	err := run(args, stdin, stdout, stderr)
	if err == nil {
		return codeOK
	}
	// An error no layer classified is a defect, never the caller's mistake.
	de, ok := errors.AsType[*diag.Error](err)
	if !ok {
		de = diag.Errorf(diag.Internal, "%v", err)
	}
	code := codeRejected
	if de.Kind == diag.Internal {
		code = codeInternal
	}
	writeLine(stderr, errorLine{Error: errorBody{
		Kind:       de.Kind,
		Exit:       code,
		Message:    de.Message,
		Position:   de.Span,
		Candidates: de.Candidates,
		Hint:       de.Hint,
	}})
	return code
}

// command is what the arguments ask for.
type command struct {
	help, version, describe bool
	format                  quern.Format
	// sql is the query, or the place to describe.
	sql string
}

// parseArgs reads the arguments. A flag can be anywhere, and --help wins, then
// --version. An argument that begins with a dash and has white space in it is
// the query: no flag has any, and SQL can begin with a comment (-- open tasks).
func parseArgs(args []string) (command, error) {
	var c command
	var queries []string
	unknown := ""
	for _, arg := range args {
		switch {
		case arg == "-h" || arg == "--help":
			c.help = true
		case arg == "-v" || arg == "--version":
			c.version = true
		case arg == "--json":
			c.format.JSON = true
		case arg == "--short":
			c.format.Short = true
		case arg == "--describe":
			c.describe = true
		case strings.HasPrefix(arg, "-") && !strings.ContainsFunc(arg, unicode.IsSpace):
			if unknown == "" {
				unknown = arg
			}
		default:
			queries = append(queries, arg)
		}
	}
	switch {
	case c.help || c.version:
		return c, nil
	case len(queries) > 1 && c.describe:
		return c, usageErr("quern --describe takes one argument, the place of the rows, and got %d", len(queries)).
			WithHint("quern --describe stdin")
	case len(queries) > 1:
		// It goes before an unknown flag, which can be a part of the query: n = -1.
		return c, usageErr("quern takes one SQL argument and got %d: quote the whole query with double quotes", len(queries)).
			WithHint(`quern "select id from stdin"`)
	case unknown != "":
		return c, usageErr("quern has no flag %s: it has --json, --short, --describe, --help and --version", unknown).
			WithHint("quern --help")
	case len(queries) == 0 && !c.describe:
		return c, usageErr("quern needs a query, the one argument that it takes: quern --help has the SQL that it reads").
			WithHint(`quern "select * from stdin limit 5"`)
	case len(queries) == 1:
		c.sql = queries[0]
	}
	return c, nil
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	c, err := parseArgs(args)
	switch {
	case err != nil:
		return err
	case c.help:
		return written(io.WriteString(stdout, usage()))
	case c.version:
		return written(io.WriteString(stdout, "quern "+version.Get().Human()+"\n"))
	}
	return query(c, stdin, stdout, stderr)
}

// query runs the query over stdin, or describes stdin. Everything that can fail
// but the writing itself comes before the first byte on stdout, so that a query
// that fails leaves it empty. The notes on stderr go before it too: a reader who
// gets only the start of a long output has to see them.
func query(c command, stdin io.Reader, stdout, stderr io.Writer) error {
	if isDevice(stdin) {
		next := `<command> | quern "select id from stdin"`
		if c.describe {
			next = "<command> | quern --describe"
		}
		return usageErr("no input: quern reads JSON from a pipe or a redirected file, and standard input is neither").
			WithHint(next)
	}
	// The list of --describe has no time in it that depends on the time zone.
	var zone zone
	if !c.describe {
		var err error
		if zone, err = findZone(os.Getenv("TZ"), localtime); err != nil {
			return err
		}
	}
	input := watch(stdin, stderr, patience)
	var result *quern.Result
	var err error
	if c.describe {
		result, err = quern.Describe(input, c.sql, quern.Options{})
	} else {
		result, err = quern.Run(input, c.sql, quern.Options{Zone: zone.loc})
	}
	input.stop()
	if err != nil {
		return err
	}
	out, err := result.Render(c.format)
	if err != nil {
		return err
	}
	if c.describe {
		fmt.Fprint(stderr, placesLine(result))
	} else {
		fmt.Fprint(stderr, rowsLine(result))
	}
	if out.ZoneUsed {
		fmt.Fprint(stderr, zone.line())
	}
	fmt.Fprint(stderr, sizeLine(out.Size, c.format.Short, c.describe))
	for _, w := range append(result.Warnings, clipped(out.Report, c.describe)...) {
		writeWarning(stderr, w)
	}
	return written(0, out.Write(stdout))
}

// isDevice reports whether r is a terminal or /dev/null, which a command that
// has no pipe gets as its standard input. A pipe that is empty is neither.
func isDevice(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// written turns the outcome of a write to stdout into an error of quern. Output
// that cannot be written is an I/O failure, not a mistake in the query.
func written[N int | int64](_ N, err error) error {
	if err != nil {
		return diag.Errorf(diag.Internal, "write: %v", err)
	}
	return nil
}

// errorLine is the one line of JSON an error is on stderr. docs/design.md
// fixes its shape, which follows furrow's error envelope.
type errorLine struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Kind diag.Kind `json:"kind"`
	// Retryable is always false: quern only reads, so running the same
	// command again gives the same answer. It is printed, not left out,
	// because a caller asks "retry?" of every failure.
	Retryable  bool       `json:"retryable"`
	Exit       int        `json:"exit"`
	Message    string     `json:"message"`
	Position   *diag.Span `json:"position,omitempty"`
	Candidates []string   `json:"candidates,omitempty"`
	Hint       string     `json:"hint,omitempty"`
}

// writeLine prints v as one line of JSON. <, > and & stay as they are: the
// line quotes SQL, and \u003c in place of < would hide it.
func writeLine(w io.Writer, v any) {
	var line bytes.Buffer
	enc := json.NewEncoder(&line)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		// The line types hold only strings, numbers and booleans, which
		// always encode.
		fmt.Fprintf(w, "quern: %v\n", err)
		return
	}
	fmt.Fprint(w, line.String())
}
