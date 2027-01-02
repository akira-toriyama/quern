package bind

import (
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/plan"
)

// dumpFirst prints the sides that the WHERE over an unnest of FROM is given as
// those that DuckDB tests before it (plan.Filter, First), or "".
func dumpFirst(q *plan.Query) string {
	for n := q.Root; n != nil; {
		switch x := n.(type) {
		case *plan.Scan:
			n = x.From
		case *plan.Project:
			n = x.Input
		case *plan.Limit:
			n = x.Input
		case *plan.Sort:
			n = x.Input
		case *plan.DistinctRows:
			n = x.Input
		case *plan.Filter:
			if x.First != nil {
				return dumpExpr(x.First)
			}
			n = x.Input
		case *plan.Aggregate:
			n = x.Input
		case *plan.Unnest:
			n = x.Input
		default:
			n = nil
		}
	}
	return ""
}

// The WHERE over an unnest of FROM is given the sides of the queries around it
// that DuckDB 2.0.1 tests before its own (first.go). DuckDB was measured with
// each form here, over rows in which the WHERE fails in a row that the side
// drops: it answers where the WHERE has the side, and stops where it has none
// (testdata/parity/subquery.json has queries that show it).
func TestFirst(t *testing.T) {
	const (
		rows  = "select id, host, zone, day, note, gone, tags, tag from stdin, unnest(tags) as u(tag) where host::int > 0"
		in13  = "(id#0 in (1:BIGINT, 3:BIGINT))"
		noneB = "(zone#2 not like 'b%')"
	)
	for _, c := range []struct{ name, sql, want string }{
		// The forms that DuckDB leaves as they are, and tests first.
		{"an in list", "select id from (" + rows + ") where id in (1, 3)", in13},
		{"an or", "select id from (" + rows + ") where id = 1 or id = 3", "((id#0 = 1:BIGINT) or (id#0 = 3:BIGINT))"},
		{"not like", "select id from (" + rows + ") where zone not like 'b%'", noneB},
		{"is distinct from", "select id from (" + rows + ") where id is distinct from 2", "(id#0 is distinct from 2:BIGINT)"},
		{"is null", "select id from (" + rows + ") where zone is null", "(zone#2 is null)"},
		{"a function that tests a text", "select id from (" + rows + ") where not starts_with(zone, 'b')", "not starts_with(zone#2, 'b')"},
		{"the or that DuckDB makes of the not of an and", "select id from (" + rows + ") where not (id = 2 and zone = 'b')", "not ((id#0 = 2:BIGINT) and (zone#2 = 'b'))"},
		{"each side of an and that the query writes", "select id from (" + rows + ") where id in (1, 3) and zone not like 'b%'", "(" + in13 + " and " + noneB + ")"},
		{"a column that the list gives under another name", "select k from (select id as k, host from stdin, unnest(tags) as u(tag) where host::int > 0) where k in (1, 3)", in13},

		// A comparison with a value is tested after the WHERE.
		{"a comparison with a value", "select id from (" + rows + ") where id <> 2", ""},
		{"beside a side that is tested first", "select id from (" + rows + ") where id <> 2 and id in (1, 3)", in13},
		{"the and that DuckDB makes of the not of an or, side by side", "select id from (" + rows + ") where not (zone like 'b%' or id = 9)", "not (zone#2 like 'b%')"},
		{"a like without a wildcard, which DuckDB compares", "select id from (" + rows + ") where zone like 'a'", ""},

		// A side that can fail as DuckDB binds it stays above, as the query writes
		// it: a NOT is one side there.
		{"a quoted string that is compared with a number", "select id from (" + rows + ") where id in ('1', '3')", ""},
		{"one that is compared with a date", "select id from (" + rows + ") where day in ('2026-01-01', '2026-01-03')", ""},
		{"a date that the query writes as one", "select id from (" + rows + ") where day is distinct from date '2026-01-02'", ""},
		{"such a side beside one that moves", "select id from (" + rows + ") where zone not like 'b%' and id <> '9'", noneB},
		{"in a not, the whole not stays", "select id from (" + rows + ") where not (zone like 'b%' or id = '9')", ""},
		{"a not with a part that reads the element", "select id from (" + rows + ") where not (zone like 'b%' or tag = 'zz')", ""},
		{"beside a side that reads the element", "select id from (" + rows + ") where zone not like 'b%' and tag <> 'zz'", noneB},

		// The select lists on the way.
		{"an item that cannot fail", "select id from (select id, upper(zone) as z from (" + rows + ") as a) as b where id in (1, 3)", in13},
		{"a column that is a JSON, as it is", "select id from (select id, note from (" + rows + ") as a) as b where id in (1, 3)", in13},
		{"a constant under a cast", "select id from (select id, '5'::int as z from (" + rows + ") as a) as b where id in (1, 3)", ""},
		{"an item that can fail", "select id from (select id, zone::int as z from (" + rows + ") as a) as b where id in (1, 3)", ""},
		{"a side that reads an item that is computed", "select id from (select id, upper(zone) as z from (" + rows + ") as a) as b where z not like 'B%'", ""},
		{"beside such a side", "select id from (select id, upper(zone) as z from (" + rows + ") as a) as b where z not like 'B%' and id in (1, 3)", in13},

		// A WHERE between moves as a whole, or stays with all that is above it.
		{"a where between that moves", "select id from (select id from (" + rows + ") as a where zone is not null) as b where id in (1, 3)", "((zone#2 is not null) and " + in13 + ")"},
		{"one with a comparison, which moves and is tested later", "select id from (select id from (" + rows + ") as a where zone <> 'b') as b where id in (1, 3)", in13},
		{"one that reads an item that is computed stays", "select id from (select id, z from (select id, upper(zone) as z from (" + rows + ") as a) as b where z <> 'B') as c where id in (1, 3)", ""},
		{"one with a side that can fail stays, and its other sides move", "select id from (select id from (" + rows + ") as a where zone not like 'b%' and id > '0') as b where id in (1, 3)", noneB},
		{"one that reads no column stays", "select id from (select id from (" + rows + ") as a where 1 = 1) as b where id in (1, 3)", ""},
		{"a function of a column that is null in every row reads none", "select id from (select id from (" + rows + ") as a where upper(gone) is null) as b where id in (1, 3)", ""},
		{"a coalesce that quern makes a text", "select id from (select id from (" + rows + ") as a where coalesce(day, '-') is not null) as b where id in (1, 3)", ""},
		{"one with = any stays, and its other sides move", "select id from (select id from (" + rows + ") as a where 'x' = any(tags) and zone not like 'b%') as b where id in (1, 3)", noneB},

		// The WHERE over the unnest.
		{"a side of it that can fail and is no comparison with a value", "select id from (select id from stdin, unnest(tags) as u(tag) where host::int in (1, 2)) where id in (1, 3)", ""},
		{"a comparison with a date that the query writes", "select id from (select id from stdin, unnest(tags) as u(tag) where host::date > date '2026-01-01') where id in (1, 3)", in13},
		{"one with a value that does not convert", "select id from (select id from stdin, unnest(tags) as u(tag) where host::int > 'zz'::int) where id in (1, 3)", ""},
		{"a side of it that reads the element", "select id from (select id from stdin, unnest(tags) as u(tag) where host::int > 0 and tag <> 'x') where id in (1, 3)", ""},
		{"a side of it that reads no column", "select id from (select id from stdin, unnest(tags) as u(tag) where host::int > 0 and 1 = 1) where id in (1, 3)", ""},
		{"with left join", "select id from (select id from stdin left join unnest(tags) as u(tag) on true where host::int > 0) where id in (1, 3)", in13},

		// Anything else than a select list between them ends it.
		{"below order by", "select id from (select id from stdin, unnest(tags) as u(tag) where host::int > 0 order by id) where id in (1, 3)", ""},
		{"below limit", "select id from (select id from stdin, unnest(tags) as u(tag) where host::int > 0 limit 9) where id in (1, 3)", ""},
		{"below distinct", "select id from (select distinct id from stdin, unnest(tags) as u(tag) where host::int > 0) where id in (1, 3)", ""},
		{"below group by", "select id from (select id, count(*) as c from stdin, unnest(tags) as u(tag) where host::int > 0 group by id) where id in (1, 3)", ""},
		{"a query of with", "with a as (select id from stdin, unnest(tags) as u(tag) where host::int > 0) select id from a where id in (1, 3)", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			q, _, err := bindSQL(t, c.sql, hosts)
			if err != nil {
				t.Fatal(err)
			}
			if got := dumpFirst(q); got != c.want {
				t.Errorf("%s\n got %s\nwant %s", c.sql, got, c.want)
			}
		})
	}
}

// A WHERE between the unnest and the query around lets the sides above it move
// where the planner of DuckDB 2.0.1 moves every side of it (movable): where none
// can fail as DuckDB binds it (failsAsBound), which counts more than what can
// fail once its optimizer has rewritten the condition (canFail). DuckDB was
// measured with each side here, each of which keeps the row in which the WHERE
// over the unnest fails: it answers where the side moves, and stops where it
// stays.
func TestMovable(t *testing.T) {
	const in13 = "(id#0 in (1:BIGINT, 3:BIGINT))"
	for _, c := range []struct {
		side  string
		moves bool
	}{
		// Tests and functions that cannot fail.
		{"zone not like 'q%'", true},
		{"not starts_with(zone, 'q')", true},
		{"lower(zone) in ('a', 'b', 'c')", true},
		{"zone in ('a', 'b', lower('C'))", true},
		{"list_contains(tags, 'p') or id > 0", true},
		{"id is distinct from 9", true},
		{"not (zone = 'q' or id = 9)", true},
		{"upper(zone) = 'A'", true},
		{"zone <> host", true},
		{"id = id", true},
		{"coalesce(zone, '-') <> 'x'", true},
		{"length(host) > 0", true},
		{"concat(host, zone) <> 'q'", true},
		{"replace(host, 'a', 'b') <> 'x'", true},
		{"split_part(host, 'a', 1) <> 'x'", true},
		{"trim(host) <> 'x'", true},
		{"substring(host, 1) <> 'q'", true},
		{"host[1] <> 'q'", true},
		{"len(tags) > 0", true},
		{"tags[1] <> 'zz'", true},
		{"list_sort(tags)[1] <> 'zz'", true},
		{"epoch(day) > 0", true},
		{"dayname(day) <> 'x'", true},
		{"note is not null", true},
		{"json_type(note) <> 'x'", true},
		{"gone is null", true},

		// A conversion that fails for no value of its type, and try_cast.
		{"id::double > 0", true},
		{"id::hugeint > 0", true},
		{"id::decimal(38,0) > 0", true},
		{"id::varchar <> 'x'", true},
		{"day::varchar <> 'x'", true},
		{"try_cast(host as int) is distinct from 5", true},
		{"id::int > 0", false},
		{"id::decimal(18,3) > 0", false},
		{"day::timestamp is not null", false},

		// A value that the query writes in quotes, which DuckDB still converts
		// where its planner moves the sides.
		{"id > '0'", false},
		{"id in ('1', '3')", false},
		{"day > '2025-01-01'", false},
		{"day > date '2025-01-01'", false},
		{"coalesce(id, '0') > 0", false},
		{"not (zone = 'b' or id = '9')", false},

		// What only the optimizer makes a test that cannot fail.
		{"left(host, 1) <> 'x'", false},
		{"right(host, 1) <> 'x'", false},
		{"regexp_matches(host, '0')", false},

		// Functions that can fail.
		{"strftime(day, '%Y') = '2026'", false},
		{"year(day) = 2026", false},
		{"date_trunc('month', day) is not null", false},
		{"array_to_string(tags, ',') <> 'x'", false},
		{"note->>'k' is null or id = 3", false},
		{"zone = 'a' or host::int > 0", false},

		// A side that reads no column, also where DuckDB has a function of a
		// column that is null in every row as a NULL, and a side that it runs
		// in a place of its own.
		{"1 = 1", false},
		{"upper(gone) is null", false},
		{"len(list_filter(tags, lambda x: x <> 'zz')) > 0", false},
		{"'a' = any(tags) or id > 0", false},

		// A side that reads the element moves no further than the unnest.
		{"tag <> 'zz'", false},

		// DuckDB moves this one, and quern does not: it answers where quern
		// stops.
		{"to_json(id) is not null", false},
	} {
		t.Run(c.side, func(t *testing.T) {
			sql := "select id from (select id from (select id, host, zone, day, note, gone, tags, tag from stdin, unnest(tags) as u(tag) where host::int > 0) as a where " + c.side + ") as b where id in (1, 3)"
			q, _, err := bindSQL(t, sql, hosts)
			if err != nil {
				t.Fatal(err)
			}
			if moves := strings.Contains(dumpFirst(q), in13); moves != c.moves {
				t.Errorf("moves: got %t, want %t (first %s)", moves, c.moves, dumpFirst(q))
			}
		})
	}
}
