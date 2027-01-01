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

// A query whose answer is another one than the query asks for is no hint: it
// ends the message if it gets through the binder, and is left out if it stops or
// if the binder cannot tell. Either way the error that comes back has none.
func TestSuggestion_OtherQuery(t *testing.T) {
	const message, other = "quern cannot compare a JSON in this version", "select id from stdin where (meta->>'k') = 'x'"
	stop := diag.Errorf(diag.TypeMismatch, "->> does not take that")
	cases := []struct {
		name  string
		bound func(string) (*diag.Error, bool)
		want  string
	}{
		{"it gets through", func(string) (*diag.Error, bool) { return nil, true }, message + ". As a text: " + other},
		{"it stops", func(string) (*diag.Error, bool) { return stop, true }, message},
		{"the binder cannot tell", func(string) (*diag.Error, bool) { return nil, false }, message},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			first := diag.Errorf(diag.UnsupportedSyntax, message).WithOther("As a text", other)
			asked := ""
			got := suggestion(first, func(sql string) (*diag.Error, bool) { asked = sql; return c.bound(sql) })
			if asked != other {
				t.Errorf("the binder was asked about %q, want %q", asked, other)
			}
			if got.Message != c.want || got.Hint != "" || got.Other != "" || got.Lead != "" {
				t.Errorf("got %+v, want the message %q alone", *got, c.want)
			}
			if first.Other != other || first.Message != message {
				t.Errorf("the error that came in changed: %+v", *first)
			}
		})
	}
	if got := diag.Errorf(diag.UnsupportedSyntax, message).WithOther("As a text", ""); got.Other != "" || got.Lead != "" {
		t.Errorf("WithOther of no query sets %+v", *got)
	}
}

// An error of the binder about a JSON has the query with ->> at the end of its
// message and no hint, because DuckDB answers the query that came in by the JSON
// (testdata/messages has the texts). The query with -> for a key after a dot is a
// hint: DuckDB reads the two alike.
func TestRun_QueryWithTheTextOfAJSONIsNoHint(t *testing.T) {
	const input = `[{"id":"a","meta":{"k":"x","tags":["p"]}}]`
	cases := []struct{ sql, ends, hint string }{
		{"select id from stdin where (meta->'k') = 'x'", ". As a text: select id from stdin where (meta->>'k') = 'x'", ""},
		{"select id from stdin order by meta->'k'", ". As a text: select id from stdin order by meta->>'k'", ""},
		{"select (meta->'k')::int as n from stdin", ". As a text: select (meta->>'k')::int as n from stdin", ""},
		// The query with ->> stops too: upper takes no list.
		{"select upper(meta->'$.tags[*]') from stdin", "quern cannot give a value that holds a JSON to upper in this version: " + "->> reads a value of a JSON as a text, and upper takes a text as any other", ""},
		{"select to_json(meta).k as k from stdin", "as in meta ->> 'owner'", "select (to_json(meta) -> 'k') as k from stdin"},
	}
	for _, c := range cases {
		t.Run(c.sql, func(t *testing.T) {
			_, err := Run(strings.NewReader(input), c.sql, Options{})
			failed, ok := errors.AsType[*Error](err)
			if !ok || failed.Kind != diag.UnsupportedSyntax {
				t.Fatalf("Run(%q): %v, want unsupported-syntax", c.sql, err)
			}
			if !strings.HasSuffix(failed.Message, c.ends) || failed.Hint != c.hint || failed.Other != "" {
				t.Errorf("Run(%q)\n got %q, hint %q, other %q\nwant the end %q, hint %q", c.sql, failed.Message, failed.Hint, failed.Other, c.ends, c.hint)
			}
		})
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
