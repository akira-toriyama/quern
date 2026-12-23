package load

import (
	"fmt"
	"io"
	"runtime"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
)

func TestRead_Limit(t *testing.T) {
	const input = `[{"id":1,"body":"12345678"},{"id":2,"body":"12345678"},{"id":3,"body":"12345678"}]`
	const at = `{"large":"1234567890","t":` + input + `}`
	// A row, and a value of the column json or of a column that is there already.
	const row, value = rowSize, cellSize + valueSize
	const begin = "quern cannot keep values that take more than "
	const middle = " bytes of memory, and the columns that the query uses take more: "
	const next = ", filter the input before the pipe, or use DuckDB"
	all := int64(3*row + 6*value + 2*placeSize + 33)
	strs := int64(2*(row+value) + 12)
	cases := []struct {
		name  string
		input string
		opts  Options
		limit int64
		want  string
		hint  string
	}{
		{"exactly the limit", input, Options{}, all, "", ""},
		{"a byte more", input, Options{}, all - 1, "it stopped at row 3, and 10% of that is body", "leave out body"},
		{"without the large column", input, Options{Columns: []string{"id"}}, 3*(row+value) + placeSize + 3, "", ""},
		{"with the large column excluded", input, Options{Exclude: []string{"body"}}, 3*(row+value) + placeSize + 3, "", ""},
		{"at a place", at, Options{Place: []string{"t"}}, all, "", ""},
		{"at a place, a byte more", at, Options{Place: []string{"t"}}, all - 1, "it stopped at row 3, and 10% of that is body", "leave out body"},
		{"at a place, without the large column", at, Options{Place: []string{"t"}, Columns: []string{"id"}}, 3*(row+value) + placeSize + 3, "", ""},
		{"rows that are no objects", `["1234","5678"]`, Options{}, strs, "", ""},
		{"rows that are no objects, a byte more", `["1234","5678"]`, Options{}, strs - 1, "it stopped at row 2, and 100% of that is json", "leave out json"},
		{"an object, then a row that is none", `[{"a":1},"123456"]`, Options{}, 1200, "it stopped at row 2, and 100% of that is json", "leave out json"},
		{"a row that is no object and is not used", `["x",{"a":"123456789"}]`, Options{Columns: []string{"a"}}, 2*row + cellSize + value + placeSize + 10,
			"it stopped at row 2, and 8% of that is a", "leave out a"},
		{"rows that are no objects and are not used", `["1234","5678"]`, Options{Columns: []string{"a"}}, 2 * (row + value), "", ""},
		{"a row that is null", `[{"a":"1234"},null,{"a":"1"}]`, Options{}, row + value + placeSize + 6, "it stopped at row 3, and 13% of that is a", "leave out a"},
		{"a column that few rows have", `[{"a":1},{"b":1},{"c":1}]`, Options{}, 3*(row+value) + 3*placeSize + 3,
			"each of the 3 rows has a place for all 3 columns", "select fewer columns"},
		{"a field that few objects have", `[{"o":{"a":1}},{"o":{"b":1}}]`, Options{}, 2*(row+value) + 3*placeSize + 2*valueSize + 14,
			"the objects in o have too many different keys", "leave out o"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := newReader(strings.NewReader(c.input), c.opts, c.limit).input()
			if c.want == "" {
				if err != nil {
					t.Errorf("error %v, want none", err)
				}
				return
			}
			checkError(t, err, diag.InputTooLarge, fmt.Sprint(begin, c.limit, middle, c.want), c.hint+next)
		})
	}

	// It stops inside a value, before all of it is in memory.
	endless := io.MultiReader(strings.NewReader(`[{"a":"`), &repeat{text: "x"})
	_, err := newReader(endless, Options{}, 1_000_000).input()
	checkError(t, err, diag.InputTooLarge, begin+"1000000"+middle+"it stopped at row 1, and 99% of that is a", "leave out a"+next)
}

// What the limit counts is the memory that the loaded table takes, and never
// less. It counts the cells of the rows and the places too, which are free again
// by then.
func TestSize_IsTheMemory(t *testing.T) {
	several := func(n int, row string) string { return "[" + strings.Repeat(row+",", n-1) + row + "]" }
	var keys, listKeys strings.Builder
	for i := range 20_000 {
		fmt.Fprintf(&keys, `"k%d":"v",`, i)
		fmt.Fprintf(&listKeys, `"k%d":[[[[["v"]]]]],`, i)
	}
	cases := []struct{ name, input string }{
		{"numbers", several(100_000, `{"n":1}`)},
		{"texts", several(30_000, `{"s":"`+strings.Repeat("x", 200)+`"}`)},
		{"texts with line breaks", several(30_000, `{"id":1,"s":"`+strings.Repeat(`a line\n`, 100)+`"}`)},
		{"ten columns", several(20_000, `{"a":1,"b":2,"c":3,"d":4,"e":5,"f":6,"g":7,"h":8,"i":9,"j":0}`)},
		{"one long list", `[{"n":[` + strings.Repeat("1,", 200_000) + `1]}]`},
		{"objects", several(30_000, `{"o":{"a":1,"b":{"c":"x"}}}`)},
		{"objects with few keys of many", `[{"o":{"a":1,"b":1,"c":1,"d":1,"e":1,"f":1,"g":1,"h":1}},` + several(30_000, `{"o":{}}`)[1:]},
		{"many keys", `[{"o":{` + keys.String() + `"k":1}}]`},
		{"many keys with lists in lists", `[{"o":{` + listKeys.String() + `"k":1}}]`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			before := heap()
			rd := newReader(strings.NewReader(c.input), Options{}, maxKept)
			in, err := rd.input()
			if err != nil {
				t.Fatal(err)
			}
			counted := rd.kept.size
			rd = nil
			used := heap() - before
			runtime.KeepAlive(in)
			if share := float64(used) / float64(counted); share < 0.3 || share > 1.1 {
				t.Errorf("counted %d bytes, and the table takes %d: %.2f of it", counted, used, share)
			}
		})
	}
}

func heap() int64 {
	runtime.GC()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return int64(m.HeapAlloc) // #nosec G115 -- less than the memory of any computer
}
