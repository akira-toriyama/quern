package fn

import (
	"strings"

	"github.com/akira-toriyama/quern/internal/diag"
)

// Replacement is SQL that quern runs in place of a function or an operator that
// it does not have.
type Replacement struct {
	// Name is the function or the operator as a query has it, in lower case.
	Name string
	// Use is the SQL. Its words text, pattern and so on stand for the arguments,
	// and their order may be another than that of Name.
	Use string
	// DuckDB says that DuckDB has Name. A query with it is not wrong, so the error
	// is unsupported-syntax, and not function-not-found.
	DuckDB bool
	// Call is Use with the arguments of a call of Name: $1 is the first of them,
	// and $* is all of them as they are written. It is "" where the arguments of
	// Name are not known, and where Use gives another result than Name gives in
	// DuckDB. The binder makes the hint of it.
	Call string
	// But says how the result of Use differs from that of Name, after "which". It
	// is "" where the two are the same.
	But string
}

// replacements is the only list of such names. One line is for one name. The
// spelling mistakes of a name are not here: the binder finds the names of the
// Table that are close to one.
var replacements = byName(
	// The first value that is not NULL.
	renamed("ifnull", "coalesce(value, other)", true),
	renamed("nvl", "coalesce(value, other)", false),

	// Texts, under the other names that DuckDB has for a function.
	renamed("char_length", "length(text)", true),
	renamed("character_length", "length(text)", true),
	renamed("lcase", "lower(text)", true),
	renamed("prefix", "starts_with(text, prefix)", true),
	renamed("split", "string_split(text, separator)", true),
	renamed("str_split", "string_split(text, separator)", true),
	renamed("string_to_array", "string_split(text, separator)", true),
	renamed("suffix", "ends_with(text, suffix)", true),
	renamed("ucase", "upper(text)", true),
	renamed("^@", "starts_with(text, prefix)", true),

	// Texts, in DuckDB with another result: the place of the part, and the bytes.
	other("instr", "contains(text, part)", true, "tells whether the part is there, and not where"),
	other("position", "contains(text, part)", true, "tells whether the part is there, and not where"),
	other("strpos", "contains(text, part)", true, "tells whether the part is there, and not where"),
	other("strlen", "length(text)", true, "counts the characters, and strlen counts the bytes"),

	// Texts, in jq and in other dialects.
	renamed("ascii_downcase", "lower(text)", false),
	renamed("ascii_upcase", "upper(text)", false),
	renamed("btrim", "trim(text)", false),
	other("charindex", "contains(text, part)", false, "tells whether the part is there, and not where"),
	renamed("endswith", "ends_with(text, suffix)", false),
	other("join", "concat_ws(separator, list)", false, "takes the separator first"),
	other("list_to_string", "concat_ws(separator, list)", false, "takes the separator first"),
	other("locate", "contains(text, part)", false, "tells whether the part is there, and not where"),
	renamed("mid", "substring(text, start, length)", false),
	renamed("startswith", "starts_with(text, prefix)", false),
	renamed("to_lower", "lower(text)", false),
	renamed("to_upper", "upper(text)", false),
	renamed("tolower", "lower(text)", false),
	renamed("toupper", "upper(text)", false),

	// Lists, under the other names that DuckDB has, and the place of an element.
	renamed("array_distinct", "list_distinct(list)", true),
	renamed("array_contains", "list_contains(list, value)", true),
	renamed("array_has", "list_contains(list, value)", true),
	other("array_indexof", "list_contains(list, value)", true, "tells whether the value is there, and not where"),
	renamed("array_length", "len(list)", true),
	other("array_position", "list_contains(list, value)", true, "tells whether the value is there, and not where"),
	Replacement{Name: "array_reverse_sort", Use: "list_sort(list, 'desc')", DuckDB: true, Call: "list_sort($1, 'desc')"},
	renamed("array_sort", "list_sort(list)", true),
	Replacement{Name: "array_unique", Use: "len(list_distinct(list))", DuckDB: true, Call: "len(list_distinct($1))"},
	other("list_count", "len(list)", true, "counts the elements that are NULL too"),
	renamed("list_has", "list_contains(list, value)", true),
	other("list_indexof", "list_contains(list, value)", true, "tells whether the value is there, and not where"),
	other("list_position", "list_contains(list, value)", true, "tells whether the value is there, and not where"),
	Replacement{Name: "list_reverse_sort", Use: "list_sort(list, 'desc')", DuckDB: true, Call: "list_sort($1, 'desc')"},
	Replacement{Name: "list_unique", Use: "len(list_distinct(list))", DuckDB: true, Call: "len(list_distinct($1))"},
	Replacement{Name: "array_extract", Use: "list[n]", DuckDB: true, Call: "$1[$2]"},
	Replacement{Name: "list_element", Use: "list[n]", DuckDB: true, Call: "$1[$2]"},
	Replacement{Name: "list_extract", Use: "list[n]", DuckDB: true, Call: "$1[$2]"},
	other("json_array_length", "len(list)", true, "counts the elements of a list, and takes no path"),

	// JSON, under another name in DuckDB, in jq and in PostgreSQL.
	renamed("json_extract_path_text", "json_extract_string(json, path)", true),
	other("json_extract", "json_extract_string(json, path)", true, "gives a text, without the quotes of JSON. meta.owner reads the key of an object as the value that it is"),
	other("json_extract_path", "json_extract_string(json, path)", true, "gives a text, without the quotes of JSON. meta.owner reads the key of an object as the value that it is"),
	other("json_value", "json_extract_string(json, path)", true, "gives a text, without the quotes of JSON"),
	renamed("json_object_keys", "json_keys(json)", false),
	renamed("json_typeof", "json_type(json)", false),
	renamed("jsonb_object_keys", "json_keys(json)", false),
	renamed("jsonb_typeof", "json_type(json)", false),
	renamed("keys", "json_keys(json)", false),
	other("typeof", "json_type(json)", true, "gives the type that the value has in JSON, such as VARCHAR or OBJECT, and not the type of a column"),
	other("pg_typeof", "json_type(json)", true, "gives the type that the value has in JSON, such as VARCHAR or OBJECT, and not the type of a column"),

	// Regular expressions. In DuckDB 2.0.1 a part that matches is enough for ~, as
	// in PostgreSQL.
	other("regexp_full_match", "regexp_matches(text, '^(?:pattern)$')", true, "matches the whole text because of the ^ and the $ around the pattern"),
	renamed("~", "regexp_matches(text, pattern)", true),
	Replacement{Name: "!~", Use: "not regexp_matches(text, pattern)", DuckDB: true},
	Replacement{Name: "~*", Use: "regexp_matches(text, pattern, 'i')", DuckDB: true},
	Replacement{Name: "!~*", Use: "not regexp_matches(text, pattern, 'i')", DuckDB: true},
	Replacement{Name: "capture", Use: "regexp_extract(text, pattern, 1)", Call: "regexp_extract($1, $2, 1)"},
	Replacement{Name: "gsub", Use: "regexp_replace(text, pattern, new, 'g')", Call: "regexp_replace($1, $2, $3, 'g')"},
	renamed("match", "regexp_matches(text, pattern)", false),
	renamed("regexp", "regexp_matches(text, pattern)", false),
	renamed("regexp_contains", "regexp_matches(text, pattern)", false),
	renamed("regexp_like", "regexp_matches(text, pattern)", false),
	renamed("regexp_substr", "regexp_extract(text, pattern)", false),
	renamed("rlike", "regexp_matches(text, pattern)", false),
	renamed("sub", "regexp_replace(text, pattern, new)", false),
	renamed("test", "regexp_matches(text, pattern)", false),

	// Dates. The letters of a format differ from one dialect to the next, so no
	// call is rewritten.
	other("date_parse", "strptime(text, '%d/%m/%Y')", false, "reads a date by a format, and text::date reads YYYY-MM-DD"),
	other("parse_date", "strptime(text, '%d/%m/%Y')", false, "reads a date by a format, and text::date reads YYYY-MM-DD"),
	other("str_to_date", "strptime(text, '%d/%m/%Y')", false, "reads a date by a format, and text::date reads YYYY-MM-DD"),
	other("to_date", "strptime(text, '%d/%m/%Y')", false, "reads a date by a format, and text::date reads YYYY-MM-DD"),
	other("to_timestamp", "strptime(text, '%d/%m/%Y')", true, "reads a time by a format, and text::timestamp reads YYYY-MM-DD hh:mm:ss"),
)

// renamed is a function that Use has under another name, with the same arguments
// and the same result.
func renamed(name, use string, duckDB bool) Replacement {
	to, _, _ := strings.Cut(use, "(")
	return Replacement{Name: name, Use: use, DuckDB: duckDB, Call: to + "($*)"}
}

// other is a function that Use comes near to. but says what Use does.
func other(name, use string, duckDB bool, but string) Replacement {
	return Replacement{Name: name, Use: use, DuckDB: duckDB, But: but}
}

func byName(list ...Replacement) map[string]Replacement {
	m := make(map[string]Replacement, len(list))
	for _, r := range list {
		m[r.Name] = r
	}
	return m
}

// Instead returns what to write in place of name, without regard to case. It
// reports false for a name that it does not know, and for a function that quern
// has.
func Instead(name string) (Replacement, bool) {
	r, ok := replacements[strings.ToLower(name)]
	return r, ok
}

// Lack is a function that nothing in quern stands in for.
type Lack struct {
	// What completes "quern cannot": what the function does.
	What string
	// Instead says what to do. A name in braces, as in {due}::date, is an example
	// that stands for an argument of the call: For puts the argument there.
	Instead string
	// DuckDB says that DuckDB has the function, as in Replacement.
	DuckDB bool
}

// What to do instead, for more than one function.
const (
	noChoice  = "coalesce(a, b) puts b in place of a NULL. For any other choice, " + diag.Elsewhere
	noClock   = "write the day itself, as in due < '2026-12-31'"
	noPart    = "left({due}::varchar, 4) is the year of a date as a text, and " + compared
	noMonth   = "substring({due}::varchar, 6, 2) is the month of a date as a text, and " + compared
	noDay     = "substring({due}::varchar, 9, 2) is the day of a date as a text, and " + compared
	compared  = "{due} >= '2026-01-01' compares without taking it apart. For the rest, " + diag.Elsewhere
	noJSON    = "print the values as columns, or use jq to build JSON"
	oneValue  = "compute one value from many rows"
	noCount   = `the line "rows:" on stderr has the number of rows that a query finds, as "rows: 3 (read 10)"`
	noExtreme = "order by {n} limit 1 puts the row with the smallest {n} first, and order by {n} desc limit 1 the one with the largest. For the value alone, " + diag.Elsewhere
)

// lacks has the functions that a query is most likely to call and that quern has
// nothing for. Any other function of DuckDB gets the same answer without a word
// about what it does.
var lacks = map[string]Lack{
	"if": {"choose between values", noChoice, true}, "iif": {"choose between values", noChoice, false},

	"now": {"tell the time", noClock, true}, "today": {"tell the time", noClock, true},
	"get_current_timestamp": {"tell the time", noClock, true}, "transaction_timestamp": {"tell the time", noClock, true},
	"current_localtimestamp": {"tell the time", noClock, true}, "get_current_time": {"tell the time", noClock, true},
	"getdate": {"tell the time", noClock, false}, "sysdate": {"tell the time", noClock, false},

	"year": {"take a part out of a date", noPart, true}, "month": {"take a part out of a date", noMonth, true},
	"day": {"take a part out of a date", noDay, true}, "hour": {"take a part out of a date", noPart, true},
	"minute": {"take a part out of a date", noPart, true}, "second": {"take a part out of a date", noPart, true},
	"date_part": {"take a part out of a date", noPart, true}, "datepart": {"take a part out of a date", noPart, true},
	"dayofweek": {"take a part out of a date", noPart, true}, "weekday": {"take a part out of a date", noPart, true},
	"dayofmonth": {"take a part out of a date", noDay, true}, "dayofyear": {"take a part out of a date", noPart, true},
	"week": {"take a part out of a date", noPart, true}, "quarter": {"take a part out of a date", noPart, true},
	"epoch": {"take a part out of a date", noPart, true}, "epoch_ms": {"take a part out of a date", noPart, true},
	"date_trunc": {"cut a time to a unit", "{updated}::date cuts it to the day. For any other unit, " + diag.Elsewhere, true},
	"datetrunc":  {"cut a time to a unit", "{updated}::date cuts it to the day. For any other unit, " + diag.Elsewhere, true},
	"strftime":   {"write a time in a format", "left({updated}::varchar, 10) is its day as a text. For any other format, " + diag.Elsewhere, true},
	"date_diff":  {"calculate with dates", "compare with the day itself, as in due < '2026-12-31'. For a length of time, " + diag.Elsewhere, true},
	"datediff":   {"calculate with dates", "compare with the day itself, as in due < '2026-12-31'. For a length of time, " + diag.Elsewhere, true},
	"date_add":   {"calculate with dates", "compare with the day itself, as in due < '2026-12-31'. For a length of time, " + diag.Elsewhere, true},
	"date_sub":   {"calculate with dates", "compare with the day itself, as in due < '2026-12-31'. For a length of time, " + diag.Elsewhere, true},
	"age":        {"calculate with dates", "compare with the day itself, as in due < '2026-12-31'. For a length of time, " + diag.Elsewhere, true},

	"to_json": {"build JSON", noJSON, true}, "json": {"build JSON", noJSON, true}, "json_object": {"build JSON", noJSON, true},
	"json_array": {"build JSON", noJSON, true}, "json_group_array": {"build JSON", noJSON, true}, "json_group_object": {"build JSON", noJSON, true},
	"struct_pack": {"build JSON", noJSON, true}, "json_build_object": {"build JSON", noJSON, false},

	"count":    {oneValue, noCount + ". where {a} is not null finds the rows that count({a}) counts", true},
	"count_if": {oneValue, noCount, true},
	"min":      {oneValue, noExtreme, true}, "max": {oneValue, noExtreme, true},
	"arg_min": {oneValue, noExtreme, true}, "arg_max": {oneValue, noExtreme, true}, "min_by": {oneValue, noExtreme, true}, "max_by": {oneValue, noExtreme, true},
	"sum": {oneValue, diag.Elsewhere, true}, "avg": {oneValue, diag.Elsewhere, true}, "mean": {oneValue, diag.Elsewhere, true},
	"median": {oneValue, diag.Elsewhere, true}, "any_value": {oneValue, diag.Elsewhere, true}, "first": {oneValue, diag.Elsewhere, true},
	"last": {oneValue, diag.Elsewhere, true}, "list": {oneValue, diag.Elsewhere, true}, "array_agg": {oneValue, diag.Elsewhere, true},
	"string_agg": {oneValue, diag.Elsewhere, true}, "group_concat": {oneValue, diag.Elsewhere, true}, "listagg": {oneValue, diag.Elsewhere, true},
	"bool_and": {oneValue, diag.Elsewhere, true}, "bool_or": {oneValue, diag.Elsewhere, true},

	"round": {"calculate", diag.Elsewhere, true}, "abs": {"calculate", diag.Elsewhere, true}, "floor": {"calculate", diag.Elsewhere, true},
	"ceil": {"calculate", diag.Elsewhere, true}, "ceiling": {"calculate", diag.Elsewhere, true}, "trunc": {"calculate", diag.Elsewhere, true},
	"sqrt": {"calculate", diag.Elsewhere, true}, "pow": {"calculate", diag.Elsewhere, true}, "power": {"calculate", diag.Elsewhere, true},
	"mod": {"calculate", diag.Elsewhere, true}, "sign": {"calculate", diag.Elsewhere, true}, "greatest": {"calculate", diag.Elsewhere, true},
	"least": {"calculate", diag.Elsewhere, true}, "add": {"calculate", diag.Elsewhere, true}, "subtract": {"calculate", diag.Elsewhere, true},
	"multiply": {"calculate", diag.Elsewhere, true}, "divide": {"calculate", diag.Elsewhere, true},
}

// Lacking returns why quern has no function called name, without regard to case.
// It reports false for a name that it does not know.
func Lacking(name string) (Lack, bool) {
	l, ok := lacks[strings.ToLower(name)]
	return l, ok
}

// For returns Instead with arg, an argument as the query has it, in the place of
// each example. With "" the examples stay, without their braces.
func (l Lack) For(arg string) string {
	var b strings.Builder
	rest := l.Instead
	for {
		before, after, found := strings.Cut(rest, "{")
		example, tail, closed := strings.Cut(after, "}")
		if !found || !closed {
			b.WriteString(rest)
			return b.String()
		}
		b.WriteString(before)
		if arg == "" {
			b.WriteString(example)
		} else {
			b.WriteString(arg)
		}
		rest = tail
	}
}

// LackingArg returns the index of the argument that the advice for the function
// name is about: the first one, or the second one where a unit or the value to
// return goes first, as in date_trunc('day', updated) and arg_max(id, n).
func LackingArg(name string) int {
	switch strings.ToLower(name) {
	case "date_part", "datepart", "date_trunc", "datetrunc", "arg_min", "arg_max", "min_by", "max_by":
		return 1
	}
	return 0
}
