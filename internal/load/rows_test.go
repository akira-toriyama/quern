package load

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
)

// Which rows an input has, by its shape. testdata/parity/input.json runs the
// same shapes on DuckDB.
func TestRead_Shapes(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		// Values one after another.
		{"objects without a line break", `{"a":1}{"a":2} {"a":3}`, "a BIGINT\n1\n2\n3"},
		{"objects over several lines", "{\n  \"a\": 1\n}\n{\n  \"a\": 2\n}\n", "a BIGINT\n1\n2"},
		{"an object on one line, then one over several", "{\"a\":1}\n{\n  \"a\": 2\n}\n", "a BIGINT\n1\n2"},
		{"CRLF and blank lines", "{\"a\":1}\r\n\r\n\r\n{\"a\":2}\r\n", "a BIGINT\n1\n2"},
		{"the white space that only DuckDB skips", "\v{\"a\":1}\f\n{\"a\":2}\v", "a BIGINT\n1\n2"},

		// D-016.
		{"arrays of objects", "[{\"n\":1}]\n[]\n[{\"n\":2},{\"n\":3}]\n", "n BIGINT\n1\n2\n3"},
		{"arrays of objects without a line break", `[{"n":1}][{"n":2}]`, "n BIGINT\n1\n2"},
		{"arrays of objects and objects", "[{\"n\":1}]\n{\"n\":2}\n[]\n", "n BIGINT\n1\n2"},
		{"arrays, one with a number in it", "[{\"n\":1}]\n[{\"n\":2},3]", "json JSON\n[{\"n\":1}]\n[{\"n\":2},3]"},
		{"arrays, one with a null in it", "[{\"n\":1}]\n[null]", "json JSON\n[{\"n\":1}]\n[null]"},
		{"arrays of numbers", "[1,2]\n[3]\n[]", "json JSON\n[1,2]\n[3]\n[]"},
		{"an array and values around it", "{\"a\":1}\n[\"x\"]\nnull\n", "json JSON\n{\"a\":1}\n[\"x\"]\nNULL"},
		{"an array of objects and null", "[{\"n\":1}]\nnull", "json JSON\n[{\"n\":1}]\nNULL"},
		{"arrays, one with NaN in it", "[1]\n[NaN]", "json JSON\n[1]\n[NaN]"},
		{"arrays with a comma at the end", "[1,]\n[2]", "json JSON\n[1]\n[2]"},

		// Rows that are not objects.
		{"an array of strings", `["a","b"]`, "json VARCHAR\na\nb"},
		{"an array of numbers", `[1,2]`, "json BIGINT\n1\n2"},
		{"an array of arrays", `[[1, 2],[3],[]]`, "json JSON\n[1,2]\n[3]\n[]"},
		{"objects and a number", `[{"a":1, "b\u0022":[2, 3]},2]`, "json JSON\n{\"a\":1,\"b\\\"\":[2,3]}\n2"},
		{"a number, then objects", `[2,{"a":1}]`, "json JSON\n2\n{\"a\":1}"},
		{"one number", `42`, "json BIGINT\n42"},
		{"one string", `"x"`, "json VARCHAR\nx"},
		{"numbers on their own lines", "1\n2\n", "json BIGINT\n1\n2"},
		{"strings on one line", `"a" "b"`, "json VARCHAR\na\nb"},
		{"negative infinity", `[-inf,1]`, "json JSON\n-Infinity\n1"},

		// null as a row.
		{"null among objects", `[{"a":1},null]`, "a BIGINT\n1\nNULL"},
		{"null before the first object", "null\n{\"a\":1}", "a BIGINT\nNULL\n1"},
		{"only null in an array", `[null,null]`, "json \"NULL\"\nNULL\nNULL"},
		{"null twice", "null\nnull", "json \"NULL\"\nNULL\nNULL"},

		// Objects without a key, and the empty key.
		{"objects without a key", `[{},{}]`, "json JSON\n{}\n{}"},
		{"an object without a key, and null", `[{},null]`, "json JSON\n{}\nNULL"},
		{"an object without a key, and one with", `[{},{"a":1}]`, "a BIGINT\nNULL\n1"},
		{"the empty key", `[{"":1,"a":2}]`, " BIGINT | a BIGINT\n1 | 2"},
		{"keys that differ in case", `[{"id":1,"ID":2}]`, "id BIGINT | ID BIGINT\n1 | 2"},

		// D-018.
		{"a byte order mark before an array", "\ufeff[{\"a\":1}]", "a BIGINT\n1"},
		{"a byte order mark before an object", "\ufeff{\"a\":1}\n{\"a\":2}", "a BIGINT\n1\n2"},

		// What DuckDB reads beyond JSON.
		{"trailing commas", `[{"a":[1,2,],"o":{"k":1,},}]`, "a JSON | o JSON\n[1,2] | {\"k\":1}"},
		{"words that stand for a number", `[{"f":NaN},{"f":nan},{"f":-nan},{"f":Infinity},{"f":-INF},{"f":[iNf]}]`,
			"f JSON\nNaN\nNaN\nNaN\nInfinity\n-Infinity\n[Infinity]"},

		{"the spelling of a number", `[{"n":[-0,1.50,1E+3,1e-7,123456789012345678901234567890]}]`,
			"n JSON\n[-0,1.50,1E+3,1e-7,123456789012345678901234567890]"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// One byte at a time puts every token across the end of the buffer.
			readers := map[string]io.Reader{
				"at once":     strings.NewReader(c.input),
				"in 1 byte":   &smallReads{text: c.input, size: 1},
				"in 3 bytes":  &smallReads{text: c.input, size: 3},
				"ends at EOF": &smallReads{text: c.input, size: len(c.input)},
			}
			for how, r := range readers {
				in, err := Read(r, Options{})
				if err != nil {
					t.Fatalf("%s: %v", how, err)
				}
				if got := shape(in); got != c.want {
					t.Errorf("%s, loaded:\n%s\nwant:\n%s", how, got, c.want)
				}
			}
		})
	}
}

// smallReads returns at most size bytes at a time, and io.EOF with the last.
type smallReads struct {
	text string
	size int
}

func (r *smallReads) Read(p []byte) (int, error) {
	n := copy(p, r.text[:min(r.size, len(r.text))])
	r.text = r.text[n:]
	if r.text == "" {
		return n, io.EOF
	}
	return n, nil
}

func TestRead_Empty(t *testing.T) {
	place := []string{"tasks"}
	cases := []struct {
		name  string
		input string
		place []string
		want  Empty
	}{
		{"no bytes", "", nil, NoValue},
		{"only white space", " \r\n\t", nil, NoValue},
		{"only a byte order mark", "\ufeff", nil, NoValue},
		{"null", "null\n", nil, OnlyNull},
		{"an empty array", "[ ]\n", nil, EmptyArray},
		{"empty arrays", "[]\n[]", nil, EmptyArray},
		{"no bytes, with a place", "", place, NoValue},
		{"an empty array, with a place", "[]", place, EmptyArray},
		{"null, with a place", "null", place, OnlyNull},
		{"null at the place", `{"tasks":null}`, place, OnlyNull},
		{"an empty array at the place", `{"tasks":[]}`, place, EmptyArray},
		{"null and an empty array at the place", `[{"tasks":null},{"tasks":[]}]`, place, EmptyArray},
		{"null above the place", `{"data":null}`, []string{"data", "tasks"}, OnlyNull},
		{"an object without a key above the place", `{"data":{}}`, []string{"data", "tasks"}, OnlyNull},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in, err := Read(strings.NewReader(c.input), Options{Place: c.place})
			if err != nil {
				t.Fatal(err)
			}
			if !in.Open || in.Empty != c.want || in.NoPlace != nil || shape(in) != "" {
				t.Errorf("Open = %v, Empty = %v, NoPlace = %v, table %q; want an open, empty table with Empty = %v",
					in.Open, in.Empty, in.NoPlace, shape(in), c.want)
			}
		})
	}
}

// The rows at a place are those of an input that has only the value there.
func TestRead_Place(t *testing.T) {
	cases := []struct {
		name  string
		input string
		place string
		want  string
	}{
		{"an array of objects", `{"total":2,"tasks":[{"id":"a"},{"id":"b"}]}`, "tasks", "id VARCHAR\na\nb"},
		{"one object", `{"meta":{"id":"a"}}`, "meta", "id VARCHAR\na"},
		{"an object without a key", `{"meta":{}}`, "meta", "json JSON\n{}"},
		{"an array of strings", `{"tags":["x","y"]}`, "tags", "json VARCHAR\nx\ny"},
		{"one number", `{"total":2}`, "total", "json BIGINT\n2"},
		{"deeper", `{"data":{"tasks":[1],"items":[{"id":"a"}]}}`, "data.items", "id VARCHAR\na"},
		{"several rows", `[{"t":[{"id":1}]},{"t":{"id":2}},{"t":null},{"u":0},5,{"t":[{"id":3},{"id":4}]}]`, "t", "id BIGINT\n1\n2\n3\n4"},
		{"newline-delimited pages", "{\"t\":[\"a\"]}\n{\"t\":[]}\n{\"t\":[\"b\"]}\n", "t", "json VARCHAR\na\nb"},
		{"null inside the array is a row", `{"t":[{"id":1},null]}`, "t", "id BIGINT\n1\nNULL"},
		{"the same key above and at the place", `{"t":{"t":[{"t":1}]}}`, "t.t", "t BIGINT\n1"},
		{"another case", `{"Tasks":[{"id":1}]}`, "tasks", "id BIGINT\n1"},
		{"the same spelling before another case", `{"Tasks":[{"id":1}],"tasks":[{"id":2}]}`, "tasks", "id BIGINT\n2"},
		{"the same spelling, in a later row", `[{"Tasks":[{"id":1}]},{"tasks":[{"id":2}]}]`, "tasks", "id BIGINT\n2"},
		{"the empty key", `{"":[{"id":1}]}`, "", "id BIGINT\n1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in, err := Read(strings.NewReader(c.input), Options{Place: strings.Split(c.place, ".")})
			if err != nil {
				t.Fatal(err)
			}
			if got := shape(in); got != c.want || in.Open || in.NoPlace != nil {
				t.Errorf("loaded (Open %v, NoPlace %v):\n%s\nwant:\n%s", in.Open, in.NoPlace, got, c.want)
			}
		})
	}
}

func TestRead_NoPlace(t *testing.T) {
	cases := []struct {
		name  string
		input string
		place string
		depth int
		keys  []string
	}{
		{"a misspelled key", `{"total":2,"tasks":[]}`, "taskz", 0, []string{"total", "tasks"}},
		{"a misspelled key below", `{"data":{"items":[],"next":null}}`, "data.itemz", 1, []string{"items", "next"}},
		{"the keys of all rows", "{\"a\":1}\n{\"b\":1,\"a\":2}", "c", 0, []string{"a", "b"}},
		{"two keys in another case", `{"Tasks":[],"TASKS":[]}`, "tasks", 0, []string{"Tasks", "TASKS"}},
		{"a letter outside ASCII has only one case", `{"É":[]}`, "é", 0, []string{"É"}},
		{"rows that are no objects", `[1,2]`, "a", 0, nil},
		{"rows without a key", `[{}]`, "a", 0, nil},
		{"below an array", `{"tasks":[{"id":1}]}`, "tasks.id", 1, nil},
		{"below a number", `[{"a":1},{"a":null}]`, "a.b", 1, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in, err := Read(strings.NewReader(c.input), Options{Place: strings.Split(c.place, ".")})
			if err != nil {
				t.Fatal(err)
			}
			if in.NoPlace == nil {
				t.Fatalf("NoPlace is nil, and the table is %q", shape(in))
			}
			if in.NoPlace.Depth != c.depth || !slices.Equal(in.NoPlace.Keys, c.keys) || in.Open || shape(in) != "" {
				t.Errorf("NoPlace = %+v, Open = %v, table %q; want depth %d, keys %q", *in.NoPlace, in.Open, shape(in), c.depth, c.keys)
			}
		})
	}
}

func TestRead_Columns(t *testing.T) {
	const rows = `[{"id":1,"ID":"x","body":"long","n":2},{"n":3,"extra":{"id":4}},null]`
	cases := []struct {
		name    string
		input   string
		columns []string
		want    string
		names   []string
	}{
		{"every key in either case", rows, []string{"id"}, "id BIGINT | ID VARCHAR\n1 | x\nNULL | NULL\nNULL | NULL", []string{"id", "ID", "body", "n", "extra"}},
		{"the order of the input", rows, []string{"extra", "N"}, "n BIGINT | extra JSON\n2 | NULL\n3 | {\"id\":4}\nNULL | NULL", []string{"id", "ID", "body", "n", "extra"}},
		{"none, as for count(*)", rows, []string{}, "\n\n\n", []string{"id", "ID", "body", "n", "extra"}},
		{"a key that no row has", rows, []string{"due"}, "\n\n\n", []string{"id", "ID", "body", "n", "extra"}},
		{"the column of rows that are no objects", `[{"a":1,"b":2},3]`, []string{"JSON"}, "json JSON\n{\"a\":1,\"b\":2}\n3", []string{"json"}},
		{"a key of rows that turn out to be no objects", `[{"a":1,"b":2},3]`, []string{"a"}, "\n\n", []string{"json"}},
		{"a key of rows that are arrays", "[{\"a\":1}]\n[2]\n[3]", []string{"a"}, "\n\n\n", []string{"json"}},
		{"json as a key", `[{"json":1,"b":2}]`, []string{"json"}, "json BIGINT\n1", []string{"json", "b"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in, err := Read(strings.NewReader(c.input), Options{Columns: c.columns})
			if err != nil {
				t.Fatal(err)
			}
			if got := shape(in); got != c.want {
				t.Errorf("loaded:\n%s\nwant:\n%s", got, c.want)
			}
			if !slices.Equal(in.Names, c.names) {
				t.Errorf("Names = %q, want %q", in.Names, c.names)
			}
		})
	}

	t.Run("at a place", func(t *testing.T) {
		in, err := Read(strings.NewReader(`{"id":0,"t":[{"id":1,"b":2}]}`), Options{Place: []string{"t"}, Columns: []string{"b"}})
		if err != nil {
			t.Fatal(err)
		}
		if got := shape(in); got != "b BIGINT\n2" || !slices.Equal(in.Names, []string{"id", "b"}) {
			t.Errorf("loaded %q with the names %q", got, in.Names)
		}
	})
}

// manyKeys is a log in which every row has a key of its own.
type manyKeys struct {
	rows, at int
	line     []byte
}

func (r *manyKeys) Read(p []byte) (int, error) {
	if len(r.line) == 0 {
		if r.at == r.rows {
			return 0, io.EOF
		}
		r.line = fmt.Appendf(nil, "{\"level\":\"info\",\"attr_%d\":1}\n", r.at)
		r.at++
	}
	n := copy(p, r.line)
	r.line = r.line[n:]
	return n, nil
}

// 20,000 rows with 20,000 keys would be 400 million cells.
func TestRead_ManyKeysTakeNoTable(t *testing.T) {
	in, err := Read(&manyKeys{rows: 20_000}, Options{Columns: []string{"level"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(in.Names) != 20_001 || len(in.Table.Rows) != 20_000 || len(in.Table.Columns) != 1 {
		t.Errorf("%d names, %d rows and %d columns, want 20001, 20000 and 1", len(in.Names), len(in.Table.Rows), len(in.Table.Columns))
	}
}

// D-028: DuckDB refuses one object of more than 16 MiB, or of about 33.5 million
// bytes if a line break follows it.
func TestRead_LargeObject(t *testing.T) {
	const items = 350_000
	item := `{"id":"` + strings.Repeat("x", 90) + `"}`
	input := func() io.Reader {
		return io.MultiReader(
			strings.NewReader(`{"items":[`),
			io.LimitReader(&repeat{text: item + ","}, int64(items*(len(item)+1))),
			strings.NewReader(item+`],"total":1}`+"\n"))
	}
	if size, _ := io.Copy(io.Discard, input()); size < 34_000_000 {
		t.Fatalf("the object has %d bytes, too few to show anything", size)
	}

	in, err := Read(input(), Options{Columns: []string{"total"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := shape(in); got != "total BIGINT\n1" {
		t.Errorf("loaded %q", got)
	}
	in, err = Read(input(), Options{Place: []string{"items"}, Columns: []string{"id"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := len(in.Table.Rows); got != items+1 {
		t.Errorf("%d rows at the place, want %d", got, items+1)
	}
}

// repeat is text again and again, without an end.
type repeat struct {
	text string
	at   int
}

func (r *repeat) Read(p []byte) (int, error) {
	n := 0
	for n < len(p) {
		copied := copy(p[n:], r.text[r.at:])
		n += copied
		r.at = (r.at + copied) % len(r.text)
	}
	return n, nil
}

func TestRead_Limit(t *testing.T) {
	const input = `[{"id":1,"body":"12345678"},{"id":2,"body":"12345678"},{"id":3,"body":"12345678"}]`
	cases := []struct {
		name  string
		input string
		opts  Options
		limit int64
		want  string
		hint  string
	}{
		{"exactly the limit", input, Options{}, 33, "", ""},
		{"a byte more", input, Options{}, 32,
			"quern cannot keep more than 32 bytes of values, and the columns that the query uses hold more: it stopped at row 3, and 90% of that is body",
			"leave out body, filter the input before the pipe, or use DuckDB"},
		{"without the large column", input, Options{Columns: []string{"id"}}, 3, "", ""},
		{"rows that are no objects", `["1234","5678"]`, Options{}, 8,
			"quern cannot keep more than 8 bytes of values, and the columns that the query uses hold more: it stopped at row 2, and 100% of that is json",
			"leave out json, filter the input before the pipe, or use DuckDB"},
		{"an object, then a row that is none", `[{"a":1},"123456"]`, Options{}, 8,
			"quern cannot keep more than 8 bytes of values, and the columns that the query uses hold more: it stopped at row 2, and 100% of that is json",
			"leave out json, filter the input before the pipe, or use DuckDB"},
		{"a row that is no object and is not used", `["x",{"a":"123456789"}]`, Options{Columns: []string{"a"}}, 8,
			"quern cannot keep more than 8 bytes of values, and the columns that the query uses hold more: it stopped at row 2, and 100% of that is a",
			"leave out a, filter the input before the pipe, or use DuckDB"},
		{"rows that are no objects and are not used", `["1234","5678"]`, Options{Columns: []string{"a"}}, 0, "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := read(strings.NewReader(c.input), c.opts, c.limit)
			if c.want == "" {
				if err != nil {
					t.Errorf("error %v, want none", err)
				}
				return
			}
			checkError(t, err, diag.InputTooLarge, c.want, c.hint)
		})
	}

	// It stops inside a value, before all of it is in memory.
	endless := io.MultiReader(strings.NewReader(`[{"a":"`), &repeat{text: "x"})
	_, err := read(endless, Options{}, 1_000_000)
	checkError(t, err, diag.InputTooLarge,
		"quern cannot keep more than 1000000 bytes of values, and the columns that the query uses hold more: it stopped at row 1, and 100% of that is a",
		"leave out a, filter the input before the pipe, or use DuckDB")
}

func checkError(t *testing.T, err error, kind diag.Kind, message, hint string) {
	t.Helper()
	de, ok := errors.AsType[*diag.Error](err)
	if !ok {
		t.Fatalf("error %v is %T, want *diag.Error", err, err)
	}
	if de.Kind != kind || de.Message != message || de.Hint != hint {
		t.Errorf("error\n  %s: %s\n  hint: %s\nwant\n  %s: %s\n  hint: %s", de.Kind, de.Message, de.Hint, kind, message, hint)
	}
	if de.Span != nil {
		t.Errorf("Span = %+v: an input error is not about the SQL text", de.Span)
	}
}
