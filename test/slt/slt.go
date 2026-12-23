// Package slt runs queries from the test files of DuckDB 2.0.1 on quern and on
// DuckDB. They are the ones in the range of SQL that docs/design.md gives quern,
// and each needs no more than one JSON input.
//
//	sh scripts/parity.sh                                        # with the other comparisons
//	go test -count=1 -v -tags parity ./test/slt                 # these alone, with the counts per stage
//	go test -count=1 -v -tags parity ./test/slt -args -stage 2  # one stage, with each query that quern refuses
//
// The counts say how many queries quern answers and how many it refuses with
// unsupported-syntax. When quern learns more SQL, run the test again: the second
// number goes down. -count=1 matters, because Go caches a passing test and does
// not see that quern changed.
//
// # The cases
//
// testdata/slt/<directory>.json holds the queries from test/sql/<directory> of
// DuckDB, as an array with one object for each test file. The tables that the test
// creates are the input, as JSON, and the SQL reads stdin in their place:
//
//		{
//		  "source": "test/sql/filter/test_illegal_filters.test",
//		  "inputs": [[{"a":1,"b":2}]],
//		  "cases": [
//		    {"line": 12, "stage": 1, "input": 0, "sql": "SELECT a FROM stdin WHERE b = 2"}
//		  ]
//		}
//
//	  - line is where the query is in the source.
//	  - stage is the highest stage of docs/design.md, "The range of SQL", that the
//	    query needs. gaps names what the query uses that the documents of quern show
//	    and no stage has, such as arithmetic.
//	  - input is an index into inputs. An array is the rows of the table stdin. An
//	    object holds the rows of several tables, and the SQL reads them as
//	    stdin.<name> (D-023 in docs/duckdb-differences.md).
//	  - ordered says that the ORDER BY of the query settles the order of every row.
//	    Without it, only the set of rows counts.
//	  - fails says that DuckDB refuses the query, so quern has to refuse it too.
//
// The files hold no results. DuckDB gives them, from the same JSON: the types
// that it reads from JSON are not always those of the table, so the result in the
// source is not always the right one.
//
// # Where they come from
//
// test/slt/extract writes the files, from the source that
// scripts/duckdb-tests.sh fetches. Do not edit them: change the tool and run it.
// It prints how many queries it left out, and why.
//
//	go run ./test/slt/extract
//
// DuckDB is under the MIT license, which testdata/slt/LICENSE holds.
package slt

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Dir is where the files are, from the root of the repository.
const Dir = "testdata/slt"

// File is the cases that come from one test file of DuckDB.
type File struct {
	Source string           `json:"source"`
	Inputs []jsontext.Value `json:"inputs"`
	Cases  []Case           `json:"cases"`
}

// Case is one query.
type Case struct {
	Line  int      `json:"line"`
	Stage int      `json:"stage"`
	Gaps  []string `json:"gaps,omitempty"`
	Input int      `json:"input"`
	// Ordered and Fails are left out when they are false.
	Ordered bool   `json:"ordered,omitzero"`
	Fails   bool   `json:"fails,omitzero"`
	SQL     string `json:"sql"`
}

// Table is one of several tables in an input.
type Table struct {
	Name string
	Rows jsontext.Value
}

// Tables is a JSON object that keeps the order of its members.
type Tables []Table

// MarshalJSONTo writes the object.
func (t Tables) MarshalJSONTo(enc *jsontext.Encoder) error {
	if err := enc.WriteToken(jsontext.BeginObject); err != nil {
		return err
	}
	for _, table := range t {
		if err := enc.WriteToken(jsontext.String(table.Name)); err != nil {
			return err
		}
		if err := enc.WriteValue(table.Rows); err != nil {
			return err
		}
	}
	return enc.WriteToken(jsontext.EndObject)
}

// UnmarshalJSONFrom reads the object.
func (t *Tables) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	if _, err := dec.ReadToken(); err != nil {
		return err
	}
	for dec.PeekKind() != jsontext.KindEndObject {
		name, err := dec.ReadToken()
		if err != nil {
			return err
		}
		table := Table{Name: name.String()}
		rows, err := dec.ReadValue()
		if err != nil {
			return err
		}
		table.Rows = rows.Clone()
		*t = append(*t, table)
	}
	_, err := dec.ReadToken()
	return err
}

// Load reads every file under root/testdata/slt, in the order of their names.
func Load(root string) ([]*File, error) {
	paths, err := filepath.Glob(filepath.Join(root, Dir, "*.json"))
	if err != nil {
		return nil, err
	}
	var files []*File
	for _, path := range paths {
		text, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var some []*File
		if err := json.Unmarshal(text, &some, json.RejectUnknownMembers(true)); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		for _, f := range some {
			for _, c := range f.Cases {
				if c.Input < 0 || c.Input >= len(f.Inputs) {
					return nil, fmt.Errorf("%s: %s: line %d has the input %d of %d", path, f.Source, c.Line, c.Input, len(f.Inputs))
				}
			}
		}
		files = append(files, some...)
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("%s holds no cases", filepath.Join(root, Dir))
	}
	return files, nil
}

// Texts returns the files of testdata/slt that hold files, by their name. There
// is one for each directory in test/sql of DuckDB. An input and a case have a
// line of their own, so a diff shows which ones changed.
func Texts(files []*File) (map[string][]byte, error) {
	texts := map[string]*bytes.Buffer{}
	for _, f := range files {
		topic, _, _ := strings.Cut(strings.TrimPrefix(f.Source, "test/sql/"), "/")
		b := texts[topic+".json"]
		if b == nil {
			b = bytes.NewBufferString("[\n")
			texts[topic+".json"] = b
		} else {
			b.WriteString(",\n")
		}
		if err := f.write(b); err != nil {
			return nil, fmt.Errorf("%s: %w", f.Source, err)
		}
	}
	out := map[string][]byte{}
	for name, b := range texts {
		b.WriteString("\n]\n")
		out[name] = b.Bytes()
	}
	return out, nil
}

func (f *File) write(b *bytes.Buffer) error {
	source, err := json.Marshal(f.Source)
	if err != nil {
		return err
	}
	fmt.Fprintf(b, "  {\n    \"source\": %s,\n    \"inputs\": [\n", source)
	if err := writeLines(b, f.Inputs); err != nil {
		return err
	}
	b.WriteString("    ],\n    \"cases\": [\n")
	if err := writeLines(b, f.Cases); err != nil {
		return err
	}
	b.WriteString("    ]\n  }")
	return nil
}

func writeLines[T any](b *bytes.Buffer, values []T) error {
	for i, v := range values {
		text, err := json.Marshal(v)
		if err != nil {
			return err
		}
		b.WriteString("      ")
		b.Write(text)
		if i < len(values)-1 {
			b.WriteByte(',')
		}
		b.WriteByte('\n')
	}
	return nil
}
