package fn

import "strings"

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
}

// replacements is the only list of such names. One line is for one name. The
// spelling mistakes of a name are not here: the binder finds the names of the
// Table that are close to one.
var replacements = byName(
	// Texts, under the other names that DuckDB has for a function.
	Replacement{"char_length", "length(text)", true},
	Replacement{"character_length", "length(text)", true},
	Replacement{"lcase", "lower(text)", true},
	Replacement{"prefix", "starts_with(text, prefix)", true},
	Replacement{"split", "string_split(text, separator)", true},
	Replacement{"str_split", "string_split(text, separator)", true},
	Replacement{"string_to_array", "string_split(text, separator)", true},
	Replacement{"suffix", "ends_with(text, suffix)", true},
	Replacement{"ucase", "upper(text)", true},
	Replacement{"^@", "starts_with(text, prefix)", true},

	// Texts, in DuckDB with another result: the place of the part.
	Replacement{"instr", "contains(text, part)", true},
	Replacement{"position", "contains(text, part)", true},
	Replacement{"strpos", "contains(text, part)", true},

	// Texts, in jq and in other dialects.
	Replacement{"ascii_downcase", "lower(text)", false},
	Replacement{"ascii_upcase", "upper(text)", false},
	Replacement{"btrim", "trim(text)", false},
	Replacement{"charindex", "contains(text, part)", false},
	Replacement{"endswith", "ends_with(text, suffix)", false},
	Replacement{"join", "concat_ws(separator, list)", false},
	Replacement{"list_to_string", "concat_ws(separator, list)", false},
	Replacement{"locate", "contains(text, part)", false},
	Replacement{"mid", "substring(text, start, length)", false},
	Replacement{"startswith", "starts_with(text, prefix)", false},
	Replacement{"to_lower", "lower(text)", false},
	Replacement{"to_upper", "upper(text)", false},
	Replacement{"tolower", "lower(text)", false},
	Replacement{"toupper", "upper(text)", false},

	// Lists, under the other names that DuckDB has, and the place of an element.
	Replacement{"array_distinct", "list_distinct(list)", true},
	Replacement{"array_contains", "list_contains(list, value)", true},
	Replacement{"array_has", "list_contains(list, value)", true},
	Replacement{"array_indexof", "list_contains(list, value)", true},
	Replacement{"array_position", "list_contains(list, value)", true},
	Replacement{"array_reverse_sort", "list_sort(list, 'desc')", true},
	Replacement{"array_sort", "list_sort(list)", true},
	Replacement{"array_unique", "len(list_distinct(list))", true},
	Replacement{"list_has", "list_contains(list, value)", true},
	Replacement{"list_indexof", "list_contains(list, value)", true},
	Replacement{"list_position", "list_contains(list, value)", true},
	Replacement{"list_reverse_sort", "list_sort(list, 'desc')", true},
	Replacement{"list_unique", "len(list_distinct(list))", true},
	Replacement{"unique", "list_distinct(list)", false},

	// JSON, under another name in DuckDB, in jq and in PostgreSQL.
	Replacement{"json_extract_path_text", "json_extract_string(json, path)", true},
	Replacement{"json_object_keys", "json_keys(json)", false},
	Replacement{"json_typeof", "json_type(json)", false},
	Replacement{"jsonb_object_keys", "json_keys(json)", false},
	Replacement{"jsonb_typeof", "json_type(json)", false},
	Replacement{"keys", "json_keys(json)", false},

	// Regular expressions. In DuckDB 2.0.1 a part that matches is enough for ~, as
	// in PostgreSQL.
	Replacement{"regexp_full_match", "regexp_matches(text, '^(?:pattern)$')", true},
	Replacement{"~", "regexp_matches(text, pattern)", true},
	Replacement{"!~", "not regexp_matches(text, pattern)", true},
	Replacement{"~*", "regexp_matches(text, pattern, 'i')", true},
	Replacement{"!~*", "not regexp_matches(text, pattern, 'i')", true},
	Replacement{"capture", "regexp_extract(text, pattern, 1)", false},
	Replacement{"gsub", "regexp_replace(text, pattern, new, 'g')", false},
	Replacement{"match", "regexp_matches(text, pattern)", false},
	Replacement{"regexp", "regexp_matches(text, pattern)", false},
	Replacement{"regexp_contains", "regexp_matches(text, pattern)", false},
	Replacement{"regexp_like", "regexp_matches(text, pattern)", false},
	Replacement{"regexp_substr", "regexp_extract(text, pattern)", false},
	Replacement{"rlike", "regexp_matches(text, pattern)", false},
	Replacement{"sub", "regexp_replace(text, pattern, new)", false},
	Replacement{"test", "regexp_matches(text, pattern)", false},
)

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
