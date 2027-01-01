package bind

import (
	"errors"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
)

// The arrows are the calls that DuckDB makes of them, and what they make is a
// JSON: a type of its own, which is no column that mixes types.
func TestBind_Arrows(t *testing.T) {
	cases := []struct {
		name string
		sql  string
		want string
	}{
		{"the two arrows", "select meta->'k' as a, meta->>'k' as b from stdin", "a=->(meta#4, 'k'):JSON, b=->>(meta#4, 'k'):VARCHAR"},
		{"the functions", "select json_extract(meta, 'k') as a, to_json(meta) as b, to_json(id) as c from stdin",
			"a=json_extract(meta#4, 'k'):JSON, b=to_json(meta#4):JSON, c=to_json(id#0):JSON"},
		{"a chain", "select meta->'labels'->>0 as a from stdin", "a=->>(->(meta#4, 'labels'), 0:BIGINT):VARCHAR"},
		{"a path with a star is a list", "select meta->'$.labels[*]' as a, meta->>'$.labels[*]' as b from stdin",
			"a=->(meta#4, '$.labels[*]'):JSON[], b=->>(meta#4, '$.labels[*]'):VARCHAR[]"},
		{"the text of a JSON", "select (meta->'k')::varchar as a, try_cast(to_json(tags) as varchar) as b from stdin",
			"a=->(meta#4, 'k')::VARCHAR:VARCHAR, b=try(to_json(tags#1)::VARCHAR):VARCHAR"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			q, _, err := bindSQL(t, c.sql, shop)
			if err != nil {
				t.Fatalf("Bind(%q): %v", c.sql, err)
			}
			if got := dump(q); got != c.want {
				t.Errorf("Bind(%q)\n got %s\nwant %s", c.sql, got, c.want)
			}
		})
	}
}

// A query does with a JSON that it made only what has the answer of DuckDB
// (the top of document.go). DuckDB 2.0.1 runs every query here, and gives the
// rows of quern for those of the first list (testdata/parity/json.json).
func TestBind_UsesOfAJSON(t *testing.T) {
	runs := []string{
		"select meta->'k', to_json(meta), json_extract(tags, '$') from stdin",
		"select id from stdin where (meta->'k') is null or (to_json(tags)) is not null",
		"select meta->'labels'->0, json_keys(to_json(meta)), json_type(meta->'k'), json_extract_string(to_json(u), 'k'), to_json(meta->'k') from stdin",
		"select e.key, e.value->>'k' from stdin, json_each(to_json(steps)) as e",
		"select (meta->'k')::varchar, cast(to_json(meta) as varchar), try_cast(meta->'k' as varchar) from stdin",
		"select coalesce(meta->'k', to_json(id)), coalesce(meta->'k', null) from stdin",
		"select list(meta->'k'), first(meta->'k'), last(to_json(tags)), any_value(meta->'k'), count(meta->'k'), arg_max(meta->'k', id), arg_min(to_json(u), id) from stdin",
		"select len(meta->'$.labels[*]'), (meta->'$.labels[*]')[1], (meta->'$.labels[*]')[1:2], list_extract(meta->'$.labels[*]', 1), unnest(meta->'$.labels[*]') from stdin",
		"select list_transform(meta->'$.labels[*]', lambda x: x->>'$'), list_filter(meta->'$.labels[*]', lambda x: (x) is not null), [to_json(x) for x in tags] from stdin",
		"select j->>'k' from (select to_json(meta) as j from stdin) as q where (j) is not null",
		"with d as (select meta->'k' as k from stdin) select k, to_json(d) from d",
		"select meta->'k' as k from stdin order by meta->>'k'",
	}
	for _, sql := range runs {
		t.Run(sql, func(t *testing.T) {
			if _, _, err := bindSQL(t, sql, shop); err != nil {
				t.Errorf("Bind(%q): %v", sql, err)
			}
		})
	}

	stops := []struct{ sql, message string }{
		{"select id from stdin where «(meta->'k') = 1»", "quern cannot compare a JSON"},
		{"select id from stdin where «(meta->'k') <> (meta->'k')»", "quern cannot compare a JSON"},
		{"select id from stdin where «(meta->'k') in (1, 2)»", "quern cannot compare a JSON"},
		{"select id from stdin where «(to_json(id)) like 'a%'»", "quern cannot compare a JSON"},
		{"select id from stdin where «id = any(meta->'$.labels[*]')»", "quern cannot compare a JSON"},
		// x in list is list_contains(list, x), and its errors say so.
		{"select id from stdin where «to_json(id)» in tags", "quern cannot give a JSON to list_contains"},
		{"select meta->'k' as k from stdin where «k = 1»", "quern cannot compare a JSON"},
		{"select id from stdin order by «meta->'k'»", "quern cannot sort by a JSON"},
		{"select meta->'k' as k from stdin order by «k»", "quern cannot sort by a JSON"},
		{"select meta->'k' from stdin order by «1»", "quern cannot sort by a JSON"},
		{"select meta->'k' from stdin order by «all»", "quern cannot sort by every column (ORDER BY ALL), of which one is a JSON"},
		{"select «meta->'k'», count(*) from stdin group by all", "quern cannot group by a JSON"},
		{"select count(*) from stdin group by «to_json(id)»", "quern cannot group by a JSON"},
		{"select distinct «meta->'k'» from stdin", "quern cannot tell apart rows by a JSON"},
		{"select distinct «q» from (select to_json(meta) as j from stdin) as q", "quern cannot tell apart rows by a value that holds a JSON"},
		{"select count(distinct «meta->'k'») from stdin", "quern cannot tell apart the values of a JSON (DISTINCT)"},
		{"select list(id order by «meta->'k'») from stdin", "quern cannot sort by a JSON"},
		{"select min(«meta->'k'») from stdin", "quern cannot give a JSON to min"},
		{"select arg_max(id, «meta->'k'») from stdin", "quern cannot give a JSON to arg_max"},
		{"select sum(«meta->'k'») from stdin", "quern cannot give a JSON to sum"},
		{"select «(meta->'k')::bigint» from stdin", "quern cannot convert a JSON to BIGINT"},
		{"select «try_cast(meta->'k' as double)» from stdin", "quern cannot convert a JSON to DOUBLE"},
		{"select id from stdin where «meta->'k'»", "quern cannot read a JSON as a BOOLEAN"},
		{"select id from stdin where («meta->'k'») and id = 'a'", "quern cannot read a JSON as a BOOLEAN"},
		{"select id from stdin where not («meta->'k'»)", "quern cannot read a JSON as a BOOLEAN"},
		{"select count(*) filter (where «meta->'k'») from stdin", "quern cannot read a JSON as a BOOLEAN"},
		{"select list_filter(tags, lambda x: «to_json(x)») from stdin", ""},
		{"select upper(«meta->'k'»), id from stdin", "quern cannot give a JSON to upper"},
		{"select len(«to_json(tags)») from stdin", "quern cannot give a JSON to len"},
		{"select list_sort(«meta->'$.labels[*]'») from stdin", "quern cannot give a value that holds a JSON to list_sort"},
		{"select list_contains(«meta->'$.labels[*]'», 'a') from stdin", "quern cannot give a value that holds a JSON to list_contains"},
		{"select to_json(meta).«k» from stdin", "quern cannot read a key of a JSON after a dot"},
		{"select j.«k» from (select to_json(meta) as j from stdin) as q", "quern cannot read a key of a JSON after a dot"},
		{"select q.j.«k» from (select to_json(meta) as j from stdin) as q", "quern cannot read a key of a JSON after a dot"},
		{"select list_transform(json_extract(meta, '$.labels[*]'), lambda x: x.«k») from stdin", "quern cannot read a key of a JSON after a dot"},
		{"select to_json(tags)[«1»] from stdin", "quern cannot read an element of a JSON with [n]"},
		{"select to_json(tags)[«len(id)»] from stdin", "quern cannot read an element of a JSON with [n]"},
		{"select to_json(meta)[«'k'»] from stdin", "quern cannot read a key of a JSON between brackets"},
		{"select «to_json(tags)[1:2]» from stdin", "quern cannot take a part of a JSON with [a:b]"},
		{"select meta->(«meta->'k'») from stdin", "quern cannot read a key or a path from a JSON"},
		{"select «coalesce(meta->'k', 'x')» from stdin", "quern cannot mix JSON and VARCHAR in coalesce"},
		{"select «coalesce(id, to_json(id))» from stdin", "quern cannot mix VARCHAR and JSON in coalesce"},
		{"select id from (select id, to_json(meta) as j from stdin) as q, json_each(«q») as e", "quern cannot open an object that holds a JSON"},
	}
	for _, c := range stops {
		t.Run(c.sql, func(t *testing.T) {
			sql := unmarked(c.sql)
			_, _, err := bindSQL(t, sql, shop)
			if err == nil {
				t.Fatalf("Bind(%q) gives no error", sql)
			}
			failed, ok := errors.AsType[*diag.Error](err)
			if !ok || failed.Kind != diag.UnsupportedSyntax {
				t.Fatalf("Bind(%q): %v, want unsupported-syntax", sql, err)
			}
			if c.message == "" {
				return
			}
			if !strings.HasPrefix(failed.Message, c.message) {
				t.Errorf("Bind(%q): the message is %q, want it to start with %q", sql, failed.Message, c.message)
			}
			before, rest, _ := strings.Cut(c.sql, "«")
			marked, _, _ := strings.Cut(rest, "»")
			if want := (diag.Span{Offset: len(before), Length: len(marked)}); failed.Span == nil || *failed.Span != want {
				t.Errorf("Bind(%q): the span is %+v, want %+v", sql, failed.Span, want)
			}
		})
	}
}
