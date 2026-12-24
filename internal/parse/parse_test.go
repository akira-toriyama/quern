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
		{"stars", "select *, t.*, id from stdin t", "select *, t.*, id | from stdin as t"},
		{"stars with columns left out", `select * exclude (id, "a b", facet.w,), t.* exclude lane, * except (id), * except 'a b' from stdin t`, `select (* without id "a b" facet.w), (t.* without lane), (* without id), (* without "a b") | from stdin as t`},
		// DuckDB refuses this one. An input can have both keys, so the binder decides.
		{"two spellings of a column left out", "select * exclude (id, ID) from stdin", "select (* without id ID) | from stdin"},
		{"aliases", `select id as x, id y, id "Z z", id as select, id as 'a b', k: id from stdin as t`, `select id as x, id as y, id as "Z z", id as select, id as "a b", id as k | from stdin as t`},
		{"a word that may be an alias only after as", "select id as day from stdin", "select id as day | from stdin"},
		{"all is the default", "select all id from stdin", "select id | from stdin"},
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
		{"limit", "from stdin limit 5", "select * | from stdin | limit 5"},
		{"limit and offset", "from stdin limit 5 offset 2", "select * | from stdin | limit 5 | offset 2"},
		{"offset and limit", "from stdin offset 2 rows limit 5", "select * | from stdin | limit 5 | offset 2"},
		{"limit all", "from stdin limit all", "select * | from stdin"},
		{"everything", "select id, facet.w as w from stdin where done order by id limit 1 offset 2;", "select id, facet.w as w | from stdin | where done | order id | limit 1 | offset 2"},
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
		{"«»", "the query is empty", "select * from stdin"},
		{"« \n»", "the query is empty", "select * from stdin"},
		{"«;»", "the query is empty", "select * from stdin"},
		{"«select» from stdin", "SELECT names no column", "select * from stdin"},
		{"«select»", "SELECT names no column", "select *"},
		{"select id from«»", "FROM names no table", "select id from stdin"},
		{"select id from «where» n = 1", "FROM names no table", "select id from stdin where n = 1"},
		{"select «,»id from stdin", "expected a column or a value, found `,`", ""},
		{"select n::«decimal(39)» from stdin", "a DECIMAL has a width from 1 to 38 and a scale of at most the width: decimal(18, 3)", ""},
		{"select n::«numeric(5, 6)» from stdin", "a DECIMAL has a width from 1 to 38 and a scale of at most the width: decimal(18, 3)", ""},
		{"select n::«decimal(0, 0)» from stdin", "a DECIMAL has a width from 1 to 38 and a scale of at most the width: decimal(18, 3)", ""},
		{"select n::«decimal(5, -1)» from stdin", "a DECIMAL takes a width and a scale, two whole numbers: decimal(18, 3)", ""},
		{"select n::«decimal(5.0)» from stdin", "a DECIMAL takes a width and a scale, two whole numbers: decimal(18, 3)", ""},
		{"select n::«decimal(5 2)» from stdin", "a DECIMAL takes a width and a scale, two whole numbers: decimal(18, 3)", ""},
		{"select n::«decimal(5, 1, 2)» from stdin", "a DECIMAL takes a width and a scale, two whole numbers: decimal(18, 3)", ""},
		{"select n::«decimal('5')» from stdin", "a DECIMAL takes a width and a scale, two whole numbers: decimal(18, 3)", ""},
		{"select id,«,» lane from stdin", "expected a column or a value, found `,`", ""},
		{"select id lane «n» from stdin", "expected a comma or FROM, found `n`", ""},
		{"select id «day» from stdin", "day needs AS in front of it to be a column alias", "select id as day from stdin"},
		{"select id «'x'» from stdin", "expected a comma or FROM, found `'x'`", ""},
		{"select id, «group» from stdin", "GROUP is a keyword: a column with this name needs double quotes", `select id, "group" from stdin`},
		{"select «end» from stdin", "END is a keyword: a column with this name needs double quotes", `select "end" from stdin`},
		{"select «default» from stdin", "DEFAULT is a keyword: a column with this name needs double quotes", `select "default" from stdin`},
		{"select «.»id from stdin", "a column has no dot in front of it", "select id from stdin"},
		{"select repos«.0» from stdin", "a list element is read with [n], and the first one is [1]", "select repos[1] from stdin"},
		{"select repos«[]» from stdin", "the brackets need an index, and the first element is [1]", ""},
		{"select repos[1 «from» stdin", "expected ], found `from`", ""},
		{"select repos«[»1", "the [ that opens here is never closed", ""},
		{"select (id «from» stdin", "expected ), found `from`", ""},
		{"select «(»id", "the ( that opens here is never closed", ""},
		{"select id«)» from stdin", "expected a comma or FROM, found `)`", ""},
		{"select facet. «,» id from stdin", "expected a name after the dot, found `,`", ""},
		{"select «stdin.repos.*» from stdin", "only a table name can stand in front of .*", ""},
		{"select id as «,» n from stdin", "expected a name after AS, found `,`", ""},
		{"select «int»(n) from stdin", "int is not a function", ""},
		{"select «coalesce()» from stdin", "coalesce needs an argument", ""},
		{"select coalesce(n «1») from stdin", "expected a comma or ), found `1`", ""},
		{`select «""» from stdin`, "a name cannot be empty", ""},
		{`select «"id from stdin»`, `the quoted name that starts here has no closing "`, ""},
		{"select «'id from stdin»", "the string that starts here has no closing ' (a ' inside a string is written '')", ""},
		{"select «$$id from stdin»", "the string that starts here has no closing $$", ""},
		{"select id «/* from stdin»", "the comment that starts here has no closing */", ""},
		{"select «1.5.2» from stdin", "1.5.2 is not a number", ""},
		{"select «1e5e3» from stdin", "1e5e3 is not a number", ""},
		{"select id from stdin where«»", "the query ends too early: expected a column or a value", ""},
		{"select id from stdin where «and» n = 1", "expected a column or a value, found `and`", ""},
		{"select id from stdin where n = 1 and«»", "the query ends too early: expected a column or a value", ""},
		{"select id from stdin where n =«»", "the query ends too early: expected a column or a value", ""},
		{"select id from stdin where «=» 1", "expected a column or a value, found `=`", ""},
		{"select id from stdin where lane «'ready'»", "expected an operator, AND, OR or the next clause, found `'ready'`", ""},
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
		{"select id from stdin where done is true «true»", "expected an operator, AND, OR or the next clause, found `true`", ""},
		{"select id from stdin where «n in (1)» = any(repos)", "= ANY cannot follow IN: put what is in front of it in parentheses", "select id from stdin where (n in (1)) = any(repos)"},
		{"select id from stdin where «n is distinct from 1 in (2)» = any(repos)", "= ANY cannot follow IN: put what is in front of it in parentheses", "select id from stdin where (n is distinct from 1 in (2)) = any(repos)"},
		{"select id from stdin where «done = not n in (1)» = any(repos)", "= ANY cannot follow IN: put what is in front of it in parentheses", "select id from stdin where (done = not n in (1)) = any(repos)"},
		{"select id from stdin where n = any«»", "the query ends too early: expected a column or a value", ""},
		{"select id from stdin where lane like «any»(repos)", "expected a column or a value, found `any`", ""},
		{"select «any» from stdin", "ANY is a keyword: a column with this name needs double quotes", `select "any" from stdin`},
		{"select n:: «as» x from stdin", "expected a type, found `as`", ""},
		{"select n::«1» from stdin", "expected a type, found `1`", ""},
		{"select n::«»", "the query ends too early: expected a type", ""},
		{"select cast(n«)» from stdin", "expected AS and a type, found `)`", ""},
		{"select cast(n«,» varchar) from stdin", "expected AS and a type, found `,`", ""},
		{"select cast(n as«)» from stdin", "expected a type, found `)`", ""},
		{"select cast(n as varchar «from» stdin", "expected ), found `from`", ""},
		{"select cast«(»n as varchar", "the ( that opens here is never closed", ""},
		{"select cast(«)» from stdin", "expected a column or a value, found `)`", ""},
		{"select «cast» from stdin", "CAST is a keyword: a column with this name needs double quotes", `select "cast" from stdin`},
		{"select n::timestamp «with» from stdin", "expected a comma or FROM, found `with`", ""},
		{`select n::"timestamp" «with» time zone from stdin`, "expected a comma or FROM, found `with`", ""},
		{"select * exclude («)» from stdin", "expected a column to leave out, found `)`", ""},
		{"select * exclude «from» stdin", "expected a column to leave out, found `from`", ""},
		{"select * exclude (id «lane») from stdin", "expected a comma or ), found `lane`", ""},
		{"select * exclude «(»id", "the ( that opens here is never closed", ""},
		{"select * exclude (facet.«)» from stdin", "expected a name after the dot, found `)`", ""},
		{`select * exclude (id, lane, «"id"») from stdin`, `EXCLUDE names "id" twice`, ""},
		{"select * exclude (id) «exclude» (n) from stdin", "one EXCLUDE takes all the columns: exclude (a, b)", ""},
		{"select id from stdin.«'tasks'»", "expected a name after the dot, found `'tasks'`", ""},
		{"select id from stdin where n is distinct «1»", "expected FROM after IS DISTINCT, found `1`", ""},
		{"select id from stdin where lane in ('ready' «'done'»)", "expected a comma or ), found `'done'`", ""},
		{"select id from stdin where lane in «(»'ready', 'done'", "the ( that opens here is never closed", ""},
		{"select id from stdin where lane in«»", "the query ends too early: expected a column or a value", ""},
		{"select id from stdin where lane like«»", "the query ends too early: expected a column or a value", ""},
		{"select id from stdin where lane like 'a' «like» 'b'", "expected an operator, AND, OR or the next clause, found `like`", ""},
		{"select id from stdin where lane like 'a' escape«»", "the query ends too early: expected a column or a value", ""},
		{"select id from stdin where n = «?»", "a parameter (?) has no value: write the value itself", ""},
		{"select id from stdin where n = «?»;", "a parameter (?) has no value: write the value itself", ""},
		{"select id from stdin where n = «$1»", "a parameter ($1) has no value: write the value itself", ""},
		{"select id from stdin where n = «$n»", "a parameter ($n) has no value: write the value itself", ""},
		{"select id from stdin where n = 1 «where» n = 2", "the query has WHERE twice: join the conditions with AND", ""},
		{"select id from stdin order «id»", "expected BY after ORDER, found `id`", ""},
		{"select id from stdin order by«»", "the query ends too early: expected a column or a value", ""},
		{"select id from stdin order by id desc «asc»", "expected a comma, ASC, DESC or the next clause, found `asc`", ""},
		{"select id from stdin order by id nulls«»", "the query ends too early: expected FIRST or LAST after NULLS", ""},
		{"select id from stdin order by id «where» n = 1", "WHERE goes before ORDER BY", "select id from stdin where n = 1 order by id"},
		{"select id from stdin limit«»", "the query ends too early: expected a column or a value", ""},
		{"select id from stdin limit 1«,» 2", "LIMIT takes one number: the rows to skip go in OFFSET", "select id from stdin limit 2 offset 1"},
		{"select id from stdin limit 1«,»", "LIMIT takes one number: the rows to skip go in OFFSET", ""},
		{"select id from stdin limit 1 «limit» 2", "the query has LIMIT twice", ""},
		{"select id from stdin limit 1 «order» by id", "ORDER BY goes before LIMIT", "select id from stdin order by id limit 1"},
		{"select id from stdin limit 1 «where» n = 1", "WHERE goes before LIMIT", "select id from stdin where n = 1 limit 1"},
		{"select id from stdin limit 1 -- one\n «where» n = 1 offset 2", "WHERE goes before LIMIT", "select id from stdin where n = 1 limit 1 offset 2"},
		{"select id where n = 1 «from» stdin", "FROM goes before WHERE", "select id from stdin where n = 1"},
		{"select id from stdin «from» stdin", "the query has FROM twice", ""},
		{"select id from stdin «and» n = 1", "expected WHERE, ORDER BY, LIMIT or the end of the query, found `and`", ""},
		{"select id from stdin as «where» n = 1", "expected a name after AS, found `where`", ""},
		{"select id from stdin «for» update", "expected WHERE, ORDER BY, LIMIT or the end of the query, found `for`", ""},
		{"from stdin where n = 1 «select» id", "SELECT goes at the start of the query, or right after FROM", ""},
		{"from stdin «select»", "SELECT names no column", "from stdin select *"},
		{"«id», lane from stdin", "a query starts with SELECT, not with `id`", "select id, lane from stdin"},
		{"«*» from stdin", "a query starts with SELECT, not with `*`", "select * from stdin"},
		{"«selct» id from stdin", "a query starts with SELECT, not with `selct`", ""},
		{"«.»[] | .id", "a query starts with SELECT, not with `.`", ""},
		{"select id from stdin; «id»", "expected the end of the query, found `id`", ""},
		{"select «\xff» from stdin", "the query is not valid UTF-8", ""},
	}, func(got, want string) bool { return got == want })
}

// DuckDB 2.0.1 reads all of these queries. The message starts with the name of
// the construct.
func TestParse_UnsupportedSQL(t *testing.T) {
	checkErrors(t, diag.UnsupportedSyntax, []errorCase{
		{"select «distinct» lane from stdin", "SELECT DISTINCT", ""},
		{"select lane from stdin «group» by lane", "GROUP BY", ""},
		{"select lane from stdin «having» true", "HAVING", ""},
		{"select «count(*)» from stdin", "count(*)", ""},
		{"select count(«distinct» lane) from stdin", "DISTINCT inside count(…)", ""},
		{"select string_agg(id, ',' «order» by id) from stdin", "ORDER BY inside string_agg(…)", ""},
		{"select count(id) «filter» (where done) from stdin", "FILTER", ""},
		{"select id from stdin order by «all»", "ORDER BY ALL", ""},
		{"select id, unnest(repos) from stdin, «unnest»(repos) u(repo)", "UNNEST in FROM", ""},
		{"select id from stdin where 'x' «in» repos", "IN without a list in parentheses is not supported yet; to look for a value in a list, write = ANY(…)", "select id from stdin where 'x' = any(repos)"},
		{"select id from stdin where n = 1 and (id) in (1) «in» facet.w or done", "IN without a list in parentheses", "select id from stdin where n = 1 and ((id) in (1)) = any(facet.w) or done"},
		{"select id from stdin where 'x' not «in» repos", "IN without a list in parentheses", ""},
		{"select id from stdin where n «in» 5", "IN without a list in parentheses is not supported yet; to compare with one value, put it in parentheses", "select id from stdin where n in (5)"},
		{"select id from stdin where n «in» -1", "IN without a list in parentheses is not supported yet; to compare with one value, put it in parentheses", "select id from stdin where n in (-1)"},
		{"select id from stdin where lane not «in» facet.w::varchar", "IN without a list in parentheses is not supported yet; to compare with one value, put it in parentheses", "select id from stdin where lane not in (facet.w::varchar)"},
		{"select id from stdin where 'x' «= some»(repos)", "a comparison with SOME", "select id from stdin where 'x' = any(repos)"},
		{"select id from stdin where 'x' «= all»(repos)", "a comparison with ALL", ""},
		{"select id from stdin where n «< any»(repos)", "a comparison with ANY", ""},
		{"select id from stdin where n is null «<> any»(repos)", "a comparison with ANY", ""},
		{"select id from stdin where 'x' = any(repos) «= any»(flags) or done", "a comparison with ANY right after = ANY", "select id from stdin where ('x' = any(repos)) = any(flags) or done"},
		{"select id from stdin where 'x' = any «(»select lane from stdin)", "a subquery", ""},
		{"select id from stdin where «repos.len»() > 0", "a call with a dot in front of the function", "select id from stdin where len(repos) > 0"},
		{"select id from stdin where «repos.list_contains»('x')", "a call with a dot in front of the function", "select id from stdin where list_contains(repos, 'x')"},
		{"select repos[1«:»2] from stdin", "a slice ([a:b])", ""},
		{"select repos[«:»2] from stdin", "a slice ([a:b])", ""},
		{"select list_filter(repos, x «->» x = 'x') from stdin", "the operator ->", ""},
		{"select list_filter(repos, «lambda» x: x = 'x') from stdin", "LAMBDA", ""},
		{"select id from stdin where repos «&&» ['x']", "the operator && (whether two lists overlap) is not supported yet; to join two conditions, write AND", ""},
		{"select id from stdin where done «&&» n = 1", "the operator && (whether two lists overlap) is not supported yet; to join two conditions, write AND", "select id from stdin where done and n = 1"},
		{"select «[»n, 1] from stdin", "a list ([…])", ""},
		{"select «{»'a': n} from stdin", "a struct ({…})", ""},
		{"select «map» {'a': n} from stdin", "MAP", ""},
		{"select «(n,» id) from stdin", "a row of values", ""},
		{"select «row»(n, id) from stdin", "ROW", ""},
		{"select «array»[n] from stdin", "a list (ARRAY […])", ""},
		{"select «case» when n = 1 then 'one' end from stdin", "CASE", ""},
		{"select lane «||» '!' from stdin", "joining strings (||)", ""},
		{"select substring(lane «from» 1 for 2) from stdin", "FROM inside substring(…)", ""},
		{"select trim(«both» 'r' from lane) from stdin", "BOTH inside trim(…)", ""},
		{"select id from stdin where lane «~» '^r'", "a regular expression (~)", ""},
		{"select id from stdin where lane «similar» to 'r.*'", "SIMILAR", ""},
		{"select updated «+» interval '1 day' from stdin", "arithmetic (+)", ""},
		{"select «interval» '1 day' from stdin", "INTERVAL", ""},
		{"select «extract»(year from updated) from stdin", "EXTRACT", ""},
		{"select «int '10'» from stdin", "a string with a type in front of it", ""},
		{"select id from stdin where updated >= «timestamp_s '2026-12-16'»", "a string with a type in front of it is not supported yet; without the type, the string gets the type of what it is compared with", "select id from stdin where updated >= '2026-12-16'"},
		{"select id from stdin where due < «timestamp(3) '2026-12-16 10:00:00'»", "a string with a type in front of it is not supported yet; without the type, the string gets the type of what it is compared with", ""},
		{"select «varchar 'a'» from stdin", "a string with a type in front of it", ""},
		{"select «main.date '2026-12-16'» from stdin", "a string with a type in front of it", ""},
		{`select «"timestamp" with time zone '2026-12-16'» from stdin`, "a string with a type in front of it", ""},
		{`select date «e'2026-12-16'» from stdin`, "a string with escapes (e'…')", ""},
		{"select «decimal(3, 1) '2.5'» from stdin", "a string with a type in front of it", ""},
		{"select updated «at» time zone 'UTC' from stdin", "AT TIME ZONE", ""},
		{"select n «+» 1 from stdin", "arithmetic (+)", ""},
		{"select «+»n from stdin", "a + in front of a value", "select n from stdin"},
		{"select n «->» 'a' from stdin", "the operator ->", ""},
		{"select «@»n from stdin", "the operator @", ""},
		{"select n::«float» from stdin", "a cast to float is not supported yet; quern converts to varchar, boolean, integer, bigint, hugeint, double, decimal, date, time, timestamp, timestamptz and uuid", ""},
		{"select cast(n as «Time  With time zone») from stdin", "a cast to Time With time zone", ""},
		{"select try_cast(n as «decimal(3, 1)[]») from stdin", "a cast to decimal(3, 1)[]", ""},
		{"select n::«int(4)» from stdin", "a cast to int(4)", ""},
		{"select n::«smallint» from stdin", "a cast to smallint", ""},
		{`select n::«"double precision"» from stdin`, `a cast to "double precision"`, ""},
		{"select n::«varchar(3)» from stdin", "a cast to varchar(3)", ""},
		{"select n::«varchar[]» from stdin", "a cast to varchar[]", ""},
		{"select n::«timestamp(3)» from stdin", "a cast to timestamp(3)", ""},
		{"select n::«timestamp_ns» from stdin", "a cast to timestamp_ns", ""},
		{`select n::«"character"» from stdin`, `a cast to "character"`, ""},
		{`select n::«"timestamp without time zone"» from stdin`, `a cast to "timestamp without time zone"`, ""},
		{"select n::«main.date» from stdin", "a cast to main.date", ""},
		{"select n::«struct(a int)» from stdin", "a cast to struct(a int)", ""},
		{"select id from stdin where n is null::«real» = 1", "a cast to real", ""},
		{"select id from stdin where n in (1)::«real» = 1", "a cast to real", ""},
		{"select «n::varchar.length»() from stdin", "a call with a dot in front of the function", "select length(n::varchar) from stdin"},
		{"select id from stdin where n «between» 1 and 2 or done", "BETWEEN", "select id from stdin where (n >= 1 and n <= 2) or done"},
		{"select id from stdin where n «not between» 1 and 2", "BETWEEN", "select id from stdin where (n < 1 or n > 2)"},
		{"select id from stdin where n in «(»)", "IN with an empty list", ""},
		{`select «e'a\nb'» from stdin`, "a string with escapes (e'…')", ""},
		{"select «x'41'» from stdin", "a BLOB (x'…')", ""},
		{"select «'a'\n 'b'» from stdin", "a string in two parts", ""},
		{"select lane «collate» nocase from stdin", "COLLATE", ""},
		{"select «#»1 from stdin", "a column number (#1)", ""},
		{"select * exclude (id) «replace» (1 as n) from stdin", "* REPLACE", ""},
		{"select «* exclude (id) x» from stdin", "an alias for *", ""},
		{"select «* exclude (id) like» 'l%' from stdin", "* in an expression", ""},
		{"from stdin select * «except» select * from stdin", "EXCEPT", ""},
		{"from stdin select * «except» (from stdin)", "EXCEPT", ""},
		{"select * «replace» (1 as n) from stdin", "* REPLACE", ""},
		{"select «* like» 'i%' from stdin", "* in an expression", ""},
		{"select «* as» x from stdin", "an alias for *", ""},
		{"select n «operator»(+) 1 from stdin", "OPERATOR", ""},
		{"select id from stdin where n = «(»select max(n) from stdin)", "a subquery", ""},
		{"select id from stdin where id in «(»select id from other)", "a subquery", ""},
		{"select id from stdin where «exists» (select 1)", "a subquery (EXISTS)", ""},
		{"select id from «(»select id from stdin)", "a subquery in FROM", ""},
		{"select id from «(»stdin join other)", "a parenthesis in FROM", ""},
		{"«with» t as (select 1) select * from t", "WITH", ""},
		{"select id, row_number() «over» (order by n) from stdin", "a window function (OVER)", ""},
		{"select id from stdin «window» w as (order by n)", "WINDOW", ""},
		{"select id from stdin «qualify» true", "QUALIFY", ""},
		{"select id from stdin «join» other using (id)", "JOIN", ""},
		{"select id from stdin s «left» join other o on s.id = o.id", "JOIN", ""},
		{"select id from stdin «natural» join other", "JOIN", ""},
		{"select id from stdin, «other»", "a second table in FROM", ""},
		{"select id from stdin, «lateral» (select 1)", "a second table in FROM", ""},
		{"select id from «range»(3)", "a function in FROM", ""},
		{"select id from «(»values (1)) t(id)", "a subquery in FROM", ""},
		{"select id from «stdin.range»(3)", "a function in FROM", ""},
		{"select range from «main.range»(3)", "a function in FROM", ""},
		{"select id from «'tasks.json'» where n = 1", "a file as the table (quern reads the JSON from standard input)", `quern "select id from stdin where n = 1" < tasks.json`},
		{`select "a b" from «'my dir/a.json'» t where t.id = 'x'`, "a file as the table (quern reads the JSON from standard input)", `quern 'select "a b" from stdin t where t.id = '\''x'\''' < "my dir/a.json"`},
		{`select id from «"~/tasks.JSON"»`, "a file as the table (quern reads the JSON from standard input)", "quern \"select id from stdin\" < ~/tasks.JSON"},
		{"select id from «out.tasks.ndjson» as t", "a file as the table (quern reads the JSON from standard input)", `quern "select id from stdin as t" < out.tasks.ndjson`},
		{"select id from «'logs/*.json'»", "a file as the table (quern reads the JSON from standard input)", ""},
		{"select id from «'https://example.com/a.json'»", "a file as the table (quern reads the JSON from standard input)", ""},
		{"select id from «t:» stdin", "a table alias in front of the table", ""},
		{"select id from stdin t«(»id)", "a list of column names after a table alias", ""},
		{"select id from stdin «tablesample» 50%", "TABLESAMPLE", ""},
		{"select id from stdin «using» sample 1", "USING SAMPLE", ""},
		{"select id from stdin «union» all select id from other", "UNION", ""},
		{"select id from stdin «except» select id from other", "EXCEPT", ""},
		{"select id from stdin «intersect» select id from other", "INTERSECT", ""},
		{"select id from stdin limit 50«%»", "LIMIT with a percentage", ""},
		{"select id from stdin limit 50 «percent»", "LIMIT with a percentage", ""},
		{"select id from stdin «fetch» first 1 row only", "FETCH", ""},
		{"«(»select id from stdin)", "a query in parentheses", ""},
		{"select id from stdin; «select» id from other", "more than one statement", ""},
		{"«values» (1)", "VALUES", ""},
		{"«table» stdin", "TABLE", ""},
		{"«describe» stdin", "DESCRIBE", ""},
		{"«insert» into stdin values (1)", "INSERT is not supported: quern only reads", ""},
		{"«update» stdin set n = 1", "UPDATE is not supported: quern only reads", ""},
		{"«delete» from stdin", "DELETE is not supported: quern only reads", ""},
		{"«create» table t(id int)", "CREATE is not supported: quern only reads", ""},
		{"«copy» stdin to 'x.json'", "COPY is not supported: quern only reads", ""},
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
