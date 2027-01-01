package bind

import "testing"

// An OR of HAVING asks what it says of the keys alone, of the HAVING and of
// every operator below it, where DuckDB 2.0.1 makes that condition and tests it
// before it groups. Where it is not sure that DuckDB does, nothing is asked
// (implied.go has the rule, and testdata/parity/subquery.json the queries that
// show it).
func TestImplied(t *testing.T) {
	const (
		group  = "select zone, count(*) as c from stdin group by zone having "
		onKeys = "having ((zone#0 = 'x') or (zone#0 = 'al')) | group ((zone#2 = 'x') or (zone#2 = 'al'))"
	)
	for _, c := range []struct{ name, sql, want string }{
		{"a key beside an aggregate in one side, and a key in the other", group + "zone = 'x' or zone = 'al' and count(*) > 0", onKeys},
		{"a side of the and at the top", group + "count(*) < 9 and (zone = 'x' or zone = 'al' and count(*) > 0)", onKeys},
		{"every part of a side that reads keys alone, and the where below",
			"select zone, host, count(*) as c from stdin where id > 1 group by zone, host having zone = 'x' or zone = 'al' and host = 'a' and count(*) > 0",
			"having ((zone#0 = 'x') or ((zone#0 = 'al') and (host#1 = 'a'))) | group ((zone#2 = 'x') or ((zone#2 = 'al') and (host#1 = 'a'))) | where ((zone#2 = 'x') or ((zone#2 = 'al') and (host#1 = 'a')))"},
		{"an or in parentheses is a run of sides too", group + "zone = 'x' or (zone = 'q' or zone = 'al' and count(*) > 0)",
			"having (((zone#0 = 'x') or (zone#0 = 'q')) or (zone#0 = 'al')) | group (((zone#2 = 'x') or (zone#2 = 'q')) or (zone#2 = 'al'))"},
		{"into the query that is the table, as a side from above",
			"select z, count(*) as c from (select zone as z, id from stdin order by id) group by z having z = 'x' or z = 'al' and count(*) > 0",
			"having ((z#0 = 'x') or (z#0 = 'al')) | group ((z#0 = 'x') or (z#0 = 'al')) | <- | list ((zone#2 = 'x') or (zone#2 = 'al')) | sort ((zone#2 = 'x') or (zone#2 = 'al'))"},
		{"of no where with = any, where the sides without it come first",
			"select zone, count(*) as c from stdin where id > 1 and 'a' = any(tags) group by zone having zone = 'x' or zone = 'al' and count(*) > 0",
			"having ((zone#0 = 'x') or (zone#0 = 'al')) | group ((zone#2 = 'x') or (zone#2 = 'al'))"},
		{"nor of one in the query that is the table",
			"select z, count(*) as c from (select zone as z, id from stdin where id > 1 and 'a' = any(tags) order by id) group by z having z = 'x' or z = 'al' and count(*) > 0",
			"having ((z#0 = 'x') or (z#0 = 'al')) | group ((z#0 = 'x') or (z#0 = 'al')) | <- | list ((zone#2 = 'x') or (zone#2 = 'al')) | sort ((zone#2 = 'x') or (zone#2 = 'al'))"},
		{"a key that is an expression which cannot fail",
			"select lower(zone) as z, count(*) as c from stdin group by z having z = 'x' or z = 'al' and count(*) > 0",
			`having ((lower("zone")#0 = 'x') or (lower("zone")#0 = 'al')) | group ((lower(zone#2) = 'x') or (lower(zone#2) = 'al'))`},
		{"beside a key that can fail and that it does not read",
			"select id::int as n, zone, count(*) as c from stdin group by n, zone having zone = 'x' or zone = 'al' and count(*) > 0",
			"having ((zone#1 = 'x') or (zone#1 = 'al')) | group ((zone#2 = 'x') or (zone#2 = 'al'))"},
		{"an or that an alias stands for, as the whole side",
			"select zone, (zone = 'x' or zone = 'al' and count(*) > 0) as ok from stdin group by zone having ok", onKeys},
		{"an and that an alias stands for is looked into",
			"select zone, (zone = 'al' and count(*) > 0) as ok from stdin group by zone having zone = 'x' or ok", onKeys},
		{"not an or that an alias stands for inside the or: it is one side, without a key of its own",
			"select zone, (zone = 'x' or zone = 'al' and count(*) > 0) as ok from stdin group by zone having ok or zone = 'q' and count(*) > 5", ""},
		{"the not of an or is the and that DuckDB makes of it, of two parts", group + "not (zone = 'zz' or zone = 'q') and count(*) > 0 or zone = 'x'",
			"having ((not (zone#0 = 'zz') and not (zone#0 = 'q')) or (zone#0 = 'x')) | group ((not (zone#2 = 'zz') and not (zone#2 = 'q')) or (zone#2 = 'x'))"},
		{"of which one reads an aggregate", group + "zone = 'x' or not (zone <> 'al' or count(*) > 5)",
			"having ((zone#0 = 'x') or not (zone#0 != 'al')) | group ((zone#2 = 'x') or not (zone#2 != 'al'))"},
		{"the not of an and is the or that DuckDB makes of it", group + "not ((zone <> 'al' or count(*) > 100) and (zone <> 'x' or count(*) > 200))",
			"having (not (zone#0 != 'al') or not (zone#0 != 'x')) | group (not (zone#2 != 'al') or not (zone#2 != 'x'))"},
		{"also below another not", group + "not (not (zone = 'x' or zone = 'al' and count(*) > 0))",
			"having (not not (zone#0 = 'x') or not not (zone#0 = 'al')) | group (not not (zone#2 = 'x') or not not (zone#2 = 'al'))"},
		{"a constant under a conversion is a value as it is written", group + "zone = cast('x' as varchar) or zone = 'al' and count(*) > '0'::int",
			"having ((zone#0 = 'x'::VARCHAR) or (zone#0 = 'al')) | group ((zone#2 = 'x'::VARCHAR) or (zone#2 = 'al'))"},
		{"is not distinct from a text", group + "zone is not distinct from 'x' or zone = 'al' and count(*) > 0",
			"having ((zone#0 is not distinct from 'x') or (zone#0 = 'al')) | group ((zone#2 is not distinct from 'x') or (zone#2 = 'al'))"},

		{"nothing of an or of keys alone, which is tested with the where", group + "zone = 'x' or zone = 'al'", ""},
		{"nothing without a key in a side", group + "count(*) > 5 or zone = 'al' and count(*) > 0", ""},
		{"nothing where the side with the aggregate is no and", group + "not (zone = 'zz' and count(*) > 0) or zone = 'x'", ""},
		{"nor where it is none under a not", group + "not (zone = 'zz' and count(*) > 0 and zone = 'x')", ""},
		{"nothing of a not with a side that can fail, which DuckDB leaves as it is",
			group + "not ((zone <> 'al' or count(*) > 100) and (zone <> 'x' or max(host)::int > 200))", ""},
		{"nothing in a query that aggregates all its rows", "select count(*) as c from stdin having count(*) > 5 or count(*) < 2 and max(zone) = 'al'", ""},
		{"nothing beside a side that reads no column", group + "zone = 'x' or zone = 'al' and count(*) > 0 or 1 = 2", ""},
		{"nor beside such a part of an and", group + "zone = 'x' or zone = 'al' and count(*) > 0 and true", ""},
		{"nor beside a null", group + "zone = 'x' or zone = 'al' and count(*) > 0 or null", ""},
		{"nor with a key that is null in every row", "select zone, gone, count(*) as c from stdin group by zone, gone having zone = 'x' or gone = 'a' and count(*) > 0", ""},
		{"nor with a value that DuckDB computes", group + "zone = lower('X') or zone = 'al' and count(*) > 0", ""},
		{"also beside the aggregate", group + "zone = 'x' or zone = 'al' and count(*) > try_cast('a' as int)", ""},
		{"nor with is not distinct from between a date and a time that is written",
			"select day, count(*) as c from stdin group by day having day is not distinct from '2026-12-16 10:00:00'::timestamp and count(*) > 0 or day = '2026-12-17'::date", ""},
		{"also of an aggregate", group + "zone = 'x' and max(day) is distinct from '2026-12-16 10:00:00'::timestamp or zone = 'al'", ""},
		{"nothing with a part on the keys that can fail", group + "zone::int = 1 or zone = 'al' and count(*) > 0", ""},
		{"nor on a key that can fail where it is written out",
			"select left(zone, 1) as z, count(*) as c from stdin group by z having z = 'x' or z = 'a' and count(*) > 0", ""},
		{"as a conversion", "select id::int as n, zone, count(*) as c from stdin group by n, zone having zone = 'x' or n = 1 and count(*) > 0", ""},
		{"nothing beside = any", group + "zone = 'x' or zone = 'al' and count(*) > 0 and 'a' = any(list(host))", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			q, _, err := bindSQL(t, c.sql, hosts)
			if err != nil {
				t.Fatal(err)
			}
			if got := dumpWanted(q); got != c.want {
				t.Errorf("%s\n got %s\nwant %s", c.sql, got, c.want)
			}
		})
	}
}
