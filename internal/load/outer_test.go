package load

import (
	"fmt"
	"strings"
	"testing"
)

// An input that is one object says where the longest list of objects in it is,
// whether the query uses the column of that list or not.
func TestRead_Outer(t *testing.T) {
	none := []string{}
	envelope := `{"total":3,"tasks":[{"id":1},{"id":2},null,{"id":3}],"labels":["a","b","c","d"]}`
	for _, c := range []struct {
		name  string
		input string
		opts  Options
		want  string
	}{
		{"an envelope", envelope, Options{Columns: none}, "tasks 3"},
		{"an envelope, and the query uses the list", envelope, Options{Columns: []string{"tasks"}}, "tasks 3"},
		{"an envelope, and the query uses every column", envelope, Options{}, "tasks 3"},
		{"a list in an object", `{"meta":{"runs":[{"id":1},{"id":2}]},"tasks":[{"id":1}]}`, Options{Columns: none}, "meta.runs 2"},
		{"a list in an object that the query uses", `{"meta":{"runs":[{"id":1},{"id":2}]},"tasks":[{"id":1}]}`, Options{Columns: []string{"meta"}}, "meta.runs 2"},
		{"the first of two as long", `{"a":[{"id":1}],"b":[{"id":2}]}`, Options{Columns: none}, "a 1"},
		{"objects beside other values", `{"items":[1,{"id":1},"x",{"id":2}]}`, Options{Columns: none}, "items 2"},
		{"a list in a list", `{"grid":[[{"x":1},{"x":2}]],"tasks":[{"id":1}]}`, Options{Columns: none}, "tasks 1"},
		{"a list in the objects of a list", `{"tasks":[{"runs":[{"n":1},{"n":2},{"n":3}]}]}`, Options{Columns: none}, "tasks 1"},
		{"no list of objects", `{"labels":["a"],"meta":{"n":1},"empty":[]}`, Options{Columns: none}, "none"},
		{"a line of its own", "{\"tasks\":[{\"id\":1}]}\n", Options{Columns: none}, "tasks 1"},

		{"an array of one object", `[{"tasks":[{"id":1}]}]`, Options{Columns: none}, "nil"},
		{"two objects", "{\"tasks\":[{\"id\":1}]}\n{\"tasks\":[]}", Options{Columns: none}, "nil"},
		{"a place", `{"meta":{"tasks":[{"id":1}]}}`, Options{Columns: none, Place: []string{"meta"}}, "nil"},
		{"null", `null`, Options{Columns: none}, "nil"},
	} {
		t.Run(c.name, func(t *testing.T) {
			in, err := Read(strings.NewReader(c.input), c.opts)
			if err != nil {
				t.Fatal(err)
			}
			got := "nil"
			if o := in.Outer; o != nil {
				got = "none"
				if o.List != nil {
					got = fmt.Sprintf("%s %d", strings.Join(o.List, "."), o.Objects)
				}
			}
			if got != c.want {
				t.Errorf("Outer = %s, want %s", got, c.want)
			}
		})
	}
}
