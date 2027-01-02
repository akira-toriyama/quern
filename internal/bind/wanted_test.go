package bind

import (
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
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
		{"each side of the and that DuckDB makes of the not of an or", "select k from (select id as k, lane as l from stdin order by n) where not (l = 'done' or k = 'a')",
			"<- | list (not (lane#1 = 'done') and not (id#0 = 'a')) | sort (not (lane#1 = 'done') and not (id#0 = 'a'))"},
		{"beside a not that DuckDB leaves as it is, for a side that can fail, which stays", "select k from (select id as k, lane as l from stdin order by n) where not (l = 'done' or k = 'a') and not (l::int = 1 or k = 'b')",
			"<- | list (not (lane#1 = 'done') and not (id#0 = 'a')) | sort (not (lane#1 = 'done') and not (id#0 = 'a'))"},
		{"the or that it makes of the not of an and is one side", "select k from (select id as k, lane as l from stdin order by n) where not (l = 'done' and k = 'a')",
			"<- | list not ((lane#1 = 'done') and (id#0 = 'a')) | sort not ((lane#1 = 'done') and (id#0 = 'a'))"},
		{"such a not alone", "select k from (select id as k, lane as l from stdin order by n) where not (l::int = 1 or k = 'a')", "<-"},
		{"a side with a constant that does not convert can fail, and stays", "select k from (select id as k, lane as l from stdin order by n) where l = 'done' and k > 'zz'::int::varchar",
			"<- | list (lane#1 = 'done') | sort (lane#1 = 'done')"},
		{"with one that converts it cannot", "select k from (select id as k, lane as l from stdin order by n) where l = 'done' and k > '5'::int::varchar",
			"<- | list ((lane#1 = 'done') and (id#0 > '5'::INTEGER::VARCHAR)) | sort ((lane#1 = 'done') and (id#0 > '5'::INTEGER::VARCHAR))"},
		{"a not with a constant that does not convert is left as it is too", "select k from (select id as k, lane as l from stdin order by n) where not (l = 'done' or k > 'zz'::int::varchar)", "<-"},
		{"and with one that converts it is not", "select k from (select id as k, lane as l from stdin order by n) where not (l = 'done' or k > '5'::int::varchar)",
			"<- | list (not (lane#1 = 'done') and not (id#0 > '5'::INTEGER::VARCHAR)) | sort (not (lane#1 = 'done') and not (id#0 > '5'::INTEGER::VARCHAR))"},
		{"a side with a function of constants that fails can fail, and stays", "select k from (select id as k, lane as l from stdin order by n) where l = 'done' and k > strptime('zz', '%Y')::varchar",
			"<- | list (lane#1 = 'done') | sort (lane#1 = 'done')"},
		{"with one that has a value it cannot", "select k from (select id as k, lane as l from stdin order by n) where l = 'done' and k > strptime('2026', '%Y')::varchar",
			"<- | list ((lane#1 = 'done') and (id#0 > strptime('2026', '%Y')::VARCHAR)) | sort ((lane#1 = 'done') and (id#0 > strptime('2026', '%Y')::VARCHAR))"},
		{"coalesce computes no argument after its first value", "select k from (select id as k, lane as l from stdin order by n) where l = 'done' and k > coalesce('5', 'zz'::int::varchar)",
			"<- | list ((lane#1 = 'done') and (id#0 > coalesce('5', 'zz'::INTEGER::VARCHAR))) | sort ((lane#1 = 'done') and (id#0 > coalesce('5', 'zz'::INTEGER::VARCHAR)))"},
		{"but one before it", "select k from (select id as k, lane as l from stdin order by n) where l = 'done' and k > coalesce(null, 'zz'::int::varchar)",
			"<- | list (lane#1 = 'done') | sort (lane#1 = 'done')"},
		{"an and of constants whose first side is false has the value false", "select k from (select id as k, lane as l from stdin order by n) where l = 'done' and (k = 'a' or (false and 'zz'::int is null))",
			"<- | list ((lane#1 = 'done') and ((id#0 = 'a') or (false:BOOLEAN and ('zz'::INTEGER is null)))) | sort ((lane#1 = 'done') and ((id#0 = 'a') or (false:BOOLEAN and ('zz'::INTEGER is null))))"},
		{"and one whose first side fails has none: DuckDB computes every side of it", "select k from (select id as k, lane as l from stdin order by n) where l = 'done' and (k = 'a' or ('zz'::int is null and false))",
			"<- | list (lane#1 = 'done') | sort (lane#1 = 'done')"},
		{"a not with a function of constants that has a value is the and that DuckDB makes of it", "select k from (select id as k, lane as l from stdin order by n) where not (l = 'done' or k > strptime('2026', '%Y')::varchar)",
			"<- | list (not (lane#1 = 'done') and not (id#0 > strptime('2026', '%Y')::VARCHAR)) | sort (not (lane#1 = 'done') and not (id#0 > strptime('2026', '%Y')::VARCHAR))"},
		{"a not of which two sides can fail once the items are in place is left as it is: DuckDB tests the two in an order of its own",
			"select a from (select cast(id as bigint) as a, cast(lane as bigint) as b, n from stdin order by n) where not (a > 1 or b > 1)", "<- | list not ((id#0::BIGINT > 1:BIGINT) or (lane#1::BIGINT > 1:BIGINT)) | sort not ((id#0::BIGINT > 1:BIGINT) or (lane#1::BIGINT > 1:BIGINT))"},
		{"with one such side it is the and that DuckDB makes of it",
			"select a from (select cast(id as bigint) as a, cast(lane as bigint) as b, n from stdin order by n) where not (a > 1 or n > 1)", "<- | list (not (id#0::BIGINT > 1:BIGINT) and not (n#2 > 1:BIGINT)) | sort (not (id#0::BIGINT > 1:BIGINT) and not (n#2 > 1:BIGINT))"},
		{"the item of a query further down counts too",
			"select a from (select k as a, m as b from (select cast(lane as bigint) as k, cast(id as bigint) as m, n from stdin) order by a) where not (a > 1 or b > 1)", "<- | list not ((k#0 > 1:BIGINT) or (m#1 > 1:BIGINT)) | sort not ((k#0 > 1:BIGINT) or (m#1 > 1:BIGINT)) | <- | list not ((lane#1::BIGINT > 1:BIGINT) or (id#0::BIGINT > 1:BIGINT))"},
		{"nor does one of three count for less",
			"select a from (select cast(id as bigint) as a, cast(lane as bigint) as b, n from stdin order by n) where not (n > 1 or a > 1 or b > 1)", "<- | list not (((n#2 > 1:BIGINT) or (id#0::BIGINT > 1:BIGINT)) or (lane#1::BIGINT > 1:BIGINT)) | sort not (((n#2 > 1:BIGINT) or (id#0::BIGINT > 1:BIGINT)) or (lane#1::BIGINT > 1:BIGINT))"},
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
		{"a value that DuckDB has as a JSON can fail where it is converted", "select k from (select id as k, meta as m, closed as c from stdin order by n) where m = 'x'", "<-"},
		{"a column that is null in every row cannot: it is a NULL in DuckDB too", "select k from (select id as k, meta as m, closed as c from stdin order by n) where c = 1 and c::varchar <> k",
			"<- | list ((closed#6~>INTEGER = 1:INTEGER) and (closed#6::VARCHAR != id#0)) | sort ((closed#6~>INTEGER = 1:INTEGER) and (closed#6::VARCHAR != id#0))"},
		{"a place in it is a NULL before a row is read, and goes everywhere", "select k from (select id as k, closed as c from stdin order by n limit 5) where c.at = 1",
			"where (null:INTEGER = 1:INTEGER) | <- | list (null:INTEGER = 1:INTEGER) | sort (null:INTEGER = 1:INTEGER)"},
		{"but not where it is read as it is", "select k from (select id as k, meta as m, closed as c from stdin order by n) where m is null and c is not null", "<- | list ((meta#7 is null) and (closed#6 is not null)) | sort ((meta#7 is null) and (closed#6 is not null))"},
		{"a field of a struct cannot", "select k from (select id as k, facet as f from stdin order by n) where f.workspace = 'x'", "<- | list (facet#4.workspace#0 = 'x') | sort (facet#4.workspace#0 = 'x')"},
		{"the functions that cannot fail", "select k from (select id as k, lane as l, tags from stdin order by n) where lower(l) = 'done' and list_contains(tags, 'a') and len(tags) > 1", "<- | list (((lower(lane#1) = 'done') and list_contains(tags#3, 'a')) and (len(tags#3) > 1:BIGINT)) | sort (((lower(lane#1) = 'done') and list_contains(tags#3, 'a')) and (len(tags#3) > 1:BIGINT))"},
		{"a cast to a text, to a wider number, and a try_cast cannot fail",
			"select k from (select id as k, lane as l, n from stdin order by id) where n::varchar <> '1' and n::double > 1 and n::hugeint > 1 and try_cast(l as int) > 1", "<- | list ((((n#2::VARCHAR != '1') and (n#2::DOUBLE > 1.0:DOUBLE)) and (n#2::HUGEINT > 1:HUGEINT)) and (try(lane#1::INTEGER) > 1:INTEGER)) | sort ((((n#2::VARCHAR != '1') and (n#2::DOUBLE > 1.0:DOUBLE)) and (n#2::HUGEINT > 1:HUGEINT)) and (try(lane#1::INTEGER) > 1:INTEGER))"},
		{"a cast to a narrower number can, and so can one of a text",
			"select k from (select id as k, lane as l, n from stdin order by id) where n::int > 1 or l::date is null or n::decimal(5, 2) > 1", "<-"},
		{"like can fail with an escape alone",
			"select k from (select id as k, lane as l from stdin order by n) where l like 'd%' and l like 'd!%' escape '!'", "<- | list (lane#1 like 'd%') | sort (lane#1 like 'd%')"},
		{"an element of a list and a character of a text cannot fail",
			"select k from (select id as k, lane as l, tags from stdin order by n) where tags[1] = 'a' and l[1] = 'd'", "<- | list ((tags#3[1] = 'a') and (lane#1[1] = 'd')) | sort ((tags#3[1] = 'a') and (lane#1[1] = 'd'))"},
		{"any other function can", "select k from (select id as k, lane as l from stdin order by n) where right(l, 1) = 'd'", "<-"},
		{"left compared with a text is a test of the first characters, which cannot fail",
			"select k from (select id as k, lane as l from stdin order by n) where left(l, 1) = 'd'", "<- | list (left(lane#1, 1:BIGINT) = 'd') | sort (left(lane#1, 1:BIGINT) = 'd')"},
		{"also where an inner item has the comparison",
			"select k from (select k, left(l, 1) = 'd' as found from (select id as k, lane as l from stdin order by n) as a order by k) as b where found",
			"<- | list (left(l#1, 1:BIGINT) = 'd') | sort (left(l#1, 1:BIGINT) = 'd') | <- | list (left(lane#1, 1:BIGINT) = 'd') | sort (left(lane#1, 1:BIGINT) = 'd')"},
		{"and where a side of having has it over a key",
			"select l, count(*) as c from (select id as k, lane as l from stdin order by n) group by l having left(l, 1) = 'd'", "<- | list (left(lane#1, 1:BIGINT) = 'd') | sort (left(lane#1, 1:BIGINT) = 'd')"},
		{"but not where the call is the key, which is one value to having",
			"select left(l, 1) as p, count(*) as c from (select id as k, lane as l from stdin order by n) group by left(l, 1) having left(l, 1) = 'd'", "<-"},
		{"nor where a where stands beside that having",
			"select left(l, 1) as p, count(*) as c from (select id as k, lane as l from stdin order by n) where k <> 'a' group by all having left(l, 1) = 'd' and count(*) > 1", "<- | list (id#0 != 'a') | sort (id#0 != 'a')"},
		{"but not where the item is put into a comparison of the outer query",
			"select k from (select k, left(l, 1) as start from (select id as k, lane as l from stdin order by n) as a order by k) as b where start = 'd'",
			"<- | list (left(l#1, 1:BIGINT) = 'd') | sort (left(l#1, 1:BIGINT) = 'd') | <-"},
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

// dumpLazy prints, for each select list of a plan that has them, the items that
// only sides below the list read (plan.Project, Lazy) and those sides, from the
// result to the input, with <- where the rows of another query begin.
func dumpLazy(q *plan.Query) string {
	var out []string
	for n := q.Root; n != nil; {
		switch x := n.(type) {
		case *plan.Scan:
			if n = x.From; n != nil {
				out = append(out, "<-")
			}
		case *plan.Project:
			var names []string
			for i, lazy := range x.Lazy {
				if lazy {
					names = append(names, x.Items[i].Name)
				}
			}
			if x.Lazy != nil {
				out = append(out, strings.Join(names, ", ")+": "+dumpExpr(x.Readers))
			}
			n = x.Input
		case *plan.Limit:
			n = x.Input
		case *plan.Sort:
			n = x.Input
		case *plan.DistinctRows:
			n = x.Input
		case *plan.Filter:
			n = x.Input
		case *plan.Aggregate:
			n = x.Input
		case *plan.Unnest:
			n = x.Input
		default:
			n = nil
		}
	}
	return strings.Join(out, " | ")
}

// A select list that the query around it does not take says which of its items
// only sides read that DuckDB 2.0.1 tests below the list, and has those sides
// with the items in the place of their columns (plan.Project, Lazy and Readers).
// An item that another place reads too is none, and none is one above a LIMIT or
// below a side that can fail, which DuckDB leaves above the list.
func TestLazy(t *testing.T) {
	for _, c := range []struct{ name, sql, want string }{
		{"an item that a side below the list reads alone", "select k from (select id as k, lane::int as m from stdin order by n) where k = 'a' or m > 1",
			"<- | m: ((id#0 = 'a') or (lane#1::INTEGER > 1:INTEGER))"},
		{"with every side that goes through the list", "select k from (select id as k, lane::int as m from stdin order by n) where (k = 'a' or m > 1) and k <> 'b'",
			"<- | m: (((id#0 = 'a') or (lane#1::INTEGER > 1:INTEGER)) and (id#0 != 'b'))"},
		{"none that the outer select list reads too", "select k, m from (select id as k, lane::int as m from stdin order by n) where k = 'a' or m > 1", "<-"},
		{"none that a side reads which stays above the list", "select k from (select id as k, lane::int as m from stdin order by n) where (k = 'a' or m > 1) and m::varchar::int > 1", "<-"},
		{"none above a limit", "select k from (select id as k, lane::int as m from stdin order by n limit 5) where k = 'a' or m > 1", "<-"},
		{"none below distinct", "select k from (select distinct id as k, lane::int as m from stdin) where k = 'a' or m > 1", "<-"},
		{"an item over the groups", "select k from (select id as k, max(lane)::int as m from stdin group by id) where k = 'a' or m > 1",
			"<- | m: ((id#0 = 'a') or (max(lane)#1::INTEGER > 1:INTEGER))"},
		{"through a query between that only selects", "select k from (select k, m from (select id as k, lane::int as m from stdin order by n) as a) as b where k = 'a' or m > 1",
			"<- | <- | m: ((id#0 = 'a') or (lane#1::INTEGER > 1:INTEGER))"},
		{"a query between that keeps its list has the item that it took", "select k from (select k, m from (select id as k, lane::int as m from stdin) as a order by k) as b where k = 'a' or m > 1",
			"<- | m: ((k#0 = 'a') or (lane#1::INTEGER > 1:INTEGER)) | <-"},
		{"in both lists where both are kept", "select k from (select k, m from (select id as k, lane::int as m from stdin order by n) as a order by k) as b where k = 'a' or m > 1",
			"<- | m: ((k#0 = 'a') or (m#1 > 1:INTEGER)) | <- | m: ((id#0 = 'a') or (lane#1::INTEGER > 1:INTEGER))"},
		{"with the queries inside the item", "select k from (select id as k, cast((select t from unnest(tags) as u(t) limit 1) as int) as m from stdin order by n) where k = 'a' or m > 1",
			"<- | m: ((id#0 = 'a') or ((tags#3)::INTEGER > 1:INTEGER))"},
	} {
		t.Run(c.name, func(t *testing.T) {
			q, _, err := bindSQL(t, c.sql, board)
			if err != nil {
				t.Fatal(err)
			}
			if got := dumpLazy(q); got != c.want {
				t.Errorf("%s\n got %s\nwant %s", c.sql, got, c.want)
			}
		})
	}
}

// hosts is an input with the types of a time, and with the places that DuckDB
// reads as a JSON or as a NULL: gone, owner.team and the elements of nones are
// null in every row, meta and owner.extra are an object without a key in every
// row, and refs is a list without an element in every row.
var hosts = stdin(
	field("id", value.BigIntType),
	field("host", value.VarcharType),
	field("zone", value.VarcharType),
	field("day", value.DateType),
	field("seen", value.TimestampType),
	field("local", value.TimestampTZType),
	field("clock", value.TimeType),
	field("tags", value.ListOf(value.VarcharType)),
	field("note", mixed()),
	field("notes", value.ListOf(value.JSONType)),
	field("gone", nullType),
	field("refs", value.ListOf(value.NullType)),
	field("owner", value.StructOf(field("name", value.VarcharType), field("team", nullType), field("note", value.JSONType), field("extra", value.NullType))),
	field("meta", value.NullType),
	field("nones", value.ListOf(nullType)),
)

// A side of the outer WHERE goes through a select list unless it can fail
// (canFail). DuckDB 2.0.1 was measured with each side here: it tests below the
// list every one that cannot fail. Of the others, it tests most above the list
// and refuses some. It tests a few below the list that quern still counts as
// failing: a function that can fail of a place that is null in every row, a
// number that is computed where one has to be written, and a pattern with a
// character outside ASCII or with an escaped one.
func TestCanFail(t *testing.T) {
	for _, c := range []struct {
		side  string
		fails bool
	}{
		// Functions that never fail, whatever their arguments are.
		{"replace(host, zone, 'x') = 'a'", false},
		{"split_part(host, zone, id) = 'a'", false},
		{"len(string_split(host, zone)) = 2", false},
		{"concat(host, id, day) = 'a'", false},
		{"concat_ws(zone, host, tags) = 'a'", false},
		{"list_sort(tags, 'desc')[1] = 'a'", false},
		{"list_distinct(tags)[1] = 'a'", false},
		{"replace(host::int::varchar, 'a', 'x') = 'a'", true},

		// A part of a text, at a place that the query has as a number.
		{"substring(host, 2) = 'a'", false},
		{"substr(host, -2, 1) = 'a'", false},
		{"substring(host, id) = 'a'", true},
		{"substring(host, 1, id) = 'a'", true},
		{"substring(host, cast('2' as int)) = 'a'", true},
		{"substring(host, 4294967296) = 'a'", true},
		{"substring(host, 1, -4294967297) = 'a'", true},
		{"host[1] = 'a'", false},
		{"host[-1] = 'a'", false},
		{"host[4294967296] = 'a'", true},

		// A regular expression that the query has as a text.
		{"regexp_extract(host, 'a(l)', 1) = 'l'", false},
		{"regexp_extract(host, zone) = 'l'", true},
		{"regexp_extract(host, null) = 'l'", true},
		{"regexp_replace(host, 'a', 'b', 'g') = 'x'", false},
		{"regexp_replace(host, zone, 'b') = 'x'", true},
		{"regexp_replace(host, 'a', zone) = 'x'", true},

		// regexp_matches is a contains or a LIKE where the pattern is plain.
		{"regexp_matches(host, 'al')", false},
		{"regexp_matches(host, '^al')", false},
		{"regexp_matches(host, 'al$')", false},
		{"regexp_matches(host, '^a-l$')", false},
		{"regexp_matches(host, 'a_l%')", false},
		{"regexp_matches(host, '^a_l')", true},
		{"regexp_matches(host, 'a%l$')", true},
		{"regexp_matches(host, 'a.l')", true},
		{"regexp_matches(host, 'a\\.l')", true},
		{"regexp_matches(host, 'a|l')", true},
		{"regexp_matches(host, '(al)')", true},
		{"regexp_matches(host, '[al]')", true},
		{"regexp_matches(host, 'al?')", true},
		{"regexp_matches(host, 'a^l')", true},
		{"regexp_matches(host, '^')", true},
		{"regexp_matches(host, '')", true},
		{"regexp_matches(host, 'é')", true},
		{"regexp_matches(host, 'al', 'i')", true},
		{"regexp_matches(host, zone)", true},

		// left(x, n) = 'text' is a test of the first characters. Any other use of
		// left can fail, and so can right.
		{"left(host, 2) = 'al'", false},
		{"'al' = left(host, 2)", false},
		{"left(lower(host), 0) = ''", false},
		{"not (left(host, 2) = 'al')", false},
		{"left(host::int::varchar, 2) = 'al'", true},
		{"left(host, 2) <> 'al'", true},
		{"left(host, 2) = zone", true},
		{"left(host, id) = 'al'", true},
		{"left(host, -1) = 'al'", true},
		{"left(host, 4294967296) = 'al'", true},
		{"left(host, 2) in ('al')", true},
		{"left(host, 2) is not distinct from 'al'", true},
		{"lower(left(host, 2)) = 'al'", true},
		{"right(host, 2) = 'al'", true},

		// The parts of a time that a clock has, and the names of a day.
		{"hour(seen) = 9", false},
		{"hour(day) = 0", false},
		{"hour(clock) = 9", false},
		{"minute(seen) = 0", false},
		{"second(clock) = 0", false},
		{"millisecond(seen) = 0", false},
		{"microsecond(day) = 0", false},
		{"nanosecond(clock) = 0", false},
		{"epoch(seen) > 0", false},
		{"epoch(clock) > 0", false},
		{"dayname(day) = 'Monday'", false},
		{"monthname(seen) = 'May'", false},
		{"julian(day) > 0", false},
		{"hour(local) = 9", true},
		{"nanosecond(local) = 0", true},
		{"dayname(local) = 'Monday'", true},
		{"year(seen) = 2026", true},
		{"month(day) = 1", true},
		{"week(day) = 1", true},
		{"date_trunc('day', seen) = seen", true},

		// What reads a value without a conversion, whatever its type is.
		{"note is null", false},
		{"gone is not null", false},
		{"refs is null", false},
		{"notes is not null", false},
		{"owner.team is null", false},
		{"owner.note is not null", false},
		{"notes[1] is null", false},
		{"refs[1] is not null", false},
		{"note.x is null", true},
		{"note[1] is null", true},
		{"host::int is null", true},
		{"len(refs) > 0", false},
		{"len(notes) > 0", false},
		{"length(notes) > 0", false},
		{"json_type(note) = 'VARCHAR'", false},
		{"json_type(notes[1]) = 'VARCHAR'", false},
		{"json_type(owner.note) = 'VARCHAR'", false},
		{"len(json_keys(note)) = 1", false},
		{"json_type(note, '$.a') = 'VARCHAR'", true},
		{"json_type(note.x) = 'VARCHAR'", true},
		{"len(json_keys(note, '$.a')) = 1", true},

		// A JSON that is converted. An object without a key and an element of a
		// list without elements are one in DuckDB, and so is a place in either,
		// which DuckDB looks up in each row.
		{"note = 'a'", true},
		{"note::varchar = 'a'", true},
		{"meta = 'a'", true},
		{"meta::varchar = 'a'", true},
		{"refs[1] = 1", true},
		{"refs[1]::int = 1", true},
		{"owner.extra::varchar = 'a'", true},
		{"meta.gh = 1", true},
		{"meta.gh is not null", true},
		{"meta.gh::int = 1", true},
		{"meta.gh.x = 1", true},
		{"meta[1] = 1", true},
		{"refs[1].gh = 1", true},
		{"refs[1][1] = 1", true},
		{"owner.extra.gh is null", true},
		{"coalesce(meta.gh, 1) = 1", true},
		{"meta.gh = 1 or host = 'a'", true},
		{"coalesce(meta, gone)::varchar = 'a'", true},
		{"coalesce(gone, meta)::varchar = 'a'", true},

		// A place that is null in every row is a NULL in DuckDB too, and nothing
		// fails that reads it but a function that can fail by itself.
		{"gone = 1", false},
		{"gone = 'a'", false},
		{"gone = host", false},
		{"gone::varchar = 'a'", false},
		{"gone::int = id", false},
		{"gone::date = date '2026-01-01'", false},
		{"gone in (1, 2)", false},
		{"gone in (id, 2)", false},
		{"gone in ('a', host)", false},
		{"gone like 'a%'", false},
		{"lower(gone) = 'a'", false},
		{"coalesce(gone, 5) = 1", false},
		{"coalesce(gone, gone) = 1", false},
		{"gone = 1 or host = 'a'", false},
		{"not (gone = 1)", false},
		{"gone is not distinct from 1", false},
		{"owner.team = 1", false},
		{"owner.team::date = day", false},
		{"nones[1] = 1", false},
		{"nones[1]::int = 1", false},
		{"right(gone, 1) = 'a'", true},
		{"gone in (1, host)", true},

		// But what converts it to a DECIMAL, to a TIMESTAMP, to a LIST or to a
		// STRUCT: DuckDB counts those conversions of a NULL as ones that can fail.
		{"gone = 1.5", true},
		{"gone = seen", true},
		{"local > gone", true},
		{"gone = tags", true},
		{"gone = owner", true},
		{"gone::timestamp is not null", true},
		{"gone::decimal(5,2) is not null", true},
		{"try_cast(gone as timestamp) is null", false},
		{"gone in (seen)", true},
		{"gone in (1.5, 2)", true},
		{"seen in (gone)", true},
		{"gone is distinct from seen", true},
		{"coalesce(gone, seen) is null", true},
		{"coalesce(tags, gone) is null", true},
		{"owner.team = seen", true},
		{"nones[1] = tags", true},
		{"gone = day", false},
		{"gone = clock", false},
		{"list_contains(tags, gone)", false},
		{"list_contains(gone, 'a')", true},
		{"list_contains(owner.team, host)", true},
		{"list_contains(null, host)", false},

		// A place in it is a NULL before DuckDB reads a row, and so is a condition
		// on that place alone: it goes everywhere (TestWanted has it below a LIMIT).
		{"gone.gh = 1", false},
		{"gone[1] = 'a'", false},
		{"owner.team.gh is not null", false},
		{"nones[1].gh = 1", false},

		// A comparison with a NULL constant is a NULL before DuckDB reads a row,
		// whatever its other side is. quern computes that side, so it counts the
		// comparison only beside a place that no row has a value at.
		{"meta.gh = gone.gh", false},
		{"gone[1] <> meta.gh", false},
		{"meta = gone.gh", false},
		{"refs[1].gh < gone.gh", false},
		{"meta.gh like gone.gh", false},
		{"gone.gh not like meta.gh", false},
		{"not (meta.gh = gone.gh) or host = 'a'", false},
		{"meta.gh is distinct from gone.gh", true},
		{"meta.gh in (gone.gh)", true},
		{"meta.gh::int = gone.gh", true},
		{"lower(meta.gh) = gone.gh", true},
		{"note = gone.gh", true},
		{"meta.gh like gone.gh escape host", true},
	} {
		t.Run(c.side, func(t *testing.T) {
			q, _, err := bindSQL(t, "select id from (select * from stdin order by id) where "+c.side, hosts)
			if err != nil {
				t.Fatal(err)
			}
			if fails := dumpWanted(q) == "<-"; fails != c.fails {
				t.Errorf("can fail: got %t, want %t (asked %s)", fails, c.fails, dumpWanted(q))
			}
		})
	}
}
