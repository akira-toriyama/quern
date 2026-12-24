package hint

import (
	"slices"
	"testing"
	"unicode/utf8"
)

func TestValues(t *testing.T) {
	lanes := []string{"done", "ready", "backlog", "in-progress", "review"}
	for _, tt := range []struct {
		name, written string
		values, want  []string
	}{
		{"a misspelling", "redy", lanes, []string{"ready"}},
		{"another separator", "in_progress", lanes, []string{"in-progress"}},
		{"another case", "DONE", lanes, []string{"done"}},
		{"nothing close", "todo", lanes, nil},
		{"a few letters in common", "read", []string{"red", "dear", "write"}, []string{"red"}},
		{"the best first", "ready", []string{"already", "Ready ", "readily"}, []string{"Ready ", "readily", "already"}},
		{"equally close ones in their order", "ready", []string{"READY", "Ready", "reAdy"}, []string{"READY", "Ready", "reAdy"}},
		{"at most five", "a1", []string{"a10", "a11", "a12", "a13", "a14", "a15"}, []string{"a10", "a11", "a12", "a13", "a14"}},
		{"not the value itself", "ready", []string{"ready"}, nil},
		{"no values", "ready", nil, nil},
		{"an empty text", "", lanes, nil},
		// Their bytes are close, and their characters are not.
		{"other kana", "あした", []string{"おとな", "あしあと"}, []string{"あしあと"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := Values(tt.values, tt.written); !slices.Equal(got, tt.want) {
				t.Errorf("Values(%q, %q) = %q, want %q", tt.values, tt.written, got, tt.want)
			}
		})
	}
}

func TestDifference(t *testing.T) {
	for _, tt := range []struct{ written, value, want string }{
		{"ready", "Ready", "upper and lower case"},
		{"École", "éCOLE", "upper and lower case"},
		{"ready", "ready ", "a space at the end"},
		{"ready ", "ready", "a space at the end"},
		{"ready", "\tready", "a tab at the start"},
		{"ready", "ready\r\n", "a line break at the end"},
		{"ready", "ready\u00a0", "U+00A0 at the end"},
		{"in progress", "in\u00a0progress", "U+00A0 in place of a space"},
		{"in progress", "in\u3000progress", "U+3000 in place of a space"},
		{"ready", "rea\u200bdy", "U+200B, which does not show"},
		{"ready", "\ufeffready", "U+FEFF, which does not show"},
		{"caf\u00e9", "cafe\u0301", "its Unicode form (NFC or NFD)"},
		{"cafe\u0301", "caf\u00e9", "its Unicode form (NFC or NFD)"},
		{"\u304c", "\u304b\u3099", "its Unicode form (NFC or NFD)"},
		{"\u1ec7", "e\u0323\u0302", "its Unicode form (NFC or NFD)"},
		{"\ud55c\uac00", "\u1112\u1161\u11ab\u1100\u1161", "its Unicode form (NFC or NFD)"},
		{"in progress", "In\u00a0progress ", "U+00A0 in place of a space, and in a space at the end, and in upper and lower case"},

		{"ready", "ready", ""},
		{"ready", "read", ""},
		{"caf\u00e9", "cafe\u0300", ""}, // another accent
		{"cafe", "caf\u00e9", ""},
		{"ready", "", ""},
	} {
		if got := Difference(tt.written, tt.value); got != tt.want {
			t.Errorf("Difference(%q, %q) = %q, want %q", tt.written, tt.value, got, tt.want)
		}
	}
}

func TestPattern(t *testing.T) {
	for _, tt := range []struct {
		value, want string
		ok          bool
	}{
		{"in\u00a0progress", "in_progress", true},
		{"rea\u200bdy", "rea_dy", true},
		{"cafe\u0301", "cafe_", true},
		{"ready ", "ready ", false},
		{"caf\u00e9 が", "caf\u00e9 が", false},
		{"a\\\u00a0b", `a\_b`, false},
	} {
		if got, ok := Pattern(tt.value); got != tt.want || ok != tt.ok {
			t.Errorf("Pattern(%q) = %q, %t, want %q, %t", tt.value, got, ok, tt.want, tt.ok)
		}
	}
}

// Two texts look the same exactly when there is something to say about them.
func FuzzDifference(f *testing.F) {
	f.Add("ready", "Ready ")
	f.Add("İ", "i\u0307")
	f.Add("\u1ec7", "e\u0302\u0323")
	f.Add("ß", "ẞ")
	f.Fuzz(func(t *testing.T, a, b string) {
		if !utf8.ValidString(a) || !utf8.ValidString(b) {
			return
		}
		got := Difference(a, b)
		if want := a != b && looks(a) == looks(b); (got != "") != want {
			t.Errorf("Difference(%q, %q) = %q, and the two look the same: %t", a, b, got, want)
		}
		if near := Values([]string{b}, a); got != "" && looks(a) != "" && !slices.Equal(near, []string{b}) {
			t.Errorf("Values([%q], %q) = %q, though the two look the same", b, a, near)
		}
	})
}
