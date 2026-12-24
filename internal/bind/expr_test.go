package bind

import (
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// typed is an input with a column of each type that an expression can meet. mix
// is a column that mixes types, and mixes is a list of such values. big is a
// column of whole numbers of which one is past a BIGINT.
var typed = stdin(
	field("id", value.VarcharType),
	field("lane", value.VarcharType),
	field("n", value.BigIntType),
	field("f", value.DoubleType),
	field("done", value.BooleanType),
	field("due", value.DateType),
	field("updated", value.TimestampTZType),
	field("u", value.UUIDType),
	field("tags", value.ListOf(value.VarcharType)),
	field("ns", value.ListOf(value.BigIntType)),
	field("none", value.ListOf(value.NullType)),
	field("o", value.StructOf(field("k", value.BigIntType), field("p", value.JSONType))),
	field("closed", value.NullType),
	field("mix", value.JSONType),
	field("mixes", value.ListOf(value.JSONType)),
	field("big", value.HugeIntType),
	field("bigs", value.ListOf(value.HugeIntType)),
	field("dues", value.ListOf(value.DateType)),
	field("deep", value.ListOf(value.ListOf(value.BigIntType))),
	field("due_o", value.StructOf(field("k", value.DateType))),
)

// zoned is typed in a time zone, in which a time without an offset is read.
func zoned() Source {
	src := typed
	src.Zone = time.FixedZone("JST", 9*60*60)
	return src
}

// The plan of each kind of expression: the types that the two sides of a
// comparison are brought to, the casts that the query did not write, and where
// the executor converts the two sides instead (mixed): a column that mixes
// types beside a number, a HUGEINT beside a DECIMAL, and an IN whose left side
// is null in every row.
func TestBind_Expressions(t *testing.T) {
	cases := []struct{ sql, want string }{
		{"select 1, -2, 1.5, 'a', true, null from stdin",
			"1=1:INTEGER, -2=-2:INTEGER, 1.5=1.5:DECIMAL(2,1), 'a'='a', true=true:BOOLEAN, NULL=null:\"NULL\""},
		{"select id from stdin where n = 1",
			"id=id#0:VARCHAR | where (n#2 = 1:BIGINT)"},
		{"select id from stdin where n = 1.5 and f > 1 or not done",
			"id=id#0:VARCHAR | where (((n#2~>DECIMAL(20,1) = 1.5:DECIMAL(20,1)) and (f#3 > 1.0:DOUBLE)) or not done#4)"},
		{"select id from stdin where n",
			"id=id#0:VARCHAR | where n#2~>BOOLEAN"},
		{"select id from stdin where 'true' and closed",
			"id=id#0:VARCHAR | where (true:BOOLEAN and closed#12~>BOOLEAN)"},
		{"select id from stdin where lane",
			"id=id#0:VARCHAR | where lane#1~>BOOLEAN"},
		{"select id from stdin where n = '5' and '5' != n",
			"id=id#0:VARCHAR | where ((n#2 = 5:BIGINT) and (5:BIGINT != n#2))"},
		{"select id from stdin where n = id",
			"id=id#0:VARCHAR | where (n#2 = id#0~>BIGINT)"},
		{"select id from stdin where n = null",
			"id=id#0:VARCHAR | where (n#2 = null:BIGINT)"},
		{"select id from stdin where lane = 'ready' or 'a' = 'b'",
			"id=id#0:VARCHAR | where ((lane#1 = 'ready') or ('a' = 'b'))"},
		{"select id from stdin where due > '2026-12-16' and due is distinct from updated",
			"id=id#0:VARCHAR | where ((due#5 > 2026-12-16:DATE) and (due#5~>TIMESTAMP WITH TIME ZONE is distinct from updated#6))"},
		{"select id from stdin where updated >= '2026-12-14' and updated < '2026-12-14T00:00:00Z'",
			"id=id#0:VARCHAR | where ((updated#6 >= '2026-12-14'~>TIMESTAMP WITH TIME ZONE) and (updated#6 < 2026-12-14 00:00:00+00:TIMESTAMP WITH TIME ZONE))"},
		{"select id from stdin where u = '550e8400-e29b-41d4-a716-446655440000'",
			"id=id#0:VARCHAR | where (u#7 = 550e8400-e29b-41d4-a716-446655440000:UUID)"},
		{"select id from stdin where done = true and n = true and lane = true",
			"id=id#0:VARCHAR | where (((done#4 = true:BOOLEAN) and (n#2 = 1:BIGINT)) and (lane#1~>BOOLEAN = true:BOOLEAN))"},
		{"select id from stdin where closed = 1 and closed = 'x' and closed < due",
			"id=id#0:VARCHAR | where (((closed#12~>INTEGER = 1:INTEGER) and (closed#12~>VARCHAR = 'x')) and (closed#12~>DATE < due#5))"},
		{"select id from stdin where lane is null and n is not null and 'a' is null",
			"id=id#0:VARCHAR | where (((lane#1 is null) and (n#2 is not null)) and ('a' is null))"},
		{"select id from stdin where done is true and n is not false and 'yes' is true and lane is false",
			"id=id#0:VARCHAR | where ((((done#4 is true) and (n#2~>BOOLEAN is not false)) and (true:BOOLEAN is true)) and (lane#1~>BOOLEAN is false))"},
		{"select id from stdin where n in (1, 2.5, '3') and lane not in ('a', 'b') and due in ('2026-12-16', updated)",
			"id=id#0:VARCHAR | where (((n#2~>DECIMAL(20,1) in (1.0:DECIMAL(20,1), 2.5:DECIMAL(20,1), 3.0:DECIMAL(20,1))) and (lane#1 not in ('a', 'b'))) and (due#5~>TIMESTAMP WITH TIME ZONE in ('2026-12-16'~>TIMESTAMP WITH TIME ZONE, updated#6)))"},
		{"select id from stdin where 'x' = any(tags) and 1 = any(ns) and '1' = any(ns) and 1.5 = any(ns) and n = any(ns)",
			"id=id#0:VARCHAR | where ((((('x' = any(tags#8)) and (1:BIGINT = any(ns#9))) and (1:BIGINT = any(ns#9))) and (1.5:DECIMAL(20,1) = any(ns#9~>DECIMAL(20,1)[]))) and (n#2 = any(ns#9)))"},
		{"select id from stdin where 'x' = any(closed) and 'x' = any(none) and n = any(none) and closed = any(tags)",
			"id=id#0:VARCHAR | where (((('x' = any(closed#12)) and ('x' = any(none#10~>VARCHAR[]))) and (n#2 = any(none#10~>BIGINT[]))) and (closed#12~>VARCHAR = any(tags#8)))"},
		{"select id from stdin where lane like 'r%' and lane not ilike id escape '$' and closed like 'a' and 'abc' like lane",
			"id=id#0:VARCHAR | where ((((lane#1 like 'r%') and (lane#1 not ilike id#0 escape '$')) and (closed#12~>VARCHAR like 'a')) and ('abc' like lane#1))"},
		{"select id, due::varchar, cast(lane as date), try_cast(lane as timestamp), '2026-01-01'::timestamptz, n::varchar from stdin",
			"id=id#0:VARCHAR, CAST(due AS VARCHAR)=due#5::VARCHAR:VARCHAR, CAST(lane AS date)=lane#1::DATE:DATE, TRY_CAST(lane AS TIMESTAMP)=try(lane#1::TIMESTAMP):TIMESTAMP, CAST('2026-01-01' AS timestamptz)='2026-01-01'::TIMESTAMP WITH TIME ZONE:TIMESTAMP WITH TIME ZONE, CAST(n AS VARCHAR)=n#2::VARCHAR:VARCHAR"},
		{"select coalesce(lane, '-'), coalesce(n, 1.5), coalesce(n, 'x'), coalesce(due, '-'), coalesce(due, '2026-01-01'), coalesce(u, 'none'), coalesce(closed, 1) from stdin",
			"COALESCE(lane, '-')=coalesce(lane#1, '-'):VARCHAR, COALESCE(n, 1.5)=coalesce(n#2~>DECIMAL(20,1), 1.5:DECIMAL(20,1)):DECIMAL(20,1), COALESCE(n, 'x')=coalesce(n#2, 'x'~>BIGINT):BIGINT, COALESCE(due, '-')=coalesce(due#5~>VARCHAR as written, '-'):VARCHAR, COALESCE(due, '2026-01-01')=coalesce(due#5, 2026-01-01:DATE):DATE, COALESCE(u, 'none')=coalesce(u#7~>VARCHAR as written, 'none'):VARCHAR, COALESCE(closed, 1)=coalesce(closed#12~>INTEGER, 1:INTEGER):INTEGER"},
		{"select len(tags), len(lane), len('abc'), len(closed), list_contains(tags, 'a'), list_contains(none, 'a'), list_contains(closed, 'a'), lower(closed), strptime(closed, '%Y') from stdin",
			"len(tags)=len(tags#8):BIGINT, len(lane)=len(lane#1):BIGINT, len('abc')=len('abc'):BIGINT, len(closed)=len(closed#12):BIGINT, list_contains(tags, 'a')=list_contains(tags#8, 'a'):BOOLEAN, list_contains(\"none\", 'a')=list_contains(none#10~>VARCHAR[], 'a'):BOOLEAN, list_contains(closed, 'a')=list_contains(closed#12, 'a'):BOOLEAN, lower(closed)=lower(closed#12~>VARCHAR):VARCHAR, strptime(closed, '%Y')=strptime(closed#12~>VARCHAR, '%Y'):TIMESTAMP"},
		{"select id, n = 1 as one from stdin where one order by lower(lane), n = 1 desc limit 3",
			"limit 3 offset 0 | id=id#0:VARCHAR, one=(n#2 = 1:BIGINT):BOOLEAN | sort lower(lane#1), (n#2 = 1:BIGINT) desc | where (n#2 = 1:BIGINT)"},
		{"select id from stdin where n > 1 limit 2",
			"id=id#0:VARCHAR | limit 2 offset 0 | where (n#2 > 1:BIGINT)"},
		{"select id from stdin where mix is true or f limit 1.5",
			"id=id#0:VARCHAR | limit 2 offset 0 | where ((mix#13~>BOOLEAN is true) or f#3~>BOOLEAN)"},
		{"select mix::double, try_cast(lane as decimal(5, 2)), n::boolean, f::int, id::uuid, lane::time, n::hugeint, f::bigint, lane::numeric from stdin",
			"CAST(mix AS double)=mix#13::DOUBLE:DOUBLE, TRY_CAST(lane AS DECIMAL(5, 2))=try(lane#1::DECIMAL(5,2)):DECIMAL(5,2), CAST(n AS BOOLEAN)=n#2::BOOLEAN:BOOLEAN, CAST(f AS INTEGER)=f#3::INTEGER:INTEGER, CAST(id AS uuid)=id#0::UUID:UUID, CAST(lane AS TIME)=lane#1::TIME:TIME, CAST(n AS hugeint)=n#2::HUGEINT:HUGEINT, CAST(f AS BIGINT)=f#3::BIGINT:BIGINT, CAST(lane AS DECIMAL)=lane#1::DECIMAL(18,3):DECIMAL(18,3)"},
		{"select id as lane from stdin where lane = 'x'",
			"lane=id#0:VARCHAR | where (lane#1 = 'x')"},
		{"select id from stdin where mix = '10' and mix like '1%' and mix > '5'",
			"id=id#0:VARCHAR | where (((mix#13~>VARCHAR = '10') and (mix#13~>VARCHAR like '1%')) and (mix#13~>VARCHAR > '5'))"},
		{"select id from stdin where mix = 10 and mix > 2.5 and mix = true and 3 <= mix",
			"id=id#0:VARCHAR | where ((((mix#13 = 10:INTEGER mixed) and (mix#13 > 2.5:DECIMAL(2,1) mixed)) and (mix#13 = true:BOOLEAN mixed)) and (3:INTEGER <= mix#13 mixed))"},
		{"select id from stdin where mix in ('10', 9) and n in (mix, '3') and mix = mix and mix = closed",
			"id=id#0:VARCHAR | where ((((mix#13 in ('10', 9:INTEGER) mixed) and (n#2 in (mix#13, 3:BIGINT) mixed)) and (mix#13 = mix#13)) and (mix#13 = closed#12~>JSON))"},
		{"select id from stdin where mix = due and mix = u and mix is distinct from 1",
			"id=id#0:VARCHAR | where (((mix#13~>DATE = due#5) and (mix#13~>VARCHAR = u#7~>VARCHAR)) and (mix#13 is distinct from 1:INTEGER mixed))"},
		{"select id from stdin where 'a' = any(mixes) and 1 = any(mixes) and mix = any(tags) and mix = any(ns) and o.p = 'http' and o.p > 1",
			"id=id#0:VARCHAR | where (((((('a' = any(mixes#14~>VARCHAR[])) and (1:INTEGER = any(mixes#14) mixed)) and (mix#13~>VARCHAR = any(tags#8))) and (mix#13 = any(ns#9) mixed)) and (o#11.p#1~>VARCHAR = 'http')) and (o#11.p#1 > 1:INTEGER mixed))"},
		{"select id from stdin where closed in (1, 'a') and closed not in (n, due) and null in ('a', 1)",
			"id=id#0:VARCHAR | where (((closed#12 in (1:INTEGER, 'a') mixed) and (closed#12 not in (n#2, due#5) mixed)) and (null:\"NULL\" in ('a', 1:INTEGER) mixed))"},
		{"select id from stdin where big > 0.5 and 1.0 = big and big is distinct from 2.5 and big = 1 and big > f and big = '3'",
			"id=id#0:VARCHAR | where ((((((big#15 > 0.5:DECIMAL(2,1) mixed) and (1.0:DECIMAL(2,1) = big#15 mixed)) and (big#15 is distinct from 2.5:DECIMAL(2,1) mixed)) and (big#15 = 1:HUGEINT)) and (big#15~>DOUBLE > f#3)) and (big#15 = 3:HUGEINT))"},
		{"select id from stdin where big in (1, 0.5) and 2.5 in (n, big) and big in (1, '2') and 0.5 = any(bigs) and big = any(ns)",
			"id=id#0:VARCHAR | where (((((big#15 in (1:INTEGER, 0.5:DECIMAL(2,1)) mixed) and (2.5:DECIMAL(2,1) in (n#2, big#15) mixed)) and (big#15 in (1:HUGEINT, 2:HUGEINT))) and (0.5:DECIMAL(2,1) = any(bigs#16) mixed)) and (big#15 = any(ns#9~>HUGEINT[])))"},
		// A text in the list is read as the DECIMAL of the list, not as a HUGEINT.
		{"select id from stdin where big in (0.5, '1.6', 0.125) and lane not in (big, 0.5) and big in (0.5, f, '2')",
			"id=id#0:VARCHAR | where (((big#15 in (0.5:DECIMAL(2,1), 1.600:DECIMAL(38,3), 0.125:DECIMAL(4,3)) mixed) and (lane#1~>DECIMAL(38,1) not in (big#15, 0.5:DECIMAL(2,1)) mixed)) and (big#15~>DOUBLE in (0.5:DOUBLE, f#3, 2.0:DOUBLE)))"},
		// A quoted string behind an alias takes its type where the alias is used.
		{"select '1' as a, a as b from stdin where b < n and a = lane order by a",
			"a='1', b='1' | sort '1' | where ((1:BIGINT < n#2) and ('1' = lane#1))"},
		{"select coalesce(mix, '-'), coalesce(mix, 0), lower(mix), list_contains(mixes, 'a'), list_contains(mixes, 1), mix::varchar from stdin order by mix",
			"COALESCE(mix, '-')=coalesce(mix#13~>VARCHAR, '-'):VARCHAR, COALESCE(mix, 0)=coalesce(mix#13, 0:JSON):JSON, lower(mix)=lower(mix#13~>VARCHAR):VARCHAR, list_contains(mixes, 'a')=list_contains(mixes#14~>VARCHAR[], 'a'):BOOLEAN, list_contains(mixes, 1)=list_contains(mixes#14, 1:INTEGER):BOOLEAN, CAST(mix AS VARCHAR)=mix#13::VARCHAR:VARCHAR | sort mix#13"},
	}
	for _, c := range cases {
		t.Run(c.sql, func(t *testing.T) {
			q, _, err := bindSQL(t, c.sql, zoned())
			if err != nil {
				t.Fatalf("Bind: %v", err)
			}
			if got := dump(q); got != c.want {
				t.Errorf("Bind(%q)\n got %s\nwant %s", c.sql, got, c.want)
			}
		})
	}
}

// What an expression cannot be bound to: the comparisons that stop before a row
// is read (D-020 in docs/duckdb-differences.md), with the query that the hint
// gives, and the names that are no function.
func TestBind_ExpressionErrors(t *testing.T) {
	cases := []struct {
		sql        string
		kind       diag.Kind
		message    string
		hint       string
		candidates []string
	}{
		{"select id from stdin where «n = 'high'»", "type-mismatch",
			"n is a BIGINT, and 'high' is not a number",
			"select id from stdin where n::varchar = 'high'", nil},
		{"select id from stdin where «'high' != n» and lane = 'x'", "type-mismatch",
			"n is a BIGINT, and 'high' is not a number",
			"select id from stdin where 'high' != n::varchar and lane = 'x'", nil},
		{"select id from stdin where «due = '-'»", "type-mismatch",
			"due is a DATE because every value of it looks like one, and '-' is not a date",
			"select id from stdin where due::varchar = '-'", nil},
		{"select id from stdin where «len(tags) = 'x'»", "type-mismatch",
			"len(tags) is a BIGINT, and 'x' is not a number",
			"select id from stdin where len(tags)::varchar = 'x'", nil},
		{"select id from stdin where not «done = 'maybe'»", "type-mismatch",
			"done is a BOOLEAN, and 'maybe' is not true or false",
			"select id from stdin where not done::varchar = 'maybe'", nil},
		{"select id from stdin where «updated > 'x'»", "type-mismatch",
			"updated is a TIMESTAMP WITH TIME ZONE because every value of it looks like one, and 'x' is not a date with a time",
			"select id from stdin where updated::varchar > 'x'", nil},
		{"select id from stdin where «tags = 3»", "type-mismatch",
			"tags is a list, and 3 is not: list_contains(tags, value) looks for a value in the list, and len(tags) counts its elements",
			"select id from stdin where len(tags) = 3", nil},
		{"select id from stdin where «3 < tags»", "type-mismatch",
			"3 is an INTEGER, and tags is a list: < does not order two values of these types",
			"", nil},
		{"select id from stdin where «tags = 'x'»", "type-mismatch",
			"tags is a list, and 'x' is not: list_contains(tags, value) looks for a value in the list, and len(tags) counts its elements",
			"select id from stdin where list_contains(tags, 'x')", nil},
		{"select id from stdin where tags != «lane»", "unsupported-syntax",
			"converting a VARCHAR to VARCHAR[] is not supported yet",
			"", nil},
		{"select id from stdin where «ns = 3»", "type-mismatch",
			"ns is a list, and 3 is not: list_contains(ns, value) looks for a value in the list, and len(ns) counts its elements",
			"select id from stdin where list_contains(ns, 3)", nil},
		{"select id from stdin where «o = 3»", "type-mismatch",
			"o is an object, and 3 is not: compare a field of the object, such as o.k",
			"", nil},
		{"select id from stdin where «ns = dues»", "type-mismatch",
			"ns is a list of BIGINT, and dues is a list of DATE: the two cannot be compared",
			"", nil},
		{"select id from stdin where «ns != deep»", "type-mismatch",
			"ns is a list of BIGINT, and deep is a list of BIGINT[]: the two cannot be compared",
			"select id from stdin where not list_contains(deep, ns)", nil},
		{"select id from stdin where «ns < dues»", "type-mismatch",
			"ns is a list of BIGINT, and dues is a list of DATE: < does not order two values of these types",
			"", nil},
		{"select id from stdin where «o = due_o»", "type-mismatch",
			"o is an object, and due_o is an object: a field that both have cannot be compared",
			"", nil},
		{"select id from stdin where «n = '99999999999999999999'»", "type-mismatch",
			"n is a BIGINT, and '99999999999999999999' does not fit in a BIGINT",
			"select id from stdin where n::varchar = '99999999999999999999'", nil},
		{"select id from stdin where «'99999999999999999999' = any(ns)»", "type-mismatch",
			"ns is a list of BIGINT, and '99999999999999999999' does not fit in a BIGINT",
			"", nil},
		{"select id from stdin where «due = n»", "type-mismatch",
			"due is a DATE, and n is a BIGINT: the two cannot be compared",
			"", nil},
		{"select id from stdin where «u = 5»", "type-mismatch",
			"u is a UUID, and 5 is an INTEGER: the two cannot be compared",
			"", nil},
		{"select id from stdin where «lane < 10»", "type-mismatch",
			"lane is a text, and 10 is an INTEGER: < does not order two values of these types",
			"", nil},
		{"select id from stdin where «n in ('high')»", "type-mismatch",
			"n is a BIGINT, and 'high' is not a number",
			"select id from stdin where n::varchar in ('high')", nil},
		{"select id from stdin where «n in (1, due)»", "type-mismatch",
			"n is a BIGINT, and due is a DATE: the two cannot be compared",
			"", nil},
		{"select id from stdin where «lane in ('ready', 1)»", "type-mismatch",
			"1 is an INTEGER, and 'ready' is not a number",
			"", nil},
		{"select id from stdin where «tags in ('a', 'b')»", "type-mismatch",
			"tags is a list, and 'a' is not: list_contains(tags, value) looks for a value in the list, and len(tags) counts its elements",
			"", nil},
		{"select id from stdin where «1 = any(tags)»", "type-mismatch",
			"1 is an INTEGER, and tags is a list of VARCHAR: = ANY does not compare values of these types",
			"", nil},
		{"select id from stdin where «'x' = any(ns)»", "type-mismatch",
			"ns is a list of BIGINT, and 'x' is not a number",
			"", nil},
		{"select id from stdin where «'x' = any(deep)»", "type-mismatch",
			"deep is a list of BIGINT[], and 'x' is not a list",
			"", nil},
		{"select id from stdin where «'{x}' = any(deep)»", "type-mismatch",
			"deep is a list of BIGINT[], and '{x}' is not a list",
			"", nil},
		{"select id from stdin where «lane = any(ns)»", "type-mismatch",
			"lane is a text, and ns is a list of BIGINT: = ANY does not compare values of these types",
			"", nil},
		{"select id from stdin where 'x' = any(«lane»)", "type-mismatch",
			"= ANY looks for a value in a list, and lane is a text: contains(lane, part) looks for a part of it",
			"", nil},
		{"select id from stdin where 'x' = any(«mix»)", "type-mismatch",
			"= ANY looks for a value in a list, and mix is a value of a column that mixes types",
			"", nil},
		{"select id from stdin where 1 = any(«o»)", "unsupported-syntax",
			"= ANY of an object is not supported yet",
			"", nil},
		{"select split_part(lane, '-', «0») as p from stdin", "zero-index",
			"split_part counts from 1, so there is no part 0: 1 is the first part, and -1 the last",
			"select split_part(lane, '-', 1) as p from stdin", nil},
		{"select id from stdin where regexp_extract(lane, '(a)', «2») = ''", "sql-syntax",
			"the pattern has 1 group, and regexp_extract asks for group 2",
			"select id from stdin where regexp_extract(lane, '(a)', 1) = ''", nil},
		{"select id from stdin where regexp_matches(lane, 'it''s, ^b' , «'m'»)", "sql-syntax",
			"the option 'm' of regexp_matches does not make ^ and $ match at every line, but only keeps . from matching a newline, as it does without the option: start the pattern with (?m) for every line",
			"select id from stdin where regexp_matches(lane, '(?m)it''s, ^b' )", nil},
		{"select id from stdin where regexp_matches(lane, ('^b'), /* a, b */ («'m'»))", "sql-syntax",
			"the option 'm' of regexp_matches does not make ^ and $ match at every line, but only keeps . from matching a newline, as it does without the option: start the pattern with (?m) for every line",
			"select id from stdin where regexp_matches(lane, ('(?m)^b'))", nil},
		{"select id from stdin where regexp_matches(lane, '(?m)^b', «'im'»)", "sql-syntax",
			"the option 'm' of regexp_matches does not make ^ and $ match at every line, but only keeps . from matching a newline, as it does without the option: start the pattern with (?m) for every line",
			"select id from stdin where regexp_matches(lane, '(?m)^b', 'i')", nil},
		{"select id from stdin where regexp_matches(lane, id, «'m'»)", "sql-syntax",
			"the option 'm' of regexp_matches does not make ^ and $ match at every line, but only keeps . from matching a newline, as it does without the option: start the pattern with (?m) for every line",
			"", nil},
		{"select json_extract_string(o, «'p.x'») from stdin", "sql-syntax",
			`the path 'p.x' does not start with $: write '$.p.x', or '$."p.x"' for the key with this whole name`,
			"select json_extract_string(o, '$.p.x') from stdin", nil},
		{"select try_strptime(lane, «'%Y-%M-%d'») from stdin", "sql-syntax",
			"%M in the format '%Y-%M-%d' is the minute, and the format has no month: %m is the month",
			"select try_strptime(lane, '%Y-%m-%d') from stdin", nil},
		{"select id from stdin where «lane in 'ready'»", "sql-syntax",
			"lane in 'ready' looks for lane inside the text 'ready', where a part of it and an empty text are found too: a list of values is in parentheses, and contains('ready', lane) is the search",
			"select id from stdin where lane in ('ready')", nil},
		{"select id from stdin where «(mix) not in 'it''s'» or true", "sql-syntax",
			"mix not in 'it''s' looks for mix inside the text 'it''s', where a part of it and an empty text are found too: a list of values is in parentheses, and not contains('it''s', mix) is the search",
			"select id from stdin where (mix) not in ('it''s') or true", nil},
		{"select id from stdin where «closed in 'x'»", "sql-syntax",
			"closed in 'x' looks for closed inside the text 'x', where a part of it and an empty text are found too: a list of values is in parentheses, and contains('x', closed) is the search",
			"select id from stdin where closed in ('x')", nil},
		{"select id from stdin where «n in '5'»", "type-mismatch",
			"n in '5' looks for a text inside the text '5', and n is a BIGINT: a list of values is in parentheses",
			"select id from stdin where n in ('5')", nil},
		{"select id from stdin where «due not in '2026'»", "type-mismatch",
			"due in '2026' looks for a text inside the text '2026', and due is a DATE: a list of values is in parentheses",
			"select id from stdin where due not in ('2026')", nil},
		{"select id from stdin where «n» like '1%'", "type-mismatch",
			"LIKE compares texts, and n is a BIGINT",
			"select id from stdin where n::varchar like '1%'", nil},
		{"select id from stdin where lane like «1»", "type-mismatch",
			"LIKE compares texts, and the pattern 1 is an INTEGER",
			"", nil},
		{"select id from stdin where lane ilike 'a' escape «n»", "type-mismatch",
			"ILIKE compares texts, and the escape character n is a BIGINT",
			"", nil},
		{"select id from stdin where «mix < u»", "unsupported-syntax",
			"the order of a UUID and a value of a column that mixes types is not supported yet",
			"", nil},
		{"select id from stdin where mix = «tags»", "unsupported-syntax",
			"converting a VARCHAR[] to JSON is not supported yet",
			"", nil},
		{"select id, «-n» from stdin", "unsupported-syntax",
			"arithmetic (-) is not supported yet",
			"", nil},
		{"select id, «tags::varchar» from stdin", "unsupported-syntax",
			"converting a VARCHAR[] to VARCHAR is not supported yet",
			"", nil},
		{"select id, «lenn»(tags) from stdin", "function-not-found",
			"function \"lenn\" not found",
			"", []string{"len", "length", "left", "coalesce", "contains"}},
		{"select id, «date_trunc»('day', updated) from stdin", "unsupported-syntax",
			"the function date_trunc is not supported yet",
			"", nil},
		{"select id, «IfNull»(lane, '-') from stdin", "unsupported-syntax",
			"the function ifnull is not supported yet",
			"", nil},
		{"select id, «char_length»(lane) from stdin", "unsupported-syntax",
			"the function char_length is not supported yet: write length(text)",
			"", []string{"length"}},
		{"select id, «startswith»(lane, 'a') from stdin", "function-not-found",
			"there is no function startswith: write starts_with(text, prefix)",
			"", []string{"starts_with"}},
		{"select id, «count»(id) from stdin", "unsupported-syntax",
			"the function count is not supported yet",
			"", nil},
		{"select id, «len(n)» from stdin", "type-mismatch",
			"len does not take (BIGINT): it counts the elements of one list or the characters of one text",
			"", nil},
		{"select id, «len(mix)» from stdin", "type-mismatch",
			"len does not take a column that mixes types: it counts the elements of one list or the characters of one text",
			"", nil},
		{"select id, «coalesce(lane, 1)» from stdin", "type-mismatch",
			"coalesce cannot mix VARCHAR and INTEGER: convert one of them, for example with ::varchar",
			"", nil},
		{"select id, «list_contains(tags, 1)» from stdin", "type-mismatch",
			"list_contains cannot look for the type INTEGER in a list of VARCHAR",
			"", nil},
		{"select id, «lower(n)» from stdin", "type-mismatch",
			"lower does not take (BIGINT): write lower(text); write ::varchar after a value that is not a text",
			"", nil},
	}
	for _, c := range cases {
		t.Run(c.sql, func(t *testing.T) {
			q, _, err := bindSQL(t, unmarked(c.sql), zoned())
			if err == nil {
				t.Fatalf("Bind = %s, want an error", dump(q))
			}
			checkError(t, err, c.sql, c.kind, c.message, c.hint, c.candidates)
		})
	}
}

// A run of ANDs is a tree as deep as it is long, and Bind does not recurse into
// it.
func TestBind_LongChainOfConditions(t *testing.T) {
	sql := "select id from stdin where n = 1" + strings.Repeat(" and n = 1", 100_000)
	q, _, err := bindSQL(t, sql, typed)
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	links := 0
	for cond := q.Root.(*plan.Project).Input.(*plan.Filter).Cond; ; links++ {
		logic, ok := cond.(*plan.Logic)
		if !ok {
			break
		}
		cond = logic.Left
	}
	if links != 100_000 {
		t.Errorf("the condition has %d ANDs, want 100000", links)
	}
}
