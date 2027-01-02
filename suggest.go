package quern

import (
	"errors"
	"io"
	"slices"
	"strings"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/bind"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/load"
	"github.com/akira-toriyama/quern/internal/parse"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// This file sees to it that the query in the hint of an error or of a warning
// gets through the parser and the binder, also where the query that came in did
// not. A hint that stops is worse than none. Each stage writes the hint for what
// it found and cannot ask the other stages, so the check is here, where they meet.
//
// It runs nothing. A value of a row can still stop the query of a hint, as it can
// stop any query.

// maxHints is how many corrections one hint takes in. A query with more mistakes
// of one kind than this gets no hint.
const maxHints = 20

// loaded is the input as one query needs it.
type loaded struct {
	src   bind.Source
	place []string
	// columns are the names that were asked for, and nil for all of them.
	columns []string
	exclude []string
}

func (l *loaded) read(input io.Reader, query *ast.Query, opts Options) (*load.Input, error) {
	l.place, l.columns, l.exclude = place(query), bind.Reads(query, Input), bind.Unread(query, Input)
	in, err := load.Read(input, load.Options{Place: l.place, Columns: l.columns, Exclude: l.exclude, Limit: opts.limit})
	if err != nil {
		return nil, err
	}
	l.src = bind.Source{
		Name: Input, Columns: in.Table.Columns, Names: in.Names, Open: in.Open, Zone: opts.Zone,
		Rows: len(in.Table.Rows), Inner: innerKeys(in.Inner), InnerCut: in.InnerCut, Folded: folding(opts.Zone),
	}
	return in, nil
}

// has reports whether what was read is all that query needs.
func (l *loaded) has(query *ast.Query) bool {
	if !slices.Equal(place(query), l.place) {
		return false
	}
	if l.columns == nil {
		// Every column but the excluded ones, which query must not name.
		names := bind.Reads(query, Input)
		return !slices.ContainsFunc(l.exclude, func(left string) bool {
			return names == nil || slices.ContainsFunc(names, func(name string) bool { return value.EqualName(name, left) })
		})
	}
	names := bind.Reads(query, Input)
	// Each name once: a query can have one name thousands of times.
	slices.Sort(names)
	names = slices.Compact(names)
	return names != nil && !slices.ContainsFunc(names, func(name string) bool {
		is := func(other string) bool { return value.EqualName(other, name) }
		// A name that no column of the input has asks for nothing: it is a table, an
		// alias, or one more mistake, which the binder then finds.
		return !slices.ContainsFunc(l.columns, is) && slices.ContainsFunc(l.src.Names, is)
	})
}

// isCommand reports that a hint is a command for the shell, and no query.
func isCommand(hint string) bool {
	return strings.HasPrefix(hint, "quern ") || strings.Contains(hint, " | quern ")
}

// suggestion returns first, the error of a query, with a hint that the parser
// and the binder take. bound binds a query and reports false if it cannot tell,
// which leaves the hint as it is.
//
// The hint of another error of the same kind corrects the hint, so that a query
// with the same mistake twice gets both corrections at once. If the hint stops
// for any other reason, there is no hint, and the message goes on with that
// reason: the reader has two things to correct, and the query that corrects only
// the first would stop again.
func suggestion(first *diag.Error, bound func(sql string) (stop *diag.Error, known bool)) *diag.Error {
	first = withOther(first, bound)
	if first.Hint == "" || isCommand(first.Hint) {
		return first
	}
	out := *first
	seen := []string{first.Hint}
	for range maxHints {
		stop, known := bound(out.Hint)
		switch {
		case !known || stop == nil:
			return &out
		case stop.Kind == first.Kind && stop.Hint != "" && !isCommand(stop.Hint) && !slices.Contains(seen, stop.Hint):
			out.Hint = stop.Hint
			seen = append(seen, stop.Hint)
			continue
		}
		out.Hint = ""
		if stop.Kind != diag.Internal && !strings.Contains(out.Message, stop.Message) {
			out.Message += ". After that, " + stop.Message
		}
		return &out
	}
	out.Hint = ""
	return &out
}

// withOther returns first with its other query, the one whose answer is not what
// the query asks for (diag.Error.Other), at the end of the message. It is left
// out if the parser or the binder stops at it, or if bound cannot tell.
func withOther(first *diag.Error, bound func(sql string) (stop *diag.Error, known bool)) *diag.Error {
	if first.Other == "" {
		return first
	}
	out := *first
	out.Other, out.Lead = "", ""
	if stop, known := bound(first.Other); known && stop == nil {
		out.Message += ". " + first.Lead + ": " + first.Other
	}
	return &out
}

// afterParse is suggestion for the error of the parser, which stops sql before
// the input is read. The input is read for the hint, once: if the hint goes on to
// another one that needs more of the input, that one is not checked.
//
// A hint of the parser can take a word for a column, as `lane = nul` does for
// `lane is nul`. If the input has no such column, the parser reads sql once more
// and is told so: its error is then about the word.
func afterParse(err error, sql string, input io.Reader, opts Options, funcs *fn.Table) error {
	first, ok := errors.AsType[*diag.Error](err)
	if !ok {
		return err
	}
	var in *loaded
	// noColumn says that a hint stopped at a name that no column has.
	noColumn := false
	bound := func(sql string) (stop *diag.Error, known bool) {
		defer func() { noColumn = noColumn || stop != nil && stop.Kind == diag.ColumnNotFound }()
		query, stop := parsed(sql, funcs)
		if stop != nil {
			return stop, true
		}
		if in == nil {
			in = &loaded{}
			got, err := in.read(input, query, opts)
			if err != nil {
				// The error of the query comes first. The input gets its turn when the
				// query is right.
				return nil, false
			}
			if got.NoPlace != nil {
				return asError(bind.PlaceNotFound(query, got.NoPlace.Depth, got.NoPlace.Keys)), true
			}
		} else if !in.has(query) {
			return nil, false
		}
		_, _, bindErr := bind.Bind(query, in.src, funcs)
		return asError(bindErr), true
	}
	out := suggestion(first, bound)
	if !noColumn || in == nil || in.src.Open {
		return out
	}
	absent := func(name string) bool {
		return !slices.ContainsFunc(in.src.Names, func(column string) bool { return value.EqualName(column, name) })
	}
	_, err = parse.WithColumns(sql, refusing(funcs), absent)
	if again, ok := errors.AsType[*diag.Error](err); ok && (again.Message != first.Message || again.Hint != first.Hint) {
		return suggestion(again, bound)
	}
	return out
}

// afterBind is suggestion for the error of the binder, and for that of exec,
// which a value of a row raises. The input is read already, for the query that
// came in, so a hint that needs more of it is not checked. The binder makes such
// a hint from what load found in the input.
func afterBind(err error, in *loaded, funcs *fn.Table) error {
	first, ok := errors.AsType[*diag.Error](err)
	if !ok {
		return err
	}
	again := in.binding(funcs)
	return suggestion(first, func(sql string) (*diag.Error, bool) {
		_, stop, known := again(sql)
		return stop, known
	})
}

// checkedHints leaves out the hint of each warning of exec in warnings whose query
// stops in the parser or the binder: the query sql with the hint in the place of
// the span of the warning. The warning stays, and so does its message: what it
// says happened in this run.
//
// The hint of rows-dropped-by-unnest is a table for FROM, and no text for its
// span, so it is left as it is, as is a hint without a span.
func checkedHints(warnings []diag.Warning, sql string, again binding) []diag.Warning {
	for i, w := range warnings {
		if w.Hint == "" || isCommand(w.Hint) || w.Kind == diag.RowsDroppedByUnnest ||
			w.Span == nil || w.Span.Offset < 0 || w.Span.Length < 0 || w.Span.End() > len(sql) {
			continue
		}
		if _, stop, known := again(sql[:w.Span.Offset] + w.Hint + sql[w.Span.End():]); known && stop != nil {
			warnings[i].Hint = ""
		}
	}
	return warnings
}

// A binding reads and binds a query. known is false if it cannot tell whether
// the query stops.
type binding func(sql string) (bound *plan.Query, stop *diag.Error, known bool)

// binding is a binding over what was read, which is not read again: a query
// that needs more of the input is not known.
func (l *loaded) binding(funcs *fn.Table) binding {
	return func(sql string) (*plan.Query, *diag.Error, bool) {
		query, stop := parsed(sql, funcs)
		if stop != nil {
			return nil, stop, true
		}
		if !l.has(query) {
			return nil, nil, false
		}
		bound, _, err := bind.Bind(query, l.src, funcs)
		return bound, asError(err), true
	}
}

// afterRender is the check for the error that two columns of res have one name,
// whose hint gives one of them another. An alias in the select list can change
// what a name in ORDER BY means, so the hint has to sort by what the query that
// came in sorts by, and not only to get through the binder. One that does not has
// no place, and the message says in words what the hint would have shown.
func afterRender(err error, res *Result) error {
	first, ok := errors.AsType[*diag.Error](err)
	if !ok || first.Hint == "" || res.again == nil {
		return err
	}
	bound, stop, known := res.again(first.Hint)
	if !known || stop == nil && slices.Equal(sortKeys(first.Hint, bound), sortKeys(res.query.Text, res.plan)) {
		return err
	}
	out := *first
	out.Hint = ""
	out.Message += ". Give all but one of them another name with AS"
	return &out
}

// sortKeys returns what q, the plan of sql, sorts by: for each key of ORDER BY
// the column of the input, or the text of the expression. That text is where the
// expression was written, which for an alias is the select list.
func sortKeys(sql string, q *plan.Query) []string {
	for node := q.Root; ; {
		switch n := node.(type) {
		case *plan.Limit:
			node = n.Input
		case *plan.Project:
			node = n.Input
		case *plan.Sort:
			keys := make([]string, len(n.Keys))
			for i, key := range n.Keys {
				span := key.Expr.Pos()
				keys[i] = sql[span.Offset:span.End()]
				if col, ok := key.Expr.(*plan.Column); ok {
					keys[i] = "column " + col.Name
				}
			}
			return keys
		default:
			return nil
		}
	}
}

func parsed(sql string, funcs *fn.Table) (*ast.Query, *diag.Error) {
	query, err := parse.WithFunctions(sql, refusing(funcs))
	if err != nil {
		return nil, asError(err)
	}
	return query, nil
}

// refusing is the refuse of package parse: the error for a function that funcs
// does not have.
func refusing(funcs *fn.Table) func(name ast.Ident) *diag.Error {
	return func(name ast.Ident) *diag.Error { return bind.UnknownFunction(funcs, name) }
}

// asError returns err as a *diag.Error, or nil for no error.
func asError(err error) *diag.Error {
	if err == nil {
		return nil
	}
	if de, ok := errors.AsType[*diag.Error](err); ok {
		return de
	}
	return diag.Errorf(diag.Internal, "%v", err)
}
