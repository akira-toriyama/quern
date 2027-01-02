package fn

import (
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/value"
)

// Each Use has to be SQL that quern runs, with its words as the columns.
func TestReplacements_run(t *testing.T) {
	for word, text := range map[string]string{
		// The text is one that strptime reads with the format of its Use.
		"text": "20/12/2026", "part": "b", "prefix": "a", "suffix": "c", "pattern": "b", "separator": ",", "new": "x",
		"value": "a", "other": "b", "path": "$.a",
	} {
		callColumns[word] = callColumn{value.VarcharType, value.Varchar(text)}
		defer delete(callColumns, word)
	}
	callColumns["list"] = callColumns["tags"]
	callColumns["json"] = callColumns["o"]
	defer delete(callColumns, "list")
	defer delete(callColumns, "json")
	for _, word := range []string{"since", "until"} {
		callColumns[word] = callColumns["day"]
		defer delete(callColumns, word)
	}
	callColumns["condition"] = callColumn{value.BooleanType, value.Boolean(true)}
	defer delete(callColumns, "condition")
	for _, word := range []string{"start", "length", "ordering", "number"} {
		callColumns[word] = callColumn{value.BigIntType, value.BigInt(1)}
		defer delete(callColumns, word)
	}

	for name, r := range replacements {
		if name != strings.ToLower(name) {
			t.Errorf("%q is not in lower case, so Instead does not find it", name)
		}
		if _, ok := Builtins().Lookup(name); ok {
			t.Errorf("quern has the function %s, so it needs no replacement", name)
		}
		if strings.Contains(r.Use, "lambda ") {
			continue // a call with a lambda, which the binder runs (bind's tests)
		}
		if strings.HasPrefix(r.Use, "value is ") {
			continue // a test for NULL, which the binder runs (testdata/messages)
		}
		// ORDER is a keyword, and neither the separator of string_agg nor the
		// position of list_extract is a column.
		use := strings.NewReplacer(", order)", ", ordering)", "string_agg(value, separator)", "string_agg(value, ',')", "list_extract(list, n)", "list_extract(list, 1)").Replace(r.Use)
		if _, _, err := evalCall(t, strings.TrimPrefix(use, "not "), callColumns); err != nil {
			t.Errorf("%s: %s does not run: %v", name, r.Use, err)
		}
	}
}

func TestInstead(t *testing.T) {
	for name, want := range map[string]Replacement{
		"startswith": {Name: "startswith", Use: "starts_with(text, prefix)", Call: "starts_with($*)"},
		"StartsWith": {Name: "startswith", Use: "starts_with(text, prefix)", Call: "starts_with($*)"},
		"LCASE":      {Name: "lcase", Use: "lower(text)", DuckDB: true, Call: "lower($*)"},
		"!~*":        {Name: "!~*", Use: "not regexp_matches(text, pattern, 'i')", DuckDB: true},
		"instr":      {Name: "instr", Use: "contains(text, part)", DuckDB: true, But: "tells whether the part is there, and not where"},
	} {
		if got, ok := Instead(name); !ok || got != want {
			t.Errorf("Instead(%q) = %v, %v, want %v", name, got, ok, want)
		}
	}
	for _, name := range []string{"regexp_matches", "nothing"} {
		if got, ok := Instead(name); ok {
			t.Errorf("Instead(%q) = %v, want nothing", name, got)
		}
	}
}

func TestLacking(t *testing.T) {
	if got, ok := Lacking("NOW"); !ok || !got.DuckDB || got.What != "tell the time" {
		t.Errorf("Lacking(NOW) = %v, %v", got, ok)
	}
	for name := range lacks {
		if name != strings.ToLower(name) {
			t.Errorf("%q is not in lower case, so Lacking does not find it", name)
		}
		if _, ok := Builtins().Lookup(name); ok {
			t.Errorf("quern has the function %s", name)
		}
		if _, ok := Instead(name); ok {
			t.Errorf("%s has a replacement too", name)
		}
	}
	if got, ok := Lacking("lower"); ok {
		t.Errorf("Lacking(lower) = %v, want nothing", got)
	}
}

func TestLack_For(t *testing.T) {
	for name, l := range lacks {
		if text := l.For(""); strings.ContainsAny(text, "{}") {
			t.Errorf("the advice for %s keeps a brace: %s", name, text)
		}
	}
	add, _ := Lacking("date_add")
	if got, want := add.For("meta.at"), "date_diff('day', meta.at, '2026-12-31') counts"; !strings.HasPrefix(got, want) {
		t.Errorf("For(meta.at) = %s, want it to start with %s", got, want)
	}
	if got, want := add.For(""), "date_diff('day', due, '2026-12-31') counts"; !strings.HasPrefix(got, want) {
		t.Errorf("For() = %s, want it to start with %s", got, want)
	}
}
