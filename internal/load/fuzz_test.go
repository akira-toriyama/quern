package load

import (
	"bytes"
	"encoding/json/jsontext"
	"strings"
	"testing"
)

// The scanner is written by hand, so it is checked against two others: itself
// with every token across the end of its buffer, and encoding/json/jsontext.
func FuzzRead(f *testing.F) {
	for _, seed := range []string{
		`[{"a":[1,-0.5e+3,"\u65e5\n\\",true,null],"b":{"c":{}}},{"a":"x"}]`,
		"{\"a\":1}\r\n{\"a\":nan,}\n", "[1,]\n[2]", "\ufeff[{\"\":\"\\ud83d\\ude00\"}]",
		"warning\n[1]", `[{"a":1,"a":2}]`, `{"a":"`, "[-inf,1]", "[\"\xe9\"]", "null", " ", "1 2",
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, input []byte) {
		in, err := Read(bytes.NewReader(input), Options{})
		again, errAgain := Read(&smallReads{text: string(input), size: 1}, Options{})
		if text(err) != text(errAgain) {
			t.Fatalf("at once: %v\nin 1 byte: %v", err, errAgain)
		}
		if err == nil && shape(in) != shape(again) {
			t.Fatalf("at once:\n%s\nin 1 byte:\n%s", shape(in), shape(again))
		}

		// Rows that mix types keep a value as text. JSON of the standard library
		// says what the text of a valid value is.
		want := jsontext.Value(bytes.Clone(input))
		if !want.IsValid() || strings.TrimSpace(string(input)) == "null" {
			return
		}
		err = want.Format(jsontext.CanonicalizeRawInts(false), jsontext.CanonicalizeRawFloats(false), jsontext.PreserveRawStrings(false))
		if err != nil {
			t.Fatal(err)
		}
		in, err = Read(strings.NewReader(`[{"v":`+string(input)+`},{"v":[]},{"v":1}]`), Options{})
		if err != nil {
			if strings.HasPrefix(err.Error(), "quern cannot read arrays and objects nested") {
				return
			}
			t.Fatalf("%q is JSON, but: %v", input, err)
		}
		if got := in.Table.Rows[0][0].Text(); got != string(want) {
			t.Fatalf("%q is kept as\n%s\nwant\n%s", input, got, want)
		}
	})
}

func text(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
