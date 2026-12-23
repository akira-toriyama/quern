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

// Running `select id W from t`, `select W from t` and `select W(n) from t` on
// DuckDB 2.0.1 gave these answers (2026-12-22).
func TestNamePositions(t *testing.T) {
	cases := []struct {
		word                        string
		column, bareAlias, function bool
	}{
		{"lane", true, true, true},
		{"value", true, true, true},
		{"VALUE", true, true, true},
		{"day", true, false, true},
		{"DAY", true, false, true},
		{"over", true, false, true},
		{"position", true, true, true},
		{"values", true, true, false},
		{"coalesce", true, true, true},
		{"left", false, false, true},
		{"at", false, false, true},
		{"select", false, false, false},
		{"end", false, false, false},
	}
	for _, c := range cases {
		t.Run(c.word, func(t *testing.T) {
			if got := IsColumn(c.word); got != c.column {
				t.Errorf("IsColumn = %v, want %v", got, c.column)
			}
			if got := IsBareAlias(c.word); got != c.bareAlias {
				t.Errorf("IsBareAlias = %v, want %v", got, c.bareAlias)
			}
			if got := IsFunction(c.word); got != c.function {
				t.Errorf("IsFunction = %v, want %v", got, c.function)
			}
		})
	}
}

// The words of the smaller lists must be keywords, or a typing mistake in them
// would go unseen.
func TestNamePositions_ListsHoldKeywords(t *testing.T) {
	for word := range needsAs() {
		if !IsColumn(word) || Lookup(word) == 0 {
			t.Errorf("%q needs no AS: it is no keyword that can be a column", word)
		}
	}
	for word := range callable() {
		if Lookup(word) != ColumnName {
			t.Errorf("%q has the class %04b, want only ColumnName", word, Lookup(word))
		}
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

func TestQuote(t *testing.T) {
	for name, want := range map[string]string{
		"id": "id", "_a1": "_a1", "ID": "ID",
		"text": `"text"`, "TEXT": `"TEXT"`, "select": `"select"`,
		"My Col": `"My Col"`, "1a": `"1a"`, "a$": `"a$"`, "é": `"é"`, `q"r`: `"q""r"`, "": `""`,
	} {
		if got := Quote(name); got != want {
			t.Errorf("Quote(%q) = %s, want %s", name, got, want)
		}
	}
}
