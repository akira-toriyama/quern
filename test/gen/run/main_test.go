package main

import (
	"bytes"
	"encoding/json/v2"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/test/gen"
)

// -print=sql writes the SQL of each case on a line of its own, so that the line
// of a case can be counted. A SQL with a line break in a text is a JSON string
// there, and a SQL with \n in a text, as a text of JSON can have, is as it is.
func TestRun_PrintSQL(t *testing.T) {
	// Of seed 1, case 1918 has \n, and 15 a line break.
	const from, n = 0, 2000
	var out, errs bytes.Buffer
	if code := run([]string{"-print=sql", "-from", "0", "-n", "2000"}, &out, &errs); code != 0 {
		t.Fatalf("exit %d: %s", code, errs.String())
	}
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) != n {
		t.Fatalf("%d lines, want %d", len(lines), n)
	}
	breaks, escapes := 0, 0
	for i, line := range lines {
		sql := gen.New(1, from+i).SQL()
		if strings.Contains(sql, "\n") {
			breaks++
		}
		if strings.Contains(sql, `\n`) {
			escapes++
		}
		got := line
		if strings.HasPrefix(line, `"`) {
			if err := json.Unmarshal([]byte(line), &got); err != nil {
				t.Errorf("case %d: %q: %v", from+i, line, err)
			}
		}
		if got != sql {
			t.Errorf("case %d: %q, want %q", from+i, line, sql)
		}
	}
	if breaks == 0 || escapes == 0 {
		t.Errorf("of the cases, %d SQL have a line break and %d have \\n; the test needs both", breaks, escapes)
	}
}

// -print alone writes each case with its input and its SQL, as before.
func TestRun_PrintCases(t *testing.T) {
	var out, errs bytes.Buffer
	if code := run([]string{"-from", "7", "-n", "1", "-print"}, &out, &errs); code != 0 {
		t.Fatalf("exit %d: %s", code, errs.String())
	}
	c := gen.New(1, 7)
	if want := "-- case 7, "; !strings.HasPrefix(out.String(), want) {
		t.Errorf("%q does not start with %q", out.String(), want)
	}
	if !strings.Contains(out.String(), c.Input()+"\n"+c.SQL()+"\n") {
		t.Errorf("%q does not have the input and the SQL of the case", out.String())
	}
}

// A value of -print has to follow =: a word after -print is no flag, and the
// flags after it would not be read.
func TestRun_RefusesWhatItCannotPrint(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"a word after -print", []string{"-print", "sql", "-n", "3"}, "give -print=sql"},
		{"another word", []string{"-n", "3", "cases"}, `"cases" is no flag`},
		{"another value", []string{"-print=json"}, "-print=sql the SQL alone"},
		{"a list", []string{"-queries", "list.json", "-print=sql"}, "-print"},
		{"the rules of a list", []string{"-queries", "list.json", "-rules"}, "-rules"},
	} {
		var out, errs bytes.Buffer
		if code := run(c.args, &out, &errs); code != 2 || out.Len() > 0 || !strings.Contains(errs.String(), c.want) {
			t.Errorf("%s: exit %d, %q, %q; want 2 and an error with %q", c.name, code, out.String(), errs.String(), c.want)
		}
	}
}

// Of a list, the program prints the first queries that stop in quern alone, as it
// prints the first that fail, unless -stops says how many. Of the cases, it prints
// none unless -stops says so.
func TestParse_StopsOfAList(t *testing.T) {
	for _, c := range []struct {
		args []string
		want int
	}{
		{[]string{"-queries", "list.json"}, listStops},
		{[]string{"-queries", "list.json", "-stops", "0"}, 0},
		{[]string{"-stops", "3", "-queries", "list.json"}, 3},
		{nil, 0},
		{[]string{"-stops", "5"}, 5},
	} {
		var errs bytes.Buffer
		o, ok := parse(c.args, &errs)
		if !ok || o.plan.Stops != c.want {
			t.Errorf("%q: %d stops, %t, %q; want %d", c.args, o.plan.Stops, ok, errs.String(), c.want)
		}
	}
}

// -zone goes with -queries: the queries of a list run in it, as the cases do. A
// zone that does not exist stops the program before it reads the list.
func TestRun_ZoneOfAList(t *testing.T) {
	var out, errs bytes.Buffer
	if code := run([]string{"-queries", "list.json", "-zone", "Nowhere/Else"}, &out, &errs); code != 2 || !strings.Contains(errs.String(), `no time zone "Nowhere/Else"`) {
		t.Errorf("exit %d, %q, %q; want 2 and an error about the zone", code, out.String(), errs.String())
	}
	errs.Reset()
	if o, ok := parse([]string{"-queries", "list.json", "-zone", "UTC"}, &errs); !ok || o.plan.Zone != "UTC" {
		t.Errorf("-zone UTC: zone %q, %t, %q; want UTC", o.plan.Zone, ok, errs.String())
	}
}

// -rules asks Run for the rule of each case that a listed difference lets stop.
// The program does not ask for it otherwise, so that the report stays as it was.
func TestParse_Rules(t *testing.T) {
	for _, c := range []struct {
		args []string
		want bool
	}{
		{nil, false},
		{[]string{"-rules"}, true},
		{[]string{"-n", "10", "-rules=false"}, false},
	} {
		var errs bytes.Buffer
		if o, ok := parse(c.args, &errs); !ok || o.plan.Rules != c.want {
			t.Errorf("%q: rules %t, %t, %q; want %t", c.args, o.plan.Rules, ok, errs.String(), c.want)
		}
	}
}
