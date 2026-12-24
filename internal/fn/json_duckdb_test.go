//go:build parity

package fn

import (
	"encoding/json/v2"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
	"github.com/akira-toriyama/quern/test/oracle"
)

// loadedAnswers asks DuckDB for calls on loadedRows, all in one query, in the
// form of a callCase. The query goes through RunAll, which writes it to a script:
// that of TestJSONPathsOfValues_DuckDB is longer than one argument of a command
// may be on Linux.
func loadedAnswers(t *testing.T, db *oracle.DuckDB, calls []string) []string {
	t.Helper()
	cols := make([]string, len(calls))
	for i, sql := range calls {
		cols[i] = fmt.Sprintf("any_value(typeof(%s)) || ' ' || to_json(list(%s order by id))::varchar as c%d", sql, sql, i)
	}
	results, err := db.RunAll(t.Context(), []oracle.Query{{JSON: loadedRows, SQL: "select " + strings.Join(cols, ", ") + " from stdin"}})
	if err != nil {
		t.Fatal(err)
	}
	res := results[0]
	if res.Err != "" {
		t.Fatalf("DuckDB refuses the query: %s", res.Err)
	}
	answers := make([]string, len(calls))
	for i, cell := range res.Rows[0] {
		if err := json.Unmarshal(cell, &answers[i]); err != nil {
			t.Fatalf("%s: %v", cell, err)
		}
	}
	return answers
}

// TestLoadedCases_DuckDB checks the answers that the plain tests expect.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestLoadedCases_DuckDB(t *testing.T) {
	db := oracle.Open(t)
	var calls, wants, refused []string
	for _, c := range slices.Concat(listCases, jsonCases) {
		switch c.fails {
		case "":
			calls, wants = append(calls, c.sql), append(wants, c.want)
		case diag.UnsupportedSyntax: // DuckDB runs most of these
		default:
			refused = append(refused, c.sql)
		}
	}
	for i, got := range loadedAnswers(t, db, calls) {
		if got != wants[i] {
			t.Errorf("%s: DuckDB gives %s\nwant %s", calls[i], got, wants[i])
		}
	}

	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for _, sql := range refused {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			res, err := db.Run(t.Context(), oracle.Query{JSON: loadedRows, SQL: "select " + sql + " as c from stdin"})
			switch {
			case err != nil:
				t.Errorf("%s: %v", sql, err)
			case res.Err == "":
				t.Errorf("%s: DuckDB gives %s, want an error", sql, res.Rows)
			}
		})
	}
	wg.Wait()
	t.Logf("parity: ran %d calls", len(calls)+len(refused))
}

// jsonPaths are paths at the edges of the syntax, valid and not.
var jsonPaths = append(strings.Fields(`
$ $.a $.b $.k $.a.b $.a[0] $.a[1] $.a[-1] $.a[-2] $.a[-0] $.a[00] $.a[01] $.a[#] $.a[#-1] $.a[#-0] $.a[#-01] $[0] $[1] $[-1] $[-9] $[9] $[0][0] $[0].k $[1].k $.b.c $.A
$. $.. $..a $.a. $.a.. $a $$ $.$ $.$.a $[ $] $[] $[a] $[1 $[-] $[--1] $[#] $[#1] $[#-] $[##] $[+1] $[1.5] $[1e0] $.a[0]b $.a[0]. $[0]a $.a[0]..b $.a]
$[9999999999999999999] $[18446744073709551615] $[18446744073709551616] $[99999999999999999999] $[-9999999999999999999] $[-18446744073709551616]
$."a" $."a.b" $."" $."a $.a" $."a"b $."a".b $."a"[0] $."a\"b" $."a\\b" $."a\b" $."a\ $."\u0061" $.a\b $.a"b $.é $."é" $.日本 $.a~b $.a/b $.a-b $.a*b $.a* $.* $[*] $.a[*] $.*x $.*.* $[*
/ // /a /a/ /a/b /a/0 /a/1 /a/-1 /a/- /a/00 /a/01 /a/0/0 /0 /1 /-  /0/k /b/c /A /a~1b /a~0b /a~b /~ /~01 /~2 /a~ /a.b /é /a/9999999999999999999 /a/18446744073709551616 /"a" /*
a b a.b a[0] 0 1 -1 [0] # * "a" "a a" a"b "a/b" a/b a~1b é . \ \\ a\ a\\ a\\b ~ .a A a\b
`), "", " ", "$ ", " $", "$. a", "$.a b", "$.a ", "$[ 0]", "$[0 ]", "/a b", "a b", "$.\ta", `"a" b`)

var jsonDocuments = []string{
	`{}`, `[]`, `null`, `true`, `1`, `"text"`, `""`, ` { } `, `[ ]`,
	`{"a":1}`, `{"a":{"b":{"c":[]}},"b":{"c":null}}`, `{"a":[1,[2,3],{"b":4}],"A":"upper"}`, `[[1,2],{"k":[true,false]}]`,
	`{"a":null,"a":1}`, `{"a":1,"a":2,"b":[{"a":3},{"a":4}]}`, `{"0":"zero","1":[5],"-1":"minus","#":"hash","-":"dash"}`,
	`{"a.b":1,"a/b":2,"a~b":3,"a\"b":4,"a\\b":5,"a b":6,"":7," a":8,"a ":9,"*":10,"a*b":11,"$":{"a":12},"$ ":13,"\ta":14,"~2":15,"~1":16}`,
	`{"\u0061":"escaped","\u00e9":"accent","\u65e5\u672c":"two","a-b":1,"a*":2,"]":3,"\"a\"":4,"a]":5,"a\"":6,"\\":7,".":8,"~":9,"[0]":10,"a[0]":11}`,
	"\n{ \"a\" : [ 1 , 2.50 ,\t{ \"b\" : \"x\" } , ] , \"k\" : { } , }\n",
	`[1.0,-0,-0.0,0.1e1,1E400,-1e400,NaN,Infinity,-Infinity,inf,-inf,nan,12345678901234567890123]`,
	`["\u0000\u0001\u001f\u007f\u0080\u2028\ud83e\udd26\/\b\f\n\r\t\"\\'"]`,
}

// jsonAnswers returns what DuckDB gives for calls on each document d and path p.
// It is "error" for a call that fails.
func jsonAnswers(t *testing.T, calls []string) [][]string {
	t.Helper()
	cols := make([]string, len(calls))
	for i, call := range calls {
		cols[i] = fmt.Sprintf("coalesce(try(coalesce('=' || %s::varchar, 'null')), 'error') as c%d", call, i)
	}
	rows := askDuckDB(t, oracle.Open(t), "select d, p, "+strings.Join(cols, ", ")+" from (select unnest(["+strings.Join(mapSlice(jsonDocuments, sqlText), ", ")+
		"]) as d), (select unnest(["+strings.Join(mapSlice(jsonPaths, sqlText), ", ")+"]) as p)")
	if want := len(jsonPaths) * len(jsonDocuments); len(rows) != want {
		t.Fatalf("DuckDB gives %d rows, want %d", len(rows), want)
	}
	return rows
}

// TestJSONPaths_DuckDB looks up every path in every document, as columns.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestJSONPaths_DuckDB(t *testing.T) {
	calls := []string{"json_extract_string(d, p)", "json_type(d, p)", "to_json(json_keys(d, p))"}
	found := 0
	for _, row := range jsonAnswers(t, calls) {
		columns := map[string]callColumn{"d": {value.VarcharType, value.Varchar(row[0])}, "p": {value.VarcharType, value.Varchar(row[1])}}
		for i, call := range calls {
			call = strings.TrimSuffix(strings.TrimPrefix(call, "to_json("), "))")
			if !strings.HasSuffix(call, ")") {
				call += ")"
			}
			got := "error"
			if v, typ, err := evalCall(t, call, columns); err == nil {
				got = "null"
				if !v.IsNull() && typ.Kind == value.KindVarchar {
					got = "=" + v.Str()
				} else if !v.IsNull() {
					got = "=" + string(document(v, typ).append(nil))
				}
			}
			if got != row[2+i] {
				t.Errorf("%s with d = %s and p = %s: quern gives %s, DuckDB %s", call, row[0], row[1], got, row[2+i])
			}
			if strings.HasPrefix(got, "=") {
				found++
			}
		}
	}
	if found < 500 {
		t.Errorf("only %d calls have a result: the comparison did not work", found)
	}
}

// TestJSONPathsOfValues_DuckDB looks up paths in the columns of loadedRows, which
// quern does without turning them into JSON.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestJSONPathsOfValues_DuckDB(t *testing.T) {
	var calls []string
	for _, column := range []string{"o", "js", "mo", "eo", "e", "tags", "nums", "xs", "bs", "days", "lists", "objs", "nn", "n", "neg", "x", "b", "day", "ts", "t", "u", "mixed", "none"} {
		for _, path := range []string{
			"$", "$.*", "$[*]", "$.a", "$.b.c", "$.a.*", "$.b.*", "$.a[*]", "$.*[*]", "$.*.*", "$[*].k", "$[*][*]", "$[*].*", "$.a[*].b", "$[0]", "$[-1]", "$[#-2]", "$[0][0]",
			"$[1].k", "/a", "/b/c", "/0", "/0/k", "/0/0", "a", "b", "$.A", "$.p", "$.ts", "$.z", "$.q", "$[9]", "$[#]", "$.nothing",
		} {
			if column == "none" && strings.Contains(path, "*") {
				continue // DuckDB gives a NULL that is no list; in quern an object without a key has the same type as none
			}
			for _, f := range []string{"json_extract_string", "json_type", "json_keys"} {
				calls = append(calls, f+"("+column+", '"+path+"')")
			}
		}
	}
	for i, want := range loadedAnswers(t, oracle.Open(t), calls) {
		if got, err := loadedCall(t, calls[i]); err != nil || got != want {
			t.Errorf("%s: quern gives %s (%v)\nDuckDB %s", calls[i], got, err, want)
		}
	}
	t.Logf("parity: ran %d calls", len(calls))
}

// TestJSONNumbers_DuckDB compares how numbers are written, and their types.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestJSONNumbers_DuckDB(t *testing.T) {
	numbers := strings.Fields("0 -0 0.0 -0.0 0e0 -0e5 1e0 1E+2 1e-2 100 1e2 1e15 1e16 1e17 1e20 1e21 1e22 123456789012345680000.0 1e-5 1e-6 1e-7 0.00001 0.000001 0.0000001 " +
		"9007199254740993 9007199254740993.0 9223372036854775807 9223372036854775808 -9223372036854775808 -9223372036854775809 18446744073709551615 18446744073709551616 " +
		"5e-324 4.9e-324 2e-324 1e-400 -1e-400 1.7976931348623157e308 1.7976931348623159e308 1e308 1e309 -1e309 0.1 0.2 0.30000000000000004 1.10 100.0 1.0e1")
	random := rand.New(rand.NewPCG(1, 2))
	for range 3000 {
		n := strconv.FormatUint(random.Uint64()>>random.IntN(64), 10)
		if random.IntN(3) > 0 {
			n += "." + strconv.FormatUint(random.Uint64()>>random.IntN(64), 10)
		}
		if random.IntN(3) > 0 {
			n += "e" + strconv.Itoa(random.IntN(60)-30)
		}
		if random.IntN(2) > 0 {
			n = "-" + n
		}
		numbers = append(numbers, n)
	}
	rows := askDuckDB(t, oracle.Open(t), "select n, json_extract_string(n, '$') as s, json_type(n) as t from (select unnest(["+strings.Join(mapSlice(numbers, sqlText), ", ")+"]) as n)")
	if len(rows) != len(numbers) {
		t.Fatalf("DuckDB gives %d rows, want %d", len(rows), len(numbers))
	}
	for _, row := range rows {
		if got, typ := jsonNumber(row[0]); got != row[1] || typ != row[2] {
			t.Errorf("%s: quern gives %s and %s, DuckDB %s and %s", row[0], got, typ, row[1], row[2])
		}
	}
}

// TestJSONCharacters_DuckDB writes every character inside a JSON value.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestJSONCharacters_DuckDB(t *testing.T) {
	want := askDuckDB(t, oracle.Open(t), "select json_extract_string(to_json([string_agg(c, '' order by c)]), '$') as c from "+everyCharacter+" where c <> 'a' or c is null")[0][0]
	var all strings.Builder
	for r := rune(1); r <= utf8.MaxRune; r++ {
		if utf8.ValidRune(r) && r != 'a' {
			all.WriteRune(r)
		}
	}
	list := value.ListOf(value.VarcharType)
	got := document(value.List([]value.Value{value.Varchar(all.String())}), list).append(nil)
	if string(got) != want {
		t.Errorf("quern writes %d bytes and DuckDB %d, and they differ", len(got), len(want))
	}
}

// TestListSum_DuckDB compares sums down to the last digit, which depends on the
// order of the additions.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestListSum_DuckDB(t *testing.T) {
	random := rand.New(rand.NewPCG(3, 4))
	lists := make([]string, 500)
	for i := range lists {
		elems := make([]string, 1+random.IntN(12))
		for j := range elems {
			elems[j] = strconv.FormatFloat((random.Float64()-0.5)*[]float64{1, 1e3, 1e17}[random.IntN(3)], 'g', -1, 64)
			if random.IntN(8) == 0 {
				elems[j] = "null"
			}
		}
		lists[i] = "[" + strings.Join(elems, ",") + "]"
	}
	rows := askDuckDB(t, oracle.Open(t), `select l, list_sum(from_json(l, '["DOUBLE"]'))::varchar as s from (select unnest([`+strings.Join(mapSlice(lists, sqlText), ", ")+`]) as l)`)
	for _, row := range rows {
		var numbers []*float64
		if err := json.Unmarshal([]byte(row[0]), &numbers); err != nil {
			t.Fatal(err)
		}
		elems := make([]value.Value, len(numbers))
		for i, n := range numbers {
			if elems[i] = value.Null; n != nil {
				elems[i] = value.Double(*n)
			}
		}
		v, _, err := evalCall(t, "list_sum(l)", map[string]callColumn{"l": {value.ListOf(value.DoubleType), value.List(elems)}})
		if err != nil {
			t.Fatal(err)
		}
		if got, err := value.Cast(v, value.DoubleType, value.VarcharType, nil); err != nil || !got.IsNull() && got.Str() != row[1] || got.IsNull() != (row[1] == "") {
			t.Errorf("list_sum(%s): quern gives %s (%v), DuckDB %s", row[0], got.Str(), err, row[1])
		}
	}
}
