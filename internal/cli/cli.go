// Package cli is quern's command-line adapter: it reads the arguments and maps
// the outcome to the exit-code contract. It holds no SQL and no JSON logic.
// main is just os.Exit(cli.Execute()).
//
// The arguments are parsed by hand because the shipped binary has no
// dependencies, so there is no CLI framework here.
package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/akira-toriyama/quern/internal/version"
)

// quern's exit-code contract. `quern --help` prints it: usage is built from
// these constants, so the help text cannot drift from the codes.
const (
	codeOK       = 0
	codeUsage    = 2
	codeInternal = 3
)

var usage = fmt.Sprintf(`quern reads JSON from standard input and queries it with SQL.

Running a query is not implemented yet: this build prints its help and its
version, and refuses everything else.

Usage:
  quern --help
  quern --version

Flags:
  -h, --help      Print this help
  -v, --version   Print the build identity on one line

Exit codes:
  %d  ok
  %d  usage error
  %d  internal or I/O error

Errors go to stderr; stdout carries only the payload.
`, codeOK, codeUsage, codeInternal)

// exitError couples an error with the exit code quern returns for it.
type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string { return e.err.Error() }
func (e *exitError) Unwrap() error { return e.err }

func usageErr(format string, a ...any) error {
	return &exitError{code: codeUsage, err: fmt.Errorf(format, a...)}
}

func internalErr(format string, a ...any) error {
	return &exitError{code: codeInternal, err: fmt.Errorf(format, a...)}
}

// Execute runs quern on the process streams and returns its exit code. The
// body is execute, which takes the streams as parameters so the exit-code
// mapping is testable without swapping os.*.
func Execute() int {
	return execute(os.Args[1:], os.Stdout, os.Stderr)
}

func execute(args []string, stdout, stderr io.Writer) int {
	err := run(args, stdout)
	if err == nil {
		return codeOK
	}
	fmt.Fprintln(stderr, "quern: "+err.Error())
	if ee, ok := errors.AsType[*exitError](err); ok {
		return ee.code
	}
	return codeInternal
}

func run(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return usageErr("an argument is required (see quern --help)")
	}
	var payload string
	switch arg := args[0]; {
	case arg == "-h" || arg == "--help":
		payload = usage
	case arg == "-v" || arg == "--version":
		payload = "quern " + version.Get().Human() + "\n"
	case strings.HasPrefix(arg, "-"):
		return usageErr("unknown flag %q (see quern --help)", arg)
	default:
		return usageErr("running a query is not implemented yet (see quern --help)")
	}
	if len(args) > 1 {
		return usageErr("unexpected argument %q after %s", args[1], args[0])
	}
	if _, err := io.WriteString(stdout, payload); err != nil {
		return internalErr("write: %v", err)
	}
	return nil
}
