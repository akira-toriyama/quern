package parse

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
)

func TestParse_Columns(t *testing.T) {
	type col struct {
		name   string
		quoted bool
		span   diag.Span
	}
	cases := []struct {
		name      string
		sql       string
		want      []col
		wantTable string
		wantSpan  diag.Span
	}{
		{
			name:      "two columns",
			sql:       "select id, lane from stdin",
			want:      []col{{name: "id", span: diag.Span{Offset: 7, Length: 2}}, {name: "lane", span: diag.Span{Offset: 11, Length: 4}}},
			wantTable: "stdin",
			wantSpan:  diag.Span{Offset: 0, Length: 26},
		},
		{
			name:      "keywords in any case, a semicolon and space around",
			sql:       "  SeLeCt id\n\tFROM stdin ;  ",
			want:      []col{{name: "id", span: diag.Span{Offset: 9, Length: 2}}},
			wantTable: "stdin",
			wantSpan:  diag.Span{Offset: 2, Length: 21},
		},
		{
			name: "quoted names keep spaces, quotes and keywords",
			sql:  `select "my col", "a""b", "from" from stdin`,
			want: []col{
				{name: "my col", quoted: true, span: diag.Span{Offset: 7, Length: 8}},
				{name: `a"b`, quoted: true, span: diag.Span{Offset: 17, Length: 6}},
				{name: "from", quoted: true, span: diag.Span{Offset: 25, Length: 6}},
			},
			wantTable: "stdin",
			wantSpan:  diag.Span{Offset: 0, Length: 42},
		},
		{
			name:      "a span counts bytes, not characters",
			sql:       "select 件名, id from stdin",
			want:      []col{{name: "件名", span: diag.Span{Offset: 7, Length: 6}}, {name: "id", span: diag.Span{Offset: 15, Length: 2}}},
			wantTable: "stdin",
			wantSpan:  diag.Span{Offset: 0, Length: 28},
		},
		{
			name:      "the case of a name is kept",
			sql:       "select ID from STDIN",
			want:      []col{{name: "ID", span: diag.Span{Offset: 7, Length: 2}}},
			wantTable: "STDIN",
			wantSpan:  diag.Span{Offset: 0, Length: 20},
		},
		{
			name:      "a keyword that is not reserved is a name",
			sql:       "select type, position from stdin",
			want:      []col{{name: "type", span: diag.Span{Offset: 7, Length: 4}}, {name: "position", span: diag.Span{Offset: 13, Length: 8}}},
			wantTable: "stdin",
			wantSpan:  diag.Span{Offset: 0, Length: 32},
		},
		{
			// Which tables exist is the binder's question.
			name:      "any table name parses",
			sql:       "select id from tasks",
			want:      []col{{name: "id", span: diag.Span{Offset: 7, Length: 2}}},
			wantTable: "tasks",
			wantSpan:  diag.Span{Offset: 0, Length: 20},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			q, err := Parse(c.sql)
			if err != nil {
				t.Fatalf("Parse(%q): %v", c.sql, err)
			}
			if q.Text != c.sql {
				t.Errorf("Text = %q, want the SQL as given", q.Text)
			}
			if q.Span != c.wantSpan {
				t.Errorf("Span = %+v, want %+v", q.Span, c.wantSpan)
			}
			if q.From == nil || q.From.Name.Name != c.wantTable {
				t.Fatalf("From = %+v, want table %q", q.From, c.wantTable)
			}
			if len(q.Select) != len(c.want) {
				t.Fatalf("select list has %d items, want %d", len(q.Select), len(c.want))
			}
			for i, w := range c.want {
				ref, ok := q.Select[i].Expr.(*ast.ColumnRef)
				if !ok || len(ref.Path) != 1 {
					t.Fatalf("item %d = %#v, want a one-part column", i, q.Select[i].Expr)
				}
				got := ref.Path[0]
				if got.Name != w.name || got.Quoted != w.quoted || got.Span != w.span || ref.Pos() != w.span {
					t.Errorf("item %d = %+v (node span %+v), want %+v", i, got, ref.Pos(), w)
				}
			}
		})
	}
}

func TestParse_Star(t *testing.T) {
	q, err := Parse("select * from stdin")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(q.Select) != 1 {
		t.Fatalf("select list has %d items, want 1", len(q.Select))
	}
	star, ok := q.Select[0].Expr.(*ast.Star)
	if !ok {
		t.Fatalf("item = %#v, want a Star", q.Select[0].Expr)
	}
	if star.Table != nil || star.Span != (diag.Span{Offset: 7, Length: 1}) {
		t.Errorf("star = %+v, want an unqualified star at {7 1}", star)
	}
}

// The trees of these queries are the ones that json_serialize_sql gives in
// DuckDB 2.0.1. dump explains the notation.
func TestParse_Trees(t *testing.T) {
	cases := []struct {
		name string
		sql  string
		want string
	}{
		{"qualified columns", "select stdin.id, stdin.facet.w from stdin", "select stdin.id, stdin.facet.w | from stdin"},
		{"a lambda", "select list_filter(repos, lambda x: x = 'x' or x is null), list_transform(meta.a, LAMBDA \"X\", i: i) from stdin where len(list_filter(a, lambda e: list_filter(e, lambda f: f)[1])) > 0", "select (call list_filter repos (lambda x: (or (= x 'x') (null? x)))), (call list_transform meta.a (lambda X i: i)) | from stdin | where (> (call len (call list_filter a (lambda e: (index (call list_filter e (lambda f: f)) 1)))) 0)"},
		{"a lambda with a comma after its names", "select list_filter(a, lambda x, i, : i > 1) from stdin", "select (call list_filter a (lambda x i: (> i 1))) | from stdin"},
		{"a lambda whose parameter is a keyword", "select list_filter(a, lambda between: between > 1) from stdin", "select (call list_filter a (lambda between: (> between 1))) | from stdin"},
		{"a list comprehension", "select [x.name for x in labels], [e for E in meta.a if e is not null] from stdin where len([y for y in a if y = 1 or y = 2]) > 0", "select (each x in labels: x.name), (each E in meta.a if (not-null? e): e) | from stdin | where (> (call len (each y in a if (or (= y 1) (= y 2)): y)) 0)"},
		{"a list comprehension with the place of an element", "select [i for x, i in a if x in ('a', 'b')], [x for x, i, in a] from stdin", "select (each x i in a if (in x 'a' 'b'): i), (each x i in a: x) | from stdin"},
		{"a list comprehension in another one, and an element of one", `select [[y for y in x.b if y > x.n][1] for x in a], ([x for 'an x' in a])[1].b from stdin`, `select (each x in a: (index (each y in x.b if (> y x.n): y) 1)), (field (index (each "an x" in a: x) 1) b) | from stdin`},
		{"a list comprehension after IN", "select 'web' in [l.name for l in labels], 1 not in [x for x in a if x > 0] from stdin", "select (in-list 'web' (each l in labels: l.name)), (not-in-list 1 (each x in a if (> x 0): x)) | from stdin"},
		{"a cast after IN without parentheses", "select lane not in facet.w::varchar, 'a' in try_cast(b as varchar) from stdin", "select (not-in-list lane (cast varchar facet.w)), (in-list 'a' (try-cast varchar b)) | from stdin"},
		{"a value after IN without parentheses, which the binder stops but at a NULL", "select n in 5, n not in -1, n in true, n in null from stdin", "select (in-list n 5), (not-in-list n (neg 1)), (in-list n true), (in-list n null) | from stdin"},
		{"a list comprehension whose name is a keyword", "select [between for between in a if between] from stdin", "select (each between in a if between: between) | from stdin"},
		{"a list comprehension that starts WHERE right after the select list", "from stdin select id where [x for x in a] = a", "select id | from stdin | where (= (each x in a: x) a)"},
		{"a list comprehension that starts WHERE after a trailing comma", "from stdin select id, where [x for x in a] = a", "select id | from stdin | where (= (each x in a: x) a)"},
		{"a list comprehension that starts HAVING right after the select list", "from stdin select count(*) as c having [x for x in list(a)] = list(a)", "select (call count *) as c | from stdin | having (= (each x in (call list a): x) (call list a))"},
		{"a list comprehension that starts HAVING after a trailing comma of GROUP BY", "from stdin select a group by a, having [x for x in a] = a", "select a | from stdin | group a | having (= (each x in a: x) a)"},
		{"a list comprehension that starts WHERE in a query in FROM", "from (from stdin select id where [x for x in a] = a) select id", "select id | from [ select id | from stdin | where (= (each x in a: x) a) ]"},
		{"stars", "select *, t.*, id from stdin t", "select *, t.*, id | from stdin as t"},
		{"stars with columns left out", `select * exclude (id, "a b", facet.w,), t.* exclude lane, * except (id), * except 'a b' from stdin t`, `select (* without id "a b" facet.w), (t.* without lane), (* without id), (* without "a b") | from stdin as t`},
		// DuckDB refuses this one. An input can have both keys, so the binder decides.
		{"two spellings of a column left out", "select * exclude (id, ID) from stdin", "select (* without id ID) | from stdin"},
		{"aliases", `select id as x, id y, id "Z z", id as select, id as 'a b', k: id from stdin as t`, `select id as x, id as y, id as "Z z", id as select, id as "a b", id as k | from stdin as t`},
		{"a word that may be an alias only after as", "select id as day from stdin", "select id as day | from stdin"},
		{"all is the default", "select all id from stdin", "select id | from stdin"},
		{"distinct", "select distinct id, lane from stdin", "select distinct id, lane | from stdin"},
		{"an unnest after the table", "select id, tag from stdin, unnest(stdin.tags) as t(tag)", "select id, tag | from stdin | unnest stdin.tags as t (tag)"},
		{"an unnest without as, a column or an alias", "from stdin s, unnest(s.tags) t, unnest(n)", "select * | from stdin as s | unnest s.tags as t | unnest n"},
		{"the joins of an unnest", "from stdin cross join unnest(a) join unnest(b) on true inner join unnest(c) c on true", "select * | from stdin | unnest a | unnest b | unnest c as c"},
		{"an unnest that keeps the rows without elements", `from stdin left join unnest(a) "x y"(z, w) on true left outer join unnest(b) on TRUE`, `select * | from stdin | left unnest a as "x y" (z.w) | left unnest b`},
		{"lateral in front of an unnest", "from stdin, lateral unnest(a) x cross join lateral unnest(x.b) left join lateral unnest(c) on true", "select * | from stdin | unnest a as x | unnest x.b | left unnest c"},
		{"an unnest of an expression", "from stdin, unnest(coalesce(a, b)[1]) where x", "select * | from stdin | unnest (index (call coalesce a b) 1) | where x"},
		{"an unnest in the select list", "select id, unnest(tags) as tag, upper(unnest(a.b)) from stdin", "select id, (call unnest tags) as tag, (call upper (call unnest a.b)) | from stdin"},
		{"a json_each after the table", "select id, key, value from stdin, json_each(deps)", "select id, key, value | from stdin | each deps"},
		{"a json_each with an alias and names of its columns", "from stdin s, JSON_EACH(s.deps) as d(k, v, t)", "select * | from stdin as s | each s.deps as d (k.v.t)"},
		{"the joins of a json_each", "from stdin cross join json_each(a) join json_each(b) x on true left join lateral json_each(x.value) y on true, lateral json_each(stdin)",
			"select * | from stdin | each a | each b as x | left each x.value as y | each stdin"},
		{"a json_each beside an unnest", "from stdin, unnest(tags) as t(tag), json_each(meta) m", "select * | from stdin | unnest tags as t (tag) | each meta as m"},
		{"a json_each of the row around a query", "select (select count(*) from json_each(deps) where value > 1) from stdin", "select [ select (call count *) | each deps | where (> value 1) ] | from stdin"},
		{"a column called json_each", "select json_each from stdin, unnest(json_each) as u", "select json_each | from stdin | unnest json_each as u"},
		{"distinct star", "select distinct * from stdin order by 1", "select distinct * | from stdin | order 1"},
		{"a trailing comma", "select id, lane, from stdin, where lane in ('a',) order by id,", "select id, lane | from stdin | where (in lane 'a') | order id"},
		{"from first", "from stdin select id where n = 1", "select id | from stdin | where (= n 1)"},
		{"from alone", "from stdin where n = 1", "select * | from stdin | where (= n 1)"},
		{"no from", "select id where n = 1", "select id | where (= n 1)"},
		{"another table", "select id from tasks", "select id | from tasks"},
		{"a place in the input", `select stdin.id from stdin.data."a-b".select t where n = 1`, `select stdin.id | from stdin.data."a-b".select as t | where (= n 1)`},
		{"names in backticks", "select `a b` from stdin", `select "a b" | from stdin`},
		{"comments", "select id -- one\n/* two /* three */ */ from stdin", "select id | from stdin"},
		{"semicolons around", ";; select id from stdin ; ;", "select id | from stdin"},

		{"numbers", "select 1, 1.5, .5, 1., 1e3, 1.5e-3, 1_000 from stdin", "select 1, 1.5, .5, 1., 1e3, 1.5e-3, 1_000 | from stdin"},
		{"strings", "select 'it''s', '', $$it's$$, $q$a$$b$q$, n'x' from stdin", "select 'it's', '', 'it's', 'a$$b', 'x' | from stdin"},
		{"constants", "select true, FALSE, null, NULL from stdin", "select true, false, null, null | from stdin"},
		{"constants after a dot are names", "select facet.true, facet.null from stdin", "select facet.true, facet.null | from stdin"},
		{"signs", "select -1, - 1, - -n from stdin", "select (neg 1), (neg 1), (neg (neg n)) | from stdin"},

		{"comparisons", "from stdin where a = 1 and b == 1 and c != 1 and d <> 1", "select * | from stdin | where (and (and (and (= a 1) (= b 1)) (!= c 1)) (!= d 1))"},
		{"orders", "from stdin where a < 1 and b <= 1 and c > 1 and d >= 1", "select * | from stdin | where (and (and (and (< a 1) (<= b 1)) (> c 1)) (>= d 1))"},
		{"a sign right after an operator", "from stdin where a=-1 and b>-1", "select * | from stdin | where (and (= a (neg 1)) (> b (neg 1)))"},
		{"and binds tighter than or", "from stdin where a or b and c or d", "select * | from stdin | where (or (or a (and b c)) d)"},
		{"parentheses", "from stdin where (a or b) and not (c or d)", "select * | from stdin | where (and (or a b) (not (or c d)))"},
		{"not binds looser than =", "from stdin where not a = b and c", "select * | from stdin | where (and (not (= a b)) c)"},
		{"not not", "from stdin where not not a", "select * | from stdin | where (not (not a))"},
		{"not in front of not null", "from stdin where not not null", "select * | from stdin | where (not (not null))"},
		// DuckDB reads these as calls too, and has no such function.
		{"not in front of a call of isnull", "from stdin where not isnull(a)", "select * | from stdin | where (not (call isnull a))"},
		{"distinct and any in front of a call of notnull", "select count(distinct notnull(a)) from stdin where b = any notnull(c)", "select (call count distinct (call notnull a)) | from stdin | where (=any b (call notnull c))"},
		// BETWEEN and ESCAPE can be a column too, which NOT, ALL, DISTINCT and ANY
		// stand in front of.
		{"not, all, distinct and any in front of between and escape", "select count(all between), count(distinct escape), (not escape) from stdin where not between and a = any escape",
			"select (call count between), (call count distinct escape), (not escape) | from stdin | where (and (not between) (=any a escape))"},
		// NOT in front of between is no NOT BETWEEN where nothing follows between.
		{"not in front of not and between", "select count(distinct not between) from stdin where not not between is null",
			"select (call count distinct (not between)) | from stdin | where (not (not (null? between)))"},
		{"not after =", "from stdin where a = not b = c and d", "select * | from stdin | where (and (= a (not (= b c))) d)"},

		{"in", "from stdin where a in (1, 'x', b) and c not in (null)", "select * | from stdin | where (and (in a 1 'x' b) (not-in c null))"},
		{"in after in", "from stdin where a in (1) in (true)", "select * | from stdin | where (in (in a 1) true)"},
		{"in binds tighter than =", "from stdin where a = b in (1)", "select * | from stdin | where (= a (in b 1))"},
		{"in a text", "from stdin where a in 'x' and b not in 'x'", "select * | from stdin | where (and (in-text a 'x') (not-in-text b 'x'))"},
		{"in after in a text", "from stdin where a in 'x' in (true) = b", "select * | from stdin | where (= (in (in-text a 'x') true) b)"},
		{"a cast after in", "from stdin where a in (1)::text in ('true') = b", "select * | from stdin | where (= (in (cast varchar (in a 1)) 'true') b)"},
		{"= any", "from stdin where 'x' = any(repos) and a == any (facet.tags) and b = any repos[1]", "select * | from stdin | where (and (and (=any 'x' repos) (=any a facet.tags)) (=any b (index repos 1)))"},
		{"= any goes with the operand next to it", "from stdin where a < b = any(c) and not d = e = any(f)", "select * | from stdin | where (and (< a (=any b c)) (not (= d (=any e f))))"},
		{"= any binds tighter than in and like", "from stdin where a = any(b) in (true) and c like d = any(e)", "select * | from stdin | where (and (in (=any a b) true) (like c (=any d e)))"},
		{"= any after a test and in", "from stdin where a is null is distinct from b in (1) = any(c)", "select * | from stdin | where (=any (distinct (null? a) (in b 1)) c)"},
		{"= any after a test", "from stdin where a is null = any(b) = any(c) = d", "select * | from stdin | where (= (=any (=any (null? a) b) c) d)"},
		{"= any after a test, a not and in", "from stdin where a is null = not b in (1) = any(c)", "select * | from stdin | where (=any (= (null? a) (not (in b 1))) c)"},
		{"a name that starts with any", "select facet.any, any_value from stdin", "select facet.any, any_value | from stdin"},
		{"like", "from stdin where a like 'x%' and b not like c", "select * | from stdin | where (and (like a 'x%') (not-like b c))"},
		{"escape", `from stdin where a like 'x\_' escape '\'`, `select * | from stdin | where (like a 'x\_' '\')`},
		{"ilike", "from stdin where a ilike 'x%' and b not ilike 'x$_' escape '$'", "select * | from stdin | where (and (ilike a 'x%') (not-ilike b 'x$_' '$'))"},
		{"like binds tighter than =", "from stdin where a = b like c", "select * | from stdin | where (= a (like b c))"},

		{"is null", "from stdin where a is null and b is not null", "select * | from stdin | where (and (null? a) (not-null? b))"},
		{"is true", "from stdin where a is true and b is not true and c is false and d is not false", "select * | from stdin | where (and (and (and (true? a) (not-true? b)) (false? c)) (not-false? d))"},
		{"is true binds looser than = and tighter than not", "from stdin where not a = 1 is true", "select * | from stdin | where (not (true? (= a 1)))"},
		{"is true binds looser than is distinct from", "from stdin where a is distinct from b is true", "select * | from stdin | where (true? (distinct a b))"},
		{"after is true", "from stdin where a is true is not null = b is false is distinct from c", "select * | from stdin | where (distinct (false? (= (not-null? (true? a)) b)) c)"},
		{"a cast after a test", "from stdin where a is null::varchar = b and c is not true::text::text = d", "select * | from stdin | where (and (= (cast varchar (null? a)) b) (= (cast varchar (cast varchar (not-true? c))) d))"},
		{"is null in other words", "from stdin where a isnull and b notnull and c not null and d is unknown", "select * | from stdin | where (and (and (and (null? a) (not-null? b)) (not-null? c)) (null? d))"},
		{"is null binds looser than =", "from stdin where a = 1 is null", "select * | from stdin | where (null? (= a 1))"},
		{"after is null", "from stdin where a is null = b is not null", "select * | from stdin | where (not-null? (= (null? a) b))"},
		{"is distinct from", "from stdin where a is distinct from 1 and b is not distinct from null", "select * | from stdin | where (and (distinct a 1) (same b null))"},
		{"is distinct from binds looser than =", "from stdin where a = 1 is distinct from b = 2", "select * | from stdin | where (distinct (= a 1) (= b 2))"},
		{"is distinct from after is null", "from stdin where a is null is distinct from true", "select * | from stdin | where (distinct (null? a) true)"},

		{"coalesce", "select coalesce(a, 'x',), COALESCE(b) from stdin", "select (call coalesce a 'x'), (call COALESCE b) | from stdin"},
		{"any function", `select lower(a), left(a, 1), "f"() from stdin`, `select (call lower a), (call left a 1), (call "f") | from stdin`},
		{"cast", "select cast(a as varchar), CAST(a = 1 or b AS DATE), try_cast(cast(a as text) as timestamp) from stdin", "select (cast varchar a), (cast date (or (= a 1) b)), (try-cast timestamp (cast varchar a)) | from stdin"},
		{"the names of the types", `select a::varchar, a::Text, a::string, a::date, a::"date", a::timestamp, a::timestamp without time zone, a::timestamptz, a::timestamp with time zone from stdin`, "select (cast varchar a), (cast varchar a), (cast varchar a), (cast date a), (cast date a), (cast timestamp a), (cast timestamp a), (cast timestamptz a), (cast timestamptz a) | from stdin"},
		{"the names of the other types", "select a::boolean, a::BOOL, a::logical, a::integer, a::Int, a::int4, a::int32, a::integral, a::signed, a::bigint, a::int8, a::int64, a::long, a::oid, a::hugeint, a::int128, a::double, a::double precision, a::float8, a::time, a::time without time zone, a::uuid, a::guid from stdin",
			"select (cast boolean a), (cast boolean a), (cast boolean a), (cast integer a), (cast integer a), (cast integer a), (cast integer a), (cast integer a), (cast integer a), (cast bigint a), (cast bigint a), (cast bigint a), (cast bigint a), (cast bigint a), (cast hugeint a), (cast hugeint a), (cast double a), (cast double a), (cast double a), (cast time a), (cast time a), (cast uuid a), (cast uuid a) | from stdin"},
		{"the other names of a text and a timestamp", `select a::char, a::"char", a::character, a::char varying, a::Character Varying, a::bpchar, a::nvarchar, a::datetime, a::timestamp_us, datetime 'b' from stdin`,
			"select (cast varchar a), (cast varchar a), (cast varchar a), (cast varchar a), (cast varchar a), (cast varchar a), (cast varchar a), (cast timestamp a), (cast timestamp a), (cast timestamp 'b') | from stdin"},
		{"the digits of a decimal", `select a::decimal, a::numeric(5), a::DEC ( 5 , 2 ), a::"decimal"(38,38), try_cast(a as decimal(1_0, 05)) from stdin`,
			"select (cast decimal(18,3) a), (cast decimal(5,0) a), (cast decimal(5,2) a), (cast decimal(38,38) a), (try-cast decimal(10,5) a) | from stdin"},
		{":: binds tighter than a sign", "select -a::text, a.b[1]::date::text, (a)::date, 'x'::date from stdin", "select (neg (cast varchar a)), (cast varchar (cast date (index a.b 1))), (cast date a), (cast date 'x') | from stdin"},
		{":: after an operator", "from stdin where a = b::date and c like d::text", "select * | from stdin | where (and (= a (cast date b)) (like c (cast varchar d)))"},
		{"a string with a type in front of it", `select date '2026-1-6', TIMESTAMP 'a', timestamp without time zone 'b', timestamptz 'c', timestamp with time zone 'd', "date" 'e', time 'f' from stdin`, "select (cast date '2026-1-6'), (cast timestamp 'a'), (cast timestamp 'b'), (cast timestamptz 'c'), (cast timestamptz 'd'), (cast date 'e'), (cast time 'f') | from stdin"},
		{"a typed string in an expression", "from stdin where a >= date '2026-12-16' and date 'x'::text = b and date is null", "select * | from stdin | where (and (and (>= a (cast date '2026-12-16')) (= (cast varchar (cast date 'x')) b)) (null? date))"},
		{"an alias after a typed string", "select date 'x' y, date date from stdin", "select (cast date 'x') as y, date as date | from stdin"},
		{"an alias after a type", "select a::date date, a::text as text from stdin", "select (cast date a) as date, (cast varchar a) as text | from stdin"},
		{"a column called try_cast", "select try_cast from stdin", "select try_cast | from stdin"},
		{"functions of the first stage", "select list_contains(tags, 'web') is not true, len(tags), strptime(a, '%d'), try_strptime(a, '%d') from stdin", "select (not-true? (call list_contains tags 'web')), (call len tags), (call strptime a '%d'), (call try_strptime a '%d') | from stdin"},
		{"index", "select repos[1], repos[-1][n], facet['w'], facet.tags[1] from stdin", "select (index repos 1), (index (index repos (neg 1)) n), (index facet 'w'), (index facet.tags 1) | from stdin"},
		{"field", "select (facet).w, repos[1].name.first, f(a).b from stdin", "select (field facet w), (field (field (index repos 1) name) first), (field (call f a) b) | from stdin"},
		{"a sign binds looser than an index", "select -a[1] from stdin", "select (neg (index a 1)) | from stdin"},
		{"a condition as a column", "select a = 1 as one, b in (1) two, not c from stdin", "select (= a 1) as one, (in b 1) as two, (not c) | from stdin"},

		{"order by", "from stdin order by a, b desc, c asc, d descending, e ascending", "select * | from stdin | order a, b desc, c, d desc, e"},
		{"nulls", "from stdin order by a nulls first, b desc nulls last", "select * | from stdin | order a nulls first, b desc nulls last"},
		{"order by an expression", "from stdin order by 2, coalesce(a, 0), b = 1 desc", "select * | from stdin | order 2, (call coalesce a 0), (= b 1) desc"},
		{"order by all", "select a, b from stdin order by all", "select a, b | from stdin | order *"},
		{"order by all with a direction", "select a, b from stdin order by ALL desc nulls first limit 1", "select a, b | from stdin | order * desc nulls first | limit 1"},
		{"limit", "from stdin limit 5", "select * | from stdin | limit 5"},
		{"limit and offset", "from stdin limit 5 offset 2", "select * | from stdin | limit 5 | offset 2"},
		{"offset and limit", "from stdin offset 2 rows limit 5", "select * | from stdin | limit 5 | offset 2"},
		{"limit all", "from stdin limit all", "select * | from stdin"},
		{"everything", "select id, facet.w as w from stdin where done order by id limit 1 offset 2;", "select id, facet.w as w | from stdin | where done | order id | limit 1 | offset 2"},
		{"a query in from", "select id from (select id, n from stdin where n > 1) where id = 'a'", "select id | from [ select id, n | from stdin | where (> n 1) ] | where (= id 'a')"},
		{"a query in from with an alias", "select t.id from (from stdin) t, unnest(t.tags) as u(tag) limit 2", "select t.id | from [ select * | from stdin ] as t | unnest t.tags as u (tag) | limit 2"},
		{"the names of its columns", `select a from (select id, n from stdin) as t(a, "b")`, `select a | from [ select id, n | from stdin ] as t (a."b")`},
		{"a query in a query in from", "from (select * from (select id from stdin limit 3) as s order by id) limit 1", "select * | from [ select * | from [ select id | from stdin | limit 3 ] as s | order id ] | limit 1"},
		{"with", "with a as (select id from stdin), b(x) as not materialized (select id from a) select x from b order by x;", "with a [ select id | from stdin ] | with b (x) [ select id | from a ] | select x | from b | order x"},
		{"with in a query in from", "select * from (with a as (from stdin) select id from a)", "select * | from [ with a [ select * | from stdin ] | select id | from a ]"},
		{"with and a comma at its end", "with a as (from stdin), select id from a", "with a [ select * | from stdin ] | select id | from a"},
		{"exists", "select id from stdin where not exists (select 1 from unnest(tags) as t where t = 'a')", "select id | from stdin | where (not (exists [ select 1 | unnest tags as t | where (= t 'a') ]))"},
		{"a query in the place of a value", "select (select t.v from unnest(items) t, unnest(t.w) as u(x) where x = 1 limit 1) as v from stdin", "select [ select t.v | unnest items as t | unnest t.w as u (x) | where (= x 1) | limit 1 ] as v | from stdin"},
		{"from first", "select exists (from unnest(tags)), (from unnest(tags) select count(*)) = 1 from stdin", "select (exists [ select * | unnest tags ]), (= [ select (call count *) | unnest tags ] 1) | from stdin"},
		{"one in another", "select id from stdin where exists (select 1 from unnest(items) as i where exists (select 1 from unnest(i.tags) as t where t = id))", "select id | from stdin | where (exists [ select 1 | unnest items as i | where (exists [ select 1 | unnest i.tags as t | where (= t id) ]) ])"},
		{"is distinct from in the select list", "select (select t is distinct from 'a' from unnest(tags) as t limit 1) from stdin", "select [ select (distinct t 'a') | unnest tags as t | limit 1 ] | from stdin"},

		{"group by", "select lane, count(*) from stdin group by lane, lower(id), 2", "select lane, (call count *) | from stdin | group lane, (call lower id), 2"},
		{"group by all", "select lane, count(*) from stdin group by all order by 1", "select lane, (call count *) | from stdin | group all | order 1"},
		{"having", "select lane from stdin where done group by lane having count(*) > 1 and lane = 'a' order by lane limit 2", "select lane | from stdin | where done | group lane | having (and (> (call count *) 1) (= lane 'a')) | order lane | limit 2"},
		{"having without group by", "select 1 from stdin having max(n) > 1", "select 1 | from stdin | having (> (call max n) 1)"},
		{"a trailing comma in group by", "select lane from stdin group by lane, order by lane", "select lane | from stdin | group lane | order lane"},
		{"count", "select count(*), count(), count( * ), count(all id), count(distinct id) from stdin", "select (call count *), (call count), (call count *), (call count id), (call count distinct id) | from stdin"},
		{"order by in a call", "select list(id order by due desc nulls first, id), string_agg(id, ',' order by id asc) from stdin", "select (call list id order due desc nulls first, id), (call string_agg id ',' order id) | from stdin"},
		{"filter", "select count(*) filter (where done), sum(n) filter (n > 1) from stdin", "select (filter (call count *) done), (filter (call sum n) (> n 1)) | from stdin"},
		{"all that an aggregate takes", "select list(distinct lane order by lane) filter (where id <> 'z') as lanes from stdin", "select (filter (call list distinct lane order lane) (!= id 'z')) as lanes | from stdin"},
		{"filter as an alias", "select count(*) as filter from stdin", "select (call count *) as filter | from stdin"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			q, err := Parse(c.sql)
			if err != nil {
				t.Fatalf("Parse(%q): %v", c.sql, err)
			}
			if got := dump(q); got != c.want {
				t.Errorf("Parse(%q)\n got %s\nwant %s", c.sql, got, c.want)
			}
		})
	}
}

// Later layers report errors at these spans, so each case lists the text under
// every span of the query.
func TestParse_Spans(t *testing.T) {
	cases := []struct {
		sql  string
		want []string
	}{
		{"select id as x, (n) y from stdin as t ;", []string{
			"query: select id as x, (n) y from stdin as t",
			"item: id as x", "ColumnRef: id", "id",
			"item: (n) y", "ColumnRef: n", "n",
			"table: stdin as t",
		}},
		{"from stdin where n = 1", []string{
			"query: from stdin where n = 1",
			"item: from stdin", "Star: from stdin",
			"table: stdin",
			"Binary: n = 1", "=", "ColumnRef: n", "n", "Literal: 1",
		}},
		// The left operand is `a or b`, and the comparison starts at the parenthesis.
		{"select t.* where (a or b) != c", []string{
			"query: select t.* where (a or b) != c",
			"item: t.*", "Star: t.*", "t",
			"Binary: (a or b) != c", "!=",
			"Binary: a or b", "or", "ColumnRef: a", "a", "ColumnRef: b", "b",
			"ColumnRef: c", "c",
		}},
		{"select not (a) is  not distinct from - 'x' as z", []string{
			"query: select not (a) is  not distinct from - 'x' as z",
			"item: not (a) is  not distinct from - 'x' as z",
			"Unary: not (a) is  not distinct from - 'x'",
			"Binary: (a) is  not distinct from - 'x'", "is  not distinct from",
			"ColumnRef: a", "a",
			"Unary: - 'x'", "Literal: 'x'",
		}},
		{`select coalesce(a, (b)) order by a.b desc nulls last, (c).d["e"] is null`, []string{
			`query: select coalesce(a, (b)) order by a.b desc nulls last, (c).d["e"] is null`,
			"item: coalesce(a, (b))", "Call: coalesce(a, (b))", "coalesce", "ColumnRef: a", "a", "ColumnRef: b", "b",
			"order: a.b desc nulls last", "ColumnRef: a.b", "a", "b",
			`order: (c).d["e"] is null`, `IsNull: (c).d["e"] is null`, `Index: (c).d["e"]`,
			"Field: (c).d", "d", "ColumnRef: c", "c",
			`ColumnRef: "e"`, `"e"`,
		}},
		{"select a not in (1, 2), b like 'x' escape 'y' limit 1 offset (2)", []string{
			"query: select a not in (1, 2), b like 'x' escape 'y' limit 1 offset (2)",
			"item: a not in (1, 2)", "In: a not in (1, 2)", "ColumnRef: a", "a", "Literal: 1", "Literal: 2",
			"item: b like 'x' escape 'y'", "Like: b like 'x' escape 'y'", "ColumnRef: b", "b", "Literal: 'x'", "Literal: 'y'",
			"Literal: 1", "Literal: 2", "paging: limit 1 offset (2)",
		}},
		{"select tag from stdin s , unnest( s.tags ) as t ( tag , n ) left join lateral unnest(a) on true where tag", []string{
			"query: select tag from stdin s , unnest( s.tags ) as t ( tag , n ) left join lateral unnest(a) on true where tag",
			"item: tag", "ColumnRef: tag", "tag", "table: stdin s",
			"unnest: unnest( s.tags ) as t ( tag , n )", "unnest( s.tags )", "ColumnRef: s.tags", "s", "tags", "t", "tag", "n",
			"unnest: unnest(a)", "unnest(a)", "ColumnRef: a", "a",
			"ColumnRef: tag", "tag",
		}},
		{"from stdin offset 2 rows limit all", []string{
			"query: from stdin offset 2 rows limit all",
			"item: from stdin", "Star: from stdin", "table: stdin",
			"Literal: 2", "paging: offset 2 rows limit all",
		}},
		{"select timestamp  with time zone  '2026-12-16' limit (a)", []string{
			"query: select timestamp  with time zone  '2026-12-16' limit (a)",
			"item: timestamp  with time zone  '2026-12-16'", "Cast: timestamp  with time zone  '2026-12-16'", "timestamp  with time zone",
			"Literal: '2026-12-16'",
			"ColumnRef: a", "a", "paging: limit (a)",
		}},
		{"select t.* exclude (a.b, 'c' ,), * except d from stdin . x.y as t", []string{
			"query: select t.* exclude (a.b, 'c' ,), * except d from stdin . x.y as t",
			"item: t.* exclude (a.b, 'c' ,)", "Star: t.* exclude (a.b, 'c' ,)", "t",
			"ColumnRef: a.b", "a", "b", "ColumnRef: 'c'", "'c'",
			"item: * except d", "Star: * except d", "ColumnRef: d", "d",
			"table: stdin . x.y as t", "x", "y",
		}},
		{"select (a) :: timestamp  with time zone, try_cast((b) as date) as c", []string{
			"query: select (a) :: timestamp  with time zone, try_cast((b) as date) as c",
			"item: (a) :: timestamp  with time zone", "Cast: (a) :: timestamp  with time zone", "timestamp  with time zone",
			"ColumnRef: a", "a",
			"item: try_cast((b) as date) as c", "Cast: try_cast((b) as date)", "date", "ColumnRef: b", "b",
		}},
		{"from stdin where (a) is not true and b not in 'x' and c = any (d) and (e) not ilike 'f'", []string{
			"query: from stdin where (a) is not true and b not in 'x' and c = any (d) and (e) not ilike 'f'",
			"item: from stdin", "Star: from stdin", "table: stdin",
			"Binary: (a) is not true and b not in 'x' and c = any (d) and (e) not ilike 'f'", "and",
			"Binary: (a) is not true and b not in 'x' and c = any (d)", "and",
			"Binary: (a) is not true and b not in 'x'", "and",
			"IsBool: (a) is not true", "ColumnRef: a", "a",
			"InText: b not in 'x'", "ColumnRef: b", "b", "Literal: 'x'",
			"EqualsAny: c = any (d)", "ColumnRef: c", "c", "ColumnRef: d", "d",
			"Like: (e) not ilike 'f'", "ColumnRef: e", "e", "Literal: 'f'",
		}},
	}
	for _, c := range cases {
		t.Run(c.sql, func(t *testing.T) {
			q, err := Parse(c.sql)
			if err != nil {
				t.Fatalf("Parse(%q): %v", c.sql, err)
			}
			if got := spanTexts(q); !reflect.DeepEqual(got, c.want) {
				t.Errorf("Parse(%q)\n got %q\nwant %q", c.sql, got, c.want)
			}
		})
	}
}

// spanTexts lists the text under every span of q: the items, then the table,
// then the conditions, each node before the nodes under it.
func spanTexts(q *ast.Query) []string {
	text := func(s diag.Span) string { return q.Text[s.Offset:s.End()] }
	out := []string{"query: " + text(q.Span)}
	var walk func(x ast.Expr)
	walk = func(x ast.Expr) {
		out = append(out, strings.TrimPrefix(fmt.Sprintf("%T: ", x), "*ast.")+text(x.Pos()))
		exprs, spans := children(x)
		for _, s := range spans {
			out = append(out, text(s))
		}
		for _, child := range exprs {
			walk(child)
		}
	}
	for _, item := range q.Select {
		out = append(out, "item: "+text(item.Span))
		walk(item.Expr)
	}
	if q.From != nil {
		out = append(out, "table: "+text(q.From.Span))
		for _, part := range q.From.Place {
			out = append(out, text(part.Span))
		}
	}
	for _, u := range q.Unnests {
		out = append(out, "unnest: "+text(u.Span), text(u.Call))
		walk(u.List)
		if u.Alias != nil {
			out = append(out, text(u.Alias.Span))
		}
		for _, column := range u.Columns {
			out = append(out, text(column.Span))
		}
	}
	if q.Where != nil {
		walk(q.Where)
	}
	for _, item := range q.OrderBy {
		out = append(out, "order: "+text(item.Span))
		walk(item.Expr)
	}
	for _, x := range []ast.Expr{q.Limit, q.Offset} {
		if x != nil {
			walk(x)
		}
	}
	if q.Paging.Length > 0 {
		out = append(out, "paging: "+text(q.Paging))
	}
	return out
}

// The marks « and » show the span that the error must have.
type errorCase struct {
	sql     string
	message string
	hint    string
}

// checkErrors parses each case and compares its error. A hint is a query to run
// next, so it must parse, or else a command.
func checkErrors(t *testing.T, kind diag.Kind, cases []errorCase, sameMessage func(got, want string) bool) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.sql, func(t *testing.T) {
			before, rest, _ := strings.Cut(c.sql, "«")
			marked, after, _ := strings.Cut(rest, "»")
			sql := before + marked + after
			q, err := Parse(sql)
			if err == nil {
				t.Fatalf("Parse(%q) = %s, want an error", sql, dump(q))
			}
			de, ok := errors.AsType[*diag.Error](err)
			if !ok {
				t.Fatalf("error %v is %T, want *diag.Error", err, err)
			}
			if de.Kind != kind {
				t.Errorf("Kind = %q, want %q", de.Kind, kind)
			}
			if want := (diag.Span{Offset: len(before), Length: len(marked)}); de.Span == nil || *de.Span != want {
				t.Errorf("Span = %+v, want %+v", de.Span, want)
			}
			if !sameMessage(de.Message, c.message) {
				t.Errorf("Message = %q, want %q", de.Message, c.message)
			}
			if de.Hint != c.hint {
				t.Errorf("Hint = %q, want %q", de.Hint, c.hint)
			}
			if de.Hint == "" || strings.HasPrefix(de.Hint, "quern ") {
				return
			}
			if _, err := Parse(de.Hint); err != nil {
				t.Errorf("the hint %q does not parse: %v", de.Hint, err)
			}
		})
	}
}

// DuckDB 2.0.1 runs none of these queries (measured on 2026-12-22).
func TestParse_WrongSQL(t *testing.T) {
	checkErrors(t, diag.SQLSyntax, []errorCase{
		{"«»", "the query is empty: a shell variable that is empty or not set leaves this", "select * from stdin"},
		{"« \n»", "the query is empty: a shell variable that is empty or not set leaves this", "select * from stdin"},
		{"«;»", "the query is empty: a shell variable that is empty or not set leaves this", "select * from stdin"},
		{"«select» from stdin", "SELECT names no column", "select * from stdin"},
		{"select list_filter(repos, «x ->» x = 'x') from stdin", "a lambda starts with LAMBDA, as in list_filter(tags, lambda x: x = 'web'). The arrow is the older way to write one, which DuckDB 2.0.1 refuses too: write lambda x: in its place", "select list_filter(repos, lambda x: x = 'x') from stdin"},
		{`select Apply(repos, «("X", i) ->» i) from stdin`, `a lambda starts with LAMBDA, as in apply(tags, lambda x: x = 'web'). The arrow is the older way to write one, which DuckDB 2.0.1 refuses too: write lambda "X", i: in its place`, `select Apply(repos, lambda "X", i: i) from stdin`},
		{"select list_filter(repos, lambda x «y»: x) from stdin", "expected a colon and the expression of the lambda after `lambda x`, found `y`", ""},
		{"select list_filter(repos, lambda x, «1»: x) from stdin", "expected the name of a parameter after `x,`, found `1`", ""},
		{"select list_filter(repos, lambda «select»: x) from stdin", "expected the name of a parameter after `, lambda`, found `select`", ""},
		{"«select»", "SELECT names no column", "select *"},
		{"select id from«»", "FROM names no table", "select id from stdin"},
		{"select id from stdin «join unnest(tags) as t(tag)» where tag = 'x'", "JOIN needs ON after its table: write on true, or a comma in the place of the join", "select id from stdin join unnest(tags) as t(tag) on true where tag = 'x'"},
		{"select id from stdin «left  outer join lateral unnest(tags) t»", "LEFT OUTER JOIN needs ON after its table: write on true, or a comma in the place of the join", "select id from stdin left  outer join lateral unnest(tags) t on true"},
		{"select id from stdin cross join unnest(tags) t «on» true", "expected WHERE, GROUP BY, ORDER BY, LIMIT or the end of the query after `) t`, found `on`", ""},
		{"select id from stdin, «unnest()» t", "UNNEST needs a list between its parentheses, as in unnest(tags)", ""},
		{"select id from stdin, «json_each()» t", "json_each needs a value between its parentheses, as in json_each(deps)", ""},
		{"select id from stdin «join json_each(deps) d» where key = 'x'", "JOIN needs ON after its table: write on true, or a comma in the place of the join", "select id from stdin join json_each(deps) d on true where key = 'x'"},
		{"select id from stdin, json_each«(»deps", "the ( that opens at `(deps` is never closed: add the ) that closes it", ""},
		{"select id from stdin, unnest(tags«,» n) t", "UNNEST in FROM takes one list and nothing else: write one for each list, as in unnest(a) as t(x), unnest(b) as u(y)", ""},
		{"select id from stdin, unnest«(»tags", "the ( that opens at `(tags` is never closed: add the ) that closes it", ""},
		{"select id from stdin, unnest(tags) as «where» true", "expected a name after AS, found `where`", ""},
		{"select id from stdin, unnest(tags) as t(«1»)", "expected the name of the column after `t(`, found `1`", ""},
		{"select id from stdin, unnest(tags) as t(tag «x»)", "expected a comma or ) after `(tag`, found `x`", ""},
		{"select id from «where» n = 1", "FROM names no table", "select id from stdin where n = 1"},
		{"select «,»id from stdin", "expected a column or a value after `select`, found `,`", ""},
		{"select n::«decimal(39)» from stdin", "a DECIMAL has a width from 1 to 38 and a scale of at most the width: decimal(18, 3)", ""},
		{"select n::«numeric(5, 6)» from stdin", "a DECIMAL has a width from 1 to 38 and a scale of at most the width: decimal(18, 3)", ""},
		{"select n::«decimal(0, 0)» from stdin", "a DECIMAL has a width from 1 to 38 and a scale of at most the width: decimal(18, 3)", ""},
		{"select n::«decimal(5, -1)» from stdin", "a DECIMAL takes a width and a scale, two whole numbers: decimal(18, 3)", ""},
		{"select n::«decimal(5.0)» from stdin", "a DECIMAL takes a width and a scale, two whole numbers: decimal(18, 3)", ""},
		{"select n::«decimal(5 2)» from stdin", "a DECIMAL takes a width and a scale, two whole numbers: decimal(18, 3)", ""},
		{"select n::«decimal(5, 1, 2)» from stdin", "a DECIMAL takes a width and a scale, two whole numbers: decimal(18, 3)", ""},
		{"select n::«decimal('5')» from stdin", "a DECIMAL takes a width and a scale, two whole numbers: decimal(18, 3)", ""},
		{"select id,«,» lane from stdin", "expected a column or a value after `id,`, found `,`", ""},
		{"select id lane «n» from stdin", "expected a comma or FROM after `id lane`, found `n`", ""},
		{"select id «day» from stdin", "day needs AS in front of it to be a column alias", "select id as day from stdin"},
		{"select id «'x'» from stdin", "expected a comma or FROM after `select id`, found `'x'`", ""},
		{"select id, «group» from stdin", "GROUP is a keyword: a column with this name needs double quotes", `select id, "group" from stdin`},
		{"select id, «order»[1] from stdin", "ORDER is a keyword: a column with this name needs double quotes", `select id, "order"[1] from stdin`},
		{"select id, «limit»[1] from stdin", "LIMIT is a keyword: a column with this name needs double quotes", `select id, "limit"[1] from stdin`},
		{"select id, «offset»[1] = 0 from stdin", "OFFSET is a keyword: a column with this name needs double quotes", `select id, "offset"[1] = 0 from stdin`},
		{"select id from stdin order by id, «limit»[1]", "LIMIT is a keyword: a column with this name needs double quotes", `select id from stdin order by id, "limit"[1]`},
		{"select id, «where»[1] as w from stdin", "WHERE is a keyword: a column with this name needs double quotes", `select id, "where"[1] as w from stdin`},
		{"select id from stdin where «limit»[1] > 0", "LIMIT is a keyword: a column with this name needs double quotes", `select id from stdin where "limit"[1] > 0`},
		{"select «case»[1] from stdin", "CASE is a keyword: a column with this name needs double quotes", `select "case"[1] from stdin`},
		{"select «end» from stdin", "END is a keyword: a column with this name needs double quotes", `select "end" from stdin`},
		{"select «lambda» from stdin", "LAMBDA is a keyword: a column with this name needs double quotes", `select "lambda" from stdin`},
		{"select «default» from stdin", "DEFAULT is a keyword: a column with this name needs double quotes", `select "default" from stdin`},
		// Whatever can only follow a value makes a keyword a name: what ends the value
		// of the place, and what goes on with it.
		{"select id from stdin order by «at» nulls first", "AT is a keyword: a column with this name needs double quotes", `select id from stdin order by "at" nulls first`},
		{"select list(id order by «at» nulls last) from stdin", "AT is a keyword: a column with this name needs double quotes", `select list(id order by "at" nulls last) from stdin`},
		{"select id from stdin order by «desc» nulls first", "DESC is a keyword: a column with this name needs double quotes", `select id from stdin order by "desc" nulls first`},
		{"select id from stdin order by «at»;", "AT is a keyword: a column with this name needs double quotes", `select id from stdin order by "at";`},
		{"select id from stdin order by id, «order»", "ORDER is a keyword: a column with this name needs double quotes", `select id from stdin order by id, "order"`},
		{"select [x for x in tags if x = «desc»] from stdin", "DESC is a keyword: a column with this name needs double quotes", `select [x for x in tags if x = "desc"] from stdin`},
		{"select id from stdin where «by» not in ('kim')", "BY is a keyword: a column with this name needs double quotes", `select id from stdin where "by" not in ('kim')`},
		{"select id from stdin where «by» not like 'k%'", "BY is a keyword: a column with this name needs double quotes", `select id from stdin where "by" not like 'k%'`},
		{"select id from stdin where «order» not ilike 2", "ORDER is a keyword: a column with this name needs double quotes", `select id from stdin where "order" not ilike 2`},
		{"select id from stdin where «at» isnull", "AT is a keyword: a column with this name needs double quotes", `select id from stdin where "at" isnull`},
		{"select id from stdin where «at» notnull", "AT is a keyword: a column with this name needs double quotes", `select id from stdin where "at" notnull`},
		{"select id from stdin where «end» is not distinct from 1", "END is a keyword: a column with this name needs double quotes", `select id from stdin where "end" is not distinct from 1`},
		{"select tags[«end»] from stdin", "END is a keyword: a column with this name needs double quotes", `select tags["end"] from stdin`},
		{"select id from stdin order by «case»", "CASE is a keyword: a column with this name needs double quotes", `select id from stdin order by "case"`},
		// With no WHEN after it, CASE is a name before what ends a value.
		{"select id from stdin order by «case» ascending", "CASE is a keyword: a column with this name needs double quotes", `select id from stdin order by "case" ascending`},
		{"select id from stdin where 'a' in («desc», id)", "DESC is a keyword: a column with this name needs double quotes", `select id from stdin where 'a' in ("desc", id)`},
		{"select id from stdin where id in («from»)", "FROM is a keyword: a column with this name needs double quotes", `select id from stdin where id in ("from")`},
		{"select («select» = 1) from stdin", "SELECT is a keyword: a column with this name needs double quotes", `select ("select" = 1) from stdin`},
		{"select coalesce(«both») from stdin", "BOTH is a keyword: a column with this name needs double quotes", `select coalesce("both") from stdin`},
		{"select list(«leading» order by id) from stdin", "LEADING is a keyword: a column with this name needs double quotes", `select list("leading" order by id) from stdin`},
		// ALL and DISTINCT are the keywords before what ends a value, and names only
		// before what goes on with one.
		{"select id from stdin order by «all» is null", "ALL is a keyword: a column with this name needs double quotes", `select id from stdin order by "all" is null`},
		{"select list(id order by «all» is null) from stdin", "ALL is a keyword: a column with this name needs double quotes", `select list(id order by "all" is null) from stdin`},
		{"select id from stdin group by «all» = 1", "ALL is a keyword: a column with this name needs double quotes", `select id from stdin group by "all" = 1`},
		{"select id from stdin limit «all» is null", "ALL is a keyword: a column with this name needs double quotes", `select id from stdin limit "all" is null`},
		{"select «all» is null from stdin", "ALL is a keyword: a column with this name needs double quotes", `select "all" is null from stdin`},
		{"select «distinct» = 1 from stdin", "DISTINCT is a keyword: a column with this name needs double quotes", `select "distinct" = 1 from stdin`},
		{"select count(«all» = 1) from stdin", "ALL is a keyword: a column with this name needs double quotes", `select count("all" = 1) from stdin`},
		{"select count(distinct «all») from stdin", "ALL is a keyword: a column with this name needs double quotes", `select count(distinct "all") from stdin`},
		{"select id from stdin where n = «all» is null", "ALL is a keyword: a column with this name needs double quotes", `select id from stdin where n = "all" is null`},
		// No value follows ORDER BY ALL, GROUP BY ALL and LIMIT ALL.
		{"select id from stdin order by «all»[1]", "ALL is a keyword: a column with this name needs double quotes", `select id from stdin order by "all"[1]`},
		{"select count(*) from stdin group by «all»[1]", "ALL is a keyword: a column with this name needs double quotes", `select count(*) from stdin group by "all"[1]`},
		// NOT takes a value, as ANY does.
		{"select id from stdin where «not» is null", "NOT is a keyword: a column with this name needs double quotes", `select id from stdin where "not" is null`},
		// ESCAPE goes on with a value too, as BETWEEN does.
		{"select id from stdin where lane like «at» escape '!'", "AT is a keyword: a column with this name needs double quotes", `select id from stdin where lane like "at" escape '!'`},
		{"select id from stdin where n = «not» is null", "NOT is a keyword: a column with this name needs double quotes", `select id from stdin where n = "not" is null`},
		// AT goes on with a value only in AT TIME ZONE.
		{"select id from stdin where not «at»", "AT is a keyword: a column with this name needs double quotes", `select id from stdin where not "at"`},
		{"select «.»id from stdin", "a column has no dot in front of it", "select id from stdin"},
		{"select repos«.0» from stdin", "a list element is read with [n], and the first one is [1]", "select repos[1] from stdin"},
		{"select repos«[]» from stdin", "the brackets need an index, and the first element is [1]", ""},
		{"select repos[1 «from» stdin", "expected ] after `[1`, found `from`", ""},
		{"select «[»x for x in repos", "the [ that opens at `[x for x in repos` is never closed: add the ] that closes it", ""},
		{"select [x for«»", "the query ends: expected a name for an element after FOR", ""},
		{"select [x for x in repos «from» stdin", "expected IF or ] after `in repos`, found `from`", ""},
		{"select [x for x in repos if x = 'a' «from» stdin", "expected ] after `= 'a'`, found `from`", ""},
		{"select [x for x in repos «where» x = 'a'] from stdin", "expected IF or ] after `in repos`, found `where`", ""},
		{"select [x for x in repos if x = 'a' «for» y in x] from stdin", "expected ] after `= 'a'`, found `for`", ""},
		{"select [x for «in» repos] from stdin", "expected a name for an element after FOR, found `in`", ""},
		{"select [x for x, «1» in repos] from stdin", "expected a name for an element after FOR, found `1`", ""},
		{"select [x for «select» in repos] from stdin", "expected a name for an element after FOR, found `select`", ""},
		{"select [x for x «repos»] from stdin", "expected IN and the list after `for x`, found `repos`", ""},
		{"select [x«,» 1 for x in repos] from stdin", "expected FOR and a name for an element after `[x`, found `,`", ""},
		{"select [«for» x in repos] from stdin", "expected a column or a value after `select [`, found `for`", ""},
		{"select [x for x in repos if «]» from stdin", "expected a column or a value after `repos if`, found `]`", ""},
		{"select repos«[»1", "the [ that opens at `[1` is never closed: add the ] that closes it", ""},
		{"select (id «from» stdin", "expected ) after `(id`, found `from`", ""},
		{"select «(»id", "the ( that opens at `(id` is never closed: add the ) that closes it", ""},
		{"select id«)» from stdin", "expected a comma or FROM after `select id`, found `)`", ""},
		{"select facet. «,» id from stdin", "expected a name after the dot, found `,`", ""},
		{"select «stdin.repos.*» from stdin", "only a table name can stand in front of .*", ""},
		{"select id as «,» n from stdin", "expected a name after AS, found `,`", ""},
		{"select «int»(n) from stdin", "INT is a keyword and not a function: quern --help lists the functions", ""},
		{"select «coalesce()» from stdin", "coalesce needs an argument: write the values in the parentheses, as in coalesce(a, b)", ""},
		{"select coalesce(n «1») from stdin", "expected a comma or ) after `(n`, found `1`", ""},
		{`select «""» from stdin`, `"" is a name, and a name cannot be empty: an empty text is ''`, "select '' from stdin"},
		{`select «"id from stdin»`, "the quoted name that starts at `\"id from stdin` has no closing \": close it, and write \"\" for a \" inside a name", ""},
		{"select «'id from stdin»", "the text that starts at `'id from stdin` has no closing ': close it, and write '' for a ' inside a text", ""},
		{"select «$$id from stdin»", "the text that starts at `$$id from stdin` has no closing $$: close it, or write the text in single quotes", ""},
		{"select id «/* from stdin»", "the comment that starts at `/* from stdin` has no closing */: close it, or take the /* out", ""},
		{"select «1.5.2» from stdin", "1.5.2 is not a number: write it as 12, 1.5 or 1e3, and a text in single quotes", ""},
		{"select «1e5e3» from stdin", "1e5e3 is not a number: write it as 12, 1.5 or 1e3, and a text in single quotes", ""},
		{"select id from stdin where«»", "the query ends after `stdin where`: expected a column or a value. A shell variable that is empty or not set leaves a query like this", ""},
		{"select id from stdin where «and» n = 1", "expected a column or a value after `stdin where`, found `and`. A shell variable that is empty or not set leaves a query like this", ""},
		{"select id from stdin where n = 1 and«»", "the query ends after `1 and`: expected a column or a value. A shell variable that is empty or not set leaves a query like this", ""},
		{"select id from stdin where n =«»", "the query ends after `n =`: expected a column or a value. A shell variable that is empty or not set leaves a query like this", ""},
		{"select id from stdin where «=» 1", "expected a column or a value after `stdin where`, found `=`", ""},
		{"select id from stdin where lane «'ready'»", "expected an operator, AND, OR or the next clause after `where lane`, found `'ready'`", ""},
		{"select id from stdin where lane not «'ready'»", "expected IN, LIKE or NULL after NOT, found `'ready'`", ""},
		{"select id from stdin where n = 1 «=» 2", "comparisons cannot be chained: join them with AND, or put one in parentheses", ""},
		{"select id from stdin where 1 < n «<=» 3", "comparisons cannot be chained: join them with AND, or put one in parentheses", "select id from stdin where (1 < n and n <= 3)"},
		{"select id from stdin where not 1 < n «<» 3 or done", "comparisons cannot be chained: join them with AND, or put one in parentheses", "select id from stdin where not (1 < n and n < 3) or done"},
		{"select id from stdin where 1 < n -- low\n «<» 3", "comparisons cannot be chained: join them with AND, or put one in parentheses", "select id from stdin where (1 < n and n < 3)"},
		{"select id from stdin where 1 < n «<» 3 < 4", "comparisons cannot be chained: join them with AND, or put one in parentheses", ""},
		{"select id from stdin where 1 < n «<»", "comparisons cannot be chained: join them with AND, or put one in parentheses", ""},
		{"select id from stdin where n is distinct from 1 «is» distinct from 2", "comparisons cannot be chained: join them with AND, or put one in parentheses", ""},
		{"select id from stdin where n is null = true «=» false", "comparisons cannot be chained: join them with AND, or put one in parentheses", ""},
		{"select id from stdin where n is null is distinct from true «is» distinct from false", "comparisons cannot be chained: join them with AND, or put one in parentheses", ""},
		{"select id from stdin where n «===» 1", "there is no operator ===", "select id from stdin where n = 1"},
		{"select id from stdin where n «!==» 1", "there is no operator !==", "select id from stdin where n != 1"},
		{"select id from stdin where n«!=-»1", "there is no operator !=-", "select id from stdin where n!= -1"},
		{"select id from stdin where n «=!» 1", "there is no operator =!", ""},
		{"select id from stdin where «!»done", "there is no operator ! in front of a value: write NOT", "select id from stdin where not done"},
		{"select id from stdin where n = -«not» n", "NOT needs parentheses here: (not …)", ""},
		{"select id from stdin where n «is» 1", "IS compares only with NULL, TRUE, FALSE and DISTINCT FROM", "select id from stdin where n = 1"},
		{"select id from stdin where n «is not» 1", "IS compares only with NULL, TRUE, FALSE and DISTINCT FROM", "select id from stdin where n is distinct from 1"},
		{"select id from stdin where n «is»", "IS compares only with NULL, TRUE, FALSE and DISTINCT FROM", ""},
		// A word after IS that is no column is corrected, and IS stays: `done = not true` leaves out the NULLs.
		{"select id from stdin where done «is» nott true", "IS compares only with NULL, TRUE, FALSE and DISTINCT FROM. `nott` is close to NOT", "select id from stdin where done is not true"},
		{"select id from stdin where done «is» nott null and n = 1", "IS compares only with NULL, TRUE, FALSE and DISTINCT FROM. `nott` is close to NOT", "select id from stdin where done is not null and n = 1"},
		{"select id from stdin where lane «is» distnct from 'ready'", "IS compares only with NULL, TRUE, FALSE and DISTINCT FROM. `distnct` is close to DISTINCT", "select id from stdin where lane is distinct from 'ready'"},
		{"select done «is» nott nulll as z from stdin", "IS compares only with NULL, TRUE, FALSE and DISTINCT FROM. `nott` is close to NOT", "select done is distinct from nulll as z from stdin"},
		{"select id from stdin where done «is» fine", "IS compares only with NULL, TRUE, FALSE and DISTINCT FROM", "select id from stdin where done = fine"},
		// A word that is as close to one keyword as to another gets no hint: the two give other results.
		{"select id from stdin order by id «dsc»", "expected a comma, ASC, DESC or the next clause after `by id`, found `dsc`. `dsc` is close to ASC and DESC", ""},
		// One more mistake comes after the word, and the word is still named.
		{"select id from stdin where n = 1 «annd» id = 'a' order by id dsc", "expected an operator, AND, OR or the next clause after `= 1`, found `annd`. `annd` is close to AND", ""},
		{"select id from stdin wher «n» = 1 order by id dsc", "expected WHERE, GROUP BY, ORDER BY, LIMIT or the end of the query after `stdin wher`, found `n`. `wher` is close to WHERE", ""},
		{"select id from stdin where done «is» nott null order by id dsc", "IS compares only with NULL, TRUE, FALSE and DISTINCT FROM. `nott` is close to NOT", ""},
		// Of two such words, it is the one with which the query is read further.
		{"select id from stdin where note «annd» n = 1 order by id dsc", "expected an operator, AND, OR or the next clause after `where note`, found `annd`. `annd` is close to AND", ""},
		{"select id from stdin order by id «des»", "expected a comma, ASC, DESC or the next clause after `by id`, found `des`. `des` is close to DESC", "select id from stdin order by id desc"},
		{"select id from stdin where lane «ilke» 'R%'", "expected an operator, AND, OR or the next clause after `where lane`, found `ilke`. `ilke` is close to LIKE and ILIKE", ""},
		{"select id from stdin where done is true «true»", "expected an operator, AND, OR or the next clause after `is true`, found `true`", ""},
		{"select id from stdin where «n in (1)» = any(repos)", "= ANY cannot follow IN: put what is in front of it in parentheses", "select id from stdin where (n in (1)) = any(repos)"},
		{"select id from stdin where «n is distinct from 1 in (2)» = any(repos)", "= ANY cannot follow IN: put what is in front of it in parentheses", "select id from stdin where (n is distinct from 1 in (2)) = any(repos)"},
		{"select id from stdin where «done = not n in (1)» = any(repos)", "= ANY cannot follow IN: put what is in front of it in parentheses", "select id from stdin where (done = not n in (1)) = any(repos)"},
		{"select id from stdin where n = any«»", "the query ends after `= any`: expected a column or a value. A shell variable that is empty or not set leaves a query like this", ""},
		{"select id from stdin where lane like «any»(repos)", "expected a column or a value after `lane like`, found `any`", ""},
		{"select «any» from stdin", "ANY is a keyword: a column with this name needs double quotes", `select "any" from stdin`},
		{"select n:: «as» x from stdin", "expected a type after `n::`, found `as`", ""},
		{"select n::«1» from stdin", "expected a type after `n::`, found `1`", ""},
		{"select n::«»", "the query ends after `n::`: expected a type", ""},
		{"select cast(n«)» from stdin", "expected AS and a type after `(n`, found `)`", ""},
		{"select cast(n«,» varchar) from stdin", "expected AS and a type after `(n`, found `,`", ""},
		{"select cast(n as«)» from stdin", "expected a type after `n as`, found `)`", ""},
		{"select cast(n as varchar «from» stdin", "expected ) after `as varchar`, found `from`", ""},
		{"select cast«(»n as varchar", "the ( that opens at `(n as varchar` is never closed: add the ) that closes it", ""},
		{"select cast(«)» from stdin", "expected a column or a value after `cast(`, found `)`. A shell variable that is empty or not set leaves a query like this", ""},
		{"select «cast» from stdin", "CAST is a keyword: a column with this name needs double quotes", `select "cast" from stdin`},
		{"select n::timestamp «with» from stdin", "expected a comma or FROM after `::timestamp`, found `with`", ""},
		{`select n::"timestamp" «with» time zone from stdin`, "expected a comma or FROM after `::\"timestamp\"`, found `with`", ""},
		{"select * exclude («)» from stdin", "expected a column to leave out after `exclude (`, found `)`", ""},
		{"select * exclude «from» stdin", "expected a column to leave out after `* exclude`, found `from`", ""},
		{"select * exclude (id «lane») from stdin", "expected a comma or ) after `(id`, found `lane`", ""},
		{"select * exclude «(»id", "the ( that opens at `(id` is never closed: add the ) that closes it", ""},
		{"select * exclude (facet.«)» from stdin", "expected a name after the dot, found `)`", ""},
		{`select * exclude (id, lane, «"id"») from stdin`, `EXCLUDE names "id" twice: name it once`, ""},
		{"select * exclude (id) «exclude» (n) from stdin", "one EXCLUDE takes all the columns: exclude (a, b)", ""},
		{"select id from stdin.«'tasks'»", "expected a name after the dot, found `'tasks'`", ""},
		{"select id from stdin where n is distinct «1»", "expected FROM after IS DISTINCT, found `1`", ""},
		{"select id from stdin where lane in ('ready' «'done'»)", "expected a comma or ) after `('ready'`, found `'done'`", ""},
		{"select id from stdin where lane in «(»'ready', 'done'", "the ( that opens at `('ready', 'done'` is never closed: add the ) that closes it", ""},
		{"select id from stdin where lane in«»", "the query ends after `lane in`: expected a column or a value. A shell variable that is empty or not set leaves a query like this", ""},
		{"select id from stdin where lane like«»", "the query ends after `lane like`: expected a column or a value. A shell variable that is empty or not set leaves a query like this", ""},
		{"select id from stdin where lane like 'a' «like» 'b'", "expected an operator, AND, OR or the next clause after `like 'a'`, found `like`", ""},
		{"select id from stdin where lane like 'a' escape«»", "the query ends after `'a' escape`: expected a column or a value. A shell variable that is empty or not set leaves a query like this", ""},
		{"select id from stdin where n = «?»", "a parameter (?) has no value: write the value itself", ""},
		{"select id from stdin where n = «?»;", "a parameter (?) has no value: write the value itself", ""},
		{"select id from stdin where n = «$1»", "a parameter ($1) has no value: write the value itself", ""},
		{"select id from stdin where n = «$n»", "a parameter ($n) has no value: write the value itself", ""},
		{"select id from stdin where n = 1 «where» n = 2", "the query has WHERE twice: join the conditions with AND", ""},
		{"select id from (select id from stdin where n = 1 «where» n = 2)", "the query has WHERE twice: join the conditions with AND", ""},
		{"select id from «(»select id from stdin", "the ( that opens at `(select id from stdi…` is never closed: add the ) that closes it", ""},
		{"select id from («select»)", "SELECT names no column", "select id from (select *)"},
		{"with a as (select id from stdin), «A» as (select n from stdin) select * from a", "WITH names the query A twice: give each one a name of its own", ""},
		{"with a («select» id from stdin) select * from a", "expected the name of the column after `a (`, found `select`", ""},
		{"with a as «select» id from stdin", "expected the query in parentheses after AS, found `select`", ""},
		{"select id from stdin order «id»", "expected BY after ORDER, found `id`", ""},
		{"select id from stdin order by«»", "the query ends after `order by`: expected a column or a value. A shell variable that is empty or not set leaves a query like this", ""},
		{"select id from stdin order by id desc «asc»", "expected a comma, ASC, DESC or the next clause after `id desc`, found `asc`", ""},
		{"select id from stdin order by all «dsc»", "expected ASC, DESC or the next clause after `by all`, found `dsc`. `dsc` is close to ASC and DESC", ""},
		{"select id from stdin order by all«,» id", "ORDER BY ALL sorts by every column of the result, so nothing can stand beside it: sort by all of them, or name each one", ""},
		{"select id from stdin group by all «id»", "expected the next clause after `by all`, found `id`", ""},
		{"select id from stdin order by id nulls«»", "the query ends: expected FIRST or LAST after NULLS", ""},
		{"select id from stdin order by id «where» n = 1", "WHERE goes before ORDER BY", "select id from stdin where n = 1 order by id"},
		{"select id from stdin limit«»", "the query ends after `stdin limit`: expected a column or a value. A shell variable that is empty or not set leaves a query like this", ""},
		{"select id from stdin limit 1«,» 2", "LIMIT takes one number: the rows to skip go in OFFSET", "select id from stdin limit 2 offset 1"},
		{"select id from stdin limit 1«,»", "LIMIT takes one number: the rows to skip go in OFFSET", ""},
		{"select id from stdin limit 1 «limit» 2", "the query has LIMIT twice", ""},
		{"select id from stdin limit 1 «order» by id", "ORDER BY goes before LIMIT", "select id from stdin order by id limit 1"},
		{"select id from stdin limit 1 «where» n = 1", "WHERE goes before LIMIT", "select id from stdin where n = 1 limit 1"},
		{"select id from stdin limit 1 -- one\n «where» n = 1 offset 2", "WHERE goes before LIMIT", "select id from stdin where n = 1 limit 1 offset 2"},
		{"select id where n = 1 «from» stdin", "FROM goes before WHERE", "select id from stdin where n = 1"},
		{"select id from stdin «from» stdin", "the query has FROM twice", ""},
		{"select id from stdin «and» n = 1", "expected WHERE, GROUP BY, ORDER BY, LIMIT or the end of the query after `from stdin`, found `and`", ""},
		{"select id from stdin as «where» n = 1", "expected a name after AS, found `where`", ""},
		{"select id from stdin «for» update", "expected WHERE, GROUP BY, ORDER BY, LIMIT or the end of the query after `from stdin`, found `for`", ""},
		{"from stdin where n = 1 «select» id", "SELECT goes at the start of the query, or right after FROM", ""},
		{"from stdin «select»", "SELECT names no column", "from stdin select *"},
		{"«id», lane from stdin", "a query starts with SELECT, not with `id`", "select id, lane from stdin"},
		{"«*» from stdin", "a query starts with SELECT, not with `*`", "select * from stdin"},
		{"«selct» id from stdin", "a query starts with SELECT, not with `selct`", "select id from stdin"},
		{"«.»[] | .id", "a query starts with SELECT, not with `.`: quern reads SQL and not a filter of jq, as in select id from stdin where id = 'a'", ""},
		{"select id from stdin; «id»", "expected the end of the query after `stdin;`, found `id`", ""},
		{"select «\xff» from stdin", "the query is not valid UTF-8 at byte 8: check the encoding of the terminal or of the file that the query comes from", ""},
	}, func(got, want string) bool { return got == want })
}

// After IS, a word that is no column was meant to be the keyword that it is
// close to. Only the caller knows the columns.
func TestWithColumns(t *testing.T) {
	absent := func(name string) bool { return name != "lane" && name != "nil" }
	cases := []struct{ sql, message, hint string }{
		{"select id from stdin where lane is nul", "IS compares only with NULL, TRUE, FALSE and DISTINCT FROM. `nul` is close to NULL", "select id from stdin where lane is null"},
		{"select id from stdin where lane is not ture or lane is fales", "IS compares only with NULL, TRUE, FALSE and DISTINCT FROM. `ture` is close to TRUE", "select id from stdin where lane is not true or lane is false"},
		// nil is a column, and so is anything in front of a dot.
		{"select id from stdin where lane is nil", "IS compares only with NULL, TRUE, FALSE and DISTINCT FROM", "select id from stdin where lane = nil"},
		{"select id from stdin where lane is nul.x", "IS compares only with NULL, TRUE, FALSE and DISTINCT FROM", "select id from stdin where lane = nul.x"},
		// A word that is close to none of them is not known to be anything else.
		{"select id from stdin where lane is other", "IS compares only with NULL, TRUE, FALSE and DISTINCT FROM", "select id from stdin where lane = other"},
	}
	for _, c := range cases {
		_, err := WithColumns(c.sql, nil, absent)
		got, ok := errors.AsType[*diag.Error](err)
		if !ok || got.Message != c.message || got.Hint != c.hint {
			t.Errorf("%s:\n got %v, hint %q\nwant %s, hint %q", c.sql, err, got.Hint, c.message, c.hint)
		}
	}
	// Without the columns, the word is one of them.
	_, err := Parse(cases[0].sql)
	if got, ok := errors.AsType[*diag.Error](err); !ok || got.Hint != "select id from stdin where lane = nul" {
		t.Errorf("Parse(%s) = %v, want the hint with =", cases[0].sql, err)
	}
}

// DuckDB 2.0.1 reads all of these queries. The message starts with what quern
// cannot do. testdata/messages has the rest of it.
func TestParse_UnsupportedSQL(t *testing.T) {
	checkErrors(t, diag.UnsupportedSyntax, []errorCase{
		{"select «distinct» on (lane) lane from stdin", "quern cannot keep one row for each value (DISTINCT ON)", ""},
		{"select lane, count(*) from stdin group by «rollup» (lane)", "quern cannot group rows in several ways at once (ROLLUP)", ""},
		{"select lane, count(*) from stdin group by «cube» (lane)", "quern cannot group rows in several ways at once (CUBE)", ""},
		{"select lane, count(*) from stdin group by «grouping sets» ((lane), ())", "quern cannot group rows in several ways at once (GROUPING SETS)", ""},
		{"select string_agg(id, ',') «within» group (order by id) from stdin", "quern cannot sort the rows of a group after the call (WITHIN GROUP)", ""},
		{"select count(*) «over» () from stdin", "quern cannot compare a row with the rows around it (OVER)", ""},
		{"select tag from «unnest»(tags) as t(tag)", "quern cannot read an UNNEST as the first table of FROM", ""},
		{"select key from «json_each»(stdin)", "quern cannot read a json_each as the first table of FROM", ""},
		{"select key from stdin, json_each(deps«,» '$.a')", "quern cannot open what a value has at a path with json_each", ""},
		{"select k from stdin, json_each(deps) as d(k, v, t, «a»)", "quern cannot name more than the 3 columns of json_each", ""},
		{"select id from stdin, json_each(deps) «with ordinality»", "quern cannot number the elements of a list (WITH ORDINALITY)", ""},
		{"select id from stdin left join json_each(deps) «on key = 'x'»", "quern cannot join on a condition (ON)", ""},
		{"select key from stdin, «json_tree»(deps)", "quern cannot look at every depth of a JSON (json_tree)", ""},
		{"select key from «json_tree»(stdin)", "quern cannot look at every depth of a JSON (json_tree)", ""},
		{"select key from stdin, lateral «json_tree»(deps)", "quern cannot look at every depth of a JSON (json_tree)", ""},
		{"select id, tag from stdin, unnest(tags) «with ordinality» as t(tag, n)", "quern cannot number the elements of a list (WITH ORDINALITY)", ""},
		{"select id, tag from stdin join unnest(tags) as t(tag) «on tag = id»", "quern cannot join on a condition (ON)", ""},
		{"select id, tag from stdin left join unnest(tags) as t(tag) «on false»", "quern cannot join on a condition (ON)", ""},
		{"select id from stdin, unnest(tags) as t(tag), «lateral» (select tag)", "quern cannot run a query for each row (LATERAL)", ""},
		{"select id from stdin, unnest(tags) as t(tag), «other»", "quern cannot read a second table in FROM", ""},
		{"select id from stdin, unnest(tags) as t(tag) «join» other on true", "quern cannot join tables (JOIN)", ""},
		{"select id from stdin «right» join unnest(tags) as t(tag) on true", "quern cannot join tables (JOIN)", ""},
		{"select id, unnest(tags, recursive «:=» true) from stdin", "quern cannot name an argument (:=)", ""},
		{"select id from stdin where 'x' «= some»(repos)", "quern cannot read = SOME", "select id from stdin where 'x' = any(repos)"},
		{"select id from stdin where 'x' «= all»(repos)", "quern cannot compare a value with a list (= ALL)", ""},
		{"select id from stdin where n «< any»(repos)", "quern cannot compare a value with a list (< ANY)", ""},
		{"select id from stdin where n is null «<> any»(repos)", "quern cannot compare a value with a list (<> ANY)", ""},
		{"select id from stdin where 'x' = any(repos) «= any»(flags) or done", "quern cannot read ANY right after = ANY", "select id from stdin where ('x' = any(repos)) = any(flags) or done"},
		{"select id from stdin where 'x' = any «(»select lane from stdin)", "quern cannot run a query inside a query", ""},
		{"select id from stdin where «repos.len»() > 0", "quern cannot read a call with a dot in front of the function", "select id from stdin where len(repos) > 0"},
		{"select id from stdin where «repos.list_contains»('x')", "quern cannot read a call with a dot in front of the function", "select id from stdin where list_contains(repos, 'x')"},
		{"select repos[1:4«:»2] from stdin", "quern cannot take every other element of a slice ([a:b:step])", ""},
		{"select id from stdin where repos «&&» ['x']", "quern cannot test whether two lists overlap (&&)", ""},
		{"select id from stdin where done «&&» n = 1", "quern cannot test whether two lists overlap (&&)", "select id from stdin where done and n = 1"},
		{"select «[»n, 1] from stdin", "quern cannot make a list ([…])", ""},
		{"select «{»'a': n} from stdin", "quern cannot make an object ({…})", ""},
		{"select «map» {'a': n} from stdin", "quern cannot make an object (MAP)", ""},
		{"select «(n,» id) from stdin", "quern cannot make a row of values", ""},
		{"select «row»(n, id) from stdin", "quern cannot make a row of values (ROW)", ""},
		{"select «array»[n] from stdin", "quern cannot make a list (ARRAY […])", ""},
		{"select «case» when n = 1 then 'one' end from stdin", "quern cannot choose between values (CASE)", ""},
		{"select «case» [x for x in a] when a then 'same' end from stdin", "quern cannot choose between values (CASE)", ""},
		{"select lane «||» '!' from stdin", "quern cannot join texts with ||", ""},
		{"select substring(lane «from» 1 for 2) from stdin", "quern cannot read FROM inside SUBSTRING", "select substring(lane, 1, 2) from stdin"},
		{"select trim(«both» 'r' from lane) from stdin", "quern cannot read BOTH inside TRIM", "select trim(lane, 'r') from stdin"},
		// BOTH takes FROM after it.
		{"select trim(«both» from lane) from stdin", "quern cannot read BOTH inside TRIM", "select trim(lane) from stdin"},
		// A column named escape or between can be the characters.
		{"select trim(«leading» escape from lane) from stdin", "quern cannot read LEADING inside TRIM", "select ltrim(lane, escape) from stdin"},
		{"select trim(«both» between) from stdin", "quern cannot read BOTH inside TRIM", ""},
		{"select id from stdin where lane «~» '^r'", "quern cannot match a regular expression with ~", "select id from stdin where regexp_matches(lane, '^r')"},
		// After the key of ->>, an operator takes the chain; the last -> takes it into the key.
		{"select id from stdin where meta->'o'->>'k' «~» '^r'", "quern cannot match a regular expression with ~", "select id from stdin where regexp_matches(meta->'o'->>'k', '^r')"},
		{"select id from stdin where meta->'o' «~» '^r'", "quern cannot match a regular expression with ~", "select id from stdin where meta->regexp_matches('o', '^r')"},
		// ~ is looser than an arrow after it too, and ^@ is not.
		{"select id from stdin where lane «~» meta->>'k'", "quern cannot match a regular expression with ~", "select id from stdin where regexp_matches(lane, meta->>'k')"},
		{"select id from stdin where lane «^@» meta->>'k'", "quern cannot test how a text starts with ^@", "select id from stdin where starts_with(lane, meta)->>'k'"},
		{"select id from stdin where lane «similar» to 'r.*'", "quern cannot match with SIMILAR TO", "select id from stdin where regexp_matches(lane, '^(?:r.*)$')"},
		{"select updated «+» interval '1 day' from stdin", "quern cannot calculate (+)", ""},
		{"select «interval» '1 day' from stdin", "quern cannot calculate with a length of time (INTERVAL)", ""},
		{"select «extract»(year from updated) from stdin", "quern cannot take a part out of a date (EXTRACT) in this version: date_part('year', updated) takes the same part", ""},
		{"select «extract»(Hour from o.at) from stdin", "quern cannot take a part out of a date (EXTRACT) in this version: date_part('hour', o.at) takes the same part", ""},
		{"select «int '10'» from stdin", "quern cannot read a string with the type int in front of it", "select '10'::int from stdin"},
		{"select id from stdin where updated >= «timestamp_s '2026-12-16'»", "quern cannot read a string with the type timestamp_s in front of it", "select id from stdin where updated >= '2026-12-16'"},
		{"select id from stdin where due < «timestamp(3) '2026-12-16 10:00:00'»", "quern cannot read a string with the type timestamp(3) in front of it", ""},
		{"select «varchar 'a'» from stdin", "quern cannot read a string with the type varchar in front of it", "select 'a'::varchar from stdin"},
		{"select «main.date '2026-12-16'» from stdin", "quern cannot read a string with the type main.date in front of it", ""},
		{`select «"timestamp" with time zone '2026-12-16'» from stdin`, `quern cannot read a string with the type "timestamp" with time zone in front of it`, ""},
		{"select date «e'2026-12-16'» from stdin", "quern cannot read a string with escapes (e'…')", "select date '2026-12-16' from stdin"},
		{"select «decimal(3, 1) '2.5'» from stdin", "quern cannot read a string with the type decimal(3, 1) in front of it", "select '2.5'::decimal(3, 1) from stdin"},
		{"select updated «at» time zone 'UTC' from stdin", "quern cannot convert a time to a time zone in the query (AT TIME ZONE)", ""},
		{"select n «+» 1 from stdin", "quern cannot calculate (+)", ""},
		{"select «+»n from stdin", "quern cannot read a + in front of a value", "select n from stdin"},
		{"select -«+»-n from stdin", "quern cannot read a + in front of a value", "select - -n from stdin"},
		{"select «@»n from stdin", "quern cannot calculate (@)", ""},
		{"select n::«float» from stdin", "quern cannot convert to float", ""},
		{"select cast(n as «Time  With time zone») from stdin", "quern cannot convert to Time With time zone", ""},
		{"select try_cast(n as «decimal(3, 1)[]») from stdin", "quern cannot convert to decimal(3, 1)[]", ""},
		{"select n::«int(4)» from stdin", "quern cannot convert to int(4)", ""},
		{"select n::«smallint» from stdin", "quern cannot convert to smallint", ""},
		{`select n::«"double precision"» from stdin`, `quern cannot convert to "double precision"`, ""},
		{"select n::«varchar(3)» from stdin", "quern cannot convert to varchar(3)", "select n::varchar from stdin"},
		{"select n::«varchar[]» from stdin", "quern cannot convert to varchar[]", ""},
		{"select n::«timestamp(3)» from stdin", "quern cannot convert to timestamp(3)", ""},
		{"select n::«timestamp_ns» from stdin", "quern cannot convert to timestamp_ns", ""},
		{`select n::«"character"» from stdin`, `quern cannot convert to "character"`, ""},
		{`select n::«"timestamp without time zone"» from stdin`, `quern cannot convert to "timestamp without time zone"`, ""},
		{"select n::«main.date» from stdin", "quern cannot convert to main.date", ""},
		{"select n::«struct(a int)» from stdin", "quern cannot convert to struct(a int)", ""},
		{"select id from stdin where n is null::«real» = 1", "quern cannot convert to real", ""},
		{"select id from stdin where n in (1)::«real» = 1", "quern cannot convert to real", ""},
		{"select «n::varchar.length»() from stdin", "quern cannot read a call with a dot in front of the function", "select length(n::varchar) from stdin"},
		{"select id from stdin where n «between» 1 and 2 or done", "quern cannot read BETWEEN", "select id from stdin where (n >= 1 and n <= 2) or done"},
		{"select id from stdin where n «not between» 1 and 2", "quern cannot read BETWEEN", "select id from stdin where (n < 1 or n > 2)"},
		{"select id from stdin where n «between» meta->>'a' and meta->>'b'", "quern cannot read BETWEEN", "select id from stdin where (n >= meta->>'a' and n <= meta->>'b')"},
		{"select id from stdin where n in «(»)", "quern cannot read IN with an empty list", ""},
		{`select «e'a\nb'» from stdin`, "quern cannot read a string with escapes (e'…')", "select 'a\nb' from stdin"},
		{"select «x'41'» from stdin", "quern cannot read a string of bytes (x'…')", ""},
		{"select «'a'\n 'b'» from stdin", "quern cannot join the two parts of a string that has a line break between them", "select 'ab' from stdin"},
		{"select lane «collate» nocase from stdin", "quern cannot compare texts by the rules of a language (COLLATE)", ""},
		{"select a from stdin order by lane «collate» nocase desc", "quern cannot compare texts by the rules of a language (COLLATE)", "select a from stdin order by lower(lane) desc"},
		{"select «#»1 from stdin", "quern cannot name a column by its number (#1)", ""},
		{"select * exclude (id) «replace» (1 as n) from stdin", "quern cannot change a column inside * (REPLACE)", ""},
		{"select «* exclude (id) x» from stdin", "quern cannot give one alias to all the columns of *", ""},
		{"select «* exclude (id) like» 'l%' from stdin", "quern cannot calculate with *", ""},
		{"from stdin select * «except» select * from stdin", "quern cannot combine two queries (EXCEPT)", ""},
		{"from stdin select * «except» (from stdin)", "quern cannot combine two queries (EXCEPT)", ""},
		{"select * «replace» (1 as n) from stdin", "quern cannot change a column inside * (REPLACE)", ""},
		{"select «* like» 'i%' from stdin", "quern cannot calculate with *", ""},
		{"select «* as» x from stdin", "quern cannot give one alias to all the columns of *", ""},
		{"select n «operator»(+) 1 from stdin", "quern cannot name an operator (OPERATOR)", ""},
		{"select id from stdin where n = «(»select max(n) from stdin)", "quern cannot run a query inside a query", ""},
		{"select id from stdin where id in «(»select id from other)", "quern cannot run a query inside a query", ""},
		// DuckDB reads these as queries too: DESC alone lists the tables, and the
		// table nulls follows FROM.
		{"select id from stdin where 'a' in «(»desc)", "quern cannot run a query inside a query", ""},
		{"select id from stdin where id in «(»from nulls first)", "quern cannot run a query inside a query", ""},
		// The value after CASE can start with a sign.
		{"select «case» - n when 1 then 2 end from stdin", "quern cannot choose between values (CASE)", ""},
		// CASE is the keyword where a WHEN follows it, whatever its value starts
		// with: a name that can end a value or go on with one, or NOT.
		{"select «case» if when 1 then 'one' end from stdin", "quern cannot choose between values (CASE)", ""},
		{"select «case» between when 2 then 1 end from stdin", "quern cannot choose between values (CASE)", ""},
		{"select «case» escape when 3 then 1 end from stdin", "quern cannot choose between values (CASE)", ""},
		{"select «case» if + 1 when 2 then 'two' end from stdin", "quern cannot choose between values (CASE)", ""},
		{"select «case» ascending is null when false then 1 end from stdin", "quern cannot choose between values (CASE)", ""},
		{"select «case» not between when true then 1 end from stdin", "quern cannot choose between values (CASE)", ""},
		{"select «case» case when n = 1 then 2 end when 2 then 3 end from stdin", "quern cannot choose between values (CASE)", ""},
		{"select id from stdin where «exists» (select 1)", "quern cannot run a query inside a query (EXISTS)", ""},
		{"select id from «(»stdin join other)", "quern cannot read a table in parentheses", ""},
		{"with «recursive» t as (select id from stdin) select * from t", "quern cannot run a query that reads its own rows (WITH RECURSIVE)", "with t as (select id from stdin) select * from t"},
		{"select id from «(»(select id from stdin)) as t", "quern cannot read a query in two pairs of parentheses", ""},
		{"with t as «materialized» (select id from stdin) select * from t", "quern cannot keep the rows of a query of WITH (MATERIALIZED)", "with t as (select id from stdin) select * from t"},
		{"select id from (select id from stdin «union» select id from stdin)", "quern cannot combine two queries (UNION)", ""},
		{"select id, row_number() «over» (order by n) from stdin", "quern cannot compare a row with the rows around it (OVER)", ""},
		{"select id from stdin «window» w as (order by n)", "quern cannot compare a row with the rows around it (WINDOW)", ""},
		{"select id from stdin «qualify» true", "quern cannot compare a row with the rows around it (QUALIFY)", ""},
		{"select id from stdin «join» other using (id)", "quern cannot join tables (JOIN)", ""},
		{"select id from stdin s «left» join other o on s.id = o.id", "quern cannot join tables (JOIN)", ""},
		{"select id from stdin «natural» join other", "quern cannot join tables (JOIN)", ""},
		{"select id from stdin, «other»", "quern cannot read a second table in FROM", ""},
		{"select id from stdin, «lateral» (select 1)", "quern cannot run a query for each row (LATERAL)", ""},
		{"select id from «range»(3)", "quern cannot call a function as the table (range)", ""},
		{"with a as (select id from stdin) «update» a", "quern cannot run UPDATE", ""},
		{"select id from («values» (1)) t(id)", "quern cannot read rows that the query itself has (VALUES)", ""},
		{"select id from «stdin.range»(3)", "quern cannot call a function as the table", ""},
		{"select range from «main.range»(3)", "quern cannot call a function as the table", ""},
		{"select id from «'tasks.json'» where n = 1", "quern cannot open a file or a URL", `quern "select id from stdin where n = 1" < tasks.json`},
		{`select "a b" from «'my dir/a.json'» t where t.id = 'x'`, "quern cannot open a file or a URL", `quern 'select "a b" from stdin t where t.id = '\''x'\''' < "my dir/a.json"`},
		{`select id from «"~/tasks.JSON"»`, "quern cannot open a file or a URL", `quern "select id from stdin" < ~/tasks.JSON`},
		{"select id from «out.tasks.ndjson» as t", "quern cannot open a file or a URL", `quern "select id from stdin as t" < out.tasks.ndjson`},
		{"select id from «'logs/*.json'»", "quern cannot open a file or a URL", ""},
		{"select id from «'https://example.com/a.json'»", "quern cannot open a file or a URL", ""},
		{"select id from «t:» stdin", "quern cannot read the alias of a table in front of it", "select id from stdin as t"},
		{"select id from stdin t«(»id)", "quern cannot rename the columns of a table after its alias", ""},
		{"select id from stdin «tablesample» 50%", "quern cannot take rows at random (TABLESAMPLE)", ""},
		{"select id from stdin «using» sample 1", "quern cannot take rows at random (USING SAMPLE)", ""},
		{"select id from stdin «union» all select id from other", "quern cannot combine two queries (UNION)", ""},
		{"select id from stdin «except» select id from other", "quern cannot combine two queries (EXCEPT)", ""},
		{"select id from stdin «intersect» select id from other", "quern cannot combine two queries (INTERSECT)", ""},
		{"select id from stdin limit 50«%»", "quern cannot take a percentage of the rows (LIMIT)", ""},
		{"select id from stdin limit 50 «percent»", "quern cannot take a percentage of the rows (LIMIT)", ""},
		{"select id from stdin «fetch» first 1 row only", "quern cannot read FETCH", "select id from stdin limit 1"},
		{"«(»select id from stdin)", "quern cannot read a query in parentheses", "select id from stdin"},
		{"select id from stdin; «select» id from other", "quern cannot run two queries at once", ""},
		{"«values» (1)", "quern cannot read rows that the query itself has (VALUES)", ""},
		{"«table» stdin", "quern cannot read TABLE as a query", "select * from stdin"},
		{"select list(id order by «all») from stdin", "quern cannot sort the rows of an aggregate by ALL in this version: DuckDB makes of it one column for each column of the input, each sorted by that column. Name what it sorts by, as in order by id", ""},
		{"select string_agg(id, ', ' order by «all» desc) from stdin", "quern cannot sort the rows of an aggregate by ALL", ""},
		{"«describe» stdin", "quern cannot describe a table (DESCRIBE)", "quern --describe"},
		{"«describe» stdin.tasks", "quern cannot describe a table (DESCRIBE)", "quern --describe stdin.tasks"},
		{"«describe» select lane from stdin", "quern cannot describe a table (DESCRIBE)", "quern --describe"},
		{"«summarize» stdin", "quern cannot describe a table (SUMMARIZE)", "quern --describe"},
		{"«insert» into stdin values (1)", "quern cannot run INSERT", ""},
		{"«update» stdin set n = 1", "quern cannot run UPDATE", ""},
		{"«delete» from stdin", "quern cannot run DELETE", ""},
		{"«create» table t(id int)", "quern cannot run CREATE", ""},
		{"«copy» stdin to 'x.json'", "quern cannot run COPY", ""},
	}, strings.HasPrefix)
}

func duckDBRuns(t testing.TB) string {
	t.Helper()
	data, err := os.ReadFile("testdata/duckdb-runs.sql")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// statements splits a text in the form of testdata/duckdb-runs.sql.
func statements(text string) []string {
	var out []string
	statement := ""
	for line := range strings.Lines(text) {
		if statement == "" && (strings.HasPrefix(line, "--") || strings.TrimSpace(line) == "") {
			continue
		}
		statement += line
		if strings.HasSuffix(line, ";\n") {
			out = append(out, strings.TrimSuffix(statement, "\n"))
			statement = ""
		}
	}
	return out
}

func TestParse_DuckDBRunsIt(t *testing.T) {
	for _, sql := range statements(duckDBRuns(t)) {
		_, err := Parse(sql)
		if err == nil {
			continue
		}
		if de, ok := errors.AsType[*diag.Error](err); !ok || de.Kind != diag.UnsupportedSyntax {
			t.Errorf("Parse(%q) = %v, want a tree or %s", sql, err, diag.UnsupportedSyntax)
		}
	}
}

func TestParse_ReadsTheWholeFirstStage(t *testing.T) {
	_, text, _ := strings.Cut(duckDBRuns(t), "\n-- the first stage")
	text, _, found := strings.Cut(text, "\n-- the second stage")
	if !found {
		t.Fatal("the list has no line that starts the second stage")
	}
	for _, sql := range statements("--" + text + "\n") {
		if _, err := Parse(sql); err != nil {
			t.Errorf("Parse(%q): %v", sql, err)
		}
	}
}

// Every level below is one that DuckDB counts, too, and DuckDB stops at 1000.
func TestParse_Depth(t *testing.T) {
	cases := []struct {
		name  string
		level func(n int) string
	}{
		{"parentheses", func(n int) string { return strings.Repeat("(", n) + "n" + strings.Repeat(")", n) }},
		{"not", func(n int) string { return strings.Repeat("not ", n) + "done" }},
		{"not after =", func(n int) string { return "done" + strings.Repeat(" = not done", n) }},
		{"signs", func(n int) string { return strings.Repeat("- ", n) + "n" }},
		{"calls", func(n int) string { return strings.Repeat("coalesce(", n) + "n" + strings.Repeat(")", n) }},
		{"in", func(n int) string { return "n" + strings.Repeat(" in (1)", n) }},
		{"in inside in", func(n int) string { return strings.Repeat("n in (", n) + "1" + strings.Repeat(")", n) }},
		{"is null", func(n int) string { return "n" + strings.Repeat(" is null", n) }},
		{"is true", func(n int) string { return "done" + strings.Repeat(" is true", n) }},
		{"= any", func(n int) string { return "n is null" + strings.Repeat(" = any(repos)", n) }},
		{"= any inside = any", func(n int) string { return strings.Repeat("n = any(", n) + "repos" + strings.Repeat(")", n) }},
		{"casts", func(n int) string { return "n" + strings.Repeat("::text", n) }},
		{"a cast in a cast", func(n int) string { return strings.Repeat("cast(", n) + "n" + strings.Repeat(" as text)", n) }},
		{"casts after in", func(n int) string { return "n in (1)" + strings.Repeat("::text", n) }},
		{"casts after is null", func(n int) string { return "n is null" + strings.Repeat("::text", n) }},
		{"indexes", func(n int) string { return "repos" + strings.Repeat("[1]", n) }},
		{"an index in an index", func(n int) string { return strings.Repeat("repos[", n) + "1" + strings.Repeat("]", n) }},
		{"fields", func(n int) string { return "(facet)" + strings.Repeat(".w", n) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := Parse("from stdin where " + c.level(1000)); err != nil {
				t.Errorf("1000 levels: %v", err)
			}
			_, err := Parse("from stdin where " + c.level(100_000))
			if err == nil || !strings.Contains(err.Error(), "nested more than") {
				t.Errorf("100000 levels: error %v, want one about the depth", err)
			}
		})
	}
	// DuckDB 2.0.1 runs 999 queries, one inside the other, and stops at 1000.
	inside := func(n int) string {
		return strings.Repeat("select id from (", n) + "select id from stdin" + strings.Repeat(")", n)
	}
	if _, err := Parse(inside(999)); err != nil {
		t.Errorf("999 queries in FROM: %v", err)
	}
	if _, err := Parse(inside(100_000)); err == nil || !strings.Contains(err.Error(), "inside more than") {
		t.Errorf("100000 queries in FROM: error %v, want one about the depth", err)
	}
	if _, err := Parse("from stdin where n = 1" + strings.Repeat(" or n = 1", 100_000)); err != nil {
		t.Errorf("a chain of OR is no nesting: %v", err)
	}
}

func FuzzParse(f *testing.F) {
	for _, sql := range statements(duckDBRuns(f)) {
		f.Add(sql)
	}
	for _, sql := range []string{
		"", ";", "select", "select 1.5.2", "select 'a", `select "a`, "select $a$b", "select /* a", "select \xff",
		"select a['b'].c.0", "from stdin where a!=-1", "from stdin where 1 < n < 3 and n between 1 and",
		"from stdin limit 1, 2", "from stdin limit 1 where n = 1 order by 1", "select date(1)[2] '3'", "select 件名\u3000from stdin",
		"select a from stdin where count(*) > 1", "select a, count(*) from stdin where 'a' not in b and 'a' not in c group by 1",
	} {
		f.Add(sql)
	}
	f.Fuzz(func(t *testing.T, sql string) {
		q, err := Parse(sql)
		if err != nil {
			de, ok := errors.AsType[*diag.Error](err)
			if !ok || de.Kind != diag.SQLSyntax && de.Kind != diag.UnsupportedSyntax {
				t.Fatalf("Parse(%q): the error is %#v", sql, err)
			}
			if de.Span == nil || de.Span.Offset < 0 || de.Span.Length < 0 || de.Span.End() > len(sql) {
				t.Fatalf("Parse(%q): the span of the error is %+v", sql, de.Span)
			}
			return
		}
		if len(q.Select) == 0 {
			t.Fatalf("Parse(%q): the select list is empty", sql)
		}
		inside := func(outer, inner diag.Span) {
			if inner.Length <= 0 || inner.Offset < outer.Offset || inner.End() > outer.End() {
				t.Fatalf("Parse(%q): the span %+v is not inside %+v", sql, inner, outer)
			}
		}
		inside(diag.Span{Length: len(sql)}, q.Span)
		var walk func(outer diag.Span, x ast.Expr)
		walk = func(outer diag.Span, x ast.Expr) {
			inside(outer, x.Pos())
			exprs, spans := children(x)
			for _, s := range spans {
				inside(x.Pos(), s)
			}
			for _, child := range exprs {
				walk(x.Pos(), child)
			}
		}
		for _, x := range roots(q) {
			walk(q.Span, x)
		}
	})
}
