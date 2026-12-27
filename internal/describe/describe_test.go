package describe

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/bind"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/load"
	"github.com/akira-toriyama/quern/internal/parse"
	"github.com/akira-toriyama/quern/internal/render"
	"github.com/akira-toriyama/quern/internal/value"
)

var update = flag.Bool("update", false, "rewrite the golden files")

func read(t *testing.T, input string) value.Table {
	t.Helper()
	in, err := load.Read(strings.NewReader(input), load.Options{})
	if err != nil {
		t.Fatalf("read %.100q: %v", input, err)
	}
	return in.Table
}

// cells returns the list for an input as text: for each name, its cells by column.
func cells(t *testing.T, input string) map[string]map[string]string {
	t.Helper()
	list := Table(read(t, input))
	byName := map[string]map[string]string{}
	for _, row := range list.Rows {
		cell := map[string]string{}
		for i, v := range row {
			cell[list.Columns[i].Name] = v.Text()
		}
		byName[row[0].Text()] = cell
	}
	return byName
}

func goldenInputs(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("testdata/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no inputs in testdata: %v", err)
	}
	return files
}

func TestTable(t *testing.T) {
	for _, file := range goldenInputs(t) {
		t.Run(strings.TrimSuffix(filepath.Base(file), ".json"), func(t *testing.T) {
			input, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var got bytes.Buffer
			if err := render.Render(Table(read(t, string(input))), render.Format{}).Write(&got); err != nil {
				t.Fatal(err)
			}
			golden := strings.TrimSuffix(file, ".json") + ".tsv"
			if *update {
				if err := os.WriteFile(golden, got.Bytes(), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatal(err)
			}
			if got.String() != string(want) {
				t.Errorf("got\n%s\nwant\n%s", got.String(), want)
			}
		})
	}
}

// A name of the list, with [1] for [], is an expression that quern binds, and it
// has the type of the list. The mark {} is no SQL, and quern cannot name the
// empty key.
func TestTable_NamesAreSQL(t *testing.T) {
	for _, file := range goldenInputs(t) {
		input, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		table := read(t, string(input))
		for _, row := range Table(table).Rows {
			name, typ := row[0].Text(), row[1].Text()
			if strings.Contains(name, "{}") || name == `""` || strings.HasSuffix(name, `.""`) {
				continue
			}
			sql := "select " + strings.ReplaceAll(name, "[]", "[1]") + " from stdin"
			query, err := parse.Parse(sql)
			if err != nil {
				t.Errorf("%s: %s: %v", file, sql, err)
				continue
			}
			plan, _, err := bind.Bind(query, bind.Source{Name: "stdin", Columns: table.Columns}, fn.Builtins())
			if err != nil {
				t.Errorf("%s: %s: %v", file, sql, err)
				continue
			}
			if got := short(plan.Root.Columns()[0].Type); got != typ {
				t.Errorf("%s: %s has the type %s, and the list says %s", file, sql, got, typ)
			}
		}
	}
}

func TestTable_NoColumns(t *testing.T) {
	list := Table(value.Table{Rows: [][]value.Value{{}, {}}})
	if len(list.Rows) != 0 || len(list.Columns) != 8 {
		t.Errorf("got %d rows and %d columns, want the 8 columns alone", len(list.Rows), len(list.Columns))
	}
}

// rows returns an array of n objects, each with what the function writes.
func rows(n int, object func(i int) string) string {
	parts := make([]string, n)
	for i := range parts {
		parts[i] = "{" + object(i) + "}"
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func TestTable_Values(t *testing.T) {
	long := strings.Repeat("石", 41)
	cases := []struct{ name, input, want string }{
		{"the most frequent first", rows(6, func(i int) string { return fmt.Sprintf(`"v":"%c"`, "abbbcc"[i]) }), `'b' (3), 'c' (2), 'a' (1)`},
		{"five that occur once", rows(5, func(i int) string { return fmt.Sprintf(`"v":"%d"`, i) }), `'0' (1), '1' (1), '2' (1), '3' (1), '4' (1)`},
		{"six that occur once", rows(6, func(i int) string { return fmt.Sprintf(`"v":"%d"`, i) }), `6 different: '0', '1', '2', …`},
		{"six that occur twice on average", rows(12, func(i int) string { return fmt.Sprintf(`"v":"%d"`, i%6) }), `'0' (2), '1' (2), '2' (2), '3' (2), '4' (2), '5' (2)`},
		{"numbers", rows(6, func(i int) string { return fmt.Sprintf(`"v":%d`, 5-i) }), `6 different: 0 to 5`},
		{"numbers that do not fit", rows(300, func(i int) string { return fmt.Sprintf(`"v":%d`, i%150) }), `150 different: 0 to 149`},
		{"numbers of a mixed column", `[{"v":true,"w":{"n":1}},{"w":0},` + rows(6, func(i int) string { return fmt.Sprintf(`"w":{"n":%d.5}`, i) })[1:], `7 different: 0.5 to 5.5`},
		{"times by their instant", rows(6, func(i int) string { return fmt.Sprintf(`"v":"2026-12-16T0%d:00:00+0%d:00"`, i, i*2%7) }), `6 different: '2026-12-16T03:00:00+06:00' to '2026-12-16T04:00:00+01:00'`},
		{"equal numbers", `[{"v":1.0},{"v":1},{"v":1.50}]`, `1.0 (2), 1.50 (1)`},
		{"40 characters", `[{"v":"` + long[3:] + `"}]`, `'` + long[3:] + `' (1)`},
		{"41 characters", `[{"v":"` + long + `"}]`, `'` + long[3:] + `…' (1)`},
		{"five long texts of 3 bytes a character", rows(5, func(i int) string { return fmt.Sprintf(`"v":"%d%s"`, i, long[6:]) }),
			fmt.Sprintf("'0%[1]s' (1), '1%[1]s' (1), '2%[1]s' (1), '3%[1]s' (1), '4%[1]s' (1)", long[6:])},
		{"a quote", `[{"v":"it's"}]`, `'it''s' (1)`},
		{"no value", `[{"v":null}]`, ``},
		{"up to the limit", rows(maxDifferent, func(i int) string { return fmt.Sprintf(`"v":"%d"`, i) }), `10000 different: '0', '1', '2', …`},
		{"past the limit", rows(2*maxDifferent, func(i int) string { return fmt.Sprintf(`"v":"%d"`, i) }), `over 10000 different: '0', '1', '2', …`},
		{"numbers past the limit", rows(2*maxDifferent, func(i int) string { return fmt.Sprintf(`"v":%d`, i) }), `over 10000 different: 0 to 19999`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			list := cells(t, c.input)
			got, ok := list["w.n"]
			if !ok {
				got = list["v"]
			}
			if got["values"] != c.want {
				t.Errorf("values = %s, want %s", got["values"], c.want)
			}
		})
	}
}

// Texts and objects of different keys share a row under {}. The same number is
// one value there, whatever type its key has.
func TestTable_TypesOfSeveralKeys(t *testing.T) {
	list := cells(t, `{"1":{"n":1,"d":"2026-12-16","at":"2026-12-16","t":"2026-12-16"},
		"2":{"n":1.0,"d":"soon","at":"2026-12-16","t":"2026-12-16 08:00:00"},
		"3":{"n":2.5,"d":"2026-12-16","at":"2026-12-16T08:00:00","t":"2026-12-16T08:00:00"}}`)
	for name, want := range map[string][3]string{
		"{}.n": {"BIGINT or DOUBLE", "1 (2), 2.5 (1)", ""},
		"{}.d": {"DATE or VARCHAR", "'2026-12-16' (2), 'soon' (1)", "text because of 'soon' in row 1: 2 of 3 fit %Y-%m-%d"},
		// No key is a VARCHAR here, so no note says why a place is text.
		"{}.at": {"DATE or TIMESTAMP", "'2026-12-16' (2), '2026-12-16T08:00:00' (1)", ""},
		"{}.t":  {"DATE or TIMESTAMP", "'2026-12-16' (1), '2026-12-16 08:00:00' (1), '2026-12-16T08:00:00' (1)", ""},
	} {
		if got := [3]string{list[name]["type"], list[name]["values"], list[name]["note"]}; got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	// The reason for a text is a value of a key that is text: a key of TIMESTAMP has
	// values that the format of a DATE does not read.
	three := cells(t, `[{"1":{"d":"2026-12-16T08:00:00"},"2":{"d":"2026-12-16"},"3":{"d":"2026-12-16"}},
		{"1":{"d":"2026-12-17T08:00:00"},"2":{"d":"2026-12-17"},"3":{"d":"soon"}}]`)["{}.d"]
	if got, want := [2]string{three["type"], three["note"]}, [2]string{"TIMESTAMP or DATE or VARCHAR", "text because of 'soon' in row 2: 3 of 6 fit %Y-%m-%d"}; got != want {
		t.Errorf("{}.d = %q, want %q", got, want)
	}
	mixed := cells(t, `{"1":{"d":[1,"2026-12-16"]},"2":{"d":[1]}}`)["{}.d[]"]
	if want := "mixes 1 text, 2 numbers; the first of another type is '2026-12-16' in row 1"; mixed["note"] != want {
		t.Errorf("the note on %s is %q, want %q", mixed["type"], mixed["note"], want)
	}
}

// Every cell has a limit, so the list of a long input is short.
func TestTable_CellsAreShort(t *testing.T) {
	text := strings.Repeat("a long text ", 20)
	input := rows(400, func(i int) string {
		return fmt.Sprintf(`"often":"%d %s","once":"%d %s","map":{"/%d %s":1},"n":%s%d`, i%200, text, i, text, i, text, strings.Repeat("9", 100), i)
	})
	for name, cell := range cells(t, input) {
		for column, got := range cell {
			if n := len([]rune(got)); n > maxCell+60 {
				t.Errorf("%s: %s has %d characters: %s", name, column, n, got)
			}
		}
	}
}

func TestKeysAreData(t *testing.T) {
	object := func(n int, key, val string) string {
		parts := make([]string, n)
		for i := range parts {
			parts[i] = strings.ReplaceAll(fmt.Sprintf(key, i), "'", `"`) + ":" + strings.ReplaceAll(val, "#", fmt.Sprint(i))
		}
		return "{" + strings.Join(parts, ",") + "}"
	}
	cases := []struct {
		name, input string
		want        bool
	}{
		{"days", object(2, `'2026-12-%d'`, `{"open":1}`), true},
		{"one day", object(1, `'2026-12-%d'`, `{"open":1}`), false},
		{"paths and numbers", object(3, `'src/%d'`, `#`), true},
		{"paths and values of two types", `{"a/1":1,"a/2":"x"}`, false},
		{"packages", `{"@mill/stone":"1.4.0","husk@5":"5.0.0"}`, true},
		{"attributes of XML", `{"@id":"1","+@class":"x"}`, false},
		{"half of them days", `{"2026-12-16":1,"total":1}`, false},
		{"names of different objects", `{"1":{"id":1,"login":"a"},"2":{"sha":"b","ref":"c"},"3":{"url":"d","size":2}}`, false},
		{"a few objects of one shape", object(fewKeys, `'k%d'`, `{"by":"ann","at":1}`), false},
		{"more objects of one shape", object(fewKeys+1, `'k%d'`, `{"by":"ann","at":1}`), true},
		{"objects that share half of their keys", object(fewKeys+1, `'k%d'`, `{"by":"ann","own#":1}`), true},
		{"objects that share less", object(fewKeys+1, `'k%d'`, `{"by":"ann","own#":1,"other#":1}`), false},
		{"lists of objects of one shape", object(fewKeys+1, `'k%d'`, `[{"line":1}]`), true},
		{"a record with many texts", object(manyKeys, `'k%d'`, `"x"`), false},
		{"too many keys to list", object(manyKeys+1, `'k%d'`, `"x"`), true},
		{"too many keys of two types", `{"a":1,` + object(manyKeys+1, `'k%d'`, `"x"`)[1:], false},
		{"rows that share their keys", "[" + strings.Repeat(object(12, `'k%d'`, `1`)+",", 20) + "{}]", false},
		{"rows with keys of their own", rows(20, func(i int) string { return fmt.Sprintf(`"k%d":1`, i) }), true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, got := cells(t, c.input)["{}"]; got != c.want {
				t.Errorf("one row for all keys = %v, want %v", got, c.want)
			}
		})
	}
}

func TestLikeDate(t *testing.T) {
	for text, want := range map[string]bool{
		"22/12/2026": true, "2026/12/22": true, "26-12-16": true, "1.2.2026": true, "22-12-2026 10:00": true, "12/22/26, 10:00": true,
		"1.2.3": false, "10.0.0.1": false, "090-1234-5678": false, "123-45-6789": false, "22/12": false, "22/12-2026": false,
		"22/12/2026x": false, "a": false, "": false, "2026-": false,
	} {
		if got := likeDate(text); got != want {
			t.Errorf("likeDate(%q) = %v, want %v", text, got, want)
		}
	}
}

// The list never fails on what the loader reads. Its names are different, and the
// counts of a place add up.
func FuzzTable(f *testing.F) {
	for _, file := range []string{"mixed", "deep", "lock-file", "names", "case"} {
		input, err := os.ReadFile("testdata/" + file + ".json")
		if err != nil {
			f.Fatal(err)
		}
		f.Add(input)
	}
	f.Add([]byte(`[{"a":NaN,"b\\\"":[]},{"a":"\\","b\\\"":{"":-Infinity}}]`))
	f.Fuzz(func(t *testing.T, input []byte) {
		in, err := load.Read(bytes.NewReader(input), load.Options{})
		if err != nil {
			return
		}
		list := Table(in.Table)
		names := map[string]bool{}
		for _, row := range list.Rows {
			name := row[0].Text()
			if names[name] {
				t.Errorf("two rows for %s", name)
			}
			names[name] = true
			count, missing, nulls, empty := row[2].Int64(), row[3].Int64(), row[4].Int64(), row[5].Int64()
			if min(missing, nulls, empty) < 0 || missing+nulls+empty > count {
				t.Errorf("%s: of %d values, %d are missing, %d null and %d empty", name, count, missing, nulls, empty)
			}
		}
	})
}
