//go:build parity

package fn

import (
	"encoding/json/v2"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/load"
	"github.com/akira-toriyama/quern/internal/parse"
	"github.com/akira-toriyama/quern/internal/value"
	"github.com/akira-toriyama/quern/test/oracle"
)

// TestColumnOfNulls_DuckDB puts a column that is null in every row in the place
// of each argument of every call that the plain tests answer, and compares the
// type of the call with DuckDB's (D-010 in docs/duckdb-differences.md). Every
// such call is NULL, so only its type can differ, and that shows beside a quoted
// string: coalesce(last_day(closed), '2026-01-05') > '2026-01-1' compares dates
// if the call is a DATE, and texts if it is a NULL of no type.
//
// Where DuckDB chooses a form, quern gives the same type or stops. Where DuckDB
// cannot choose one, there is nothing to compare. otherTypeOfNull lists the
// calls that have another type on purpose.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestColumnOfNulls_DuckDB(t *testing.T) {
	db := oracle.Open(t)
	in, err := load.Read(strings.NewReader(loadedRows), load.Options{})
	if err != nil {
		t.Fatal(err)
	}
	loaded := map[string]callColumn{}
	for i, c := range in.Table.Columns {
		loaded[c.Name] = callColumn{c.Type, in.Table.Rows[0][i]}
	}
	type variant struct {
		sql     string
		columns map[string]callColumn
	}
	var variants []variant
	var queries []oracle.Query
	seen := map[string]bool{}
	add := func(cases []callCase, rows string, columns map[string]callColumn) {
		const prefix = "select "
		for _, c := range cases {
			if c.fails != "" {
				continue
			}
			q, err := parse.Parse(prefix + c.sql + " from stdin")
			if err != nil {
				t.Fatalf("%s: %v", c.sql, err)
			}
			call, ok := q.Select[0].Expr.(*ast.Call)
			if !ok {
				continue
			}
			for _, arg := range call.Args {
				from, to := arg.Pos().Offset-len(prefix), arg.Pos().End()-len(prefix)
				sql := c.sql[:from] + "none" + c.sql[to:]
				if sql == c.sql || seen[rows+sql] {
					continue
				}
				seen[rows+sql] = true
				variants = append(variants, variant{sql, columns})
				queries = append(queries, oracle.Query{JSON: rows, SQL: "select typeof(" + sql + ") as t from stdin limit 1"})
			}
		}
	}
	add(slices.Concat(stringCases, regexpCases, dateTimeCases, nullCases), callRow, callColumns)
	add(slices.Concat(listCases, jsonCases), loadedRows, loaded)

	results, err := db.RunAll(t.Context(), queries)
	if err != nil {
		t.Fatal(err)
	}
	var chosen, other int
	for i, res := range results {
		v := variants[i]
		if res.Err != "" {
			continue // DuckDB cannot choose a form, or needs a constant there
		}
		chosen++
		var want string
		if err := json.Unmarshal(res.Rows[0][0], &want); err != nil {
			t.Fatalf("%s: %v", v.sql, err)
		}
		f, args, _ := parsedCall(t, v.sql, v.columns)
		impl, err := f.Bind(args)
		if err != nil {
			continue // a stop of quern, which shows
		}
		got := impl.Result
		switch {
		case got.String() == want && (got.Kind != value.KindNull || got.NullInDuckDB):
		case otherTypeOfNull(f.Name, got, want):
			other++
		case got.Kind == value.KindNull:
			t.Errorf("%s is a NULL of no type, with the mark of a \"NULL\" in DuckDB %t (value.Type.NullInDuckDB), and has the type %s in DuckDB", v.sql, got.NullInDuckDB, want)
		default:
			t.Errorf("%s has the type %s, and %s in DuckDB", v.sql, got, want)
		}
	}
	if chosen < 300 || other == 0 {
		t.Fatalf("DuckDB answers %d of %d calls, and %d have another type on purpose: the comparison did not work", chosen, len(variants), other)
	}
	t.Logf("parity: ran %d calls", len(variants))
}

// otherTypeOfNull reports whether the call of the function name, which has the
// type got for a column of nulls, differs on purpose from DuckDB, where it has
// the type want.
//
//   - list_extract of such a column is a NULL of no type, as closed[1] is: the
//     type of an element that no row has. DuckDB takes the column for a text.
//   - A JSON function with a path that names several places gives a list, as it
//     does for a value. DuckDB makes the call a NULL before it reads the path, and
//     that has the type of one place.
func otherTypeOfNull(name string, got value.Type, want string) bool {
	switch name {
	case "list_extract":
		return got.Kind == value.KindNull && !got.NullInDuckDB && want == "VARCHAR"
	case "json_extract_string", "json_type", "json_keys":
		return got.Kind == value.KindList && got.Elem.String() == want
	}
	return false
}
