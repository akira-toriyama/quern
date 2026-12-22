package oracle

import "testing"

func TestZone(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{name: "one offset", input: `[{"t":"2026-12-16T17:10:00+09:00"},{"t":"2026-12-16 08:10:00.5+09"},{"t":null}]`, want: "GMT+09:00"},
		{name: "an offset with minutes", input: `[{"t":"2026-12-16T17:10-0330"}]`, want: "GMT-03:30"},
		{name: "two spellings of UTC", input: `[{"t":"2026-12-16T17:10:00Z"},{"t":"2026-12-16T17:10:00+00:00"}]`, want: "UTC"},
		{name: "several offsets", input: `[{"t":"2026-12-16T17:10:00+09:00"},{"t":"2026-12-16T17:10:00Z"}]`, want: "UTC"},
		{name: "a time without an offset", input: `[{"t":"2026-12-16T17:10:00"},{"t":"2026-12-16"}]`, want: "UTC"},
		{name: "a time inside a text", input: `[{"t":"since 2026-12-16T17:10:00+09:00"}]`, want: "UTC"},
		{name: "nested", input: `{"a":{"b":["2026-12-16T17:10:00+09:00"]}}`, want: "GMT+09:00"},
		{name: "newline-delimited", input: "{\"t\":\"2026-12-16T17:10:00+09:00\"}\n{\"t\":\"2026-12-17T17:10:00+09:00\"}\n", want: "GMT+09:00"},
		{name: "no input", input: "", want: "UTC"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Zone([]byte(c.input)); got != c.want {
				t.Errorf("Zone = %q, want %q", got, c.want)
			}
		})
	}
}
