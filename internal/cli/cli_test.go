package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/version"
)

const board = `[{"id":"t-1","lane":"ready","priority":10},{"id":"t-2","lane":"done","priority":null}]`

// decodeError reads stderr as the one JSON line an error is.
func decodeError(t *testing.T, stderr string) errorBody {
	t.Helper()
	if strings.Count(stderr, "\n") != 1 || !strings.HasSuffix(stderr, "\n") {
		t.Fatalf("stderr = %q, want exactly one line", stderr)
	}
	var line errorLine
	if err := json.Unmarshal([]byte(stderr), &line); err != nil {
		t.Fatalf("stderr = %q is not the error JSON: %v", stderr, err)
	}
	return line.Error
}

func TestExecute_PrintsHelpAndVersion(t *testing.T) {
	cases := []struct {
		name       string
		args       []string
		wantStdout string
	}{
		{name: "--help", args: []string{"--help"}, wantStdout: "Usage:"},
		{name: "-h", args: []string{"-h"}, wantStdout: "Usage:"},
		{name: "--version", args: []string{"--version"}, wantStdout: "quern " + version.Version},
		{name: "-v", args: []string{"-v"}, wantStdout: "quern " + version.Version},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if got := execute(c.args, strings.NewReader(""), &stdout, &stderr); got != codeOK {
				t.Fatalf("exit code = %d, want %d (stderr: %q)", got, codeOK, stderr.String())
			}
			if !strings.Contains(stdout.String(), c.wantStdout) {
				t.Errorf("stdout = %q, want it to contain %q", stdout.String(), c.wantStdout)
			}
			if stderr.Len() != 0 {
				t.Errorf("stderr = %q, want empty", stderr.String())
			}
		})
	}
}

func TestExecute_Query(t *testing.T) {
	cases := []struct {
		name string
		sql  string
		want string
	}{
		{name: "columns in the order asked", sql: "select lane, id from stdin", want: "lane\tid\nready\tt-1\ndone\tt-2\n"},
		{name: "star", sql: "select * from stdin", want: "id\tlane\tpriority\nt-1\tready\t10\nt-2\tdone\tNULL\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if got := execute([]string{c.sql}, strings.NewReader(board), &stdout, &stderr); got != codeOK {
				t.Fatalf("exit code = %d, want %d (stderr: %q)", got, codeOK, stderr.String())
			}
			if stdout.String() != c.want {
				t.Errorf("stdout = %q, want %q", stdout.String(), c.want)
			}
			if stderr.Len() != 0 {
				t.Errorf("stderr = %q, want empty", stderr.String())
			}
		})
	}
}

// Every failure is one line of JSON on stderr, with stdout left empty: stdout
// is the payload a caller parses.
func TestExecute_Errors(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		stdin    string
		wantCode int
		want     errorBody
	}{
		{
			name: "no argument", args: nil, wantCode: codeRejected,
			want: errorBody{Kind: diag.Usage, Exit: codeRejected, Message: "a query is required (see quern --help)"},
		},
		{
			name: "unknown flag", args: []string{"--yaml"}, wantCode: codeRejected,
			want: errorBody{Kind: diag.Usage, Exit: codeRejected, Message: `unknown flag "--yaml" (see quern --help)`},
		},
		{
			name: "argument after a flag", args: []string{"--version", "extra"}, wantCode: codeRejected,
			want: errorBody{Kind: diag.Usage, Exit: codeRejected, Message: `unexpected argument "extra" after --version`},
		},
		{
			name: "argument after the query", args: []string{"select * from stdin", "extra"}, wantCode: codeRejected,
			want: errorBody{Kind: diag.Usage, Exit: codeRejected, Message: `unexpected argument "extra" after the query`},
		},
		{
			name: "SQL outside what this build runs", args: []string{"select id from stdin where lane = 'ready'"}, stdin: board, wantCode: codeRejected,
			want: errorBody{
				Kind: diag.UnsupportedSyntax, Exit: codeRejected,
				Message:  `WHERE is not supported yet: this build runs only "select <columns> from stdin" and "select * from stdin"`,
				Position: &diag.Span{Offset: 21, Length: 5},
			},
		},
		{
			name: "SQL that is not SQL", args: []string{""}, stdin: board, wantCode: codeRejected,
			want: errorBody{Kind: diag.SQLSyntax, Exit: codeRejected, Message: "the query is empty", Position: &diag.Span{}, Hint: "select * from stdin"},
		},
		{
			name: "a column the input does not have", args: []string{"select id, priorty from stdin"}, stdin: board, wantCode: codeRejected,
			want: errorBody{
				Kind: diag.ColumnNotFound, Exit: codeRejected,
				Message:  `column "priorty" not found in stdin`,
				Position: &diag.Span{Offset: 11, Length: 7},
			},
		},
		{
			name: "a table that is not stdin", args: []string{"select id from tasks"}, stdin: board, wantCode: codeRejected,
			want: errorBody{
				Kind: diag.TableNotFound, Exit: codeRejected,
				Message:    `table "tasks" not found: the input is the table stdin`,
				Position:   &diag.Span{Offset: 15, Length: 5},
				Candidates: []string{"stdin"},
				Hint:       "select id from stdin",
			},
		},
		{
			name: "input that this build does not read", args: []string{"select * from stdin"}, stdin: `["a","b"]`, wantCode: codeRejected,
			want: errorBody{
				Kind: diag.UnsupportedSyntax, Exit: codeRejected,
				Message: "row 1 of the input is a string: this build reads only rows that are objects",
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			got := execute(c.args, strings.NewReader(c.stdin), &stdout, &stderr)
			if got != c.wantCode {
				t.Fatalf("exit code = %d, want %d (stderr: %q)", got, c.wantCode, stderr.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout = %q, want empty", stdout.String())
			}
			body := decodeError(t, stderr.String())
			if show(body) != show(c.want) {
				t.Errorf("error = %s\n want  %s", show(body), show(c.want))
			}
		})
	}
}

func show(b errorBody) string {
	out, _ := json.Marshal(b)
	return string(out)
}

// The line is the contract other tools read, so its bytes are pinned once:
// the key order, the keys that are left out, and < and > written as they are.
func TestExecute_ErrorLineBytes(t *testing.T) {
	var stdout, stderr bytes.Buffer
	execute([]string{"select id from tasks"}, strings.NewReader(board), &stdout, &stderr)
	want := `{"error":{"kind":"table-not-found","retryable":false,"exit":2,` +
		`"message":"table \"tasks\" not found: the input is the table stdin",` +
		`"position":{"offset":15,"length":5},"candidates":["stdin"],"hint":"select id from stdin"}}` + "\n"
	if got := stderr.String(); got != want {
		t.Errorf("stderr = %s want     %s", got, want)
	}

	stderr.Reset()
	execute([]string{"select 1 from stdin"}, strings.NewReader(board), &stdout, &stderr)
	want = `{"error":{"kind":"unsupported-syntax","retryable":false,"exit":2,` +
		`"message":"\"1\" is not supported yet: this build runs only \"select <columns> from stdin\" and \"select * from stdin\"",` +
		`"position":{"offset":7,"length":1}}}` + "\n"
	if got := stderr.String(); got != want {
		t.Errorf("stderr = %s want     %s", got, want)
	}
}

func TestExecute_BrokenInputIsRejected(t *testing.T) {
	var stdout, stderr bytes.Buffer
	got := execute([]string{"select * from stdin"}, strings.NewReader(`[{"id": oops}]`), &stdout, &stderr)
	if got != codeRejected {
		t.Fatalf("exit code = %d, want %d", got, codeRejected)
	}
	body := decodeError(t, stderr.String())
	if body.Kind != diag.InputParse || !strings.HasPrefix(body.Message, "the input is not valid JSON: ") {
		t.Errorf("error = %s, want input-parse", show(body))
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want empty", stdout.String())
	}
}

// An input without rows is not an error: the query runs, returns no rows, and
// stderr says that nothing checked the column names.
func TestExecute_EmptyInputWarns(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if got := execute([]string{"select id, lane from stdin"}, strings.NewReader("[]"), &stdout, &stderr); got != codeOK {
		t.Fatalf("exit code = %d, want %d (stderr: %q)", got, codeOK, stderr.String())
	}
	if got, want := stdout.String(), "id\tlane\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	want := `{"warning":{"kind":"columns-unchecked","message":"the input has no rows, so its columns are unknown and the column names in the query were not checked"}}` + "\n"
	if got := stderr.String(); got != want {
		t.Errorf("stderr = %s want     %s", got, want)
	}
}

// --help is the one place the exit-code contract is written down, so every
// code must appear there beside its meaning.
func TestExecute_HelpDocumentsExitCodes(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if got := execute([]string{"--help"}, strings.NewReader(""), &stdout, &stderr); got != codeOK {
		t.Fatalf("exit code = %d, want %d (stderr: %q)", got, codeOK, stderr.String())
	}
	for _, want := range []string{
		fmt.Sprintf("  %d  ok\n", codeOK),
		fmt.Sprintf("  %d  the query, the input or the arguments are wrong\n", codeRejected),
		fmt.Sprintf("  %d  internal or I/O error\n", codeInternal),
		fmt.Sprintf(`"exit":%d,`, codeRejected),
	} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("--help does not document %q:\n%s", want, stdout.String())
		}
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("closed pipe") }

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("device gone") }

// A stream that cannot be read or written is an I/O failure, not a mistake in
// the query.
func TestExecute_StreamFailuresAreInternal(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		stdin   io.Reader
		stdout  io.Writer
		wantMsg string
	}{
		{name: "stdout, for --version", args: []string{"--version"}, stdin: strings.NewReader(""), stdout: failingWriter{}, wantMsg: "write: closed pipe"},
		{name: "stdout, for a result", args: []string{"select id from stdin"}, stdin: strings.NewReader(board), stdout: failingWriter{}, wantMsg: "write: closed pipe"},
		{name: "stdin", args: []string{"select id from stdin"}, stdin: failingReader{}, stdout: io.Discard, wantMsg: "read the input: device gone"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var stderr bytes.Buffer
			if got := execute(c.args, c.stdin, c.stdout, &stderr); got != codeInternal {
				t.Fatalf("exit code = %d, want %d (stderr: %q)", got, codeInternal, stderr.String())
			}
			body := decodeError(t, stderr.String())
			if body.Kind != diag.Internal || body.Exit != codeInternal || body.Message != c.wantMsg {
				t.Errorf("error = %s, want internal, exit %d, %q", show(body), codeInternal, c.wantMsg)
			}
		})
	}
}

// A query that cannot be read fails before quern waits for any input.
func TestExecute_BadQueryDoesNotReadStdin(t *testing.T) {
	var stdout, stderr bytes.Buffer
	got := execute([]string{"select id from stdin limit 1"}, failingReader{}, &stdout, &stderr)
	if got != codeRejected {
		t.Fatalf("exit code = %d, want %d (stderr: %q)", got, codeRejected, stderr.String())
	}
	if body := decodeError(t, stderr.String()); body.Kind != diag.UnsupportedSyntax {
		t.Errorf("error = %s, want unsupported-syntax", show(body))
	}
}
