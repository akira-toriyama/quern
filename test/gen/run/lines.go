package main

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/akira-toriyama/quern/test/gen"
	"github.com/akira-toriyama/quern/test/oracle"
)

// perProcess is how many queries one process of DuckDB checks at most, as many
// as gen.RunQueries gives one.
const perProcess = 1000

// writeLines checks the queries of a list as gen.RunQueries does, and writes a
// line for each, in the order of the list, instead of the report. With plans, each
// line ends in the conditions of DuckDB's plan of the query. It reports whether a
// query failed, as a report does.
func writeLines(ctx context.Context, db *oracle.DuckDB, engine gen.Engine, queries []*gen.Query, zone string, plans bool, w io.Writer) (bool, error) {
	verdicts := make([]gen.Verdict, len(queries))
	tails := make([]string, len(queries))
	workers := min(4, max(1, runtime.NumCPU()/2))
	size := min(perProcess, (len(queries)+workers-1)/workers)
	err := together(ctx, workers, (len(queries)+size-1)/size, func(ctx context.Context, part int) error {
		start, end := part*size, min((part+1)*size, len(queries))
		checked, err := gen.CheckQueries(ctx, db, engine, queries[start:end], zone)
		copy(verdicts[start:end], checked)
		return err
	})
	if err == nil && plans {
		err = together(ctx, workers, len(queries), func(ctx context.Context, i int) error {
			q := queries[i].Oracle()
			q.Zone = zone
			var err error
			tails[i], err = explain(ctx, db, q)
			return err
		})
	}
	if err != nil {
		return false, err
	}
	failed := false
	for i, q := range queries {
		fmt.Fprintln(w, line(i, q, verdicts[i])+tails[i])
		switch verdicts[i].Class {
		case gen.ToFix, gen.Mistake, gen.Unsupported:
			failed = true
		}
	}
	return failed, nil
}

// together calls do for each number below n, in up to workers goroutines at a
// time. It stops at the first error and returns it.
func together(ctx context.Context, workers, n int, do func(ctx context.Context, i int) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var failed error
	var once sync.Once
	next := make(chan int)
	var running sync.WaitGroup
	for range workers {
		running.Go(func() {
			for i := range next {
				if err := do(ctx, i); err != nil {
					once.Do(func() { failed = err })
					cancel()
				}
			}
		})
	}
	for i := 0; i < n && ctx.Err() == nil; i++ {
		next <- i
	}
	close(next)
	running.Wait()
	if failed != nil {
		return failed
	}
	return ctx.Err()
}

// line says what became of the query with this number in the list: its class;
// the listed difference by which only one of the two stopped to convert, or by
// which DuckDB refused it; and the first line of what is wrong, or else the kind of
// quern's error. It holds no name of a file and no time, so that the lines of two
// runs differ only where the queries do.
func line(at int, q *gen.Query, v gen.Verdict) string {
	var b strings.Builder
	fmt.Fprintf(&b, "query %d", at)
	if q.Name != "" {
		fmt.Fprintf(&b, " (%s)", q.Name)
	}
	class := v.Class.String()
	if v.Class == gen.Mistake {
		// The report's name for it, of a list: a query of a list is no case of the
		// generator.
		class = "mistake of the list"
	}
	b.WriteString(": " + class)
	if v.Stop != "" {
		b.WriteString(" " + v.Stop)
	}
	if v.Refused {
		b.WriteString(", DuckDB refuses the query")
	}
	if first, _, _ := strings.Cut(v.Problem, "\n"); first != "" {
		b.WriteString(": " + first)
	} else if v.Kind != "" {
		b.WriteString(", quern's error " + v.Kind)
	}
	return b.String()
}

// explain asks DuckDB for its plan of q, and returns what -explain adds to the
// line of the query: the condition of each FILTER, each after a tab, or the first
// line of the error of a DuckDB that refuses to plan q.
func explain(ctx context.Context, db *oracle.DuckDB, q oracle.Query) (string, error) {
	// Command writes an input of JSON to its file in the command itself, and a
	// large one would not fit in it.
	path, err := q.File()
	if err != nil {
		return "", fmt.Errorf("run: write the input: %w", err)
	}
	q.Input, q.JSON = path, ""
	q.SQL = "explain (format json) " + q.SQL
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", db.Command(q))
	cmd.Dir = db.Root
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		exit, ok := errors.AsType[*exec.ExitError](err)
		if !ok || !exit.Exited() || stderr.Len() == 0 {
			return "", fmt.Errorf("run: ask DuckDB for its plan: %w\n%s", err, stderr.String())
		}
		first, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n")
		return "\tno plan: " + first, nil
	}
	conditions, err := filters(stdout.Bytes())
	if err != nil {
		return "", fmt.Errorf("%w\n%s", err, q.SQL)
	}
	var b strings.Builder
	for _, c := range conditions {
		b.WriteString("\t" + oneLine(c))
	}
	return b.String(), nil
}

// step is a part of the plan that EXPLAIN (FORMAT JSON) prints.
type step struct {
	Name     string                    `json:"name"`
	Children []step                    `json:"children"`
	Info     map[string]jsontext.Value `json:"extra_info"`
}

// filters returns the condition of each FILTER of a plan that EXPLAIN (FORMAT
// JSON) printed, from the top of the plan down, and of the steps below one step in
// their order.
func filters(plan []byte) ([]string, error) {
	var steps []step
	if err := json.Unmarshal(plan, &steps); err != nil {
		return nil, fmt.Errorf("run: read the plan of DuckDB: %w", err)
	}
	var conditions []string
	for len(steps) > 0 {
		s := steps[0]
		steps = slices.Concat(s.Children, steps[1:])
		if s.Name != "FILTER" {
			continue
		}
		var condition string
		if err := json.Unmarshal(s.Info["Expression"], &condition); err != nil {
			// DuckDB writes a condition with a line break, as in a text, as the array of its lines.
			var lines []string
			if json.Unmarshal(s.Info["Expression"], &lines) != nil || len(lines) == 0 {
				return nil, fmt.Errorf("run: a FILTER of the plan of DuckDB has no Expression that is a text or the array of the lines of one: %w", err)
			}
			condition = strings.Join(lines, "\n")
		}
		conditions = append(conditions, condition)
	}
	return conditions, nil
}
