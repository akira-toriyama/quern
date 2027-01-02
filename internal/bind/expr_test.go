package bind

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/fn"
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
	field("closed", nullType),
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
		// D-044 does not stop at these.
		{"select id from stdin where n in (3, null) and n is distinct from null and n < null and n = null::int",
			"id=id#0:VARCHAR | where ((((n#2 in (3:BIGINT, null:BIGINT)) and (n#2 is distinct from null:BIGINT)) and (n#2 < null:BIGINT)) and (n#2 = null:\"NULL\"::INTEGER~>BIGINT))"},
		// Nor D-046 at these: a is no column, and in the others the text is compared
		// with a column.
		{"select id from stdin where lane = 'ready' or 'a' = 'b' or 'lane' = lane or 'lane' in (lane, id) or 'lane' = any(tags)",
			"id=id#0:VARCHAR | where (((((lane#1 = 'ready') or ('a' = 'b')) or ('lane' = lane#1)) or ('lane' in (lane#1, id#0))) or ('lane' = any(tags#8)))"},
		// Nor D-020 at quoted values that stay what they are.
		{"select id from stdin where n = '2.0' and n in (' 2 ', '20e-1') and f > '2.5' and due = '2026/12/16' and due >= '2026-1-6' and due < '2026-12-16 00:00:00' and updated > '2026-12-16T00:00:00+09:00'",
			"id=id#0:VARCHAR | where (((((((n#2 = 2:BIGINT) and (n#2 in (2:BIGINT, 2:BIGINT))) and (f#3 > 2.5:DOUBLE)) and (due#5 = 2026-12-16:DATE)) and (due#5 >= 2026-01-06:DATE)) and (due#5 < 2026-12-16:DATE)) and (updated#6 > 2026-12-15 15:00:00+00:TIMESTAMP WITH TIME ZONE))"},
		// Nor D-045 at a pattern with ESCAPE, or with a backslash elsewhere.
		{`select id from stdin where lane like 'a\_b' escape '\' and lane like 'a\_b' escape '' and lane like 'a\b_' and lane ilike '%\' and lane like id`,
			`id=id#0:VARCHAR | where (((((lane#1 like 'a\_b' escape '\') and (lane#1 like 'a\_b' escape '')) and (lane#1 like 'a\b_')) and (lane#1 ilike '%\')) and (lane#1 like id#0))`},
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
		// D-044 stops at n in null and n not in null, with the word NULL, as at
		// n in (null) and n not in (null), but at none of these: the NULL comes from
		// the input, or from a cast, at which n = null::int does not stop either.
		{"select n in closed, n not in closed, n in (closed, closed), n in (null::int) from stdin",
			"contains(closed, n)=list_contains(closed#12, n#2):BOOLEAN, (NOT contains(closed, n))=not list_contains(closed#12, n#2):BOOLEAN, (n IN (closed, closed))=(n#2 in (closed#12~>BIGINT, closed#12~>BIGINT)):BOOLEAN, (n IN (CAST(NULL AS INTEGER)))=(n#2 in (null:\"NULL\"::INTEGER~>BIGINT)):BOOLEAN"},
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
		// A cast of a NULL is NULL before any row, and the function does not read the
		// unit or the format (fn.Operand.Null).
		{"select strftime(null::date, '%Q'), date_part('foo', cast(null as timestamp)), date_trunc('foo', try_cast(null as date)), strftime(due, null::varchar) from stdin",
			"strftime(CAST(NULL AS date), '%Q')=strftime(null:\"NULL\"::DATE, '%Q'):VARCHAR, date_part('foo', CAST(NULL AS TIMESTAMP))=date_part('foo', null:\"NULL\"::TIMESTAMP):DOUBLE, date_trunc('foo', TRY_CAST(NULL AS date))=date_trunc('foo', try(null:\"NULL\"::DATE)):TIMESTAMP, strftime(due, CAST(NULL AS VARCHAR))=strftime(due#5, null:\"NULL\"::VARCHAR):VARCHAR"},
		// So is a call that DuckDB computes to NULL before any row (fn.Impl.Null).
		{"select date_part('foo', coalesce(null, null)::date), regexp_extract(lower(null::varchar), '(a)', 2), split_part(lane, upper(null), 0) from stdin",
			"date_part('foo', CAST(COALESCE(NULL, NULL) AS date))=date_part('foo', coalesce(null:\"NULL\", null:\"NULL\")::DATE):DOUBLE, regexp_extract(lower(CAST(NULL AS VARCHAR)), '(a)', 2)=regexp_extract(lower(null:\"NULL\"::VARCHAR), '(a)', 2:INTEGER):VARCHAR, split_part(lane, upper(NULL), 0)=split_part(lane#1, upper(null:\"NULL\"), 0:INTEGER):VARCHAR"},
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
			"due is a DATE because every value of it looks like one, and '-' is not a date: write it in the form of '2026-12-31', or compare texts with due::varchar",
			"", nil},
		{"select id from stdin where «len(tags) = 'x'»", "type-mismatch",
			"len(tags) is a BIGINT, and 'x' is not a number",
			"select id from stdin where len(tags)::varchar = 'x'", nil},
		{"select id from stdin where not «done = 'maybe'»", "type-mismatch",
			"done is a BOOLEAN, and 'maybe' is not true or false",
			"select id from stdin where not done::varchar = 'maybe'", nil},
		{"select id from stdin where «updated > 'x'»", "type-mismatch",
			"updated is a TIMESTAMP WITH TIME ZONE because every value of it looks like one, and 'x' is not a date with a time: write it in the form of '2026-12-31 12:30:00', or compare texts with updated::varchar",
			"", nil},
		{"select id from stdin where «tags = 3»", "type-mismatch",
			"tags is a list, and 3 is not: list_contains(tags, value) looks for a value in the list, and len(tags) counts its elements",
			"select id from stdin where len(tags) = 3", nil},
		{"select id from stdin where «3 < tags»", "type-mismatch",
			"3 is an INTEGER, and tags is a list: < does not order two values of these types. len(tags) counts the elements of the list, and list_contains(tags, value) looks for one",
			"", nil},
		{"select id from stdin where «tags = 'x'»", "type-mismatch",
			"tags is a list, and 'x' is not: list_contains(tags, value) looks for a value in the list, and len(tags) counts its elements",
			"select id from stdin where list_contains(tags, 'x')", nil},
		{"select id from stdin where tags != «lane»", "unsupported-syntax",
			"quern cannot convert a VARCHAR to VARCHAR[] in this version: use jq or DuckDB",
			"", nil},
		{"select id from stdin where «ns = 3»", "type-mismatch",
			"ns is a list, and 3 is not: list_contains(ns, value) looks for a value in the list, and len(ns) counts its elements",
			"select id from stdin where list_contains(ns, 3)", nil},
		{"select id from stdin where «ns = '2.5'»", "type-mismatch",
			"ns is a list, and '2.5' is not: list_contains(ns, value) looks for a value in the list, and len(ns) counts its elements",
			"", nil},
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
			"ns is a list of BIGINT, and '99999999999999999999' does not fit in a BIGINT: look for a number in the range of a BIGINT",
			"", nil},
		{"select id from stdin where «due = n»", "type-mismatch",
			"due is a DATE, and n is a BIGINT: the two cannot be compared. ::varchar after each compares them as texts",
			"", nil},
		{"select id from stdin where «u = 5»", "type-mismatch",
			"u is a UUID, and 5 is an INTEGER: the two cannot be compared. ::varchar after each compares them as texts",
			"", nil},
		{"select id from stdin where «lane < 10»", "type-mismatch",
			"lane is a text, and 10 is an INTEGER: < does not order two values of these types. try_cast(lane as double) is the number that a text holds, and NULL for any other text",
			"", nil},
		{"select id from stdin where «n in ('high')»", "type-mismatch",
			"n is a BIGINT, and 'high' is not a number",
			"select id from stdin where n::varchar in ('high')", nil},
		{"select id from stdin where «n in (1, due)»", "type-mismatch",
			"n is a BIGINT, and due is a DATE: the two cannot be compared. ::varchar after each compares them as texts",
			"", nil},
		{"select id from stdin where «lane in ('ready', 1)»", "type-mismatch",
			"1 is an INTEGER, and 'ready' is not a number: write '1', in quotes, to compare texts",
			"", nil},
		{"select id from stdin where «tags in ('a', 'b')»", "type-mismatch",
			"tags is a list, and 'a' is not: list_contains(tags, value) looks for a value in the list, and len(tags) counts its elements",
			"", nil},
		{"select id from stdin where «1 = any(tags)»", "type-mismatch",
			"1 is an INTEGER, and tags is a list of VARCHAR: = ANY does not compare values of these types. 1::varchar has the type of the elements",
			"", nil},
		{"select id from stdin where «'x' = any(ns)»", "type-mismatch",
			"ns is a list of BIGINT, and 'x' is not a number: look for a number",
			"", nil},
		{"select id from stdin where «'x' = any(deep)»", "type-mismatch",
			"deep is a list of BIGINT[], and 'x' is not a list: look for a list",
			"", nil},
		{"select id from stdin where «'{x}' = any(deep)»", "type-mismatch",
			"deep is a list of BIGINT[], and '{x}' is not a list: look for a list",
			"", nil},
		{"select id from stdin where «lane = any(ns)»", "type-mismatch",
			"lane is a text, and ns is a list of BIGINT: = ANY does not compare values of these types. lane::bigint has the type of the elements",
			"", nil},
		{"select id from stdin where 'x' = any(«lane»)", "type-mismatch",
			"= ANY looks for a value in a list, and lane is a text: contains(lane, part) looks for a part of it",
			"", nil},
		{"select id from stdin where 'x' = any(«mix»)", "type-mismatch",
			"= ANY looks for a value in a list, and mix is a value of a column that mixes types: = compares with one value",
			"", nil},
		{"select id from stdin where 1 = any(«o»)", "unsupported-syntax",
			"quern cannot look into an object with = any in this version: json_keys(meta) gives its keys as a list. For its values, use jq or DuckDB",
			"", nil},
		{"select split_part(lane, '-', «0») as p from stdin", "zero-index",
			"split_part counts from 1, so there is no part 0: 1 is the first part, and -1 the last",
			"select split_part(lane, '-', 1) as p from stdin", nil},
		{"select id from stdin where regexp_extract(lane, '(a)', «2») = ''", "sql-syntax",
			"the pattern has 1 group, and regexp_extract asks for group 2: write 1 for it, or 0 for the whole match",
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
			"due not in '2026' looks for a text inside the text '2026', and due is a DATE: a list of values is in parentheses",
			"select id from stdin where due not in ('2026')", nil},
		{"select id from stdin where «'web' in lane»", "sql-syntax",
			"'web' in lane looks for 'web' inside the text lane, where it is found in a longer text too: lane = 'web' compares the whole value, and contains(lane, 'web') is the search",
			"select id from stdin where lane = 'web'", nil},
		{"select id from stdin where not «'web' not in lane» and done", "sql-syntax",
			"'web' not in lane looks for 'web' inside the text lane, where it is found in a longer text too: lane <> 'web' compares the whole value, and not contains(lane, 'web') is the search",
			"select id from stdin where not lane <> 'web' and done", nil},
		{"select «id in lower(lane)» from stdin", "sql-syntax",
			"id in lower(lane) looks for id inside the text lower(lane), where it is found in a longer text too: lower(lane) = id compares the whole value, and contains(lower(lane), id) is the search",
			"select lower(lane) = id from stdin", nil},
		{"select id from stdin where «'5' in n::varchar»", "sql-syntax",
			"'5' in n::varchar looks for '5' inside the text n::varchar, where it is found in a longer text too: n::varchar = '5' compares the whole value, and contains(n::varchar, '5') is the search",
			"select id from stdin where n::varchar = '5'", nil},
		{"select id from stdin where «'a' in tags[1]»", "sql-syntax",
			"'a' in tags[1] looks for 'a' inside the text tags[1], where it is found in a longer text too: tags[1] = 'a' compares the whole value, and contains(tags[1], 'a') is the search",
			"select id from stdin where tags[1] = 'a'", nil},
		{"select id from stdin where «'web' in mix»", "sql-syntax",
			"'web' in mix looks for 'web' inside the text of mix, a value of a column that mixes types, where a list is searched as its JSON text, and a longer text is found too: mix = 'web' compares the whole value, and contains(mix, 'web') is the search",
			"select id from stdin where mix = 'web'", nil},
		{"select id from stdin where «lane not in o.p»", "sql-syntax",
			"lane not in o.p looks for lane inside the text of o.p, a value of a column that mixes types, where a list is searched as its JSON text, and a longer text is found too: o.p <> lane compares the whole value, and not contains(o.p, lane) is the search",
			"select id from stdin where o.p <> lane", nil},
		{"select id from stdin where «n in lane»", "type-mismatch",
			"n in lane looks for a text inside the text lane, and n is a BIGINT: lane = n::varchar compares the whole value",
			"select id from stdin where lane = n::varchar", nil},
		{"select id from stdin where «tags not in mix»", "type-mismatch",
			"tags not in mix looks for a text inside the text of mix, a value of a column that mixes types, and tags is a list",
			"", nil},
		{"select id from stdin where «len(tags) not in mix»", "type-mismatch",
			"len(tags) not in mix looks for a text inside the text of mix, a value of a column that mixes types, and len(tags) is a BIGINT: mix <> len(tags)::varchar compares the whole value",
			"select id from stdin where mix <> len(tags)::varchar", nil},
		{"select id from stdin where «'web' in n»", "type-mismatch",
			"'web' in n looks for 'web' in a list, and n is a BIGINT: in takes a list, or values in parentheses, and n = 'web' compares the whole value",
			"select id from stdin where n = 'web'", nil},
		{"select id from stdin where «'web' in n::bigint»", "type-mismatch",
			"'web' in n::bigint looks for 'web' in a list, and n::bigint is a BIGINT: in takes a list, or values in parentheses, and n::bigint = 'web' compares the whole value",
			"select id from stdin where n::bigint = 'web'", nil},
		{"select id from stdin where not «n not in due» and done", "type-mismatch",
			"n not in due looks for n in a list, and due is a DATE: in takes a list, or values in parentheses, and due <> n compares the whole value",
			"select id from stdin where not due <> n and done", nil},
		{"select id from stdin where «lane in o»", "type-mismatch",
			"lane in o looks for lane in a list, and o is an object: in takes a list, or values in parentheses, and o = lane compares the whole value",
			"select id from stdin where o = lane", nil},
		{"select id from stdin where «u in done»", "type-mismatch",
			"u in done looks for u in a list, and done is a BOOLEAN: in takes a list, or values in parentheses, and done = u compares the whole value",
			"select id from stdin where done = u", nil},
		{"select id from stdin where «n in 5»", "type-mismatch",
			"n in 5 looks for n in a list, and 5 is an INTEGER: in takes a list, or values in parentheses",
			"select id from stdin where n in (5)", nil},
		{"select id from stdin where «n not in -1» or done", "type-mismatch",
			"n not in -1 looks for n in a list, and -1 is an INTEGER: in takes a list, or values in parentheses",
			"select id from stdin where n not in (-1) or done", nil},
		{"select id, «lane in true» from stdin", "type-mismatch",
			"lane in true looks for lane in a list, and true is a BOOLEAN: in takes a list, or values in parentheses",
			"select id, lane in (true) from stdin", nil},
		{"select id from stdin where «f in 1.5»", "type-mismatch",
			"f in 1.5 looks for f in a list, and 1.5 is a DECIMAL(2,1): in takes a list, or values in parentheses",
			"select id from stdin where f in (1.5)", nil},
		{"select id from stdin where «nn» in 5", "column-not-found",
			"stdin has no column \"nn\". Its keys are: id, lane, n, f, done, due, updated, u, tags, ns, none, o, closed, mix, mixes, big, bigs, dues, deep, due_o",
			"", []string{"n", "none", "ns", "done", "lane"}},
		{"select id from stdin where «n» like '1%'", "type-mismatch",
			"LIKE compares texts, and n is a BIGINT",
			"select id from stdin where n::varchar like '1%'", nil},
		{"select id from stdin where lane like «1»", "type-mismatch",
			"LIKE compares texts, and the pattern 1 is an INTEGER: a pattern is a text, as in 'a%'",
			"", nil},
		{"select id from stdin where lane ilike 'a' escape «n»", "type-mismatch",
			"ILIKE compares texts, and the escape character n is a BIGINT: it is one character in quotes, as in escape '\\'",
			"", nil},
		{"select id from stdin where «mix < u»", "unsupported-syntax",
			"quern cannot sort a UUID among the values of a column that mixes types in this version: = and <> compare them, and ::varchar makes a text of each",
			"", nil},
		{"select id from stdin where mix = «tags»", "unsupported-syntax",
			"quern cannot convert a VARCHAR[] to JSON in this version: use jq or DuckDB",
			"", nil},
		{"select id, «-n» from stdin", "unsupported-syntax",
			"quern cannot calculate (-) in this version: use jq or DuckDB",
			"", nil},
		{"select id, «tags::varchar» from stdin", "unsupported-syntax",
			"quern cannot convert a VARCHAR[] to VARCHAR in this version: concat_ws(', ', list) joins the texts of a list. For the list as one text, use jq or DuckDB",
			"", nil},
		{"select id, «lenn»(tags) from stdin", "function-not-found",
			"there is no function lenn: quern --help lists the functions",
			"", []string{"len", "length", "millennium", "left", "julian"}},
		{"select id, «uppr»(lane) from stdin", "function-not-found",
			"there is no function uppr: the closest name is upper",
			"select id, upper(lane) from stdin", []string{"upper", "substr", "quarter", "datepart", "substring"}},
		{"select id, «date_add»(updated, 5) from stdin", "unsupported-syntax",
			"quern cannot calculate with dates (date_add) in this version: date_diff('day', updated, '2026-12-31') counts the days between two dates. To move a date by some days, use jq or DuckDB",
			"", nil},
		{"select id, «map_keys»(meta) from stdin", "unsupported-syntax",
			"quern does not have the function map_keys in this version: use jq or DuckDB",
			"", nil},
		{"select id, «IfNull»(lane, '-') from stdin", "unsupported-syntax",
			"quern does not have the function ifnull in this version: write coalesce(value, other)",
			"select id, coalesce(lane, '-') from stdin", []string{"coalesce"}},
		{"select id, «list_element»(tags, 1) from stdin", "unsupported-syntax",
			"quern does not have the function list_element in this version: write list_extract(list, n)",
			"select id, list_extract(tags, 1) from stdin", []string{"list_extract"}},
		{"select id, «array_extract»(tags, -1) from stdin", "unsupported-syntax",
			"quern does not have the function array_extract in this version: write list_extract(list, n)",
			"select id, list_extract(tags, -1) from stdin", []string{"list_extract"}},
		{"select id, list_extract(tags, «0») from stdin", "zero-index",
			"the position 0 in list_extract is no element: a list starts at 1, and -1 is the last element",
			"select id, list_extract(tags, 1) from stdin", nil},
		{"select id, list_extract(lane, «'0'») from stdin", "zero-index",
			"the position 0 in list_extract is no character: a text starts at 1, and -1 is the last character",
			"select id, list_extract(lane, 1) from stdin", nil},
		{"select id, list_extract(«mix», -1) from stdin", "type-mismatch",
			"list_extract does not take a column that mixes types: DuckDB takes a character of its JSON text, and [n] takes an element of a list in it, from 1",
			"select id, mix[(-1)] from stdin", nil},
		{"select id, list_extract(«o», 1) from stdin", "type-mismatch",
			"list_extract takes a list or a text, and this is an object: a key of an object is after a dot, as in meta.owner",
			"", nil},
		{"select id, list_extract(«n», 1) from stdin", "type-mismatch",
			"list_extract takes a list or a text, and this one has the type BIGINT: write it by itself",
			"", nil},
		{"select id, list_extract(tags, «f») from stdin", "type-mismatch",
			"the position in list_extract is a whole number, and the first element is 1: this one has the type DOUBLE",
			"", nil},
		{"select id, list_extract(tags, «n») from stdin", "unsupported-syntax",
			"quern cannot calculate the position of an element in this version: write a number, as in list_extract(tags, 1)",
			"", nil},
		{"select id, list_extract(tags, «'x'») from stdin", "conversion",
			"'x' is no position in a list: list_extract takes a whole number, and the first element is 1",
			"", nil},
		{"select id, «list_unique»(tags, 1) from stdin", "unsupported-syntax",
			"quern does not have the function list_unique in this version: write len(list_distinct(list))",
			"", []string{"len"}},
		{"select id, «instr»(lane, 'a') from stdin", "unsupported-syntax",
			"quern does not have the function instr in this version: contains(text, part) tells whether the part is there, and not where",
			"", []string{"contains"}},
		{"select id, «iif»(n > 1, 'a', 'b') from stdin", "function-not-found",
			"there is no function iif, and quern cannot choose between values in this version: coalesce(a, b) puts b in place of a NULL. For any other choice, use jq or DuckDB",
			"", nil},
		{"select id, «char_length»(lane) from stdin", "unsupported-syntax",
			"quern does not have the function char_length in this version: write length(text)",
			"select id, length(lane) from stdin", []string{"length"}},
		{"select id, «startswith»(lane, 'a') from stdin", "function-not-found",
			"there is no function startswith: write starts_with(text, prefix)",
			"select id, starts_with(lane, 'a') from stdin", []string{"starts_with"}},
		{"select «id», count(id) from stdin", "sql-syntax",
			"the query makes one row out of all, with an aggregate, and id has no single value for it: take one of its values with any_value(id), or add GROUP BY id for a row for each of them",
			"", nil},
		{"select lane, «id» from stdin group by lane", "sql-syntax",
			"the query does not group by id, so it has no single value for a group: add it to GROUP BY, or take one of its values with any_value(id)",
			"", nil},
		{"select lane from stdin group by lane having «id» > 'a'", "sql-syntax",
			"the query does not group by id, so it has no single value for a group: add it to GROUP BY, or take one of its values with any_value(id)",
			"", nil},
		// A column that has no value for a group is told after every other mistake
		// of the query that does not come of it, as DuckDB tells it after the
		// select list: any_value(id) > 1 stops too.
		{"select lane from stdin group by lane having «id > 1»", "type-mismatch",
			"id is a text, and 1 is an INTEGER: > does not order two values of these types. try_cast(id as double) is the number that a text holds, and NULL for any other text",
			"", nil},
		{"select id, count(*) from stdin where «lenn»(lane) > 0", "function-not-found",
			"there is no function lenn: quern --help lists the functions",
			"", []string{"len", "length", "millennium", "left", "julian"}},
		{"select lane from stdin group by lane order by «id»", "sql-syntax",
			"the query does not group by id, so it has no single value for a group: add it to GROUP BY, or take one of its values with any_value(id)",
			"", nil},
		{"select lane, count(*) from stdin group by all order by «id»", "sql-syntax",
			"GROUP BY ALL groups by the items of the select list, and id is not one of them, so it has no single value for a group: add it to the select list, or take one of its values with any_value(id)",
			"", nil},
		{"select «id» > count(*)::varchar from stdin group by all", "sql-syntax",
			"GROUP BY ALL groups by the items of the select list that have no aggregate, and this one has id beside an aggregate: write id as an item of its own",
			"", nil},
		{"select «id > count(*)» from stdin group by all", "type-mismatch",
			"id is a text, and count(*) is a BIGINT: > does not order two values of these types. try_cast(id as double) is the number that a text holds, and NULL for any other text",
			"", nil},
		{"select id from stdin where «count(*)» > 1", "sql-syntax",
			"WHERE is tested for each row, before the rows are grouped, so it cannot hold an aggregate (count): test the aggregate in HAVING",
			"", nil},
		{"select «count(*)» as c from stdin where c > 1", "sql-syntax",
			"WHERE is tested for each row, before the rows are grouped, so it cannot hold an aggregate (count): test the aggregate in HAVING",
			"", nil},
		{"select lane from stdin group by «count(*)»", "sql-syntax",
			"GROUP BY cannot group by an aggregate (count), which is computed from the groups: group by a column or by an expression of a row",
			"", nil},
		{"select lane, «count(*)» from stdin group by 2", "sql-syntax",
			"GROUP BY cannot group by an aggregate (count), which is computed from the groups: group by a column or by an expression of a row",
			"", nil},
		{"select lane, count(*) from stdin group by «3»", "column-not-found",
			"GROUP BY 3 names no item of the select list, which has 2, counted from 1",
			"", nil},
		// A number with its signs is a number, as in ORDER BY and in DuckDB.
		{"select lane, count(*) from stdin group by «-1»", "column-not-found",
			"GROUP BY -1 names no item of the select list, which has 2, counted from 1 and not from the end",
			"", nil},
		{"select count(*) from stdin group by «- (1)»", "column-not-found",
			"GROUP BY -1 names no item of the select list, which has 1, counted from 1 and not from the end",
			"", nil},
		{"select lane, count(*) from stdin group by «-2»", "column-not-found",
			"GROUP BY -2 names no item of the select list, which has 2, counted from 1 and not from the end",
			"select lane, count(*) from stdin group by 1", nil},
		{"select lane, count(*) from stdin group by «-0»", "column-not-found",
			"GROUP BY 0 names no item of the select list, which has 2, counted from 1",
			"select lane, count(*) from stdin group by 1", nil},
		{"select lane, count(*) from stdin group by «-3»", "column-not-found",
			"GROUP BY -3 names no item of the select list, which has 2, counted from 1 and not from the end",
			"", nil},
		{"select count(*) from stdin group by «-9223372036854775808»", "column-not-found",
			"GROUP BY -9223372036854775808 names no item of the select list, which has 1, counted from 1 and not from the end",
			"", nil},
		{"select «count(*)» from stdin group by -(-1)", "sql-syntax",
			"GROUP BY cannot group by an aggregate (count), which is computed from the groups: group by a column or by an expression of a row",
			"", nil},
		// With a *, quern cannot count the items, and below 1 there are none.
		{"select * from stdin group by «-1»", "column-not-found",
			"GROUP BY -1 names no item of the select list, whose items are counted from 1 and not from the end",
			"", nil},
		{"select *, 1 as x from stdin group by «3»", "unsupported-syntax",
			"quern cannot count the columns of a * for GROUP BY 3 in this version: name what to group by",
			"", nil},
		{"select max(«count(*)») from stdin", "sql-syntax",
			"an aggregate cannot hold another one (count): quern has no subquery to compute the inner one first",
			"", nil},
		{"select count(*) filter (where «max(id)» > 1) from stdin", "sql-syntax",
			"the FILTER of an aggregate is tested for each row, so it cannot hold an aggregate (max): test a column there",
			"", nil},
		{"select «lower(distinct lane)» from stdin", "sql-syntax",
			"lower computes a value for each row, and only an aggregate, which computes one from many rows, takes DISTINCT: write the call without it",
			"", nil},
		{"select «lower(lane order by id)» from stdin", "sql-syntax",
			"lower computes a value for each row, and only an aggregate, which computes one from many rows, takes ORDER BY: write the call without it",
			"", nil},
		{"select «lower(lane) filter (where id > 1)» from stdin", "sql-syntax",
			"lower computes a value for each row, and only an aggregate, which computes one from many rows, takes FILTER: write the call without it",
			"", nil},
		{"select «lower(*)» from stdin", "sql-syntax",
			"lower takes values, and * is all the columns of a row: only count(*) takes it, to count the rows",
			"", nil},
		{"select list(distinct lane order by «id») from stdin", "sql-syntax",
			"a DISTINCT aggregate cannot sort its values by a column outside its arguments, in DuckDB either: sort by an argument, or leave out DISTINCT",
			"", nil},
		{"select list(distinct lane order by «concat(lane, id)») from stdin", "sql-syntax",
			"a DISTINCT aggregate cannot sort its values by a column outside its arguments, in DuckDB either: sort by an argument, or leave out DISTINCT",
			"", nil},
		// DuckDB sorts by a value that the arguments settle.
		{"select list(distinct lane order by «lower(lane)») from stdin", "unsupported-syntax",
			"quern cannot sort the values of a DISTINCT aggregate by anything but one of its arguments in this version: sort by an argument, or leave out DISTINCT",
			"", nil},
		// A field of an argument is settled by it, and so is what a lambda or a list
		// comprehension makes of the elements of one.
		{"select list(distinct o order by «o.k») from stdin", "unsupported-syntax",
			"quern cannot sort the values of a DISTINCT aggregate by anything but one of its arguments in this version: sort by an argument, or leave out DISTINCT",
			"", nil},
		{"select list(distinct tags order by «list_transform(tags, lambda x: upper(x))») from stdin", "unsupported-syntax",
			"quern cannot sort the values of a DISTINCT aggregate by anything but one of its arguments in this version: sort by an argument, or leave out DISTINCT",
			"", nil},
		{"select list(distinct tags order by «[upper(x) for x in tags if x > 'a']») from stdin", "unsupported-syntax",
			"quern cannot sort the values of a DISTINCT aggregate by anything but one of its arguments in this version: sort by an argument, or leave out DISTINCT",
			"", nil},
		// A lambda that reads a column outside the arguments is not.
		{"select list(distinct tags order by «list_transform(tags, lambda x: concat(x, lane))») from stdin", "sql-syntax",
			"a DISTINCT aggregate cannot sort its values by a column outside its arguments, in DuckDB either: sort by an argument, or leave out DISTINCT",
			"", nil},
		{"select list(distinct tags order by «[x for x in tags if x > lane]») from stdin", "sql-syntax",
			"a DISTINCT aggregate cannot sort its values by a column outside its arguments, in DuckDB either: sort by an argument, or leave out DISTINCT",
			"", nil},
		{"select list(distinct o.k order by «o.p») from stdin", "sql-syntax",
			"a DISTINCT aggregate cannot sort its values by a column outside its arguments, in DuckDB either: sort by an argument, or leave out DISTINCT",
			"", nil},
		{"select list(lane order by «'a'») from stdin", "sql-syntax",
			"ORDER BY 'a' does nothing: inside an aggregate it takes what to sort the rows of a group by, as in list(id order by due)",
			"", nil},
		{"select string_agg(lane, «id») from stdin", "type-mismatch",
			"string_agg takes one separator for all the rows, and id has a value for each row: write the separator as a text in quotes, as in string_agg(lane, ', ')",
			"", nil},
		{"select «string_agg(lane, upper('a'))» from stdin", "unsupported-syntax",
			"quern cannot calculate the separator of string_agg in this version: write it as a text in quotes, as in string_agg(v, ', ')",
			"", nil},
		{"select «max_by»(lane, id) from stdin", "unsupported-syntax",
			"quern does not have the function max_by in this version: write arg_max(value, order)",
			"select arg_max(lane, id) from stdin", []string{"arg_max"}},
		{"select id, «len(n)» from stdin", "type-mismatch",
			"len does not take (BIGINT): it counts the elements of one list or the characters of one text",
			"select id, len(n::varchar) from stdin", nil},
		{"select id, «len(mix)» from stdin", "type-mismatch",
			"len does not take a column that mixes types: it counts the elements of one list or the characters of one text. json_type tells what a value of the column is",
			"", nil},
		{"select id, «coalesce(lane, 1)» from stdin", "type-mismatch",
			"coalesce cannot mix VARCHAR and INTEGER: convert one of them, for example with ::varchar",
			"", nil},
		{"select id, «list_contains(tags, 1)» from stdin", "type-mismatch",
			"list_contains cannot look for the type INTEGER in a list of VARCHAR: look for a value of the type of the elements",
			"", nil},
		{"select id, «lower(n)» from stdin", "type-mismatch",
			"lower does not take (BIGINT): write lower(text); write ::varchar after a value that is not a text",
			"select id, lower(n::varchar) from stdin", nil},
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

// A function of DuckDB is no mistake of the query, whatever quern says to write in
// its place: strlen was function-not-found once, with a hint that counts
// characters where DuckDB counts bytes.
func TestUnknownFunction_FunctionsOfDuckDB(t *testing.T) {
	for name := range duckDBFunctions() {
		if r, ok := fn.Instead(name); ok && !r.DuckDB {
			t.Errorf("fn.Instead(%q) says that DuckDB has no such function, and duckdb_functions.txt has it", name)
		}
		if l, ok := fn.Lacking(name); ok && !l.DuckDB {
			t.Errorf("fn.Lacking(%q) says that DuckDB has no such function, and duckdb_functions.txt has it", name)
		}
	}
}

// The conditions that DuckDB reads in another way than they look (silent.go).
func TestBind_SilentReadings(t *testing.T) {
	const (
		never    = " is never true, because a comparison with NULL gives NULL: "
		noEscape = " has no escape character without ESCAPE, so "
	)
	for _, c := range []struct {
		sql     string
		kind    diag.Kind
		message string
		hint    string
	}{
		// D-020: a quoted value that the type of the column changes.
		{"n > «'2.5'»", diag.TypeMismatch,
			"n is a BIGINT, and a BIGINT cannot hold '2.5', which would be rounded to 3: write the number without quotes", "n > 2.5"},
		{"«'2.4'» != n", diag.TypeMismatch,
			"n is a BIGINT, and a BIGINT cannot hold '2.4', which would be rounded to 2: write the number without quotes", "2.4 != n"},
		{"n=«'-2.5'»", diag.TypeMismatch,
			"n is a BIGINT, and a BIGINT cannot hold '-2.5', which would be rounded to -3: write the number without quotes", "n= -2.5"},
		{"n in (1, «'2.5'»)", diag.TypeMismatch,
			"n is a BIGINT, and a BIGINT cannot hold '2.5', which would be rounded to 3: write the number without quotes", "n in (1, 2.5)"},
		{"n is not distinct from «'2.5'»", diag.TypeMismatch,
			"n is a BIGINT, and a BIGINT cannot hold '2.5', which would be rounded to 3: write the number without quotes", "n is not distinct from 2.5"},
		{"id = 'x' or n > («'2.5'»)", diag.TypeMismatch,
			"n is a BIGINT, and a BIGINT cannot hold '2.5', which would be rounded to 3: write the number without quotes", "id = 'x' or n > (2.5)"},
		{"«'2.5'» = any(ns)", diag.TypeMismatch,
			"ns is a list of BIGINT, and a BIGINT cannot hold '2.5', which would be rounded to 3: write the number without quotes", "2.5 = any(ns)"},
		{"len(tags) >= «'1.5'»", diag.TypeMismatch,
			"len(tags) is a BIGINT, and a BIGINT cannot hold '1.5', which would be rounded to 2: write the number without quotes", "len(tags) >= 1.5"},
		{"due = «'26-12-16'»", diag.TypeMismatch,
			"due is a DATE, and quern does not guess a century, so '26-12-16' would be a date in the year 26: write the year with four digits", "due = '2026-12-16'"},
		{"updated > «'26-12-16 10:00'»", diag.TypeMismatch,
			"updated is a TIMESTAMP WITH TIME ZONE, and quern does not guess a century, so '26-12-16 10:00' would be a date in the year 26: write the year with four digits", "updated > '2026-12-16 10:00'"},
		{"due > «'2026-12-16T23:00:00-10:00'»", diag.TypeMismatch,
			"due is a DATE, and a DATE cannot hold the time of '2026-12-16T23:00:00-10:00', which would be left out: write the date alone", "due > '2026-12-16'"},
		{"due not in ('2026-12-16', «'2026-12-17T00:00:00Z'»)", diag.TypeMismatch,
			"due is a DATE, and a DATE cannot hold the time of '2026-12-17T00:00:00Z', which would be left out: write the date alone", "due not in ('2026-12-16', '2026-12-17')"},

		// D-047: a date beside values that mix types, in a search.
		{"«due = any(mixes)»", diag.TypeMismatch,
			"due is a DATE, and mixes is a list that mixes types: = ANY does not compare values of these types. due::varchar is the date as a text, which is compared with the texts of the list",
			"due::varchar = any(mixes)"},
		{"«list_contains(mixes, due_o.k)»", diag.TypeMismatch,
			"due_o.k is a DATE, and mixes is a list that mixes types: list_contains does not compare values of these types. due_o.k::varchar is the date as a text, which is compared with the texts of the list",
			"list_contains(mixes, due_o.k::varchar)"},
		{"«mix = any(dues)»", diag.TypeMismatch,
			"mix is a value of a column that mixes types, and dues is a list of DATE: = ANY does not compare values of these types. try_cast(mix as date) is a date where the value holds one, and NULL for any other value",
			"try_cast(mix as date) = any(dues)"},
		{"«list_contains(dues, o.p)»", diag.TypeMismatch,
			"o.p is a value of a column that mixes types, and dues is a list of DATE: list_contains does not compare values of these types. try_cast(o.p as date) is a date where the value holds one, and NULL for any other value",
			"list_contains(dues, try_cast(o.p as date))"},

		// D-044: a written NULL.
		{"«n = null»", diag.SQLSyntax, "n = null" + never + "n is null finds the rows without a value", "n is null"},
		{"«null == n»", diag.SQLSyntax, "null == n" + never + "n is null finds the rows without a value", "n is null"},
		{"id = 'x' or («(n) <> (NULL)»)", diag.SQLSyntax, "(n) <> (NULL)" + never + "n is not null finds the rows with one", "id = 'x' or (n is not null)"},
		{"not «coalesce(lane, id) != null»", diag.SQLSyntax,
			"coalesce(lane, id) != null" + never + "coalesce(lane, id) is not null finds the rows with one", "not coalesce(lane, id) is not null"},
		{"«(n = 1) = null»", diag.SQLSyntax, "(n = 1) = null" + never + "(n = 1) is null finds the rows without a value", "(n = 1) is null"},
		{"«lane not in ('done', null)»", diag.SQLSyntax, "lane not in ('done', null)" + never + "leave out the NULL", "lane not in ('done')"},
		{"«lane not in (null, ('a'), null, 'b')»", diag.SQLSyntax, "lane not in (null, ('a'), null, 'b')" + never + "leave out the NULL", "lane not in ('a', 'b')"},
		{"«n not in (null)»", diag.SQLSyntax, "n not in (null)" + never + "IS NOT NULL finds the rows with a value", "n is not null"},
		// Without the parentheses, the NULL stands in place of the list, and stops in
		// the same way.
		{"«n not in null»", diag.SQLSyntax, "n not in null" + never + "IS NOT NULL finds the rows with a value", "n is not null"},
		{"id = 'x' or «coalesce(lane, id) not in NULL»", diag.SQLSyntax,
			"coalesce(lane, id) not in NULL" + never + "IS NOT NULL finds the rows with a value", "id = 'x' or coalesce(lane, id) is not null"},
		{"«(n = 1) not in null»", diag.SQLSyntax, "(n = 1) not in null" + never + "IS NOT NULL finds the rows with a value", "(n = 1) is not null"},
		{"«tags not in null»", diag.SQLSyntax, "tags not in null" + never + "IS NOT NULL finds the rows with a value", "tags is not null"},
		// IN stops where its list is the word NULL alone, as n = null does. Beside
		// another value, as in n in (3, null), it finds that value.
		{"«n in (null)»", diag.SQLSyntax, "n in (null)" + never + "IS NULL finds the rows without a value", "n is null"},
		{"«n IN (NULL, (null))»", diag.SQLSyntax, "n IN (NULL, (null))" + never + "IS NULL finds the rows without a value", "n is null"},
		{"«n in null»", diag.SQLSyntax, "n in null" + never + "IS NULL finds the rows without a value", "n is null"},
		{"not «n in null»", diag.SQLSyntax, "n in null" + never + "IS NULL finds the rows without a value", "not n is null"},
		{"id = 'x' or «coalesce(lane, id) in (null)»", diag.SQLSyntax,
			"coalesce(lane, id) in (null)" + never + "IS NULL finds the rows without a value", "id = 'x' or coalesce(lane, id) is null"},
		{"«(n = 1) in null»", diag.SQLSyntax, "(n = 1) in null" + never + "IS NULL finds the rows without a value", "(n = 1) is null"},
		{"«tags in (null)»", diag.SQLSyntax, "tags in (null)" + never + "IS NULL finds the rows without a value", "tags is null"},
		// A column that is null in every row is compared as any other, with the NULL
		// that the query writes.
		{"«closed in (null, null)»", diag.SQLSyntax, "closed in (null, null)" + never + "IS NULL finds the rows without a value", "closed is null"},

		// D-045: a backslash that is no escape.
		{`lane like «'a\_b'»`, diag.SQLSyntax,
			"LIKE" + noEscape + `\_ in the pattern is a backslash and then any one character: add escape '\' to look for _ itself, and write \\ for a backslash`,
			`lane like 'a\_b' escape '\'`},
		{`lane not ilike («'C:\\x\%'») and true`, diag.SQLSyntax,
			"ILIKE" + noEscape + `\% in the pattern is a backslash and then any text: add escape '\' to look for % itself, and write \\ for a backslash`,
			`lane not ilike ('C:\\x\%') escape '\' and true`},
		{`lane like «'C:\%'»`, diag.SQLSyntax,
			"LIKE" + noEscape + `\% in the pattern is a backslash and then any text: add escape '\' to look for % itself, or starts_with(lane, 'C:\') to look for the backslash`,
			`lane like 'C:\%' escape '\'`},
		{`lane not like «'it''s\%'»`, diag.SQLSyntax,
			"LIKE" + noEscape + `\% in the pattern is a backslash and then any text: add escape '\' to look for % itself, or not starts_with(lane, 'it''s\') to look for the backslash`,
			`lane not like 'it''s\%' escape '\'`},

		// D-046: a column in single quotes.
		{"«'lane'» = 'ready'", diag.SQLSyntax,
			"'lane' = 'ready' is the same for every row, because 'lane' in single quotes is a text and not a column: the column is lane", "lane = 'ready'"},
		{"«'LANE'» < 'ready'", diag.SQLSyntax,
			"'LANE' < 'ready' is the same for every row, because 'LANE' in single quotes is a text and not a column: the column is lane", "lane < 'ready'"},
		{"«'closed'» not in ('a', 'b')", diag.SQLSyntax,
			"'closed' not in ('a', 'b') is the same for every row, because 'closed' in single quotes is a text and not a column: the column is closed", "closed not in ('a', 'b')"},
		{"«'lane'» like 'r%'", diag.SQLSyntax,
			"'lane' like 'r%' is the same for every row, because 'lane' in single quotes is a text and not a column: the column is lane", "lane like 'r%'"},
		{"«'lane'» is distinct from 'ready'", diag.SQLSyntax,
			"'lane' is distinct from 'ready' is the same for every row, because 'lane' in single quotes is a text and not a column: the column is lane", "lane is distinct from 'ready'"},
	} {
		// A condition in SELECT is the same one.
		for _, query := range []string{"select id from stdin where %s", "select id, %s as x from stdin"} {
			sql, hint := strings.ReplaceAll(query, "%s", c.sql), strings.ReplaceAll(query, "%s", c.hint)
			q, _, err := bindSQL(t, unmarked(sql), zoned())
			if err == nil {
				t.Errorf("Bind(%q) = %s, want an error", unmarked(sql), dump(q))
				continue
			}
			checkError(t, err, sql, c.kind, c.message, hint, nil)
			if _, _, err := bindSQL(t, hint, zoned()); err != nil {
				t.Errorf("the hint %q does not bind: %v", hint, err)
			}
		}
	}
}

// A text with an offset beside times that have none stops, and has no hint: the
// query can mean the time as it is written or the instant (D-020).
func TestBind_OffsetBesideTimesWithoutOne(t *testing.T) {
	src := stdin(
		field("t", value.TimestampType),
		field("ts", value.ListOf(value.TimestampType)),
		field("z", value.TimestampTZType),
		field("mix", value.JSONType),
		field("s", value.VarcharType),
	)
	src.Zone = time.FixedZone("JST", 9*60*60)
	const (
		noOffset = "a TIMESTAMP cannot hold the offset of "
		written  = " to compare the times as they are written. To compare the instants, write "
		inZone   = ", which reads the times without an offset in the time zone of the query"
	)
	for _, c := range []struct{ sql, message string }{
		{"t = «'2026-12-16T10:00:00+05:00'»",
			"t is a TIMESTAMP, and " + noOffset + "'2026-12-16T10:00:00+05:00', which would be left out: write '2026-12-16T10:00:00'" + written + "t::timestamptz" + inZone},
		{"«'2026-12-16 10:00Z'» < t",
			"t is a TIMESTAMP, and " + noOffset + "'2026-12-16 10:00Z', which would be left out: write '2026-12-16 10:00'" + written + "t::timestamptz" + inZone},
		{"t not in ('2026-12-16 09:00', «'2026-12-16T10:00:00+00:00'»)",
			"t is a TIMESTAMP, and " + noOffset + "'2026-12-16T10:00:00+00:00', which would be left out: write '2026-12-16T10:00:00'" + written + "t::timestamptz" + inZone},
		{"t is distinct from «'2026-12-16 10:00:00 Asia/Tokyo'»",
			"t is a TIMESTAMP, and a TIMESTAMP cannot hold the time zone of '2026-12-16 10:00:00 Asia/Tokyo', which would be left out: write '2026-12-16 10:00:00'" + written + "t::timestamptz" + inZone},
		{"try_strptime(s, '%Y-%m-%d') >= «'2026-12-16T00:00:00Z'»",
			"try_strptime(s, '%Y-%m-%d') is a TIMESTAMP, and " + noOffset + "'2026-12-16T00:00:00Z', which would be left out: write '2026-12-16T00:00:00'" + written + "try_strptime(s, '%Y-%m-%d')::timestamptz" + inZone},
		{"«'2026-12-16T10:00:00+05:00'» = any(ts)",
			"ts is a list of TIMESTAMP, and " + noOffset + "'2026-12-16T10:00:00+05:00', which would be left out: write '2026-12-16T10:00:00' to look for the time as it is written"},
	} {
		for _, query := range []string{"select t from stdin where %s", "select t, %s as x from stdin"} {
			sql := strings.ReplaceAll(query, "%s", c.sql)
			q, _, err := bindSQL(t, unmarked(sql), src)
			if err == nil {
				t.Errorf("Bind(%q) = %s, want an error", unmarked(sql), dump(q))
				continue
			}
			checkError(t, err, sql, diag.TypeMismatch, c.message, "", nil)
		}
	}
	// What the message says to write, and what the rule does not cover: a time
	// without an offset, a column that has offsets, mixes types or holds texts,
	// a value of a row, and an argument of a function.
	for _, cond := range []string{
		"t = '2026-12-16T10:00:00'", "t::timestamptz = '2026-12-16T10:00:00+05:00'", "t::timestamptz in ('2026-12-16T10:00:00Z', '2026-12-16 09:00')",
		"try_strptime(s, '%Y-%m-%d')::timestamptz >= '2026-12-16T00:00:00Z'", "'2026-12-16T10:00:00' = any(ts)",
		"t = '2026-12-16'", "t < '2026-12-16 10:00:00.123456789'", "t = 'epoch'",
		"z = '2026-12-16T10:00:00+05:00'", "mix = '2026-12-16T10:00:00+05:00'", "s = '2026-12-16T10:00:00+05:00'", "t::varchar = '2026-12-16T10:00:00+05:00'",
		"t = z", "t = s::timestamp", "list_contains(ts, '2026-12-16T10:00:00+05:00')",
	} {
		if _, _, err := bindSQL(t, "select t from stdin where "+cond, src); err != nil {
			t.Errorf("Bind(%q): %v", cond, err)
		}
	}
}

// A time that is looked for in a list that mixes types stops without a hint: its
// text is not the one that the input has (D-047). A text, a number and a value
// that mixes types are looked for as before.
func TestBind_TimeAmongMixedValues(t *testing.T) {
	src := stdin(
		field("seen", value.TimestampType),
		field("updated", value.TimestampTZType),
		field("clock", value.TimeType),
		field("due", value.DateType),
		field("mix", value.JSONType),
		field("mixes", value.ListOf(value.JSONType)),
		field("dues", value.ListOf(value.DateType)),
		field("tags", value.ListOf(value.VarcharType)),
	)
	const (
		among = ", and mixes is a list that mixes types: "
		look  = ", which is often not how the input writes the time. Look for the text that the input has, as in "
	)
	for _, c := range []struct{ sql, message string }{
		{"«seen = any(mixes)»",
			"seen is a TIMESTAMP" + among + "= ANY does not compare values of these types. seen::varchar is a text such as '2026-12-31 12:30:00'" + look + "'2026-12-31T12:30:00' = any(mixes)"},
		{"«list_contains(mixes, updated)»",
			"updated is a TIMESTAMP WITH TIME ZONE" + among + "list_contains does not compare values of these types. updated::varchar is a text such as '2026-12-31 12:30:00+00'" + look + "list_contains(mixes, '2026-12-31T12:30:00Z')"},
		{"«clock = any(mixes)»",
			"clock is a TIME" + among + "= ANY does not compare values of these types. clock::varchar is a text such as '12:30:00'" + look + "'12:30' = any(mixes)"},
	} {
		sql := "select due from stdin where " + c.sql
		q, _, err := bindSQL(t, unmarked(sql), src)
		if err == nil {
			t.Errorf("Bind(%q) = %s, want an error", unmarked(sql), dump(q))
			continue
		}
		checkError(t, err, sql, diag.TypeMismatch, c.message, "", nil)
	}
	for _, cond := range []string{
		"'2026-12-31T12:30:00' = any(mixes)", "list_contains(mixes, '2026-12-31T12:30:00Z')", "'12:30' = any(mixes)",
		"due::varchar = any(mixes)", "try_cast(mix as date) = any(dues)", "list_contains(dues, try_cast(mix as date))",
		"mix = any(mixes)", "1 = any(mixes)", "list_contains(mixes, true)", "mix = any(tags)", "due = any(dues)", "list_contains(dues, due)",
		"'2026-12-31' = any(dues)", "due = mix", "due in (mix)",
	} {
		if _, _, err := bindSQL(t, "select due from stdin where "+cond, src); err != nil {
			t.Errorf("Bind(%q): %v", cond, err)
		}
	}
}

// Two columns whose names differ in case alone are none that a text could mean,
// and over an input without rows no name is known.
func TestBind_QuotedNameWithoutAColumn(t *testing.T) {
	twins := Source{Name: "stdin", Columns: []value.Field{{Name: "Lane", Type: value.VarcharType}, {Name: "LANE", Type: value.VarcharType}}}
	for _, c := range []struct {
		src Source
		sql string
	}{
		{twins, "select * from stdin where 'lane' = 'ready'"},
		{Source{Name: "stdin", Open: true}, "select * from stdin where 'lane' = 'ready'"},
	} {
		if _, _, err := bindSQL(t, c.sql, c.src); err != nil {
			t.Errorf("Bind(%q) over %d columns: %v", c.sql, len(c.src.Columns), err)
		}
	}
	if _, _, err := bindSQL(t, "select * from stdin where 'LANE' = 'ready'", twins); err == nil {
		t.Error("the name 'LANE' of a column was taken for a text")
	}
	_, _, err := bindSQL(t, "select * from stdin where 'order' = 'x'", stdin(field("order", value.VarcharType)))
	if e, ok := errors.AsType[*diag.Error](err); !ok || e.Hint != `select * from stdin where "order" = 'x'` {
		t.Errorf("the column \"order\": %v", err)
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
	if links := ands(q.Root.(*plan.Project).Input.(*plan.Filter).Cond); links != 100_000 {
		t.Errorf("the condition has %d ANDs, want 100000", links)
	}
}

// The sides of a long WHERE go into the query in FROM, and those of a long
// HAVING over a key that is a call of left stay out of it (wanted.go), in time
// that grows with their number and not with its square. The WHERE of
// TestBind_LongChainOfConditions has no query in FROM to go into.
func TestBind_LongChainOfConditionsOverAQueryInFrom(t *testing.T) {
	const sides = 100_000
	sql := "select id from (select id, n from stdin order by id) where n = 1" + strings.Repeat(" and n = 1", sides)
	q, _, err := bindSQL(t, sql, typed)
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	inner, ok := q.Root.(*plan.Project).Input.(*plan.Filter).Input.(*plan.Scan).From.(*plan.Project)
	if !ok {
		t.Fatalf("the query in FROM has no select list: %s", dumpQueries(q))
	}
	if links := ands(inner.Wanted); links != sides {
		t.Errorf("the query in FROM is asked %d ANDs, want %d", links, sides)
	}

	having := " having left(id, 2) = 'ab'" + strings.Repeat(" and left(id, 2) = 'ab'", sides)
	for _, c := range []struct{ sql, want string }{
		{"select left(id, 2) as g, count(*) as c from (select id from stdin order by id) group by left(id, 2)" + having, "<-"},
		{"select left(id, 2) as g, count(*) as c from (select id, n from stdin order by id) where n = 1 group by left(id, 2)" + having,
			"<- | list (n#2 = 1:BIGINT) | sort (n#2 = 1:BIGINT)"},
	} {
		q, _, err := bindSQL(t, c.sql, typed)
		if err != nil {
			t.Fatalf("Bind: %v", err)
		}
		if got := dumpWanted(q); got != c.want {
			t.Errorf("%.120s…\n got %.200s\nwant %s", c.sql, got, c.want)
		}
	}
}

// ands is the number of ANDs down the left of e, as the parser makes a run of
// them.
func ands(e plan.Expr) int {
	links := 0
	for {
		logic, ok := e.(*plan.Logic)
		if !ok || logic.Op != plan.And {
			return links
		}
		e, links = logic.Left, links+1
	}
}

// wide is an input with a column of whole numbers of which one is outside 64
// bits, and a list of such numbers: a HUGEINT that DuckDB has as a DOUBLE
// (value.Type.DoubleInDuckDB). big is a HUGEINT in DuckDB too.
func wide() Source {
	asDouble := value.HugeIntType
	asDouble.DoubleInDuckDB = true
	return stdin(
		field("id", value.VarcharType),
		field("wide", asDouble),
		field("wides", value.ListOf(asDouble)),
		field("big", value.HugeIntType),
		field("n", value.BigIntType),
		field("f", value.DoubleType),
		field("done", value.BooleanType),
		field("o", value.StructOf(field("k", asDouble))),
	)
}

// Beside a HUGEINT that DuckDB has as a DOUBLE, a quoted string that is no whole
// number is the DOUBLE that DuckDB reads, a text of the input is compared as a
// number (mixed), and a DECIMAL makes a DOUBLE of the two in coalesce. A whole
// number keeps the column a HUGEINT.
func TestBind_HugeIntThatDuckDBHasAsDouble(t *testing.T) {
	cases := []struct{ sql, want string }{
		// D-020 does not stop at these: nothing is rounded.
		{"select id from stdin where wide > '0.5' and '0.5' <> wide and wide is distinct from '-0.5' and wide < 'inf'",
			"id=id#0:VARCHAR | where ((((wide#1~>DOUBLE > 0.5:DOUBLE) and (0.5:DOUBLE != wide#1~>DOUBLE)) and (wide#1~>DOUBLE is distinct from -0.5:DOUBLE)) and (wide#1~>DOUBLE < inf:DOUBLE))"},
		{"select id from stdin where wide = '1' and wide = ' 2.0 ' and wide = '18446744073709551617' and wide = 3",
			"id=id#0:VARCHAR | where ((((wide#1 = 1:HUGEINT) and (wide#1 = 2:HUGEINT)) and (wide#1 = 18446744073709551617:HUGEINT)) and (wide#1 = 3:HUGEINT))"},
		{"select id from stdin where wide > 0.5 and wide > f and wide = done",
			"id=id#0:VARCHAR | where (((wide#1 > 0.5:DECIMAL(2,1) mixed) and (wide#1~>DOUBLE > f#5)) and (wide#1 = done#6~>HUGEINT))"},
		{"select id from stdin where wide = id and id <> wide and wide is not distinct from id",
			"id=id#0:VARCHAR | where (((wide#1 = id#0 mixed) and (id#0 != wide#1 mixed)) and (wide#1 is not distinct from id#0 mixed))"},
		{"select id from stdin where o.k > '0.5' and wides[1] >= '1.5' and coalesce(wide, n) > '0.5' and list_max(wides) = '2.5'",
			"id=id#0:VARCHAR | where ((((o#7.k#0~>DOUBLE > 0.5:DOUBLE) and (wides#2[1]~>DOUBLE >= 1.5:DOUBLE)) and (coalesce(wide#1, n#4~>HUGEINT)~>DOUBLE > 0.5:DOUBLE)) and (list_max(wides#2)~>DOUBLE = 2.5:DOUBLE))"},
		// IN: each entry as in a comparison of its own, if the left side is the
		// HUGEINT and a text of the input is an entry.
		{"select id from stdin where wide in ('0.5', 1) and wide in ('1', 2) and wide not in (0.5, 1)",
			"id=id#0:VARCHAR | where (((wide#1~>DOUBLE in (0.5:DOUBLE, 1.0:DOUBLE)) and (wide#1 in (1:HUGEINT, 2:HUGEINT))) and (wide#1 not in (0.5:DECIMAL(2,1), 1:INTEGER) mixed))"},
		{"select id from stdin where wide in (id, 1, 0.5, '0.5', '2', f)",
			"id=id#0:VARCHAR | where (wide#1 in (id#0, 1:INTEGER, 0.5:DECIMAL(2,1), 0.5:DOUBLE, 2:HUGEINT, f#5) mixed)"},
		// Every side as the DOUBLE of DuckDB, if the left side is another one.
		{"select id from stdin where id in (wide, 5) and n in (id, wide) and n in (wide, '0.5') and n in (wide, 5)",
			"id=id#0:VARCHAR | where ((((id#0~>DOUBLE in (wide#1~>DOUBLE, 5.0:DOUBLE)) and (n#4~>DOUBLE in (id#0~>DOUBLE, wide#1~>DOUBLE))) and (n#4~>DOUBLE in (wide#1~>DOUBLE, 0.5:DOUBLE))) and (n#4~>HUGEINT in (wide#1, 5:HUGEINT)))"},
		{"select id from stdin where '0.5' = any(wides) and '1' = any(wides) and 0.5 = any(wides) and n = any(wides)",
			"id=id#0:VARCHAR | where ((((0.5:DOUBLE = any(wides#2~>DOUBLE[])) and (1:HUGEINT = any(wides#2))) and (0.5:DECIMAL(2,1) = any(wides#2) mixed)) and (n#4~>HUGEINT = any(wides#2)))"},
		{"select coalesce(wide, 0.5), coalesce(wide, '0.5'), coalesce(n, '0.5', wide), coalesce(wide, 5), coalesce(wide, '5'), coalesce(wide, big), coalesce(wide, f) from stdin",
			"COALESCE(wide, 0.5)=coalesce(wide#1~>DOUBLE, 0.5:DOUBLE):DOUBLE, COALESCE(wide, '0.5')=coalesce(wide#1~>DOUBLE, 0.5:DOUBLE):DOUBLE, COALESCE(n, '0.5', wide)=coalesce(n#4~>DOUBLE, 0.5:DOUBLE, wide#1~>DOUBLE):DOUBLE, COALESCE(wide, 5)=coalesce(wide#1, 5:HUGEINT):HUGEINT, COALESCE(wide, '5')=coalesce(wide#1, 5:HUGEINT):HUGEINT, COALESCE(wide, big)=coalesce(wide#1, big#3):HUGEINT, COALESCE(wide, f)=coalesce(wide#1~>DOUBLE, f#5):DOUBLE"},
		{"select list_contains(wides, '0.5'), list_contains(wides, 0.5), list_contains(wides, '1'), list_contains(wides, n), list_sum(wides) > '0.5' from stdin",
			"list_contains(wides, '0.5')=list_contains(wides#2~>DOUBLE[], 0.5:DOUBLE):BOOLEAN, list_contains(wides, 0.5)=list_contains(wides#2~>DOUBLE[], 0.5:DOUBLE):BOOLEAN, list_contains(wides, '1')=list_contains(wides#2, 1:HUGEINT):BOOLEAN, list_contains(wides, n)=list_contains(wides#2, n#4~>HUGEINT):BOOLEAN, (list_sum(wides) > '0.5')=(list_sum(wides#2)~>DOUBLE > 0.5:DOUBLE):BOOLEAN"},
		// Without the mark, DuckDB has a HUGEINT too.
		{"select coalesce(big, 0.5), coalesce(big, done), list_contains(wides, wide) from stdin where big = id and big in (id, 5)",
			"COALESCE(big, 0.5)=coalesce(big#3~>DECIMAL(38,1), 0.5:DECIMAL(38,1)):DECIMAL(38,1), COALESCE(big, done)=coalesce(big#3, done#6~>HUGEINT):HUGEINT, list_contains(wides, wide)=list_contains(wides#2, wide#1):BOOLEAN | where ((big#3 = id#0~>HUGEINT) and (big#3 in (id#0~>HUGEINT, 5:HUGEINT)))"},
	}
	for _, c := range cases {
		t.Run(c.sql, func(t *testing.T) {
			q, _, err := bindSQL(t, c.sql, wide())
			if err != nil {
				t.Fatalf("Bind: %v", err)
			}
			if got := dump(q); got != c.want {
				t.Errorf("Bind(%q)\n got %s\nwant %s", c.sql, got, c.want)
			}
		})
	}

	asDouble := func(x string) string {
		return ". DuckDB has " + x + " as a DOUBLE, and not a HUGEINT, because one of its values is 2^64 or more, or below -2^63"
	}
	asDoubles := func(x string) string {
		return ". DuckDB has " + x + " as a list of DOUBLE, and not of HUGEINT, because one of its values is 2^64 or more, or below -2^63"
	}
	for _, c := range []struct {
		sql     string
		message string
		hint    string
	}{
		// What DuckDB refuses for a DOUBLE.
		// The error says why a HUGEINT stops where one without the mark would not.
		{"«wide < done»", "wide is a HUGEINT, and done is a BOOLEAN: < does not order two values of these types. ::varchar after each compares them as texts" + asDouble("wide"), ""},
		{"«wide >= id»", "wide is a HUGEINT, and id is a text: >= does not order two values of these types. try_cast(id as double) is the number that a text holds, and NULL for any other text", ""},
		{"«coalesce(wide, done)»", "coalesce cannot mix HUGEINT and BOOLEAN: convert one of them, for example with ::varchar" + asDouble("wide"), "coalesce(wide::varchar, done::varchar)"},
		{"«list_contains(wides, done)»", "list_contains cannot look for the type BOOLEAN in a list of HUGEINT: look for a value of the type of the elements" + asDoubles("wides"), ""},
		{"«done = any(wides)»", "done is a BOOLEAN, and wides is a list of HUGEINT: = ANY does not compare values of these types. done::hugeint has the type of the elements" + asDoubles("wides"), ""},
		// A text that is no number, as beside any number.
		{"«wide = 'high'»", "wide is a HUGEINT, and 'high' is not a number", "wide::varchar = 'high'"},
		// D-020 still stops beside a HUGEINT that DuckDB has too.
		{"big > «'0.5'»", "big is a HUGEINT, and a HUGEINT cannot hold '0.5', which would be rounded to 1: write the number without quotes", "big > 0.5"},
	} {
		sql, hint := "select id from stdin where "+c.sql, c.hint
		if strings.Contains(c.sql, "coalesce") {
			sql = "select " + c.sql + " from stdin"
			if hint != "" {
				hint = "select " + hint + " from stdin"
			}
		} else if hint != "" {
			hint = "select id from stdin where " + hint
		}
		q, _, err := bindSQL(t, unmarked(sql), wide())
		if err == nil {
			t.Errorf("Bind(%q) = %s, want an error", unmarked(sql), dump(q))
			continue
		}
		checkError(t, err, sql, diag.TypeMismatch, c.message, hint, nil)
	}
}

// A NULL has the mark of one that DuckDB 2.0.1 has as a "NULL" too
// (value.Type.NullInDuckDB) exactly where typeof says "NULL" there, and only the
// median of such a NULL is a DOUBLE, as in DuckDB. DuckDB has any other NULL as
// a VARCHAR (an element of a NULL), as a JSON (a place that no row has a value
// for, D-009 in docs/duckdb-differences.md) or refuses it, and its median is the
// NULL of its min, which fits every function. A function of dates whose forms all
// give one type is a NULL of that type (D-010). Each typeof was measured, with
// gone null, meta {}, refs [] and nones a list of nulls in every row.
func TestBind_NullThatDuckDBHasAsNull(t *testing.T) {
	src := stdin(
		field("id", value.VarcharType),
		field("tags", value.ListOf(value.VarcharType)),
		field("gone", nullType),
		field("meta", value.NullType),
		field("refs", value.ListOf(value.NullType)),
		field("nones", value.ListOf(nullType)),
	)
	const (
		null    = `"NULL" in DuckDB too` // typeof is "NULL" there
		other   = `"NULL"`               // a VARCHAR or a JSON there, or an error
		double  = "DOUBLE"
		varchar = "VARCHAR[]"
	)
	for _, c := range []struct{ item, want string }{
		// A place of the input, and a NULL that the query writes.
		{"gone", null}, {"gone.owner", null}, {"gone.owner.name", null}, {"gone[1:2]", null}, {"nones[1]", null}, {"nones[1].owner", null}, {"null", null},
		{"gone[1]", other}, {"gone[1].owner", other}, {"gone[1][1]", other}, {"gone[null]", other}, {"nones[1][1]", other}, {"null[1]", other},
		{"meta", other}, {"meta.owner", other}, {"meta.owner[1]", other}, {"refs[1]", other}, {"refs[1].owner", other}, {"refs[1][1]", other},
		// The place NULL of a list is a "NULL" there, whatever the list holds.
		{"tags[null]", null}, {"refs[null]", null}, {"nones[null]", null},
		// Two NULLs are one only where both are.
		{"coalesce(gone, null)", null}, {"coalesce(nones[1], gone.owner)", null},
		{"coalesce(gone, meta.owner)", other}, {"coalesce(gone, gone[1])", other}, {"coalesce(refs[1], null)", other},
		// A function of a list is a "NULL" there for a list that is one, and DuckDB
		// refuses a list that it has as a JSON or a VARCHAR.
		{"list_min(gone)", null}, {"list_max(gone)", null}, {"list_sum(gone)", null}, {"list_sort(gone)", null}, {"list_distinct(gone)", null},
		{"list_filter(gone, lambda x: true)", null}, {"list_transform(gone, lambda x: x)", null}, {"[x for x in gone]", null},
		{"list_sort(tags, null)", null}, {"list_sort(tags, 'desc', null)", null}, {"list_sort(gone, gone[1])", null}, {"list_min(tags[null])", null},
		{"list_min(meta)", other}, {"list_sort(refs[1])", other}, {"list_distinct(gone[1])", other}, {"list_filter(meta.owner, lambda x: true)", other},
		{"list_sort(meta, null)", other}, {"list_sort(tags, gone[1])", varchar},
		{"list_min(nones)", null}, {"list_sort(nones)[1]", null}, {"concat(nones, nones)[1]", null}, {"concat(nones, gone)[1]", null}, {"list_transform(tags, lambda x: gone)[1]", null},
		{"list_min(refs)", other}, {"concat(nones, refs)[1]", other}, {"concat(nones, gone[1])[1]", other}, {"list_transform(tags, lambda x: refs[1])[1]", other},
		// An order that is a "NULL" there makes list_sort one, as the word null does.
		{"list_sort(tags, gone)", null}, {"list_sort(tags, 'desc', gone)", null}, {"list_sort(tags, gone.owner)", null},
		// DuckDB cannot choose a form of these for a NULL. year has the type that
		// every form gives, and the forms of date_trunc give two (D-010).
		{"date_trunc('day', gone)", other}, {"year(gone)", "BIGINT"}, {"date_part('year', gone[1])", "BIGINT"}, {"date_diff('day', gone, meta.owner)", "BIGINT"},
		// DuckDB chooses a form of these for a "NULL", and refuses any other NULL.
		{"last_day(gone)", "DATE"}, {"last_day(gone[1])", "DATE"}, {"epoch_ms(gone)", "TIMESTAMP"}, {"epoch_ms(null)", "TIMESTAMP"},
		{"epoch_ms(gone[1])", "BIGINT"}, {"epoch_ms(meta.owner)", "BIGINT"},
		// An aggregate that returns one of the values keeps the NULL of its argument.
		{"min(gone)", null}, {"any_value(nones[1])", null}, {"arg_max(gone, id)", null}, {"max(meta.owner)", other}, {"min(gone[1])", other}, {"any_value(refs[1])", other},
		{"median(gone)", double}, {"median(gone.owner)", double}, {"median(nones[1])", double}, {"median(null)", double}, {"median(tags[null])", double},
		{"median(coalesce(gone, null))", double}, {"median(list_min(gone))", double}, {"median(list_sort(tags, null))", double}, {"median(concat(nones, nones)[1])", double},
		{"median(gone[1])", other}, {"median(gone[1].owner)", other}, {"median(gone[null])", other}, {"median(meta)", other}, {"median(meta.owner)", other},
		{"median(refs[1])", other}, {"median(refs[1][1])", other}, {"median(coalesce(gone, refs[1]))", other}, {"median(list_min(meta))", other}, {"median(date_trunc('day', gone))", other},
		{"median(year(gone))", double}, {"median(date_part('era', gone.owner))", double}, {"median(last_day(gone))", "TIMESTAMP"},
	} {
		t.Run(c.item, func(t *testing.T) {
			q, _, err := bindSQL(t, "select "+c.item+" as v from stdin", src)
			if err != nil {
				t.Fatalf("Bind: %v", err)
			}
			typ := q.Root.Columns()[0].Type
			got := typ.String()
			if typ.Kind == value.KindNull && typ.NullInDuckDB {
				got = null
			}
			if got != c.want {
				t.Errorf("%s is %s, want %s", c.item, got, c.want)
			}
		})
	}
	// A column of a query in FROM carries the type and its mark.
	for sql, want := range map[string]string{
		"select median(m) as v from (select min(gone) as m from stdin)":                   double,
		"select median(m) as v from (select list_min(gone) as m from stdin)":              double,
		"select median(m[1]) as v from (select list(gone) as m from stdin)":               double,
		"select median(m) as v from (select median(gone) as m from stdin)":                double,
		"select median(m) as v from (select unnest(gone) as m from stdin)":                double,
		"select median(m) as v from stdin, unnest(nones) as u(m)":                         double,
		"select median(m) as v from (select min(meta.owner) as m from stdin)":             other,
		"select median(m) as v from (select median(refs[1]) as m from stdin)":             other,
		"select median(m[1]) as v from (select list(gone[1]) as m from stdin)":            other,
		"select median(m) as v from stdin, unnest(refs) as u(m)":                          other,
		"with w as (select gone[1] as m from stdin) select median(m) as v from w":         other,
		"with w as (select coalesce(gone, null) as m from stdin) select median(m) from w": double,
	} {
		t.Run(sql, func(t *testing.T) {
			q, _, err := bindSQL(t, sql, src)
			if err != nil {
				t.Fatalf("Bind: %v", err)
			}
			if got := q.Root.Columns()[0].Type.String(); got != want {
				t.Errorf("the median is %s, want %s", got, want)
			}
		})
	}
}
