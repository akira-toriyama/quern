//go:build parity

package parity

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/akira-toriyama/quern/test/oracle"
)

// The values of expect. differs is followed by the id of the difference.
const (
	same        = "same"
	unsupported = "unsupported"
	differs     = "differs"
)

// parityCase is one case. The doc comment of the package describes the keys.
type parityCase struct {
	Name    string         `json:"name"`
	Input   jsontext.Value `json:"input"`
	Schema  jsontext.Value `json:"schema"`
	SQL     string         `json:"sql"`
	Zone    string         `json:"zone"`
	Expect  string         `json:"expect"`
	Then    string         `json:"then"`
	Error   string         `json:"error"`
	Returns *table         `json:"returns"`
	DuckDB  string         `json:"duckdb"`
}

// table is a result written out in a case.
type table struct {
	Columns []string           `json:"columns"`
	Rows    [][]jsontext.Value `json:"rows"`
}

// suite is the cases of one file.
type suite struct {
	topic string
	cases []*parityCase
}

func loadSuites(testdata string) ([]suite, error) {
	files, err := filepath.Glob(filepath.Join(testdata, "parity", "*.json"))
	if err != nil {
		return nil, err
	}
	var suites []suite
	for _, file := range files {
		text, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		s := suite{topic: strings.TrimSuffix(filepath.Base(file), ".json")}
		if err := json.Unmarshal(text, &s.cases, json.RejectUnknownMembers(true)); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		suites = append(suites, s)
	}
	return suites, nil
}

// objectFields is the listed difference about reading an object as fields and
// never as a MAP. The oracle tells DuckDB to do the same, so a case of this
// difference is the only one that runs with the settings of DuckDB itself.
const objectFields = "D-012"

// query is the case as the oracle takes it.
func (c *parityCase) query() oracle.Query {
	q := oracle.Query{SQL: c.SQL, Zone: c.Zone, DefaultReader: c.difference() == objectFields}
	if c.Input.Kind() == jsontext.KindString {
		var path string
		// The value is a valid JSON string, because the decoder read it.
		_ = json.Unmarshal(c.Input, &path)
		q.Input = "testdata/" + path
		return q
	}
	input := c.Input.Clone()
	_ = input.Compact()
	q.JSON = string(input)
	return q
}

// translated is the case with the SQL that has the result of quern in DuckDB.
func (c *parityCase) translated() oracle.Query {
	q := c.query()
	q.SQL, q.DefaultReader = c.DuckDB, false
	return q
}

// difference is the id the case points at, now or once quern supports the
// query, or "" when the result has to be that of DuckDB.
func (c *parityCase) difference() string {
	for _, outcome := range []string{c.Expect, c.Then} {
		if id, ok := strings.CutPrefix(outcome, differs+": "); ok {
			return id
		}
	}
	return ""
}

// withoutCase is the listed differences that a case cannot show. Each comment
// says why, and which package has to test the difference instead when quern gets
// it. An id leaves the list as soon as a case points at it.
var withoutCase = []string{
	// It is about the form of --json, and the harness reads quern's TSV.
	// internal/render: TestCells has every type as JSON.
	"D-025",
	// It is an error of --json alone. TSV prints both columns, as DuckDB does.
	// internal/cli: its tests pass the flags.
	"D-026",
	// It is about how TSV spells a NULL. The harness reads the values of DuckDB
	// from its JSON, so DuckDB has no spelling here that could differ. The case
	// null-beside-the-string-null shows that quern tells the two apart.
	// internal/render: TestNull_IsNoString has the spelling.
	"D-027",
	// It needs an input of more than 16 MiB, and the inputs of the cases are
	// files in the repository. internal/load: its tests build their input.
	"D-028",
}

var caseName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// validate returns every mistake in the cases that shows without running them,
// every listed difference that neither a case nor exempt points at, and every id
// that exempt should not have.
func validate(suites []suite, ids, kinds, exempt []string) []string {
	var problems []string
	used := map[string]bool{}
	for _, s := range suites {
		names := map[string]bool{}
		for i, c := range s.cases {
			at := fmt.Sprintf("%s.json, case %d (%s): ", s.topic, i+1, c.Name)
			for _, problem := range c.mistakes(ids, kinds) {
				problems = append(problems, at+problem)
			}
			if names[c.Name] {
				problems = append(problems, at+"another case in this file has the name")
			}
			names[c.Name] = true
			used[c.difference()] = true
		}
	}
	for _, id := range ids {
		if !used[id] && !slices.Contains(exempt, id) {
			problems = append(problems, id+" is in docs/duckdb-differences.md, and no case points at it")
		}
	}
	for _, id := range exempt {
		if !slices.Contains(ids, id) {
			problems = append(problems, id+" is in withoutCase, and not in docs/duckdb-differences.md")
		}
		if used[id] {
			problems = append(problems, id+" is in withoutCase, and a case points at it: remove it from withoutCase")
		}
	}
	return problems
}

func (c *parityCase) mistakes(ids, kinds []string) []string {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	if !caseName.MatchString(c.Name) {
		add("name must be lower-case words joined by hyphens")
	}
	if c.Input == nil || strings.TrimSpace(c.SQL) == "" {
		add("input and sql are required")
	}
	id := c.difference()
	isDifference := func(outcome string) bool { return id != "" && outcome == differs+": "+id }
	if c.Expect != same && c.Expect != unsupported && !isDifference(c.Expect) {
		add(`expect is %q, want "same", "unsupported" or "differs: <id>"`, c.Expect)
	}
	if c.Then != "" && (c.Expect != unsupported || !isDifference(c.Then)) {
		add(`then is only for an "unsupported" case, and only "differs: <id>"`)
	}
	if id != "" && !slices.Contains(ids, id) {
		add("%s is not in docs/duckdb-differences.md", id)
	}
	if id == "" && c.Returns != nil {
		add("returns is only for a listed difference: DuckDB gives the result of any other case")
	}
	if id == "" && c.DuckDB != "" {
		add("duckdb is only for a listed difference: any other case runs the same SQL on both")
	}
	if c.DuckDB == c.SQL && c.SQL != "" {
		add("duckdb is the same SQL as sql")
	}
	results := 0
	for _, given := range []bool{c.Returns != nil, c.Error != "", c.DuckDB != ""} {
		if given {
			results++
		}
	}
	if id != "" && results != 1 {
		add(`a listed difference needs one of "returns", "error" and "duckdb"`)
	}
	if c.Error != "" && (c.Error == "unsupported-syntax" || !slices.Contains(kinds, c.Error)) {
		add("error is %q, want a kind of docs/design.md other than unsupported-syntax", c.Error)
	}
	return problems
}

var (
	differenceHeading = regexp.MustCompile(`(?m)^## (D-\d+) `)
	kindRow           = regexp.MustCompile("(?m)^\\| `([a-z-]+)` \\| \\d \\|")
)

// listedDifferences returns the ids that docs/duckdb-differences.md lists.
func listedDifferences(root string) ([]string, error) {
	return matches(filepath.Join(root, "docs", "duckdb-differences.md"), differenceHeading)
}

// errorKinds returns the kinds of error that docs/design.md lists.
func errorKinds(root string) ([]string, error) {
	return matches(filepath.Join(root, "docs", "design.md"), kindRow)
}

// matches returns the first group of every match of re in file. None at all is
// an error: the page changed its form, and the test would check nothing.
func matches(file string, re *regexp.Regexp) ([]string, error) {
	text, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var found []string
	for _, m := range re.FindAllSubmatch(text, -1) {
		found = append(found, string(m[1]))
	}
	if len(found) == 0 {
		return nil, fmt.Errorf("%s: nothing matches %s", file, re)
	}
	return found, nil
}
