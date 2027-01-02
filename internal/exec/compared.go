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
// numbers as text (diag.ComparedAsText). It never chooses the format of a date:
// it says that the column is a text, and how a query names the format, with an
// example in the form of the texts (formatLike).
//
// There is a warning only if this run may have got another answer because of it.
// `=` and IN have none: a value that is written in another way is not found, and
// then empty says which values there are.
//
// The warning about a comparison keeps two promises: the query with Hint in the
// place of Span runs, and it has another answer for exactly Rows rows. Without a
// Hint, Rows is for how many rows the answer can be another one.
// A warning about an item whose alias the WHERE reads too counts the rows of the
// result: its hint can bring other rows into the result as well.
//
// Each warning is about its own comparison and leaves the others as they are. If
// none of them changes an answer alone, one warning is about all the comparisons
// of a part at once (together). The parts are the WHERE, each item of the select
// list, and each sort key: what one of them gives does not depend on another.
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
	// A part is the answers of one expression, with its comparisons: all of them,
	// and the ones that compare texts and have no warning of their own.
	type part struct {
		a      answers
		cmps   []*plan.Compare
		silent []*textual
		told   bool
	}
	var parts []*part
	inEach := func(a answers) {
		tried := map[diag.Span]bool{}
		for _, e := range a.exprs {
			p := &part{a: a}
			p.a.exprs = []plan.Expr{e}
			parts = append(parts, p)
			for _, cmp := range comparisonsIn(e) {
				p.cmps = append(p.cmps, cmp)
				// An alias brings the same comparison here again.
				if cmp.Span.Length > 0 && (seen[cmp.Span] || tried[cmp.Span]) {
					continue
				}
				tried[cmp.Span] = true
				t := c.textual(cmp, a)
				if t == nil {
					continue
				}
				if w := c.alone(t, a); w != nil {
					add(w)
					p.told = true
				} else {
					p.silent = append(p.silent, t)
				}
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
	if list != nil && !f.run.listAbove && readsInput(list.Input) {
		items := make([]plan.Expr, len(list.Items))
		for i, item := range list.Items {
			items[i] = item.Expr
		}
		inEach(answers{exprs: items, rows: at(f.shown)})
	}
	if f.order != nil && readsInput(f.order.Input) {
		sorted := kept
		if f.distinct != nil {
			sorted = at(f.distinct)
		}
		for i, key := range f.order.Keys {
			inEach(answers{exprs: []plan.Expr{key.Expr}, rows: sorted})
			add(c.sortedAsText(f.order, i, list, sorted))
		}
	}
	for _, p := range parts {
		// With a warning about one of its comparisons, in this part or through an alias
		// in another, the query with that hint says what is left.
		if p.told || slices.ContainsFunc(p.cmps, func(cmp *plan.Compare) bool { return seen[cmp.Span] }) {
			continue
		}
		w, converted := c.together(p.silent, p.a)
		add(w)
		for _, t := range converted {
			seen[t.e.Span] = true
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

// readsInput reports whether the rows of n are rows of the input, which are
// those of the tables of FROM (run.in). The rows above the calls of unnest in the
// select list are not: they have one more column for each call.
func readsInput(n plan.Node) bool {
	for {
		switch x := n.(type) {
		case *plan.Scan:
			return true
		case *plan.Unnest:
			if !x.FromTable {
				return false
			}
			n = x.Input
		case *plan.Filter:
			n = x.Input
		case *plan.Sort:
			n = x.Input
		case *plan.Limit:
			n = x.Input
		case *plan.DistinctRows:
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

// A textual is a comparison of a text of the input with a constant that is a number
// or a date to its reader. It compares each value once more as that:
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
type textual struct {
	e   *plan.Compare
	lit *plan.Const
	// place is the text, as the query wrote it.
	place plan.Expr
	as    textKind
	// castable says that a cast reads every value of the column, and typ names the
	// type of that cast. asValues is the comparison as a hint then has it.
	castable bool
	typ      string
	asValues *plan.Compare
	zone     *value.Zone
	// column gives the text, texts what the comparison gave, and values what
	// asValues gives.
	column, texts, values evaluator
}

// textual returns the comparison e as one of a text with a number or a date, or nil
// if it is none. The rows of a decide whether a cast reads the column.
func (c compiler) textual(e *plan.Compare, a answers) *textual {
	x, lit, ok := c.textAndConstant(e)
	if !ok {
		return nil
	}
	wanted := lit.Value.Str()
	t := &textual{e: e, lit: lit, place: c.written(x), as: kindOfText(wanted), zone: c.run.zone}
	if t.as == plainText {
		return nil
	}
	var err error
	if t.column, err = c.compile(x); err != nil {
		return nil
	}
	var readable, unreadable int
	days := isDay(wanted)
	for _, row := range a.rows {
		v, err := t.column(row)
		if err != nil || v.IsNull() {
			continue
		}
		if _, ok := t.as.read(v.Str(), t.zone); ok {
			readable++
			days = days && isDay(v.Str())
		} else if hasDigit(v.Str()) {
			unreadable++
		}
	}
	if t.as == numberText && readable == 0 {
		return nil
	}
	to := value.TimestampTZType
	t.typ = "timestamptz"
	switch {
	case t.as == numberText:
		to, t.typ = value.DoubleType, "double"
	case days && unreadable == 0:
		to, t.typ = value.DateType, "date"
	}
	// A cast reads every date, and makes NULL only of a text without a digit.
	t.castable = t.as == numberText || t.as == dateText && unreadable == 0
	t.asValues = converted(e, t.place, lit, to, t.zone)
	if t.texts, err = c.compile(e); err != nil {
		return nil
	}
	if t.values, err = c.compile(t.asValues); err != nil {
		return nil
	}
	return t
}

// answer returns what the comparison gave for a row, and what it gives with a value
// in the place of the text. tells is false for a text that may be a version.
func (t *textual) answer(row []value.Value) (text string, was, is value.Value, tells bool, err error) {
	v, err := t.column(row)
	if err != nil {
		return "", value.Null, value.Null, false, err
	}
	if was, err = t.texts(row); err != nil || v.IsNull() {
		return "", was, was, false, err
	}
	text, is = v.Str(), was
	_, reads := t.as.read(text, t.zone)
	switch {
	case t.castable || reads:
		if is, err = t.values(row); err != nil {
			return "", was, was, false, err
		}
	case !hasDigit(text):
		is = value.Null
	case t.as == otherDateText || !fullDay.MatchString(text):
		is = value.Not(was)
	}
	return text, was, is, t.as != numberText || reads || !hasDigit(text), nil
}

// alone returns the warning for one comparison, or nil. It counts the rows that
// have another answer with that comparison alone as values.
func (c compiler) alone(t *textual, a answers) *diag.Warning {
	another, err := c.another(a, []*plan.Compare{t.e})
	if err != nil {
		return nil
	}
	var found count
	tells := false
	is := make([]value.Value, 1)
	for at, row := range a.rows {
		text, was, now, told, err := t.answer(row)
		if err != nil || !value.Distinct(was, now).Bool() {
			continue
		}
		if is[0] = now; another(at, row, is) {
			found.add(at, text, t)
			tells = tells || told
		}
	}
	if !tells {
		return nil
	}
	return c.warning(found, []*textual{t}, a)
}

// together returns the warning for comparisons that have none each, if the rows
// have another answer with all of them as values at once. `p > '50' or q > '50'`
// keeps a row with "9" in both columns as long as one of the two compares texts.
// converted are the comparisons that the hint of the warning converts.
//
// The comparisons that a cast reads come first, because quern can try the query
// with all those casts. If that changes nothing, the others count too: the warning
// is then about a date in another form, and says how a query names the format.
func (c compiler) together(ts []*textual, a answers) (w *diag.Warning, converted []*textual) {
	slices.SortStableFunc(ts, func(x, y *textual) int { return x.e.Span.Offset - y.e.Span.Offset })
	var casts []*textual
	for _, t := range ts {
		if t.e.Span.Length <= 0 {
			return nil, nil // no hint can name the place of the comparison
		}
		if t.castable {
			casts = append(casts, t)
		}
	}
	if found, tells := c.jointly(casts, a, nil); tells {
		return c.warning(found, casts, a), casts
	}
	if len(casts) == len(ts) {
		return nil, nil
	}
	if found, tells := c.jointly(ts, a, func(t *textual) bool { return !t.castable }); tells {
		return c.warning(found, []*textual{found.of}, a), nil
	}
	return nil, nil
}

// jointly counts the rows that have another answer with all of ts as values at
// once. With named, a row counts only if such a comparison has another answer in
// it, and the first of those is the one that the count is about. tells is false if
// every such row needs a text that may be a version to have its other answer.
func (c compiler) jointly(ts []*textual, a answers, named func(*textual) bool) (found count, tells bool) {
	if len(ts) < 2 {
		return found, false // alone has counted for the one
	}
	es := make([]*plan.Compare, len(ts))
	for i, t := range ts {
		es[i] = t.e
	}
	another, err := c.another(a, es)
	if err != nil {
		return found, false
	}
	// fewer are the answers without the ones of texts that may be versions.
	is, fewer := make([]value.Value, len(ts)), make([]value.Value, len(ts))
rows:
	for at, row := range a.rows {
		var first *textual
		var text string
		sure, unsure := false, false
		for i, t := range ts {
			of, was, now, told, err := t.answer(row)
			if err != nil {
				continue rows
			}
			is[i], fewer[i] = now, now
			if !value.Distinct(was, now).Bool() {
				continue
			}
			if first == nil && (named == nil || named(t)) {
				first, text = t, of
			}
			if told {
				sure = true
			} else {
				fewer[i], unsure = was, true
			}
		}
		if first == nil || !another(at, row, is) {
			continue
		}
		found.add(at, text, first)
		tells = tells || sure && (!unsure || another(at, row, fewer))
	}
	return found, tells
}

// warning says that the comparison of a count compared texts. with are the
// comparisons that its hint converts: that one, or all those of a that change an
// answer only together.
func (c compiler) warning(found count, with []*textual, a answers) *diag.Warning {
	found.first, found.among = c.run.inputRow(found.first), c.run.of
	t := found.of
	name := c.named(t.place)
	w := &diag.Warning{Kind: diag.ComparedAsText, Rows: found.rows}
	for _, other := range with {
		w.Columns = append(w.Columns, c.named(other.place))
	}
	w.Columns = unique(w.Columns)
	if t.e.Span.Length > 0 {
		w.Span = &t.e.Span
	}
	is := " is a text"
	if t.place.Type().Kind == value.KindJSON {
		is = " mixes types"
	}
	w.Message = name + is + ", so " + c.quoted(t.e.Span) + " compared texts, character by character, and not " + t.as.plural() + "."
	if !t.castable {
		constant := c.text(c.at(t.lit))
		if t.as != dateText {
			constant = "'YYYY-MM-DD'"
		}
		w.Message += " The answer can be wrong" + found.String() +
			" To compare dates, name their format: " + c.beside(t, withFormat(name), constant) + anyFormat(t.unread(found.text, a.rows))
		return w
	}
	if stop := c.stops(with); stop != nil {
		w.Message += " The answer can be wrong" + found.String() +
			" With " + t.as.plural() + " there, the query stops: " + stop.Message + "."
		return w
	}
	if t.as == numberText {
		w.Message += " As a number, the answer is another one" + found.String()
	} else {
		w.Message += " As a date, the answer is another one" + found.String()
	}
	if len(with) == 1 {
		w.Hint = c.withCast(t)
		return w
	}
	// One hint for all of them.
	spans, swaps := make([]diag.Span, len(with)), make([]swap, len(with))
	for i, other := range with {
		spans[i], swaps[i] = other.e.Span, swap{at: other.e.Span, text: c.withCast(other)}
	}
	at := around(a.exprs, spans)
	w.Span, w.Hint = &at, c.swapped(at, swaps)
	return w
}

// around returns the smallest part of the expressions that has all of the spans, so
// that the parentheses in its text are whole. If they are in no part together, it
// is the text from the first to the last: an alias is one of them, or they are in
// more than one item of the select list.
func around(exprs []plan.Expr, spans []diag.Span) diag.Span {
	all := spans[0]
	for _, span := range spans {
		all = all.Cover(span)
	}
	at, found := all, false
	var look func(plan.Expr)
	look = func(e plan.Expr) {
		// A long run of ANDs is as deep to the left as it is long.
		for {
			if part := e.Pos(); within(all, part) && (!found || part.Length < at.Length) {
				at, found = part, true
			}
			logic, ok := e.(*plan.Logic)
			if !ok {
				break
			}
			look(logic.Right)
			e = logic.Left
		}
		for _, operand := range operands(e) {
			look(operand)
		}
	}
	for _, e := range exprs {
		look(e)
	}
	return at
}

// withCast returns a comparison as a hint has it: with a cast of the text, and with
// a number without its quotes.
func (c compiler) withCast(t *textual) string {
	constant := c.text(c.at(t.lit))
	if number, ok := plainNumber(t.lit.Value.Str()); ok && t.as == numberText {
		constant = number
	}
	return c.beside(t, "try_cast("+c.named(t.place)+" as "+t.typ+")", constant)
}

// beside returns a comparison with other texts for its two sides, in their order.
func (c compiler) beside(t *textual, column, constant string) string {
	if t.lit == t.e.Left {
		column, constant = constant, column
	}
	return column + " " + c.text(t.e.OpSpan) + " " + constant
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
// answer with the values of is in the places of the comparisons es. It has one too
// if the rest of the expression then fails.
func (c compiler) another(a answers, es []*plan.Compare) (func(at int, row, is []value.Value) bool, error) {
	compile := compiler.compile
	if a.passed != nil {
		compile = compiler.condition
	}
	// The values are more columns of the row.
	wide := compiler{run: c.run, width: c.width + len(es)}
	columns := make([]plan.Expr, len(es))
	for i, e := range es {
		columns[i] = &plan.Column{Span: e.Span, Index: c.width + i, Typ: value.BooleanType}
	}
	type pair struct{ was, is evaluator }
	var pairs []pair
	for _, expr := range a.exprs {
		other, found := replaced(expr, es, columns)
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
	var own []int // the sides that have one of the comparisons
	if a.chain != nil {
		joined = a.chain()
	}
	if joined != nil {
		for i, side := range joined.sides {
			if _, found := replaced(side, es, columns); found {
				own = append(own, i)
			}
		}
	}
	other := make([]value.Value, wide.width)
	return func(at int, row, is []value.Value) bool {
		if joined.settle(at, own) {
			return false
		}
		copy(other, row)
		copy(other[c.width:], is)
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

// replaced returns e with others in the places of comparisons, also where an alias
// brought a copy of one. found says whether e has one of the comparisons.
func replaced(e plan.Expr, olds []*plan.Compare, others []plan.Expr) (out plan.Expr, found bool) {
	var change func(plan.Expr) plan.Expr
	change = func(e plan.Expr) plan.Expr {
		if cmp, ok := e.(*plan.Compare); ok {
			for i, old := range olds {
				if cmp == old || old.Span.Length > 0 && cmp.Span == old.Span && cmp.OpSpan == old.OpSpan {
					found = true
					return others[i]
				}
			}
		}
		return rebuilt(e, change)
	}
	out = change(e)
	return out, found
}

// stops runs the query with values in the places of the texts of comparisons,
// everywhere, and returns the error that stops it, or nil. That covers the select
// list too, which computes the rows that the values bring into the result.
func (c compiler) stops(ts []*textual) *diag.Error {
	olds, others := make([]*plan.Compare, len(ts)), make([]plan.Expr, len(ts))
	for i, t := range ts {
		olds[i], others[i] = t.e, t.asValues
	}
	fails := false
	q := &plan.Query{SQL: c.run.query.SQL, Root: changed(c.run.query.Root, func(e plan.Expr) plan.Expr {
		out, _ := replaced(e, olds, others)
		fails = fails || canFail(out) // a cast of the hint too, in a row that did not count
		return out
	})}
	if !fails {
		return nil
	}
	_, _, err := execute(q, c.run.source, c.run.zone.Loc)
	if err == nil {
		return nil
	}
	return located(err, olds[0].Span)
}

// canFail reports whether e may stop a query because of a value. Most queries have
// no such expression, and need no second run.
func canFail(e plan.Expr) bool {
	switch e := e.(type) {
	case *plan.Cast:
		// A TRY_CAST stops too, at a text that DuckDB reads and quern does not: a
		// time with the name of a time zone.
		if e.To.Kind != value.KindVarchar && (!e.Try || e.To.Kind == value.KindTimestampTZ) {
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
	case *plan.Element:
		if e.X.Type().Kind == value.KindVarchar && pastPlaces(e.Index) {
			return true
		}
	}
	return slices.ContainsFunc(operands(e), canFail)
}

// pastPlaces reports whether the place of a character of a text can be one that
// DuckDB does not read (textElement): it is not a constant, or one outside them.
func pastPlaces(at plan.Expr) bool {
	k, ok := at.(*plan.Const)
	if !ok {
		return true
	}
	n := k.Value
	return !n.IsNull() && (n.Int64() < firstCharacter || n.Int64() > lastCharacter)
}

// changed returns n with change made to every expression in it and below it.
//
// What the queries around n ask of an operator (plan.Node, Wanted) stays as it
// is: a row that the first run left out is left out of this one too. So where a
// comparison that change rewrites is part of what they ask, this run can pass
// where the rewritten query stops, for a row that the comparison keeps only with
// values.
func changed(n plan.Node, change func(plan.Expr) plan.Expr) plan.Node {
	switch n := n.(type) {
	case *plan.Unnest:
		out := *n
		out.Input, out.Lists = changed(n.Input, change), make([]plan.Expr, len(n.Lists))
		for i, list := range n.Lists {
			out.Lists[i] = change(list)
		}
		return &out
	case *plan.Filter:
		out := &plan.Filter{Input: changed(n.Input, change), Cond: change(n.Cond), Having: n.Having, Wanted: n.Wanted, First: n.First}
		if n.Grouped != nil {
			out.Grouped = change(n.Grouped)
		}
		return out
	case *plan.Aggregate:
		out := &plan.Aggregate{
			Input: changed(n.Input, change), Groups: make([]plan.Expr, len(n.Groups)), Calls: slices.Clone(n.Calls), Names: n.Names,
			Wanted: n.Wanted,
		}
		for i, group := range n.Groups {
			out.Groups[i] = change(group)
		}
		for i, call := range n.Calls {
			out.Calls[i].Args = make([]plan.Expr, len(call.Args))
			for j, arg := range call.Args {
				out.Calls[i].Args[j] = change(arg)
			}
			out.Calls[i].OrderBy = slices.Clone(call.OrderBy)
			for j, key := range call.OrderBy {
				out.Calls[i].OrderBy[j].Expr = change(key.Expr)
			}
			if call.Filter != nil {
				out.Calls[i].Filter = change(call.Filter)
			}
		}
		return out
	case *plan.Project:
		out := &plan.Project{
			Input: changed(n.Input, change), Items: slices.Clone(n.Items), Also: slices.Clone(n.Also), Wanted: n.Wanted,
			Lazy: n.Lazy, Readers: n.Readers,
		}
		for i, item := range n.Items {
			out.Items[i].Expr = change(item.Expr)
		}
		for i, x := range n.Also {
			out.Also[i] = change(x)
		}
		return out
	case *plan.DistinctRows:
		out := &plan.DistinctRows{
			Input: changed(n.Input, change), Values: slices.Clone(n.Values), Computed: slices.Clone(n.Computed), Wanted: n.Wanted,
		}
		for i, x := range n.Values {
			out.Values[i] = change(x)
		}
		for i, x := range n.Computed {
			out.Computed[i] = change(x)
		}
		return out
	case *plan.Sort:
		out := &plan.Sort{Input: changed(n.Input, change), Keys: slices.Clone(n.Keys), Wanted: n.Wanted}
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
func (c compiler) textAndConstant(e *plan.Compare) (x plan.Expr, constant *plan.Const, ok bool) {
	x = e.Left
	if constant, ok = e.Right.(*plan.Const); !ok {
		x = e.Right
		if constant, ok = e.Left.(*plan.Const); !ok {
			return nil, nil, false
		}
	}
	return x, constant, constant.Typ.Kind == value.KindVarchar && !constant.Value.IsNull() && c.fromInput(c.written(x))
}

// named is a place of the input as a query names it. One that ORDER BY takes from
// a * has the * as its text.
func (c compiler) named(place plan.Expr) string {
	text := c.text(c.at(place))
	if col, ok := place.(*plan.Column); ok && (text == "" || strings.Contains(text, "*")) {
		return keyword.Quote(col.Name)
	}
	return text
}

// count is how many rows a warning is about, and the first of them: of is a
// comparison that has another answer in that row, and text what it compared there.
type count struct {
	rows, first int
	text        string
	of          *textual
	// among is run.of, once the warning is written.
	among string
}

func (n *count) add(at int, text string, of *textual) {
	if n.rows++; n.rows == 1 || at < n.first {
		n.first, n.text, n.of = at, text, of
	}
}

func (n *count) String() string {
	which := ". The first is row "
	if n.rows == 1 {
		which = ". It is row "
	}
	return " in " + many(n.rows, "row") + which + itoa(n.first+1) + " of " + n.among + ", with " + literal(n.text) + "."
}

func withFormat(name string) string { return "strptime(" + name + ", '…')" }

// anyFormat ends a sentence with a format in the form of texts. It is an example:
// quern does not choose one, because 01/02/2026 does not say which part is the
// month.
func anyFormat(texts iter.Seq[string]) string {
	format, ok := formatLike(texts)
	if !ok {
		format = exampleFormat
	}
	return ", with a format such as '" + format + "'."
}

// unread are the texts of the column that a cast does not read as a date, first
// the one that a message shows: those that need the format.
func (t *textual) unread(shown string, rows inputRows) iter.Seq[string] {
	return func(yield func(string) bool) {
		if _, reads := dateText.read(shown, t.zone); !reads && !yield(shown) {
			return
		}
		for _, row := range rows {
			v, err := t.column(row)
			if err != nil || v.IsNull() {
				continue
			}
			if _, reads := dateText.read(v.Str(), t.zone); !reads && !yield(v.Str()) {
				return
			}
		}
	}
}

// sortedAsText returns the warning for the sort key at a position that is a text
// of the input, or nil. Of ORDER BY ALL, the warning is about the ALL, and its hint
// writes out the keys.
func (c compiler) sortedAsText(sort *plan.Sort, at int, list *plan.Project, rows inputRows) *diag.Warning {
	key := sort.Keys[at]
	if key.Expr.Type().Kind != value.KindVarchar || !c.fromInput(key.Expr) {
		return nil
	}
	column, err := c.compile(key.Expr)
	if err != nil {
		return nil
	}
	texts := func(yield func(string) bool) {
		for _, row := range rows {
			if v, err := column(row); err == nil && !v.IsNull() && !yield(v.Str()) {
				return
			}
		}
	}
	n := 0
	as, before, after := textOrder(func(yield func(string) bool) {
		for text := range texts {
			if n++; !yield(text) {
				return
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
	if at := c.at(key.Expr); at.Length > 0 && at.Offset >= endOfItems(list) {
		w.Span = &at // and not what an alias or a number stands for
	}
	by := "ORDER BY " + name
	if sort.All.Length > 0 {
		by = "ORDER BY ALL"
	}
	w.Message = name + " is a text, so " + by + " compared texts, character by character, and not " + as.plural() +
		": " + literal(before) + " is before " + literal(after) + "."
	switch {
	case as == numberText && sort.All.Length > 0:
		entry := c.text(sort.All)
		if len(entry) < len("all") {
			break
		}
		var keys []string
		for i, k := range sort.Keys {
			key := c.named(k.Expr)
			switch _, constant := k.Expr.(*plan.Const); {
			case i == at:
				key = "try_cast(" + name + " as double)"
			case constant:
				continue // it sorts nothing, and ORDER BY reads a whole number as the number of a column
			}
			keys = append(keys, key+entry[len("all"):])
		}
		w.Span, w.Hint = &sort.All, strings.Join(keys, ", ")
	case as == numberText:
		w.Hint = "try_cast(" + name + " as double)"
	default:
		w.Message += " To sort by date, name the format: " + withFormat(name) + anyFormat(texts)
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
