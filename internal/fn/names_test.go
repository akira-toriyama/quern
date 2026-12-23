package fn

import (
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/value"
)

// Each Use has to be SQL that quern runs, with its words as the columns.
func TestReplacements_run(t *testing.T) {
	for word, text := range map[string]string{
		"text": "abc", "part": "b", "prefix": "a", "suffix": "c", "pattern": "b", "separator": ",", "new": "x",
		"value": "a", "path": "$.a",
	} {
		callColumns[word] = callColumn{value.VarcharType, value.Varchar(text)}
		defer delete(callColumns, word)
	}
	callColumns["list"] = callColumns["tags"]
	callColumns["json"] = callColumns["o"]
	defer delete(callColumns, "list")
	defer delete(callColumns, "json")
	for _, word := range []string{"start", "length"} {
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
		if _, _, err := runCall(t, strings.TrimPrefix(r.Use, "not ")); err != nil {
			t.Errorf("%s: %s does not run: %v", name, r.Use, err)
		}
	}
}

func TestInstead(t *testing.T) {
	for name, want := range map[string]Replacement{
		"startswith": {"startswith", "starts_with(text, prefix)", false},
		"StartsWith": {"startswith", "starts_with(text, prefix)", false},
		"LCASE":      {"lcase", "lower(text)", true},
		"!~*":        {"!~*", "not regexp_matches(text, pattern, 'i')", true},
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
