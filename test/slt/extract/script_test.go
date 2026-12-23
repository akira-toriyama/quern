package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// show writes a script as one line for each record.
func show(s script) []string {
	var out []string
	for _, r := range s.records {
		line := fmt.Sprintf("%d %s", r.line, r.sql)
		if r.fails {
			line += " | fails"
		}
		if r.skip != "" {
			line += " | " + r.skip
		}
		out = append(out, line)
	}
	if s.stop != "" {
		out = append(out, "stop: "+s.stop)
	}
	return out
}

func TestParseScript(t *testing.T) {
	cases := []struct {
		name, text string
		want       []string
	}{
		{
			name: "statements, queries and errors",
			text: "# a comment\n\nstatement ok\nCREATE TABLE t (a INTEGER)\n\nquery I rowsort\nSELECT a\nFROM t\n----\n1\n2\n\nstatement error con1\nSELECT b FROM t\n----\nBinder Error\n",
			want: []string{"4 CREATE TABLE t (a INTEGER)", "7 SELECT a\nFROM t", "14 SELECT b FROM t | fails"},
		},
		{
			name: "a result that looks like a directive",
			text: "query I\nSELECT 'halt'\n----\nhalt\n\nquery I\nSELECT 2\n----\n2\n",
			want: []string{"2 SELECT 'halt'", "7 SELECT 2"},
		},
		{
			name: "a comment ends the SQL",
			text: "statement ok\nSELECT 1\n# not SQL\n\nstatement ok\nSELECT 2\n# not SQL\nstatement ok\nSELECT 3\n",
			want: []string{"2 SELECT 1", "6 SELECT 2", "9 SELECT 3"},
		},
		{
			name: "loops in loops",
			text: "loop i 0 2\n\nforeach t,n a,1 b,2\n\nstatement ok\nSELECT ${i}, {t}, {n}\n\nendloop\n\nendloop\n\nstatement ok\nSELECT 'after'\n",
			want: []string{"6 SELECT 0, a, 1", "6 SELECT 0, b, 2", "6 SELECT 1, a, 1", "6 SELECT 1, b, 2", "13 SELECT 'after'"},
		},
		{
			name: "a list of types and an operator in a foreach",
			text: "foreach t <signed> <\n\nstatement ok\nSELECT {t}\n\nendloop\n",
			want: []string{"4 SELECT tinyint", "4 SELECT smallint", "4 SELECT integer", "4 SELECT bigint", "4 SELECT hugeint", "4 SELECT <"},
		},
		{
			name: "a condition covers the next record only",
			text: "onlyif i=1\nstatement ok\nSELECT 1\n\nstatement ok\nSELECT 2\n",
			want: []string{"3 SELECT 1 | it is under a skipif or an onlyif", "6 SELECT 2"},
		},
		{
			name: "mode skip",
			text: "mode skip\n\nstatement ok\nSELECT 1\n\nmode unskip\n\nstatement ok\nSELECT 2\n",
			want: []string{"4 SELECT 1 | it is under mode skip", "9 SELECT 2"},
		},
		{
			name: "a file that needs an extension",
			text: "require json\n\nstatement ok\nSELECT 1\n\nrequire parquet\n\nstatement ok\nSELECT 2\n",
			want: []string{"4 SELECT 1", "stop: line 6: require parquet"},
		},
		{
			name: "a stop inside of a loop",
			text: "loop i 0 2\n\nstatement ok\nSELECT {i}\n\nhalt\n\nendloop\n\nstatement ok\nSELECT 2\n",
			want: []string{"4 SELECT 0", "stop: line 6: halt"},
		},
		{
			name: "a database from a file",
			text: "load {TEST_DIR}/a.db\n\nstatement ok\nSELECT 1\n\nload {TEST_DIR}/b.db\n",
			want: []string{"4 SELECT 1", "stop: line 6: load"},
		},
		{
			name: "a directive that is not known",
			text: "dance 1\n",
			want: []string{"stop: line 1: the directive dance"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := show(parseScript(c.text)); !slices.Equal(got, c.want) {
				t.Errorf("parseScript =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(c.want, "\n"))
			}
		})
	}
}

func TestParseScript_RunsALongLoopInPart(t *testing.T) {
	s := parseScript("loop i 0 100000\n\nstatement ok\nSELECT {i}\n\nendloop\n")
	if len(s.records) != maxLoop {
		t.Errorf("a long loop gave %d records, want %d", len(s.records), maxLoop)
	}
}
