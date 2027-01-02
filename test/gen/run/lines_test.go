package main

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/test/gen"
)

// -classes and -explain print a line for each query of a list, so they go with
// -queries alone, and with none of the flags that say how much of a report to
// print.
func TestParse_Lines(t *testing.T) {
	for _, c := range []struct {
		args             []string
		classes, explain bool
	}{
		{[]string{"-queries", "list.json", "-classes"}, true, false},
		{[]string{"-explain", "-queries", "list.json", "-zone", "UTC"}, false, true},
		{[]string{"-queries", "list.json", "-classes", "-explain"}, true, true},
		{[]string{"-queries", "list.json"}, false, false},
	} {
		var errs bytes.Buffer
		if o, ok := parse(c.args, &errs); !ok || o.classes != c.classes || o.explain != c.explain {
			t.Errorf("%q: classes %t, explain %t, %t, %q; want %t and %t", c.args, o.classes, o.explain, ok, errs.String(), c.classes, c.explain)
		}
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-classes"}, "go with -queries"},
		{[]string{"-n", "10", "-explain"}, "go with -queries"},
		{[]string{"-queries", "list.json", "-classes", "-stops", "3"}, "[-stops] has nothing to do"},
		{[]string{"-shrink", "0", "-queries", "list.json", "-explain"}, "[-shrink] has nothing to do"},
	} {
		var out, errs bytes.Buffer
		if code := run(c.args, &out, &errs); code != 2 || out.Len() > 0 || !strings.Contains(errs.String(), c.want) {
			t.Errorf("%q: exit %d, %q, %q; want 2 and an error with %q", c.args, code, out.String(), errs.String(), c.want)
		}
	}
}

// The line of a query says its number, its name, its class, the listed
// difference by which one of the two stopped, and the first line of what is
// wrong or else the kind of quern's error.
func TestLine(t *testing.T) {
	named := &gen.Query{Name: "no time"}
	for _, c := range []struct {
		q    *gen.Query
		v    gen.Verdict
		want string
	}{
		{&gen.Query{}, gen.Verdict{Class: gen.Same}, "query 4: same"},
		{named, gen.Verdict{Class: gen.QuernStops, Kind: "conversion"}, "query 4 (no time): stops in quern alone, quern's error conversion"},
		{named, gen.Verdict{Class: gen.Same, Kind: "conversion"}, "query 4 (no time): same, quern's error conversion"},
		{named, gen.Verdict{Class: gen.Listed, Kind: "conversion", Stop: "D-009"}, "query 4 (no time): listed difference D-009, quern's error conversion"},
		{named, gen.Verdict{Class: gen.Listed, Stop: "D-031", Refused: true}, "query 4 (no time): listed difference D-031, DuckDB refuses the query"},
		{named, gen.Verdict{Class: gen.ToFix, Kind: "type-mismatch", Problem: "quern stops with type-mismatch, and DuckDB runs the query\nthe error"}, "query 4 (no time): to fix: quern stops with type-mismatch, and DuckDB runs the query"},
		{named, gen.Verdict{Class: gen.Mistake, Problem: "DuckDB refuses the query: Binder Error"}, "query 4 (no time): mistake of the list: DuckDB refuses the query: Binder Error"},
	} {
		if got := line(4, c.q, c.v); got != c.want {
			t.Errorf("%+v: %q, want %q", c.v, got, c.want)
		}
	}
}

// filters reads the condition of each FILTER from the plan that EXPLAIN (FORMAT
// JSON) prints, from the top down and of the steps below a step in their order,
// and nothing of a plan without one. A FILTER without a condition is an error, so
// that a plan that DuckDB prints in another form does not look like one without a
// FILTER.
func TestFilters(t *testing.T) {
	for _, c := range []struct {
		name, plan string
		want       []string
	}{
		// What DuckDB 2.0.1 prints, without the rest of extra_info, for `select a
		// from stdin where a in (select b from stdin where c = 0) or (a = 1 and b = 2)`.
		{"a query inside", `[{"name":"PROJECTION","children":[{"name":"FILTER","children":[{"name":"HASH_JOIN","children":[{"name":"READ_JSON","children":[],"extra_info":{}},{"name":"PROJECTION","children":[{"name":"FILTER","children":[{"name":"READ_JSON","children":[],"extra_info":{}}],"extra_info":{"Expression":"(c = 0)"}}],"extra_info":{}}],"extra_info":{"Conditions":"a = #0"}}],"extra_info":{"Expression":"(SUBQUERY OR ((a = 1) AND (b = 2)))"}}],"extra_info":{}}]`,
			[]string{"(SUBQUERY OR ((a = 1) AND (b = 2)))", "(c = 0)"}},
		{"the steps below one before the next", `[{"name":"JOIN","children":[{"name":"FILTER","children":[{"name":"FILTER","children":[],"extra_info":{"Expression":"(b = 2)"}}],"extra_info":{"Expression":"(a = 1)"}},{"name":"FILTER","children":[],"extra_info":{"Expression":"(c = 3)"}}],"extra_info":{}}]`,
			[]string{"(a = 1)", "(b = 2)", "(c = 3)"}},
		{"no FILTER", `[{"name":"EMPTY_RESULT","children":[],"extra_info":{}}]`, nil},
		{"a line break", `[{"name":"FILTER","children":[],"extra_info":{"Expression":["((a = 7) OR (b = 'x","y'))"]}}]`, []string{"((a = 7) OR (b = 'x\ny'))"}},
	} {
		got, err := filters([]byte(c.plan))
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, %v; want %q", c.name, got, err, c.want)
		}
	}
	for _, plan := range []string{
		`[{"name":"FILTER","children":[],"extra_info":{}}]`,
		`[{"name":"FILTER","children":[],"extra_info":{"Expression":[]}}]`,
		`{"name":"FILTER"}`,
	} {
		if got, err := filters([]byte(plan)); err == nil {
			t.Errorf("%s: %q, want an error", plan, got)
		}
	}
}
