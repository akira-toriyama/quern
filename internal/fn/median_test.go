package fn

import (
	"testing"

	"github.com/akira-toriyama/quern/internal/value"
)

// The median of a NULL is a DOUBLE only where DuckDB 2.0.1 has the NULL as a
// "NULL" too (value.Type.NullInDuckDB), as a column that is null in every row:
// coalesce(median(closed), '01') is 1.0 in both. Any other NULL is a VARCHAR or a
// JSON in DuckDB, or nothing that it reads: an element of such a column, as
// closed[1], and a place that no row has a value for, as tags[1] and meta.x
// (D-009 and D-010 in docs/duckdb-differences.md). Its median is one of the
// values there, as its min, max and any_value are, and in quern the four give
// the NULL of the argument, which fits every function:
// coalesce(median(tags[1]), '10') > '9' is false, as in DuckDB, and
// coalesce(median(closed[1]), 1.5) is 1.5, where DuckDB stops.
// testdata/parity/aggregate.json and differences.json have both.
func TestMedian_OfANullIsADoubleOnlyWhereDuckDBHasANull(t *testing.T) {
	impl, err := bindMedian([]value.Type{{NullInDuckDB: true}})
	if err != nil {
		t.Fatal(err)
	}
	if !impl.Result.Equal(value.DoubleType) || !impl.Params[0].Equal(value.DoubleType) {
		t.Errorf("median of a NULL that is one in DuckDB too takes %s and gives %s, want DOUBLE", impl.Params[0], impl.Result)
	}
	table := Builtins()
	for _, name := range []string{"median", "min", "max", "any_value"} {
		f, ok := table.Lookup(name)
		if !ok {
			t.Fatalf("no function %s", name)
		}
		impl, err := f.Bind([]Operand{{Type: value.NullType}})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for what, got := range map[string]value.Type{"takes": impl.Params[0], "gives": impl.Result} {
			if !got.Equal(value.NullType) || got.NullInDuckDB {
				t.Errorf("%s of a NULL that is none in DuckDB %s %s with the mark %t, want NULL without the mark", name, what, got, got.NullInDuckDB)
			}
		}
		acc := impl.Aggregate()
		if err := acc.Step([]value.Value{value.Null}); err != nil {
			t.Fatal(err)
		}
		if got, err := acc.Result(); err != nil || !got.IsNull() {
			t.Errorf("%s of a NULL = %v, %v; want NULL", name, got, err)
		}
	}
}
