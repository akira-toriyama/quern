//go:build parity

package parity

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/test/oracle"
)

// functionNames is the query behind internal/bind/duckdb_functions.txt, as the
// comment at the file's embed directive has it.
const functionNames = `select distinct function_name from duckdb_functions() order by function_name collate "C"`

// The binder tells a function that quern lacks (unsupported-syntax) from a name
// that is no function (function-not-found) by a list of DuckDB's names. This
// holds the list to the pinned DuckDB, so a new version of DuckDB cannot leave
// it behind.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestFunctionNames(t *testing.T) {
	db := oracle.Open(t)
	const file = "internal/bind/duckdb_functions.txt"
	text, err := os.ReadFile(filepath.Join(db.Root, filepath.FromSlash(file)))
	if err != nil {
		t.Fatal(err)
	}
	listed := strings.Split(strings.TrimSuffix(string(text), "\n"), "\n")

	res, err := db.Run(t.Context(), oracle.Query{JSON: "[{}]", SQL: functionNames})
	if err != nil {
		t.Fatal(err)
	}
	if res.Err != "" {
		t.Fatalf("DuckDB refuses the query: %s", res.Err)
	}
	names := make([]string, len(res.Rows))
	for i, row := range res.Rows {
		if err := json.Unmarshal(row[0], &names[i]); err != nil {
			t.Fatalf("%s: %v", row[0], err)
		}
	}
	if len(names) == 0 {
		t.Fatal("DuckDB lists no function")
	}
	if slices.Equal(listed, names) {
		return
	}
	// The file is in the order of the query, so a difference is one of names.
	missing, extra := difference(names, listed), difference(listed, names)
	t.Errorf("%s is not the list of DuckDB: it lacks %q and has %q that DuckDB does not; write it again with the command in internal/bind/call.go",
		file, missing, extra)
}

// difference returns the names of a that b does not have.
func difference(a, b []string) []string {
	var out []string
	for _, name := range a {
		if !slices.Contains(b, name) {
			out = append(out, name)
		}
	}
	return out
}
