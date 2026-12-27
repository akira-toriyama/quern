package exec

import (
	"regexp"
	"strings"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// aggregated reports what an aggregate did that its value does not show: min or
// max of texts that are numbers or dates (diag.ComparedAsText), and arg_max or
// arg_min that skipped the row at the end because its value is NULL
// (diag.ArgSkippedNull). Each warning is about one call, and comes once however
// many groups it is about.
func aggregated(f *facts) []diag.Warning {
	if f.agg == nil {
		return nil
	}
	var out []diag.Warning
	c := f.run.quiet(f.agg.Input)
	for i := range f.agg.Calls {
		call := &f.agg.Calls[i]
		var w *diag.Warning
		switch call.Func.Name {
		case "min", "max":
			w = f.extremeText(c, call)
		case "arg_max", "arg_min":
			w = f.skippedNull(c, call)
		}
		if w != nil {
			out = append(out, *w)
		}
	}
	return out
}

// groupsOf calls each for the rows of each group that a call takes: those for
// which its FILTER is true. vals are the arguments in a row.
func (f *facts) groupsOf(c compiler, call *plan.AggCall, each func(group int, vals []value.Value)) bool {
	args := make([]evaluator, len(call.Args))
	for i, arg := range call.Args {
		var err error
		if args[i], err = c.compile(arg); err != nil {
			return false
		}
	}
	var filter evaluator
	if call.Filter != nil {
		var err error
		if filter, err = c.compile(call.Filter); err != nil {
			return false
		}
	}
	vals := make([]value.Value, len(args))
	for at, row := range f.aggIn.vals {
		if filter != nil && !holds(filter, row) {
			continue
		}
		for i, arg := range args {
			v, err := arg(row)
			if err != nil {
				return false
			}
			vals[i] = v
		}
		each(f.groupOf[at], vals)
	}
	return true
}

// inGroups says in which groups a warning about a call is, with the first of them:
// nothing without GROUP BY, where there is one.
func (f *facts) inGroups(groups []int) string {
	if len(f.agg.Groups) == 0 {
		return ""
	}
	first := f.ofGroups().name(groups[0])
	if len(groups) == 1 {
		return "in 1 group, " + first + ", "
	}
	return "in " + many(len(groups), "group") + ", the first " + first + ", "
}

// extremeText returns the warning for min or max of a text of the input whose
// values are all numbers, or all dates in a form that quern does not read, if
// that could change the answer in a group. Of numbers it knows: the text that is
// the largest is not the largest number. Of dates it does not know, because it
// does not choose a format, so a group of two different dates counts.
//
// It decides in each group, and a hint is for all of them: the cast to a number
// makes NULL of a text in another group that is no number, and the format of a
// date stops at one that is no such date. Neither is offered then, and the
// message says why.
func (f *facts) extremeText(c compiler, call *plan.AggCall) *diag.Warning {
	if len(call.Args) != 1 || call.Args[0].Type().Kind != value.KindVarchar || !c.fromInput(call.Args[0]) {
		return nil
	}
	sign := 1
	if call.Func.Name == "min" {
		sign = -1
	}
	type extremes struct {
		text, number string
		num          value.Value
		dates        map[string]bool
		numbers      bool
	}
	groups := make([]*extremes, len(f.first))
	var texts []string
	ok := f.groupsOf(c, call, func(g int, vals []value.Value) {
		if vals[0].IsNull() {
			return
		}
		text := vals[0].Str()
		texts = append(texts, text)
		e := groups[g]
		if e == nil {
			e = &extremes{text: text, numbers: true, dates: map[string]bool{}}
			groups[g] = e
		} else if sign*strings.Compare(text, e.text) > 0 {
			e.text = text
		}
		if e.numbers {
			if n, isNumber := numberText.read(text, c.run.zone); !isNumber {
				e.numbers = false
			} else if e.number == "" || sign*value.Compare(n, e.num) > 0 {
				e.number, e.num = text, n
			}
		}
		if e.dates != nil && kindOfText(text) == otherDateText {
			e.dates[text] = true
		} else {
			e.dates = nil
		}
	})
	if !ok {
		return nil
	}
	var numbers, dates []int
	var example *extremes
	for g, e := range groups {
		switch {
		case e == nil:
		case e.numbers:
			if n, _ := numberText.read(e.text, c.run.zone); value.Compare(n, e.num) != 0 {
				numbers = append(numbers, g)
				if example == nil {
					example = e
				}
			}
		case len(e.dates) > 1:
			dates = append(dates, g)
		}
	}
	arg := call.Args[0]
	name := c.named(arg)
	called := c.quoted(call.Span)
	larger := "larger"
	if sign < 0 {
		larger = "smaller"
	}
	w := &diag.Warning{Kind: diag.ComparedAsText, Columns: []string{name}}
	switch {
	case len(numbers) > 0:
		w.Rows = len(numbers)
		w.Message = name + " is a text, so " + called + " compared texts, character by character, and not numbers: " + f.inGroups(numbers) +
			"it is " + literal(example.text) + ", and as a number " + literal(example.number) + " is " + larger + "."
		cast := "try_cast(" + name + " as double)"
		if other, ok := firstOf(texts, func(text string) bool { _, isNumber := numberText.read(text, c.run.zone); return !isNumber }); ok {
			// The cast would make NULL of a text in another group, and change its answer.
			w.Message += " Not every text that it reads is a number, as " + literal(other) + " is not, and " + cast + " makes those NULL."
		} else if at := c.at(arg); at.Length > 0 {
			w.Span, w.Hint = &at, cast
		}
	case len(dates) > 0:
		w.Rows = len(dates)
		w.Message = name + " is a text, so " + called + " compared texts, character by character, and not dates: " + f.inGroups(dates) +
			"as a date, the answer can be another one. "
		if other, ok := firstOf(texts, func(text string) bool { return kindOfText(text) != otherDateText }); ok {
			w.Message += "Not every text that it reads is such a date, as " + literal(other) + " is not, and " + withFormat(name) + " stops at those."
		} else {
			w.Message += "To compare them as dates, name the format: " + withFormat(name) + anyFormat(func(yield func(string) bool) {
				for _, text := range texts {
					if !yield(text) {
						return
					}
				}
			})
		}
	default:
		return nil
	}
	return w
}

// firstOf returns the first of texts that is, and whether there is one.
func firstOf(texts []string, is func(text string) bool) (string, bool) {
	for _, text := range texts {
		if is(text) {
			return text, true
		}
	}
	return "", false
}

// callName is the name of the function at the start of the text of a call.
var callName = regexp.MustCompile(`^[A-Za-z_][A-Za-z_0-9]*`)

// skippedNull returns the warning for arg_max or arg_min that skipped a row whose
// value is NULL and whose order is beyond that of the row that it took, in some
// group: arg_max_null takes that row. A group in which every value is NULL has
// NULL for both, and a row whose order is NULL counts for neither.
func (f *facts) skippedNull(c compiler, call *plan.AggCall) *diag.Warning {
	if len(call.Args) != 2 {
		return nil
	}
	sign := 1
	if call.Func.Name == "arg_min" {
		sign = -1
	}
	type ends struct{ taken, skipped value.Value }
	groups := make([]ends, len(f.first))
	for g := range groups {
		groups[g] = ends{value.Null, value.Null}
	}
	ok := f.groupsOf(c, call, func(g int, vals []value.Value) {
		v, order := vals[0], vals[1]
		if order.IsNull() {
			return
		}
		end := &groups[g].taken
		if v.IsNull() {
			end = &groups[g].skipped
		}
		if end.IsNull() || sign*value.Compare(order, *end) > 0 {
			*end = order
		}
	})
	if !ok {
		return nil
	}
	var skipped []int
	for g, e := range groups {
		if !e.taken.IsNull() && !e.skipped.IsNull() && sign*value.Compare(e.skipped, e.taken) > 0 {
			skipped = append(skipped, g)
		}
	}
	if len(skipped) == 0 {
		return nil
	}
	text := c.text(call.Span)
	word := callName.FindString(text)
	if word == "" {
		return nil
	}
	instead := call.Func.Name + "_null"
	largest := "largest"
	if sign < 0 {
		largest = "smallest"
	}
	at := diag.Span{Offset: call.Span.Offset, Length: len(word)}
	return &diag.Warning{
		Kind: diag.ArgSkippedNull,
		Message: call.Func.Name + ": " + f.inGroups(skipped) + "the row with the " + largest + " " + c.quoted(c.at(call.Args[1])) +
			" has a NULL " + c.quoted(c.at(call.Args[0])) + " and was skipped; " + instead + text[len(word):] + " keeps it.",
		Span: &at,
		Rows: len(skipped),
		Hint: instead,
	}
}
