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

// quern's exit-code contract. `quern --help` prints it: usage is built from
// these constants, so the help text cannot drift from the codes.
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

var usage = fmt.Sprintf(`quern reads JSON from standard input and queries it with SQL.

This build filters and prints. It runs a select list of columns, values inside
them (meta.owner, tags[1]), *, conditions and function calls, with aliases and
EXCLUDE, from stdin or a place in it (from stdin.tasks), and WHERE, ORDER BY,
LIMIT and OFFSET. A condition compares with =, <, IN, LIKE, IS NULL or
= ANY(list), and joins others with AND, OR and NOT. CAST, :: and TRY_CAST
convert to varchar, date, timestamp and timestamptz. The functions are those of
texts, lists and JSON, such as coalesce, lower, len, list_contains,
regexp_matches and strptime. There is no arithmetic, CASE, aggregate or
GROUP BY yet. Any other SQL that DuckDB runs stops with an unsupported-syntax
error, and SQL that is wrong with a sql-syntax error.

Usage:
  quern [--json] [--short] "<query>"
  quern --help
  quern --version

The input is a JSON array of objects, one object, or objects one after
another. The query calls it stdin, and each key is a column:

  furrow ls --json | quern "select id, lane from stdin"

The result goes to stdout as tab-separated lines, the column names first. NULL
is written \N. An array or an object is JSON on one line. In any other value,
a tab, a newline or a backslash is written \t, \n or \\.

Flags:
  --json          Print one JSON array with an object per row, one row per line
  --short         Cut each cell to its first %[4]d characters and end it with "…"
  -h, --help      Print this help
  -v, --version   Print the build identity on one line

A flag can stand before or after the query. The query is one argument, so quote
all of it.

Notes:
  These lines are on stderr, before the first line of the result:

    rows: 5 of 232, cut by limit 5 (read 1391)
        always: the rows of the result, and the rows that the input has
    time zone: Asia/Tokyo, from this machine (set TZ to change it)
        if another time zone could give another result. TZ takes a name.
    output: 143 KB, 72%% of it in title; ...
        if stdout is longer than %[5]d characters
    {"warning":{"kind":"...","message":"..."}}
        if something else about the result is easy to miss

  quern answers when the input ends. If that takes more than %[6]v, a line says so.

Errors:
  An error is one line of JSON on stderr, and stdout stays empty:

    {"error":{"kind":"column-not-found","retryable":false,"exit":%[2]d,"message":"..."}}

  Branch on "kind". "position" (the byte offset and length in the query),
  "candidates" and "hint" are present when quern knows them.

Exit codes:
  %[1]d  ok
  %[2]d  the query, the input or the arguments are wrong
  %[3]d  internal or I/O error
`, codeOK, codeRejected, codeInternal, render.ShortWidth, shownWhole, patience)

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
	help, version bool
	format        quern.Format
	sql           string
}

// parse reads the arguments. A flag can be anywhere, and --help wins, then
// --version. An argument that begins with a dash and has white space in it is
// the query: no flag has any, and SQL can begin with a comment (-- open tasks).
func parse(args []string) (command, error) {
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
	case len(queries) > 1:
		// It goes before an unknown flag, which can be a part of the query: n = -1.
		return c, usageErr("quern takes one SQL argument and got %d: quote the whole query with double quotes", len(queries)).
			WithHint(`quern "select id from stdin"`)
	case unknown != "":
		return c, usageErr("unknown flag %q (see quern --help)", unknown)
	case len(queries) == 0:
		return c, usageErr("a query is required (see quern --help)")
	}
	c.sql = queries[0]
	return c, nil
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	c, err := parse(args)
	switch {
	case err != nil:
		return err
	case c.help:
		return written(io.WriteString(stdout, usage))
	case c.version:
		return written(io.WriteString(stdout, "quern "+version.Get().Human()+"\n"))
	}
	return query(c, stdin, stdout, stderr)
}

// query runs the query over stdin. Everything that can fail but the writing
// itself comes before the first byte on stdout, so that a query that fails
// leaves it empty. The notes on stderr go before it too: a reader who gets only
// the start of a long output has to see them.
func query(c command, stdin io.Reader, stdout, stderr io.Writer) error {
	if isDevice(stdin) {
		return usageErr("no input: quern reads JSON from a pipe or a redirected file, and standard input is neither").
			WithHint(`<command> | quern "select id from stdin"`)
	}
	zone, err := findZone(os.Getenv("TZ"), localtime)
	if err != nil {
		return err
	}
	input := watch(stdin, stderr, patience)
	result, err := quern.Run(input, c.sql, quern.Options{Zone: zone.loc})
	input.stop()
	if err != nil {
		return err
	}
	out, err := result.Render(c.format)
	if err != nil {
		return err
	}
	fmt.Fprint(stderr, rowsLine(result))
	if out.ZoneUsed {
		fmt.Fprint(stderr, zone.line())
	}
	fmt.Fprint(stderr, sizeLine(out.Size, c.format.Short))
	for _, w := range append(result.Warnings, clipped(out.Report)...) {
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
