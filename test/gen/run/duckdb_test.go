//go:build parity

package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// writeList writes the queries to list.json in dir, one on each line, and returns
// its path.
func writeList(t *testing.T, dir string, queries ...string) string {
	t.Helper()
	path := filepath.Join(dir, "list.json")
	if err := os.WriteFile(path, []byte(strings.Join(queries, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// runList runs the program with args and returns what it printed. It fails the
// test unless the exit code is 0.
func runList(t *testing.T, args ...string) string {
	t.Helper()
	var out, errs bytes.Buffer
	if code := run(args, &out, &errs); code != 0 {
		t.Fatalf("%q: exit %d: %s%s", args, code, out.String(), errs.String())
	}
	return out.String()
}

// counted reports whether the report counts n in the line of this name.
func counted(report, name string, n int) bool {
	return regexp.MustCompile(fmt.Sprintf(`(?m)^%s +%d$`, regexp.QuoteMeta(name), n)).MatchString(report)
}

// sameQuery is a query that quern and DuckDB answer alike in every zone.
const sameQuery = `{"input": [{"id": 1}], "sql": "select id from stdin order by id"}`

// Of a list, the program prints each query that stops in quern alone, with its
// number in the list, without -stops. DuckDB computes nothing of a comparison
// with NULL, which is NULL in every row, and quern computes the other side first
// and stops at it: 2^63 seconds are no time.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestRun_PrintsTheQueriesOfAListThatStopQuernAlone(t *testing.T) {
	const stops = `{"name": "no time", "input": [{"id": 1, "lane": 9223372036854775808}, {"id": 2, "lane": null}], "sql": "select id from stdin where to_timestamp(lane) <= null"}`
	report := runList(t, "-queries", writeList(t, t.TempDir(), sameQuery, stops))
	if !counted(report, "stops in quern alone", 1) {
		t.Fatalf("no query stops in quern alone:\n%s", report)
	}
	if want := "\nquery 1 (no time): stops in quern alone: "; !strings.Contains(report, want) || !strings.Contains(report, `where to_timestamp(lane) <= null`) {
		t.Errorf("the report does not print the query with %q:\n%s", want, report)
	}
}

// -zone runs both quern and DuckDB in its zone. 20:30 in UTC is the next day in
// Tokyo, so the query has a row in UTC alone, and quern in another zone than
// DuckDB would give a row that DuckDB does not.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestRun_AListInAZone(t *testing.T) {
	list := writeList(t, t.TempDir(), `{"input": [{"id": 1, "t": "2026-12-27T20:30:00Z"}], "sql": "select id from stdin where t::date = date '2026-12-27' order by id"}`)
	for _, c := range []struct {
		zone  string
		args  []string
		empty int
	}{
		{"UTC", []string{"-queries", list, "-zone", "UTC"}, 0},
		{"Asia/Tokyo", []string{"-queries", list}, 1},
	} {
		report := runList(t, c.args...)
		if !strings.Contains(report, ", zone "+c.zone+", ") || !counted(report, "same", 1) || !counted(report, "results without a row", c.empty) {
			t.Errorf("%q: want zone %s, 1 same and %d without a row:\n%s", c.args, c.zone, c.empty, report)
		}
	}
}

// The program runs in the directory of its list, outside the repository, and
// reads the path of the list and of an input from there.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestRun_AListOutsideTheRepository(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "rows.json"), []byte(`[{"id": 2}, {"id": 1}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	writeList(t, dir, sameQuery, `{"input": "rows.json", "sql": "select id from stdin order by id"}`)
	t.Chdir(dir)
	if report := runList(t, "-queries", "list.json"); !counted(report, "same", 2) {
		t.Errorf("want 2 same:\n%s", report)
	}
}

// Of a query whose rows differ, the program prints both whole results, and not
// only the rows that differ. The SQL for DuckDB stands for a quern that is wrong.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestRun_PrintsBothResultsOfRowsThatDiffer(t *testing.T) {
	const differs = `{"input": [{"id": 1}, {"id": 2}, {"id": 3}], "sql": "select id from stdin order by id", "expect": "differs: D-013", "duckdb": "select * from (values (1), (4), (3)) as t(id) order by id"}`
	var out, errs bytes.Buffer
	if code := run([]string{"-queries", writeList(t, t.TempDir(), sameQuery, differs)}, &out, &errs); code != 1 {
		t.Fatalf("exit %d, want 1: %s%s", code, out.String(), errs.String())
	}
	report := out.String()
	for _, want := range []string{
		"\nquery 1: to fix: the rows differ\n",
		"    only DuckDB: [\"4\"]\n    only quern:  [\"2\"]\n",
		"  DuckDB answers 3 rows:\n    [\"id\"]\n    [\"1\"]\n    [\"3\"]\n    [\"4\"]\n  quern answers 3 rows:\n    [\"id\"]\n    [\"1\"]\n    [\"2\"]\n    [\"3\"]\n",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("the report does not have %q:\n%s", want, report)
		}
	}
}
