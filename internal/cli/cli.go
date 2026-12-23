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

	"github.com/akira-toriyama/quern"
	"github.com/akira-toriyama/quern/internal/diag"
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
  quern "<query>"
  quern --help
  quern --version

The input is a JSON array of objects, one object, or objects one after
another. The query calls it stdin, and each key is a column:

  furrow ls --json | quern "select id, lane from stdin"

The result goes to stdout as tab-separated lines, the column names first. NULL
is written \N. An array or an object is JSON on one line. In any other value,
a tab, a newline or a backslash is written \t, \n or \\.

Flags:
  -h, --help      Print this help
  -v, --version   Print the build identity on one line

Errors:
  An error is one line of JSON on stderr, and stdout stays empty:

    {"error":{"kind":"column-not-found","retryable":false,"exit":%[2]d,"message":"..."}}

  Branch on "kind". "position" (the byte offset and length in the query),
  "candidates" and "hint" are present when quern knows them. A warning about
  a result is one line of JSON on stderr too: {"warning":{"kind":...}}.

Exit codes:
  %[1]d  ok
  %[2]d  the query, the input or the arguments are wrong
  %[3]d  internal or I/O error
`, codeOK, codeRejected, codeInternal)

func usageErr(format string, a ...any) error {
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

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return usageErr("a query is required (see quern --help)")
	}
	switch arg := args[0]; {
	case arg == "-h" || arg == "--help":
		return printAlone(args, stdout, usage)
	case arg == "-v" || arg == "--version":
		return printAlone(args, stdout, "quern "+version.Get().Human()+"\n")
	case strings.HasPrefix(arg, "-"):
		return usageErr("unknown flag %q (see quern --help)", arg)
	case len(args) > 1:
		return usageErr("unexpected argument %q after the query", args[1])
	default:
		return query(arg, stdin, stdout, stderr)
	}
}

func printAlone(args []string, stdout io.Writer, payload string) error {
	if len(args) > 1 {
		return usageErr("unexpected argument %q after %s", args[1], args[0])
	}
	return write(stdout, []byte(payload))
}

// query runs sql over stdin. The result is rendered in full before the first
// byte reaches stdout, so a query that fails leaves stdout empty.
func query(sql string, stdin io.Reader, stdout, stderr io.Writer) error {
	result, err := quern.Run(stdin, sql, quern.Options{})
	if err != nil {
		return err
	}
	var out bytes.Buffer
	if err := result.WriteTSV(&out); err != nil {
		return err
	}
	for _, w := range result.Warnings {
		writeLine(stderr, warningLine{Warning: warningBody{
			Kind:       w.Kind,
			Message:    w.Message,
			Position:   w.Span,
			Rows:       w.Rows,
			Candidates: w.Candidates,
			Hint:       w.Hint,
		}})
	}
	return write(stdout, out.Bytes())
}

// write sends the payload to stdout. Output that cannot be written is an I/O
// failure, not a mistake in the query.
func write(stdout io.Writer, payload []byte) error {
	if _, err := stdout.Write(payload); err != nil {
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

// warningLine is the one line of JSON a warning is on stderr, with the fields
// of an error where they apply.
type warningLine struct {
	Warning warningBody `json:"warning"`
}

type warningBody struct {
	Kind       diag.WarningKind `json:"kind"`
	Message    string           `json:"message"`
	Position   *diag.Span       `json:"position,omitempty"`
	Rows       int              `json:"rows,omitempty"`
	Candidates []string         `json:"candidates,omitempty"`
	Hint       string           `json:"hint,omitempty"`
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
