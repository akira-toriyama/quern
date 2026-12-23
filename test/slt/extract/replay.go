package main

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/akira-toriyama/quern/test/slt"
)

// The most that a table may hold to become an input. Larger ones test the
// storage and the threads of DuckDB, which quern does not have.
const (
	maxRows  = 200
	maxBytes = 16 << 10
)

// candidate is a record whose query is in the range.
type candidate struct {
	record
	usage
	// dumps are the tables of the query as they are at that point, by the name
	// that the query gives them.
	dumps map[string]*dump
	// refused is the error of DuckDB for the query on the tables themselves, or "".
	refused string
}

// dump is a table as JSON.
type dump struct {
	rows jsontext.Value
	// why is the reason why the table cannot be an input, or "".
	why string
}

// changes are the first words of the statements that are run to prepare the
// tables. The others set an option, which quern does not have, or reach outside
// of the database.
var changes = words("create insert update delete drop alter truncate merge begin start commit rollback abort end use")

var firstWord = regexp.MustCompile(`^(?:\s|--[^\n]*\n|/\*(?s:.*?)\*/|[;(])*([A-Za-z]+)`)

// chance finds what can give a table other values each time: the clock, random
// numbers, and the names that DuckDB makes up for a PIVOT. A match in a string or
// a comment does no harm.
var chance = regexp.MustCompile(`(?i)\b(now|today|current_\w+|get_current_\w+|localtime\w*|transaction_timestamp|random|\w*uuid\w*|sample|tablesample|pivot)\b`)

func changesByItself(records []record) bool {
	return slices.ContainsFunc(records, func(r record) bool {
		return changes[wordOf(r.sql)] && chance.MatchString(r.sql)
	})
}

func wordOf(sql string) string {
	if m := firstWord.FindStringSubmatch(sql); m != nil {
		return strings.ToLower(m[1])
	}
	return ""
}

// replay runs the statements of a script that prepare tables, up to the last
// candidate, and dumps the tables that each candidate reads. records are all the
// records of the script, and candidates holds those in the range by their index.
func replay(ctx context.Context, db *slt.DuckDB, dir string, records []record, candidates map[int]*candidate) error {
	var steps []string
	// after are called with the outputs of the steps, by the index of the step.
	after := map[int]func(output string){}
	step := func(sql string, then func(string)) {
		if then != nil {
			after[len(steps)] = then
		}
		steps = append(steps, sql)
	}

	fresh := map[string]*dump{}
	files := 0
	left := len(candidates)
	for i, r := range records {
		if left == 0 {
			break
		}
		c := candidates[i]
		if c == nil {
			if r.skip == "" && !r.fails && changes[wordOf(r.sql)] {
				step(r.sql, nil)
				clear(fresh)
			}
			continue
		}
		left--
		c.dumps = map[string]*dump{}
		for _, t := range c.tables {
			name := tableKey(t)
			if fresh[name] == nil {
				fresh[name] = &dump{}
				files++
				dumpTable(step, filepath.Join(dir, fmt.Sprintf("%d", files)), r.sql[t.at:t.at+t.length], fresh[name])
			}
			c.dumps[name] = fresh[name]
		}
		step(r.sql, func(output string) { c.refused = slt.Failure(output) })
	}
	outputs, err := db.Steps(ctx, dir, 20*time.Second, steps)
	if err != nil && !errors.Is(err, slt.ErrTimeout) {
		return err
	}
	for i, output := range outputs {
		if then := after[i]; then != nil {
			then(output)
		}
	}
	return err
}

// tableKey is the name of a table without regard to case.
func tableKey(t tableName) string { return strings.ToLower(strings.Join(t.path, ".")) }

// dumpTable adds the steps that write the table to a file, read it back and
// write it again. The table can be an input if both files are the same and the
// types are of the same kind.
func dumpTable(step func(string, func(string)), file, table string, d *dump) {
	var before, after string
	again := "read_json('" + file + ".json', " + slt.Reader + ")"
	copyTo := func(from, to string) string {
		return fmt.Sprintf("copy (select * from %s limit %d) to '%s' (format json, array true)", from, maxRows+1, to)
	}
	step("describe select * from "+table, func(output string) { before = output })
	step(copyTo(table, file+".json"), func(output string) {
		if output != "" {
			d.why = "the table cannot be written as JSON"
		}
	})
	step("describe select * from "+again, func(output string) { after = output })
	step(copyTo(again, file+".again.json"), func(string) {
		if d.why == "" {
			d.rows, d.why = readDump(file, before, after)
		}
	})
}

func readDump(file, before, after string) (jsontext.Value, string) {
	first, err := os.ReadFile(file + ".json")
	if err != nil {
		return nil, "the table cannot be written as JSON"
	}
	var rows []jsontext.Value
	if err := json.Unmarshal(first, &rows); err != nil {
		return nil, "the table holds NaN or an infinity, or one name twice"
	}
	switch {
	case len(rows) == 0:
		return nil, "the table has no rows, so JSON does not show its columns"
	case len(rows) > maxRows || len(first) > maxBytes:
		return nil, fmt.Sprintf("the table has more than %d rows or %d KiB", maxRows, maxBytes>>10)
	}
	if change := changedType(before, after); change != "" {
		return nil, "a column has another type when it is read from JSON: " + change
	}
	second, err := os.ReadFile(file + ".again.json")
	if err != nil || !bytes.Equal(first, second) {
		return nil, "a value is another one when it is read from JSON"
	}
	text, err := json.Marshal(rows)
	if err != nil {
		return nil, "the table cannot be written as JSON"
	}
	return text, ""
}

// kinds makes one name of the types that JSON does not tell apart. JSON has
// numbers and no widths: DuckDB reads a whole number as a BIGINT and any other one as
// a DOUBLE. It has lists and no arrays of a fixed length.
var kinds = []struct {
	types *regexp.Regexp
	kind  string
}{
	{regexp.MustCompile(`\bU?(TINYINT|SMALLINT|INTEGER|BIGINT|HUGEINT)\b`), "WHOLE"},
	{regexp.MustCompile(`\b(FLOAT|DOUBLE|DECIMAL\(\d+,\d+\))`), "NUMBER"},
	{regexp.MustCompile(`\[\d+\]`), "[]"},
}

// changedType returns the first difference between two outputs of DESCRIBE that
// is more than a width, or "".
func changedType(before, after string) string {
	type column struct {
		Name string `json:"column_name"`
		Type string `json:"column_type"`
	}
	read := func(output string) []column {
		var columns []column
		if json.Unmarshal([]byte(output), &columns) != nil {
			return nil
		}
		for i := range columns {
			for _, k := range kinds {
				columns[i].Type = k.types.ReplaceAllString(columns[i].Type, k.kind)
			}
		}
		return columns
	}
	a, b := read(before), read(after)
	if len(a) != len(b) || len(a) == 0 {
		return "the columns differ"
	}
	for i := range a {
		if a[i].Name != b[i].Name {
			return "the columns differ"
		}
		if a[i].Type != b[i].Type {
			from, _, _ := strings.Cut(a[i].Type, "(")
			to, _, _ := strings.Cut(b[i].Type, "(")
			return from + " to " + to
		}
	}
	return ""
}
