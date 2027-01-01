package fn

import (
	"testing"

	"github.com/akira-toriyama/quern/internal/value"
)

// The median of a column that is null in every row is a DOUBLE, as in DuckDB
// 2.0.1: coalesce(median(closed), '01') is 1.0. That of an element of one, such
// as closed[1], is a VARCHAR in DuckDB, as its min, max and any_value are. In
// quern the four give the NULL of the element, which fits every function (D-010
// in docs/duckdb-differences.md): coalesce(median(closed[1]), '01') is "01", as
// in DuckDB, and coalesce(median(closed[1]), 1.5) is 1.5, where DuckDB stops.
// testdata/parity/aggregate.json and differences.json have both.
func TestMedian_OfAnElementOfANullColumnIsTheNullOfMin(t *testing.T) {
	element := value.NullType
	element.VarcharInDuckDB = true
	impl, err := bindMedian([]value.Type{value.NullType})
	if err != nil {
		t.Fatal(err)
	}
	if !impl.Result.Equal(value.DoubleType) || !impl.Params[0].Equal(value.DoubleType) {
		t.Errorf("median of a column takes %s and gives %s, want DOUBLE", impl.Params[0], impl.Result)
	}
	table := Builtins()
	for _, name := range []string{"median", "min", "max", "any_value"} {
		f, ok := table.Lookup(name)
		if !ok {
			t.Fatalf("no function %s", name)
		}
		impl, err := f.Bind([]Operand{{Type: element}})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for what, got := range map[string]value.Type{"takes": impl.Params[0], "gives": impl.Result} {
			if !got.Equal(value.NullType) || !got.VarcharInDuckDB {
				t.Errorf("%s of an element %s %s with the mark %t, want NULL with the mark", name, what, got, got.VarcharInDuckDB)
			}
		}
		acc := impl.Aggregate()
		if err := acc.Step([]value.Value{value.Null}); err != nil {
			t.Fatal(err)
		}
		if got, err := acc.Result(); err != nil || !got.IsNull() {
			t.Errorf("%s of an element of NULL = %v, %v; want NULL", name, got, err)
		}
	}
}
