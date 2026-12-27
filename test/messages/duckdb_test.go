//go:build parity

package messages

import (
	"bytes"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/test/compare"
	"github.com/akira-toriyama/quern/test/oracle"
)

// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestSuggestions_haveTheAnswerOfDuckDB(t *testing.T) {
	db := oracle.Open(t)
	files, err := load()
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		for _, c := range file.Cases {
			if c.Error.Kind != "unsupported-syntax" || c.Error.Hint == "" && c.Pipe == nil || c.NotInDuckDB != "" {
				continue
			}
			t.Run(c.Name, func(t *testing.T) {
				query := oracle.Query{JSON: string(file.Inputs[c.Input]), SQL: c.SQL}
				duck, err := db.Run(t.Context(), query)
				if err != nil {
					t.Fatal(err)
				}
				if duck.Err != "" {
					t.Fatalf("DuckDB does not run %s: %s", c.SQL, duck.Err)
				}
				input := []byte(file.Inputs[c.Input])
				var sql string
				if c.Pipe != nil {
					input, sql = piped(t, input, c), c.Pipe[len(c.Pipe)-1]
				} else if sql, err = suggested(c.Error.Hint); err != nil {
					t.Fatal(err)
				}
				got := compare.Quern(bytes.NewReader(input), sql)
				if problem := compare.Results(duck, got, strings.Contains(c.SQL, "order by")); problem != "" {
					t.Errorf("%s\n%s\n%s\n%s", c.SQL, sql, problem, db.Command(query))
				}
			})
		}
	}
}

// The query that an error that a value does not convert stops DuckDB too, and
// the query of its hint has the answer that DuckDB gives to it.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestConversionHints_haveTheAnswerOfDuckDB(t *testing.T) {
	db := oracle.Open(t)
	files, err := load()
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		for _, c := range file.Cases {
			if c.Error.Kind != "conversion" || c.Error.Hint == "" {
				continue
			}
			t.Run(c.Name, func(t *testing.T) {
				input := string(file.Inputs[c.Input])
				query := oracle.Query{JSON: input, SQL: c.SQL}
				duck, err := db.Run(t.Context(), query)
				if err != nil {
					t.Fatal(err)
				}
				if duck.Err == "" {
					t.Errorf("DuckDB runs %s\n%s", c.SQL, db.Command(query))
				}
				sql, err := suggested(c.Error.Hint)
				if err != nil {
					t.Fatal(err)
				}
				query.SQL = sql
				if duck, err = db.Run(t.Context(), query); err != nil {
					t.Fatal(err)
				}
				if duck.Err != "" {
					t.Fatalf("DuckDB does not run the hint %s: %s", sql, duck.Err)
				}
				got := compare.Quern(strings.NewReader(input), sql)
				if problem := compare.Results(duck, got, strings.Contains(sql, "order by")); problem != "" {
					t.Errorf("%s\n%s\n%s", sql, problem, db.Command(query))
				}
			})
		}
	}
}
