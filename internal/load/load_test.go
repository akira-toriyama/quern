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
		name  string
		input string
		want  string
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
			want:  "n HUGEINT\n9007199254740993\n-9223372036854775808\n9223372036854775807",
		},
		{
			name:  "an integer past 64 bits makes the column a HUGEINT, with its digits kept",
			input: `[{"n":1},{"n":9223372036854775808}]`,
			want:  "n HUGEINT\n1\n9223372036854775808",
		},
		{
			name:  "a fraction or an exponent makes the column a DOUBLE, printed as it was written",
			input: `[{"f":1.50,"e":1e2}]`,
			want:  "f DOUBLE | e DOUBLE\n1.50 | 1e2",
		},
		{
			name:  "mixed types make the column JSON, and a string keeps its quotes there",
			input: `[{"m":1},{"m":"x"},{"m":null}]`,
			want:  "m JSON\n1\n\"x\"\nNULL",
		},
		{
			name:  "nested values print as JSON on one line",
			input: "[{\"labels\": [\"a\", \"b\"], \"o\": {\n  \"k\": [1, {\"z\": null}]\n}}]",
			want:  `labels VARCHAR[] | o STRUCT(k JSON[])` + "\n" + `["a","b"] | {"k":[1,{"z":null}]}`,
		},
		{
			name:  "an escape in a nested string becomes its character unless JSON needs it",
			input: `[{"o":["\u65e5\/\ud83d\ude00","\u0022\u005c\u001B\u000A\u007f"]}]`,
			want:  "o VARCHAR[]\n" + `["日/😀","\"\\\u001b\n` + "\x7f" + `"]`,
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
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in, err := Read(strings.NewReader(c.input), Options{})
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			if got := shape(in); got != c.want {
				t.Errorf("loaded:\n%s\nwant:\n%s", got, c.want)
			}
			if in.Open || in.Empty != NotEmpty {
				t.Errorf("Open = %v, Empty = %v for an input with rows", in.Open, in.Empty)
			}
		})
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("disk on fire") }

// A reader that fails is not the caller's JSON being wrong.
func TestRead_ReaderFailureIsInternal(t *testing.T) {
	_, err := Read(failingReader{}, Options{})
	de, ok := errors.AsType[*diag.Error](err)
	if !ok {
		t.Fatalf("error %v is %T, want *diag.Error", err, err)
	}
	if de.Kind != diag.Internal || de.Message != "read the input: disk on fire" {
		t.Fatalf("error = %q %q, want internal naming the read error", de.Kind, de.Message)
	}
}
