package load

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/value"
)

func pathText(path []Step) string {
	var b strings.Builder
	for i, step := range path {
		if i > 0 {
			b.WriteByte('.')
		}
		b.WriteString(step.Key + strings.Repeat("[]", step.Arrays))
	}
	return b.String()
}

// innerText prints each key as its path, how many objects have it, and how many
// there are.
func innerText(in *Input) string {
	var keys []string
	for _, key := range in.Inner {
		keys = append(keys, fmt.Sprintf("%s %d/%d", pathText(key.Path), key.Has, key.Objects))
	}
	return strings.Join(keys, ", ")
}

func TestRead_Inner(t *testing.T) {
	none := []string{}
	cases := []struct {
		name  string
		input string
		opts  Options
		want  string
		cut   bool
	}{
		{"an envelope", `{"total":3,"items":[{"id":1,"lane":"a"},{"id":2},{"id":3,"lane":null}]}`, Options{Columns: []string{"total"}},
			"items[].id 3/3, items[].lane 2/3", false},
		{"several envelopes", "{\"items\":[{\"id\":1}]}\n{\"items\":[]}\n{\"items\":[{\"id\":2},{\"n\":3}]}", Options{Columns: none},
			"items[].id 2/3, items[].n 1/3", false},
		{"objects in objects", `[{"id":1,"status":{"phase":"x","at":{"day":2}}},{"status":{"at":{}}},{"status":null}]`, Options{Columns: []string{"phase"}},
			"status.phase 1/2, status.at 2/2, status.at.day 1/2", false},
		{"arrays in arrays", `{"grid":[[{"x":1},{"x":2}],[],[{"y":3}]]}`, Options{Columns: none}, "grid[][].x 2/3, grid[][].y 1/3", false},
		{"an object here and an array there", `[{"o":{"a":1}},{"o":[{"a":2},{"a":3}]},{"o":4}]`, Options{Columns: none}, "o.a 1/1, o[].a 2/2", false},
		{"keys in another order, and some missing", `[{"o":{"a":1,"b":1,"c":1}},{"o":{"c":1,"a":1}},{"o":{"b":1}}]`, Options{Columns: none},
			"o.a 2/3, o.b 2/3, o.c 2/3", false},
		{"keys that differ in case, and an escape", `{"o":{"id":1,"ID":2,"\u0061":3,"":4}}`, Options{Columns: none}, "o.id 1/1, o.ID 1/1, o.a 1/1, o. 1/1", false},
		{"nothing inside", `[{"a":1,"b":[1,"x",null],"c":{},"d":[[],[{}]]}]`, Options{Columns: none}, "", false},

		{"not inside a used column", `[{"o":{"a":1},"p":{"b":1}}]`, Options{Columns: []string{"O"}}, "p.b 1/1", false},
		{"every column is used", `[{"o":{"a":1}}]`, Options{}, "", false},
		{"an excluded column", `[{"o":{"a":1},"p":{"b":1}}]`, Options{Exclude: []string{"o"}}, "o.a 1/1", false},
		{"beside a column json, for which all values are kept", `[{"json":{"a":1},"o":{"b":1}}]`, Options{Columns: []string{"json"}}, "o.b 1/1", false},

		{"from a place", `{"meta":{"lane":1},"tasks":[{"id":1,"o":{"lane":2}},{"id":2}]}`, Options{Place: []string{"tasks"}, Columns: []string{"id"}},
			"o.lane 1/1", false},
		{"from a deeper place, which is another envelope", `[{"d":{"t":{"items":[{"id":1}]}}},{"d":{"x":{"y":1},"t":{"items":[{"id":2}]}}}]`,
			Options{Place: []string{"d", "t"}, Columns: none}, "items[].id 2/2", false},
		{"from a place in another case", `{"Tasks":[{"o":{"a":1}}],"tasks":[{"o":{"b":1}}]}`, Options{Place: []string{"tasks"}, Columns: none}, "o.b 1/1", false},
		{"from a place that is not there", `{"tasks":[{"o":{"a":1}}]}`, Options{Place: []string{"items"}, Columns: none}, "", false},
		{"from a place without rows", `{"tasks":[],"o":{"a":1}}`, Options{Place: []string{"tasks"}, Columns: none}, "", false},

		{"rows that are arrays", `[[{"a":1},{"a":2}],[[{"b":3}]]]`, Options{Columns: none}, "json[].a 2/2, json[][].b 1/1", false},
		{"rows of which some are objects", `[{"a":1,"o":{"b":1}},{"a":2},null,3,[{"c":1}]]`, Options{Columns: none},
			"json.a 2/2, json.o 1/2, json.o.b 1/1, json[].c 1/1", false},
		{"the same, and the query names a column", `[{"a":1,"o":{"b":1}},3]`, Options{Columns: []string{"a"}}, "json.a 1/1, json.o 1/1, json.o.b 1/1", false},
		{"the same, and that column has keys", `[{"a":1,"o":{"b":1}},3]`, Options{Columns: []string{"o"}}, "json.a 1/1, json.o 1/1", true},
		{"the same, and the query uses the rows", `[{"a":1,"o":{"b":1}},3]`, Options{Columns: []string{"json"}}, "", false},
		{"several arrays that are one row each", "[{\"a\":1}]\n[2]", Options{Columns: none}, "", true},
		{"the same without a key", "[1]\n[[2]]", Options{Columns: none}, "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for how, r := range map[string]io.Reader{"at once": strings.NewReader(c.input), "in 1 byte": &smallReads{text: c.input, size: 1}} {
				in, err := Read(r, c.opts)
				if err != nil {
					t.Fatalf("%s: %v", how, err)
				}
				if got := innerText(in); got != c.want || in.InnerCut != c.cut {
					t.Errorf("%s: inner keys %q, cut %v; want %q, cut %v", how, got, in.InnerCut, c.want, c.cut)
				}
			}
		})
	}
}

// Each limit by itself: the most that is remembered, and one more.
func TestRead_InnerLimits(t *testing.T) {
	// object returns an object with n keys, each with the value inside.
	object := func(n int, inside string) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, `,"k%d":%s`, i, inside)
		}
		return "{" + strings.TrimPrefix(b.String(), ",") + "}"
	}
	nested := func(depth int) string { return strings.Repeat(`{"a":`, depth) + "1" + strings.Repeat("}", depth) }
	// The column o with 399 keys, each with 24 inside, and the column p with 23 keys
	// are 10,000 places.
	const inner, outer = 24, maxInner / 25
	cases := []struct {
		name  string
		input string
		want  int
		cut   bool
	}{
		{"the most keys of one place", `{"o":` + object(maxInnerKeys, "1") + `}`, maxInnerKeys, false},
		{"one key more", `{"o":` + object(maxInnerKeys+1, "1") + `}`, maxInnerKeys, true},
		{"the same keys again", `[{"o":` + object(maxInnerKeys, "1") + `},{"o":` + object(maxInnerKeys, "1") + `}]`, maxInnerKeys, false},
		{"the most columns", object(maxInnerKeys, `{"x":1}`), maxInnerKeys, false},
		{"one column more", object(maxInnerKeys+1, `{"x":1}`), maxInnerKeys, true},
		{"the most columns, and one without a key inside", object(maxInnerKeys, `{"x":1}`) + `{"last":1}`, maxInnerKeys, false},
		{"the most places", `{"o":` + object(outer-1, object(inner, "1")) + `,"p":` + object(inner-1, "1") + `}`, maxInner - 2, false},
		{"one place more", `{"o":` + object(outer-1, object(inner, "1")) + `,"p":` + object(inner, "1") + `}`, maxInner - 2, true},
		{"the deepest key", nested(maxInnerDepth), maxInnerDepth - 1, false},
		{"a deeper key", nested(maxInnerDepth + 1), maxInnerDepth - 1, true},
		{"the longest key", `{"o":{"` + strings.Repeat("k", maxInnerName) + `":1}}`, 1, false},
		{"a longer key", `{"o":{"` + strings.Repeat("k", maxInnerName+1) + `":1}}`, 0, true},
		{"rows that are no objects, with one key more", `[` + object(maxInnerKeys+1, "1") + `,2]`, maxInnerKeys, true},
		{"rows that are no objects, with a longer key", `[{"` + strings.Repeat("k", maxInnerName+1) + `":1},2]`, 0, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in, err := Read(strings.NewReader(c.input), Options{Columns: []string{}})
			if err != nil {
				t.Fatal(err)
			}
			if len(in.Inner) != c.want || in.InnerCut != c.cut {
				t.Errorf("%d inner keys, cut %v; want %d, cut %v", len(in.Inner), in.InnerCut, c.want, c.cut)
			}
		})
	}

	// An object whose keys are data does not hide what comes after it.
	in, err := Read(strings.NewReader(`{"packages":`+object(5_000, `{"version":"1","license":"MIT"}`)+`,"items":[{"lane":"a"}]}`), Options{Columns: []string{"lane"}})
	if err != nil {
		t.Fatal(err)
	}
	if last := innerText(&Input{Inner: in.Inner[len(in.Inner)-1:]}); last != "items[].lane 1/1" || !in.InnerCut {
		t.Errorf("the last inner key is %q, cut %v; want items[].lane 1/1, cut true", last, in.InnerCut)
	}
}

// typePaths are the paths of the keys inside a type, in the order of Input.Inner.
func typePaths(typ value.Type, path []Step) []string {
	var paths []string
	for _, field := range typ.Fields {
		at := append(slices.Clone(path), Step{Key: field.Name})
		paths = append(append(paths, pathText(at)), typePaths(field.Type, at)...)
	}
	if typ.Elem != nil {
		path = slices.Clone(path)
		path[len(path)-1].Arrays++
		paths = append(paths, typePaths(*typ.Elem, path)...)
	}
	return paths
}
