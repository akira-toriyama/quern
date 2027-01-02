package bind

import (
	"errors"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

// plans is an input with a column of each type that coalesce keeps as the input
// wrote it beside a text (D-022 in docs/duckdb-differences.md).
var plans = stdin(
	field("id", value.VarcharType),
	field("due", value.DateType),
	field("start", value.DateType),
	field("seen", value.TimestampTZType),
	field("uid", value.UUIDType),
	field("title", value.VarcharType),
	field("n", value.BigIntType),
	field("days", value.ListOf(value.DateType)),
	field("closed", nullType),
)

// A query does with the text that coalesce makes of a date of the input and a
// text only what has one answer in quern and in DuckDB: it prints it, tests it
// with IS NULL and passes it on (the top of passed.go). DuckDB 2.0.1 runs the
// queries of the first list on a day without a NULL, and gives the rows of
// quern (testdata/parity/differences.json).
func TestBind_UsesOfADateBesideAText(t *testing.T) {
	runs := []string{
		"select coalesce(due, '-'), coalesce(seen, 'none'), coalesce(uid, ''), coalesce(due, title), coalesce(lower(null), due), coalesce(lower(closed), due) from stdin",
		"select id from stdin where coalesce(due, '-') is null or coalesce(due, title) is not null",
		"select coalesce(coalesce(due, '-'), 'x'), coalesce(coalesce(due, '-'), start), coalesce(due, seen, '-') from stdin",
		"select count(coalesce(due, '-')), list(coalesce(due, '-') order by id), first(coalesce(due, '-')), last(coalesce(due, '-')), any_value(coalesce(due, '-')) from stdin",
		"select arg_max(coalesce(due, '-'), id), arg_min(coalesce(due, '-'), n) from stdin",
		"select len(list(coalesce(due, '-'))), (list(coalesce(due, '-')))[1], (list(coalesce(due, '-')))[1:2], list_extract(list(coalesce(due, '-')), 1) from stdin",
		"select list_transform(days, lambda x: coalesce(x, '-')), [coalesce(x, '-') for x in days], list_filter(list_transform(days, lambda x: coalesce(x, '-')), lambda x: x is not null) from stdin",
		"select [x for x in list(coalesce(due, '-'))] from stdin",
		"select id, d from (select id, coalesce(due, '-') as d from stdin) as q where d is not null order by id",
		"with w as (select coalesce(due, '-') as d from stdin) select d, coalesce(d, 'x'), w from w",
		"select q.d from (select coalesce(due, '-') as d from stdin) as q",
		"select coalesce(due, '-') as d from stdin group by due order by due",
		"select id, (select coalesce(due, '-') from unnest(days) as t(x) limit 1) from stdin",
		// A text of the date that the query makes is a text as any other.
		"select id from stdin where coalesce(due::varchar, '-') > '2026' order by coalesce(due::varchar, '-')",
		// Beside a date that the text is one, the coalesce is a date, as in DuckDB.
		"select id from stdin where coalesce(due, '2026-01-01') > '2026-01-1' order by coalesce(due, start)",
	}
	for _, sql := range runs {
		t.Run(sql, func(t *testing.T) {
			if _, _, err := bindSQL(t, sql, plans); err != nil {
				t.Errorf("Bind(%q): %v", sql, err)
			}
		})
	}

	stops := []struct{ sql, message string }{
		{"select id from stdin where «coalesce(due, '-')» > '2026-01-1'", "quern does not compare coalesce(due, '-'): it is a text here, due as the input wrote it"},
		{"select id from stdin where «coalesce(lower(null), due)» > '2026-01-1'", "quern does not compare coalesce(lower(null), due)"},
		{"select id from stdin where «coalesce(lower(closed), due)» > '2026-01-1'", "quern does not compare coalesce(lower(closed), due)"},
		{"select id from stdin where «coalesce(due, title)» = title", "quern does not compare coalesce(due, title)"},
		{"select id from stdin where '2026-01-05' = «coalesce(due, '-')»", "quern does not compare coalesce(due, '-')"},
		{"select id from stdin where «coalesce(due, '-')» = coalesce(start, '-')", "quern does not compare coalesce(due, '-')"},
		{"select id from stdin where «coalesce(due, '-')» is distinct from '-'", "quern does not compare coalesce(due, '-')"},
		{"select id from stdin where «coalesce(seen, '-')» in ('a', 'b')", "quern does not compare coalesce(seen, '-'): it is a text here, seen as the input wrote it"},
		{"select id from stdin where «coalesce(uid, '-')» not in ('a')", "quern does not compare coalesce(uid, '-')"},
		{"select id from stdin where «coalesce(due, '-')» like '2026%'", "quern does not compare coalesce(due, '-')"},
		{"select id from stdin where «coalesce(due, '-')» = any(days)", "quern does not compare coalesce(due, '-')"},
		// x in list is list_contains(list, x), and its errors say so.
		{"select id from stdin where «coalesce(due, '-')» in days", "quern does not give coalesce(due, '-') to list_contains"},
		{"select coalesce(due, '-') as d from stdin where «d» > 'a'", "quern does not compare d: it is a text here, due as the input wrote it"},
		{"select id from (select id, coalesce(due, '-') as d from stdin) as q where «d» > 'a'", "quern does not compare d: it is a text here, a date, a time or a UUID as the input wrote it"},
		{"select list_filter(list(coalesce(due, '-')), lambda x: «x» > 'a') from stdin", "quern does not compare x: it is a text here, a date, a time or a UUID"},
		{"select [x for x in list(coalesce(due, '-')) if «x» = 'a'] from stdin", "quern does not compare x"},
		{"select first(coalesce(due, '-')) from stdin having «last(coalesce(due, '-'))» > 'a'", "quern does not compare last(coalesce(due, '-'))"},
		{"select id from stdin order by «coalesce(due, '-')»", "quern does not sort by coalesce(due, '-')"},
		{"select coalesce(due, '-') as d from stdin order by «d»", "quern does not sort by coalesce(due, '-')"},
		{"select coalesce(due, '-') from stdin order by «1»", "quern does not sort by coalesce(due, '-')"},
		{"select coalesce(due, '-') from stdin order by «all»", "quern does not sort by every column (ORDER BY ALL), of which one is coalesce(due, '-')"},
		{"select * from (select coalesce(due, '-') as d from stdin) order by «all»", "quern does not sort by every column (ORDER BY ALL), of which one is d"},
		{"select «coalesce(due, '-')», count(*) from stdin group by all", "quern does not group by coalesce(due, '-')"},
		{"select count(*) from stdin group by «coalesce(due, '-')»", "quern does not group by coalesce(due, '-')"},
		{"select distinct «coalesce(due, '-')» from stdin", "quern does not tell apart rows by coalesce(due, '-')"},
		{"select distinct «q» from (select coalesce(due, '-') as d from stdin) as q", "quern does not tell apart rows by q: it holds a text here, a date, a time or a UUID"},
		{"select count(distinct «coalesce(due, '-')») from stdin", "quern does not tell apart the values of coalesce(due, '-') (DISTINCT)"},
		{"select list(id order by «coalesce(due, '-')») from stdin", "quern does not sort by coalesce(due, '-')"},
		{"select min(«coalesce(due, '-')») from stdin", "quern does not give coalesce(due, '-') to min"},
		{"select max(«coalesce(seen, '-')») from stdin", "quern does not give coalesce(seen, '-') to max"},
		{"select arg_max(id, «coalesce(due, '-')») from stdin", "quern does not give coalesce(due, '-') to arg_max"},
		{"select string_agg(«coalesce(due, '-')», ',') from stdin", "quern does not give coalesce(due, '-') to string_agg"},
		{"select upper(«coalesce(due, '-')»), id from stdin", "quern does not give coalesce(due, '-') to upper"},
		{"select concat(«coalesce(seen, '-')», 'x') from stdin", "quern does not give coalesce(seen, '-') to concat"},
		{"select len(«coalesce(due, '-')») from stdin", "quern does not give coalesce(due, '-') to len"},
		{"select year(«coalesce(due, '-')») from stdin", "quern does not give coalesce(due, '-') to year"},
		{"select to_json(«coalesce(due, '-')») from stdin", "quern does not give coalesce(due, '-') to to_json"},
		{"select list_sort(«list(coalesce(due, '-'))») from stdin", "quern does not give list(coalesce(due, '-')) to list_sort: it holds a text here, due as the input wrote it"},
		{"select list_contains(«list(coalesce(due, '-'))», 'a') from stdin", "quern does not give list(coalesce(due, '-')) to list_contains"},
		{"select to_json(«q») from (select coalesce(due, '-') as d from stdin) as q", "quern does not give q to to_json: it holds a text here, a date, a time or a UUID"},
		{"select list_transform(list(coalesce(due, '-')), lambda x: upper(«x»)) from stdin", "quern does not give x to upper"},
		{"select «coalesce(due, '-')»::varchar from stdin", "quern does not convert coalesce(due, '-')"},
		{"select cast(«coalesce(due, '-')» as date) from stdin", "quern does not convert coalesce(due, '-')"},
		{"select try_cast(«coalesce(seen, '-')» as timestamptz) from stdin", "quern does not convert coalesce(seen, '-')"},
		{"select («coalesce(due, '-')»)[1:4] from stdin", "quern does not take a part of coalesce(due, '-')"},
		{"select («coalesce(due, '-')»)[1] from stdin", "quern does not take a part of coalesce(due, '-')"},
		{"select «coalesce(due, '-')» ->> 'k' from stdin", "quern does not read coalesce(due, '-') as a JSON"},
		{"select id from stdin where «coalesce(due, '-')»", "quern does not read coalesce(due, '-') as a BOOLEAN"},
		{"select id from stdin where «coalesce(due, '-')» and id = 'a'", "quern does not use coalesce(due, '-') as a condition"},
		{"select id from stdin where not «coalesce(due, '-')»", "quern does not use coalesce(due, '-') as a condition"},
		{"select id from stdin where «coalesce(due, '-')» is true", "quern does not use coalesce(due, '-') as a condition"},
		{"select count(*) filter (where «coalesce(due, '-')») from stdin", "quern does not use coalesce(due, '-') as a condition"},
		{"select list_filter(days, lambda x: «coalesce(x, '-')») from stdin", "quern does not read coalesce(x, '-') as a BOOLEAN"},
		{"select id from stdin, json_each(«coalesce(due, '-')») as e", "quern does not read coalesce(due, '-') as a value of a column that mixes types"},
		{"select id, (select count(*) from unnest(days) as t(x) where «coalesce(x, '-')» = 'a') from stdin", "quern does not compare coalesce(x, '-')"},
	}
	for _, c := range stops {
		t.Run(c.sql, func(t *testing.T) {
			sql := unmarked(c.sql)
			_, _, err := bindSQL(t, sql, plans)
			if err == nil {
				t.Fatalf("Bind(%q) gives no error", sql)
			}
			failed, ok := errors.AsType[*diag.Error](err)
			if !ok || failed.Kind != diag.TypeMismatch {
				t.Fatalf("Bind(%q): %v, want type-mismatch", sql, err)
			}
			if !strings.HasPrefix(failed.Message, c.message) {
				t.Errorf("Bind(%q): the message is %q, want it to start with %q", sql, failed.Message, c.message)
			}
			if failed.Hint != "" {
				t.Errorf("Bind(%q): the hint is %q, and the query with ::varchar gives another answer than DuckDB gives to this one", sql, failed.Hint)
			}
			before, rest, _ := strings.Cut(c.sql, "«")
			marked, _, _ := strings.Cut(rest, "»")
			if want := (diag.Span{Offset: len(before), Length: len(marked)}); failed.Span == nil || *failed.Span != want {
				t.Errorf("Bind(%q): the span is %+v, want %+v", sql, failed.Span, want)
			}
		})
	}
}

// The error names the date that the coalesce keeps as the input wrote it, and
// ends with the query that makes a text of it in DuckDB too: ::varchar after
// every such argument, and after none that the query converts itself.
func TestBind_DateBesideATextAsAText(t *testing.T) {
	cases := []struct {
		sql     string
		message string
		other   string
	}{
		{
			"select id from stdin where coalesce(due, '-') > '2026-01-1'",
			"quern does not compare coalesce(due, '-'): it is a text here, due as the input wrote it or the text beside it, and a DATE in DuckDB, which stops at that text or refuses it. " +
				"A query prints such a value, tests it with IS NULL and passes it on. " +
				"By itself, due compares and sorts as a DATE, and ::varchar after it in the coalesce makes a text of it in DuckDB too, which compares, sorts and converts as any text",
			"select id from stdin where coalesce(due::varchar, '-') > '2026-01-1'",
		},
		{
			"select max(coalesce(due, seen, '-')) from stdin",
			"quern does not give coalesce(due, seen, '-') to max: it is a text here, due or seen as the input wrote them or the text beside them, and a TIMESTAMP WITH TIME ZONE in DuckDB, which stops at that text or refuses it. " +
				"A query prints such a value, tests it with IS NULL and passes it on. " +
				"By themselves, due and seen compare and sort as what they are, and ::varchar after each in the coalesce makes a text of it in DuckDB too, which compares, sorts and converts as any text",
			"select max(coalesce(due::varchar, seen::varchar, '-')) from stdin",
		},
		{
			"select id from stdin order by coalesce(coalesce(days[1], '-'), title, uid)",
			"quern does not sort by coalesce(coalesce(days[1], '-'), title, uid): it is a text here, days[1] or uid as the input wrote them or the text beside them, and no text in DuckDB, which stops at that text or refuses it. " +
				"A query prints such a value, tests it with IS NULL and passes it on. " +
				"By themselves, days[1] and uid compare and sort as what they are, and ::varchar after each in the coalesce makes a text of it in DuckDB too, which compares, sorts and converts as any text",
			"select id from stdin order by coalesce(coalesce(days[1]::varchar, '-'), title, uid::varchar)",
		},
		{
			"select list_sort(list_transform(days, lambda x: coalesce(x, '-'))) from stdin",
			"quern does not give list_transform(days, lambda x: coalesce(x, '-')) to list_sort: it holds a text here, x as the input wrote it or the text beside it, and a DATE in DuckDB, which stops at that text or refuses it. " +
				"A query prints such a value, tests it with IS NULL and passes it on. " +
				"By itself, x compares and sorts as a DATE, and ::varchar after it in the coalesce makes a text of it in DuckDB too, which compares, sorts and converts as any text",
			"select list_sort(list_transform(days, lambda x: coalesce(x::varchar, '-'))) from stdin",
		},
		{
			// The coalesce is in another query, and this one cannot write it.
			"select id from (select id, coalesce(due, '-') as d from stdin) as q order by d",
			"quern does not sort by d: it is a text here, a date, a time or a UUID as the input wrote it or the text beside it in a coalesce, and no text in DuckDB, which stops at that text or refuses it. " +
				"A query prints such a value, tests it with IS NULL and passes it on. " +
				"By itself, the date compares and sorts as one, and ::varchar after it in the coalesce makes a text of it in DuckDB too, which compares, sorts and converts as any text",
			"",
		},
	}
	for _, c := range cases {
		t.Run(c.sql, func(t *testing.T) {
			_, _, err := bindSQL(t, c.sql, plans)
			failed, ok := errors.AsType[*diag.Error](err)
			if !ok {
				t.Fatalf("Bind(%q): %v, want an error of diag", c.sql, err)
			}
			if failed.Message != c.message {
				t.Errorf("Bind(%q): the message is\n     %s\nwant %s", c.sql, failed.Message, c.message)
			}
			if failed.Other != c.other {
				t.Errorf("Bind(%q): the query at the end is\n     %s\nwant %s", c.sql, failed.Other, c.other)
			}
			if c.other != "" && failed.Lead != asTextLead {
				t.Errorf("Bind(%q): the query is led by %q, want %q", c.sql, failed.Lead, asTextLead)
			}
		})
	}
}
