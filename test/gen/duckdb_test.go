//go:build parity

package gen

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern"
	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/test/compare"
	"github.com/akira-toriyama/quern/test/oracle"
)

// tsv is a result of DuckDB as quern would print it.
func tsv(res *oracle.Result) *compare.Output {
	if res.Err != "" {
		return &compare.Output{Kind: "type-mismatch", Stderr: res.Err}
	}
	out := &compare.Output{}
	for _, col := range res.Columns {
		out.Columns = append(out.Columns, col.Name)
	}
	for _, row := range res.Rows {
		out.Rows = append(out.Rows, compare.Cells(row, res.Columns))
	}
	return out
}

// pretend returns an engine that answers each case with what DuckDB says to the
// SQL that ask makes of it.
func pretend(t *testing.T, db *oracle.DuckDB, cases []*Case, ask func(*Case) string) Engine {
	t.Helper()
	queries := make([]oracle.Query, len(cases))
	for i, c := range cases {
		queries[i] = oracle.Query{JSON: c.Input(), SQL: ask(c)}
	}
	results, err := db.RunAll(t.Context(), queries)
	if err != nil {
		t.Fatal(err)
	}
	known := map[string]*compare.Output{}
	for i, c := range cases {
		known[c.Input()+c.SQL()] = tsv(results[i])
	}
	return func(in io.Reader, sql string) (*compare.Output, []quern.Warning) {
		input, err := io.ReadAll(in)
		if err != nil {
			t.Fatal(err)
		}
		return known[string(input)+sql], nil
	}
}

func classesOf(t *testing.T, db *oracle.DuckDB, engine Engine, cases []*Case) map[Class]int {
	t.Helper()
	verdicts, err := Check(t.Context(), db, engine, cases)
	if err != nil {
		t.Fatal(err)
	}
	count := map[Class]int{}
	for _, v := range verdicts {
		count[v.Class]++
	}
	return count
}

// madeWith returns up to n cases that fit and that quern has to run: without a
// mistake, and without a conversion that fails, at which DuckDB may stop.
func madeWith(n int, fits func(*Case) bool) []*Case {
	var cases []*Case
	for i := 0; len(cases) < n && i < 10000; i++ {
		if c := New(1, i); c.Error == "" && c.Failing() == "" && fits(c) {
			cases = append(cases, c)
		}
	}
	return cases
}

// A quern that is wrong in one way is found, and one that is right passes.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestCheck_FindsWhatIsWrong(t *testing.T) {
	db := oracle.Open(t)
	right := madeWith(300, func(*Case) bool { return true })
	engine := pretend(t, db, right, (*Case).DuckDB)
	if got := classesOf(t, db, engine, right); got[Same]+got[Listed] != len(right) || got[Listed] == 0 {
		t.Errorf("a quern that is right gives %v", got)
	}

	for _, wrong := range []struct {
		name, from, to string
		groups         bool
	}{
		{"NULLs come first", " desc", " desc nulls first", false},
		{"NULLs come last", " nulls first", " nulls last", false},
		{"the order of ORDER BY is ignored", " desc", " asc", false},
		{"like ignores case", " like ", " ilike ", false},
		{"the end of a range is left out", " <= ", " < ", false},
		{"NULL is distinct from nothing", " is distinct from ", " != ", false},
		{"not in is in", " not in (", " in (", false},
		{"or is and", " or ", " and ", false},
		{"a NULL is false", " is not true", " is false", false},
		{"the first element is the second", "[1]", "[2]", false},
		{"limit cuts one row more", " limit 2", " limit 1", false},
		{"a date is a time", "::date", "::timestamp", false},
		{"a DOUBLE is a whole number", " as double)", " as bigint)", false},
		{"a DECIMAL loses its scale", " as decimal(5, 2))", " as decimal(5))", false},
		{"coalesce does nothing", "coalesce(", "nullif(", false},
		{"max is min", " max(", " min(", true},
		{"count counts the same value again", "count(distinct ", "count(", true},
		{"distinct keeps every row", "select distinct ", "select ", true},
	} {
		// The wrong part of stage 1 changes the result of groups less often.
		cases := madeWith(60, func(c *Case) bool {
			sql := c.DuckDB()
			return len(c.Differences()) == 0 && c.query.folds() == wrong.groups && strings.Contains(sql, wrong.from) && !strings.Contains(sql, wrong.from+" nulls")
		})
		engine := pretend(t, db, cases, func(c *Case) string {
			return strings.ReplaceAll(c.DuckDB(), wrong.from, wrong.to)
		})
		if got := classesOf(t, db, engine, cases); got[ToFix] == 0 {
			t.Errorf("%s: %d cases do not show it: %v", wrong.name, len(cases), got)
		}
	}
}

// Each listed difference shows: quern would be wrong there if it did what DuckDB
// does with the same SQL.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestCheck_ListedDifferences(t *testing.T) {
	db := oracle.Open(t)
	for _, id := range []string{"D-009", "D-010", "D-013", "D-015", "D-021", "D-022", "D-023"} {
		cases := madeWith(25, func(c *Case) bool {
			ids := c.Differences()
			return len(ids) == 1 && ids[0] == id
		})
		if len(cases) == 0 {
			t.Errorf("no case shows %s alone", id)
			continue
		}
		if got := classesOf(t, db, pretend(t, db, cases, (*Case).SQL), cases); got[ToFix] == 0 {
			t.Errorf("%s: DuckDB does the same in %d cases", id, len(cases))
		}
	}
}

// The parts of a WHERE are the whole in DuckDB.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestPartition_DuckDB(t *testing.T) {
	db := oracle.Open(t)
	cases := madeWith(300, func(c *Case) bool { return c.query.where != nil && !c.query.folds() && len(c.Differences()) == 0 })
	var all []*Case
	for _, c := range cases {
		where := c.query.where
		for _, part := range []*node{nil, where, op(notLevel, where.typ, "not {0}", []int{notLevel}, where), op(testLevel, where.typ, "{0} is null", []int{testLevel}, where)} {
			all = append(all, c.with(func(q *query) {
				q.where, q.order, q.settle, q.orderAll, q.orderTail, q.limit, q.offset = part, nil, 0, false, "", "", ""
			}))
		}
	}
	engine := pretend(t, db, all, (*Case).SQL)
	for _, c := range cases {
		if problem, ran := Partition(engine, c); problem != "" || !ran {
			t.Errorf("%s: ran %v, %s", c.SQL(), ran, problem)
		}
	}
}

// infer gives the types that DuckDB gives.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestInfer_DuckDB(t *testing.T) {
	db := oracle.Open(t)
	var inputs []*input
	var queries []oracle.Query
	for i := range 1500 {
		in := New(2, i*perInput).input
		if in.shape == nested {
			continue
		}
		inputs = append(inputs, in)
		queries = append(queries, oracle.Query{JSON: in.json(), SQL: "select * from stdin limit 0"})
	}
	results, err := db.RunAll(t.Context(), queries)
	if err != nil {
		t.Fatal(err)
	}
	for i, in := range inputs {
		for j, col := range in.columns() {
			got := results[i].Columns[j]
			// DuckDB writes some names in quotes that do not need them. A list with
			// nothing but nulls is a "NULL"[], which D-009 is not about.
			typ := strings.ReplaceAll(strings.ReplaceAll(got.Type, `"`, ""), "NULL[]", "JSON[]")
			if want := typeName(col.typ); typ != want || got.Name != col.duck {
				t.Errorf("DuckDB has %s %s, and infer gives %s %s\n%s", got.Name, got.Type, col.duck, want, in.json())
			}
		}
	}
}

func typeName(t *typ) string {
	switch t.kind {
	case kList:
		if t.elem.kind == kNull {
			return "JSON[]"
		}
		return typeName(t.elem) + "[]"
	case kStruct:
		if len(t.fields) == 0 {
			return "JSON"
		}
		var fields []string
		for _, f := range t.fields {
			fields = append(fields, f.name+" "+typeName(f.typ))
		}
		return "STRUCT(" + strings.Join(fields, ", ") + ")"
	}
	return map[kind]string{
		kNull: "NULL", kBool: "BOOLEAN", kInt: "BIGINT", kHuge: "HUGEINT", kDouble: "DOUBLE", kText: "VARCHAR",
		kDate: "DATE", kTime: "TIME", kStamp: "TIMESTAMP", kStampTZ: "TIMESTAMP WITH TIME ZONE", kUUID: "UUID", kMixed: "JSON",
	}[t.kind]
}

// The SQL that stands for a column that mixes types has the results that D-013 in
// docs/duckdb-differences.md gives for quern.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestMixedTypes(t *testing.T) {
	db := oracle.Open(t)
	const ports = `[{"id":1,"port":"10"},{"id":2,"port":9},{"id":3,"port":"http"},{"id":4,"port":100},{"id":5,"port":10},{"id":6,"port":2.5}]`
	const numbers = `[{"id":1,"v":10.5},{"id":2,"v":"10"},{"id":3,"v":10},{"id":4,"v":9.5}]`
	column := func(name string) *node { return leaf(scalar(kMixed), name) }
	compared := func(sign string, left *node, right string) *node {
		return op(comparisonLevel, scalar(kBool), "{0} "+sign+" {1}", []int{memberLevel}, left, leaf(scalar(kText), right))
	}
	for _, c := range []struct {
		json  string
		where *node
		want  string
	}{
		{ports, compared("=", asText(column("port")), "'10'"), "[1 5]"},
		{ports, compared("=", asText(column("port")), "'http'"), "[3]"},
		{ports, compared("like", asText(column("port")), "'h%'"), "[3]"},
		{numbers, compared("=", asNumber(column("v")), "10"), "[2 3]"},
		{numbers, compared(">", asNumber(column("v")), "10"), "[1]"},
	} {
		sql := "select id from stdin where " + c.where.sql(anyLevel, true) + " order by id"
		if got := first(t, db, c.json, sql); got != c.want {
			t.Errorf("%s: %s, want %s", c.where.sql(anyLevel, false), got, c.want)
		}
	}
	if got := first(t, db, ports, "select id from stdin order by "+strings.Join(mixedKeys("port"), ", ")); got != "[6 2 5 4 1 3]" {
		t.Errorf("order by port: %s", got)
	}

	const needs = `[{"id":1,"needs":["x","y"]},{"id":2,"needs":"z"},{"id":3,"needs":[null]}]`
	g := &maker{in: &input{rows: []value{
		object(member{"needs", list(text("x"), text("y"))}), object(member{"needs", text("z")}),
	}}}
	var places []operand
	g.expand(operand{node: leaf(infer([]value{list(text("x")), text("z")}), "needs"), values: []value{list(text("x"))}}, 1, &places)
	for _, p := range places[1:] {
		sql := p.node.sql(anyLevel, true)
		want := map[string]string{"needs[1]": `["x" null null]`, "needs[-1]": `["y" null null]`}[p.node.sql(anyLevel, false)]
		if got := first(t, db, needs, "select "+sql+" as n from stdin"); got != want {
			t.Errorf("%s: %s, want %s", sql, got, want)
		}
	}
}

// first is the first column of a result.
func first(t *testing.T, db *oracle.DuckDB, json, sql string) string {
	t.Helper()
	res, err := db.Run(t.Context(), oracle.Query{JSON: json, SQL: sql})
	if err != nil {
		t.Fatal(err)
	}
	if res.Err != "" {
		t.Fatal(res.Err)
	}
	var out []string
	for _, row := range res.Rows {
		out = append(out, string(row[0]))
	}
	return fmt.Sprint(out)
}

// asQuery writes c as a query of a list. An input of one object on each line goes
// to a file in dir, which the list names, as do the inputs of every other case
// with an odd number.
func asQuery(t *testing.T, c *Case, dir string) Query {
	t.Helper()
	q := Query{Input: jsontext.Value(c.Input()), SQL: c.SQL(), Error: c.Error}
	if c.input.shape == lines || c.Index%2 == 1 {
		path := filepath.Join(dir, fmt.Sprintf("%d.json", c.Index/perInput))
		if err := os.WriteFile(path, []byte(c.Input()), 0o600); err != nil {
			t.Fatal(err)
		}
		q.Input = jsontext.Value(strconv.Quote(filepath.Base(path)))
	}
	if sql := c.DuckDB(); sql != c.SQL() {
		q.DuckDB = sql
	}
	switch ids := c.Differences(); {
	case c.Error != "" && c.stops != "":
		q.Expect = "differs: " + c.stops
	case c.Error == "" && len(ids) > 0:
		q.Expect = "differs: " + ids[0]
	}
	return q
}

// A case of New, written to a list and read again, has the verdict that Check
// gives it, if no conversion in it fails: a list does not say so.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestCheckQueries_AsCheckDoes(t *testing.T) {
	db := oracle.Open(t)
	dir := t.TempDir()
	var cases []*Case
	var list bytes.Buffer
	for i := 0; len(cases) < 400; i++ {
		c := New(1, i)
		if c.Failing() != "" {
			continue
		}
		cases = append(cases, c)
		line, err := json.Marshal(asQuery(t, c, dir))
		if err != nil {
			t.Fatal(err)
		}
		list.Write(append(line, '\n'))
	}
	path := filepath.Join(dir, "list.json")
	if err := os.WriteFile(path, list.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	queries, err := ReadQueries(path)
	if err != nil {
		t.Fatal(err)
	}
	want, err := Check(t.Context(), db, compare.QuernWarnings, cases)
	if err != nil {
		t.Fatal(err)
	}
	got, err := CheckQueries(t.Context(), db, compare.QuernWarnings, queries, "")
	if err != nil {
		t.Fatal(err)
	}
	classes := map[Class]int{}
	for i, c := range cases {
		classes[want[i].Class]++
		if got[i] != want[i] {
			t.Errorf("case %d of seed 1: %+v from the list, and %+v from Check", c.Index, got[i], want[i])
		}
	}
	if classes[Same] == 0 || classes[Listed] == 0 {
		t.Errorf("the cases are in too few classes: %v", classes)
	}
}

// A query of a list that names a case and changes its SQL has the verdict of the
// same query written out with its input and its SQL for DuckDB. The change here
// leaves out the WHERE, and the case has a part in another form somewhere.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestCheckQueries_AChangedCase(t *testing.T) {
	db := oracle.Open(t)
	dir := t.TempDir()
	var named, full []string
	for i := 0; len(named) < 200; i++ {
		c := New(1, i)
		if c.Error != "" || c.query.where == nil || c.DuckDB() == c.SQL() {
			continue
		}
		other := c.with(func(q *query) { q.where = nil })
		if _, err := carry(c.SQL(), c.DuckDB(), other.SQL()); err != nil {
			continue
		}
		written := asQuery(t, other, dir)
		for _, q := range []Query{{Case: fmt.Sprintf("1/%d", i), SQL: written.SQL, Expect: written.Expect}, written} {
			line, err := json.Marshal(q)
			if err != nil {
				t.Fatal(err)
			}
			if q.Case != "" {
				named = append(named, string(line))
			} else {
				full = append(full, string(line))
			}
		}
	}
	check := func(name string, lines []string) []Verdict {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
			t.Fatal(err)
		}
		queries, err := ReadQueries(path)
		if err != nil {
			t.Fatal(err)
		}
		verdicts, err := CheckQueries(t.Context(), db, compare.QuernWarnings, queries, "")
		if err != nil {
			t.Fatal(err)
		}
		return verdicts
	}
	got, want := check("named.json", named), check("full.json", full)
	classes := map[Class]int{}
	for i := range want {
		classes[want[i].Class]++
		if got[i] != want[i] {
			t.Errorf("%s: %+v, and %+v written out\n%s", named[i], got[i], want[i], full[i])
		}
	}
	if classes[Same]+classes[Listed] < len(want)/2 {
		t.Errorf("the queries are in these classes: %v", classes)
	}
}

// keyColumnInput is the input of keyColumnCases. id, name and a.name each put the
// rows in another order.
const keyColumnInput = `[{"id":3,"name":"b","a":{"name":"x"}},{"id":1,"name":"c","a":{"name":"y"}},{"id":2,"name":"a","a":{"name":"z"}}]`

// DuckDB sorts the rows by the columns that keyColumns finds, and its results have
// the columns that keyColumnCases give.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestKeyColumns_AsDuckDBSorts(t *testing.T) {
	db := oracle.Open(t)
	queries := make([]oracle.Query, len(keyColumnCases))
	for i, c := range keyColumnCases {
		queries[i] = oracle.Query{JSON: keyColumnInput, SQL: c.sql}
	}
	results, err := db.RunAll(t.Context(), queries)
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range keyColumnCases {
		res := results[i]
		if res.Err != "" {
			t.Errorf("%s: %s", c.sql, res.Err)
			continue
		}
		var names []string
		for _, col := range res.Columns {
			names = append(names, col.Name)
		}
		if !slices.Equal(names, c.names) {
			t.Errorf("%s: DuckDB has the columns %q, and the case %q", c.sql, names, c.names)
		}
		keys := sortedBy(c.sql).OrderBy
		for r := 1; r < len(res.Rows); r++ {
			if !keysInOrder(keys, c.at, res.Rows[r-1], res.Rows[r]) {
				t.Errorf("%s: DuckDB did not sort by the columns %v\n%s", c.sql, c.at, compare.TypedText(res))
				break
			}
		}
	}
}

// keysInOrder reports whether the row a of DuckDB may come before b, by the keys
// in the columns at. The values of a column have one type, and sort as their
// JSON in keyColumnInput.
func keysInOrder(keys []ast.OrderItem, at []int, a, b []jsontext.Value) bool {
	for k, i := range at {
		c := bytes.Compare(a[i], b[i])
		if keys[k].Desc {
			c = -c
		}
		if c != 0 {
			return c < 0
		}
	}
	return true
}

// With Rules, Run prints each case at which one of the two alone stops to convert
// where a listed difference lets it, with the rule of listedStop that found it,
// and each that DuckDB refuses as one lets it, with the rule of listedRefusal,
// and counts these cases by the rule, as many as by the difference. Without it,
// the report is as it was.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestRun_Rules(t *testing.T) {
	db := oracle.Open(t)
	plan := Plan{Seed: 1, Count: 2000}
	without, err := Run(t.Context(), db, compare.QuernWarnings, plan)
	if err != nil {
		t.Fatal(err)
	}
	plan.Rules = true
	with, err := Run(t.Context(), db, compare.QuernWarnings, plan)
	if err != nil {
		t.Fatal(err)
	}
	var plain strings.Builder
	without.Write(&plain)
	if len(without.Rules)+len(without.Ruled) > 0 || regexp.MustCompile(`(?m)^ +\d+ x listed as D-\d{3} by `).MatchString(plain.String()) {
		t.Errorf("without Rules, the report has rules:\n%s", plain.String())
	}
	if with.Classes != without.Classes || !maps.Equal(with.Stops, without.Stops) {
		t.Errorf("Rules changes the counts: %v %v, and %v %v without it", with.Classes, with.Stops, without.Classes, without.Stops)
	}

	byDiff := map[string]int{}
	for rule, n := range with.Rules {
		diff, _, _ := strings.Cut(rule, " by ")
		byDiff[diff] += n
	}
	for key, n := range with.Stops {
		if strings.HasPrefix(key, "listed as ") && byDiff[key] != n {
			t.Errorf("%d x %s, and %d by the rules %v", n, key, byDiff[key], with.Rules)
		}
	}

	header := regexp.MustCompile(`^case (\d+) of seed 1: listed as (D-\d{3}) by (\w+), (?:(DuckDB|quern) alone stops: |DuckDB refuses the query(?:, and quern stops: .+)?\n)`)
	who := map[string]int{}
	for _, text := range with.Ruled {
		m := header.FindStringSubmatch(text)
		if m == nil {
			t.Errorf("a case without the rule:\n%s", text)
			continue
		}
		who[m[4]]++
		i, _ := strconv.Atoi(m[1])
		c := New(1, i)
		if m[4] == "" {
			if r := c.listedRefusal(); r == nil || r.diff != m[2] || r.rule != m[3] {
				t.Errorf("case %d is listed as %s by %s, and listedRefusal says %+v", i, m[2], m[3], r)
			}
		} else if diff, rule := c.listedStop(m[4] == "quern"); diff != m[2] || rule != m[3] {
			t.Errorf("case %d is listed as %s by %s, and listedStop says %s by %s", i, m[2], m[3], diff, rule)
		}
		if !strings.Contains(text, "\n  sql    "+c.SQL()+"\n") || !strings.HasSuffix(text, "\n  input  "+c.Input()+"\n") {
			t.Errorf("case %d is printed without its SQL or its input:\n%s", i, text)
		}
	}
	if who["DuckDB"] == 0 || who["quern"] == 0 {
		t.Errorf("of %d cases, %d stop DuckDB alone and %d quern alone; the test needs both", plan.Count, who["DuckDB"], who["quern"])
	}
	total := 0
	for _, n := range with.Rules {
		total += n
	}
	if total != len(with.Ruled) || total == 0 {
		t.Errorf("%d cases are counted by the rules, and %d printed", total, len(with.Ruled))
	}
}
