package messages

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"flag"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern"
)

var update = flag.Bool("update", false, "write the errors into testdata/messages")

func run(input []byte, sql string) (*quern.Result, *quern.Error) {
	res, err := quern.Run(bytes.NewReader(input), sql, quern.Options{})
	if err != nil {
		failed, _ := errors.AsType[*quern.Error](err)
		return nil, failed
	}
	return res, nil
}

func asJSON(t *testing.T, res *quern.Result) []byte {
	t.Helper()
	var b bytes.Buffer
	out, err := res.Render(quern.Format{JSON: true})
	if err == nil {
		err = out.Write(&b)
	}
	if err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestMessages(t *testing.T) {
	files, err := load()
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("there are no files in testdata/messages")
	}
	for path, file := range files {
		for _, c := range file.Cases {
			t.Run(c.Name, func(t *testing.T) { check(t, file.Inputs[c.Input], c) })
		}
		if !*update {
			continue
		}
		text, err := json.Marshal(file, jsontext.WithIndent("  "), json.Deterministic(true))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(text, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func check(t *testing.T, input []byte, c *Case) {
	if input == nil {
		t.Fatalf("there is no input %q", c.Input)
	}
	_, failed := run(input, c.SQL)
	if failed == nil {
		t.Fatalf("%s runs, or its error is no *quern.Error", c.SQL)
	}
	got := Error{string(failed.Kind), failed.Message, failed.Candidates, failed.Hint}
	if *update {
		c.Error = got
	} else if !reflect.DeepEqual(got, c.Error) {
		t.Errorf("%s\n got %+v\nwant %+v", c.SQL, got, c.Error)
	}
	if got.Hint != "" {
		sql, err := suggested(got.Hint)
		if err != nil {
			t.Fatal(err)
		}
		if _, failed := run(input, sql); failed != nil {
			t.Errorf("the hint does not run: %s\n%v", sql, failed)
		}
	}
	for _, sql := range c.Try {
		if !strings.Contains(got.Message, sql) {
			t.Errorf("the message does not have %q", sql)
		}
		if _, failed := run(input, sql); failed != nil {
			t.Errorf("%s does not run: %v", sql, failed)
		}
	}
	piped(t, input, c)
}

// piped runs the queries of c.Pipe and returns the JSON that the last one reads.
func piped(t *testing.T, input []byte, c *Case) []byte {
	for i, sql := range c.Pipe {
		if !strings.Contains(c.Error.Message, sql) {
			t.Errorf("the message does not have %q", sql)
		}
		res, failed := run(input, sql)
		if failed != nil {
			t.Fatalf("%s does not run: %v", sql, failed)
		}
		if i < len(c.Pipe)-1 {
			input = asJSON(t, res)
		}
	}
	return input
}
