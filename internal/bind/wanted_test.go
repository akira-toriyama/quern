package bind

import (
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/plan"
)

// dumpWanted prints what the operators of a plan are asked by the queries around
// them (plan.Node, Wanted), from the result to the input, with <- where the rows
// of another query begin. An operator that is asked nothing is left out.
func dumpWanted(q *plan.Query) string {
	var out []string
	add := func(name string, wanted plan.Expr) {
		if wanted != nil {
			out = append(out, name+" "+dumpExpr(wanted))
		}
	}
	for n := q.Root; n != nil; {
		switch x := n.(type) {
		case *plan.Scan:
			if n = x.From; n != nil {
				out = append(out, "<-")
			}
		case *plan.Project:
			add("list", x.Wanted)
			n = x.Input
		case *plan.Limit:
			n = x.Input
		case *plan.Sort:
			add("sort", x.Wanted)
			n = x.Input
		case *plan.DistinctRows:
			add("distinct", x.Wanted)
			n = x.Input
		case *plan.Filter:
			name := "where"
			if !fromRows(x.Input) {
				name = "having"
			}
			add(name, x.Wanted)
			n = x.Input
		case *plan.Aggregate:
			add("group", x.Wanted)
			n = x.Input
		case *plan.Unnest:
			add("unnest", x.Wanted)
			n = x.Input
		default:
			n = nil
		}
	}
	return strings.Join(out, " | ")
}

// An operator of a query in FROM or of WITH is asked the sides of the WHERE of
// the queries around it that DuckDB 2.0.1 tests below it, and an operator of any
// query the sides of its own WHERE and HAVING that read no column (wanted.go has
// the rules, and testdata/parity/subquery.json the queries that show them).
func TestWanted(t *testing.T) {
	for _, c := range []struct{ name, sql, want string }{
		{"nothing, without a query around it", "select id from stdin where lane = 'done' order by n", ""},
		{"below order by", "select k from (select id as k, lane as l from stdin order by n) where l = 'done'", "<- | list (lane#1 = 'done') | sort (lane#1 = 'done')"},
		{"below distinct", "select k from (select distinct id as k, lane as l from stdin) where l = 'done'", "<- | list (lane#1 = 'done') | distinct (lane#1 = 'done')"},
		{"the where of the inner query too", "select k from (select id as k, lane as l from stdin where n > 1 order by n) where l = 'done'", "<- | list (lane#1 = 'done') | sort (lane#1 = 'done') | where (lane#1 = 'done')"},
		{"its own where goes into the query below it", "select k from (select k, l from (select id as k, lane as l from stdin order by n) as a where l = 'done' order by k) as b where k <> 'a'", "<- | list (k#0 != 'a') | sort (k#0 != 'a') | where (k#0 != 'a') | <- | list ((id#0 != 'a') and (lane#1 = 'done')) | sort ((id#0 != 'a') and (lane#1 = 'done'))"},
		{"a side that can fail stays", "select k from (select id as k, lane as l from stdin order by n) where l::int = 1 and k <> 'a'", "<- | list (id#0 != 'a') | sort (id#0 != 'a')"},
		{"it is asked of what the outer query wrote", "select k from (select id::int as k, lane as l from stdin order by n) where k > 1", "<- | list (id#0::INTEGER > 1:INTEGER) | sort (id#0::INTEGER > 1:INTEGER)"},
		{"a limit lets nothing through", "select k from (select id as k, lane as l from stdin order by n limit 5) where l = 'done'", "<-"},
		{"but a side that reads no column", "select k from (select id as k, lane as l from stdin where n > 1 order by n limit 5) where l = 'done' and 1 = 2", "where (1:INTEGER = 2:INTEGER) | <- | list (1:INTEGER = 2:INTEGER) | sort (1:INTEGER = 2:INTEGER) | where (1:INTEGER = 2:INTEGER)"},
		{"a side on a key goes below group by", "select l from (select lane as l, max(n) as most from stdin where n > 1 group by lane having max(n) > 2) where l = 'done' and most > 3", "<- | list ((lane#0 = 'done') and (max(n)#1 > 3:BIGINT)) | having ((lane#0 = 'done') and (max(n)#1 > 3:BIGINT)) | group (lane#1 = 'done') | where (lane#1 = 'done')"},
		{"none below an aggregate of all rows", "select most from (select max(n) as most from stdin where n > 1) where most > 3", "<- | list (max(n)#0 > 3:BIGINT)"},
		{"a side that does not read the element goes below an unnest of the select list",
			"select l from (select lane as l, unnest(tags) as tag from stdin where n > 1) where l = 'done' and tag = 'a'", "<- | list ((lane#1 = 'done') and (unnest(tags)#8 = 'a')) | unnest (lane#1 = 'done') | where (lane#1 = 'done')"},
		{"nothing goes in beside an unnest of the outer from",
			"select k from (select id as k, lane as l, tags from stdin order by n) as s, unnest(s.tags) as u(tag) where l = 'done'", "<-"},
		{"nor beside a query inside the outer where",
			"select k from (select id as k, lane as l, tags from stdin order by n) as s where l = 'done' and exists (select 1 from unnest(s.tags) as u(tag))", "<-"},
		{"a side beside = any goes in", "select k from (select id as k, lane as l, tags from stdin order by n) where l = 'done' and 'a' = any(tags)", "<- | list (lane#1 = 'done') | sort (lane#1 = 'done')"},
		{"but not through a where with = any", "select k from (select k, l from (select id as k, lane as l, tags from stdin order by n) as a where 'a' = any(tags) and k <> 'b' order by k) as b where l = 'done'", "<- | list (l#1 = 'done') | sort (l#1 = 'done') | where (l#1 = 'done') | <- | list (id#0 != 'b') | sort (id#0 != 'b')"},
		{"a side of having on a key", "select l, count(*) as c from (select id as k, lane as l from stdin order by n) group by l having l = 'done'", "<- | list (lane#1 = 'done') | sort (lane#1 = 'done')"},
		{"nothing by a side of its own query that reads a column", "select lane, max(n) as most from stdin where n > 1 group by lane having max(n) > 2 order by lane", ""},
		{"a side of its own query that reads no column, from the filter that has it on down", "select lane, max(n) as most from stdin where 1 = 2 group by lane having 3 = 4 order by lane", "having (3:INTEGER = 4:INTEGER) | group (3:INTEGER = 4:INTEGER) | where ((3:INTEGER = 4:INTEGER) and (1:INTEGER = 2:INTEGER))"},
		{"such a side of its where, below an unnest of its from", "select tag from stdin, unnest(tags) as u(tag) where 1 = 2 and tag = 'a'", "where (1:INTEGER = 2:INTEGER) | unnest (1:INTEGER = 2:INTEGER)"},
		{"such a side of its having, below an unnest of its select list", "select unnest(tags) as tag, count(*) as c from stdin group by tag having null", "having null:BOOLEAN | group null:BOOLEAN | unnest null:BOOLEAN"},
		{"a side of having that reads no column goes into the table", "select l, max(k) as most from (select id as k, lane as l from stdin where n > 1 order by n limit 5) group by l having 1 = 2", "having (1:INTEGER = 2:INTEGER) | group (1:INTEGER = 2:INTEGER) | <- | list (1:INTEGER = 2:INTEGER) | sort (1:INTEGER = 2:INTEGER) | where (1:INTEGER = 2:INTEGER)"},
		{"a value that DuckDB has as a JSON can fail", "select k from (select id as k, meta as m, closed as c from stdin order by n) where m = 'x' and c is null", "<-"},
		{"a field of a struct cannot", "select k from (select id as k, facet as f from stdin order by n) where f.workspace = 'x'", "<- | list (facet#4.workspace#0 = 'x') | sort (facet#4.workspace#0 = 'x')"},
		{"the functions that cannot fail", "select k from (select id as k, lane as l, tags from stdin order by n) where lower(l) = 'done' and list_contains(tags, 'a') and len(tags) > 1", "<- | list (((lower(lane#1) = 'done') and list_contains(tags#3, 'a')) and (len(tags#3) > 1:BIGINT)) | sort (((lower(lane#1) = 'done') and list_contains(tags#3, 'a')) and (len(tags#3) > 1:BIGINT))"},
		{"a cast to a text, to a wider number, and a try_cast cannot fail",
			"select k from (select id as k, lane as l, n from stdin order by id) where n::varchar <> '1' and n::double > 1 and n::hugeint > 1 and try_cast(l as int) > 1", "<- | list ((((n#2::VARCHAR != '1') and (n#2::DOUBLE > 1.0:DOUBLE)) and (n#2::HUGEINT > 1:HUGEINT)) and (try(lane#1::INTEGER) > 1:INTEGER)) | sort ((((n#2::VARCHAR != '1') and (n#2::DOUBLE > 1.0:DOUBLE)) and (n#2::HUGEINT > 1:HUGEINT)) and (try(lane#1::INTEGER) > 1:INTEGER))"},
		{"a cast to a narrower number can, and so can one of a text",
			"select k from (select id as k, lane as l, n from stdin order by id) where n::int > 1 or l::date is null or n::decimal(5, 2) > 1", "<-"},
		{"like can fail with an escape alone",
			"select k from (select id as k, lane as l from stdin order by n) where l like 'd%' and l like 'd!%' escape '!'", "<- | list (lane#1 like 'd%') | sort (lane#1 like 'd%')"},
		{"an element of a list cannot fail, and a character of a text can",
			"select k from (select id as k, lane as l, tags from stdin order by n) where tags[1] = 'a' and l[1] = 'd'", "<- | list (tags#3[1] = 'a') | sort (tags#3[1] = 'a')"},
		{"any other function can", "select k from (select id as k, lane as l from stdin order by n) where left(l, 1) = 'd'", "<-"},
		{"a where with a query inside is asked, and lets nothing into the table",
			"select k from (select k, l from (select id as k, lane as l, tags from stdin order by n) as a where exists (select 1 from unnest(a.tags) as u(tag)) order by k) as b where l = 'done'", "<- | list (l#1 = 'done') | sort (l#1 = 'done') | where (l#1 = 'done') | <-"},
		{"but not a side that can fail there",
			"select k from (select n::int as k, lane as l from stdin where exists (select 1 from unnest(tags) as u(tag)) order by id) where k > 1 and l = 'done'", "<- | list ((n#2::INTEGER > 1:INTEGER) and (lane#1 = 'done')) | sort ((n#2::INTEGER > 1:INTEGER) and (lane#1 = 'done')) | where (lane#1 = 'done')"},
		{"nor a side that reads a key that can fail",
			"select k from (select n::int as k, count(*) as c from stdin where exists (select 1 from unnest(tags) as u(tag)) group by n::int) where k > 1", "<- | list (CAST(n AS INTEGER)#0 > 1:INTEGER) | group (n#2::INTEGER > 1:INTEGER)"},
		{"and none beside = any",
			"select k from (select id as k, lane as l from stdin where exists (select 1 from unnest(tags) as u(tag)) and 'a' = any(tags) order by n) where l = 'done'", "<- | list (lane#1 = 'done') | sort (lane#1 = 'done')"},
		{"a list after the select list with a query inside lets nothing below itself",
			"select k from (select id as k, lane as l, (select count(*) from unnest(tags) as t) as c from stdin where n > 1 order by n) where l = 'done'", "<- | list (lane#1 = 'done') | sort (lane#1 = 'done')"},
	} {
		t.Run(c.name, func(t *testing.T) {
			q, _, err := bindSQL(t, c.sql, board)
			if err != nil {
				t.Fatal(err)
			}
			if got := dumpWanted(q); got != c.want {
				t.Errorf("%s\n got %s\nwant %s", c.sql, got, c.want)
			}
		})
	}
}
