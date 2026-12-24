// Package infer checks the types that quern gives to the columns of an input
// against those of DuckDB 2.0.1.
//
// A case is an object in the array of testdata/infer/<topic>.json:
//
//	{
//	  "name": "dates-with-the-day-first",
//	  "input": [{"d": "22-12-2026"}, {"d": "05-01-2027"}],
//	  "types": ["d VARCHAR"],
//	  "differs": "D-014",
//	  "duckdb": ["d DATE"]
//	}
//
// name is unique in its file. input is a path under testdata/ if it is a string,
// and the JSON itself if it is anything else. types has the name and the type of
// each column in quern, as DESCRIBE of DuckDB spells them.
//
// The types of DuckDB have to be the same, unless differs names the entry of
// docs/duckdb-differences.md that says why not. Then duckdb has them, or
// duckdb_error has the class of the error with which DuckDB refuses the input.
//
// TestQuern also checks the mark of a HUGEINT that DuckDB has as a DOUBLE
// (value.Type.DoubleInDuckDB) against these types: the mark is on a HUGEINT
// exactly where the case says that DuckDB has a DOUBLE.
//
// TestQuern needs no DuckDB. TestDuckDB carries the build tag parity, and
// scripts/parity.sh runs it. DuckDB has the settings of the oracle there, which
// read objects as quern does. Only the cases of D-012, which is that difference,
// run with those of DuckDB itself.
package infer

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/load"
	"github.com/akira-toriyama/quern/internal/value"
)

// root is the root of the repository.
var root = filepath.Join("..", "..")

// inferCase is one case. The doc comment of the package describes the keys.
type inferCase struct {
	Name        string         `json:"name"`
	Input       jsontext.Value `json:"input"`
	Types       []string       `json:"types"`
	Differs     string         `json:"differs"`
	DuckDB      []string       `json:"duckdb"`
	DuckDBError string         `json:"duckdb_error"`
}

// forEachCase runs check on every case, and fails on a case that is not written
// as the doc comment of the package says.
func forEachCase(t *testing.T, check func(t *testing.T, c *inferCase)) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(root, "testdata", "infer", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no cases in testdata/infer: %v", err)
	}
	differences, err := os.ReadFile(filepath.Join(root, "docs", "duckdb-differences.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		text, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var cases []*inferCase
		if err := json.Unmarshal(text, &cases, json.RejectUnknownMembers(true)); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		t.Run(strings.TrimSuffix(filepath.Base(file), ".json"), func(t *testing.T) {
			names := map[string]bool{}
			for _, c := range cases {
				t.Run(c.Name, func(t *testing.T) {
					switch {
					case c.Name == "" || names[c.Name]:
						t.Fatal("name is missing, or another case in this file has it")
					case c.Input == nil || c.Types == nil:
						t.Fatal("input and types are required")
					case c.Differs != "" && !bytes.Contains(differences, []byte("\n## "+c.Differs+" ")):
						t.Fatalf("%s is not in docs/duckdb-differences.md", c.Differs)
					case (c.Differs != "") != ((c.DuckDB != nil) != (c.DuckDBError != "")):
						t.Fatal(`a case with "differs" needs one of "duckdb" and "duckdb_error", and no other case has them`)
					}
					names[c.Name] = true
					check(t, c)
				})
			}
		})
	}
}

// path returns the input as a path under the root of the repository, or "" if
// the case has the JSON itself.
func (c *inferCase) path() string {
	if c.Input.Kind() != jsontext.KindString {
		return ""
	}
	var path string
	// The value is a valid JSON string, because the decoder read it.
	_ = json.Unmarshal(c.Input, &path)
	return filepath.Join("testdata", path)
}

func TestQuern(t *testing.T) {
	forEachCase(t, func(t *testing.T, c *inferCase) {
		input := []byte(c.Input)
		if path := c.path(); path != "" {
			var err error
			if input, err = os.ReadFile(filepath.Join(root, path)); err != nil {
				t.Fatal(err)
			}
		}
		in, err := load.Read(bytes.NewReader(input), load.Options{})
		if err != nil {
			t.Fatal(err)
		}
		var got, marked []string
		for _, col := range in.Table.Columns {
			got = append(got, col.Name+" "+col.Type.String())
			marked = append(marked, col.Name+" "+asDuckDB(col.Type).String())
		}
		if !slices.Equal(got, c.Types) {
			t.Error(unlike("quern", got, c.Types))
		}
		// The mark on a HUGEINT says that DuckDB has a DOUBLE there, so with it the
		// types are those of DuckDB. A case of another difference has other types
		// in DuckDB for the reason of that difference.
		want := c.Types
		switch c.Differs {
		case "":
		case wholeNumbers:
			want = c.DuckDB
		default:
			return
		}
		if !slices.Equal(marked, want) {
			t.Error(unlike("quern, with a DOUBLE for each HUGEINT that it marks as one of DuckDB,", marked, want))
		}
	})
}

// wholeNumbers is the listed difference that the mark of a HUGEINT follows.
const wholeNumbers = "D-011"

// asDuckDB returns the type t with a DOUBLE in each place where it has a HUGEINT
// that DuckDB has as a DOUBLE.
func asDuckDB(t value.Type) value.Type {
	if t.DoubleInDuckDB {
		return value.DoubleType
	}
	for _, part := range []**value.Type{&t.Elem, &t.Key} {
		if *part != nil {
			inner := asDuckDB(**part)
			*part = &inner
		}
	}
	t.Fields = slices.Clone(t.Fields)
	for i := range t.Fields {
		t.Fields[i].Type = asDuckDB(t.Fields[i].Type)
	}
	return t
}

// unlike says how the columns that a program gives differ from those of a case.
func unlike(program string, got, want []string) string {
	return fmt.Sprintf("%s gives the columns\n    %s\nand the case says\n    %s", program, strings.Join(got, "\n    "), strings.Join(want, "\n    "))
}
