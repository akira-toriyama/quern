package compare

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/akira-toriyama/quern"
	"github.com/akira-toriyama/quern/test/oracle"
)

// Quern runs sql over input in this process and returns what quern did. It starts
// no process, so it is the way to run many queries, and leaves out only the command
// line. A panic is a broken Output and not the end of the caller.
func Quern(input io.Reader, sql string) *Output {
	out, _ := QuernWarnings(input, sql)
	return out
}

// QuernWarnings is Quern with the warnings of the query.
func QuernWarnings(input io.Reader, sql string) (out *Output, warnings []quern.Warning) {
	return quernIn(input, sql, zone())
}

// QuernIn returns QuernWarnings for the time zone of this name, in which DuckDB
// then has to run too (oracle.Query.Zone). "" is oracle.Zone, as it is there.
func QuernIn(name string) (func(input io.Reader, sql string) (*Output, []quern.Warning), error) {
	if name == "" {
		name = oracle.Zone
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, err
	}
	return func(input io.Reader, sql string) (*Output, []quern.Warning) { return quernIn(input, sql, loc) }, nil
}

func quernIn(input io.Reader, sql string, loc *time.Location) (out *Output, warnings []quern.Warning) {
	defer func() {
		if cause := recover(); cause != nil {
			out, warnings = &Output{Broken: fmt.Sprintf("it panics: %v", cause)}, nil
		}
	}()
	res, err := quern.Run(input, sql, quern.Options{Zone: loc})
	if err != nil {
		failed, ok := errors.AsType[*quern.Error](err)
		if !ok {
			return &Output{Broken: fmt.Sprintf("its error is a %T: %v", err, err)}, nil
		}
		return &Output{Kind: string(failed.Kind), Stderr: failed.Message + "\n"}, nil
	}
	var stdout bytes.Buffer
	text, err := res.Render(quern.Format{})
	if err == nil {
		err = text.Write(&stdout)
	}
	if err != nil {
		return &Output{Broken: "it cannot write the result: " + err.Error()}, nil
	}
	return Read(stdout.String(), "", 0), res.Warnings
}

// zone is the time zone in which the oracle runs DuckDB.
var zone = sync.OnceValue(func() *time.Location {
	loc, err := time.LoadLocation(oracle.Zone)
	if err != nil {
		panic("compare: no time zone " + oracle.Zone + ": " + err.Error())
	}
	return loc
})
