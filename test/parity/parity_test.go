//go:build parity

// Package parity runs the same SQL over the same input on quern and on DuckDB
// 2.0.1, and fails on every difference that docs/duckdb-differences.md does not
// list. Run it with `sh scripts/parity.sh`, or one case of it with
//
//	go test -count=1 -tags parity ./test/parity -run TestParity/filter/not-equal
//
// -count=1 matters: Go caches a passing test, and it does not see that the
// source of the quern binary changed.
//
// # Cases
//
// A case is an object in the array of testdata/parity/<topic>.json. DuckDB says
// what the right result is, so a case does not:
//
//	{
//	  "name": "not-equal",
//	  "input": "parity/inputs/tasks.json",
//	  "sql": "select id from stdin where value != 3",
//	  "expect": "same"
//	}
//
// name is unique in its file. input is a path under testdata/ if it is a string,
// and the JSON itself if it is anything else. expect is one of:
//
//   - "same": quern returns the columns and the rows of DuckDB, in the order of
//     DuckDB if the query ends in an ORDER BY, which then has to settle the
//     order of every row. If DuckDB refuses the query, quern refuses it too, and
//     "error" names the kind of quern's error.
//   - "unsupported": quern stops with unsupported-syntax. The case fails as soon
//     as quern does anything else, so whoever adds the feature changes it to
//     "same". "error" is there already if DuckDB refuses the query.
//   - "differs: D-005": quern does what that entry of
//     docs/duckdb-differences.md says. It fails if DuckDB does the same. For
//     D-007, which is about order alone, it fails if DuckDB has other rows. The
//     case gives the result of quern in one of three ways:
//     "error" is a kind.
//     "duckdb" is other SQL that has the result in DuckDB, such as
//     "select id from stdin where v->>'$' = '10'" for a "sql" with v = '10'.
//     The two results are compared as in a "same" case.
//     "returns" is {"columns": ["id"], "rows": [["a"]]}, for a result that no
//     SQL has in DuckDB. It is compared as text and in order, so a string of a
//     column that mixes types is written with the quotes that quern prints:
//     "\"10\"".
//
// A listed difference that quern cannot show yet is "unsupported" with
// "then": "differs: D-005". Every entry of the list needs a case, by either key,
// unless withoutCase says why it cannot have one.
//
// "schema" is a JSON Schema that quern gets with --schema. quern has no such
// flag yet and refuses it with the kind usage, which counts as unsupported in a
// case with a schema.
//
// # How values are compared
//
// quern prints a value that the query did not change as the input wrote it, and
// DuckDB prints it in the form of its type. So in a "same" case the type that
// DuckDB gives the column decides: numbers are compared as numbers, dates and
// times as points in time, lists and structs member by member, and everything
// else as text. A key that DuckDB adds to a struct as null may be missing, and
// the keys may be in another order. A string in quern's output that looks like a
// time does not pass for one where DuckDB has a VARCHAR.
//
// DuckDB reads objects with the settings of the oracle, as quern does. Only the
// cases of D-012, which is that difference, run with those of DuckDB itself.
// Both programs run in the time zone oracle.Zone.
package parity

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/test/oracle"
)

// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestParity(t *testing.T) {
	db := oracle.Open(t)
	suites, err := loadSuites(filepath.Join(db.Root, "testdata"))
	if err != nil {
		t.Fatal(err)
	}
	ids, err := listedDifferences(db.Root)
	if err != nil {
		t.Fatal(err)
	}
	kinds, err := errorKinds(db.Root)
	if err != nil {
		t.Fatal(err)
	}
	for _, problem := range validate(suites, ids, kinds, withoutCase) {
		t.Error(problem)
	}
	if t.Failed() {
		return
	}

	h := &harness{db: db, quern: buildQuern(t, db.Root), tmp: t.TempDir()}
	total, ran := 0, map[string]int{}
	for _, s := range suites {
		t.Run(s.topic, func(t *testing.T) {
			for _, c := range s.cases {
				t.Run(c.Name, func(t *testing.T) {
					total++
					expect, _, _ := strings.Cut(c.Expect, ":")
					ran[expect]++
					problem, err := h.check(t.Context(), c)
					if err != nil {
						t.Fatal(err)
					}
					if problem != "" {
						t.Error(problem)
					}
				})
			}
		})
	}
	t.Logf("parity: ran %d cases: %d same, %d unsupported, %d differs", total, ran[same], ran[unsupported], ran[differs])
}

func buildQuern(t *testing.T, root string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "quern")
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "./cmd/quern")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build ./cmd/quern: %v\n%s", err, out)
	}
	return bin
}

// harness is the two programs a case is run on.
type harness struct {
	db    *oracle.DuckDB
	quern string
	tmp   string
}

// check runs c on both programs and returns what is wrong, as the report of a
// failed test, or "". The error says that the case could not be judged.
func (h *harness) check(ctx context.Context, c *parityCase) (string, error) {
	query := c.query()
	duck, err := h.db.Run(ctx, query)
	if err != nil {
		return "", err
	}
	var right *oracle.Result
	if c.DuckDB != "" {
		if right, err = h.db.Run(ctx, c.translated()); err != nil {
			return "", err
		}
	}
	file, err := query.File()
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(file) {
		file = filepath.Join(h.db.Root, file)
	}
	schema := ""
	if c.Schema != nil {
		schema = filepath.Join(h.tmp, "schema.json")
		if err := os.WriteFile(schema, c.Schema, 0o600); err != nil {
			return "", err
		}
	}
	got, err := runQuern(ctx, h.quern, file, schema, c.SQL)
	if err != nil {
		return "", err
	}
	if problem := judge(c, duck, right, got); problem != "" {
		return h.report(c, duck, right, got, problem), nil
	}
	return "", nil
}

// judge returns what is wrong with the results of c, or "". right is what DuckDB
// gives for the SQL in "duckdb", or nil.
func judge(c *parityCase, duck, right *oracle.Result, got *output) string {
	if problem := judgeDuckDB(c, duck, right); problem != "" {
		return problem
	}
	if got.broken != "" {
		return "quern broke the contract of its output: " + got.broken
	}
	if c.Expect == unsupported {
		if got.kind == "unsupported-syntax" || c.Schema != nil && got.kind == "usage" {
			return ""
		}
		next := c.Then
		if next == "" {
			next = same
		}
		return "quern " + got.did() + ", and the case expects unsupported-syntax: if quern supports this now, set expect to " + next
	}
	switch {
	case c.Error != "":
		if got.kind != c.Error {
			return "quern " + got.did() + ", and the case expects the error " + c.Error
		}
		return ""
	case got.kind != "":
		return "quern " + got.did() + ", and DuckDB runs the query"
	case right != nil:
		return compare(right, got, endsInOrderBy(c.SQL))
	case c.Returns != nil:
		if want := c.Returns.text(); got.text() != want {
			return "quern does not return what the case says it returns:\n" + indent(want)
		}
		return ""
	default:
		return compare(duck, got, endsInOrderBy(c.SQL))
	}
}

// fixedOrder is the listed difference about the order of rows without an ORDER
// BY. DuckDB leaves that order open and changes it from run to run, so on some
// runs it returns the rows in the order of quern.
const fixedOrder = "D-007"

// judgeDuckDB checks what the case says about DuckDB, which holds whatever quern
// supports. It finds a mistake in the SQL of a case while quern cannot run it,
// and a listed difference that is none.
func judgeDuckDB(c *parityCase, duck, right *oracle.Result) string {
	refused := duck.Err != ""
	if right != nil {
		switch {
		case right.Err != "":
			return `DuckDB refuses the SQL in "duckdb": ` + right.Err
		case !refused && sameResult(duck, right, endsInOrderBy(c.SQL)):
			return `DuckDB gives the same result for "sql" and "duckdb", so this case does not show ` + c.difference()
		}
		return ""
	}
	switch c.difference() {
	case "":
		switch {
		case refused && c.Error == "":
			return `DuckDB refuses the query: correct it, or name the kind of quern's error in "error"`
		case !refused && c.Error != "":
			return "DuckDB runs the query, and the case expects the error " + c.Error
		}
		return ""
	case fixedOrder:
		if refused || c.Returns == nil || !slices.Equal(sortedLines(resultText(duck)), sortedLines(c.Returns.text())) {
			return "DuckDB does not return these rows in any order, so this case shows more than " + fixedOrder
		}
		return ""
	}
	if refused && c.Error != "" || !refused && c.Returns != nil && resultText(duck) == c.Returns.text() {
		return "DuckDB does the same as quern here, so this case does not show " + c.difference()
	}
	return ""
}

// sameResult reports whether two results of DuckDB have the same text. The order
// of the rows counts only if ordered is set.
func sameResult(a, b *oracle.Result, ordered bool) bool {
	x, y := resultText(a), resultText(b)
	return x == y || !ordered && slices.Equal(sortedLines(x), sortedLines(y))
}

func sortedLines(text string) []string { return slices.Sorted(strings.Lines(text)) }

func (h *harness) report(c *parityCase, duck, right *oracle.Result, got *output, problem string) string {
	query := c.query()
	// check has already found the file.
	file, _ := query.File()
	var b strings.Builder
	b.WriteString(problem + "\n")
	b.WriteString("sql:\n" + indent(c.SQL))
	b.WriteString("input: " + file + "\n")
	b.WriteString("DuckDB:\n" + indent(typedText(duck)))
	if right != nil {
		b.WriteString("DuckDB for " + strings.TrimSpace(c.DuckDB) + ":\n" + indent(typedText(right)))
	}
	b.WriteString("quern:\n" + indent(got.stdout+got.stderr))
	b.WriteString("DuckDB alone, from the root of the repository:\n" + indent(h.db.Command(query)))
	return strings.TrimRight(b.String(), "\n")
}

func indent(text string) string {
	return "    " + strings.ReplaceAll(strings.TrimRight(text, "\n"), "\n", "\n    ") + "\n"
}
