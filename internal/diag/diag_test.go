package diag

import (
	"errors"
	"fmt"
	"testing"
)

func TestSpan_Cover(t *testing.T) {
	cases := []struct {
		name string
		a, b Span
		want Span
	}{
		{name: "disjoint, in order", a: Span{Offset: 2, Length: 3}, b: Span{Offset: 10, Length: 4}, want: Span{Offset: 2, Length: 12}},
		{name: "disjoint, reversed", a: Span{Offset: 10, Length: 4}, b: Span{Offset: 2, Length: 3}, want: Span{Offset: 2, Length: 12}},
		{name: "one inside the other", a: Span{Offset: 0, Length: 20}, b: Span{Offset: 5, Length: 2}, want: Span{Offset: 0, Length: 20}},
		{name: "empty span at the end", a: Span{Offset: 4, Length: 1}, b: Span{Offset: 9, Length: 0}, want: Span{Offset: 4, Length: 5}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.a.Cover(c.b); got != c.want {
				t.Fatalf("%+v.Cover(%+v) = %+v, want %+v", c.a, c.b, got, c.want)
			}
		})
	}
}

func TestErrorf_BuildsTheOptionalParts(t *testing.T) {
	err := Errorf(ColumnNotFound, "column %q not found", "priorty").
		At(Span{Offset: 7, Length: 7}).
		WithCandidates("priority").
		WithHint("select priority from stdin")

	if err.Kind != ColumnNotFound {
		t.Errorf("Kind = %q, want %q", err.Kind, ColumnNotFound)
	}
	if got, want := err.Error(), `column "priorty" not found`; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
	if err.Span == nil || *err.Span != (Span{Offset: 7, Length: 7}) {
		t.Errorf("Span = %+v, want {7 7}", err.Span)
	}
	if len(err.Candidates) != 1 || err.Candidates[0] != "priority" {
		t.Errorf("Candidates = %q, want [priority]", err.Candidates)
	}
	if err.Hint != "select priority from stdin" {
		t.Errorf("Hint = %q", err.Hint)
	}
}

// An error with no position keeps a nil Span, so the adapter can leave the
// key out instead of printing a position of 0.
func TestErrorf_HasNoSpanUntilAt(t *testing.T) {
	if err := Errorf(InputParse, "broken"); err.Span != nil {
		t.Fatalf("Span = %+v, want nil", err.Span)
	}
}

func TestCannot(t *testing.T) {
	err := Cannot(Span{Offset: 21, Length: 5}, "group rows (GROUP BY)", Elsewhere)
	if err.Kind != UnsupportedSyntax {
		t.Errorf("Kind = %q, want %q", err.Kind, UnsupportedSyntax)
	}
	if got, want := err.Message, "quern cannot group rows (GROUP BY) in this version: use jq or DuckDB"; got != want {
		t.Errorf("Message = %q, want %q", got, want)
	}
	if err.Span == nil || *err.Span != (Span{Offset: 21, Length: 5}) {
		t.Errorf("Span = %+v, want {21 5}", err.Span)
	}
}

func TestNever(t *testing.T) {
	err := Never(Span{Offset: 21, Length: 5}, "read FETCH", "limit 5 is another way to write fetch first 5 rows only")
	if err.Kind != UnsupportedSyntax {
		t.Errorf("Kind = %q, want %q", err.Kind, UnsupportedSyntax)
	}
	if got, want := err.Message, "quern does not read FETCH: limit 5 is another way to write fetch first 5 rows only"; got != want {
		t.Errorf("Message = %q, want %q", got, want)
	}
}

// Layers return the *Error as a plain error, and the adapter finds it again
// through wrapping.
func TestError_IsFoundThroughWrapping(t *testing.T) {
	err := fmt.Errorf("run: %w", Errorf(Usage, "bad flag"))
	got, ok := errors.AsType[*Error](err)
	if !ok {
		t.Fatalf("errors.AsType did not find the *Error in %v", err)
	}
	if got.Kind != Usage {
		t.Errorf("Kind = %q, want %q", got.Kind, Usage)
	}
}
