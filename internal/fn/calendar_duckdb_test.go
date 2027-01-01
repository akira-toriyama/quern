//go:build parity

package fn

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/test/oracle"
)

// TestStartCases_DuckDB checks what startCases and diffCases say of DuckDB: the
// answer that it gives where quern gives another one (D-054 in
// docs/duckdb-differences.md), and that it gives quern's answer elsewhere.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestStartCases_DuckDB(t *testing.T) {
	db := oracle.Open(t)
	type asked struct{ call, want string }
	byZone := map[string][]asked{}
	var zones []string
	ask := func(zone, call, want string) {
		if byZone[zone] == nil {
			zones = append(zones, zone)
		}
		byZone[zone] = append(byZone[zone], asked{call, want})
	}
	for _, c := range startCases {
		start := c.want
		if c.duckdb != "" {
			start = c.duckdb
		}
		result := "timestamp"
		if c.typ == "timestamptz" {
			result = "timestamptz"
		}
		// The equality and not the text: DuckDB writes a start in the zone.
		ask(c.zone, fmt.Sprintf("date_trunc(%s, %s::%s) = %s::%s", sqlText(c.unit), sqlText(c.of), c.typ, sqlText(start), result), "true")
	}
	for _, c := range diffCases {
		n := strconv.FormatInt(c.want, 10)
		if c.duckdb != "" {
			n = c.duckdb
		}
		ask(c.zone, fmt.Sprintf("date_diff(%s, %s::%s, %s::%s)", sqlText(c.unit), sqlText(c.from), c.typ, sqlText(c.to), c.typ), n)
	}
	ran := 0
	for _, zone := range zones {
		cols := make([]string, len(byZone[zone]))
		for i, a := range byZone[zone] {
			cols[i] = fmt.Sprintf("(%s)::varchar as c%d", a.call, i)
		}
		res, err := db.Run(t.Context(), oracle.Query{JSON: callRow, SQL: "select " + strings.Join(cols, ", ") + " from stdin", Zone: zone})
		if err != nil {
			t.Fatal(err)
		}
		if res.Err != "" {
			t.Fatalf("%s: DuckDB refuses the query: %s", zone, res.Err)
		}
		for i, cell := range res.Rows[0] {
			ran++
			if got := strings.Trim(string(cell), `"`); got != byZone[zone][i].want {
				t.Errorf("%s: DuckDB gives %s for %s, want %s", zone, got, byZone[zone][i].call, byZone[zone][i].want)
			}
		}
	}
	t.Logf("parity: ran %d calls", ran)
}
