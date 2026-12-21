package cli

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/version"
)

func TestExecute_ExitCodes(t *testing.T) {
	cases := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string // substring; "" means stdout must be empty
		wantStderr string // substring; "" means stderr must be empty
	}{
		{name: "no argument is a usage error", args: nil, wantCode: codeUsage, wantStderr: "an argument is required"},
		{name: "--help", args: []string{"--help"}, wantCode: codeOK, wantStdout: "Usage:"},
		{name: "-h", args: []string{"-h"}, wantCode: codeOK, wantStdout: "Usage:"},
		{name: "--version", args: []string{"--version"}, wantCode: codeOK, wantStdout: "quern " + version.Version},
		{name: "-v", args: []string{"-v"}, wantCode: codeOK, wantStdout: "quern " + version.Version},
		{name: "unknown flag", args: []string{"--yaml"}, wantCode: codeUsage, wantStderr: `unknown flag "--yaml"`},
		{name: "argument after a flag", args: []string{"--version", "extra"}, wantCode: codeUsage, wantStderr: `unexpected argument "extra"`},
		{name: "a query is refused", args: []string{"select id from stdin"}, wantCode: codeUsage, wantStderr: "not implemented yet"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			got := execute(c.args, &stdout, &stderr)
			if got != c.wantCode {
				t.Fatalf("exit code = %d, want %d (stderr: %q)", got, c.wantCode, stderr.String())
			}
			checkStream(t, "stdout", stdout.String(), c.wantStdout)
			checkStream(t, "stderr", stderr.String(), c.wantStderr)
		})
	}
}

// --help is the one place the exit-code contract is written down, so every
// code must appear there beside its meaning.
func TestExecute_HelpDocumentsExitCodes(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if got := execute([]string{"--help"}, &stdout, &stderr); got != codeOK {
		t.Fatalf("exit code = %d, want %d (stderr: %q)", got, codeOK, stderr.String())
	}
	for _, want := range []string{
		fmt.Sprintf("  %d  ok\n", codeOK),
		fmt.Sprintf("  %d  usage error\n", codeUsage),
		fmt.Sprintf("  %d  internal or I/O error\n", codeInternal),
	} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("--help does not document %q:\n%s", want, stdout.String())
		}
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("closed pipe") }

// Output that cannot be written is an I/O failure, not a usage error.
func TestExecute_WriteFailureIsInternal(t *testing.T) {
	var stderr bytes.Buffer
	if got := execute([]string{"--version"}, failingWriter{}, &stderr); got != codeInternal {
		t.Fatalf("exit code = %d, want %d", got, codeInternal)
	}
	if !strings.Contains(stderr.String(), "closed pipe") {
		t.Errorf("stderr = %q, want it to name the write error", stderr.String())
	}
}

func checkStream(t *testing.T, name, got, want string) {
	t.Helper()
	if want == "" {
		if got != "" {
			t.Errorf("%s = %q, want empty", name, got)
		}
		return
	}
	if !strings.Contains(got, want) {
		t.Errorf("%s = %q, want it to contain %q", name, got, want)
	}
}
