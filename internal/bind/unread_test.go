package bind

import (
	"strings"
	"testing"
)

// The first column of a query in FROM or of WITH is computed where DuckDB 2.0.1
// computes it below its aggregates, though nothing reads it (keepsFirst), and in
// no other place (testdata/parity/subquery.json has the queries that show it).
func TestUnread_FirstColumn(t *testing.T) {
	const from = "(select cast(lane as bigint) as k, id, closed from stdin) as t"
	for _, c := range []struct{ name, sql, want string }{
		{"an aggregate with distinct beside another, over no column, computes the first column",
			"select count(distinct closed.p) as a, count(*) as c from " + from,
			"a=count(DISTINCT closed.p)#0:BIGINT, c=count_star()#1:BIGINT | group : count(distinct null:\"NULL\"):BIGINT, count():BIGINT <- k=lane#1::BIGINT:BIGINT, id=null:VARCHAR, closed=null:\"NULL\""},
		{"and no other column",
			"select count(distinct closed.p) as a, count(*) as c from (select id, cast(lane as bigint) as k, closed from stdin) as t",
			"a=count(DISTINCT closed.p)#0:BIGINT, c=count_star()#1:BIGINT | group : count(distinct null:\"NULL\"):BIGINT, count():BIGINT <- [id=id#0:VARCHAR, k=null:BIGINT, closed=null:\"NULL\"] <- the rows"},
		{"one aggregate with distinct alone does not",
			"select count(distinct closed.p) as a from " + from,
			"a=count(DISTINCT closed.p)#0:BIGINT | group : count(distinct null:\"NULL\"):BIGINT <- [k=null:BIGINT, id=null:VARCHAR, closed=null:\"NULL\"] <- the rows"},
		{"nor where an aggregate reads a column",
			"select count(distinct closed.p) as a, count(id) as c from " + from,
			"a=count(DISTINCT closed.p)#0:BIGINT, c=count(id)#1:BIGINT | group : count(distinct null:\"NULL\"):BIGINT, count(id#0):BIGINT <- [k=null:BIGINT, id=id#0:VARCHAR, closed=null:\"NULL\"] <- the rows"},
		{"where its filter does",
			"select count(distinct 1) as a, count(*) filter (where id <> 'a') as c from " + from,
			"a=count(DISTINCT 1)#0:BIGINT, c=count_star() FILTER (WHERE (id != 'a'))#1:BIGINT | group : count(distinct 1:INTEGER):BIGINT, count( filter (id#0 != 'a')):BIGINT <- [k=null:BIGINT, id=id#0:VARCHAR, closed=null:\"NULL\"] <- the rows"},
		{"where its order by does",
			"select count(distinct 1) as a, list(1 order by id) as c from " + from,
			"a=count(DISTINCT 1)#0:BIGINT, c=list(1 ORDER BY id)#1:INTEGER[] | group : count(distinct 1:INTEGER):BIGINT, list(1:INTEGER order id#0):INTEGER[] <- [k=null:BIGINT, id=id#0:VARCHAR, closed=null:\"NULL\"] <- the rows"},
		{"or where a key does",
			"select count(distinct 1) as a, count(*) as c from " + from + " group by id",
			"a=count(DISTINCT 1)#1:BIGINT, c=count_star()#2:BIGINT | group id#0: count(distinct 1:INTEGER):BIGINT, count():BIGINT <- [k=null:BIGINT, id=id#0:VARCHAR, closed=null:\"NULL\"] <- the rows"},
		{"a key that is a constant reads none",
			"select count(distinct 1) as a, count(*) as c from " + from + " group by upper('a')",
			"a=count(DISTINCT 1)#1:BIGINT, c=count_star()#2:BIGINT | group upper('a'): count(distinct 1:INTEGER):BIGINT, count():BIGINT <- k=lane#1::BIGINT:BIGINT, id=null:VARCHAR, closed=null:\"NULL\""},
		{"max loses its distinct",
			"select max(distinct closed.p) as a, count(*) as c from " + from,
			"a=max(DISTINCT closed.p)#0:\"NULL\", c=count_star()#1:BIGINT | group : max(distinct null:\"NULL\"):\"NULL\", count():BIGINT <- [k=null:BIGINT, id=null:VARCHAR, closed=null:\"NULL\"] <- the rows"},
		{"and so do first and bool_and",
			"select first(distinct 1) as a, bool_and(distinct true) as b, count(*) as c from " + from,
			"a=\"first\"(DISTINCT 1)#0:INTEGER, b=bool_and(DISTINCT true)#1:BOOLEAN, c=count_star()#2:BIGINT | group : first(distinct 1:INTEGER):INTEGER, bool_and(distinct true:BOOLEAN):BOOLEAN, count():BIGINT <- [k=null:BIGINT, id=null:VARCHAR, closed=null:\"NULL\"] <- the rows"},
		{"the aggregates of order by count",
			"select count(*) as c from " + from + " order by count(distinct 1)",
			"c=count_star()#0:BIGINT | sort count(DISTINCT 1)#1 | group : count():BIGINT, count(distinct 1:INTEGER):BIGINT <- k=lane#1::BIGINT:BIGINT, id=null:VARCHAR, closed=null:\"NULL\""},
		{"and those of having",
			"select 1 as one from " + from + " having count(distinct 1) > 0 and count(*) > 0",
			"one=1:INTEGER | having ((count(DISTINCT 1)#0 > 0:BIGINT) and (count_star()#1 > 0:BIGINT)) | group : count(distinct 1:INTEGER):BIGINT, count():BIGINT <- k=lane#1::BIGINT:BIGINT, id=null:VARCHAR, closed=null:\"NULL\""},
		{"two aggregates with distinct are two kinds",
			"select count(distinct 1) as a, sum(distinct 2) as b from " + from,
			"a=count(DISTINCT 1)#0:BIGINT, b=sum(DISTINCT 2)#1:HUGEINT | group : count(distinct 1:INTEGER):BIGINT, sum(distinct 2:INTEGER):HUGEINT <- k=lane#1::BIGINT:BIGINT, id=null:VARCHAR, closed=null:\"NULL\""},
		{"one that the query writes twice is one",
			"select count(distinct 1) as a, count(distinct 1) as b from " + from,
			"a=count(DISTINCT 1)#0:BIGINT, b=count(DISTINCT 1)#0:BIGINT | group : count(distinct 1:INTEGER):BIGINT <- [k=null:BIGINT, id=null:VARCHAR, closed=null:\"NULL\"] <- the rows"},
		{"a list with distinct that is sorted is two kinds alone",
			"select list(distinct closed.p order by closed.p) as l from " + from,
			"l=list(DISTINCT closed.p ORDER BY closed.p)#0:\"NULL\"[] | group : list(distinct null:\"NULL\" order null:\"NULL\"):\"NULL\"[] <- k=lane#1::BIGINT:BIGINT, id=null:VARCHAR, closed=null:\"NULL\""},
		{"also one that is sorted by a number",
			"select list(distinct 1 order by 1) as l from " + from,
			"l=list(DISTINCT 1 ORDER BY 1)#0:INTEGER[] | group : list(distinct 1:INTEGER):INTEGER[] <- k=lane#1::BIGINT:BIGINT, id=null:VARCHAR, closed=null:\"NULL\""},
		{"not one that is not sorted",
			"select list(distinct closed.p) as l from " + from,
			"l=list(DISTINCT closed.p)#0:\"NULL\"[] | group : list(distinct null:\"NULL\"):\"NULL\"[] <- [k=null:BIGINT, id=null:VARCHAR, closed=null:\"NULL\"] <- the rows"},
		{"nor a sorted one without distinct",
			"select list(closed.p order by closed.p) as l from " + from,
			"l=list(closed.p ORDER BY closed.p)#0:\"NULL\"[] | group : list(null:\"NULL\" order null:\"NULL\"):\"NULL\"[] <- [k=null:BIGINT, id=null:VARCHAR, closed=null:\"NULL\"] <- the rows"},
		{"a first column that is a constant without a value is computed too",
			"select count(distinct 1) as a, count(*) as c from (select cast('zz' as int) as k, id from stdin) as t",
			"a=count(DISTINCT 1)#0:BIGINT, c=count_star()#1:BIGINT | group : count(distinct 1:INTEGER):BIGINT, count():BIGINT <- k='zz'::INTEGER:INTEGER, id=null:VARCHAR"},
		{"in a query of with",
			"with t as (select cast(lane as bigint) as k, id from stdin) select count(distinct 1) as a, count(*) as c from t",
			"a=count(DISTINCT 1)#0:BIGINT, c=count_star()#1:BIGINT | group : count(distinct 1:INTEGER):BIGINT, count():BIGINT <- k=lane#1::BIGINT:BIGINT, id=null:VARCHAR"},
		{"through a query that only selects",
			"select count(distinct 1) as a, count(*) as c from (select * from (select cast(lane as bigint) as k, id from stdin) as u) as t",
			"a=count(DISTINCT 1)#0:BIGINT, c=count_star()#1:BIGINT | group : count(distinct 1:INTEGER):BIGINT, count():BIGINT <- k=lane#1::BIGINT:BIGINT, id=null:VARCHAR also lane#1::BIGINT <- [k=lane#1::BIGINT:BIGINT, id=null:VARCHAR] <- the rows"},
		{"for the rows that the outer where keeps",
			"select count(distinct 1) as a, count(*) as c from " + from + " where id = 'a'",
			"a=count(DISTINCT 1)#0:BIGINT, c=count_star()#1:BIGINT | group : count(distinct 1:INTEGER):BIGINT, count():BIGINT | where (id#0 = 'a') also lane#1::BIGINT <- [k=lane#1::BIGINT:BIGINT, id=id#0:VARCHAR, closed=null:\"NULL\"] <- the rows"},
		{"below select distinct",
			"select distinct count(distinct 1) as a, count(*) as c from " + from,
			"a=count(DISTINCT 1)#0:BIGINT, c=count_star()#1:BIGINT | distinct count(DISTINCT 1)#0, count_star()#1 | group : count(distinct 1:INTEGER):BIGINT, count():BIGINT <- k=lane#1::BIGINT:BIGINT, id=null:VARCHAR, closed=null:\"NULL\""},
		{"and below a limit",
			"select count(distinct 1) as a, count(*) as c from " + from + " limit 5",
			"a=count(DISTINCT 1)#0:BIGINT, c=count_star()#1:BIGINT | limit 5 offset 0 | group : count(distinct 1:INTEGER):BIGINT, count():BIGINT <- k=lane#1::BIGINT:BIGINT, id=null:VARCHAR, closed=null:\"NULL\""},
		{"an aggregate that reads a column and that nothing reads is no reader",
			"select a from (select count(distinct 1) as a, count(id) as c from " + from + ") as o",
			"a=a#0:BIGINT <- a=count(DISTINCT 1)#0:BIGINT, c=null:BIGINT | group : count(distinct 1:INTEGER):BIGINT, count(null:VARCHAR):BIGINT <- k=lane#1::BIGINT:BIGINT, id=null:VARCHAR, closed=null:\"NULL\""},
		{"one that the outer query reads is",
			"select c from (select count(distinct 1) as a, count(id) as c from " + from + ") as o",
			"c=c#1:BIGINT <- a=null:BIGINT, c=count(id)#1:BIGINT | group : count(distinct 1:INTEGER):BIGINT, count(id#0):BIGINT <- [k=null:BIGINT, id=id#0:VARCHAR, closed=null:\"NULL\"] <- the rows"},
		{"an aggregate that nothing reads, and that kept its argument, is no reader either",
			"select 1 as one from (select count(distinct 1) as a, count(id) as c from " + from + ") as o",
			"one=1:INTEGER <- a=null:BIGINT, c=null:BIGINT | group : count(distinct 1:INTEGER):BIGINT, count(id#1):BIGINT <- k=lane#1::BIGINT:BIGINT, id=id#0:VARCHAR, closed=null:\"NULL\""},
		{"also where the outer query reads a key that is a field of a column of nulls",
			"select g from (select closed.p as g, count(distinct 1) as a, count(id) as c from " + from + " group by closed.p) as o",
			"g=g#0:\"NULL\" <- g=null:\"NULL\", a=null:BIGINT, c=null:BIGINT | group null:\"NULL\": count(distinct 1:INTEGER):BIGINT, count(id#1):BIGINT <- k=lane#1::BIGINT:BIGINT, id=id#0:VARCHAR, closed=null:\"NULL\""},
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

// Whether an aggregate reads a column is what DuckDB 2.0.1 says of its argument
// after it made a NULL of each call that it does not compute (madeNull). closed
// is null in every row. The query computes the first column of its table where
// the argument reads no column.
func TestUnread_ArgumentThatReadsNoColumn(t *testing.T) {
	for _, c := range []struct {
		name, arg string
		reads     bool
	}{
		{"a function of a column of nulls", "upper(closed)", false},
		{"the column itself", "closed", true},
		{"a key of it", "closed.p", false},
		{"a function that takes a null", "concat(closed)", true},
		{"a function of what such a function gives of the column", "len(list_min(closed))", false},
		{"a function that takes a null, of a function that does not", "try_strptime(upper(closed), '%Y')", false},
		{"like with the column as the pattern", "lane like closed", false},
		{"like of the column", "closed like lane", false},
		{"like with the column as the escape", "lane like 'a' escape closed", false},
		{"like with a null as the escape", "lane like 'a' escape null", false},
		{"like with an escape", "lane like 'a' escape '!'", true},
		{"a comparison with a null after a column", "lane = cast(null as varchar)", false},
		{"a comparison with a null before a column", "cast(null as varchar) = lane", false},
		{"a comparison with the column of nulls", "lane = closed", true},
		{"is not distinct from a null", "lane is not distinct from null", true},
		{"is distinct from a null", "lane is distinct from null", true},
		{"is null of a function of the column", "upper(closed) is null", false},
		{"coalesce of a function of the column and a column", "coalesce(upper(closed), lane)", true},
		{"coalesce of a function of the column and a constant", "coalesce(upper(closed), 'x')", false},
		{"split_part by a null", "split_part(lane, null, 1)", false},
		{"split_part of a null", "split_part(null, lane, 1)", false},
		{"split_part by the column of nulls", "split_part(lane, closed, 1)", true},
		{"split_part to a null part after a constant", "split_part(lane, ',', null)", true},
		{"split_part to a null part after columns", "split_part(lane, id, null)", false},
		{"split_part of columns", "split_part(lane, id, n)", true},
		{"regexp_matches of a null pattern", "regexp_matches(lane, null)", false},
		{"regexp_matches of a null text", "regexp_matches(null, lane)", true},
		{"regexp_matches with the column of nulls as the pattern", "regexp_matches(lane, closed)", true},
		{"list_contains of the column of nulls, which DuckDB has as a NULL for in alone", "list_contains(closed, 'a')", false},
		{"in the column of nulls", "'a' in closed", false},
		{"list_contains of the column of nulls in a list", "list_contains(tags, closed)", true},
		{"a function with a lambda", "list_transform(tags, lambda x: upper(closed))", true},
		{"a function of a column", "upper(lane)", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			sql := "select count(distinct 1) as a, count(" + c.arg +
				") as c from (select cast(lane as bigint) as k, id, lane, n, tags, closed from stdin) as t"
			q, _, err := bindSQL(t, sql, board)
			if err != nil {
				t.Fatal(err)
			}
			got := dumpQueries(q)
			if reads := !strings.Contains(got, "k=lane#1::BIGINT:BIGINT"); reads != c.reads {
				t.Errorf("%s\nreads a column: %t, want %t\n%s", sql, reads, c.reads, got)
			}
		})
	}
}

// An aggregate that nothing reads keeps what DuckDB 2.0.1 computes of it
// (unusedCalls).
func TestUnread_AggregateThatNothingReads(t *testing.T) {
	const grouped = "(select id as g, count(distinct 1) as a, count(cast(lane as bigint)) as c from stdin group by id) as o"
	for _, c := range []struct{ name, sql, want string }{
		{"an aggregate with distinct that nothing reads keeps its argument",
			"select c from (select count(distinct cast(lane as bigint)) as a, count(*) as c from stdin) as o",
			"c=c#1:BIGINT <- a=null:BIGINT, c=count_star()#1:BIGINT | group : count(distinct lane#1::BIGINT):BIGINT, count():BIGINT"},
		{"and its filter",
			"select c from (select count(distinct 1) filter (where cast(lane as bigint) > 0) as a, count(*) as c from stdin) as o",
			"c=c#1:BIGINT <- a=null:BIGINT, c=count_star()#1:BIGINT | group : count(distinct 1:INTEGER filter (lane#1::BIGINT > 0:BIGINT)):BIGINT, count():BIGINT"},
		{"one that loses its distinct does not",
			"select c from (select max(distinct cast(lane as bigint)) as a, count(*) as c from stdin) as o",
			"c=c#1:BIGINT <- a=null:BIGINT, c=count_star()#1:BIGINT | group : max(null:BIGINT):BIGINT, count():BIGINT"},
		{"no aggregate loses its argument beside one with distinct where nothing reads any",
			"select 1 as one from (select count(distinct 1) as a, count(cast(lane as bigint)) as c from stdin) as o",
			"one=1:INTEGER <- a=null:BIGINT, c=null:BIGINT | group : count(distinct 1:INTEGER):BIGINT, count(lane#1::BIGINT):BIGINT"},
		{"one does where the outer query reads another",
			"select a from (select count(distinct 1) as a, count(cast(lane as bigint)) as c from stdin) as o",
			"a=a#0:BIGINT <- a=count(DISTINCT 1)#0:BIGINT, c=null:BIGINT | group : count(distinct 1:INTEGER):BIGINT, count(null:BIGINT):BIGINT"},
		{"and without an aggregate with distinct",
			"select 1 as one from (select count(cast(lane as bigint)) as c from stdin) as o",
			"one=1:INTEGER <- c=null:BIGINT | group : count(null:BIGINT):BIGINT"},
		{"a key that the outer list reads is a column of the aggregates",
			"select g from " + grouped,
			"g=g#0:VARCHAR <- g=id#0:VARCHAR, a=null:BIGINT, c=null:BIGINT | group id#0: count(distinct 1:INTEGER):BIGINT, count(null:BIGINT):BIGINT"},
		{"and one that the outer order by reads",
			"select 1 as one from " + grouped + " order by g",
			"one=1:INTEGER | sort g#0 <- g=id#0:VARCHAR, a=null:BIGINT, c=null:BIGINT | group id#0: count(distinct 1:INTEGER):BIGINT, count(null:BIGINT):BIGINT"},
		{"not one that only the outer where reads, which goes below the aggregates",
			"select 1 as one from " + grouped + " where g <> 'a'",
			"one=1:INTEGER | where (g#0 != 'a') <- g=id#0:VARCHAR, a=null:BIGINT, c=null:BIGINT | group id#0: count(distinct 1:INTEGER):BIGINT, count(lane#1::BIGINT):BIGINT"},
		{"an aggregate that the outer where reads is one",
			"select 1 as one from " + grouped + " where a > 0",
			"one=1:INTEGER | where (a#1 > 0:BIGINT) <- g=null:VARCHAR, a=count(DISTINCT 1)#1:BIGINT, c=null:BIGINT | group id#0: count(distinct 1:INTEGER):BIGINT, count(null:BIGINT):BIGINT"},
		{"a key in an item that a constant decides is none",
			"select g from (select (1 = 1 or id <> 'a') as g, count(distinct 1) as a, count(cast(lane as bigint)) as c from stdin group by id) as o",
			"g=g#0:BOOLEAN <- g=((1:INTEGER = 1:INTEGER) or (id#0 != 'a')):BOOLEAN, a=null:BIGINT, c=null:BIGINT | group id#0: count(distinct 1:INTEGER):BIGINT, count(lane#1::BIGINT):BIGINT"},
		{"nor a key in a function of a column of nulls",
			"select g from (select upper(closed) as g, count(distinct 1) as a, count(cast(lane as bigint)) as c from stdin group by closed) as o",
			"g=g#0:VARCHAR <- g=upper(closed#0~>VARCHAR):VARCHAR, a=null:BIGINT, c=null:BIGINT | group closed#6: count(distinct 1:INTEGER):BIGINT, count(lane#1::BIGINT):BIGINT"},
		{"a key in the order by of the query is one",
			"select 1 as one from (select count(distinct 1) as a, count(cast(lane as bigint)) as c from stdin group by id order by id) as o",
			"one=1:INTEGER <- a=null:BIGINT, c=null:BIGINT | sort id#0 | group id#0: count(distinct 1:INTEGER):BIGINT, count(null:BIGINT):BIGINT"},
		{"an aggregate in its having is one",
			"select 1 as one from (select count(distinct 1) as a, count(cast(lane as bigint)) as c from stdin group by id having id <> 'a' or count(*) > 5) as o",
			"one=1:INTEGER <- a=null:BIGINT, c=null:BIGINT | having ((id#0 != 'a') or (count_star()#3 > 5:BIGINT)) | group id#0: count(distinct 1:INTEGER):BIGINT, count(null:BIGINT):BIGINT, count():BIGINT"},
		{"not one beside a side of or that is true",
			"select 1 as one from (select count(distinct 1) as a, count(cast(lane as bigint)) as c from stdin group by id having 1 = 1 or count(*) > 5) as o",
			"one=1:INTEGER <- a=null:BIGINT, c=null:BIGINT | having ((1:INTEGER = 1:INTEGER) or (count_star()#3 > 5:BIGINT)) | group id#0: count(distinct 1:INTEGER):BIGINT, count(lane#1::BIGINT):BIGINT, count():BIGINT"},
		{"not a key that the outer list reads only beside a side of or that is true",
			"select g = 'a' or 1 = 1 as v from " + grouped,
			"v=((g#0 = 'a') or (1:INTEGER = 1:INTEGER)):BOOLEAN <- g=id#0:VARCHAR, a=null:BIGINT, c=null:BIGINT | group id#0: count(distinct 1:INTEGER):BIGINT, count(lane#1::BIGINT):BIGINT"},
		{"nor one in a call that DuckDB makes a NULL of",
			"select left(g, null) as v from " + grouped,
			"v=left(g#0, null:\"NULL\"):VARCHAR <- g=id#0:VARCHAR, a=null:BIGINT, c=null:BIGINT | group id#0: count(distinct 1:INTEGER):BIGINT, count(lane#1::BIGINT):BIGINT"},
		{"nor an aggregate that the outer where reads beside a side of or that is true",
			"select 1 as one from " + grouped + " where a > 0 or 1 = 1",
			"one=1:INTEGER | where ((a#1 > 0:BIGINT) or (1:INTEGER = 1:INTEGER)) <- g=null:VARCHAR, a=count(DISTINCT 1)#1:BIGINT, c=null:BIGINT | group id#0: count(distinct 1:INTEGER):BIGINT, count(lane#1::BIGINT):BIGINT"},
		{"nor a key that a query around reads only in such a call, through a query that selects it",
			"select len(v) as w from (select g2 as v from (select closed as g2, count(distinct 1) as a, count(cast(lane as bigint)) as c from stdin group by closed) as o) as p",
			"w=len(v#0):BIGINT <- [v=g2#0:\"NULL\"] <- the rows <- g2=closed#0:\"NULL\", a=null:BIGINT, c=null:BIGINT | group closed#6: count(distinct 1:INTEGER):BIGINT, count(lane#1::BIGINT):BIGINT"},
		{"but a key that the order by of the query names, also where the outer list reads it only so",
			"select g = 'a' or 1 = 1 as v from (select id as g, count(distinct 1) as a, count(cast(lane as bigint)) as c from stdin group by id order by g) as o",
			"v=((g#0 = 'a') or (1:INTEGER = 1:INTEGER)):BOOLEAN <- g=id#0:VARCHAR, a=null:BIGINT, c=null:BIGINT | sort id#0 | group id#0: count(distinct 1:INTEGER):BIGINT, count(null:BIGINT):BIGINT"},
		{"nor an aggregate of a query around that its query around reads only beside a side of or that is true",
			"select m = 1 or 1 = 1 as v from (select max(a) as m from " + grouped + ") as p",
			"v=((m#0 = 1:BIGINT) or (1:INTEGER = 1:INTEGER)):BOOLEAN <- m=max(a)#0:BIGINT | group : max(a#1):BIGINT <- g=null:VARCHAR, a=count(DISTINCT 1)#1:BIGINT, c=null:BIGINT | group id#0: count(distinct 1:INTEGER):BIGINT, count(lane#1::BIGINT):BIGINT"},
		{"but one that it reads as it is",
			"select m from (select max(a) as m from " + grouped + ") as p",
			"m=m#0:BIGINT <- m=max(a)#0:BIGINT | group : max(a#1):BIGINT <- g=null:VARCHAR, a=count(DISTINCT 1)#1:BIGINT, c=null:BIGINT | group id#0: count(distinct 1:INTEGER):BIGINT, count(null:BIGINT):BIGINT"},
		{"nor such an aggregate beside one that its having reads",
			"select m = 1 or 1 = 1 as v from (select max(a) as m from " + grouped + " having count(*) > 0) as p",
			"v=((m#0 = 1:BIGINT) or (1:INTEGER = 1:INTEGER)):BOOLEAN <- m=max(a)#0:BIGINT | having (count_star()#1 > 0:BIGINT) | group : max(a#1):BIGINT, count():BIGINT <- g=null:VARCHAR, a=count(DISTINCT 1)#1:BIGINT, c=null:BIGINT | group id#0: count(distinct 1:INTEGER):BIGINT, count(lane#1::BIGINT):BIGINT"},
		{"but one that its having reads",
			"select m = 1 or 1 = 1 as v from (select max(a) as m from " + grouped + " having max(a) > 0) as p",
			"v=((m#0 = 1:BIGINT) or (1:INTEGER = 1:INTEGER)):BOOLEAN <- m=max(a)#0:BIGINT | having (max(a)#0 > 0:BIGINT) | group : max(a#1):BIGINT <- g=null:VARCHAR, a=count(DISTINCT 1)#1:BIGINT, c=null:BIGINT | group id#0: count(distinct 1:INTEGER):BIGINT, count(null:BIGINT):BIGINT"},
		{"nor the first column that a query around computes beside two aggregates with distinct alone",
			"select 1 as one from (select count(distinct 1) as p1, sum(distinct 1) as p2 from " + grouped + ") as q",
			"one=1:INTEGER <- p1=null:BIGINT, p2=null:HUGEINT | group : count(distinct 1:INTEGER):BIGINT, sum(distinct 1:INTEGER):HUGEINT <- g=id#0:VARCHAR, a=null:BIGINT, c=null:BIGINT | group id#0: count(distinct 1:INTEGER):BIGINT, count(lane#1::BIGINT):BIGINT"},
		{"but the one that it computes beside one with distinct and one without",
			"select 1 as one from (select count(distinct 1) as p1, count(*) as p2 from " + grouped + ") as q",
			"one=1:INTEGER <- p1=null:BIGINT, p2=null:BIGINT | group : count(distinct 1:INTEGER):BIGINT, count():BIGINT <- g=id#0:VARCHAR, a=null:BIGINT, c=null:BIGINT | group id#0: count(distinct 1:INTEGER):BIGINT, count(null:BIGINT):BIGINT"},
		{"but a key of a column of nulls that a query around reads as it is",
			"select v from (select g2 as v from (select closed as g2, count(distinct 1) as a, count(cast(lane as bigint)) as c from stdin group by closed) as o) as p",
			"v=v#0:\"NULL\" <- [v=g2#0:\"NULL\"] <- the rows <- g2=closed#0:\"NULL\", a=null:BIGINT, c=null:BIGINT | group closed#6: count(distinct 1:INTEGER):BIGINT, count(null:BIGINT):BIGINT"},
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
