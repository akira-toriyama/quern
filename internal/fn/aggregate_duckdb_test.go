//go:build parity

package fn

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
	"github.com/akira-toriyama/quern/test/oracle"
)

// The tests of this file hold the aggregates against the pinned DuckDB. A query
// cannot call them yet, so testdata/parity has no case for them.
// scripts/parity.sh runs this package with the others under internal/:
//
//	go test -tags parity ./internal/fn/

// aggSQL returns the query that gives the type and the text of one call.
func aggSQL(c aggCall, col aggColumn) string {
	cells := func(col aggColumn) []string {
		switch {
		case len(col.vals) > 0:
			return col.sqls
		case col.typ.Kind == value.KindNull:
			return []string{"NULL"}
		}
		return []string{"NULL::" + col.typ.String()}
	}
	rows, columns, where := slices.Clone(cells(col)), "x", ""
	if c.by != nil {
		columns = "x, y"
		for i, cell := range cells(*c.by) {
			rows[i] += ", " + cell
		}
	}
	if len(col.vals) == 0 {
		where = " where false"
	}
	return fmt.Sprintf("select typeof(a) as t, coalesce(a::varchar, 'NULL') as v from (select %s as a from (values (%s)) as r(%s)%s)",
		c, strings.Join(rows, "), ("), columns, where)
}

// aggAnswers returns the type and the text that DuckDB gives for each query. One
// process runs them all, and reads them from its standard input: the 999 queries
// of TestAggregates_EveryType are 163 KB together, and one argument of a command
// is at most 128 KiB on Linux.
func aggAnswers(t *testing.T, db *oracle.DuckDB, queries []string) [][2]string {
	t.Helper()
	asked := make([]oracle.Query, len(queries))
	for i, sql := range queries {
		asked[i] = oracle.Query{JSON: `[{"a":1}]`, SQL: sql}
	}
	results, err := db.RunAll(t.Context(), asked)
	if err != nil {
		t.Fatal(err)
	}
	answers := make([][2]string, len(queries))
	for i, res := range results {
		if res.Err != "" || len(res.Rows) != 1 {
			t.Fatalf("DuckDB refused a query that quern runs, or did not give one row for it (%d):\n%s\n%s", len(res.Rows), queries[i], res.Err)
		}
		for j := range answers[i] {
			if err := json.Unmarshal(res.Rows[0][j], &answers[i][j]); err != nil {
				t.Fatalf("%s: %v", res.Rows[0][j], err)
			}
		}
	}
	return answers
}

// TestAggregates_ResultsAreThoseOfDuckDB runs the table of
// TestAggregates_Results on DuckDB.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestAggregates_ResultsAreThoseOfDuckDB(t *testing.T) {
	cases := aggCases(t)
	var queries []string
	for _, c := range cases {
		queries = append(queries, aggSQL(c.call, c.col))
	}
	for i, got := range aggAnswers(t, oracle.Open(t), queries) {
		if want := [2]string{cases[i].wantType, cases[i].want}; got != want {
			t.Errorf("DuckDB does not agree with this row\n sql: %s\n got: %s\nwant: %s", queries[i], got, want)
		}
	}
}

// TestAggregates_DuckDBRefusesToo runs the table of TestAggregates_Refusals on
// DuckDB.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestAggregates_DuckDBRefusesToo(t *testing.T) {
	refused := map[string]diag.Kind{}
	for _, c := range aggRefusals(t) {
		refused[aggSQL(c.call, c.col)] = c.kind
	}
	aggRefused(t, oracle.Open(t), refused)
}

// aggRefused checks that DuckDB refuses the queries too, which have the kind of
// the error of quern, and that it runs those that quern only does not support.
func aggRefused(t *testing.T, db *oracle.DuckDB, refused map[string]diag.Kind) {
	t.Helper()
	var queries []oracle.Query
	for sql := range refused {
		queries = append(queries, oracle.Query{JSON: `[{"a":1}]`, SQL: sql})
	}
	results, err := db.RunAll(t.Context(), queries)
	if err != nil {
		t.Fatal(err)
	}
	for i, res := range results {
		kind := refused[queries[i].SQL]
		if runs := res.Err == ""; runs != (kind == diag.UnsupportedSyntax) {
			t.Errorf("quern says %s, and DuckDB runs it: %v\n sql: %s\n%s", kind, runs, queries[i].SQL, res.Err)
		}
	}
}

// TestAggregates_EveryType calls every aggregate over every type: over values
// with a NULL among them, over NULLs only, and over no rows. An aggregate with
// two columns gets each type in either place, beside whole numbers.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestAggregates_EveryType(t *testing.T) {
	const uuid = "550e8400-e29b-41d4-a716-446655440000"
	structs := aggColumn{typ: value.StructOf(value.Field{Name: "a", Type: value.BigIntType})}
	for _, v := range []value.Value{value.BigInt(1), value.Null, value.BigInt(-3)} {
		s := value.Struct([]value.Value{v})
		structs.vals = append(structs.vals, s, value.Null)
		structs.sqls = append(structs.sqls, aggText(s, structs.typ)+"::STRUCT(a BIGINT)", "NULL::STRUCT(a BIGINT)")
	}
	columns := []aggColumn{
		aggOf(t, `"NULL"`, "NULL"),
		aggOf(t, "BOOLEAN", "true", "NULL", "false"),
		aggOf(t, "INTEGER", "2", "NULL", "-7"),
		aggOf(t, "BIGINT", "2", "NULL", "-7"),
		aggOf(t, "HUGEINT", "2", "NULL", "-7"),
		aggOf(t, "UHUGEINT", "2", "NULL", "7"),
		aggOf(t, "BIGNUM", "2", "NULL", "-7"),
		aggOf(t, "DOUBLE", "1.5", "NULL", "-0.1", "0.7"),
		aggOf(t, "DECIMAL(4,2)", "1.50", "NULL", "-0.10", "0.70"),
		aggOf(t, "VARCHAR", "b", "NULL", "", "a b"),
		aggOf(t, "DATE", "2026-12-16", "NULL", "1960-02-29"),
		aggOf(t, "TIME", "01:02:03", "NULL", "23:59:59.999999"),
		aggOf(t, "TIMESTAMP", "2026-12-16 01:02:03", "NULL", "1960-02-29 00:00:00.000001"),
		aggOf(t, "TIMESTAMPTZ", "2026-12-16 01:02:03+09", "NULL", "1960-02-29 00:00:00.000001+00"),
		aggOf(t, "UUID", uuid, "NULL", "00000000-e29b-41d4-a716-446655440000"),
		aggOf(t, "JSON", `"a"`, "NULL", "1", "[1]"),
		aggLists([]value.Value{value.BigInt(2)}, nil, []value.Value{}, []value.Value{value.Null}),
		structs,
	}
	calls := []aggCall{{name: "count", star: true}}
	var twoColumns []string
	for _, f := range aggregates {
		if strings.HasPrefix(f.Name, "arg_") {
			twoColumns = append(twoColumns, f.Name)
			continue
		}
		calls = append(calls, aggCall{name: f.Name})
	}
	calls = append(calls, aggCall{name: "string_agg", separator: aggQuoted("")}, aggCall{name: "string_agg", separator: &aggSeparator{sql: "NULL"}})

	db := oracle.Open(t)
	var queries []string
	var ours [][2]string
	refused := map[string]diag.Kind{}
	for _, all := range columns {
		nulls := aggColumn{typ: all.typ, vals: []value.Value{value.Null, value.Null}, sqls: []string{"NULL::" + all.typ.String(), "NULL"}}
		if all.typ.Kind == value.KindNull {
			nulls.sqls[0] = "NULL"
		}
		for _, col := range []aggColumn{all, nulls, {typ: all.typ}} {
			type run struct {
				aggCall
				col aggColumn
			}
			var runs []run
			for _, c := range calls {
				runs = append(runs, run{c, col})
			}
			numbers := aggOf(t, "BIGINT", slices.Repeat([]string{"5", "6", "4", "NULL"}, 2)[:len(col.vals)]...)
			for _, name := range twoColumns {
				runs = append(runs, run{aggCall{name: name, by: &numbers}, col}, run{aggCall{name: name, by: &col}, numbers})
			}
			for _, r := range runs {
				c, col := r.aggCall, r.col
				if all.typ.Kind == value.KindJSON && (slices.Contains([]string{"min", "max", "string_agg", "median"}, c.name) || c.by != nil && c.by.typ.Kind == value.KindJSON) {
					continue // D-013: TestAggregates_ColumnThatMixesTypes
				}
				typ, v, err := aggRun(t, c, col)
				if err != nil {
					de, ok := errors.AsType[*diag.Error](err)
					if !ok {
						t.Fatalf("%s of %s: %v", c, col.typ, err)
					}
					// The type alone decides, so one query for each is enough.
					refused[aggSQL(c, aggColumn{typ: col.typ})] = de.Kind
					continue
				}
				queries = append(queries, aggSQL(c, col))
				ours = append(ours, [2]string{typ.String(), aggText(v, typ)})
			}
		}
	}
	for i, want := range aggAnswers(t, db, queries) {
		if ours[i] != want {
			t.Errorf("%s\n quern: %s\nDuckDB: %s", queries[i], ours[i], want)
		}
	}
	aggRefused(t, db, refused)
	t.Logf("%d calls gave a result, and %d pairs of a call and a type were refused", len(queries), len(refused))
}
