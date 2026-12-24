package bind

import (
	"testing"

	"github.com/akira-toriyama/quern/internal/parse"
)

// The names are what DuckDB 2.0.1 gave the columns, measured on 2026-12-23.
func TestLabel(t *testing.T) {
	cases := []struct{ sql, want string }{
		{"s.text", "text"},
		{"S.TEXT", "TEXT"},
		{"(s).text", `(s)."text"`},
		{"l[1].k", "(l[1]).k"},
		{"(s.text).type", `(s."text")."type"`},
		{"l[-1]", "l[-1]"},
		{"l[ID]", "l[ID]"},
		{"l['1']", "l['1']"},
		{"s.t[1][1]", "s.t[1][1]"},

		{"1_000", "1_000"},
		{"1.50", "1.50"},
		{"null", "NULL"},
		{"TRUE", "true"},
		{"'it''s'", "'it''s'"},
		{"- 1", "-1"},
		{"-(-1)", "1"},
		{"-(-(-1))", "-1"},
		{"-n", "(-(n))"},
		{"-(-(-n))", "(-((-((-(n))))))"},
		{"-null", "(-(NULL))"},

		{"n = 1", "(n = 1)"},
		{"n <> 3", "(n != 3)"},
		{"n == 1", "(n = 1)"},
		{"n >= 1", "(n >= 1)"},
		{"n is distinct from 1", "(n IS DISTINCT FROM 1)"},
		{"n is not distinct from 1", "(n IS NOT DISTINCT FROM 1)"},
		{"not n = 1", "(NOT (n = 1))"},
		{"(n = 1) = b", "((n = 1) = b)"},
		{"n = 1 or b and b", "((n = 1) OR (b AND b))"},
		{"b and (b and b)", "(b AND b AND b)"},
		{"(b or b) or b", "(b OR b OR b)"},
		{"not (n = 1 and n = 2)", "(NOT ((n = 1) AND (n = 2)))"},
		{"n isnull", "(n IS NULL)"},
		{"n is not null", "(n IS NOT NULL)"},
		{"b is true", "(CAST(b AS BOOLEAN) IS NOT DISTINCT FROM true)"},
		{"b is not false", "(CAST(b AS BOOLEAN) IS DISTINCT FROM false)"},
		{"n in (1, null, -1, 2.50)", "(n IN (1, NULL, -1, 2.50))"},
		{"n not in (1, 2)", "(NOT (n IN (1, 2)))"},
		{"text in 'abc'", `contains('abc', "text")`},
		{"text not in 'abc'", `(NOT contains('abc', "text"))`},
		{"'x' = any tags", "('x' = ANY(SELECT unnest(tags)))"},
		{"id like 'a%'", "(id ~~ 'a%')"},
		{"id not like 'a'", "(id !~~ 'a')"},
		{"id ilike 'a'", "(id ~~* 'a')"},
		{"id not ilike 'a'", "(id !~~* 'a')"},
		{`id like 'a' escape '\'`, `like_escape(id, 'a', '\')`},
		{`id not ilike 'a' escape '\'`, `(NOT ilike_escape(id, 'a', '\'))`},

		{"id::varchar", "CAST(id AS VARCHAR)"},
		{`id::"varchar"`, "CAST(id AS varchar)"},
		{"cast(id as text)", "CAST(id AS text)"},
		{"try_cast(due as timestamptz)", "TRY_CAST(due AS timestamptz)"},
		{"due::timestamp without time zone", "CAST(due AS TIMESTAMP)"},
		{"due::  timestamp   With  Time Zone", "CAST(due AS TIMESTAMP WITH TIME ZONE)"},
		{`due::"timestamp"`, "CAST(due AS timestamp)"},
		{"due::DateTime", "CAST(due AS DateTime)"},
		{"due::TimeStamp_US", "CAST(due AS TimeStamp_US)"},
		{"id::Char", "CAST(id AS VARCHAR)"},
		{`id::"char"`, "CAST(id AS char)"},
		{"id::Character  Varying", "CAST(id AS VARCHAR)"},
		{"id::BpChar", "CAST(id AS BpChar)"},
		{"date '2026-1-6'", "CAST('2026-1-6' AS date)"},
		{"n::Int", "CAST(n AS INTEGER)"},
		{"n::Int4", "CAST(n AS Int4)"},
		{`n::"int"`, "CAST(n AS int)"},
		{"n::BigInt", "CAST(n AS BIGINT)"},
		{"n::Bool", "CAST(n AS Bool)"},
		{"n::boolean", "CAST(n AS BOOLEAN)"},
		{"n::HugeInt", "CAST(n AS HugeInt)"},
		{"n::Double", "CAST(n AS Double)"},
		{"n::Double  Precision", "CAST(n AS DOUBLE)"},
		{"n::Numeric", "CAST(n AS DECIMAL)"},
		{"n::decimal()", "CAST(n AS DECIMAL)"},
		{"n::dec ( 05 ,2 )", "CAST(n AS DECIMAL(05, 2))"},
		{`n::"Decimal"(5,2)`, "CAST(n AS Decimal(5, 2))"},
		{"n::decimal /* a ( */ (5 /* b */, 2)", "CAST(n AS DECIMAL(5, 2))"},
		{`n::"dec" /* a */ (5,)`, "CAST(n AS dec(5))"},
		{"id::time without time zone", "CAST(id AS TIME)"},
		{`id::"time"`, "CAST(id AS time)"},
		{"id::Uuid", "CAST(id AS Uuid)"},
		{"time '12:00'", "CAST('12:00' AS TIME)"},
		{"(s).k::varchar", "CAST((s).k AS VARCHAR)"},

		{"coalesce(ID, 'x')", "COALESCE(ID, 'x')"},
		{"ifnull(n, 0)", "COALESCE(n, 0)"},
		{"nullif(n, 1)", `"nullif"(n, 1)`},
		{`"Upper"(s.text)`, `upper(s."text")`},
		{"LEN(l)", "len(l)"},

		{`stdin.id = "My Col"`, `("stdin".id = "My Col")`},
		{`"1a" = "a$"`, `("1a" = "a$")`},
		{`"q""r" = "é"`, `("q""r" = "é")`},
		{`"_a" = "a1"`, "(_a = a1)"},
	}
	for _, c := range cases {
		t.Run(c.sql, func(t *testing.T) {
			q, err := parse.Parse("select " + c.sql + " from stdin")
			if err != nil {
				t.Fatal(err)
			}
			if got := label(q.Text, q.Select[0].Expr); got != c.want {
				t.Errorf("label = %s, want %s", got, c.want)
			}
		})
	}
}
