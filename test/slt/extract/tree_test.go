//go:build parity

package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/test/slt"
)

// The trees come from DuckDB, so a new version of it that names something in
// another way shows here.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestReadTree(t *testing.T) {
	cases := []struct{ sql, want string }{
		// The stages of docs/design.md.
		{"select a, * exclude (b) from t where a = 1 and b is not true order by a limit 3", "1"},
		{"select s.f[1], a in (1, 2), a is distinct from b, a not like 'x' escape '!', b ilike 'y' from t", "1"},
		{"select coalesce(a, 'x'), 'x' = any(l), list_contains(l, 'x'), len(l) from t", "1"},
		{"select a::date, cast(a as varchar), try_cast(a as timestamptz), strptime(a, '%Y') from t", "1"},
		{"select count(*), count(distinct a), sum(b) filter (where b > 1) from t group by all having min(b) = 1", "2"},
		{"select median(a), arg_max(a, b), count_if(a) from t", "2"},
		{"select distinct a from t", "2"},
		{"select a from t order by all", "2"},
		{"select a, x from t, unnest(l) u(x)", "3"},
		{"select a, x from t left join unnest(t.l) u(x) on true", "3"},
		{"with q as (select a from t) select * from q", "3"},
		{"select * from (select a from t)", "3"},
		{"select exists (select 1 from unnest(l) u(x) where x = 1) from t", "3"},
		{"select [x for x in l if x = 1], list_filter(l, lambda x: x = 1), j->>'a', j->'a' from t", "3"},
		{"select list_sort(l), list_distinct(l), array_to_string(l, ','), json_keys(j), json_type(j), json_extract_string(j, '$.a') from t", "3"},
		{"select case when a then 1 end, upper(b), regexp_matches(b, 'x'), nullif(a, b), split_part(b, ',', 1) from t", "4"},
		{"select d + interval 1 day, d + interval '1 day', extract(year from d) from t", "4 [arithmetic]"},
		{"select * from t join u using (a)", "5"},
		{"select * from t where a in (select a from u)", "5"},
		{"select distinct on (a) a, b from t", "5"},
		{"select row_number() over (partition by a order by b) from t", "5"},
		// What the documents show, and no stage has.
		{"select a from t where a between 1 and 2", "1 [between]"},
		{"select a::double, date '2026-12-16' from t", "1 [a type in front of a string cast to another type]"},
		{"select a + 1, l[1:2], round(b), [a] from t", "4 [arithmetic list literal number function slice]"},
		{"select (select max(a) from t)", "3 [subquery over a table]"},
		// What is not in the range.
		{"select stddev(a) from t", "the function stddev"},
		{"select a from t union select a from u", "union, except or intersect"},
		{"select * from range(3)", "the table function range"},
		{"select * from (values (1)) v(a)", "values in from"},
		{"select a::blob from t", "a cast to blob"},
		{"select rank() over () from t", "the window function rank"},
		{"select * replace (1 as a) from t", "star that has replace_list"},
		{"select columns('a') from t", "star that has columns"},
		{"select a from t limit 10%", "limit with a percentage"},
		{"select now() from t", "a value that changes: now"},
		{"select current_date from t", "a value that changes: current_date"},
		{"select a from t group by rollup (a)", "grouping sets"},
		{"select * from t semi join u using (a)", "semi join"},
		{"select a from t qualify row_number() over () = 1", "select_node that has qualify"},
		{"select a from t tablesample 10%", "base_table that has sample"},
		{"with q as materialized (select a from t) select * from q", "a materialized with"},
		{"from 'a.csv'", "a file in from"},
		{"select list_transform(l, x -> x) from t", "a lambda with ->"},
		{"select a from t order by columns('a')", "star that has expr"},
		{"select 3 > any(l) from t", "any (…) with another operator than ="},
		{"select 3 = all(l) from t", "any (…) with another operator than ="},
		{"select a > any (select a from u) from t", "any (…) with another operator than ="},
		{"select x'41' from t", "a literal of the kind hex"},
		{"select null, true, 1, 1.5, 'x', $$x$$ from t", "1"},
	}
	db, err := slt.Find(t.Context(), "../../..")
	if err != nil {
		t.Fatal(err)
	}
	queries := make([]string, len(cases))
	for i, c := range cases {
		queries[i] = c.sql
	}
	trees, err := parseAll(t.Context(), db, t.TempDir(), queries)
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range cases {
		if trees[i].Error || len(trees[i].Statements) != 1 {
			t.Errorf("%s\nDuckDB does not parse it", c.sql)
			continue
		}
		u := readTree(trees[i].Statements[0], c.sql)
		got := u.outside
		if got == "" {
			got = fmt.Sprint(u.stage)
			if len(u.gaps) > 0 {
				got += fmt.Sprintf(" %v", u.gaps)
			}
		}
		if got != c.want {
			t.Errorf("%s\nreadTree = %s\nwant       %s", c.sql, got, c.want)
		}
	}
}

// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestReadTree_FindsTheTables(t *testing.T) {
	db, err := slt.Find(t.Context(), "../../..")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ sql, want string }{
		{"select é, a.x from Main . \"T t\" as a, b c where d in (select d from e)", `Main . "T t"+, b+, e`},
		{"with t as (select * from t) select * from t join main.t using (a)", "t, main.t"},
		{"with a as (select 1 as x), b as (select x from a, c) select x from b, a", "c"},
	}
	queries := make([]string, len(cases))
	for i, c := range cases {
		queries[i] = c.sql
	}
	trees, err := parseAll(t.Context(), db, t.TempDir(), queries)
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range cases {
		u := readTree(trees[i].Statements[0], c.sql)
		var got []string
		for _, table := range u.tables {
			name := c.sql[table.at : table.at+table.length]
			if table.aliased {
				name += "+"
			}
			got = append(got, name)
		}
		if strings.Join(got, ", ") != c.want {
			t.Errorf("%s\ntables = %s %s\nwant     %s", c.sql, strings.Join(got, ", "), u.outside, c.want)
		}
	}
}
