package fn

import (
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/load"
	"github.com/akira-toriyama/quern/internal/value"
)

// loadedRows is an input that package load reads and types, for the functions
// that look into nested values. The want of a callCase over it is the type of the
// result and then a JSON array of the result of each row.
const loadedRows = `[
{"id":1,"s":"abc","js":"{\"a\":[1,2.50,{\"b\":null}],\"a\":2,\"A\":3}","n":5,"neg":-3,"x":2.5,"b":true,"day":"2026-01-02","ts":"2026-01-02T03:04:05Z","t":"03:04:05","u":"550E8400-E29B-41D4-A716-446655440000",
 "tags":["b","a"],"nums":[2,null,1],"xs":[1.5,2],"bs":[true,false],"days":["2026-01-02","2025-01-01"],"lists":[["b"],[]],"objs":[{"k":2},{"k":1}],"nn":[null,null],"e":[],"mx":[1,"a",null,{"z":1.50}],"two":[true,1,1.0,"1",null,true],"same":[1.0,null,1e0],
 "o":{"a":1,"b":{"c":"x"},"d":"2026-01-02","ts":"2026-01-02T03:04:05Z","p":12.50,"q":"it's \"q\"","z":null},"gap":{"a":1,"b":{"c":null,"d":2}},"eo":{},"none":null,"mixed":"V-1","mo":{"a":1.50,"b":[1]}},
{"id":2,"s":null,"js":"[-1]","n":null,"neg":4,"x":null,"b":null,"day":null,"ts":null,"t":null,"u":null,
 "tags":[],"nums":[],"xs":[],"bs":[],"days":[],"lists":[],"objs":[],"nn":[],"e":[],"mx":[],"two":["x"],"same":[],
 "o":{"a":null,"b":{"c":null},"d":null,"ts":null,"p":null,"q":null,"z":[1]},"gap":{"z":[{"x":1},{"y":null}],"b":{}},"eo":{},"none":null,"mixed":7.50,"mo":"text"},
{"id":3,"o":null,"mo":null}
]`

// loadedCall returns the results of a call as the type and a JSON array.
func loadedCall(t *testing.T, sql string) (string, error) {
	t.Helper()
	in, err := load.Read(strings.NewReader(loadedRows), load.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var results []value.Value
	var typ value.Type
	for _, row := range in.Table.Rows {
		columns := map[string]callColumn{}
		for i, c := range in.Table.Columns {
			columns[c.Name] = callColumn{c.Type, row[i]}
		}
		var v value.Value
		if v, typ, err = evalCall(t, sql, columns); err != nil {
			return "", err
		}
		results = append(results, v)
	}
	list := value.ListOf(typ)
	text, ok := timesAsText(list)
	if !ok {
		t.Fatalf("the result has the type %s", typ)
	}
	v, err := value.Cast(value.List(results), list, text, callZone)
	if err != nil {
		t.Fatal(err)
	}
	return typ.String() + " " + string(document(v, text).append(nil)), nil
}

func runLoadedCases(t *testing.T, cases []callCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.sql, func(t *testing.T) {
			got, err := loadedCall(t, c.sql)
			if c.fails != "" {
				if err == nil {
					t.Fatalf("the result is %s, want the error %s", got, c.fails)
				}
				if de := asDiag(t, err); de.Kind != c.fails {
					t.Fatalf("the error is %s (%s), want %s", de.Kind, de.Message, c.fails)
				}
				return
			}
			if err != nil || got != c.want {
				t.Fatalf("the result is %s (%v)\nwant %s", got, err, c.want)
			}
		})
	}
}
