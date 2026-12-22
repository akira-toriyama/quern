package load

import (
	"errors"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
)

// shape prints a loaded input as lines: the columns with their types, then one
// line per row.
func shape(in *Input) string {
	var b strings.Builder
	for i, c := range in.Table.Columns {
		if i > 0 {
			b.WriteString(" | ")
		}
		b.WriteString(c.Name + " " + c.Type.String())
	}
	for _, row := range in.Table.Rows {
		b.WriteString("\n")
		for i, v := range row {
			if i > 0 {
				b.WriteString(" | ")
			}
			b.WriteString(v.Text())
		}
	}
	return b.String()
}

func TestRead(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		want     string
		wantOpen bool
	}{
		{
			name:  "array of objects",
			input: `[{"id":"t-1","lane":"ready"},{"id":"t-2","lane":"done"}]`,
			want:  "id VARCHAR | lane VARCHAR\nt-1 | ready\nt-2 | done",
		},
		{
			name:  "one object is one row",
			input: `{"id":"t-1","n":3}`,
			want:  "id VARCHAR | n BIGINT\nt-1 | 3",
		},
		{
			name:  "objects one after another",
			input: "{\"id\":\"t-1\"}\n{\"id\":\"t-2\"}\n",
			want:  "id VARCHAR\nt-1\nt-2",
		},
		{
			name:  "columns in the order the keys first appear, and NULL for a missing key",
			input: `[{"b":1},{"a":"x","b":2},{"c":true}]`,
			want:  "b BIGINT | a VARCHAR | c BOOLEAN\n1 | NULL | NULL\n2 | x | NULL\nNULL | NULL | true",
		},
		{
			name:  "a JSON null is NULL and does not change the type",
			input: `[{"s":null,"n":null,"b":false},{"s":"x","n":-7,"b":null}]`,
			want:  "s VARCHAR | n BIGINT | b BOOLEAN\nNULL | NULL | false\nx | -7 | NULL",
		},
		{
			name:  "a key that is null in every row has the NULL type",
			input: `[{"closed":null},{"closed":null}]`,
			want:  "closed \"NULL\"\nNULL\nNULL",
		},
		{
			name:  "integers keep every digit",
			input: `[{"n":9007199254740993},{"n":-9223372036854775808},{"n":9223372036854775807}]`,
			want:  "n BIGINT\n9007199254740993\n-9223372036854775808\n9223372036854775807",
		},
		{
			name:  "an integer past 64 bits makes the column JSON, with its digits kept",
			input: `[{"n":1},{"n":9223372036854775808}]`,
			want:  "n JSON\n1\n9223372036854775808",
		},
		{
			name:  "a fraction or an exponent makes the column JSON",
			input: `[{"f":1.50,"e":1e2}]`,
			want:  "f JSON | e JSON\n1.50 | 1e2",
		},
		{
			name:  "mixed types make the column JSON, and a string keeps its quotes there",
			input: `[{"m":1},{"m":"x"},{"m":null}]`,
			want:  "m JSON\n1\n\"x\"\nNULL",
		},
		{
			name:  "nested values are JSON on one line",
			input: "[{\"labels\": [\"a\", \"b\"], \"o\": {\n  \"k\": [1, {\"z\": null}]\n}}]",
			want:  `labels JSON | o JSON` + "\n" + `["a","b"] | {"k":[1,{"z":null}]}`,
		},
		{
			name:  "string escapes are decoded",
			input: `[{"s":"tab\there \u77f3\u81fc \"q\" \\"}]`,
			want:  "s VARCHAR\ntab\there 石臼 \"q\" \\",
		},
		{
			name:  "the empty string is not NULL",
			input: `[{"s":""},{"s":null}]`,
			want:  "s VARCHAR\n\nNULL",
		},
		{name: "empty array", input: `[]`, want: "", wantOpen: true},
		{name: "no input at all", input: "", want: "", wantOpen: true},
		{name: "only space", input: " \n", want: "", wantOpen: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in, err := Read(strings.NewReader(c.input))
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			if got := shape(in); got != c.want {
				t.Errorf("loaded:\n%s\nwant:\n%s", got, c.want)
			}
			if in.Open != c.wantOpen {
				t.Errorf("Open = %v, want %v", in.Open, c.wantOpen)
			}
		})
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("disk on fire") }

func TestRead_Errors(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		wantKind diag.Kind
		wantMsg  string
	}{
		{name: "not JSON", input: `[{"id": oops}]`, wantKind: diag.InputParse, wantMsg: "the input is not valid JSON"},
		{name: "cut off inside an array", input: `[{"id":"t-1"},`, wantKind: diag.InputParse, wantMsg: "the input is not valid JSON"},
		{name: "cut off inside an object", input: `[{"id":`, wantKind: diag.InputParse, wantMsg: "the input is not valid JSON"},
		{name: "a stray bracket", input: `]`, wantKind: diag.InputParse, wantMsg: "the input is not valid JSON"},
		{name: "the same key twice", input: `[{"a":1,"a":2}]`, wantKind: diag.InputParse, wantMsg: "the input is not valid JSON"},
		{name: "array of strings", input: `["a","b"]`, wantKind: diag.UnsupportedSyntax, wantMsg: "row 1 of the input is a string"},
		{name: "a row that is an array", input: `[{"a":1},[1,2]]`, wantKind: diag.UnsupportedSyntax, wantMsg: "row 2 of the input is an array"},
		{name: "a number alone", input: `42`, wantKind: diag.UnsupportedSyntax, wantMsg: "row 1 of the input is a number"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in, err := Read(strings.NewReader(c.input))
			if err == nil {
				t.Fatalf("Read = %q, want an error", shape(in))
			}
			de, ok := errors.AsType[*diag.Error](err)
			if !ok {
				t.Fatalf("error %v is %T, want *diag.Error", err, err)
			}
			if de.Kind != c.wantKind {
				t.Errorf("Kind = %q, want %q (message %q)", de.Kind, c.wantKind, de.Message)
			}
			if !strings.Contains(de.Message, c.wantMsg) {
				t.Errorf("Message = %q, want it to contain %q", de.Message, c.wantMsg)
			}
			if de.Span != nil {
				t.Errorf("Span = %+v: an input error is not about the SQL text", de.Span)
			}
		})
	}
}

// A reader that fails is not the caller's JSON being wrong.
func TestRead_ReaderFailureIsInternal(t *testing.T) {
	_, err := Read(failingReader{})
	de, ok := errors.AsType[*diag.Error](err)
	if !ok {
		t.Fatalf("error %v is %T, want *diag.Error", err, err)
	}
	if de.Kind != diag.Internal || de.Message != "read the input: disk on fire" {
		t.Fatalf("error = %q %q, want internal naming the read error", de.Kind, de.Message)
	}
}
