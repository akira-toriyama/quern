package fn

import (
	"testing"

	"github.com/akira-toriyama/quern/internal/value"
)

// The median of a column that is null in every row is a DOUBLE, and that of an
// element of one, such as closed[1], is a VARCHAR, as in DuckDB 2.0.1 (D-010 in
// docs/duckdb-differences.md): coalesce(median(closed), '01') is 1.0 and
// coalesce(median(closed[1]), '01') is "01". testdata/parity/aggregate.json has
// both.
func TestMedian_OfAnElementOfANullColumnIsAText(t *testing.T) {
	element := value.NullType
	element.VarcharInDuckDB = true
	for _, c := range []struct {
		name string
		arg  value.Type
		want value.Type
	}{
		{"a column", value.NullType, value.DoubleType},
		{"an element", element, value.VarcharType},
	} {
		impl, err := bindMedian([]value.Type{c.arg})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !impl.Result.Equal(c.want) || !impl.Params[0].Equal(c.want) {
			t.Errorf("median of %s takes %s and gives %s, want %s", c.name, impl.Params[0], impl.Result, c.want)
		}
		acc := impl.Aggregate()
		if err := acc.Step([]value.Value{value.Null}); err != nil {
			t.Fatal(err)
		}
		if got, err := acc.Result(); err != nil || !got.IsNull() {
			t.Errorf("median of %s of NULL = %v, %v; want NULL", c.name, got, err)
		}
	}
}
