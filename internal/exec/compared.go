package exec

import (
	"iter"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"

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
//
// The warning about a comparison keeps two promises: the query with Hint in the
// place of Span runs, and it has another answer for exactly Rows rows. Without a
// Hint, Rows is for how many rows the answer can be another one. Each warning is
// about its own comparison and leaves the others as they are, so a row that has
// another answer only if two of them change counts for neither.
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
	inEach := func(a answers) {
		tried := map[diag.Span]bool{}
		for _, e := range a.exprs {
			for _, cmp := range comparisonsIn(e) {
				// An alias brings the same comparison here again.
				if cmp.Span.Length > 0 && (seen[cmp.Span] || tried[cmp.Span]) {
					continue
				}
				tried[cmp.Span] = true
				add(c.asText(cmp, a))
			}
		}
	}
	if f.where != nil {
		passed := make([]bool, len(f.in.Rows))
		for _, i := range f.kept {
			passed[i] = true
		}
		inEach(answers{
			exprs: []plan.Expr{f.where.Cond}, rows: all, passed: passed,
			chain: sync.OnceValue(func() *links { return c.links(f.where.Cond, f.in.Rows) }),
		})
	}
	list := selectList(f.query.Root)
	if list != nil && readsInput(list.Input) {
		items := make([]plan.Expr, len(list.Items))
		for i, item := range list.Items {
			items[i] = item.Expr
		}
		inEach(answers{exprs: items, rows: at(f.shown)})
	}
	if f.order != nil && readsInput(f.order.Input) {
		for _, key := range f.order.Keys {
			inEach(answers{exprs: []plan.Expr{key.Expr}, rows: kept})
			add(c.sortedAsText(key, list, kept))
		}
	}
	return out
}

// answers are what a part of the query gives for the rows that it read: the WHERE,
// which keeps a row or does not, or the values of the select list or of a sort key.
type answers struct {
	exprs []plan.Expr
	rows  inputRows
	// passed says for each row of the input whether the WHERE kept it. It is nil for
	// the other parts, and so is chain, which is computed when it is first needed.
	passed []bool
	chain  func() *links
}

// links are the sides of the ANDs, or of the ORs, at the top of a condition. They
// say for most rows that a comparison in one side changes nothing, without the time
// that the whole condition takes for each comparison in it.
type links struct {
	sides []plan.Expr
	or    bool
	// by has for each row the sides that settle it: the first one that is true
	// in a chain of ORs, which stops there, and the first two that are false or NULL
	// in one of ANDs. No side is len(sides).
	by [][2]int
}

// links returns the links of a condition, or nil if it has none.
func (c compiler) links(cond plan.Expr, rows [][]value.Value) *links {
	logic, ok := cond.(*plan.Logic)
	if !ok {
		return nil
	}
	l := &links{sides: chain(cond, logic.Op), or: logic.Op == plan.Or, by: make([][2]int, len(rows))}
	evals := make([]evaluator, len(l.sides))
	for i, side := range l.sides {
		var err error
		if evals[i], err = c.condition(side); err != nil {
			return nil
		}
	}
	for at, row := range rows {
		l.by[at] = [2]int{len(evals), len(evals)}
		n := 0
		for i, eval := range evals {
			// A side that fails settles nothing: another one keeps its error away.
			v, err := eval(row)
			if err != nil || (!v.IsNull() && v.Bool()) != l.or {
				continue
			}
			l.by[at][n] = i
			if n++; n == len(l.by[at]) || l.or {
				break
			}
		}
	}
	return l
}

// settle reports whether a row has the same answer whatever the sides in own are,
// which are in ascending order.
func (l *links) settle(at int, own []int) bool {
	if l == nil {
		return false
	}
	if l.or {
		return l.by[at][0] < own[0]
	}
	return slices.ContainsFunc(l.by[at][:], func(i int) bool { return i < len(l.sides) && !slices.Contains(own, i) })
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
// constant that is a number or a date to its reader, or nil. It compares each
// value once more as that, and counts the rows that then have another answer:
//
//   - A value that does not read as what the constant is becomes NULL.
//   - If a value may be a date in another form, no cast reads the column. What
//     such a value gives as a date is not known, so its row counts if either
//     answer of the comparison changes that of the row. A value that only begins
//     with a date in the form of the constant, such as 2026-12-16-notes, is not
//     one, because its text has the order of the date.
//
// Beside a number, a value with a digit that is no number may be a version, 1.10.2.
// There is no warning if only such rows would have another answer.
func (c compiler) asText(e *plan.Compare, a answers) *diag.Warning {
	x, lit, ok := textAndConstant(e)
	if !ok {
		return nil
	}
	wanted := lit.Value.Str()
	as := kindOfText(wanted)
	if as == plainText {
		return nil
	}
	column, err := c.compile(x)
	if err != nil {
		return nil
	}
	var readable, unreadable int
	days := isDay(wanted)
	for _, row := range a.rows {
		v, err := column(row)
		if err != nil || v.IsNull() {
			continue
		}
		if _, ok := as.read(v.Str(), c.run.zone); ok {
			readable++
			days = days && isDay(v.Str())
		} else if hasDigit(v.Str()) {
			unreadable++
		}
	}
	if as == numberText && readable == 0 {
		return nil
	}
	to, typ := value.TimestampTZType, "timestamptz"
	switch {
	case as == numberText:
		to, typ = value.DoubleType, "double"
	case days && unreadable == 0:
		to, typ = value.DateType, "date"
	}
	// A cast reads every date, and makes NULL only of a text without a digit.
	castable := as == numberText || as == dateText && unreadable == 0
	place := written(x)
	asValues := converted(e, place, lit, to, c.run.zone)
	texts, err := c.compile(e)
	if err != nil {
		return nil
	}
	values, err := c.compile(asValues)
	if err != nil {
		return nil
	}
	another, err := c.another(e, a)
	if err != nil {
		return nil
	}
	var found count
	tells := false
	for at, row := range a.rows {
		v, err := column(row)
		if err != nil || v.IsNull() {
			continue
		}
		was, err := texts(row)
		if err != nil {
			continue
		}
		text, is := v.Str(), was
		_, reads := as.read(text, c.run.zone)
		switch {
		case castable || reads:
			if is, err = values(row); err != nil {
				continue
			}
		case !hasDigit(text):
			is = value.Null
		case as == otherDateText || !fullDay.MatchString(text):
			is = value.Not(was)
		}
		if value.Distinct(was, is).Bool() && another(at, row, is) {
			found.add(at, text)
			tells = tells || as != numberText || reads || !hasDigit(text)
		}
	}
	if !tells {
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
	if !castable {
		if as != dateText {
			constant = "'YYYY-MM-DD'"
		}
		w.Message += " The answer can be wrong" + found.String() +
			" To compare dates, name their format: " + instead(withFormat(name), constant) + anyFormat
		return w
	}
	if stop := c.stops(e, asValues); stop != nil {
		w.Message += " The answer can be wrong" + found.String() +
			" With " + as.plural() + " there, the query stops: " + stop.Message + "."
		return w
	}
	if as == numberText {
		w.Message += " As a number, the answer is another one" + found.String()
		if number, ok := plainNumber(wanted); ok {
			constant = number
		}
	} else {
		w.Message += " As a date, the answer is another one" + found.String()
	}
	w.Hint = instead("try_cast("+name+" as "+typ+")", constant)
	return w
}

// converted returns e, a comparison of place with a constant, as the hint has it:
// with a TRY_CAST of place to a type, and with the constant as a value of it.
func converted(e *plan.Compare, place plan.Expr, lit *plan.Const, to value.Type, zone *value.Zone) *plan.Compare {
	constant, typ := lit.Value, lit.Typ
	if number, ok := plainNumber(constant.Str()); ok && to.Kind == value.KindDouble {
		// A DECIMAL on its way to a DOUBLE, as the binder takes the number.
		digits, minus := strings.CutPrefix(number, "-")
		if constant, typ, _ = value.NumberLiteral(digits); minus {
			constant, typ = value.NegateLiteral(constant, typ)
		}
	}
	constant, err := value.Cast(constant, typ, to, zone)
	if err != nil {
		constant = value.Null // a date in another form, which the caller does not compare
	}
	out := &plan.Compare{
		Span: e.Span, OpSpan: e.OpSpan, Op: e.Op,
		Left:  &plan.Cast{Span: place.Pos(), X: place, To: to, Try: true},
		Right: &plan.Const{Span: lit.Span, Value: constant, Typ: to},
	}
	if lit == e.Left {
		out.Left, out.Right = out.Right, out.Left
	}
	return out
}

// another returns a function that reports whether the row at a position has another
// answer with the value is in the place of the comparison e. It has one too if the
// rest of the expression then fails.
func (c compiler) another(e *plan.Compare, a answers) (func(at int, row []value.Value, is value.Value) bool, error) {
	compile := compiler.compile
	if a.passed != nil {
		compile = compiler.condition
	}
	// The value is one more column of the row.
	wide := compiler{run: c.run, width: c.width + 1}
	column := &plan.Column{Span: e.Span, Index: c.width, Typ: value.BooleanType}
	type pair struct{ was, is evaluator }
	var pairs []pair
	for _, expr := range a.exprs {
		other, found := replaced(expr, e, column)
		if !found {
			continue
		}
		was, err := compile(c, expr)
		if err != nil {
			return nil, err
		}
		is, err := compile(wide, other)
		if err != nil {
			return nil, err
		}
		pairs = append(pairs, pair{was, is})
	}
	var joined *links
	var own []int // the sides that have the comparison
	if a.chain != nil {
		joined = a.chain()
	}
	if joined != nil {
		for i, side := range joined.sides {
			if _, found := replaced(side, e, column); found {
				own = append(own, i)
			}
		}
	}
	other := make([]value.Value, wide.width)
	return func(at int, row []value.Value, is value.Value) bool {
		if joined.settle(at, own) {
			return false
		}
		copy(other, row)
		other[c.width] = is
		return slices.ContainsFunc(pairs, func(p pair) bool {
			after, err := p.is(other)
			if err != nil {
				return true
			}
			if a.passed != nil {
				return a.passed[at] != (!after.IsNull() && after.Bool())
			}
			before, err := p.was(row)
			return err == nil && value.Distinct(before, after).Bool()
		})
	}, nil
}

// replaced returns e with other in the place of a comparison, also where an alias
// brought a copy of it. found says whether e has the comparison.
func replaced(e plan.Expr, old *plan.Compare, other plan.Expr) (out plan.Expr, found bool) {
	var change func(plan.Expr) plan.Expr
	change = func(e plan.Expr) plan.Expr {
		if cmp, ok := e.(*plan.Compare); ok && (cmp == old || old.Span.Length > 0 && cmp.Span == old.Span && cmp.OpSpan == old.OpSpan) {
			found = true
			return other
		}
		return rebuilt(e, change)
	}
	out = change(e)
	return out, found
}

// stops runs the query with other in the place of a comparison, everywhere, and
// returns the error that stops it, or nil. That covers the select list too, which
// computes the rows that other brings into the result.
func (c compiler) stops(old *plan.Compare, other plan.Expr) *diag.Error {
	fails := false
	q := &plan.Query{SQL: c.run.query.SQL, Root: changed(c.run.query.Root, func(e plan.Expr) plan.Expr {
		fails = fails || canFail(e)
		out, _ := replaced(e, old, other)
		return out
	})}
	if !fails {
		return nil
	}
	_, _, err := execute(q, c.run.in, c.run.zone.Loc)
	if err == nil {
		return nil
	}
	return located(err, old.Span)
}

// canFail reports whether e may stop a query because of a value. Most queries have
// no such expression, and need no second run.
func canFail(e plan.Expr) bool {
	switch e := e.(type) {
	case *plan.Cast:
		if !e.Try && e.To.Kind != value.KindVarchar {
			return true
		}
	case *plan.Compare:
		if e.Mixed {
			return true
		}
	case *plan.In:
		if e.Mixed {
			return true
		}
	case *plan.EqualsAny:
		if e.Mixed {
			return true
		}
	case *plan.Like, *plan.Call:
		return true
	}
	return slices.ContainsFunc(operands(e), canFail)
}

// changed returns n with change made to every expression in it and below it.
func changed(n plan.Node, change func(plan.Expr) plan.Expr) plan.Node {
	switch n := n.(type) {
	case *plan.Filter:
		return &plan.Filter{Input: changed(n.Input, change), Cond: change(n.Cond)}
	case *plan.Project:
		out := &plan.Project{Input: changed(n.Input, change), Items: slices.Clone(n.Items)}
		for i, item := range n.Items {
			out.Items[i].Expr = change(item.Expr)
		}
		return out
	case *plan.Sort:
		out := &plan.Sort{Input: changed(n.Input, change), Keys: slices.Clone(n.Keys)}
		for i, key := range n.Keys {
			out.Keys[i].Expr = change(key.Expr)
		}
		return out
	case *plan.Limit:
		out := *n
		out.Input = changed(n.Input, change)
		return &out
	}
	return n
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

// plainNumber returns the number that a text is, if a query can have it without
// quotes.
func plainNumber(text string) (string, bool) {
	text = strings.TrimSpace(text)
	return text, isPlainNumber.MatchString(text)
}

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
