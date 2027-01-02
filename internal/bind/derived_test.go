package bind

import (
	"errors"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/parse"
	"github.com/akira-toriyama/quern/internal/plan"
)

// scanOf returns the Scan that the operators of one query stand on.
func scanOf(n plan.Node) *plan.Scan {
	for {
		switch x := n.(type) {
		case *plan.Scan:
			return x
		case *plan.Project:
			n = x.Input
		case *plan.Limit:
			n = x.Input
		case *plan.Sort:
			n = x.Input
		case *plan.Filter:
			n = x.Input
		case *plan.DistinctRows:
			n = x.Input
		case *plan.Aggregate:
			n = x.Input
		case *plan.Unnest:
			n = x.Input
		default:
			return nil
		}
	}
}

// dumpQueries prints the plan of a query and of the queries that it reads, the
// outer one first, with <- between two of them. A query that lost its select
// list to the one around it is in brackets.
func dumpQueries(q *plan.Query) string {
	var out []string
	for root := q.Root; root != nil; {
		scan := scanOf(root)
		text := dump(&plan.Query{Root: root})
		if len(out) > 0 && text == "" {
			text = "the rows"
		}
		out = append(out, text)
		if scan == nil || scan.From == nil {
			break
		}
		if scan.Whole != nil {
			out[len(out)-1] += " <- [" + dump(&plan.Query{Root: scan.Whole}) + "]"
		}
		root = scan.From
	}
	return strings.Join(out, " <- ")
}

// What the plan computes of a query in FROM is what DuckDB 2.0.1 computes of it
// (testdata/parity/subquery.json has the queries that show it).
func TestDerived_Plans(t *testing.T) {
	for _, c := range []struct{ name, sql, want string }{
		{"the outer query computes the select list of one that only selects",
			"select l from (select id, upper(lane) as l from stdin)",
			"l=upper(lane#1):VARCHAR <- [id=null:VARCHAR, l=upper(lane#1):VARCHAR] <- the rows"},
		{"and tests its own where before it",
			"select id from (select id, upper(lane) as l, n from stdin where n > 1) where l = 'READY'",
			"id=id#0:VARCHAR | where (upper(lane#1) = 'READY') <- [id=id#0:VARCHAR, l=upper(lane#1):VARCHAR, n=null:BIGINT | where (n#2 > 1:BIGINT)] <- where (n#2 > 1:BIGINT)"},
		{"a column keeps the name of the outer query",
			"select k from (select id as k from stdin) as t where t.k <> 'a'",
			"k=k#0:VARCHAR | where (k#0 != 'a') <- [k=id#0:VARCHAR] <- the rows"},
		{"through three queries",
			"select k from (select k, l from (select id as k, lane as l, n from stdin) where n > 1) where l = 'done'",
			"k=k#0:VARCHAR | where (l#1 = 'done') <- [k=k#0:VARCHAR, l=l#1:VARCHAR | where (n#2 > 1:BIGINT)] <- where (n#2 > 1:BIGINT) <- [k=id#0:VARCHAR, l=lane#1:VARCHAR, n=n#2:BIGINT] <- the rows"},
		{"a table of from after the query", "select t.id, tag from (select id, tags from stdin) as t, unnest(t.tags) as u(tag)",
			"id=id#0:VARCHAR, tag=tag#2:VARCHAR | unnest tags#1 as tag <- id=id#0:VARCHAR, tags=tags#3:VARCHAR[]"},
		{"a limit keeps the select list, without the columns that are not read",
			"select id from (select id, upper(lane) as l from stdin limit 2)",
			"id=id#0:VARCHAR <- id=id#0:VARCHAR, l=null:VARCHAR | limit 2 offset 0"},
		{"so does a sort", "select id from (select id, upper(lane) as l from stdin order by n) where id <> 'a'",
			"id=id#0:VARCHAR | where (id#0 != 'a') <- id=id#0:VARCHAR, l=null:VARCHAR | sort n#2"},
		{"distinct compares every column", "select id from (select distinct id, upper(lane) as l from stdin)",
			"id=id#0:VARCHAR <- id=id#0:VARCHAR, l=upper(lane#1):VARCHAR | distinct id#0, upper(lane#1)"},
		{"an aggregate that is not read gets no argument",
			"select lane from (select lane, max(n) as most, count(*) as c from stdin group by lane)",
			"lane=lane#0:VARCHAR <- lane=lane#0:VARCHAR, most=null:BIGINT, c=null:BIGINT | group lane#1: max(null:BIGINT):BIGINT, count():BIGINT"},
		{"an aggregate that having reads stays",
			"select lane from (select lane, max(n) as most from stdin group by lane having max(n) > 1)",
			"lane=lane#0:VARCHAR <- lane=lane#0:VARCHAR, most=null:BIGINT | having (max(n)#1 > 1:BIGINT) | group lane#1: max(n#2):BIGINT"},
		{"an item that can fail is computed in each row, also where the outer list reads its value in none",
			"select coalesce(n, k) as c from (select n, cast(lane as bigint) as k from stdin)",
			"c=coalesce(n#2, lane#1::BIGINT):BIGINT also lane#1::BIGINT <- [n=n#2:BIGINT, k=lane#1::BIGINT:BIGINT] <- the rows"},
		{"for the rows that the outer where keeps, where every side of it goes below the list",
			"select coalesce(n, k) as c from (select n, cast(lane as bigint) as k from stdin) where n > 1",
			"c=coalesce(n#2, lane#1::BIGINT):BIGINT also lane#1::BIGINT | where (n#2 > 1:BIGINT) <- [n=n#2:BIGINT, k=lane#1::BIGINT:BIGINT] <- the rows"},
		{"and that a limit leaves",
			"select coalesce(n, k) as c from (select n, cast(lane as bigint) as k from stdin) where n > 1 limit 2",
			"c=coalesce(n#2, lane#1::BIGINT):BIGINT also lane#1::BIGINT | limit 2 offset 0 | where (n#2 > 1:BIGINT) <- [n=n#2:BIGINT, k=lane#1::BIGINT:BIGINT] <- the rows"},
		{"with the filter, where a side of it stays above the list",
			"select coalesce(n, k) as c from (select id, n, cast(lane as bigint) as k from stdin) where cast(id as int) > 1",
			"c=coalesce(n#2, lane#1::BIGINT):BIGINT | where (id#0::INTEGER > 1:INTEGER) also lane#1::BIGINT <- [id=id#0:VARCHAR, n=n#2:BIGINT, k=lane#1::BIGINT:BIGINT] <- the rows"},
		{"also where a side of the where reads it, and another place does too",
			"select k from (select n, cast(lane as bigint) as k from stdin) where n > 1 or k > 1",
			"k=lane#1::BIGINT:BIGINT also lane#1::BIGINT | where ((n#2 > 1:BIGINT) or (lane#1::BIGINT > 1:BIGINT)) <- [n=n#2:BIGINT, k=lane#1::BIGINT:BIGINT] <- the rows"},
		{"not where only such a side reads it",
			"select n from (select n, cast(lane as bigint) as k from stdin) where n > 1 or k > 1",
			"n=n#2:BIGINT | where ((n#2 > 1:BIGINT) or (lane#1::BIGINT > 1:BIGINT)) <- [n=n#2:BIGINT, k=lane#1::BIGINT:BIGINT] <- the rows"},
		{"an outer query with neither a filter nor a list over the rows leaves the inner one its list",
			"select count(*) filter (where coalesce(n, k) > 1) as c from (select n, cast(lane as bigint) as k from stdin)",
			"c=count_star() FILTER (WHERE (COALESCE(n, k) > 1))#0:BIGINT | group : count( filter (coalesce(n#0, k#1) > 1:BIGINT)):BIGINT <- n=n#2:BIGINT, k=lane#1::BIGINT:BIGINT"},
		{"through a query between",
			"select coalesce(n, k) as c from (select n, k from (select n, cast(lane as bigint) as k from stdin) as a) as b where n > 1",
			"c=coalesce(n#2, lane#1::BIGINT):BIGINT also lane#1::BIGINT | where (n#2 > 1:BIGINT) <- [n=n#2:BIGINT, k=lane#1::BIGINT:BIGINT] <- the rows <- [n=n#2:BIGINT, k=lane#1::BIGINT:BIGINT] <- the rows"},
		{"an item that only the or reads which DuckDB makes of the not of an and is computed where that needs it",
			"select id from (select id, n, cast(lane as bigint) as k from stdin) where not (n > 1 and k > 1)", "id=id#0:VARCHAR | where not ((n#2 > 1:BIGINT) and (lane#1::BIGINT > 1:BIGINT)) <- [id=id#0:VARCHAR, n=n#2:BIGINT, k=lane#1::BIGINT:BIGINT] <- the rows"},
		{"as one that only a side of the and reads which it makes of the not of an or",
			"select id from (select id, n, cast(lane as bigint) as k from stdin) where not (n > 1 or k > 1)", "id=id#0:VARCHAR | where not ((n#2 > 1:BIGINT) or (lane#1::BIGINT > 1:BIGINT)) <- [id=id#0:VARCHAR, n=n#2:BIGINT, k=lane#1::BIGINT:BIGINT] <- the rows"},
		{"not one below a not that DuckDB leaves as it is, for a side that can fail",
			"select id from (select id, n, cast(lane as bigint) as k from stdin) where not (n > 1 and k::varchar::bigint > 1)", "id=id#0:VARCHAR | where not ((n#2 > 1:BIGINT) and (lane#1::BIGINT::VARCHAR::BIGINT > 1:BIGINT)) also lane#1::BIGINT <- [id=id#0:VARCHAR, n=n#2:BIGINT, k=lane#1::BIGINT:BIGINT] <- the rows"},
		{"nor one that a side with a constant reads which does not convert: DuckDB leaves that side above the list",
			"select id from (select id, n, cast(lane as bigint) as k from stdin) where n > 1 or k > 'zz'::bigint", "id=id#0:VARCHAR | where ((n#2 > 1:BIGINT) or (lane#1::BIGINT > 'zz'::BIGINT)) also lane#1::BIGINT <- [id=id#0:VARCHAR, n=n#2:BIGINT, k=lane#1::BIGINT:BIGINT] <- the rows"},
		{"a constant that converts is none",
			"select id from (select id, n, cast(lane as bigint) as k from stdin) where n > 1 or k > '5'::bigint", "id=id#0:VARCHAR | where ((n#2 > 1:BIGINT) or (lane#1::BIGINT > '5'::BIGINT)) <- [id=id#0:VARCHAR, n=n#2:BIGINT, k=lane#1::BIGINT:BIGINT] <- the rows"},
		{"an item that only a place with a constant side reads is computed where a row needs it: DuckDB takes such a side out first, and only the executor has its value",
			"select id from (select id, n, cast(lane as bigint) as k from stdin) where 1 = 1 or k::varchar::bigint > 1", "id=id#0:VARCHAR | where ((1:INTEGER = 1:INTEGER) or (lane#1::BIGINT::VARCHAR::BIGINT > 1:BIGINT)) <- [id=id#0:VARCHAR, n=null:BIGINT, k=lane#1::BIGINT:BIGINT] <- the rows"},
		{"also where the select list is that place",
			"select id, 1 = 1 or k > 1 as c from (select id, cast(lane as bigint) as k from stdin)", "id=id#0:VARCHAR, c=((1:INTEGER = 1:INTEGER) or (lane#1::BIGINT > 1:BIGINT)):BOOLEAN <- [id=id#0:VARCHAR, k=lane#1::BIGINT:BIGINT] <- the rows"},
		{"or the select list of a query between the two",
			"select a from (select id as a, k as m from (select id, cast(lane as bigint) as k from stdin)) where 1 = 1 or m::varchar::bigint > 1", "a=a#0:VARCHAR | where ((1:INTEGER = 1:INTEGER) or (lane#1::BIGINT::VARCHAR::BIGINT > 1:BIGINT)) <- [a=id#0:VARCHAR, m=lane#1::BIGINT:BIGINT] <- the rows <- [id=id#0:VARCHAR, k=lane#1::BIGINT:BIGINT] <- the rows"},
		{"beside a constant that is a side of the and at the top, each other side is a place of its own",
			"select id from (select id, n, cast(lane as bigint) as k from stdin) where 1 = 1 and (n > 1 or k::varchar::bigint > 1)", "id=id#0:VARCHAR | where ((1:INTEGER = 1:INTEGER) and ((n#2 > 1:BIGINT) or (lane#1::BIGINT::VARCHAR::BIGINT > 1:BIGINT))) also lane#1::BIGINT <- [id=id#0:VARCHAR, n=n#2:BIGINT, k=lane#1::BIGINT:BIGINT] <- the rows"},
		{"a query inside the list goes after the outer where",
			"select id from (select id, (select count(*) from unnest(tags) as t) as k from stdin) where id <> 'a'",
			"id=id#0:VARCHAR | where (id#0 != 'a') also rows(tags#3) <- [id=id#0:VARCHAR, k=null:BIGINT] <- the rows"},
		{"of an item that the outer query does not read, only the query inside",
			"select id from (select id, cast((select t from unnest(tags) as t) as int) as k from stdin) where id <> 'a'",
			"id=id#0:VARCHAR | where (id#0 != 'a') also rows(tags#3) <- [id=id#0:VARCHAR, k=null:INTEGER] <- the rows"},
		{"and the whole item where the outer query reads it",
			"select id, k from (select id, cast((select t from unnest(tags) as t) as int) as k from stdin) where id <> 'a'",
			"id=id#0:VARCHAR, k=(tags#3)::INTEGER:INTEGER | where (id#0 != 'a') also (tags#3)::INTEGER <- [id=id#0:VARCHAR, k=(tags#3)::INTEGER:INTEGER] <- the rows"},
		{"each query inside an item, in their order",
			"select id from (select id, coalesce((select t from unnest(tags) as t), (select t from unnest(facet.tags) as t)) as k from stdin) where id <> 'a'",
			"id=id#0:VARCHAR | where (id#0 != 'a') also rows(tags#3) also rows(facet#4.tags#1) <- [id=id#0:VARCHAR, k=null:VARCHAR] <- the rows"},
		{"also beside the sides of having that read only the keys",
			"select l, count(*) as c from (select id, upper(lane) as l, (select count(*) from unnest(tags) as t) as k from stdin) where id <> 'a' group by l having l <> 'X'",
			"l=l#0:VARCHAR, c=count_star()#1:BIGINT | group upper(lane#1): count():BIGINT | where (id#0 != 'a') having (upper(lane#1) != 'X') also rows(tags#3) <- [id=id#0:VARCHAR, l=upper(lane#1):VARCHAR, k=null:BIGINT] <- the rows"},
		{"and after those sides alone, without a where",
			"select l, count(*) as c from (select upper(lane) as l, (select count(*) from unnest(tags) as t) as k from stdin) group by l having l <> 'X'",
			"l=l#0:VARCHAR, c=count_star()#1:BIGINT | group upper(lane#1): count():BIGINT | having (upper(lane#1) != 'X') also rows(tags#3) <- [l=upper(lane#1):VARCHAR, k=null:BIGINT] <- the rows"},
		{"a where that holds a query inside goes after the inner list, also beside those sides",
			"select l, count(*) as c from (select id, upper(lane) as l, tags from stdin) where exists (select 1 from unnest(tags) as t where t = 'a') group by l having l <> 'X'",
			"l=l#0:VARCHAR, c=count_star()#1:BIGINT | group l#1: count():BIGINT | where exists (tags#2) having (l#1 != 'X') <- id=null:VARCHAR, l=upper(lane#1):VARCHAR, tags=tags#3:VARCHAR[]"},
		{"the outer where goes through a query that only selects to a query inside the list below it",
			"select id from (select * from (select id, (select count(*) from unnest(tags) as t) as k from stdin) as a) as m where id <> 'a'",
			"id=id#0:VARCHAR | where (id#0 != 'a') also rows(tags#3) <- [id=id#0:VARCHAR, k=null:BIGINT] <- the rows <- [id=id#0:VARCHAR, k=null:BIGINT] <- the rows"},
		{"so do the sides of having that read only the keys",
			"select id from (select id, k from (select id, (select count(*) from unnest(tags) as t) as k from stdin) as a) as m group by id having id <> 'a'",
			"id=id#0:VARCHAR | group id#0:  | having (id#0 != 'a') also rows(tags#3) <- [id=id#0:VARCHAR, k=null:BIGINT] <- the rows <- [id=id#0:VARCHAR, k=null:BIGINT] <- the rows"},
		{"through two queries that only select, and their expressions",
			"select l from (select * from (select upper(id) as l, k from (select id, (select count(*) from unnest(tags) as t) as k from stdin) as a) as b) as m where l <> 'A'",
			"l=upper(id#0):VARCHAR | where (upper(id#0) != 'A') also rows(tags#3) <- [l=upper(id#0):VARCHAR, k=null:BIGINT] <- the rows <- [l=upper(id#0):VARCHAR, k=null:BIGINT] <- the rows <- [id=id#0:VARCHAR, k=null:BIGINT] <- the rows"},
		{"and not through a query that sorts",
			"select id from (select * from (select id, (select count(*) from unnest(tags) as t) as k from stdin) as a order by id) as m where id <> 'a'",
			"id=id#0:VARCHAR | where (id#0 != 'a') <- id=id#0:VARCHAR, k=null:BIGINT | sort id#0 <- id=id#0:VARCHAR, k=null:BIGINT also rows(tags#3)"},
		{"nor through one that cuts its rows",
			"select id from (select * from (select id, (select count(*) from unnest(tags) as t) as k from stdin) as a limit 5) as m where id <> 'a'",
			"id=id#0:VARCHAR | where (id#0 != 'a') <- id=id#0:VARCHAR, k=null:BIGINT | limit 5 offset 0 <- id=id#0:VARCHAR, k=null:BIGINT also rows(tags#3)"},
		{"nor through one with an unnest in its list",
			"select id from (select id, unnest(tags) as tag from (select id, tags, (select count(*) from unnest(tags) as t) as k from stdin) as a) as m where id <> 'a'",
			"id=id#0:VARCHAR | where (id#0 != 'a') <- id=id#0:VARCHAR, tag=null:VARCHAR | unnest beside tags#1 as unnest(tags) <- id=id#0:VARCHAR, tags=tags#3:VARCHAR[], k=null:BIGINT also rows(tags#3)"},
		{"nor through one with a query inside its list",
			"select id from (select *, (select count(*) from unnest(tags) as t) as n from (select id, tags, (select count(*) from unnest(tags) as t) as k from stdin) as a) as m where id <> 'a'",
			"id=id#0:VARCHAR | where (id#0 != 'a') also rows(tags#1) <- [id=id#0:VARCHAR, tags=null:VARCHAR[], k=null:BIGINT, n=null:BIGINT] <- the rows <- id=id#0:VARCHAR, tags=tags#3:VARCHAR[], k=null:BIGINT also rows(tags#3)"},
		{"the outer where takes from the where between the queries inside the list below it",
			"select id from (select * from (select id, lane, (select count(*) from unnest(tags) as t) as k from stdin) as a where lane <> 'x') as m where id <> 'a'",
			"id=id#0:VARCHAR | where (id#0 != 'a') also rows(tags#3) <- [id=id#0:VARCHAR, lane=null:VARCHAR, k=null:BIGINT | where (lane#1 != 'x')] <- where (lane#1 != 'x') <- [id=id#0:VARCHAR, lane=lane#1:VARCHAR, k=null:BIGINT] <- the rows"},
		{"also where the query between reads none of their values",
			"select id from (select id from (select id, lane, (select count(*) from unnest(tags) as t) as k from stdin) as a where lane <> 'x') as m where id <> 'a'",
			"id=id#0:VARCHAR | where (id#0 != 'a') also rows(tags#3) <- [id=id#0:VARCHAR | where (lane#1 != 'x')] <- where (lane#1 != 'x') <- [id=id#0:VARCHAR, lane=lane#1:VARCHAR, k=null:BIGINT] <- the rows"},
		{"so do the sides of having that read only the keys, through two wheres",
			"select id from (select * from (select * from (select id, lane, (select count(*) from unnest(tags) as t) as k from stdin) as a where lane <> 'x') as b where id <> 'b') as m group by id having id <> 'a'",
			"id=id#0:VARCHAR | group id#0:  | having (id#0 != 'a') also rows(tags#3) <- [id=id#0:VARCHAR, lane=null:VARCHAR, k=null:BIGINT | where (id#0 != 'b')] <- where (id#0 != 'b') <- [id=id#0:VARCHAR, lane=null:VARCHAR, k=null:BIGINT | where (lane#1 != 'x')] <- where (lane#1 != 'x') <- [id=id#0:VARCHAR, lane=lane#1:VARCHAR, k=null:BIGINT] <- the rows"},
		{"only the query inside, of an item that the query between reads and the outer query does not",
			"select id from (select id, n from (select id, lane, cast((select t from unnest(tags) as t) as int) as n from stdin) as a where lane <> 'x') as m where id <> 'a'",
			"id=id#0:VARCHAR | where (id#0 != 'a') also rows(tags#3) <- [id=id#0:VARCHAR, n=null:INTEGER | where (lane#1 != 'x')] <- where (lane#1 != 'x') <- [id=id#0:VARCHAR, lane=lane#1:VARCHAR, n=null:INTEGER] <- the rows"},
		{"and the whole item where the outer query reads it too",
			"select id, n from (select id, n from (select id, lane, cast((select t from unnest(tags) as t) as int) as n from stdin) as a where lane <> 'x') as m where id <> 'a'",
			"id=id#0:VARCHAR, n=(tags#3)::INTEGER:INTEGER | where (id#0 != 'a') also (tags#3)::INTEGER <- [id=id#0:VARCHAR, n=(tags#3)::INTEGER:INTEGER | where (lane#1 != 'x')] <- where (lane#1 != 'x') <- [id=id#0:VARCHAR, lane=lane#1:VARCHAR, n=(tags#3)::INTEGER:INTEGER] <- the rows"},
		{"and the query inside alone where only the where between reads the item",
			"select id from (select id from (select id, lane, cast((select t from unnest(tags) as t) as int) as n from stdin) as a where lane <> 'x' or n > 0) as m where id <> 'a'",
			"id=id#0:VARCHAR | where (id#0 != 'a') also (tags#3) <- [id=id#0:VARCHAR | where ((lane#1 != 'x') or ((tags#3)::INTEGER > 0:INTEGER))] <- where ((lane#1 != 'x') or ((tags#3)::INTEGER > 0:INTEGER)) <- [id=id#0:VARCHAR, lane=lane#1:VARCHAR, n=(tags#3)::INTEGER:INTEGER] <- the rows"},
		{"the queries inside alone where only a side of the outer where reads the item, which computes it where it needs the value",
			"select id from (select id, lane, cast((select t from unnest(tags) as t) as int) as n from stdin) as a where lane <> 'x' or n > 0",
			"id=id#0:VARCHAR | where ((lane#1 != 'x') or ((tags#3)::INTEGER > 0:INTEGER)) also (tags#3) <- [id=id#0:VARCHAR, lane=lane#1:VARCHAR, n=(tags#3)::INTEGER:INTEGER] <- the rows"},
		{"also through the list of a query between",
			"select id from (select id, n from (select id, lane, cast((select t from unnest(tags) as t) as int) as n from stdin) as a where lane <> 'x') as m where id <> 'a' or n > 0",
			"id=id#0:VARCHAR | where ((id#0 != 'a') or ((tags#3)::INTEGER > 0:INTEGER)) also (tags#3) <- [id=id#0:VARCHAR, n=(tags#3)::INTEGER:INTEGER | where (lane#1 != 'x')] <- where (lane#1 != 'x') <- [id=id#0:VARCHAR, lane=lane#1:VARCHAR, n=(tags#3)::INTEGER:INTEGER] <- the rows"},
		{"and through one that only selects",
			"select id from (select id, n from (select id, lane, cast((select t from unnest(tags) as t) as int) as n from stdin) as a) as m where id <> 'a' or n > 0",
			"id=id#0:VARCHAR | where ((id#0 != 'a') or ((tags#3)::INTEGER > 0:INTEGER)) also (tags#3) <- [id=id#0:VARCHAR, n=n#2:INTEGER] <- the rows <- [id=id#0:VARCHAR, lane=null:VARCHAR, n=(tags#3)::INTEGER:INTEGER] <- the rows"},
		{"but the whole item where the side can fail, which DuckDB leaves above the list",
			"select id from (select id, lane, cast((select t from unnest(tags) as t) as int) as n from stdin) as a where lane <> 'x' or n::varchar::int > 0",
			"id=id#0:VARCHAR | where ((lane#1 != 'x') or ((tags#3)::INTEGER::VARCHAR::INTEGER > 0:INTEGER)) also (tags#3)::INTEGER <- [id=id#0:VARCHAR, lane=lane#1:VARCHAR, n=(tags#3)::INTEGER:INTEGER] <- the rows"},
		{"where the where between has such a side",
			"select id from (select id from (select id, lane, cast((select t from unnest(tags) as t) as int) as n from stdin) as a where lane <> 'x' or n::varchar::int > 0) as m where id <> 'a'",
			"id=id#0:VARCHAR | where (id#0 != 'a') also (tags#3)::INTEGER <- [id=id#0:VARCHAR | where ((lane#1 != 'x') or ((tags#3)::INTEGER::VARCHAR::INTEGER > 0:INTEGER))] <- where ((lane#1 != 'x') or ((tags#3)::INTEGER::VARCHAR::INTEGER > 0:INTEGER)) <- [id=id#0:VARCHAR, lane=lane#1:VARCHAR, n=(tags#3)::INTEGER:INTEGER] <- the rows"},
		{"where the side can fail once it has the item of the query between",
			"select id from (select id, n::varchar::int as k from (select id, lane, cast((select t from unnest(tags) as t) as int) as n from stdin) as a where lane <> 'x') as m where id <> 'a' or k > 0",
			"id=id#0:VARCHAR | where ((id#0 != 'a') or ((tags#3)::INTEGER::VARCHAR::INTEGER > 0:INTEGER)) also (tags#3)::INTEGER <- [id=id#0:VARCHAR, k=(tags#3)::INTEGER::VARCHAR::INTEGER:INTEGER | where (lane#1 != 'x')] <- where (lane#1 != 'x') <- [id=id#0:VARCHAR, lane=lane#1:VARCHAR, n=(tags#3)::INTEGER:INTEGER] <- the rows"},
		{"where the query between keeps the side of the outer where above its own where, beside = any",
			"select id from (select id, n from (select id, tags, cast((select t from unnest(tags) as t) as int) as n from stdin) as a where 'x' = any(tags)) as m where id <> 'a' or n > 0",
			"id=id#0:VARCHAR | where ((id#0 != 'a') or ((tags#3)::INTEGER > 0:INTEGER)) also (tags#3)::INTEGER <- [id=id#0:VARCHAR, n=(tags#3)::INTEGER:INTEGER | where ('x' = any(tags#3))] <- where ('x' = any(tags#3)) <- [id=id#0:VARCHAR, tags=tags#3:VARCHAR[], n=(tags#3)::INTEGER:INTEGER] <- the rows"},
		{"and where the outer query reads the item in another place too",
			"select id, n from (select id, lane, cast((select t from unnest(tags) as t) as int) as n from stdin) as a where lane <> 'x' or n > 0",
			"id=id#0:VARCHAR, n=(tags#3)::INTEGER:INTEGER | where ((lane#1 != 'x') or ((tags#3)::INTEGER > 0:INTEGER)) also (tags#3)::INTEGER <- [id=id#0:VARCHAR, lane=lane#1:VARCHAR, n=(tags#3)::INTEGER:INTEGER] <- the rows"},
		{"but not where the query between has a query inside its own list",
			"select id from (select *, (select count(*) from unnest(tags) as t) as n from (select id, tags, (select count(*) from unnest(tags) as t) as k from stdin) as a where id <> 'b') as m where id <> 'a'",
			"id=id#0:VARCHAR | where (id#0 != 'a') also rows(tags#3) <- [id=id#0:VARCHAR, tags=null:VARCHAR[], k=null:BIGINT, n=null:BIGINT | where (id#0 != 'b') also rows(tags#3)] <- where (id#0 != 'b') also rows(tags#3) <- [id=id#0:VARCHAR, tags=tags#3:VARCHAR[], k=null:BIGINT] <- the rows"},
		{"nor where the outer query has no filter",
			"select id from (select * from (select id, lane, (select count(*) from unnest(tags) as t) as k from stdin) as a where lane <> 'x') as m",
			"id=id#0:VARCHAR <- [id=id#0:VARCHAR, lane=null:VARCHAR, k=null:BIGINT | where (lane#1 != 'x') also rows(tags#3)] <- where (lane#1 != 'x') also rows(tags#3) <- [id=id#0:VARCHAR, lane=lane#1:VARCHAR, k=null:BIGINT] <- the rows"},
		{"a query that only selects, over one that groups, leaves out an aggregate that the outer query does not read",
			"select lane from (select * from (select lane, max(n) as most from stdin group by lane) as a) as m",
			"lane=lane#0:VARCHAR <- [lane=lane#0:VARCHAR, most=null:BIGINT] <- the rows <- lane=lane#0:VARCHAR, most=null:BIGINT | group lane#1: max(null:BIGINT):BIGINT"},
		{"a column that only an unread column reads is not read either, below a query that cuts its rows",
			"select id from (select * from (select id, upper(lane) as l from stdin order by n) as a limit 5) as m",
			"id=id#0:VARCHAR <- id=id#0:VARCHAR, l=null:VARCHAR | limit 5 offset 0 <- id=id#0:VARCHAR, l=null:VARCHAR | sort n#2"},
		{"below one with a where, whose list the outer query computes",
			"select id from (select * from (select id, upper(lane) as l from stdin order by n) as a where id <> 'b') as m",
			"id=id#0:VARCHAR <- [id=id#0:VARCHAR, l=null:VARCHAR | where (id#0 != 'b')] <- where (id#0 != 'b') <- id=id#0:VARCHAR, l=null:VARCHAR | sort n#2"},
		{"and below one that groups, with an aggregate that nothing reads",
			"select lane from (select lane, max(u) as most from (select lane, upper(id) as u from stdin order by n) as a group by lane) as m",
			"lane=lane#0:VARCHAR <- lane=lane#0:VARCHAR, most=null:VARCHAR | group lane#0: max(null:VARCHAR):VARCHAR <- lane=lane#1:VARCHAR, u=null:VARCHAR | sort n#2"},
		{"through three queries",
			"select id from (select * from (select * from (select id, upper(lane) as l from stdin order by n) as a order by id) as b limit 5) as m",
			"id=id#0:VARCHAR <- id=id#0:VARCHAR, l=null:VARCHAR | limit 5 offset 0 <- id=id#0:VARCHAR, l=null:VARCHAR | sort id#0 <- id=id#0:VARCHAR, l=null:VARCHAR | sort n#2"},
		{"but not below select distinct, which reads every column",
			"select id from (select distinct id, l from (select id, upper(lane) as l from stdin order by n) as a) as m",
			"id=id#0:VARCHAR <- id=id#0:VARCHAR, l=l#1:VARCHAR | distinct id#0, l#1 <- id=id#0:VARCHAR, l=upper(lane#1):VARCHAR | sort n#2"},
		{"nor where the where between reads it",
			"select id from (select id from (select id, upper(lane) as l from stdin order by n) as a where l <> 'X') as m",
			"id=id#0:VARCHAR <- [id=id#0:VARCHAR | where (l#1 != 'X')] <- where (l#1 != 'X') <- id=id#0:VARCHAR, l=upper(lane#1):VARCHAR | sort n#2"},
		{"a query that keeps its list computes the rows of a query inside an item that nothing reads",
			"select id from (select id, cast((select t from unnest(tags) as t) as int) as k from stdin order by id) as m",
			"id=id#0:VARCHAR <- id=id#0:VARCHAR, k=null:INTEGER also rows(tags#3) | sort id#0"},
		{"each query inside such an item",
			"select id from (select id, coalesce((select t from unnest(tags) as t), (select t from unnest(facet.tags) as t)) as k from stdin limit 5) as m",
			"id=id#0:VARCHAR <- limit 5 offset 0 | id=id#0:VARCHAR, k=null:VARCHAR also rows(tags#3) also rows(facet#4.tags#1)"},
		{"and the whole of a query inside that its own order by reads",
			"select id from (select id, (select t from unnest(tags) as t) as k from stdin order by k) as m",
			"id=id#0:VARCHAR <- id=id#0:VARCHAR, k=null:VARCHAR also rows(tags#3) | sort (tags#3)"},
		{"with", "with a as (select id, lane from stdin), b as (select id from a where lane = 'done') select * from b",
			"id=id#0:VARCHAR <- [id=id#0:VARCHAR | where (lane#1 = 'done')] <- where (lane#1 = 'done') <- [id=id#0:VARCHAR, lane=lane#1:VARCHAR] <- the rows"},
	} {
		t.Run(c.name, func(t *testing.T) {
			q, _, err := bindSQL(t, c.sql, board)
			if err != nil {
				t.Fatal(err)
			}
			if got := dumpQueries(q); got != c.want {
				t.Errorf("%s\n got %s\nwant %s", c.sql, got, c.want)
			}
		})
	}
}

// A name of the outer query is a column of the result of the inner one, and
// nothing else of it. The answers are those of DuckDB 2.0.1.
func TestDerived_Names(t *testing.T) {
	for _, c := range []struct{ name, sql, want string }{
		{"the alias of the query", "select t.id from (select id from stdin) as t", "id=id#0:VARCHAR"},
		{"the name without an alias", "select unnamed_subquery.id from (select id from stdin)", "id=id#0:VARCHAR"},
		{"the alias in another case", `select T.id from (select id from stdin) as "t"`, "id=id#0:VARCHAR"},
		{"an alias that is the name of the input", "select stdin.k from (select id as k from stdin) as stdin", "k=k#0:VARCHAR"},
		{"names after the alias", "select a, b from (select id, lane from stdin) as t(a, b)", "a=a#0:VARCHAR, b=b#1:VARCHAR"},
		{"names for the first columns", "select a, lane from (select id, lane from stdin) as t(a)", "a=a#0:VARCHAR, lane=lane#1:VARCHAR"},
		{"names swapped inside", "select id from (select lane as id, id as lane from stdin)", "id=id#1:VARCHAR"},
		{"the first of two columns of one name", "select id from (select id, n as id from stdin)", "id=id#0:VARCHAR"},
		{"the column in the same spelling", "select ID from (select id, n as ID from stdin)", "ID=ID#2:BIGINT"},
		{"star", "select * from (select id, n as m from stdin)", "id=id#0:VARCHAR, m=m#2:BIGINT"},
		{"star of the alias, without a column", "select t.* exclude (id) from (select id, n as m from stdin) t", "m=m#2:BIGINT"},
		{"the name of a query of with", "with a as (select id from stdin) select a.id from a", "id=id#0:VARCHAR"},
		{"in another case", "with Ready as (select id from stdin) select READY.id from ready", "id=id#0:VARCHAR"},
		{"its names", "with a(x, y) as (select id, lane from stdin) select y from a", "y=y#1:VARCHAR"},
		{"more names than columns", "with a(x, y, z) as (select id, lane from stdin) select * from a", "x=x#0:VARCHAR, y=y#1:VARCHAR"},
		{"a query of with that hides the input", "with stdin as (select id as k from stdin) select k from stdin", "k=k#0:VARCHAR"},
		{"a query of with that reads the one before", "with a as (select id as k from stdin), b as (select k as j from a) select j from b", "j=j#0:VARCHAR"},
		{"a query in from that reads one of with", "with a as (select id as k from stdin) select k from (select k from a)", "k=k#0:VARCHAR"},
		{"with inside a query in from", "select k from (with a as (select id as k from stdin) select k from a)", "k=k#0:VARCHAR"},
		{"a later query of the same name", "with a as (select id as k from stdin), b as (select k from a) select k from (with a as (select lane as k from stdin) select k from a)", "k=k#1:VARCHAR"},
		{"a query of with that nothing reads", "with a as (select nope from stdin) select id from stdin", "id=id#0:VARCHAR"},
	} {
		t.Run(c.name, func(t *testing.T) {
			q, _, err := bindSQL(t, c.sql, board)
			if err != nil {
				t.Fatal(err)
			}
			if got := dump(q); got != c.want {
				t.Errorf("%s\n got %s\nwant %s", c.sql, got, c.want)
			}
		})
	}
}

func TestDerived_NamesThatAreNotThere(t *testing.T) {
	for _, c := range []struct {
		name, sql string
		kind      diag.Kind
		message   string
		at        string
	}{
		{"a column that the inner query leaves out", "select lane from (select id from stdin)", diag.ColumnNotFound,
			`the query in FROM has no column "lane". Its only column is id`, "lane"},
		{"with an alias", "select lane from (select id, n from stdin) as t", diag.ColumnNotFound,
			`t has no column "lane". Its columns are: id, n`, "lane"},
		{"the table of the inner query", "select stdin.id from (select id from stdin)", diag.ColumnNotFound,
			`"stdin" is neither a column nor the table: this query calls it unnamed_subquery`, "stdin"},
		{"the alias of the inner table", "select s.id from (select id from stdin as s) as t", diag.ColumnNotFound,
			`"s" is neither a column nor the table: this query calls it t`, "s"},
		{"the old name of a renamed column", "select id from (select id, lane from stdin) as t(a)", diag.ColumnNotFound,
			`t has no column "id". Its columns are: a, lane`, "id"},
		{"more names than columns", "select * from (select id, lane from stdin) as t(a, b, c, d)", diag.SQLSyntax,
			"the query has 2 columns, and 4 names are given to them: give as many names as it has columns, or fewer", "c, d"},
		{"a name past the last column of a query of with", "with a(x, y, z) as (select id, lane from stdin) select z from a", diag.ColumnNotFound,
			`a has no column "z". Its columns are: x, y`, "z"},
		{"a column in a case that two have", "select Id from (select id, n as ID from stdin)", diag.ColumnNotFound,
			`"Id" could be any of the columns that differ from it only in case ("id", "ID"): use the spelling of one of them`, "Id"},
		{"a query of with under its name after an alias", "with a as (select id from stdin) select a.id from a as b", diag.TableNotFound,
			`table "a" not found: this query calls it b`, "a"},
		{"a query of with that comes later", "with a as (select * from b), b as (select id from stdin) select * from a", diag.TableNotFound,
			`table "b" not found: a query of WITH reads only the queries before it, and b comes after a: define b first`, "b"},
		{"a query of with that comes later, after another one", "with z as (select id from stdin), a as (select * from b), b as (select id from z) select * from a", diag.TableNotFound,
			`table "b" not found: a query of WITH reads only the queries before it, and b comes after a: define b first`, "b"},
		{"a query of with that comes later, in a query in from", "select * from (with a as (select * from b), b as (select id from stdin) select * from a)", diag.TableNotFound,
			`table "b" not found: a query of WITH reads only the queries before it, and b comes after a: define b first`, "b"},
		{"a place after a query of with", "with a as (select id, tags from stdin) select * from a.tags", diag.TableNotFound,
			`table "a.tags" not found: a is a query of WITH, and only the input has places after a dot, as in from stdin.tags. unnest opens a list column of a, as in from a, unnest(a.tags) as t(x)`, "a.tags"},
		{"a place after a query of with that hides the input", "with stdin as (select id, facet from stdin) select * from stdin.facet", diag.TableNotFound,
			`table "stdin.facet" not found: WITH defines stdin, which hides the input, and only the input has places after a dot: give the query of WITH another name`, "stdin.facet"},
		{"two columns of one name", "with a as (select lane, lane, id from stdin) select x from a", diag.ColumnNotFound,
			`a has no column "x". Its columns are: lane (twice), id. A name means the first column that has it: give each column a name of its own with AS`, "x"},
		{"a table that is neither the input nor a query of with", "with a as (select id from stdin), b as (select id from a) select * from c", diag.TableNotFound,
			`table "c" not found: the input is the table stdin, and WITH defines a, b`, "c"},
		{"a query of with from inside itself", "with a as (select id from a) select * from a", diag.TableNotFound,
			`table "a" not found: a query of WITH reads only the queries before it, and this one is a itself`, "a"},
		{"a mistake in the inner query", "select id from (select nope from stdin)", diag.ColumnNotFound,
			`stdin has no column "nope"`, "nope"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, _, err := bindSQL(t, c.sql, board)
			de, ok := errors.AsType[*diag.Error](err)
			if !ok {
				t.Fatalf("%s: error %v, want a *diag.Error", c.sql, err)
			}
			at := ""
			if de.Span != nil {
				at = c.sql[de.Span.Offset:de.Span.End()]
			}
			if de.Kind != c.kind || !strings.HasPrefix(de.Message, c.message) || at != c.at {
				t.Errorf("%s\n got %s at %q: %s\nwant %s at %q: %s", c.sql, de.Kind, at, de.Message, c.kind, c.at, c.message)
			}
		})
	}
}

// Two columns of one name that a star takes from the inner query have no hint: a
// name of the outer query means the first of them, so no select list of it has
// both. Where the outer query writes a column twice itself, the hint renames it.
func TestDerived_DuplicateColumn(t *testing.T) {
	const twice = "--json cannot write two columns named id: a JSON object keeps one value for each name, and most readers keep only the last"
	for _, c := range []struct{ sql, message, hint string }{
		{"select «*» from (select id, lane as id from stdin)", twice + ". The query that this one reads selects both: give one of them another name there", ""},
		{"with t(id, id) as (select id, lane from stdin) select id, «t.*» from t", twice + ". The query that this one reads selects both: give one of them another name there", ""},
		{"select *, «id» from (select id, lane from stdin)", twice, "select *, id as id_2 from (select id, lane from stdin)"},
	} {
		sql := unmarked(c.sql)
		q, err := parse.Parse(sql)
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		bound, _, err := Bind(q, folding(board), fn.Builtins())
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		checkError(t, DuplicateColumn(q, bound), c.sql, diag.DuplicateColumn, c.message, c.hint, nil)
	}
}
