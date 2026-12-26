//go:build parity

package fn

import (
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
	"github.com/akira-toriyama/quern/test/oracle"
)

// The tests of this file ask the pinned DuckDB. Each puts many calls into one
// query, because a run of DuckDB costs far more than a call. scripts/parity.sh
// does not run this package:
//
//	go test -tags parity ./internal/fn/

// askDuckDB returns the rows of a query of VARCHAR columns.
func askDuckDB(t *testing.T, db *oracle.DuckDB, sql string) [][]string {
	t.Helper()
	res, err := db.Run(t.Context(), oracle.Query{JSON: callRow, SQL: sql})
	if err != nil {
		t.Fatal(err)
	}
	if res.Err != "" {
		t.Fatalf("DuckDB refuses the query: %s", res.Err)
	}
	rows := make([][]string, len(res.Rows))
	for i, row := range res.Rows {
		rows[i] = make([]string, len(row))
		for j, cell := range row {
			if err := json.Unmarshal(cell, &rows[i][j]); err != nil {
				t.Fatalf("%s: %v", cell, err)
			}
		}
	}
	return rows
}

// everyCharacter is a table of all characters, as c. A surrogate is none, so an
// a stands in its place.
const everyCharacter = "(select chr(case when i between 55296 and 57343 then 97 else i end::int) as c from range(1, 1114112) r(i))"

func sqlText(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// TestCallCases_DuckDB checks the answers that the plain tests expect, and the
// type of each result.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestCallCases_DuckDB(t *testing.T) {
	db := oracle.Open(t)
	var answered, refused []callCase
	var cols []string
	for _, c := range slices.Concat(stringCases, regexpCases, dateTimeCases, nullCases) {
		switch c.fails {
		case "":
			answered = append(answered, c)
			cols = append(cols, fmt.Sprintf("coalesce(to_json(%s)::varchar, 'null') || ' ' || typeof(%s) as c%d", c.sql, c.sql, len(cols)))
		case diag.UnsupportedSyntax: // DuckDB runs these
		default:
			refused = append(refused, c)
		}
	}
	for i, got := range askDuckDB(t, db, "select "+strings.Join(cols, ", ")+" from stdin")[0] {
		c := answered[i]
		_, typ, err := runCall(t, c.sql)
		if err != nil {
			t.Errorf("%s: %v", c.sql, err)
			continue
		}
		if want := c.want + " " + typ.String(); got != want {
			t.Errorf("%s: DuckDB gives %s, want %s", c.sql, got, want)
		}
	}

	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for _, c := range refused {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			res, err := db.Run(t.Context(), oracle.Query{JSON: callRow, SQL: "select " + c.sql + " as c from stdin"})
			switch {
			case err != nil:
				t.Errorf("%s: %v", c.sql, err)
			case res.Err == "":
				t.Errorf("%s: DuckDB gives %s, want an error", c.sql, res.Rows)
			}
		})
	}
	wg.Wait()
	t.Logf("parity: ran %d calls", len(answered)+len(refused))
}

// TestCaseMapping_DuckDB compares the case of every character. The Unicode data
// of Go is newer, so quern also changes a character whose partner DuckDB does
// not know to be a letter.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestCaseMapping_DuckDB(t *testing.T) {
	db := oracle.Open(t)
	type mapping struct{ upper, lower string }
	want := map[string]mapping{}
	for _, row := range askDuckDB(t, db, "select c, upper(c), lower(c) as l from "+everyCharacter+" where upper(c) <> c or lower(c) <> c") {
		want[row[0]] = mapping{row[1], row[2]}
	}
	var newer []string
	for r := rune(1); r <= utf8.MaxRune; r++ {
		c := string(r)
		if !utf8.ValidRune(r) {
			continue
		}
		duck, ok := want[c]
		if !ok {
			duck = mapping{c, c}
		}
		if got := upper(c); got != duck.upper {
			newer = append(newer, c+got)
		}
		if got := strings.ToLower(c); got != duck.lower {
			newer = append(newer, c+got)
		}
	}
	if len(want) < 2000 || len(newer) == 0 {
		t.Fatalf("DuckDB changes the case of %d characters, and %d are newer: the comparison did not work", len(want), len(newer))
	}
	for _, row := range askDuckDB(t, db, `select p from (select unnest([`+strings.Join(mapSlice(newer, sqlText), ", ")+`]) as p) where regexp_matches(p, '^\pL\pL$')`) {
		t.Errorf("%q: quern gives the second character for the first, and DuckDB does not", row[0])
	}
}

func mapSlice(list []string, f func(string) string) []string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = f(s)
	}
	return out
}

// TestSpaces_DuckDB compares the characters that trim takes off.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestSpaces_DuckDB(t *testing.T) {
	db := oracle.Open(t)
	rows := askDuckDB(t, db, "select string_agg(c, '' order by c) as spaces from "+everyCharacter+" where trim(c) = ''")
	var spaces strings.Builder
	trim, _ := Builtins().Lookup("trim")
	impl, err := trim.Bind(operands(value.VarcharType))
	if err != nil {
		t.Fatal(err)
	}
	for r := rune(1); r <= utf8.MaxRune; r++ {
		if v, err := impl.Scalar(textValues(string(r))); err != nil {
			t.Fatal(err)
		} else if v.Str() == "" {
			spaces.WriteRune(r)
		}
	}
	if got := spaces.String(); got != rows[0][0] {
		t.Errorf("quern trims %+q, DuckDB %+q", got, rows[0][0])
	}
}

// TestPlaces_DuckDB compares every start, length and count around the ends of a
// text.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestPlaces_DuckDB(t *testing.T) {
	db := oracle.Open(t)
	rows := askDuckDB(t, db, `select s, a::varchar, b::varchar, substring(s, a, b), substring(s, a), left(s, a), right(s, a), split_part(s, 'b', a), split_part(s, '', a) as last
		from (select unnest(['', 'abcb', '日本b語', 'é🤦🏼‍♂️']) as s), range(-9, 10) r(a), range(-9, 10) q(b)`)
	if len(rows) != 4*19*19 {
		t.Fatalf("DuckDB gives %d rows", len(rows))
	}
	for _, row := range rows {
		s, a, b := sqlText(row[0]), row[1], row[2]
		for i, sql := range []string{
			fmt.Sprintf("substring(%s, %s, %s)", s, a, b), fmt.Sprintf("substring(%s, %s)", s, a), fmt.Sprintf("left(%s, %s)", s, a),
			fmt.Sprintf("right(%s, %s)", s, a), fmt.Sprintf("split_part(%s, 'b', %s)", s, a), fmt.Sprintf("split_part(%s, '', %s)", s, a),
		} {
			want, _ := json.Marshal(row[3+i])
			got, _, err := runCall(t, sql)
			// The place 0 of these three is an error in quern (D-005).
			if a == "0" && (i == 0 || i >= 4) {
				if err == nil || asDiag(t, err).Kind != diag.ZeroIndex {
					t.Errorf("%s: quern gives %s (%v), want the error %s", sql, got, err, diag.ZeroIndex)
				}
				continue
			}
			if err != nil || got != string(want) {
				t.Errorf("%s: quern gives %s (%v), DuckDB %s", sql, got, err, want)
			}
		}
	}
}

// syntaxPatterns are patterns at the edges of the syntax, valid and not.
var syntaxPatterns = strings.Fields(`
a ab|b (a)(b)? (a*)* (a*)+ (a|b)*? a{0} a{1,} a{01} a{1,2}? a{1,2}+ a{2,1} a{1000} a{1001} a{1}{2} (a{100}){10} (a{100}){11} (((a{2}){10}){10}){10}
a** a++ a?+ *a (*) (+a) (|*) ^+ ^* $* (?:)* (?:a**) a{ a{,2} | || a||b () ) ( (a a| (|a) \b* \b+a [\b]
^a a$ $a a^ \Aa a\z \Z \Ba \bb \b日 ^ $ (?m)^ (?m)$ (?m)^b (?s). . .*? (?U)a+ (?U)a+? (?U:a+)b (?i)A (?i:A)b (?i)(?-i)A (?i-s:A) (?s-m:.) (?) (?i (?-) (?i-) (?ii)a (?x)a (?y)a (?#c)a
(?P<x>a) (?P<x>a)(?P<x>b) (?P<x-y>a) (?P<>a) (?P<1x>a) (?P<a (?P=a) (?P>a) (?<x>a) (?<=a)b (?<!a)b (?=a) (?!a) (?>a) (?'x'a) (?|a) (?&a) \(?<x>a [(?<x>a)] \[(?<x>a)
\pL \PL \pz \pZ \p{L} \P{L} \p{^L} \p{Lu} \p{Lo} \p{Zs} \p{Cn} \p{LC} \p{Co} \p{Cs} \p{Greek} \p{Latin} \p{latin} \p{Han} \p{Any} \p{ASCII} \p{Assigned} \p{Letter} \p{^Letter} \p{Script=Greek} \p{} \p{L \p
[\p{Letter}] [\p{Lu}\d] [^\pL] \Q\p{Letter}\E \Qa.b\E \Qa \\p{Letter} [\Qa]\E]
[a] [^a] []a] [^]a] [a [] [^] [^ [[] []] [\]] [a-] [-a] [a--b] [z-a] [a-\d] [\d-z] [é-ü] [ü-é] [\w] [\W] [^\s] [^x] [a&&b] [a-z&&[^b]]
[[:alpha:]] [[:^alpha:]] [[:word:]] [[:Alpha:]] [[:foo:]] [[:alpha:] [:alpha:] [[.a.]] [[=a=]] [[:alpha:](?<x>] [^][:alpha:]]
\d \D \s \S \w \W \a \f \v \t \n \r \c \cA \e \h \K \X \R \N \G \U \y \u0061 \x61 \x{61} \x{110000} \x{D800} \xg \0 \07 \012 \128 \141 \1 \8 (a)\1
\. \+ \" \' \- \_ \< \/ \# \é \ é é+ 日? 🤦 ß ẞ k s ς
`)

var syntaxTexts = []string{"", "a", "ab", "aab ba", "b\na", "é日本 Kſß", "A_1.b{[^", "🤦🏼‍♂️ΣςẞÉ"}

// TestRegexpSyntax_DuckDB runs every pattern of syntaxPatterns on every text,
// with each option that changes how a pattern is read. A pattern that one of the
// two refuses and the other takes fails the test.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestRegexpSyntax_DuckDB(t *testing.T) {
	calls := []string{
		"regexp_extract(s, p)", "regexp_extract(s, p, 1)", "regexp_extract(s, p, 'i')", "regexp_extract(s, p, 's')", "regexp_extract(s, p, 'l')",
		`regexp_replace(s, p, '<\0>')`, `regexp_replace(s, p, '<\0>', 'g')`, "regexp_replace(s, p, '-', 'gi')",
	}
	var cols []string
	for _, call := range calls {
		cols = append(cols, "coalesce('=' || try("+call+"), 'error')")
	}
	rows := askDuckDB(t, oracle.Open(t), "select p, s, "+strings.Join(cols, ", ")+" from (select unnest(["+strings.Join(mapSlice(syntaxPatterns, sqlText), ", ")+
		"]) as p), (select unnest(["+strings.Join(mapSlice(syntaxTexts, sqlText), ", ")+"]) as s)")
	if want := len(syntaxPatterns) * len(syntaxTexts); len(rows) != want {
		t.Fatalf("DuckDB gives %d rows, want %d", len(rows), want)
	}
	for _, row := range rows {
		for i, call := range calls {
			sql := strings.NewReplacer("(s", "("+sqlText(row[1]), " p", " "+sqlText(row[0])).Replace(call)
			got, _, err := runCall(t, sql)
			want, _ := json.Marshal(strings.TrimPrefix(row[2+i], "="))
			if row[2+i] == "error" {
				if err == nil {
					t.Errorf("%s: quern gives %s, and DuckDB refuses it", sql, got)
				}
			} else if err != nil && row[2+i] == "=" && strings.Contains(err.Error(), "asks for group 1") {
				// A group that the pattern lacks is an error in quern (D-030). If the
				// pattern has one, DuckDB gives its text for another of syntaxTexts.
				continue
			} else if err != nil || got != string(want) {
				t.Errorf("%s: quern gives %s (%v), DuckDB %s", sql, got, err, want)
			}
		}
	}
}

// TestReplacements_DuckDB checks which of the names DuckDB has.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestReplacements_DuckDB(t *testing.T) {
	// These are syntax to DuckDB, and not in its list of functions.
	has := map[string]bool{"ifnull": true, "position": true, "!~": true, "~*": true, "!~*": true}
	for _, row := range askDuckDB(t, oracle.Open(t), "select distinct function_name as f from duckdb_functions()") {
		has[row[0]] = true
	}
	for name, r := range replacements {
		if r.DuckDB != has[name] {
			t.Errorf("%s: the table says DuckDB has it: %v, and DuckDB says %v", name, r.DuckDB, has[name])
		}
	}
}
