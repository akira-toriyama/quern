// Package oracle runs a query on the DuckDB that quern is measured against, so
// a test can ask what the right answer is instead of having it written down.
// It knows nothing of quern.
//
//	db := oracle.Open(t)
//	res, err := db.Run(t.Context(), oracle.Query{
//		JSON: `[{"id":"a","n":1}]`,
//		SQL:  "select id from stdin where n = 1",
//	})
//
// The result has the type of each column and the values as DuckDB prints them
// in JSON. A query that DuckDB refuses is a Result with Err set; the error of
// Run means that there is no answer to compare with. Print Command beside a
// failure: it repeats the query on DuckDB alone. RunAll runs many queries in one
// process of DuckDB.
//
// Every test that calls Open carries the build tag parity, because the plain
// `go test ./...` runs where there is no DuckDB:
//
//	//go:build parity
//
// scripts/parity.sh runs those tests, in scripts/check.sh and in CI. The check
// go-bite does not pass the tag, and stops with exit 2 on a new or changed test
// that it cannot run. So the doc comment of such a test ends with the line
//
//	bite-exempt: needs the build tag parity, which go-bite does not pass
package oracle

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Zone is the time zone of a query that names no other. A test that compares
// quern with DuckDB runs quern with TZ set to it. It has a name, because an offset such as
// GMT+09:00 is not a TZ, and it is not UTC, so that a time read in the wrong
// zone shows.
const Zone = "Asia/Tokyo"

// The options of read_json. DuckDB always reads the whole input before it
// decides a type.
const (
	// defaultReader leaves the rest to DuckDB.
	defaultReader = "sample_size=-1"
	// quernReader reads the input as quern does, where that is a decision about
	// the input as a whole: an object always has fields and is never a MAP
	// (D-012 in docs/duckdb-differences.md), and one object may be large (D-028).
	quernReader = defaultReader + ", field_appearance_threshold=0, map_inference_threshold=-1, maximum_object_size=1073741824"
)

// DuckDB is the pinned DuckDB command line.
type DuckDB struct {
	// Root is the root of the repository. A relative Query.Input starts there.
	Root string
	bin  string
}

// Open returns the DuckDB that scripts/duckdb.sh pins, which the script
// downloads if it is not there yet. Without it the test fails. It never skips:
// a comparison that did not run must not look like one that passed.
func Open(t testing.TB) *DuckDB {
	t.Helper()
	db, err := Find(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// Find is Open for a program that is not a test. The error says why there is no
// DuckDB.
func Find(ctx context.Context) (*DuckDB, error) {
	root, err := findRoot()
	if err != nil {
		return nil, fmt.Errorf("oracle: %w", err)
	}
	// The script gives curl 300 seconds for each of its attempts.
	ctx, cancel := context.WithTimeout(ctx, 6*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "scripts/duckdb.sh")
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("oracle: scripts/duckdb.sh gave no DuckDB: %w\n%s", err, stderr.String())
	}
	return &DuckDB{Root: root, bin: strings.TrimSpace(string(out))}, nil
}

// module is the path in the go.mod of the repository.
const module = "github.com/akira-toriyama/quern"

// findRoot returns the root of the repository that this package was built from,
// so that a program built from it runs in any directory, such as the one of its
// list of queries. A build without the paths of its source (-trimpath) has only
// the working directory, and findRoot looks above it.
func findRoot() (string, error) {
	if _, file, _, ok := runtime.Caller(0); ok && filepath.IsAbs(file) {
		// file is test/oracle/oracle.go.
		if root := filepath.Dir(filepath.Dir(filepath.Dir(file))); isRoot(root) {
			return root, nil
		}
	}
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for !isRoot(dir) {
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no go.mod of %s at the source of this program or above the working directory: run it in the repository", module)
		}
		dir = parent
	}
	return dir, nil
}

// isRoot reports whether dir has the go.mod of the repository, and not one of
// another module.
func isRoot(dir string) bool {
	text, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return false
	}
	for line := range strings.Lines(string(text)) {
		if name, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.Trim(strings.TrimSpace(name), `"`) == module
		}
	}
	return false
}

// Query is one SQL statement over one input, which the SQL calls stdin.
type Query struct {
	// Input is the path of the file with the JSON. Set Input or JSON.
	Input string
	// JSON is the input itself.
	JSON string
	SQL  string
	// DefaultReader reads the input with the settings that DuckDB has by itself,
	// to show what quern does otherwise.
	DefaultReader bool
	// Zone is the name of the time zone, or "" for the constant Zone.
	Zone string
}

func (q Query) zone() string {
	if q.Zone != "" {
		return q.Zone
	}
	return Zone
}

// Result is what DuckDB answered.
type Result struct {
	Columns []Column
	// Rows holds one JSON value per column in each row, in DuckDB's spelling:
	// a HUGEINT, a DECIMAL and every kind of time are strings.
	Rows [][]jsontext.Value
	// Err is the message of DuckDB when it refused the query or the input, and
	// is empty when the query ran.
	Err string
}

// Column is a name and a type as DuckDB's DESCRIBE spells it, such as
// STRUCT(tags VARCHAR[], mark "NULL").
type Column struct {
	Name string `json:"column_name"`
	Type string `json:"column_type"`
}

// File returns the path of the input. JSON is written to a file named after its
// content, which stays there after the test, so that Command keeps working.
func (q Query) File() (string, error) {
	if q.Input != "" {
		return q.Input, nil
	}
	path := q.savedPath()
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return "", err
	}
	// Tests of several packages, and of several worktrees, write here at the
	// same time. The rename keeps a half-written file out of sight.
	tmp, err := os.CreateTemp(filepath.Dir(path), "*.tmp")
	if err != nil {
		return "", err
	}
	_, err = tmp.WriteString(q.JSON)
	if err := errors.Join(err, tmp.Close()); err != nil {
		return "", err
	}
	return path, os.Rename(tmp.Name(), path)
}

func (q Query) savedPath() string {
	sum := sha256.Sum256([]byte(q.JSON))
	return filepath.Join(os.TempDir(), "quern-oracle", fmt.Sprintf("%x.json", sum[:6]))
}

// maxArgument is the size that one argument of a command stays below on Linux
// (MAX_ARG_STRLEN). macOS has no limit for one argument, so Run checks it: a query
// that is longer runs on a Mac and fails in CI with "argument list too long".
const maxArgument = 128 << 10

// Run runs q. The error says that DuckDB could not be asked or that its output
// could not be read, never that DuckDB refused the query.
func (d *DuckDB) Run(ctx context.Context, q Query) (*Result, error) {
	path, err := q.File()
	if err != nil {
		return nil, fmt.Errorf("oracle: write the input: %w", err)
	}
	if _, err := os.Stat(d.abs(path)); err != nil {
		return nil, fmt.Errorf("oracle: read the input: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	// The types come from a DESCRIBE after the query. JSON does not show them,
	// and a result without rows does not even show the names.
	args := append(q.arguments(path), "-c", "describe "+q.SQL)
	for _, arg := range args {
		if len(arg) >= maxArgument {
			return nil, fmt.Errorf("oracle: an argument for DuckDB has %d bytes, and Linux takes fewer than %d: RunAll writes the queries to a script", len(arg), maxArgument)
		}
	}
	cmd := exec.CommandContext(ctx, d.bin, args...)
	cmd.Dir = d.Root
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		exit, ok := errors.AsType[*exec.ExitError](err)
		if !ok || !exit.Exited() || stderr.Len() == 0 {
			return nil, fmt.Errorf("oracle: run DuckDB: %w\n%s", err, stderr.String())
		}
		return &Result{Err: strings.TrimSpace(stderr.String())}, nil
	}
	res, err := decode(stdout.Bytes())
	if err != nil {
		return nil, fmt.Errorf("oracle: read the output of DuckDB (NaN and Infinity are not JSON): %w\n%s", err, q.SQL)
	}
	return res, nil
}

func (d *DuckDB) abs(path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(d.Root, path)
}

// arguments are the ones that the header of scripts/duckdb.sh asks for, and the
// view that gives the input its name.
func (q Query) arguments(path string) []string {
	return append(session(q.zone()), "-cmd", "create view stdin as "+q.read(path), "-c", q.SQL)
}

// session are the arguments that do not depend on the query but for its zone.
func session(zone string) []string {
	return []string{
		"-no-init", "-json",
		"-cmd", "set autoinstall_known_extensions=false",
		"-cmd", "set TimeZone='" + zone + "'",
	}
}

// read is the SQL that reads the input at path.
func (q Query) read(path string) string {
	reader := quernReader
	if q.DefaultReader {
		reader = defaultReader
	}
	return "select * from read_json('" + strings.ReplaceAll(path, "'", "''") + "', " + reader + ")"
}

// Command returns the shell command that runs q on DuckDB alone. It is run at
// the root of the repository.
func (d *DuckDB) Command(q Query) string {
	var b strings.Builder
	path := q.Input
	if path == "" {
		path = q.savedPath()
		fmt.Fprintf(&b, "mkdir -p %s && printf '%%s' %s > %s\n", quote(filepath.Dir(path)), quote(q.JSON), quote(path))
	}
	b.WriteString(`"$(sh scripts/duckdb.sh)"`)
	for _, arg := range q.arguments(path) {
		b.WriteByte(' ')
		if strings.HasPrefix(arg, "-") {
			b.WriteString(arg)
		} else {
			b.WriteString(quote(arg))
		}
	}
	return b.String()
}

func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// offsetWarning is what DuckDB 2.0.1 prints to stdout in front of the rows, for
// an OFFSET without an ORDER BY, if a part of its plan does not keep the order of
// the input. `= any(…)` is such a part, because DuckDB plans it as a join. The
// rows after it are an answer like any other, but which rows the OFFSET skipped
// is up to DuckDB. Each of the two lines can stand in the codes of a colour.
var offsetWarning = regexp.MustCompile(`^(?:\x1b\[\d+m)*WARNING:\n(?:\x1b\[\d+m)*OFFSET is applied[^\n]*\n\n(?:\x1b\[\d+m)*`)

// decode reads the rows of the query and then those of its DESCRIBE.
func decode(output []byte) (*Result, error) {
	output = offsetWarning.ReplaceAll(output, nil)
	// A result can have two columns of the same name.
	dec := jsontext.NewDecoder(bytes.NewReader(lowerNull(output)), jsontext.AllowDuplicateNames(true))
	var rows []jsontext.Value
	if err := json.UnmarshalDecode(dec, &rows); err != nil {
		return nil, err
	}
	res := &Result{}
	if err := json.UnmarshalDecode(dec, &res.Columns); err != nil {
		return nil, err
	}
	if _, err := dec.ReadToken(); err != io.EOF {
		return nil, errors.New("more than one result: the SQL must be one statement")
	}
	for _, raw := range rows {
		row, err := members(raw)
		if err != nil {
			return nil, err
		}
		if len(row) != len(res.Columns) {
			return nil, fmt.Errorf("a row has %d values, and the result has %d columns", len(row), len(res.Columns))
		}
		res.Rows = append(res.Rows, row)
	}
	return res, nil
}

// members returns the values of a JSON object in the order they are written.
func members(object jsontext.Value) ([]jsontext.Value, error) {
	dec := jsontext.NewDecoder(bytes.NewReader(object), jsontext.AllowDuplicateNames(true))
	if _, err := dec.ReadToken(); err != nil {
		return nil, err
	}
	var values []jsontext.Value
	for dec.PeekKind() != jsontext.KindEndObject {
		if _, err := dec.ReadToken(); err != nil {
			return nil, err
		}
		v, err := dec.ReadValue()
		if err != nil {
			return nil, err
		}
		values = append(values, v.Clone())
	}
	return values, nil
}

// lowerNull writes each NULL outside a string as null. DuckDB prints a list whose
// elements have the type JSON as `["x", 1, NULL]`.
func lowerNull(output []byte) []byte {
	if !bytes.Contains(output, []byte("NULL")) {
		return output
	}
	out := bytes.Clone(output)
	quoted := false
	for i := 0; i < len(out); i++ {
		switch {
		case quoted && out[i] == '\\':
			i++
		case out[i] == '"':
			quoted = !quoted
		case !quoted && bytes.HasPrefix(out[i:], []byte("NULL")):
			copy(out[i:], "null")
		}
	}
	return out
}
