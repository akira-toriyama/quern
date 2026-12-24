package oracle

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// RunAll runs the queries in one process of DuckDB and returns their results in
// the same order. A process takes some 30 ms to start and a small query less than
// one, so this is the way to run thousands. Queries over the same input should
// follow one another, because the input is read again when it changes.
//
// The answers are those of Run. DuckDB prints its errors to another stream, so
// RunAll asks Run again for each query that DuckDB refused: it is slow if there
// are many of them. The input is a view, as it is for Run, and DuckDB reads the
// file again for each query. Over a table, DuckDB 2.0.1 keeps the rows where
// `size.owner` is NULL for `select size from stdin where size.owner`, if some
// object has no key owner.
//
// The SQL of a query is one statement without a semicolon at the end.
func (d *DuckDB) RunAll(ctx context.Context, queries []Query) ([]*Result, error) {
	dir, err := os.MkdirTemp("", "quern-oracle-batch")
	if err != nil {
		return nil, fmt.Errorf("oracle: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	script, err := d.script(dir, queries)
	if err != nil {
		return nil, fmt.Errorf("oracle: write the input: %w", err)
	}

	// One thread: the queries are small, and the caller runs several processes.
	cmd := exec.CommandContext(ctx, d.bin, append(session(Zone), "-cmd", "set threads=1")...)
	cmd.Dir = d.Root
	cmd.Stdin = script
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	// The exit code is 1 if DuckDB refused any query, and the errors are in stderr.
	if err := cmd.Run(); err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](err); !ok || !exit.Exited() {
			return nil, fmt.Errorf("oracle: run DuckDB: %w", err)
		}
	}
	answers, err := split(&stdout, len(queries))
	if err != nil {
		return nil, fmt.Errorf("oracle: %w\n%s", err, stderr.String())
	}
	results := make([]*Result, len(queries))
	failed := make([]error, len(queries))
	// A process each for the queries without a result or without a DESCRIBE.
	var again sync.WaitGroup
	free := make(chan struct{}, 4)
	for i, answer := range answers {
		if results[i], err = decode(answer); err == nil {
			continue
		}
		free <- struct{}{}
		again.Go(func() {
			defer func() { <-free }()
			results[i], failed[i] = d.Run(ctx, queries[i])
		})
	}
	again.Wait()
	if err := errors.Join(failed...); err != nil {
		return nil, err
	}
	return results, nil
}

// mark starts the line in front of the answer to a query. No line of JSON starts
// with it.
const mark = "@"

// script is what the process reads: each input as a view, and each query with
// its DESCRIBE after a mark. The inputs go to files in dir.
func (d *DuckDB) script(dir string, queries []Query) (io.Reader, error) {
	var b bytes.Buffer
	zone := Zone
	for i, q := range queries {
		if q.zone() != zone {
			zone = q.zone()
			fmt.Fprintf(&b, "set TimeZone='%s';\n", zone)
		}
		if i == 0 || q.Input != queries[i-1].Input || q.JSON != queries[i-1].JSON || q.DefaultReader != queries[i-1].DefaultReader {
			path := d.abs(q.Input)
			if q.Input == "" {
				path = filepath.Join(dir, strconv.Itoa(i)+".json")
				if err := os.WriteFile(path, []byte(q.JSON), 0o600); err != nil {
					return nil, err
				}
			}
			// Without the drop, a bad input would leave the one before it.
			fmt.Fprintf(&b, "drop view if exists stdin;\ncreate view stdin as %s;\n", q.read(path))
		}
		fmt.Fprintf(&b, ".print %s%d\n%s\n;\ndescribe %s\n;\n", mark, i, q.SQL, q.SQL)
	}
	return &b, nil
}

// split cuts the output at the marks and returns what follows each of the n.
func split(output io.Reader, n int) ([][]byte, error) {
	answers := make([][]byte, 0, n)
	in := bufio.NewReader(output)
	for {
		line, err := in.ReadBytes('\n')
		if rest, ok := bytes.CutPrefix(line, []byte(mark)); ok {
			if got := strings.TrimSpace(string(rest)); got != strconv.Itoa(len(answers)) {
				return nil, fmt.Errorf("the output of DuckDB has the mark %s after %d queries", got, len(answers))
			}
			answers = append(answers, nil)
		} else if len(answers) > 0 {
			last := len(answers) - 1
			answers[last] = append(answers[last], line...)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	if len(answers) != n {
		return nil, fmt.Errorf("DuckDB answered %d of %d queries", len(answers), n)
	}
	return answers, nil
}
