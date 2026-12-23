package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"regexp"
	"strings"

	"github.com/akira-toriyama/quern/test/slt"
)

// oneRow is the input of a query that reads no table. quern requires a FROM, so
// the query gets one, and it has to give one row.
const oneRow = `[{"one":1}]`

var plainName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// rewrite returns the SQL of c with stdin in the place of its tables, and the
// input that goes with it. why is the reason if there is none.
func rewrite(c *candidate) (sql string, input jsontext.Value, why string) {
	if len(c.tables) == 0 {
		if !c.bare || strings.Contains(c.sql, "--") {
			return "", nil, "no table, and more than a select list"
		}
		return trimEnd(c.sql) + " FROM stdin", jsontext.Value(oneRow), ""
	}
	if c.withoutFrom {
		return "", nil, "only a subquery has a from"
	}

	names := map[string]string{}
	var tables []slt.Table
	for _, t := range c.tables {
		d := c.dumps[tableKey(t)]
		if d.why != "" {
			return "", nil, d.why
		}
		name := t.path[len(t.path)-1]
		switch key, seen := names[strings.ToLower(name)]; {
		case !seen:
			names[strings.ToLower(name)] = tableKey(t)
			tables = append(tables, slt.Table{Name: name, Rows: d.rows})
		case key != tableKey(t):
			return "", nil, "two tables of one name in two schemas"
		}
	}

	var b strings.Builder
	at := 0
	for _, t := range c.tables {
		b.WriteString(c.sql[at:t.at])
		at = t.at + t.length
		name := t.path[len(t.path)-1]
		if !plainName.MatchString(name) || strings.HasSuffix(c.sql[t.at:at], `"`) {
			name = slt.Quote(name)
		}
		switch {
		case len(tables) > 1:
			b.WriteString("stdin." + name)
		case !t.aliased && c.qualifiers[strings.ToLower(t.path[len(t.path)-1])]:
			b.WriteString("stdin AS " + name)
		default:
			b.WriteString("stdin")
		}
	}
	b.WriteString(c.sql[at:])
	sql = trimEnd(b.String())
	if len(tables) == 1 {
		return sql, tables[0].Rows, ""
	}
	input, err := json.Marshal(slt.Tables(tables))
	if err != nil {
		return "", nil, "the tables cannot be written as JSON"
	}
	return sql, input, ""
}

func trimEnd(sql string) string { return strings.TrimRight(sql, "; \t\n") }
