//go:build parity

package parity

import (
	"encoding/json/jsontext"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/test/oracle"
)

const tasks = `[{"id":"a","n":1,"at":"2026-12-16T17:10:00+09:00"},{"id":"b","n":2,"at":"2026-12-14T00:00:00+09:00"}]`

// fakeQuern returns a harness whose quern ignores the query and always gives
// the same answer.
func fakeQuern(t *testing.T, db *oracle.DuckDB, stdout, stderr string, exit int) *harness {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{
		"stdout": stdout,
		"stderr": stderr,
		"exit":   string(rune('0' + exit)),
		"quern": `#!/bin/sh
dir="$(dirname "$0")"
cat "$dir/stdout"
cat "$dir/stderr" >&2
exit "$(cat "$dir/exit")"
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return &harness{db: db, quern: filepath.Join(dir, "quern"), tmp: dir}
}

func stop(kind string) string {
	return `{"error":{"kind":"` + kind + `","retryable":false,"exit":2,"message":"m"}}` + "\n"
}

// Every way in which quern can be wrong fails its case, and the right answer to
// the same query passes. A comparison that lets one of them through would report
// green on it from then on.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestCheck(t *testing.T) {
	db := oracle.Open(t)
	const byOrder = "select id, n from stdin order by n desc"
	const plain = "select id, n from stdin"
	rows := func(text ...string) *table {
		tab := &table{Columns: []string{"id"}}
		for _, id := range text {
			tab.Rows = append(tab.Rows, []jsontext.Value{jsontext.Value(`"` + id + `"`)})
		}
		return tab
	}
	cases := []struct {
		name   string
		c      parityCase
		stdout string
		stderr string
		exit   int
		// want is a part of the report, or "" when the case has to pass.
		want string
	}{
		{name: "right", c: parityCase{SQL: byOrder, Expect: same}, stdout: "id\tn\nb\t2\na\t1\n"},
		{name: "a wrong value", c: parityCase{SQL: byOrder, Expect: same}, stdout: "id\tn\nb\t2\na\t3\n", want: `only DuckDB: ["a" "1"]`},
		{name: "a missing row", c: parityCase{SQL: byOrder, Expect: same}, stdout: "id\tn\nb\t2\n", want: `only DuckDB: ["a" "1"]`},
		{name: "a row too many", c: parityCase{SQL: byOrder, Expect: same}, stdout: "id\tn\nb\t2\na\t1\na\t1\n", want: `only quern:  ["a" "1"]`},
		{name: "a wrong order", c: parityCase{SQL: byOrder, Expect: same}, stdout: "id\tn\na\t1\nb\t2\n", want: "the order of the rows differs"},
		{name: "any order without ORDER BY", c: parityCase{SQL: plain, Expect: same}, stdout: "id\tn\nb\t2\na\t1\n"},
		{name: "a wrong column name", c: parityCase{SQL: plain, Expect: same}, stdout: "id\tN\na\t1\nb\t2\n", want: "the columns differ"},
		{name: "the string NULL", c: parityCase{SQL: "select 'NULL' as s from stdin limit 1", Expect: same}, stdout: "s\nNULL\n"},
		{name: "a NULL for the string NULL", c: parityCase{SQL: "select 'NULL' as s from stdin limit 1", Expect: same}, stdout: "s\n\\N\n", want: `only quern:  ["\\N"]`},
		{name: "the string NULL for a NULL", c: parityCase{SQL: "select null as s from stdin limit 1", Expect: same}, stdout: "s\nNULL\n", want: `only DuckDB: ["\\N"]`},
		{name: "cells that do not fit the header", c: parityCase{SQL: plain, Expect: same}, stdout: "id\tn\na\n", want: "row 1 has 1 cells, and the header has 2"},

		{name: "only quern stops", c: parityCase{SQL: plain, Expect: same}, stderr: stop("type-mismatch"), exit: 2, want: "stops with type-mismatch, and DuckDB runs the query"},
		{name: "unsupported where DuckDB runs", c: parityCase{SQL: plain, Expect: same}, stderr: stop("unsupported-syntax"), exit: 2, want: "stops with unsupported-syntax, and DuckDB runs the query"},
		{name: "both stop", c: parityCase{SQL: "select x from stdin", Expect: same, Error: "column-not-found"}, stderr: stop("column-not-found"), exit: 2},
		{name: "only DuckDB stops", c: parityCase{SQL: "select x from stdin", Expect: same, Error: "column-not-found"}, stdout: "x\n", want: "runs the query, and the case expects the error column-not-found"},
		{name: "both stop for another reason", c: parityCase{SQL: "select x from stdin", Expect: same, Error: "column-not-found"}, stderr: stop("internal"), exit: 3, want: "stops with internal"},
		{name: "DuckDB stops and the case does not say so", c: parityCase{SQL: "select x from stdin", Expect: same}, stdout: "x\n", want: "DuckDB refuses the query"},
		{name: "the case names an error and DuckDB runs", c: parityCase{SQL: plain, Expect: same, Error: "type-mismatch"}, stderr: stop("type-mismatch"), exit: 2, want: "DuckDB runs the query, and the case expects"},
		{name: "a panic", c: parityCase{SQL: plain, Expect: unsupported}, stderr: "panic: boom\n", exit: 2, want: "stderr is not one error"},

		{name: "unsupported", c: parityCase{SQL: plain, Expect: unsupported}, stderr: stop("unsupported-syntax"), exit: 2},
		{name: "unsupported and it runs", c: parityCase{SQL: plain, Expect: unsupported}, stdout: "id\tn\na\t1\nb\t2\n", want: "set expect to same"},
		{name: "unsupported and it stops otherwise", c: parityCase{SQL: plain, Expect: unsupported}, stderr: stop("sql-syntax"), exit: 2, want: "stops with sql-syntax"},
		{name: "unsupported SQL that DuckDB refuses", c: parityCase{SQL: "select id from stdin where", Expect: unsupported}, stderr: stop("unsupported-syntax"), exit: 2, want: "DuckDB refuses the query"},
		{name: "a difference to come, and it runs", c: parityCase{SQL: "select id from stdin", Expect: unsupported, Then: "differs: D-1", Returns: rows("b", "a")}, stdout: "id\nb\na\n", want: "set expect to differs: D-1"},
		{name: "no --schema yet", c: parityCase{SQL: plain, Expect: unsupported, Schema: jsontext.Value(`{}`)}, stderr: stop("usage"), exit: 2},
		{name: "a usage error without a schema", c: parityCase{SQL: plain, Expect: unsupported}, stderr: stop("usage"), exit: 2, want: "stops with usage"},

		{name: "a listed difference", c: parityCase{SQL: "select id from stdin", Expect: "differs: D-1", Returns: rows("b", "a")}, stdout: "id\nb\na\n"},
		{name: "another result than the listed one", c: parityCase{SQL: "select id from stdin", Expect: "differs: D-1", Returns: rows("b", "a")}, stdout: "id\na\n", want: "does not return what the case says"},
		{name: "a difference that is none", c: parityCase{SQL: "select id from stdin", Expect: "differs: D-1", Returns: rows("a", "b")}, stdout: "id\na\nb\n", want: "DuckDB does the same"},
		{name: "an order that DuckDB returns by chance", c: parityCase{SQL: "select id from stdin", Expect: "differs: D-007", Returns: rows("a", "b")}, stdout: "id\na\nb\n"},
		{name: "more than another order", c: parityCase{SQL: "select id from stdin", Expect: "differs: D-007", Returns: rows("b")}, stdout: "id\nb\n", want: "shows more than D-007"},
		{name: "a difference that other SQL has", c: parityCase{SQL: "select id from stdin", Expect: "differs: D-1", DuckDB: "select id from stdin where n = 2"}, stdout: "id\nb\n"},
		{name: "in any order without ORDER BY", c: parityCase{SQL: "select n from stdin", Expect: "differs: D-1", DuckDB: "select n + 1 as n from stdin"}, stdout: "n\n3\n2\n"},
		{name: "another result than that of the other SQL", c: parityCase{SQL: "select id from stdin", Expect: "differs: D-1", DuckDB: "select id from stdin where n = 2"}, stdout: "id\na\n", want: `only DuckDB: ["b"]`},
		{name: "the result of the listed SQL itself", c: parityCase{SQL: "select id from stdin", Expect: "differs: D-1", DuckDB: "select id from stdin where n = 2"}, stdout: "id\na\nb\n", want: `only quern:  ["a"]`},
		{name: "a wrong order for the other SQL", c: parityCase{SQL: "select n from stdin order by n", Expect: "differs: D-1", DuckDB: "select n + 1 as n from stdin order by n"}, stdout: "n\n3\n2\n", want: "the order of the rows differs"},
		{name: "other SQL with the same result", c: parityCase{SQL: "select id from stdin", Expect: "differs: D-1", DuckDB: "select id from stdin order by id desc"}, stdout: "id\na\nb\n", want: "does not show D-1"},
		{name: "other SQL that DuckDB refuses", c: parityCase{SQL: "select id from stdin", Expect: "differs: D-1", DuckDB: "select x from stdin"}, stdout: "id\na\n", want: `DuckDB refuses the SQL in "duckdb"`},
		{name: "a difference to come, with other SQL", c: parityCase{SQL: "select id from stdin", Expect: unsupported, Then: "differs: D-1", DuckDB: "select id from stdin where n = 2"}, stderr: stop("unsupported-syntax"), exit: 2},
		{name: "a listed error", c: parityCase{SQL: "select id from stdin", Expect: "differs: D-1", Error: "zero-index"}, stderr: stop("zero-index"), exit: 2},
		{name: "a listed error that both give", c: parityCase{SQL: "select x from stdin", Expect: "differs: D-1", Error: "column-not-found"}, stderr: stop("column-not-found"), exit: 2, want: "DuckDB does the same"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.c.Input = jsontext.Value(tasks)
			got, err := fakeQuern(t, db, c.stdout, c.stderr, c.exit).check(t.Context(), &c.c)
			if err != nil {
				t.Fatal(err)
			}
			if c.want == "" && got != "" {
				t.Errorf("the case failed:\n%s", got)
			}
			if !strings.Contains(got, c.want) {
				t.Errorf("report = %q, want it to contain %q", got, c.want)
			}
		})
	}
}

// A literal without an offset is midnight in the time zone of the program, so
// both have to run in the same one.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestCheck_RunsQuernInTheTimeZoneOfDuckDB(t *testing.T) {
	h := fakeQuern(t, oracle.Open(t), "", "", 0)
	if err := os.WriteFile(h.quern, []byte("#!/bin/sh\nprintf 'z\\n%s\\n' \"$TZ\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	c := &parityCase{Input: jsontext.Value(tasks), SQL: "select current_setting('TimeZone') as z from stdin limit 1", Expect: same}
	got, err := h.check(t.Context(), c)
	if err != nil || got != "" {
		t.Errorf("%v\n%s", err, got)
	}
}

// A failure has to be enough to work on without running anything first.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestCheck_ReportShowsBothResultsAndHowToRunDuckDB(t *testing.T) {
	c := &parityCase{Input: jsontext.Value(tasks), SQL: "select id from stdin", Expect: same}
	h := fakeQuern(t, oracle.Open(t), "id\nz\n", "", 0)
	got, err := h.check(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	file, err := c.query().File()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"sql:\n    select id from stdin\n",
		"input: " + file + "\n",
		"DuckDB:\n    id VARCHAR\n    [\"a\"]\n    [\"b\"]\n",
		"quern:\n    id\n    z\n",
		"root of the repository:\n" + strings.TrimRight(indent(h.db.Command(c.query())), "\n"),
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the report does not contain %q:\n%s", want, got)
		}
	}
}

// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestValidate(t *testing.T) {
	ids := []string{"D-1"}
	kinds := []string{"unsupported-syntax", "column-not-found", "zero-index"}
	listed := parityCase{Name: "listed", Input: jsontext.Value(`[]`), SQL: "q", Expect: "differs: D-1", Error: "zero-index"}
	cases := []struct {
		name string
		c    parityCase
		want string
	}{
		{name: "right", c: parityCase{Name: "x", Expect: same}},
		{name: "right, for later", c: parityCase{Name: "x", Expect: unsupported, Then: "differs: D-1", Error: "zero-index"}},
		{name: "a second case of the name", c: parityCase{Name: "listed", Expect: same}, want: "another case in this file has the name"},
		{name: "a name that -run cannot take", c: parityCase{Name: "a b", Expect: same}, want: "name must be"},
		{name: "no such outcome", c: parityCase{Name: "x", Expect: "skip"}, want: `expect is "skip"`},
		{name: "no id", c: parityCase{Name: "x", Expect: "differs: "}, want: `expect is "differs: "`},
		{name: "no id for later", c: parityCase{Name: "x", Expect: unsupported, Then: "differs: "}, want: `only "differs: <id>"`},
		{name: "an id that is not listed", c: parityCase{Name: "x", Expect: "differs: D-9", Error: "zero-index"}, want: "D-9 is not in docs/duckdb-differences.md"},
		{name: "an id for later that is not listed", c: parityCase{Name: "x", Expect: unsupported, Then: "differs: D-9", Error: "zero-index"}, want: "D-9 is not in docs/duckdb-differences.md"},
		{name: "then in a case that runs", c: parityCase{Name: "x", Expect: same, Then: "differs: D-1"}, want: `then is only for an "unsupported" case`},
		{name: "a difference without a result", c: parityCase{Name: "x", Expect: "differs: D-1"}, want: `needs one of "returns", "error" and "duckdb"`},
		{name: "a difference with two results", c: parityCase{Name: "x", Expect: "differs: D-1", Error: "zero-index", DuckDB: "select 2"}, want: `needs one of "returns", "error" and "duckdb"`},
		{name: "a difference with other SQL", c: parityCase{Name: "x", Expect: "differs: D-1", DuckDB: "select 2"}},
		{name: "other SQL that is the same", c: parityCase{Name: "x", Expect: "differs: D-1", DuckDB: "select 1"}, want: "duckdb is the same SQL as sql"},
		{name: "other SQL without a difference", c: parityCase{Name: "x", Expect: same, DuckDB: "select 2"}, want: "duckdb is only for a listed difference"},
		{name: "a result without a difference", c: parityCase{Name: "x", Expect: same, Returns: &table{}}, want: "returns is only for a listed difference"},
		{name: "no such kind", c: parityCase{Name: "x", Expect: same, Error: "column-missing"}, want: `error is "column-missing"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.c.Input, c.c.SQL = jsontext.Value(`[]`), "select 1"
			got := strings.Join(validate([]suite{{topic: "t", cases: []*parityCase{&listed, &c.c}}}, ids, kinds, nil), "\n")
			if c.want == "" && got != "" || !strings.Contains(got, c.want) {
				t.Errorf("problems = %q, want %q", got, c.want)
			}
		})
	}

	// The one case points at D-1.
	lists := []struct {
		name   string
		ids    []string
		exempt []string
		want   string
	}{
		{name: "every difference has a case", ids: []string{"D-1"}},
		{name: "a difference without a case", ids: []string{"D-1", "D-2"}, want: "D-2 is in docs/duckdb-differences.md, and no case points at it"},
		{name: "a difference that cannot have a case", ids: []string{"D-1", "D-2"}, exempt: []string{"D-2"}},
		{name: "an exemption covers only its own id", ids: []string{"D-1", "D-2", "D-3"}, exempt: []string{"D-2"}, want: "D-3 is in docs/duckdb-differences.md, and no case points at it"},
		{name: "an exemption that is not listed", ids: []string{"D-1"}, exempt: []string{"D-2"}, want: "D-2 is in withoutCase, and not in docs/duckdb-differences.md"},
		{name: "an exemption that has a case", ids: []string{"D-1"}, exempt: []string{"D-1"}, want: "D-1 is in withoutCase, and a case points at it: remove it from withoutCase"},
	}
	for _, l := range lists {
		t.Run(l.name, func(t *testing.T) {
			got := strings.Join(validate([]suite{{topic: "t", cases: []*parityCase{&listed}}}, l.ids, kinds, l.exempt), "\n")
			if got != l.want {
				t.Errorf("problems = %q, want %q", got, l.want)
			}
		})
	}
}

// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestCellEqual(t *testing.T) {
	cases := []struct {
		typ  string
		duck string
		cell string
		want bool
	}{
		{typ: "BIGINT", duck: `10`, cell: "10", want: true},
		{typ: "BIGINT", duck: `9007199254740993`, cell: "9007199254740992", want: false},
		{typ: "HUGEINT", duck: `"3"`, cell: "3", want: true},
		{typ: "DECIMAL(3,2)", duck: `"1.50"`, cell: "1.5", want: true},
		{typ: "DOUBLE", duck: `1000.0`, cell: "1e3", want: true},
		{typ: "DOUBLE", duck: `0.1`, cell: "0.10000000000000002", want: false},
		{typ: "DECIMAL(3,2)", duck: `"1.50"`, cell: "3/2", want: false},
		{typ: "DOUBLE", duck: `1000.0`, cell: "1_000", want: false},
		{typ: "BIGINT", duck: `null`, cell: `\N`, want: true},
		{typ: "BIGINT", duck: `null`, cell: "NULL", want: false},
		{typ: "BIGINT", duck: `0`, cell: `\N`, want: false},
		{typ: "VARCHAR", duck: `"NULL"`, cell: "NULL", want: true},
		{typ: "VARCHAR", duck: `"NULL"`, cell: `\N`, want: false},
		{typ: "VARCHAR", duck: `"\\N"`, cell: `\N`, want: false},
		{typ: "VARCHAR", duck: `"\\N"`, cell: `\\N`, want: true},
		{typ: "JSON", duck: `null`, cell: "null", want: false},
		{typ: "VARCHAR", duck: `null`, cell: "", want: false},
		{typ: "VARCHAR", duck: `"1"`, cell: "1.0", want: false},
		{typ: "TIMESTAMP WITH TIME ZONE", duck: `"2026-12-16 17:10:00+09"`, cell: "2026-12-16T08:10:00Z", want: true},
		{typ: "TIMESTAMP WITH TIME ZONE", duck: `"2026-12-16 17:10:00.5+05:30"`, cell: "2026-12-16T17:10:00.500+05:30", want: true},
		{typ: "TIMESTAMP WITH TIME ZONE", duck: `"2026-12-16 17:10:00+09"`, cell: "2026-12-16T17:10:00Z", want: false},
		// The text of a time is not a time: a cast to VARCHAR has one right spelling.
		{typ: "VARCHAR", duck: `"2026-12-16 17:10:00+09"`, cell: "2026-12-16T17:10:00+09:00", want: false},
		{typ: "TIMESTAMP", duck: `"2026-12-16 17:10:00"`, cell: "2026-12-16T17:10:00", want: true},
		{typ: "DATE", duck: `"2026-09-01"`, cell: "2026-9-1", want: true},
		{typ: "TIME", duck: `"17:10:00"`, cell: "17:10", want: true},
		{typ: "UUID", duck: `"550e8400-e29b-41d4-a716-446655440000"`, cell: "550E8400-E29B-41D4-A716-446655440000", want: true},
		{typ: "INTERVAL", duck: `"1 day"`, cell: "24:00:00", want: false},
		{typ: `"NULL"`, duck: `null`, cell: `\N`, want: true},

		{typ: "VARCHAR", duck: `"a\tb\\n"`, cell: `a\tb\\n`, want: true},
		{typ: "VARCHAR", duck: `"a\\nb"`, cell: `a\nb`, want: false},
		{typ: "VARCHAR", duck: `"[\"a\nb\"]"`, cell: `["a\nb"]`, want: true},

		{typ: "VARCHAR[]", duck: `["a\nb\\"]`, cell: `["a\nb\\"]`, want: true},
		{typ: "VARCHAR[]", duck: `["a\nb"]`, cell: `["a\\nb"]`, want: false},
		{typ: "VARCHAR[]", duck: `["a","b"]`, cell: `["a", "b"]`, want: true},
		{typ: "VARCHAR[]", duck: `["a","b"]`, cell: `["b","a"]`, want: false},
		{typ: "VARCHAR[]", duck: `["1"]`, cell: `[1]`, want: false},
		{typ: "VARCHAR[]", duck: `["a"]`, cell: `a`, want: false},
		{typ: "HUGEINT[]", duck: `["1"]`, cell: `[1]`, want: true},
		{typ: "BIGINT[]", duck: `[1]`, cell: `["1"]`, want: false},
		{typ: "TIMESTAMP WITH TIME ZONE[]", duck: `["2026-12-16 17:10:00+09"]`, cell: `["2026-12-16T17:10:00+09:00"]`, want: true},
		{typ: `STRUCT("a b" DATE, x STRUCT(y BIGINT)[], "c""d" "NULL")`, duck: `{"a b":"2026-09-01","x":[{"y":1}],"c\"d":null}`, cell: `{"a b":"2026-9-1","x":[{"y":1}],"c\"d":null}`, want: true},
		{typ: "STRUCT(a BIGINT, b BIGINT)", duck: `{"a":1,"b":null}`, cell: `{"a":1}`, want: true},
		{typ: "STRUCT(a BIGINT, b BIGINT)", duck: `{"a":1,"b":null}`, cell: `{"b":null,"a":1}`, want: true},
		{typ: "STRUCT(a BIGINT, b BIGINT)", duck: `{"a":1,"b":2}`, cell: `{"a":1}`, want: false},
		{typ: "STRUCT(a BIGINT, b BIGINT)", duck: `{"a":1,"b":2}`, cell: `{"a":2,"b":1}`, want: false},
		{typ: "STRUCT(a BIGINT)", duck: `{"a":1}`, cell: `{"a":1,"b":null}`, want: false},
		{typ: "STRUCT(a BIGINT, b DATE)", duck: `{"a":1,"b":"2026-09-01"}`, cell: `{"b":"2026-9-1","a":1}`, want: true},
		{typ: "STRUCT(a BIGINT)", duck: `{"a":1}`, cell: `{"A":1}`, want: false},
		{typ: "STRUCT(a STRUCT(b BIGINT))", duck: `{"a":{"b":null}}`, cell: `{"a":{}}`, want: true},
		{typ: "STRUCT(a STRUCT(b BIGINT))", duck: `{"a":{"b":null}}`, cell: `{}`, want: false},
		{typ: "STRUCT(a DOUBLE)[]", duck: `[{"a":1000.0},{"a":null}]`, cell: `[{"a":1e3},{}]`, want: true},
		{typ: "MAP(VARCHAR, BIGINT)", duck: `{"a":1,"b":null}`, cell: `{"a":1}`, want: false},
		{typ: "MAP(VARCHAR, DATE)", duck: `{"k":"2026-09-01","l":"2026-09-02"}`, cell: `{"k":"2026-9-1","l":"2026-9-2"}`, want: true},
		{typ: "JSON", duck: `{"a":1.0}`, cell: `{"a":1}`, want: true},
		{typ: "JSON", duck: `1000.0`, cell: "1e3", want: true},
		{typ: "JSON", duck: `0.1`, cell: "0.10", want: true},
		{typ: "JSON", duck: `9007199254740993`, cell: "9007199254740992", want: false},
		{typ: "JSON", duck: `{"a":1,"b":null}`, cell: `{"a":1}`, want: false},
		{typ: "JSON", duck: `"web"`, cell: `"web"`, want: true},
		{typ: "JSON", duck: `"web"`, cell: `web`, want: false},
	}
	for _, c := range cases {
		typ, err := parseType(c.typ)
		if err != nil {
			t.Errorf("parseType: %v", err)
			continue
		}
		if got := cellEqual(typ, jsontext.Value(c.duck), c.cell); got != c.want {
			t.Errorf("cellEqual(%s, %s, %q) = %t, want %t", c.typ, c.duck, c.cell, got, c.want)
		}
	}
}

// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestEndsInOrderBy(t *testing.T) {
	cases := []struct {
		sql  string
		want bool
	}{
		{sql: "select id from stdin ORDER\n BY id", want: true},
		{sql: "select id from (select id from stdin) order by(id)", want: true},
		{sql: "select id from stdin", want: false},
		{sql: "select list(id order by n) as ids from stdin", want: false},
		{sql: `select 'a '' order by b' as "x order by y" from stdin`, want: false},
	}
	for _, c := range cases {
		if got := endsInOrderBy(c.sql); got != c.want {
			t.Errorf("endsInOrderBy(%q) = %t, want %t", c.sql, got, c.want)
		}
	}
}
