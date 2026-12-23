// Command extract writes testdata/slt: it selects the queries in the range of
// quern from the test files of DuckDB, and turns the tables that they read into
// JSON. Run it at the root of the repository:
//
//	go run ./test/slt/extract
//
// It works in these steps, and DuckDB itself does every one that needs to know
// SQL:
//
//  1. script.go reads each .test file as a list of statements and queries.
//  2. DuckDB parses the queries (json_serialize_sql). tree.go reads the trees,
//     decides which queries are in the range of docs/design.md, and gives each
//     the stage it needs.
//  3. replay.go runs the statements that prepare the tables, in a DuckDB that can
//     reach nothing outside of a temporary directory, and writes the tables of
//     each query as JSON. A table that JSON changes is no input.
//  4. rewrite.go puts stdin in the place of the tables.
//  5. DuckDB runs what is left on the JSON. A query stays if it runs there when it
//     ran on the tables, or if it stops there with the same kind of error.
//
// The last lines say how many queries each step left out, and why.
package main

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"

	"github.com/akira-toriyama/quern/test/oracle"
	"github.com/akira-toriyama/quern/test/slt"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "extract:", err)
		os.Exit(1)
	}
}

// source is one .test file on its way through the steps.
type source struct {
	path       string
	script     script
	candidates map[int]*candidate
	picks      []pick
}

// pick is a query that has its input.
type pick struct {
	slt.Case
	input jsontext.Value
	// refused is the error of DuckDB for the query on the tables, or "".
	refused string
	// tied says that rows can be left out by a LIMIT although others are equal to
	// them.
	tied bool
}

func run(ctx context.Context) error {
	if _, err := os.Stat("go.mod"); err != nil {
		return errors.New("run it at the root of the repository")
	}
	db, err := slt.Find(ctx, ".")
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "sh", "scripts/duckdb-tests.sh")
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("scripts/duckdb-tests.sh: %w", err)
	}
	root := strings.TrimSpace(string(out))
	tmp, err := os.MkdirTemp("", "quern-slt-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	sources, err := readSources(root)
	if err != nil {
		return err
	}
	t := newTally()
	if err := selectQueries(ctx, db, tmp, sources, t); err != nil {
		return err
	}
	sources = slices.DeleteFunc(sources, func(s *source) bool { return len(s.candidates) == 0 })
	fmt.Fprintf(os.Stderr, "extract: preparing the tables of %d files\n", len(sources))
	if err := slt.InParallel(len(sources), func(i int) error {
		return sources[i].toJSON(ctx, db, filepath.Join(tmp, fmt.Sprint(i)), t)
	}); err != nil {
		return err
	}
	dropRepeats(sources, t)
	sources = slices.DeleteFunc(sources, func(s *source) bool { return len(s.picks) == 0 })
	if err := verify(ctx, db, tmp, sources, t); err != nil {
		return err
	}
	if err := write(root, sources, t); err != nil {
		return err
	}
	t.print(os.Stdout)
	return nil
}

func readSources(root string) ([]*source, error) {
	var sources []*source
	err := filepath.WalkDir(filepath.Join(root, "test", "sql"), func(path string, _ fs.DirEntry, err error) error {
		if err != nil || filepath.Ext(path) != ".test" {
			return err
		}
		text, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		name, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		sources = append(sources, &source{path: filepath.ToSlash(name), script: parseScript(string(text))})
		return nil
	})
	return sources, err
}

// selectQueries finds the candidates of every source.
func selectQueries(ctx context.Context, db *slt.DuckDB, tmp string, sources []*source, t *tally) error {
	type at struct {
		s *source
		i int
	}
	var places []at
	var queries []string
	for _, s := range sources {
		s.candidates = map[int]*candidate{}
		t.count("files read", 1)
		if s.script.stop != "" {
			t.count("files read only in part", 1)
			_, why, _ := strings.Cut(s.script.stop, ": ")
			t.because("files read only in part", why)
		}
		for i, r := range s.script.records {
			t.count("statements read", 1)
			switch word := wordOf(r.sql); {
			case word != "select" && word != "with" && word != "from":
				continue
			case r.skip != "":
				t.leave(r.skip, "")
				continue
			}
			t.count("queries read", 1)
			places = append(places, at{s, i})
			queries = append(queries, r.sql)
		}
	}
	answers, err := parseAll(ctx, db, tmp, queries)
	if err != nil {
		return err
	}
	for i, answer := range answers {
		s, r := places[i].s, places[i].s.script.records[places[i].i]
		switch {
		case answer.Error:
			t.leave("DuckDB's parser refuses it", "")
			continue
		case len(answer.Statements) != 1:
			t.leave("it is more than one statement", "")
			continue
		}
		u := readTree(answer.Statements[0], r.sql)
		if u.outside != "" {
			t.leave("it needs SQL that is not in the range", u.outside)
			continue
		}
		s.candidates[places[i].i] = &candidate{record: r, usage: u}
	}
	return nil
}

// toJSON replays the script and builds the file from the candidates.
func (s *source) toJSON(ctx context.Context, db *slt.DuckDB, dir string, t *tally) error {
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	err := replay(ctx, db, dir, s.script.records, s.candidates)
	if err == nil && changesByItself(s.script.records) {
		err = s.leaveChanging(ctx, db, dir+"-again")
	}
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil:
		t.count("files that could not be replayed", 1)
		t.because("files that could not be replayed", s.path+": "+err.Error())
		for range s.candidates {
			t.leave("its file could not be replayed", "")
		}
		return nil
	}
	for _, i := range slices.Sorted(maps.Keys(s.candidates)) {
		c := s.candidates[i]
		if (c.refused != "") != c.fails {
			t.leave("DuckDB does not do on the tables what the file expects", kindOf(c.refused))
			continue
		}
		sql, input, why := rewrite(c)
		if why != "" {
			t.leave("its tables cannot be JSON", why)
			continue
		}
		s.picks = append(s.picks, pick{
			Case:    slt.Case{Line: c.line, Stage: c.stage, Gaps: c.gaps, Ordered: c.ordered, Fails: c.fails, SQL: sql},
			input:   input,
			refused: c.refused,
			tied:    c.limited && (c.ordered || c.stage > 1),
		})
	}
	return nil
}

// leaveChanging replays the script once more, and marks the tables that hold
// something else the second time. With them, each run of this command would write
// other files.
func (s *source) leaveChanging(ctx context.Context, db *slt.DuckDB, dir string) error {
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	again := map[int]*candidate{}
	for i, c := range s.candidates {
		again[i] = &candidate{record: c.record, usage: c.usage}
	}
	if err := replay(ctx, db, dir, s.script.records, again); err != nil {
		return err
	}
	for i, c := range s.candidates {
		for name, d := range c.dumps {
			if d.why == "" && !bytes.Equal(d.rows, again[i].dumps[name].rows) {
				d.why = "the table has other values each time it is made"
			}
		}
	}
	return nil
}

// A loop asks the same question many times, and many files ask for all rows of
// some table. More than these say nothing new.
const (
	maxPerLine = 5
	maxPerSQL  = 10
)

// dropRepeats leaves out a query that earlier ones ask in the same way. Only the
// same text is the same query: `upper('a')` and `upper('A')` are two.
func dropRepeats(sources []*source, t *tally) {
	seen := map[string]bool{}
	perSQL := map[string]int{}
	for _, s := range sources {
		perLine := map[int]int{}
		s.picks = slices.DeleteFunc(s.picks, func(p pick) bool {
			key := string(p.input) + "\n" + p.SQL
			switch {
			case seen[key]:
				t.leave("another query asks the same of the same input", "")
				return true
			case perLine[p.Line] == maxPerLine:
				t.leave(fmt.Sprintf("a loop runs its line more than %d times", maxPerLine), "")
				return true
			case perSQL[p.SQL] == maxPerSQL:
				t.leave(fmt.Sprintf("more than %d inputs have the same query", maxPerSQL), "")
				return true
			}
			seen[key] = true
			perLine[p.Line]++
			perSQL[p.SQL]++
			return false
		})
	}
}

// build returns the file of the picks, with each input once.
func (s *source) build(input func(jsontext.Value) jsontext.Value) *slt.File {
	f := &slt.File{Source: s.path}
	at := map[string]int{}
	for _, p := range s.picks {
		i, ok := at[string(p.input)]
		if !ok {
			i = len(f.Inputs)
			at[string(p.input)] = i
			f.Inputs = append(f.Inputs, input(p.input))
		}
		c := p.Case
		c.Input = i
		f.Cases = append(f.Cases, c)
	}
	return f
}

// verify runs the picks on DuckDB, over the JSON, and keeps those that answer.
// It runs them again with the rows in the reverse order. That shows whether an
// ORDER BY settles the order, and whether a LIMIT chooses between equal rows.
func verify(ctx context.Context, db *slt.DuckDB, tmp string, sources []*source, t *tally) error {
	dir := filepath.Join(tmp, "verify")
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	var files []*slt.File
	for _, s := range sources {
		files = append(files, s.build(func(v jsontext.Value) jsontext.Value { return v }), s.build(reverse))
	}
	results, err := db.Results(ctx, dir, files)
	if err != nil {
		return err
	}
	for i, s := range sources {
		s.keep(results[2*i], results[2*i+1], t)
	}
	return nil
}

func (s *source) keep(results, reversed []*oracle.Result, t *tally) {
	var kept []pick
	for i, p := range s.picks {
		res, other := results[i], reversed[i]
		switch {
		case res == nil || other == nil:
			t.leave("its result holds NaN or an infinity, which JSON lacks", "")
			continue
		case kindOf(res.Err) != kindOf(p.refused):
			t.leave("DuckDB does something else on the JSON", fmt.Sprintf("%s, on the tables %s", did(res.Err), did(p.refused)))
			continue
		case p.tied && !sameRows(res, other):
			t.leave("its LIMIT chooses between rows that its ORDER BY does not tell apart", "")
			continue
		}
		p.Ordered = p.Ordered && !p.Fails && sameOrder(res, other)
		kept = append(kept, p)
	}
	s.picks = kept
}

func did(refusal string) string {
	if refusal == "" {
		return "it runs"
	}
	return kindOf(refusal)
}

// kindOf is the kind of an error: "Binder Error".
func kindOf(refusal string) string {
	kind, _, _ := strings.Cut(refusal, ":")
	return kind
}

func rowTexts(res *oracle.Result) []string {
	rows := make([]string, len(res.Rows))
	for i, row := range res.Rows {
		rows[i] = fmt.Sprintf("%s", row)
	}
	return rows
}

func sameOrder(a, b *oracle.Result) bool { return slices.Equal(rowTexts(a), rowTexts(b)) }

func sameRows(a, b *oracle.Result) bool {
	return slices.Equal(slices.Sorted(slices.Values(rowTexts(a))), slices.Sorted(slices.Values(rowTexts(b))))
}

// reverse returns an input with the rows of each table in the reverse order.
func reverse(input jsontext.Value) jsontext.Value {
	if input.Kind() == jsontext.KindBeginObject {
		var tables slt.Tables
		if err := json.Unmarshal(input, &tables); err != nil {
			panic(err) // rewrite wrote it
		}
		for i := range tables {
			tables[i].Rows = reverse(tables[i].Rows)
		}
		out, err := json.Marshal(tables)
		if err != nil {
			panic(err)
		}
		return out
	}
	var rows []jsontext.Value
	if err := json.Unmarshal(input, &rows); err != nil {
		panic(err)
	}
	slices.Reverse(rows)
	out, err := json.Marshal(rows)
	if err != nil {
		panic(err)
	}
	return out
}

// write replaces the files under testdata/slt.
func write(root string, sources []*source, t *tally) error {
	var files []*slt.File
	for _, s := range sources {
		if len(s.picks) == 0 {
			continue
		}
		files = append(files, s.build(func(v jsontext.Value) jsontext.Value { return v }))
		t.count("files with a selected query", 1)
		for _, p := range s.picks {
			t.keep(p.Case)
		}
	}
	texts, err := slt.Texts(files)
	if err != nil {
		return err
	}
	if texts["LICENSE"], err = os.ReadFile(filepath.Join(root, "LICENSE")); err != nil {
		return err
	}
	if err := os.RemoveAll(slt.Dir); err != nil {
		return err
	}
	if err := os.MkdirAll(slt.Dir, 0o755); err != nil {
		return err
	}
	for name, text := range texts {
		if err := os.WriteFile(filepath.Join(slt.Dir, name), text, 0o644); err != nil {
			return err
		}
	}
	return nil
}
