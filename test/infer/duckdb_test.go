//go:build parity

package infer

import (
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/test/oracle"
)

// objectFields is the listed difference that the settings of the oracle take
// away.
const objectFields = "D-012"

// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestDuckDB(t *testing.T) {
	db := oracle.Open(t)
	forEachCase(t, func(t *testing.T, c *inferCase) {
		// DuckDB prints an infinity in a form that is not JSON, so ask for no rows.
		q := oracle.Query{SQL: "select * from stdin limit 0", Input: c.path(), DefaultReader: c.Differs == objectFields}
		if q.Input == "" {
			q.JSON = string(c.Input)
		}
		res, err := db.Run(t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		if class, _, _ := strings.Cut(res.Err, ":"); class != c.DuckDBError {
			t.Fatalf("DuckDB answers with the error %q, and the case says %q\n%s", res.Err, c.DuckDBError, db.Command(q))
		}
		if res.Err != "" {
			return
		}
		var got []string
		for _, col := range res.Columns {
			got = append(got, col.Name+" "+col.Type)
		}
		want := c.Types
		if c.Differs != "" {
			want = c.DuckDB
			if slices.Equal(got, c.Types) {
				t.Fatalf("DuckDB gives the types of quern, so this case does not show %s", c.Differs)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s\n%s", unlike("DuckDB", got, want), db.Command(q))
		}
	})
}
