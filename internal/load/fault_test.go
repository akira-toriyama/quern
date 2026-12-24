package load

import (
	"io"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
)

// The whole text of each error is the test: it is all that a caller without the
// input at hand has to go on.
func TestRead_Faults(t *testing.T) {
	const (
		cutOff = "the command before the pipe failed or was cut off, as by head: run it alone and check its exit code"
		stderr = "keep other output of the command out of the pipe: 2>/dev/null, not 2>&1"
		alone  = "run the command before the pipe alone: it printed this in place of JSON"
		python = "if Python printed this, print json.dumps(value) instead"
		latin1 = "convert the input to UTF-8 first, for example with iconv -f latin1 -t utf-8"
		twice  = "to keep the last value of each key, put jq -c . in front of quern"
		lines  = "write one value per line: put jq -c . in front of quern"
		number = "put null in its place, or put the number in an object"
		broken = "run the command before the pipe alone and look at what it prints there: quern reads only valid JSON"
	)
	at := func(where, what, text string) string {
		return "the input is not valid JSON at " + where + ": " + what + "; the text there is: " + text
	}
	cases := []struct {
		name    string
		input   string
		message string
		hint    string
	}{
		// Where it is.
		{"the row and the path", "[{\"a\":1},\n {\"o\":{\"my key\":[1,oops]}}]",
			at(`line 2, column 20 (row 2, at o."my key"[2])`, "oops is not a JSON value", ` {"o":{"my key":[1,oops]}}]`), broken},
		{"a long line", `[{"a":"` + strings.Repeat("x", 100) + `","b":01,"c":"` + strings.Repeat("y", 100) + `"}]`,
			at("line 1, column 114 (row 1, at b)", "a number cannot start with 0",
				"…"+strings.Repeat("x", 34)+`","b":01,"c":"`+strings.Repeat("y", 32)+"…"), broken},
		{"a long line outside ASCII", `[{"a":"` + strings.Repeat("日", 30) + `","b":01,"c":"` + strings.Repeat("本", 30) + `"}]`,
			at("line 1, column 104 (row 1, at b)", "a number cannot start with 0",
				"…"+strings.Repeat("日", 11)+`","b":01,"c":"`+strings.Repeat("本", 10)+"…"), broken},

		// Text that is almost JSON.
		{"a word", `[{"id": oops}]`, at("line 1, column 9 (row 1, at id)", "oops is not a JSON value", `[{"id": oops}]`), broken},
		{"True", `[{"a":True}]`, at("line 1, column 7 (row 1, at a)", "True is not a JSON value; JSON writes true", `[{"a":True}]`), python},
		{"None", `[{"a":None}]`, at("line 1, column 7 (row 1, at a)", "None is not a JSON value; JSON writes null", `[{"a":None}]`), python},
		{"NULL", `[{"a":NULL}]`, at("line 1, column 7 (row 1, at a)", "NULL is not a JSON value; JSON writes null", `[{"a":NULL}]`), broken},
		{"undefined", `[{"a":undefined}]`, at("line 1, column 7 (row 1, at a)", "undefined is not a JSON value; JSON writes null", `[{"a":undefined}]`), broken},
		{"a long word", `[{"a":unauthorized}]`, at("line 1, column 7 (row 1, at a)", "unauthorized is not a JSON value", `[{"a":unauthorized}]`), broken},
		{"a word without an end", `[{"a":` + strings.Repeat("x", 90) + `}]`, at("line 1, column 7 (row 1, at a)", strings.Repeat("x", 40)+"… is not a JSON value", `[{"a":`+strings.Repeat("x", 40)+"…"), broken},
		{"longer than Infinity", `[{"a":Infinityx}]`, at("line 1, column 7 (row 1, at a)", "Infinityx is not a JSON value", `[{"a":Infinityx}]`), broken},
		{"single quotes", `[{'a':1}]`, at("line 1, column 3 (row 1)", "JSON puts strings and keys in double quotes", `[{'a':1}]`), python},
		{"a key without quotes", `[{a:1}]`, at("line 1, column 3 (row 1)", "expected a key in double quotes", `[{a:1}]`), broken},
		{"a comment", `[{"a":1 /* x */}]`, at("line 1, column 9 (row 1, at a)", "JSON has no comments", `[{"a":1 /* x */}]`), broken},
		{"a leading zero", `[{"a":01}]`, at("line 1, column 7 (row 1, at a)", "a number cannot start with 0", `[{"a":01}]`), broken},
		{"a leading point", `[{"a":.5}]`, at("line 1, column 7 (row 1, at a)", "a number needs a digit before the point", `[{"a":.5}]`), broken},
		{"a point at the end", `[{"a":1.}]`, at("line 1, column 9 (row 1, at a)", "a number needs a digit after the point", `[{"a":1.}]`), broken},
		{"a plus", `[{"a":+1}]`, at("line 1, column 7 (row 1, at a)", "a number cannot start with +", `[{"a":+1}]`), broken},
		{"only a minus", `[{"a":-}]`, at("line 1, column 8 (row 1, at a)", "a minus sign needs a digit after it", `[{"a":-}]`), broken},
		{"a minus before a word", `[{"a":-true}]`, at("line 1, column 8 (row 1, at a)", "a minus sign needs a digit after it", `[{"a":-true}]`), broken},
		{"an exponent without a digit", `[{"a":1e+}]`, at("line 1, column 10 (row 1, at a)", "a number needs a digit in its exponent", `[{"a":1e+}]`), broken},
		{"no colon", `[{"a" 1}]`, at("line 1, column 7 (row 1)", "expected a colon after the key", `[{"a" 1}]`), broken},
		{"no comma in an object", `[{"a":1 "b":2}]`, at("line 1, column 9 (row 1, at a)", "expected a comma or }", `[{"a":1 "b":2}]`), broken},
		{"no comma in an array", `[{"a":[1 2]}]`, at("line 1, column 10 (row 1, at a[1])", "expected a comma or ]", `[{"a":[1 2]}]`), broken},
		{"no comma between rows", `[{"a":1} {"a":2}]`, at("line 1, column 10", "expected a comma or ]", `[{"a":1} {"a":2}]`), broken},
		{"two commas", `[{"a":[1,,2]}]`, at("line 1, column 10 (row 1, at a[2])", "expected a value", `[{"a":[1,,2]}]`), broken},
		{"only a comma in an object", `[{"a":{,}}]`, at("line 1, column 8 (row 1, at a)", "expected a key in double quotes", `[{"a":{,}}]`), broken},
		{"a comma at the end of the only array", "[{\"a\":1},\n]", at("line 2, column 1", "the array ends after a comma, so an element is missing", "]"), broken},

		// Strings.
		{"a line break in a string", "[{\"a\":\"x\ny\"}]", at("line 1, column 9 (row 1, at a)", "a string has a line break in it, or its closing quote is missing", `[{"a":"x`), broken},
		{"a tab in a string", "[{\"a\":\"x\ty\"}]", at("line 1, column 9 (row 1, at a)", "a string has the control character U+0009 in it, which JSON writes as an escape", `[{"a":"x\ty"}]`), broken},
		{"an escape that JSON does not have", `[{"a":"C:\Users"}]`, at("line 1, column 10 (row 1, at a)", `a string has a \ that does not begin an escape of JSON`, `[{"a":"C:\Users"}]`), broken},
		{"an escape without its digits", `[{"a":"\u00g0"}]`, at("line 1, column 8 (row 1, at a)", `a string has a \ that does not begin an escape of JSON`, `[{"a":"\u00g0"}]`), broken},
		{"half a character", `[{"a":"\ud800x"}]`, at("line 1, column 8 (row 1, at a)", `\ud800 is half of a character`, `[{"a":"\ud800x"}]`), broken},
		{"the second half first", `[{"a":"\udc00\ud800"}]`, at("line 1, column 8 (row 1, at a)", `\udc00 is half of a character`, `[{"a":"\udc00\ud800"}]`), broken},
		{"half a character and a whole one", `[{"a":"\ud800\u0041"}]`, at("line 1, column 8 (row 1, at a)", `\ud800 is half of a character`, `[{"a":"\ud800\u0041"}]`), broken},
		{"Latin-1", "[{\"a\":\"caf\xe9\"}]", at("line 1, column 11 (row 1, at a)", "the byte 0xE9 is not UTF-8", `[{"a":"caf\xE9"}]`), latin1},
		{"UTF-16", "\xff\xfe[\x00]\x00", "quern reads UTF-8, and the input is UTF-16", "convert the input first: iconv -f utf-16 -t utf-8"},
		{"a second byte order mark", "\ufeff{\"a\":1}\n\ufeff{\"a\":2}\n",
			at("line 2, column 1", "a byte order mark can only be at the start of the input", "\ufeff"+`{"a":2}`), "remove the mark from each file before joining them"},

		// Text around the JSON.
		{"no JSON at all", "Error: not found\n", `the input is not JSON: it starts with "Error: not found"`, alone},
		{"a page", "<!DOCTYPE html>\n<html></html>\n", `the input is not JSON: it starts with "<!DOCTYPE html>"`, alone},
		{"a warning first", "warning: old config\n\n[{\"id\":1}]\n", `line 1 is not JSON: "warning: old config"; JSON starts on line 3`, stderr},
		{"a warning between", "{\"id\":1}\nwarning: slow\n{\"id\":2}\n", `line 2 is not JSON: "warning: slow"; JSON goes on at line 3`, stderr},
		{"a warning last", "{\"id\":1}\nwarning: slow\n", `line 2 is not JSON: "warning: slow"`, stderr},
		{"a line after an empty array", "[]\nDone.\n", `line 2 is not JSON: "Done."`, stderr},
		{"a line between arrays, the first one empty", "[]\nslow\n[1]\n", `line 2 is not JSON: "slow"; JSON goes on at line 3`, stderr},
		{"a word after the JSON", `[{"id":1}] done`, at("line 1, column 12", "expected a new value or the end of the input", `[{"id":1}] done`), broken},
		{"a comma between objects", `{"id":1},{"id":2}`, at("line 1, column 9", "expected a new value or the end of the input", `{"id":1},{"id":2}`), broken},

		// Input that stops.
		{"in a key of a row", "[{\"id\":1},\n{\"id\":", "the input ends at line 2, column 7, inside row 2, at id; 1 row before that point is complete", cutOff},
		{"in the first string", `[{"id":"x`, "the input ends at line 1, column 10, inside row 1, at id; no row before that point is complete", cutOff},
		{"in a word", `[{"id":tru`, "the input ends at line 1, column 11, inside row 1, at id; no row before that point is complete", cutOff},
		{"in an escape", `[{"id":"\u00`, "the input ends at line 1, column 13, inside row 1, at id; no row before that point is complete", cutOff},
		{"in a character", "[{\"id\":\"\xe6\x97", "the input ends at line 1, column 9, inside row 1, at id; no row before that point is complete", cutOff},
		{"after a row", `[{"id":1},{"id":2}`, "the input ends at line 1, column 19, inside an array that is never closed; 2 rows before that point are complete", cutOff},
		{"after a comma (D-017)", `[{"id":1},{"id":2},`, "the input ends at line 1, column 20, inside an array that is never closed; 2 rows before that point are complete", cutOff},
		{"after a comma, with other arrays before", "[1]\n[2,", "the input ends at line 2, column 4, inside an array that is never closed; 2 rows before that point are complete", cutOff},

		// D-019: the same key twice, at any depth.
		{"a key twice", `[{"id":1},{"id":1,"id":2}]`, "row 2 has the key id twice (1, then 2) at line 1, and quern does not choose between the two values", twice},
		{"a key twice in a column of mixed types", `[{"o":3},{"o":{"a":{},"a":"long text"}}]`, `row 2 has the key o.a twice ({…, then "long text") at line 1, and quern does not choose between the two values`, twice},
		{"a key twice in a row of mixed rows", `[1,{"a":1,"\u0061":2}]`, "row 2 has the key a twice (1, then 2) at line 1, and quern does not choose between the two values", twice},
		{"a key twice, far apart", `[{"a":1,"b":"` + strings.Repeat("x", 300_000) + `","a":2}]`, "row 1 has the key a twice at line 1, and quern does not choose between the two values", twice},

		// What DuckDB does not read either.
		{"numbers on one line", "1 2", "quern cannot read these values one after another, as DuckDB cannot: they are not all objects, so each has to be alone on its line, and line 1 breaks that", lines},
		{"a value over several lines after one on a line", "1\n{\n\"a\":2\n}", "quern cannot read these values one after another, as DuckDB cannot: they are not all objects, so each has to be alone on its line, and line 2 breaks that", lines},
		{"two arrays on a later line", "[1]\n[2] [3]", "quern cannot read these values one after another, as DuckDB cannot: they are not all objects, so each has to be alone on its line, and line 2 breaks that", lines},
		{"NaN on a line of its own", "1\nNaN\n2", "quern cannot read NaN or Infinity as a row of its own, as DuckDB cannot: row 2 is one, at line 2", number},
		{"NaN as a row", `[1,NaN]`, "quern cannot read NaN or Infinity as a row of its own, as DuckDB cannot: row 2 is one, at line 1", number},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, columns := range [][]string{nil, {}} {
				_, err := Read(strings.NewReader(c.input), Options{Columns: columns})
				checkError(t, err, diag.InputParse, c.message, c.hint)
			}
			_, err := Read(&smallReads{text: c.input, size: 1}, Options{})
			checkError(t, err, diag.InputParse, c.message, c.hint)
		})
	}
}

// The number of levels is that of DuckDB: it counts the row, and a number too.
func TestRead_Depth(t *testing.T) {
	arrays := func(n int, inside string) string {
		return strings.Repeat("[", n) + inside + strings.Repeat("]", n)
	}
	objects := func(n int) string { return strings.Repeat(`{"a":`, n) + "1" + strings.Repeat("}", n) }
	cases := []struct {
		name  string
		input string
		place []string
		ok    bool
	}{
		{"126 arrays in a key", `[{"a":` + arrays(126, "1") + `}]`, nil, true},
		{"127 arrays in a key", `[{"a":` + arrays(127, "1") + `}]`, nil, false},
		{"127 arrays in a key, the last one empty", `[{"a":` + arrays(127, "") + `}]`, nil, true},
		{"128 arrays in a key, the last one empty", `[{"a":` + arrays(128, "") + `}]`, nil, false},
		{"127 objects", objects(127), nil, true},
		{"128 objects", objects(128), nil, false},
		{"an array as a row", "[" + arrays(127, "1") + "]", nil, true},
		{"a deeper array as a row", "[" + arrays(128, "1") + "]", nil, false},
		{"counted from the place", `{"p":{"q":[{"a":` + arrays(126, "1") + `}]}}`, []string{"p", "q"}, true},
		{"too deep at the place", `{"p":{"q":[{"a":` + arrays(127, "1") + `}]}}`, []string{"p", "q"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in, err := Read(strings.NewReader(c.input), Options{Place: c.place})
			if c.ok {
				if err != nil {
					t.Error(err)
				} else if len(in.Table.Rows) != 1 {
					t.Errorf("%d rows, want 1", len(in.Table.Rows))
				}
				return
			}
			if err == nil {
				t.Fatal("no error")
			}
			if got := err.Error(); !strings.HasPrefix(got, "quern cannot read arrays and objects nested more than 126 levels deep in a row, as DuckDB cannot: row 1") {
				t.Errorf("error %q", got)
			}
		})
	}

	_, err := Read(strings.NewReader("[{\"id\":1},\n{\"id\":2,\"a\":"+arrays(127, "1")+"}]"), Options{Columns: []string{"id"}})
	checkError(t, err, diag.InputTooLarge,
		"quern cannot read arrays and objects nested more than 126 levels deep in a row, as DuckDB cannot: row 2, at a is deeper, at line 2, column 140",
		"flatten the input first, for example with jq")

	// The input can end before the levels do.
	_, err = Read(io.LimitReader(&repeat{text: "["}, 100_000_000), Options{})
	if err == nil || !strings.HasPrefix(err.Error(), "quern cannot read arrays and objects nested") {
		t.Errorf("error %v", err)
	}
}
