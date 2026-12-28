package quern

import (
	"errors"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/parse"
)

// hintRows has an x that is null in row 3, a v that is a text of a number, and
// a t that is no year in row 2.
const hintRows = `[{"x":1,"v":"9","t":"2026"},{"x":2,"v":"10","t":"x"},{"x":null,"v":"8","t":"2027"}]`

// The hint of a warning of exec gets through the parser and the binder, as that
// of an error of theirs does: the query with the hint in the place of the span of
// the warning. Where it would stop, the warning has no hint.
func TestRun_HintOfAWarningGetsThroughTheBinder(t *testing.T) {
	for _, c := range []struct {
		sql  string
		kind diag.WarningKind
		// hint says that the warning has one.
		hint bool
	}{
		// HAVING writes the group again, and the hint tests the group as a whole.
		{"select count(*) as c from stdin group by x <= 1 having x <= 1", diag.RowsDroppedByNull, true},
		// contains takes no number. Whether the query means the text with the largest
		// number or that number, written another way, no hint can tell.
		{"select contains('a', max(v)) as c from stdin", diag.ComparedAsText, false},
	} {
		res, err := Run(strings.NewReader(hintRows), c.sql, Options{})
		if err != nil {
			t.Fatalf("%s: %v", c.sql, err)
		}
		if len(res.Warnings) != 1 || res.Warnings[0].Kind != c.kind {
			t.Errorf("%s: warnings %+v, want one of %s", c.sql, res.Warnings, c.kind)
			continue
		}
		w := res.Warnings[0]
		if (w.Hint != "") != c.hint {
			t.Errorf("%s: hint %q, want one %v", c.sql, w.Hint, c.hint)
		}
		if w.Hint == "" {
			continue
		}
		fixed := c.sql[:w.Span.Offset] + w.Hint + c.sql[w.Span.End():]
		if _, err := Run(strings.NewReader(hintRows), fixed, Options{}); err != nil {
			t.Errorf("%s\n    the hint stops: %s: %v", c.sql, fixed, err)
		}
	}
}

// The hint of an error that a value raised gets through the parser and the
// binder, as that of an error of theirs does, and runs.
func TestRun_HintOfAnErrorOfAValueGetsThroughTheBinder(t *testing.T) {
	for _, sql := range []string{
		// strptime groups, and the select list or ORDER BY writes it again.
		"select strptime(t, '%Y') as d from stdin group by strptime(t, '%Y')",
		"select count(*) as c from stdin group by strptime(t, '%Y') order by strptime(t, '%Y')",
		// A constant cast in GROUP BY and in HAVING, whose side reads the group.
		"select count(*) as c from stdin group by x > 1 or cast('zz' as bigint) > 1 having (x > 1 or cast('zz' as bigint) > 1) is not false",
		// Two items of a query in FROM with the same text.
		"select s.k::int as a, s.k2::int as b from (select upper(t) as k, upper(t) as k2 from stdin) s",
	} {
		_, err := Run(strings.NewReader(hintRows), sql, Options{})
		e, ok := errors.AsType[*Error](err)
		if !ok || e.Kind != diag.Conversion || e.Hint == "" {
			t.Errorf("%s: %v, want an error that a value does not convert, with a hint", sql, err)
			continue
		}
		if _, err := Run(strings.NewReader(hintRows), e.Hint, Options{}); err != nil {
			t.Errorf("%s\n    the hint stops: %s: %v", sql, e.Hint, err)
		}
	}
}

// Where the hint of an error stops for another reason than one more error of the
// same kind, there is no hint, and the message goes on with that reason.
func TestSuggestion_HintThatStops(t *testing.T) {
	first := diag.Errorf(diag.Conversion, "the string 'x' cannot be converted to INTEGER").WithHint("select try_cast(t as integer) as k from stdin")
	stop := diag.Errorf(diag.ColumnNotFound, "the query does not group by t")
	got := suggestion(first, func(string) (*diag.Error, bool) { return stop, true })
	if want := first.Message + ". After that, " + stop.Message; got.Hint != "" || got.Message != want {
		t.Errorf("hint %q, message %q, want no hint and %q", got.Hint, got.Message, want)
	}
}

// checkedHints leaves out a hint whose query stops in the binder, and keeps one
// that gets through it, one without a span, and the table of FROM that
// rows-dropped-by-unnest suggests, which is no text for its span.
func TestCheckedHints(t *testing.T) {
	const sql = "select n from stdin where n > 1"
	query, err := parse.Parse(sql)
	if err != nil {
		t.Fatal(err)
	}
	var in loaded
	if _, err := in.read(strings.NewReader(board), query, Options{}); err != nil {
		t.Fatal(err)
	}
	at := func(text string) *diag.Span {
		return &diag.Span{Offset: strings.Index(sql, text), Length: len(text)}
	}
	for _, c := range []struct {
		w    diag.Warning
		kept bool
	}{
		{diag.Warning{Kind: diag.RowsDroppedByNull, Span: at("n > 1"), Hint: "coalesce(n, 0) > 1"}, true},
		{diag.Warning{Kind: diag.RowsDroppedByNull, Span: at("n > 1"), Hint: "coalesce(nn, 0) > 1"}, false},
		{diag.Warning{Kind: diag.RowsDroppedByNull, Span: at("n > 1"), Hint: "coalesce(n, 0) >"}, false},
		{diag.Warning{Kind: diag.ComparedAsText, Hint: "try_cast(nn as double)"}, true},
		{diag.Warning{Kind: diag.RowsDroppedByUnnest, Span: at("n"), Hint: "left join unnest(labels) as u(x) on true"}, true},
	} {
		c.w.Message = "what happened"
		got := checkedHints([]diag.Warning{c.w}, sql, in.binding(fn.Builtins()))
		if kept := got[0].Hint != ""; kept != c.kept {
			t.Errorf("%s: hint %q kept %v, want %v", c.w.Kind, c.w.Hint, kept, c.kept)
		}
		if got[0].Message != c.w.Message {
			t.Errorf("%s: message %q, want %q", c.w.Kind, got[0].Message, c.w.Message)
		}
	}
}
