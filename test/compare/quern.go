package compare

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/akira-toriyama/quern"
	"github.com/akira-toriyama/quern/test/oracle"
)

// Quern runs sql over input in this process and returns what quern did. It starts
// no process, so it is the way to run many queries, and leaves out only the command
// line. A panic is a broken Output and not the end of the caller.
//
// It sets the time zone of the process to oracle.Zone.
func Quern(input io.Reader, sql string) *Output {
	out, _ := QuernWarnings(input, sql)
	return out
}

// QuernWarnings is Quern with the warnings of the query.
func QuernWarnings(input io.Reader, sql string) (out *Output, warnings []quern.Warning) {
	useZone()
	defer func() {
		if cause := recover(); cause != nil {
			out, warnings = &Output{Broken: fmt.Sprintf("it panics: %v", cause)}, nil
		}
	}()
	res, err := quern.Run(input, sql, quern.Options{})
	if err != nil {
		failed, ok := errors.AsType[*quern.Error](err)
		if !ok {
			return &Output{Broken: fmt.Sprintf("its error is a %T: %v", err, err)}, nil
		}
		return &Output{Kind: string(failed.Kind), Stderr: failed.Message + "\n"}, nil
	}
	var stdout bytes.Buffer
	if err := res.WriteTSV(&stdout); err != nil {
		return &Output{Broken: "it cannot write the result: " + err.Error()}, nil
	}
	return Read(stdout.String(), "", 0), res.Warnings
}

// useZone puts this process in the time zone in which the oracle runs DuckDB,
// as the variable TZ does for a process of quern.
var useZone = sync.OnceFunc(func() {
	loc, err := time.LoadLocation(oracle.Zone)
	if err != nil {
		panic("compare: no time zone " + oracle.Zone + ": " + err.Error())
	}
	time.Local = loc
	if err := os.Setenv("TZ", oracle.Zone); err != nil {
		panic("compare: set TZ: " + err.Error())
	}
})
