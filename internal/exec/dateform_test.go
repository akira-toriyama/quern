package exec

import (
	"slices"
	"testing"
)

func TestFormatLike(t *testing.T) {
	for _, c := range []struct {
		name  string
		texts []string
		want  string // "" for none
	}{
		{"a year of two digits", []string{"26-12-16"}, "%y-%m-%d"},
		{"a year of two digits, last", []string{"1/2/26"}, "%d/%m/%y"},
		{"the day first", []string{"16/12/2026"}, "%d/%m/%Y"},
		{"the month first, as another text shows", []string{"01/02/2026", "12/13/2026"}, "%m/%d/%Y"},
		{"the day first, as another text shows", []string{"01/02/2026", "13/12/2026"}, "%d/%m/%Y"},
		{"the year first, with slashes", []string{"2026/12/16"}, "%Y/%m/%d"},
		{"dots and a time", []string{"16.12.2026 10:30"}, "%d.%m.%Y %H:%M"},
		{"a T, seconds and their fraction", []string{"16-12-2026T10:30:00.123"}, "%d-%m-%YT%H:%M:%S.%f"},
		{"a comma before the time", []string{"22/12/2026, 10:30:15"}, "%d/%m/%Y, %H:%M:%S"},
		{"PM", []string{"12/22/2026 10:30 PM"}, "%m/%d/%Y %I:%M %p"},
		{"white space in front", []string{" 22/12/2026"}, "%d/%m/%Y"},
		{"texts without a digit first", []string{"TBD", "", "26-12-16"}, "%y-%m-%d"},

		{"a month in words", []string{"16 Dec 2026"}, ""},
		{"no month 13 and no day 45", []string{"2026-13-45"}, ""},
		{"a text behind the date", []string{"2026-12-16-a"}, ""},
		{"a zone behind the time", []string{"16/12/2026 10:30Z"}, ""},
		{"two separators", []string{"16/12-2026"}, ""},
		{"a number of 3 digits", []string{"16/12/202"}, ""},
		{"no digit", []string{"TBD"}, ""},
		{"no text", nil, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, ok := formatLike(slices.Values(c.texts))
			if ok != (c.want != "") || got != c.want {
				t.Errorf("formatLike(%q) = %q, %v, want %q", c.texts, got, ok, c.want)
			}
		})
	}
}

// The first text decides the form, and no more than maxTextsOfFormat texts count.
func TestFormatLike_Many(t *testing.T) {
	texts := []string{"01/02/2026"}
	for range maxTextsOfFormat {
		texts = append(texts, "02/01/2026")
	}
	texts = append(texts, "12/13/2026", "12/14/2026")
	if got, _ := formatLike(slices.Values(texts)); got != "%d/%m/%Y" {
		t.Errorf("formatLike = %q, want %%d/%%m/%%Y: the texts after the first %d do not count", got, maxTextsOfFormat)
	}
}
