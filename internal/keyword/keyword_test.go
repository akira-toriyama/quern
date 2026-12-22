package keyword

import "testing"

// The expected classes are those of duckdb_keywords() in DuckDB 2.0.1.
func TestLookup(t *testing.T) {
	cases := []struct {
		word string
		want Class
	}{
		{word: "select", want: Reserved},
		{word: "SELECT", want: Reserved},
		{word: "at", want: TypeFunction},
		{word: "position", want: ColumnName},
		{word: "text", want: Unreserved},
		{word: "struct", want: ColumnName | TypeFunction},
		{word: "lane", want: 0},
		{word: "", want: 0},
	}
	for _, c := range cases {
		t.Run(c.word, func(t *testing.T) {
			if got := Lookup(c.word); got != c.want {
				t.Fatalf("Lookup(%q) = %04b, want %04b", c.word, got, c.want)
			}
		})
	}
}

// 508 rows of duckdb_keywords() name 502 words, because six are in two classes.
func TestLookup_HoldsTheWholeList(t *testing.T) {
	perClass := map[Class]int{}
	for _, class := range classes() {
		for _, bit := range []Class{Unreserved, ColumnName, TypeFunction, Reserved} {
			if class&bit != 0 {
				perClass[bit]++
			}
		}
	}
	if got := len(classes()); got != 502 {
		t.Errorf("the list has %d words, want 502", got)
	}
	want := map[Class]int{Unreserved: 342, ColumnName: 55, TypeFunction: 36, Reserved: 75}
	for bit, n := range want {
		if perClass[bit] != n {
			t.Errorf("class %04b has %d words, want %d", bit, perClass[bit], n)
		}
	}
}
