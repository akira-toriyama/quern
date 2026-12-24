package exec

import (
	"iter"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/keyword"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// compared reports the comparisons and the sort keys that worked on dates or
// numbers as text (diag.ComparedAsText). It never guesses the format of a date:
// it says that the column is a text, and how a query names the format.
//
// There is a warning only if this run may have got another answer because of it.
// `=` and IN have none: a value that is written in another way is not found, and
// then empty says which values there are.
func compared(f *facts) []diag.Warning {
	var out []diag.Warning
	seen := map[diag.Span]bool{}
	add := func(w *diag.Warning) {
		if w == nil || w.Span != nil && seen[*w.Span] {
			return
		}
		if w.Span != nil {
			seen[*w.Span] = true
		}
		out = append(out, *w)
	}
	at := func(positions []int) inputRows {
		return func(yield func(int, []value.Value) bool) {
			for _, i := range positions {
				if !yield(i, f.in.Rows[i]) {
					return
				}
			}
		}
	}
	all := slices.All(f.in.Rows)
	kept := all
	if f.where != nil {
		kept = at(f.kept)
	}
	c := f.run.quiet(&plan.Scan{Cols: f.in.Columns})
	inEach := func(e plan.Expr, rows inputRows, others []plan.Expr) {
		for _, cmp := range comparisonsIn(e) {
			add(c.asText(cmp, rows, others))
		}
	}
	if f.where != nil {
		conds := chain(f.where.Cond, plan.And)
		for i, cond := range conds {
			inEach(cond, all, slices.Concat(conds[:i], conds[i+1:]))
		}
	}
	list := selectList(f.query.Root)
	if list != nil && readsInput(list.Input) {
		for _, item := range list.Items {
			inEach(item.Expr, at(f.shown), nil)
		}
	}
	if f.order != nil && readsInput(f.order.Input) {
		for _, key := range f.order.Keys {
			inEach(key.Expr, kept, nil)
			add(c.sortedAsText(key, list, kept))
		}
	}
	return out
}

// inputRows are rows of the input with their positions in it, from 0.
type inputRows = iter.Seq2[int, []value.Value]

// selectList returns the operator that computes the select list, or nil. With an
// ORDER BY, the LIMIT is above it.
func selectList(root plan.Node) *plan.Project {
	if l, ok := root.(*plan.Limit); ok {
		root = l.Input
	}
	p, _ := root.(*plan.Project)
	return p
}

// readsInput reports whether the rows of n are rows of the input.
func readsInput(n plan.Node) bool {
	for {
		switch x := n.(type) {
		case *plan.Scan:
			return true
		case *plan.Filter:
			n = x.Input
		case *plan.Sort:
			n = x.Input
		case *plan.Limit:
			n = x.Input
		default:
			return false
		}
	}
}

// comparisonsIn returns the comparisons in e that ask for an order.
func comparisonsIn(e plan.Expr) []*plan.Compare {
	var out []*plan.Compare
	if c, ok := e.(*plan.Compare); ok && (c.Op == plan.Lt || c.Op == plan.Le || c.Op == plan.Gt || c.Op == plan.Ge) {
		out = append(out, c)
	}
	for _, operand := range operands(e) {
		out = append(out, comparisonsIn(operand)...)
	}
	return out
}

// asText returns the warning for a comparison of a text of the input with a
// constant that is a number or a date to its reader, or nil. A row counts only if
// every one of others is true for it, because nothing changes for the rest, and
// if its value is one of these:
//
//   - The value reads as what the constant is, and compares in another way as that.
//   - It has no digit, such as "unknown", and the comparison is true. As a number
//     or a date it would be NULL.
//   - It has a digit and does not read as a date. It may be a date in another form.
//     One that only begins with a date in the form of the constant, such as
//     2026-12-16-notes, does not count, because its text has the order of the date.
//     Beside a number, such a value may be a version, 1.10.2, and does not count.
func (c compiler) asText(e *plan.Compare, rows inputRows, others []plan.Expr) *diag.Warning {
	x, lit, ok := textAndConstant(e)
	if !ok {
		return nil
	}
	place := written(x)
	as := kindOfText(lit.Value.Str())
	if as == plainText {
		return nil
	}
	column, err := c.compile(x)
	if err != nil {
		return nil
	}
	conds := make([]evaluator, len(others))
	for i, other := range others {
		if conds[i], err = c.condition(other); err != nil {
			return nil
		}
	}
	isTrue := func(v, constant value.Value) bool {
		if lit == e.Left {
			v, constant = constant, v
		}
		answer := comparisons[e.Op](v, constant)
		return !answer.IsNull() && answer.Bool()
	}
	wanted, _ := as.read(lit.Value.Str(), c.run.zone)
	var readable, unreadable int
	days := isDay(lit.Value.Str())
	var found count
	for at, row := range rows {
		v, err := column(row)
		if err != nil || v.IsNull() {
			continue
		}
		text, changes := v.Str(), false
		read, ok := as.read(text, c.run.zone)
		switch {
		case ok:
			readable++
			days = days && isDay(text)
			changes = isTrue(read, wanted) != isTrue(v, lit.Value)
		case !hasDigit(text):
			changes = isTrue(v, lit.Value)
		case as != numberText:
			unreadable++
			changes = as == otherDateText || !fullDay.MatchString(text)
		}
		if changes && !slices.ContainsFunc(conds, func(cond evaluator) bool { return !holds(cond, row) }) {
			found.add(at, text)
		}
	}
	if found.rows == 0 || as == numberText && readable == 0 {
		return nil
	}
	name := c.named(place)
	instead := func(column, constant string) string {
		if lit == e.Left {
			column, constant = constant, column
		}
		return column + " " + c.text(e.OpSpan) + " " + constant
	}
	w := &diag.Warning{Kind: diag.ComparedAsText, Rows: found.rows, Columns: []string{name}}
	if e.Span.Length > 0 {
		w.Span = &e.Span
	}
	is := " is a text"
	if place.Type().Kind == value.KindJSON {
		is = " mixes types"
	}
	w.Message = name + is + ", so " + c.quoted(e.Span) + " compared texts, character by character, and not " + as.plural() + "."
	constant := c.text(lit.Span)
	switch {
	case as == numberText:
		w.Message += " As a number, the answer is another one" + found.String()
		if number := strings.TrimSpace(lit.Value.Str()); isPlainNumber.MatchString(number) {
			constant = number
		}
		w.Hint = instead("try_cast("+name+" as double)", constant)
	case as == dateText && unreadable == 0:
		// A cast reads every date, and makes NULL only of a text without a digit.
		w.Message += " As a date, the answer is another one" + found.String()
		typ := "timestamptz"
		if days {
			typ = "date"
		}
		w.Hint = instead("try_cast("+name+" as "+typ+")", constant)
	default:
		if as != dateText {
			constant = "'YYYY-MM-DD'"
		}
		w.Message += " The answer can be wrong" + found.String() +
			" To compare dates, name their format: " + instead(withFormat(name), constant) + anyFormat
	}
	return w
}

// textAndConstant returns the two sides of a comparison if one is a text of the
// input, or a value of a column that mixes types, and the other a quoted string.
func textAndConstant(e *plan.Compare) (x plan.Expr, constant *plan.Const, ok bool) {
	x = e.Left
	if constant, ok = e.Right.(*plan.Const); !ok {
		x = e.Right
		if constant, ok = e.Left.(*plan.Const); !ok {
			return nil, nil, false
		}
	}
	return x, constant, constant.Typ.Kind == value.KindVarchar && !constant.Value.IsNull() && fromInput(written(x))
}

// named is a place of the input as a query names it. One that ORDER BY takes from
// a * has the * as its text.
func (c compiler) named(place plan.Expr) string {
	text := c.text(place.Pos())
	if col, ok := place.(*plan.Column); ok && (text == "" || strings.Contains(text, "*")) {
		return keyword.Quote(col.Name)
	}
	return text
}

// count is how many rows a warning is about, and the first of them.
type count struct {
	rows, first int
	text        string
}

func (n *count) add(at int, text string) {
	if n.rows++; n.rows == 1 || at < n.first {
		n.first, n.text = at, text
	}
}

func (n *count) String() string {
	which := ". The first is row "
	if n.rows == 1 {
		which = ". It is row "
	}
	return " in " + many(n.rows, "row") + which + itoa(n.first+1) + " of the input, with " + literal(n.text) + "."
}

func withFormat(name string) string { return "strptime(" + name + ", '…')" }

// anyFormat ends a sentence with a format. It is an example: quern does not choose
// one, because 01/02/2026 does not say which part is the month.
const anyFormat = ", with a format such as '%d/%m/%Y'."

// sortedAsText returns the warning for a sort key that is a text of the input, or
// nil.
func (c compiler) sortedAsText(key plan.SortKey, list *plan.Project, rows inputRows) *diag.Warning {
	if key.Expr.Type().Kind != value.KindVarchar || !fromInput(key.Expr) {
		return nil
	}
	column, err := c.compile(key.Expr)
	if err != nil {
		return nil
	}
	n := 0
	as, before, after := textOrder(func(yield func(string) bool) {
		for _, row := range rows {
			if v, err := column(row); err == nil && !v.IsNull() {
				if n++; !yield(v.Str()) {
					return
				}
			}
		}
	}, c.run.zone)
	if as == plainText {
		return nil
	}
	if key.Desc {
		before, after = after, before
	}
	name := c.named(key.Expr)
	w := &diag.Warning{Kind: diag.ComparedAsText, Rows: n, Columns: []string{name}}
	if at := key.Expr.Pos(); at.Length > 0 && at.Offset >= endOfItems(list) {
		w.Span = &at // and not what an alias or a number stands for
	}
	w.Message = name + " is a text, so ORDER BY " + name + " compared texts, character by character, and not " + as.plural() +
		": " + literal(before) + " is before " + literal(after) + "."
	if as == numberText {
		w.Hint = "try_cast(" + name + " as double)"
	} else {
		w.Message += " To sort by date, name the format: " + withFormat(name) + anyFormat
	}
	return w
}

// endOfItems is where the select list ends in the query.
func endOfItems(list *plan.Project) int {
	end := 0
	if list != nil {
		for _, item := range list.Items {
			end = max(end, item.Span.End())
		}
	}
	return end
}

// textOrder says whether the order of texts is that of what they stand for. It
// returns numberText if all of them are numbers whose order is another one, and
// otherDateText if all of them are dates in a form that quern does not read. low and
// high are two of the texts, low the smaller one as a text. In all other cases it
// returns plainText, and it stops at the first text that is neither.
func textOrder(texts iter.Seq[string], zone *value.Zone) (as textKind, low, high string) {
	numbers, dates := map[string]value.Value{}, map[string]bool{}
	isNumber, isDate := true, true
	for text := range texts {
		if isNumber {
			var n value.Value
			if n, isNumber = numberText.read(text, zone); isNumber {
				numbers[text] = n
			}
		}
		if isDate = isDate && kindOfText(text) == otherDateText; isDate {
			dates[text] = true
		}
		if !isNumber && !isDate {
			return plainText, "", ""
		}
	}
	if isDate && len(dates) > 1 {
		sorted := slices.Sorted(maps.Keys(dates))
		return otherDateText, sorted[0], sorted[len(sorted)-1]
	}
	if !isNumber {
		return plainText, "", ""
	}
	for i, text := range slices.Sorted(maps.Keys(numbers)) {
		switch {
		case i == 0 || value.Compare(numbers[text], numbers[low]) > 0:
			low = text
		case value.Compare(numbers[text], numbers[low]) < 0:
			return numberText, low, text
		}
	}
	return plainText, "", ""
}

// textKind is what a text is to its reader.
type textKind uint8

const (
	plainText textKind = iota
	numberText
	// dateText is a date in the form that quern reads as one, with or without a
	// time.
	dateText
	// otherDateText is a date whose first part is the day or the month.
	otherDateText
)

func (k textKind) plural() string {
	if k == numberText {
		return "numbers"
	}
	return "dates"
}

// The forms are those of docs/duckdb-differences.md, D-014, and one more that is
// not read as a date: 22/12/2026, also with a time behind it.
var (
	yearFirst = regexp.MustCompile(`^\s*\d{4}-\d`)
	day       = regexp.MustCompile(`^\s*\d{4}-\d{1,2}-\d{1,2}\s*$`)
	fullDay   = regexp.MustCompile(`^\d{4}-\d\d-\d\d`)
	yearLast  = regexp.MustCompile(`^\s*\d{1,2}(?:-\d{1,2}-|/\d{1,2}/|\.\d{1,2}\.)\d{4}(?:[T ,]|$)`)
	// isPlainNumber is a number that a query can have without quotes.
	isPlainNumber = regexp.MustCompile(`^-?\d+(?:\.\d+)?$`)
)

func isDay(text string) bool { return day.MatchString(text) }

func hasDigit(text string) bool { return strings.ContainsAny(text, "0123456789") }

func kindOfText(text string) textKind {
	for _, k := range [...]textKind{numberText, dateText} {
		if _, ok := k.read(text, nil); ok {
			return k
		}
	}
	if yearLast.MatchString(text) {
		return otherDateText
	}
	return plainText
}

// read converts a text of a kind to its value, if it is of that kind. There is no
// value for an otherDateText.
func (k textKind) read(text string, zone *value.Zone) (value.Value, bool) {
	to := value.DoubleType
	switch {
	case k == numberText && hasDigit(text): // and not inf or nan
	case k == dateText && yearFirst.MatchString(text):
		to = value.TimestampTZType
	default:
		return value.Null, false
	}
	v, err := value.Cast(value.Varchar(text), value.VarcharType, to, zone)
	return v, err == nil
}
