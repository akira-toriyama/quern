package slt

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/akira-toriyama/quern/test/oracle"
)

// Reader holds the options of read_json with which DuckDB reads objects as
// quern does. They are those of package oracle, which a test checks, without
// maximum_object_size: with 1 GiB there, DuckDB asks for 2 GiB of memory for each
// table, and the inputs here are small.
const Reader = "sample_size=-1, field_appearance_threshold=0, map_inference_threshold=-1"

// DuckDB is the pinned DuckDB. Unlike package oracle, it runs many statements in
// one process.
type DuckDB struct{ bin string }

// Find returns the DuckDB of scripts/duckdb.sh, which downloads it if it is not
// there yet.
func Find(ctx context.Context, root string) (*DuckDB, error) {
	cmd := exec.CommandContext(ctx, "sh", "scripts/duckdb.sh")
	cmd.Dir = root
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("scripts/duckdb.sh gave no DuckDB: %w", err)
	}
	return &DuckDB{bin: strings.TrimSpace(string(out))}, nil
}

// ErrTimeout says that DuckDB was stopped. The outputs of the steps that ended
// before are still good.
var ErrTimeout = errors.New("DuckDB took too long")

// Steps runs each step in one process and returns what each printed: the rows as
// JSON, or the message of an error, after which the next step runs all the same.
// A step is one or more statements. The process can read and write files in dir
// and nowhere else, and it cannot load an extension or change a setting.
func (d *DuckDB) Steps(ctx context.Context, dir string, timeout time.Duration, steps []string) ([]string, error) {
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	const mark = "@@quern-slt@@"
	var script strings.Builder
	fmt.Fprintf(&script, `.bail off
.highlight off
.highlight_errors off
set autoinstall_known_extensions=false;
set TimeZone='%s';
set threads=1;
set memory_limit='2GB';
set allowed_directories=['%s/'];
set enable_external_access=false;
set lock_configuration=true;
`, oracle.Zone, dir)
	for _, step := range steps {
		// The line break ends a comment at the end of the step.
		fmt.Fprintf(&script, ".print %s\n%s\n;\n", mark, step)
	}
	fmt.Fprintf(&script, ".print %s\n", mark)

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, d.bin, "-no-init", "-json")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(script.String())
	var out bytes.Buffer
	// One stream for both keeps an error at its place between the marks.
	cmd.Stdout, cmd.Stderr = &out, &out
	runErr := cmd.Run()
	parts := strings.Split(out.String(), mark+"\n")
	if len(parts) != len(steps)+2 {
		if ctx.Err() != nil {
			return parts[min(1, len(parts)):max(1, len(parts)-1)], ErrTimeout
		}
		return nil, fmt.Errorf("DuckDB ran %d of %d steps: %w\n%s", len(parts)-2, len(steps), runErr, parts[len(parts)-1])
	}
	if first := strings.TrimSpace(parts[0]); first != "" {
		return nil, fmt.Errorf("DuckDB refused its settings: %s", first)
	}
	outputs := parts[1 : len(parts)-1]
	for i := range outputs {
		outputs[i] = strings.TrimSpace(outputs[i])
	}
	return outputs, nil
}

var errorLine = regexp.MustCompile(`(?m)^[A-Z][A-Za-z ]* Error: `)

// Failure returns the error in the output of a step, or "".
func Failure(output string) string {
	if at := errorLine.FindStringIndex(output); at != nil && !strings.HasPrefix(output, "[") {
		return output[at[0]:]
	}
	return ""
}

// Input returns the statements that make input the table stdin, or the tables
// of the schema stdin. The rows are written to files in dir, whose names start
// with name.
func Input(dir, name string, input jsontext.Value) (string, error) {
	view := func(table, file string, rows jsontext.Value) (string, error) {
		path := filepath.Join(dir, file)
		if err := os.WriteFile(path, rows, 0o600); err != nil {
			return "", err
		}
		return fmt.Sprintf("create or replace view %s as select * from read_json('%s', %s);\n", table, path, Reader), nil
	}
	if input.Kind() == jsontext.KindBeginArray {
		return view("stdin", name+".json", input)
	}
	var tables Tables
	if err := json.Unmarshal(input, &tables); err != nil {
		return "", err
	}
	sql := "drop schema if exists stdin cascade;\ncreate schema stdin;\n"
	for i, t := range tables {
		s, err := view("stdin."+Quote(t.Name), fmt.Sprintf("%s-%d.json", name, i), t.Rows)
		if err != nil {
			return "", err
		}
		sql += s
	}
	return sql, nil
}

// Quote returns name as a quoted name of SQL.
func Quote(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }

// Results runs every case of files on DuckDB, and returns a result for each case
// of each file. An error of DuckDB is a result: it has Err set. A nil result has a
// value that is not JSON, such as NaN. dir is an empty directory for the inputs.
func (d *DuckDB) Results(ctx context.Context, dir string, files []*File) ([][]*oracle.Result, error) {
	// A process takes many files, because starting one takes longer than most
	// queries do.
	const batch = 40
	results := make([][]*oracle.Result, len(files))
	err := InParallel((len(files)+batch-1)/batch, func(n int) error {
		from, to := n*batch, min((n+1)*batch, len(files))
		return d.batch(ctx, dir, from, files[from:to], results[from:to])
	})
	return results, err
}

// batch runs files in one process and fills results. first is the number of the
// first file, for the names of the inputs.
func (d *DuckDB) batch(ctx context.Context, dir string, first int, files []*File, results [][]*oracle.Result) error {
	var steps []string
	for i, f := range files {
		current := -1
		for _, c := range f.Cases {
			view := ""
			if c.Input != current {
				var err error
				if view, err = Input(dir, fmt.Sprintf("input-%d-%d", first+i, c.Input), f.Inputs[c.Input]); err != nil {
					return fmt.Errorf("%s: %w", f.Source, err)
				}
				current = c.Input
			}
			steps = append(steps, view, c.SQL, "describe "+c.SQL)
		}
	}
	outputs, err := d.Steps(ctx, dir, 2*time.Minute, steps)
	if err != nil {
		return fmt.Errorf("the files from %s to %s: %w", files[0].Source, files[len(files)-1].Source, err)
	}
	for i, f := range files {
		results[i] = make([]*oracle.Result, len(f.Cases))
		for j, c := range f.Cases {
			view, rows, types := outputs[0], outputs[1], outputs[2]
			outputs = outputs[3:]
			if view != "" {
				return fmt.Errorf("%s: DuckDB does not read the input %d: %s", f.Source, c.Input, view)
			}
			if results[i][j], err = result(rows, types); err != nil {
				return fmt.Errorf("%s: line %d: %w", f.Source, c.Line, err)
			}
		}
	}
	return nil
}

// result reads what DuckDB printed for a query and for its DESCRIBE.
func result(rows, types string) (*oracle.Result, error) {
	if failure := Failure(rows); failure != "" {
		return &oracle.Result{Err: failure}, nil
	}
	res := &oracle.Result{}
	if err := json.Unmarshal([]byte(types), &res.Columns); err != nil {
		return nil, fmt.Errorf("the types of the result: %w\n%s", err, types)
	}
	if err := json.Unmarshal([]byte(rows), &res.Rows, jsontext.AllowDuplicateNames(true),
		json.WithUnmarshalers(json.UnmarshalFromFunc(readRow))); err != nil {
		return nil, nil
	}
	return res, nil
}

// InParallel calls do with each number below n, on every processor at once, and
// joins the errors.
func InParallel(n int, do func(i int) error) error {
	var wg sync.WaitGroup
	next := make(chan int)
	errs := make([]error, n)
	for range runtime.GOMAXPROCS(0) {
		wg.Go(func() {
			for i := range next {
				errs[i] = do(i)
			}
		})
	}
	for i := range n {
		next <- i
	}
	close(next)
	wg.Wait()
	return errors.Join(errs...)
}

// readRow reads an object as its values. Two columns can have one name.
func readRow(dec *jsontext.Decoder, row *[]jsontext.Value) error {
	var members Tables
	if err := members.UnmarshalJSONFrom(dec); err != nil {
		return err
	}
	*row = make([]jsontext.Value, len(members))
	for i, m := range members {
		(*row)[i] = m.Rows
	}
	return nil
}
