package fn

import (
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
)

// nullCases are calls with an argument that is NULL before any row is read: NULL,
// or a cast of it. DuckDB makes most of them NULL before it reads the other
// constants (nullCall), so a constant that would stop the call does not. The
// functions that read their constants all the same stop where DuckDB stops.
var nullCases = []callCase{
	// A text that is no number.
	{sql: "split_part(null::varchar, ',', 'x')", want: `null`},
	{sql: "split_part(s, null, 'x')", want: `null`},
	// D-005.
	{sql: "split_part(null::varchar, ',', 0)", want: `null`},
	{sql: "substring(null, 0, 1)", want: `null`},
	{sql: "substr(s, 0, null::bigint)", want: `null`},
	{sql: "length(null::varchar)", want: `null`},
	{sql: "contains(null::varchar, 'a')", want: `null`},
	// D-030. DuckDB reads the pattern, the options and the number of the group
	// all the same.
	{sql: "regexp_extract(null::varchar, '(a)', 2)", want: `null`},
	{sql: "regexp_extract(null, '(a)', 2, 'i')", want: `null`},
	{sql: "regexp_extract(s, null, 1, 'm')", want: `null`},
	{sql: "regexp_matches(null::varchar, 'a', 'm')", want: `null`},
	{sql: "regexp_replace(s, 'a', null, 'n')", want: `null`},
	{sql: "regexp_extract(null, '(a)', 10)", fails: diag.SQLSyntax},
	{sql: "regexp_matches(null::varchar, '(')", fails: diag.SQLSyntax},
	{sql: "regexp_matches(null::varchar, 'a', 'z')", fails: diag.SQLSyntax},
	// A part that a DATE lacks. A TIME has no form of year.
	{sql: "timezone_hour(null::date)", want: `null`},
	{sql: "timezone(null::date)", want: `null`},
	{sql: "year(null::time)", fails: diag.TypeMismatch},
	{sql: "date_diff('foo', day, null::date)", want: `null`},
	// A format from a column that is null in every row (D-010).
	{sql: "strftime(day, none)", want: `null`},
	{sql: "strftime(none, day)", want: `null`},
	// D-034. DuckDB reads the format all the same.
	{sql: "strptime(null::varchar, '%Y-%M-%d')", want: `null`},
	{sql: "try_strptime(null, '%d/%M/%Y')", want: `null`},
	// quern cannot make a time from milliseconds, and the time of NULL is NULL.
	{sql: "epoch_ms(null::bigint)", want: `null`},
	// An order or a separator that the query has to write. A list of no type
	// gives a NULL of no type.
	{sql: "list_sort(nums, null::varchar)", want: `null`},
	{sql: "list_sort(nums, 'desc', null::varchar)", want: `null`},
	{sql: "list_sort(null, 'foo')", want: `null`},
	{sql: "list_sort(nums, null, 'foo')", want: `null`},
	{sql: "array_to_string(tags, null::varchar)", want: `"a,b"`},
	{sql: "array_to_string(null::varchar, ',')", want: `null`},
	// D-032, a path that is not valid, and one that would find several values.
	{sql: "json_extract_string(null::varchar, 'a.b')", want: `null`},
	{sql: "json_type(null, '$[')", want: `null`},
	{sql: "json_keys(null::varchar, '$.*')", want: `null`},
}

func TestNullCases(t *testing.T) { runCallCases(t, nullCases) }
