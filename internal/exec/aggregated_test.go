package exec_test

import (
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
)

// groupRows are runs of workflows: a NULL conclusion, a NULL lane and numbers and
// dates in texts.
const groupRows = `[
{"wf":"ci","lane":"ready","t":"2026-12-01","c":"success","n":1,"ok":true,"s":"9","d":"22/12/2026"},
{"wf":"ci","lane":"ready","t":"2026-12-03","c":null,"n":null,"ok":false,"s":"100","d":"03/01/2027"},
{"wf":"lint","lane":"done","t":"2026-12-02","c":null,"n":3,"ok":null,"s":"5","d":"01/01/2026"},
{"wf":"lint","lane":null,"t":"2026-12-01","c":"failure","n":null,"ok":null,"s":"7","d":null}
]`

// The WHERE keeps no row: the aggregates of the one row are those of no rows, and
// the warning says so before it says which condition matched nothing.
func TestAggregated_NoRowsLeft(t *testing.T) {
	for _, tt := range []struct {
		sql  string
		want []warning
	}{
		{"select count(*), sum(n) from stdin where lane = 'redy'", []warning{{
			"lane = 'redy'",
			"No row is left to aggregate, so count(*) is 0 and sum(n) is NULL in the one row of the result. No row matches lane = 'redy'. lane has 2 values: 'ready' (2 rows), 'done' (1), and is NULL in 1 row.",
			[]string{"ready"}, "lane = 'ready'",
		}}},
		{"select count(*) as n, count_if(ok), list(wf), min(t) from stdin where n > 5", []warning{{
			"n > 5",
			"No row is left to aggregate, so count(*) is 0, count_if(ok) is NULL, list(wf) is NULL and 1 more in the one row of the result. No row matches n > 5. n has 2 values: 1, 3, and is NULL in 2 rows.",
			nil, "",
		}}},
		// The number of rows says it: a GROUP BY has no group.
		{"select lane, count(*) from stdin where lane = 'redy' group by lane", []warning{{
			"lane = 'redy'", "No row matches lane = 'redy'. lane has 2 values: 'ready' (2 rows), 'done' (1), and is NULL in 1 row.",
			[]string{"ready"}, "lane = 'ready'",
		}}},
		// HAVING dropped the one row, so the result has none.
		{"select count(*) from stdin where lane = 'redy' having count(*) > 0", []warning{{"lane = 'redy'",
			"No row matches lane = 'redy'. lane has 2 values: 'ready' (2 rows), 'done' (1), and is NULL in 1 row.", []string{"ready"}, "lane = 'ready'"}}},
		// Rows are left.
		{"select count(*) from stdin where lane = 'ready'", nil},
	} {
		expect(t, tt.sql, warned(t, groupRows, tt.sql, diag.NoRowsMatched), tt.want...)
	}
}

// HAVING keeps no group: the sides that read what the query groups by are tested
// for the rows that the WHERE kept, and the rest for the groups.
func TestAggregated_HavingMatchesNothing(t *testing.T) {
	for _, tt := range []struct {
		sql  string
		want []warning
	}{
		{"select lane, count(*) from stdin group by lane having lane = 'redy'", []warning{{
			"lane = 'redy'", "No row matches lane = 'redy'. lane has 2 values: 'ready' (2 rows), 'done' (1), and is NULL in 1 row.",
			[]string{"ready"}, "lane = 'ready'",
		}}},
		{"select lane, count(*) from stdin where n > 0 group by lane having lane = 'redy'", []warning{{
			"lane = 'redy'", "No row matches lane = 'redy'. lane has 2 values: 'ready', 'done'.",
			[]string{"ready"}, "",
		}}},
		{"select wf, count(*) from stdin group by wf having count(*) > 5", []warning{{
			"count(*) > 5", "No group matches count(*) > 5. count(*) has 1 value: 2 (2 groups).", nil, "",
		}}},
		{"select count(*) from stdin having count(*) > 5", []warning{{
			"count(*) > 5", "No group matches count(*) > 5. count(*) has 1 value: 4.", nil, "",
		}}},
		// A group is left, or the WHERE left none to group.
		{"select wf, count(*) from stdin group by wf having count(*) > 1 and wf = 'ci'", nil},
		{"select wf from stdin where n > 9 group by wf having count(*) > 5", []warning{{
			"n > 9", "No row matches n > 9. n has 2 values: 1, 3, and is NULL in 2 rows.", nil, "",
		}}},
	} {
		expect(t, tt.sql, warned(t, groupRows, tt.sql, diag.NoRowsMatched), tt.want...)
	}
}

// A side of HAVING that writes a group again to read it is tested on the rows, and
// its hint changes nothing inside that group: the query means the same value in
// GROUP BY, and the hint is only the text in the place of the condition. A group
// that reads only groups still reads them when the hint changes it inside, and a
// hint can keep a whole group.
func TestAggregated_HavingWritesAGroupAgain(t *testing.T) {
	const items = `{"data":{"items":[{"type":{"owner":"slash"},"nested_key":{"text":-3},"日本":{}},{"type":{"owner":""},"nested_key":{"text":2},"日本":null}]}}`
	const steps = `[{"steps":"2026-12-16T17:10:00"},{"steps":"2026-12-16T17:10:00"},{"steps":"2024-02-29T23:59:59"},{"steps":"2026-12-16T17:10:00"}]`
	const owner = "coalesce((nested_key < nested_key), true) and type.owner like '%SL%'"
	const late = "datediff('second', '2026-12-16', steps) is distinct from 10 and '2026-12-15' = try_cast(steps as text)"
	for _, tt := range []struct {
		input, sql string
		want       []warning
	}{
		{items, "select " + owner + " as is_late, 1 as flag from stdin.data.items where coalesce(list_contains(\"日本\".owner, 'web'), false) is not true group by " + owner + " having " + owner, []warning{
			{"coalesce((nested_key < nested_key), true)", "No row matches coalesce((nested_key < nested_key), true). nested_key < nested_key has 1 value: false (2 rows).", nil, ""},
			{"type.owner like '%SL%'", "No row matches type.owner like '%SL%'. type.owner has 2 values: 'slash', ''. Without regard to upper and lower case, it matches 1 row.", nil, ""},
		}},
		{steps, "select count(*) k from stdin group by coalesce(steps, steps, '2026-12-16T17:10:00'), " + late + " having " + late + " order by coalesce(steps, steps, '2026-12-16T17:10:00'), " + late, []warning{{
			"'2026-12-15' = try_cast(steps as text)", "No row matches '2026-12-15' = try_cast(steps as text). try_cast(steps as text) has 2 values: '2026-12-16 17:10:00' (3 rows), '2024-02-29 23:59:59' (1).",
			[]string{"2026-12-16 17:10:00"}, "",
		}}},
		{groupRows, "select count(*) as c from stdin group by wf = 'CI' having wf = 'CI'", []warning{{
			"wf = 'CI'", "No row matches wf = 'CI'. wf has 2 values: 'ci' (2 rows), 'lint' (2). 'ci' differs from 'CI' only in upper and lower case.", []string{"ci"}, "",
		}}},
		// The hint changes what is outside the group.
		{groupRows, "select count(*) as c from stdin group by lane, wf = 'CI' having wf = 'CI' or lane = 'redy'", []warning{{
			"wf = 'CI' or lane = 'redy'", "No row matches wf = 'CI' or lane = 'redy'. wf has 2 values: 'ci' (2 rows), 'lint' (2). lane has 2 values: 'ready' (2 rows), 'done' (1), and is NULL in 1 row. 'ci' differs from 'CI' only in upper and lower case.",
			[]string{"ci", "ready"}, "wf = 'CI' or lane = 'ready'",
		}}},
		// The group is found as the binder finds it, by its expression, whatever the
		// space in it and the case of its names.
		{groupRows, "select count(*) as c from stdin group by lane, wf = 'CI' having wf  =  'CI' or lane = 'redy'", []warning{{
			"wf  =  'CI' or lane = 'redy'", "No row matches wf  =  'CI' or lane = 'redy'. wf has 2 values: 'ci' (2 rows), 'lint' (2). lane has 2 values: 'ready' (2 rows), 'done' (1), and is NULL in 1 row. 'ci' differs from 'CI' only in upper and lower case.",
			[]string{"ci", "ready"}, "wf  =  'CI' or lane = 'ready'",
		}}},
		{groupRows, "select count(*) as c from stdin group by lane, wf = 'CI' having WF = 'CI' or lane = 'redy'", []warning{{
			"WF = 'CI' or lane = 'redy'", "No row matches WF = 'CI' or lane = 'redy'. WF has 2 values: 'ci' (2 rows), 'lint' (2). lane has 2 values: 'ready' (2 rows), 'done' (1), and is NULL in 1 row. 'ci' differs from 'CI' only in upper and lower case.",
			[]string{"ci", "ready"}, "WF = 'CI' or lane = 'ready'",
		}}},
		// Two items of a query in FROM with the same text are two groups to the
		// binder: s.k2 = 'ci' is no group of s.k = 'ci', and the hint changes it.
		{groupRows, "select count(*) as c from (select upper(wf) as k, upper(wf) as k2, lane from stdin) s group by s.k2, lane, s.k = 'ci' or lane = 'redy' having s.k2 = 'ci' or lane = 'redy'", []warning{{
			"s.k2 = 'ci' or lane = 'redy'", "No row matches s.k2 = 'ci' or lane = 'redy'. s.k2 has 2 values: 'CI' (2 rows), 'LINT' (2). lane has 2 values: 'ready' (2 rows), 'done' (1), and is NULL in 1 row. 'CI' differs from 'ci' only in upper and lower case.",
			[]string{"CI", "ready"}, "s.k2 = 'CI' or lane = 'ready'",
		}}},
		{groupRows, "select count(*) as c from stdin group by wf, wf like '%I%' having wf like '%I%'", []warning{{
			"wf like '%I%'", "No row matches wf like '%I%'. wf has 2 values: 'ci' (2 rows), 'lint' (2). Without regard to upper and lower case, it matches 4 rows.", nil, "wf ilike '%I%'",
		}}},
		{groupRows, `select count(*) as c from stdin group by upper(lane) having upper(lane) = '\N'`, []warning{{
			`upper(lane) = '\N'`, `No row matches upper(lane) = '\N'. upper(lane) has 2 values: 'READY' (2 rows), 'DONE' (1), and is NULL in 1 row. quern prints NULL as \N.`, nil, "upper(lane) is null",
		}}},
	} {
		expect(t, tt.sql, warned(t, tt.input, tt.sql, diag.NoRowsMatched), tt.want...)
	}
}

// HAVING and FILTER (WHERE …) report the groups and the rows that a NULL dropped,
// as the WHERE does.
func TestAggregated_DroppedByNull(t *testing.T) {
	for _, tt := range []struct {
		sql  string
		want []warning
	}{
		{"select lane, sum(n) from stdin group by lane having sum(n) < 2", []warning{{
			"sum(n) < 2", "HAVING dropped 1 group because of a NULL in sum(n), which makes the condition NULL and not true. It is the group where lane is NULL.",
			nil, "coalesce(sum(n), 0) < 2",
		}}},
		{"select lane, count(*) from stdin group by lane having lane <> 'done'", []warning{{
			"lane <> 'done'", "HAVING dropped 1 group because of a NULL in lane, which makes the condition NULL and not true. It is the group where lane is NULL.",
			nil, "lane is distinct from 'done'",
		}}},
		{"select wf, count(*) filter (where not ok) as failed from stdin group by wf", []warning{{
			"not ok", "FILTER dropped 2 rows because of a NULL in ok, which makes the condition NULL and not true. The first is row 3 of the input.",
			nil, "ok is not true",
		}}},
		// Without GROUP BY, the one group is that of all rows, also if no row is left.
		{"select sum(n) from stdin where wf = 'zzz' having sum(n) < 5", []warning{{
			"sum(n) < 5", "HAVING dropped 1 group because of a NULL in sum(n), which makes the condition NULL and not true. It is the group of all rows.",
			nil, "coalesce(sum(n), 0) < 5",
		}}},
		// The WHERE dropped the row first.
		{"select count(*) filter (where not ok) from stdin where wf = 'ci'", nil},
		// It would not have counted with false either.
		{"select count(*) filter (where ok) from stdin", nil},
		{"select lane, sum(n) from stdin group by lane having sum(n) > 2", nil},
	} {
		expect(t, tt.sql, warned(t, groupRows, tt.sql, diag.RowsDroppedByNull), tt.want...)
	}
}

// min and max of texts that are numbers, or dates in a form that quern does not
// read, compared texts.
func TestAggregated_ExtremeOfTexts(t *testing.T) {
	for _, tt := range []struct {
		sql  string
		want []warning
	}{
		{"select max(s) from stdin", []warning{{
			"s", "s is a text, so max(s) compared texts, character by character, and not numbers: it is '9', and as a number '100' is larger.",
			nil, "try_cast(s as double)",
		}}},
		{"select wf, min(s) from stdin group by wf", []warning{{
			"s", "s is a text, so min(s) compared texts, character by character, and not numbers: in 1 group, the group where wf = 'ci', it is '100', and as a number '9' is smaller.",
			nil, "try_cast(s as double)",
		}}},
		{"select wf, max(d) from stdin group by wf", []warning{{
			"", "d is a text, so max(d) compared texts, character by character, and not dates: in 1 group, the group where wf = 'ci', as a date, the answer can be another one. To compare them as dates, name the format: strptime(d, '…'), with a format such as '%d/%m/%Y'.",
			nil, "",
		}}},
		// As numbers the answer is the same, a text is no number, or there is one date.
		{"select max(s) from stdin where wf = 'lint'", nil},
		{"select max(wf) from stdin", nil},
		{"select max(d) from stdin where wf = 'lint'", nil},
		{"select max(try_cast(s as double)) from stdin", nil},
	} {
		expect(t, tt.sql, warned(t, groupRows, tt.sql, diag.ComparedAsText), tt.want...)
	}
}

// The hint of min and max is for every group, so it is not there if it would
// change the answer of another group: a text there is no number, which the cast
// makes NULL, or no such date, at which strptime stops. The warning stays.
func TestAggregated_ExtremeOfTexts_OtherGroups(t *testing.T) {
	const rows = `[
{"g":"a","s":"9","d":"22/12/2026"},
{"g":"a","s":"10","d":"03/01/2027"},
{"g":"b","s":"x","d":"soon"},
{"g":"b","s":"y","d":null}
]`
	const nine = "s is a text, so max(s) compared texts, character by character, and not numbers: in 1 group, the group where g = 'a', it is '9', and as a number '10' is larger."
	for _, tt := range []struct {
		sql  string
		want []warning
	}{
		{"select g, max(s) from stdin group by g", []warning{{
			"", nine + " Not every text that it reads is a number, as 'x' is not, and try_cast(s as double) makes those NULL.", nil, "",
		}}},
		// A group is called by the alias of the item that shows it.
		{"select upper(g) as big, max(s) from stdin group by big", []warning{{
			"", strings.Replace(nine, "g = 'a'", "big = 'A'", 1) + " Not every text that it reads is a number, as 'x' is not, and try_cast(s as double) makes those NULL.", nil, "",
		}}},
		{"select upper(g), max(s) from stdin group by 1", []warning{{
			"", strings.Replace(nine, "g = 'a'", "upper(g) = 'A'", 1) + " Not every text that it reads is a number, as 'x' is not, and try_cast(s as double) makes those NULL.", nil, "",
		}}},
		// The parentheses around the expression and a comment are not the alias.
		{"select (upper(g)) /* c */ as big, max(s) from stdin group by 1", []warning{{
			"", strings.Replace(nine, "g = 'a'", "big = 'A'", 1) + " Not every text that it reads is a number, as 'x' is not, and try_cast(s as double) makes those NULL.", nil, "",
		}}},
		{"select (g), max(s) from stdin group by g", []warning{{
			"", nine + " Not every text that it reads is a number, as 'x' is not, and try_cast(s as double) makes those NULL.", nil, "",
		}}},
		{"select g, max(d) from stdin group by g", []warning{{
			"", "d is a text, so max(d) compared texts, character by character, and not dates: in 1 group, the group where g = 'a', as a date, the answer can be another one. Not every text that it reads is such a date, as 'soon' is not, and strptime(d, '…') stops at those.", nil, "",
		}}},
		// FILTER and WHERE leave out the texts of the other group.
		{"select g, max(s) filter (where g = 'a') from stdin group by g", []warning{{
			"s", "s is a text, so max(s) filter (where g = 'a') compared texts, character by character, and not numbers: in 1 group, the group where g = 'a', it is '9', and as a number '10' is larger.", nil, "try_cast(s as double)",
		}}},
		{"select max(s) from stdin where g = 'a'", []warning{{
			"s", "s is a text, so max(s) compared texts, character by character, and not numbers: it is '9', and as a number '10' is larger.", nil, "try_cast(s as double)",
		}}},
	} {
		expect(t, tt.sql, warned(t, rows, tt.sql, diag.ComparedAsText), tt.want...)
	}
}

// ORDER BY ALL compares each column, and its hint writes out the keys.
func TestAggregated_OrderByAll(t *testing.T) {
	for _, tt := range []struct {
		sql  string
		want []warning
	}{
		{"select distinct wf, s from stdin where wf = 'ci' order by all", []warning{{
			"all", "s is a text, so ORDER BY ALL compared texts, character by character, and not numbers: '100' is before '9'.",
			nil, "wf, try_cast(s as double)",
		}}},
		{"select wf, s from stdin where wf = 'ci' order by all desc", []warning{{
			"all desc", "s is a text, so ORDER BY ALL compared texts, character by character, and not numbers: '9' is before '100'.",
			nil, "wf desc, try_cast(s as double) desc",
		}}},
		// A constant sorts nothing, and in ORDER BY a whole number is the number of a
		// column, so the hint leaves it out.
		{"select 2, s, 'x' from stdin where wf = 'ci' order by all", []warning{{
			"all", "s is a text, so ORDER BY ALL compared texts, character by character, and not numbers: '100' is before '9'.",
			nil, "try_cast(s as double)",
		}}},
		{"select wf, s from stdin where wf = 'lint' order by all", nil},
	} {
		expect(t, tt.sql, warned(t, groupRows, tt.sql, diag.ComparedAsText), tt.want...)
	}
}

// arg_max and arg_min skipped the row at the end, because its value is NULL.
func TestAggregated_ArgSkippedNull(t *testing.T) {
	for _, tt := range []struct {
		sql  string
		want []warning
	}{
		{"select wf, arg_max(c, t) from stdin group by wf", []warning{{
			"arg_max", "arg_max: in 2 groups, the first the group where wf = 'ci', the row with the largest t has a NULL c and was skipped; arg_max_null(c, t) keeps it.",
			nil, "arg_max_null",
		}}},
		{"select arg_max(c, t) from stdin", []warning{{
			"arg_max", "arg_max: the row with the largest t has a NULL c and was skipped; arg_max_null(c, t) keeps it.",
			nil, "arg_max_null",
		}}},
		{"select arg_max(c, t) filter (where wf = 'ci') from stdin", []warning{{
			"arg_max", "arg_max: the row with the largest t has a NULL c and was skipped; arg_max_null(c, t) filter (where wf = 'ci') keeps it.",
			nil, "arg_max_null",
		}}},
		// The row that it skipped is not at the end, has the same order, or has no
		// order; every value is NULL; or NULL counts.
		{"select arg_min(c, t) from stdin", nil},
		{"select arg_max(c, n) from stdin where wf = 'ci'", nil},
		{"select arg_max(c, t) from stdin where c is null", nil},
		{"select wf, arg_max_null(c, t) from stdin group by wf", nil},
	} {
		expect(t, tt.sql, warned(t, groupRows, tt.sql, diag.ArgSkippedNull), tt.want...)
	}
}

// Two rows of one group have the same largest order, and the first one counts.
func TestAggregated_ArgSkippedNull_Ties(t *testing.T) {
	const input = `[{"g":1,"v":null,"o":2},{"g":1,"v":"x","o":2},{"g":1,"v":"y","o":1}]`
	sql := "select arg_max(v, o) from stdin"
	expect(t, sql, warned(t, input, sql, diag.ArgSkippedNull))
}

// A key of GROUP BY that does not convert stops the query, but not below a LIMIT
// of 0, which DuckDB runs nothing below. The groups were not all made then, so no
// warning is about them: neither where the first row failed and left no group,
// nor where a later row failed and the rows after it had none.
func TestAggregated_KeyFailsBelowALimitOf0(t *testing.T) {
	const first = `[
{"k":"no","v":null,"o":2,"s":"9","f":null},
{"k":"2026-01-08","v":"x","o":1,"s":"100","f":1}
]`
	const later = `[
{"k":"2026-01-08","v":null,"o":2,"s":"9","f":null},
{"k":"2026-01-08","v":"x","o":1,"s":"100","f":1},
{"k":"no","v":"y","o":3,"s":"5","f":2}
]`
	for _, input := range []string{first, later} {
		for _, tt := range []struct {
			sql  string
			kind diag.WarningKind
		}{
			{"select arg_max(v, o) from stdin group by k::date limit 0", diag.ArgSkippedNull},
			{"select arg_min(v, o) from stdin group by k::date is null order by k::date is null limit 0", diag.ArgSkippedNull},
			{"select max(s) from stdin group by k::date limit 0", diag.ComparedAsText},
			{"select count(*) filter (where f > 0) from stdin group by k::date limit 0", diag.RowsDroppedByNull},
		} {
			expect(t, tt.sql, warned(t, input, tt.sql, tt.kind))
		}
	}
}
