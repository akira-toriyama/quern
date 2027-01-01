//go:build parity

package slt

import (
	"bytes"
	"cmp"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/test/compare"
	"github.com/akira-toriyama/quern/test/oracle"
)

var onlyStage = flag.Int("stage", 0, "run the queries of this stage alone, and print each one that quern refuses as unsupported")

// The outcomes of a query. The last three are defects of quern, and fail the test.
const (
	// same is a query that quern answers with the rows of DuckDB.
	same        = "same"
	unsupported = "unsupported"
	// refused is a query that quern has to refuse, and does.
	refused = "refused"
	// differs is a query of listed, with which quern does not do what DuckDB does.
	differs = "differs"
	// otherRows is an answer of quern that is not the one of DuckDB.
	otherRows = "other rows"
	// stopped is an error of quern for a query that DuckDB runs.
	stopped = "stopped"
	// ranAnyway is a query that quern answers and DuckDB refuses.
	ranAnyway = "ran anyway"
)

var outcomes = []string{same, refused, unsupported, differs, otherRows, stopped, ranAnyway}

// listed holds the queries, by their place in the source, whose result a
// difference in docs/duckdb-differences.md changes. A query that quern learns to
// run can need an entry here.
var listed = map[string]string{
	"test/sql/aggregate/aggregates/test_minmax.test:18":        "D-005",
	"test/sql/binder/string_literal_binding.test:26":           "D-020",
	"test/sql/filter/test_constant_comparisons.test:63":        "D-044",
	"test/sql/filter/test_constant_comparisons.test:68":        "D-044",
	"test/sql/function/operator/test_comparison.test:7":        "D-044",
	"test/sql/function/operator/test_comparison.test:13":       "D-044",
	"test/sql/function/string/regex_extract.test:22":           "D-030",
	"test/sql/function/string/test_contains.test:136":          "D-010",
	"test/sql/function/string/test_split_part.test:40":         "D-005",
	"test/sql/function/string/test_substring_utf8.test:40":     "D-005",
	"test/sql/function/string/test_substring_utf8.test:45":     "D-005",
	"test/sql/optimizer/plan/dense_or_filter_pushdown.test:49": "D-044",
	"test/sql/optimizer/plan/dense_or_filter_pushdown.test:55": "D-044",
	"test/sql/optimizer/test_in_rewrite_rule.test:16":          "D-020",
	"test/sql/parser/test_value_functions.test:15":             "D-021",
	"test/sql/parser/test_value_functions.test:20":             "D-021",
	"test/sql/parser/test_value_functions.test:40":             "D-021",
	"test/sql/pg_catalog/system_functions.test:7":              "D-021",
	"test/sql/pg_catalog/system_functions.test:12":             "D-021",
	"test/sql/pg_catalog/system_functions.test:27":             "D-021",
	"test/sql/pg_catalog/system_functions.test:32":             "D-021",
	"test/sql/projection/test_complex_expressions.test:100":    "D-044",
	"test/sql/projection/test_complex_expressions.test:133":    "D-044",
	"test/sql/storage/test_show_tables_persistent.test:13":     "D-021",
	"test/sql/timezone/test_icu_calendar_japanese.test:83":     "D-054",
	"test/sql/types/list/nested_list_extract.test:35":          "D-005",
	"test/sql/types/list/nested_list_extract.test:42":          "D-005",
	"test/sql/types/list/nested_list_extract.test:49":          "D-005",
	"test/sql/types/null/test_boolean_null.test:82":            "D-044",
}

// Every query that quern runs has to give the rows of DuckDB, as package compare
// reads them, and every query that DuckDB refuses has to stop quern too. A query
// of listed is the exception. A query also fails the test if it says nothing about
// quern, because DuckDB does not do with it what its case says.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestSLT(t *testing.T) {
	root := oracle.Open(t).Root
	files, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if *onlyStage != 0 {
		for _, f := range files {
			f.Cases = slices.DeleteFunc(f.Cases, func(c Case) bool { return c.Stage != *onlyStage })
		}
	}
	db, err := Find(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	results, err := db.Results(t.Context(), t.TempDir(), files)
	if err != nil {
		t.Fatal(err)
	}

	counts := map[int]map[string]int{}
	messages := map[string]int{}
	shown := map[string]bool{}
	total := 0
	for i, f := range files {
		for j, c := range f.Cases {
			at := fmt.Sprintf("%s:%d", f.Source, c.Line)
			duck := results[i][j]
			switch {
			case duck == nil:
				t.Errorf("%s: DuckDB returns a value that is not JSON\n%s", at, c.SQL)
				continue
			case c.Fails != (duck.Err != ""):
				t.Errorf("%s: fails is %t, and DuckDB says %q\n%s", at, c.Fails, duck.Err, c.SQL)
				continue
			}
			total++
			outcome, message := ask(f.Inputs[c.Input], c, duck)
			defect := outcome == otherRows || outcome == stopped || outcome == ranAnyway
			if listed[at] != "" && defect {
				outcome, defect = differs, false
				shown[at] = true
			}
			if counts[c.Stage] == nil {
				counts[c.Stage] = map[string]int{}
			}
			counts[c.Stage][outcome]++
			switch {
			case defect:
				t.Errorf("%s: %s: %s\n%s\ninput: %s\nDuckDB:\n%s", at, outcome, message, c.SQL, f.Inputs[c.Input], compare.TypedText(duck))
			case outcome == unsupported:
				messages[message]++
				if *onlyStage != 0 {
					t.Logf("%s: %s: %s\n%s", at, outcome, message, c.SQL)
				}
			}
		}
	}

	differences, err := os.ReadFile(filepath.Join(root, "docs", "duckdb-differences.md"))
	if err != nil {
		t.Fatal(err)
	}
	for at, id := range listed {
		if !strings.Contains(string(differences), "\n## "+id+" ") {
			t.Errorf("%s is listed with %s, which docs/duckdb-differences.md does not have", at, id)
		}
		if *onlyStage == 0 && !shown[at] {
			t.Errorf("%s is listed with %s, and no query there differs: remove it", at, id)
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "%-8s", "stage")
	for _, outcome := range outcomes {
		fmt.Fprintf(&b, "%14s", outcome)
	}
	sum := map[string]int{}
	for _, stage := range slices.Sorted(maps.Keys(counts)) {
		fmt.Fprintf(&b, "\n%-8d", stage)
		for _, outcome := range outcomes {
			fmt.Fprintf(&b, "%14d", counts[stage][outcome])
			sum[outcome] += counts[stage][outcome]
		}
	}
	t.Log("\n" + b.String())
	var common strings.Builder
	keys := slices.SortedFunc(maps.Keys(messages), func(a, b string) int {
		return cmp.Or(messages[b]-messages[a], strings.Compare(a, b))
	})
	for _, message := range keys[:min(20, len(keys))] {
		fmt.Fprintf(&common, "\n%6d %s", messages[message], message)
	}
	t.Log("the most common reasons for unsupported:" + common.String())
	// scripts/parity.sh prints the lines with "parity: ran".
	t.Logf("parity: ran %d queries of DuckDB's tests: %d same, %d refused as in DuckDB, %d unsupported, %d differs, %d other rows, %d stopped, %d ran anyway",
		total, sum[same], sum[refused], sum[unsupported], sum[differs], sum[otherRows], sum[stopped], sum[ranAnyway])
}

// ask runs c on quern and returns the outcome, and with it the message of the
// error or how the rows differ from those of duck.
func ask(input []byte, c Case, duck *oracle.Result) (outcome, message string) {
	got := compare.Quern(bytes.NewReader(input), c.SQL)
	message = strings.TrimSpace(got.Stderr)
	switch {
	case got.Broken != "" || got.Kind == string(diag.Internal):
		return stopped, "a defect: " + got.Broken + message
	case got.Kind == string(diag.UnsupportedSyntax):
		return unsupported, message
	case got.Kind != "" && c.Fails:
		return refused, ""
	case got.Kind != "":
		return stopped, got.Kind + ": " + message
	case c.Fails:
		return ranAnyway, fmt.Sprintf("%d rows", len(got.Rows))
	}
	if problem := compare.Results(duck, got, c.Ordered); problem != "" {
		return otherRows, problem
	}
	return same, ""
}

// Reader is written twice, so that this package needs nothing private of the
// oracle.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestReader_IsThatOfTheOracle(t *testing.T) {
	command := oracle.Open(t).Command(oracle.Query{Input: "x.json", SQL: "select 1"})
	if !strings.Contains(command, Reader) {
		t.Errorf("the oracle reads its input with\n%s\nand this package with\n%s", command, Reader)
	}
}
