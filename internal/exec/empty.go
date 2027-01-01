package exec

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/hint"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// empty reports which condition matched nothing, when no row passed
// (diag.NoRowsMatched). That is not the same as a result without rows: count(*)
// gives one row for no input, and LIMIT 0 none for all of it.
//
// Below a GROUP BY that is the WHERE, then the sides of HAVING that read what the
// query groups by, which are tested before the rows are grouped, and then the rest
// of HAVING, over the groups.
func empty(f *facts) []diag.Warning {
	if f.where != nil && f.passed == 0 {
		return f.ofNoRows(f.run.ofUnnests(unmatched(f.run, "row", f.where, f.in.Rows, f.passed, nil)))
	}
	if f.grouped != nil && f.agg != nil && len(f.aggIn.vals) == 0 {
		cond := f.grouped.Grouped
		if f.grouped.Having {
			cond = f.grouped.Cond
		}
		rows := make([][]value.Value, len(f.toGroup))
		for i, at := range f.toGroup {
			rows[i] = f.in.Rows[at]
		}
		return f.ofNoRows(f.run.ofUnnests(unmatched(f.run, "row", &plan.Filter{Input: f.grouped.Input, Cond: cond}, rows, 0, f.agg.Groups)))
	}
	if f.having != nil {
		return unmatched(f.run, "group", f.having, f.groups, f.havingKept, nil)
	}
	return nil
}

// ofUnnests ends each warning about the rows that the UNNESTs of FROM made with
// what those rows are, since the values that it counts are of them: These are the
// rows that unnest(tags) made, which left out 3 rows whose list is [] or NULL.
func (r *run) ofUnnests(out []diag.Warning) []diag.Warning {
	var calls []string
	left := 0
	for _, gone := range r.unnested {
		if !gone.node.FromTable || len(gone.node.Calls) == 0 {
			continue
		}
		for _, at := range gone.node.Calls {
			calls = append(calls, r.compiler(gone.node.Input).text(at))
		}
		left += len(gone.rows)
	}
	if len(calls) == 0 {
		return out
	}
	made := calls[0]
	if n := len(calls); n > 1 {
		made = strings.Join(calls[:n-1], ", ") + " and " + calls[n-1]
	}
	end := " These are the rows that " + made + " made"
	switch {
	case left == 1:
		end += ", which left out 1 row whose list is [] or NULL"
	case left > 1:
		end += ", which left out " + itoa(left) + " rows whose list is [] or NULL"
	}
	for i := range out {
		out[i].Message += end + "."
	}
	return out
}

// ofNoRows begins the first warning with what the aggregates are, if the query
// aggregates all rows and no row is left: the result still has its one row, so
// the number of rows does not show it.
func (f *facts) ofNoRows(out []diag.Warning) []diag.Warning {
	if len(out) == 0 || f.agg == nil || len(f.agg.Groups) > 0 || len(f.agg.Calls) == 0 || f.having != nil && f.havingKept == 0 {
		return out
	}
	const most = 3
	c := f.run.quiet(f.agg.Input)
	var parts []string
	for i, call := range f.agg.Calls {
		if i == most {
			parts = append(parts, fmt.Sprintf("%d more", len(f.agg.Calls)-most))
			break
		}
		v, err := call.Impl.Aggregate().Result()
		if err != nil {
			return out
		}
		shown := "NULL"
		if !v.IsNull() {
			shown = (&valueCounts{typ: call.Impl.Result, zone: c.run.zone}).literal(v)
		}
		parts = append(parts, c.quoted(call.Span)+" is "+shown)
	}
	list := strings.Join(parts, ", ")
	if n := len(parts); n > 1 {
		list = strings.Join(parts[:n-1], ", ") + " and " + parts[n-1]
	}
	out[0].Message = "No row is left to aggregate, so " + list + " in the one row of the result. " + out[0].Message
	return out
}

// unmatched says why a filter kept none of the rows that it read, which are
// rows of the input or groups (unit). There is a
// warning for each condition between the ANDs that is true for no row, with the
// values that its columns do have. If each of them is true for some row, there is
// one warning, with the number of rows for each.
//
// A condition is computed for every row here, so also for those that another one
// had dropped. A row for which that fails does not match.
//
// groups are what the query groups by, for the sides of HAVING that are tested on
// the rows of the input (plan.Filter.Grouped), and nil for any other filter.
func unmatched(r *run, unit string, filter *plan.Filter, rows [][]value.Value, kept int, groups []plan.Expr) []diag.Warning {
	if kept > 0 || len(rows) == 0 {
		return nil
	}
	s := &search{c: r.quiet(filter.Input), rows: rows, unit: unit}
	s.regrouped = s.c.groupsIn(filter.Cond, s.c.writtenGroups(groups))
	conds := s.c.sides(filter.Cond, plan.And)
	counts := make([]int, len(conds))
	for i, cond := range conds {
		n, ok := s.count(cond)
		if !ok {
			return nil // a bug, because the filter has compiled; it costs only the notice
		}
		counts[i] = n
	}
	var out []diag.Warning
	for i, cond := range conds {
		if counts[i] == 0 {
			out = append(out, s.missed(cond))
		}
	}
	if out == nil {
		out = append(out, s.apart(filter.Cond, conds, counts))
	}
	return out
}

// quiet is the compiler for the expressions of a notice over the rows of input.
// They do not count for Result.ZoneUsed.
func (r *run) quiet(input plan.Node) compiler {
	own := *r
	own.zone = &value.Zone{Loc: r.zone.Loc}
	return own.compiler(input)
}

// chain returns the conditions that a run of ANDs or of ORs joins, in the order of
// the query. The tree of a long run is as deep to the left as the run is long.
func chain(e plan.Expr, op plan.LogicOp) []plan.Expr { return chainOf(e, op, nil) }

// filters returns the conditions that DuckDB filters by, each on its own, for
// the condition cond of a filter: the sides of the AND at its top, and those of
// the AND that DuckDB makes of the NOT of an OR there (plan.Not, Split). Such an
// AND is one of them, with all its sides, where DuckDB took a part out of the OR
// (plan.OneFilter).
func filters(cond plan.Expr) []plan.Expr {
	var out []plan.Expr
	for _, side := range chainOf(cond, plan.And, plan.OneFilter) {
		if not, ok := side.(*plan.Not); ok && not.Split != nil {
			if and, ok := not.Split.(*plan.Logic); ok && and.Op == plan.And && !plan.OneFilter(and) {
				out = append(out, filters(and)...)
				continue
			}
		}
		out = append(out, side)
	}
	return out
}

// sides is chain for a notice: the column of a query in FROM is one condition,
// whatever its expression is (pos).
func (c compiler) sides(e plan.Expr, op plan.LogicOp) []plan.Expr {
	return chainOf(e, op, c.isNamed)
}

// chainOf is chain, but an expression for which whole is true is one condition.
func chainOf(e plan.Expr, op plan.LogicOp, whole func(plan.Expr) bool) []plan.Expr {
	var rights []plan.Expr
	for {
		l, ok := e.(*plan.Logic)
		if !ok || l.Op != op || whole != nil && whole(e) {
			break
		}
		rights = append(rights, l.Right)
		e = l.Left
	}
	out := []plan.Expr{e}
	for _, right := range slices.Backward(rights) {
		out = append(out, chainOf(right, op, whole)...)
	}
	return out
}

// search looks at rows again for what a condition did not find in them.
type search struct {
	c    compiler
	rows [][]value.Value
	// unit is what a row of rows is to the reader: "row", or "group" above a
	// GROUP BY.
	unit string
	// regrouped are where the condition is a side of HAVING that writes a group again
	// to read it, as in `group by x like 'a%' having x like 'a%'`, and where a change
	// inside would no longer read the group (writtenGroups). A hint keeps each of
	// them as it is. The query means the same value in GROUP BY, so the right hint
	// would change it there too, and the hint of a warning is only the text in the
	// place of its span.
	regrouped []diag.Span
}

// count returns for how many rows a condition is true.
func (s *search) count(cond plan.Expr) (n int, ok bool) {
	eval, err := s.c.condition(cond)
	if err != nil {
		return 0, false
	}
	for _, row := range s.rows {
		if holds(eval, row) {
			n++
		}
	}
	return n, true
}

// holds reports whether a condition is true for a row. An error is not true.
func holds(cond evaluator, row []value.Value) bool {
	v, err := cond(row)
	return err == nil && !v.IsNull() && v.Bool()
}

// apart is the warning for conditions that are each true for some row, but never
// for the same one.
func (s *search) apart(whole plan.Expr, conds []plan.Expr, counts []int) diag.Warning {
	const most = 10
	var parts, columns []string
	for i, cond := range conds {
		if i < most {
			parts = append(parts, fmt.Sprintf("%s (%s)", s.c.quoted(s.c.at(cond)), many(counts[i], s.unit)))
		}
		columns = append(columns, s.c.columns(cond)...)
	}
	if more := len(conds) - most; more > 0 {
		parts = append(parts, fmt.Sprintf("%d more", more))
	}
	return s.warning(whole, "Every condition matches some "+s.unit+", but no "+s.unit+" matches all of them: "+strings.Join(parts, ", ")+".", columns)
}

func (s *search) warning(cond plan.Expr, message string, columns []string) diag.Warning {
	w := diag.Warning{Kind: diag.NoRowsMatched, Message: message, Columns: once(columns)}
	if at := s.c.at(cond); at.Length > 0 {
		w.Span = &at
	}
	return w
}

// missed is the warning for a condition that is true for no row.
func (s *search) missed(cond plan.Expr) diag.Warning {
	const (
		most = 3
		// pairs is how many times a value is compared with a constant. Each takes a
		// few microseconds for a title, and a list of 50 titles over 100,000 rows took
		// 12 seconds.
		pairs = 200_000
		// steps is the same limit for long texts: a comparison takes up to one step
		// for each character of the value and each one of the constant. 2,000 texts
		// of 5,000 characters beside one of that length took 9 seconds. 200,000
		// titles of 40 characters stay below it.
		steps = 400_000_000
	)
	at, named := s.c.pos(cond)
	message := []string{"No " + s.unit + " matches " + s.c.quoted(at) + "."}
	subjects := s.subjects(cond)
	if len(subjects) == 0 {
		message[0] = "No " + s.unit + " matches " + s.c.quoted(at) + ", which is " + s.always(cond) + " whatever the " + s.unit + " is."
	}
	var about, candidates []string
	var swaps []swap
	for i, sub := range subjects {
		if i == most {
			var names []string
			for _, other := range subjects[most:] {
				names = append(names, other.name)
			}
			message = append(message, "It also reads "+strings.Join(names, ", ")+".")
			break
		}
		t := s.tally(sub)
		message = append(message, t.String())
		left := steps
		for i, want := range sub.wants {
			if i > 0 && (i+1)*len(t.values) > pairs {
				about = append(about, cut(i, len(sub.wants)))
				break
			}
			found, ok := s.near(t, want, len(sub.wants) == 1, &left)
			if !ok {
				about = append(about, cut(i, len(sub.wants)))
				break
			}
			about = append(about, found.says...)
			candidates = append(candidates, found.values...)
			swaps = append(swaps, found.swaps...)
		}
	}
	if like, ok := cond.(*plan.Like); ok && !named {
		says, instead := s.ilike(like)
		about, swaps = append(about, says...), append(swaps, instead...)
	}
	w := s.warning(cond, strings.Join(append(message, about...), " "), s.c.columns(cond))
	w.Candidates = once(candidates)
	w.Hint = s.c.swapped(at, slices.DeleteFunc(swaps, func(x swap) bool { return s.c.changesGroup(x.at, x.text, s.regrouped) }))
	return w
}

// cut says that the search for close values ended after n of the constants of a
// condition.
func cut(n, of int) string {
	switch {
	case n > 0:
		return fmt.Sprintf("quern looked only for values close to the first %d of the %d in the query.", n, of)
	case of == 1:
		return "quern did not look for values close to the one in the query: the texts are too long for that."
	}
	return fmt.Sprintf("quern looked for values close to none of the %d in the query: the texts are too long for that.", of)
}

// always is what a condition that reads no column gives, if that is not true.
func (s *search) always(cond plan.Expr) string {
	eval, err := s.c.condition(cond)
	if err != nil {
		return "not true"
	}
	switch v, err := eval(nil); {
	case err != nil:
		return "an error"
	case v.IsNull():
		return "NULL"
	}
	return "false"
}

// once returns texts without the ones that are there twice, in the same order.
func once(texts []string) []string {
	var out []string
	for _, text := range texts {
		if !slices.Contains(out, text) {
			out = append(out, text)
		}
	}
	return out
}

// subject is something that a condition compares: a column, or an expression over
// columns.
type subject struct {
	// expr is what the query wrote, and compared the same with the cast that the
	// comparison needs. For a list whose elements are compared, both are the list,
	// and elems is set.
	expr, compared plan.Expr
	elems          bool
	name           string
	// ranged says that a comparison asks for an order.
	ranged bool
	wants  []want
}

// want is a constant that a subject has to be equal to.
type want struct {
	constant plan.Expr
	// test is the comparison of the two.
	test plan.Expr
}

// subjects returns what a condition compares, in the order of the query.
func (s *search) subjects(cond plan.Expr) []*subject {
	var out []*subject
	add := func(compared plan.Expr, elems, ranged bool, wants ...want) {
		if foldable(compared) {
			return
		}
		expr := s.c.written(compared)
		name := s.c.quoted(s.c.at(expr))
		i := slices.IndexFunc(out, func(o *subject) bool { return o.name == name && o.elems == elems })
		if i < 0 {
			i = len(out)
			out = append(out, &subject{expr: expr, compared: compared, elems: elems, name: name})
		}
		out[i].ranged = out[i].ranged || ranged
		out[i].wants = append(out[i].wants, wants...)
	}
	// equal is a constant that x has to be equal to, unless a NOT is around it.
	equal := func(constant, test plan.Expr, negated bool) []want {
		if negated || !foldable(constant) {
			return nil
		}
		return []want{{constant, test}}
	}
	var look func(e plan.Expr, negated bool)
	look = func(e plan.Expr, negated bool) {
		if s.c.isNamed(e) {
			add(e, false, false) // a column of a query in FROM, as the query sees it
			return
		}
		switch e := e.(type) {
		case *plan.Logic:
			for _, side := range s.c.sides(e, e.Op) {
				look(side, negated)
			}
		case *plan.Not:
			look(e.X, !negated)
		case *plan.IsBool:
			look(e.X, negated != (e.Negated == e.Value))
		case *plan.IsNull:
			add(e.X, false, false)
		case *plan.Compare:
			ranged := e.Op == plan.Lt || e.Op == plan.Le || e.Op == plan.Gt || e.Op == plan.Ge
			unequal := negated || e.Op != plan.Eq && e.Op != plan.NotDistinct
			add(e.Left, false, ranged, equal(e.Right, e, unequal)...)
			add(e.Right, false, ranged, equal(e.Left, e, unequal)...)
		case *plan.In:
			var wants []want
			for _, entry := range e.List {
				wants = append(wants, equal(entry, e, negated != e.Negated)...)
			}
			add(e.X, false, false, wants...)
			for _, entry := range e.List {
				add(entry, false, false)
			}
		case *plan.EqualsAny:
			add(e.X, false, false)
			add(e.List, true, false, equal(e.X, e, negated)...)
		case *plan.Like:
			add(e.X, false, false)
			add(e.Pattern, false, false)
			if e.Escape != nil {
				add(e.Escape, false, false)
			}
		case *plan.Call:
			if e.Func.Name == "list_contains" {
				add(e.Args[0], true, false, equal(e.Args[1], e, negated)...)
				add(e.Args[1], false, false)
				return
			}
			if e.Type().Kind != value.KindBoolean {
				add(e, false, false)
				return
			}
			for _, arg := range e.Args {
				add(arg, false, false)
			}
		case *plan.Cast:
			if e.Implicit {
				look(e.X, negated)
				return
			}
			add(e, false, false)
		default:
			add(e, false, false)
		}
	}
	look(cond, false)
	return out
}

// written returns e without the casts that the query did not write.
func (c compiler) written(e plan.Expr) plan.Expr {
	for {
		cast, ok := e.(*plan.Cast)
		if !ok || !cast.Implicit || c.isNamed(e) {
			return e
		}
		e = cast.X
	}
}

// valueCounts are the different values of a subject.
type valueCounts struct {
	subject *subject
	unit    string
	// typ is the type of the values, and as the one in which they are compared.
	typ, as value.Type
	zone    *value.Zone
	// values are in the order in which they first appear.
	values []valueCount
	// rows is how many rows there are. In failed of them the subject cannot be
	// computed, and in nulls it is NULL, or a list without an element that is not.
	rows, nulls, failed int
}

type valueCount struct {
	value value.Value
	rows  int
	// last is the last row that has it.
	last int
}

func (s *search) tally(sub *subject) *valueCounts {
	t := &valueCounts{subject: sub, typ: sub.expr.Type(), as: sub.compared.Type(), zone: s.c.run.zone, rows: len(s.rows), unit: s.unit}
	if sub.elems {
		t.typ, t.as = elementType(t.typ), elementType(t.as)
	}
	eval, err := s.c.compile(sub.expr)
	if err != nil {
		t.failed = t.rows
		return t
	}
	found := map[string]int{}
	var key []byte
	add := func(v value.Value, row int) {
		key = v.AppendKey(key[:0])
		at, ok := found[string(key)]
		if !ok {
			at = len(t.values)
			found[string(key)] = at
			t.values = append(t.values, valueCount{value: v, last: -1})
		}
		if c := &t.values[at]; c.last != row {
			c.rows++
			c.last = row
		}
	}
	for i, row := range s.rows {
		v, err := eval(row)
		switch {
		case err != nil:
			t.failed++
		case v.IsNull():
			t.nulls++
		case !sub.elems:
			add(v, i)
		default:
			some := false
			for _, elem := range v.Elems() {
				if !elem.IsNull() {
					add(elem, i)
					some = true
				}
			}
			if !some {
				t.nulls++
			}
		}
	}
	return t
}

func elementType(t value.Type) value.Type {
	if t.Kind == value.KindList {
		return *t.Elem
	}
	return value.NullType
}

// String says which values there are: all of them if they are few, and otherwise
// how many, with the smallest and the largest one or with some of them.
func (t *valueCounts) String() string {
	name, null := t.subject.name, "is NULL"
	if t.subject.elems {
		null = "has no element"
	}
	switch {
	case t.failed == t.rows:
		return name + " cannot be computed for any " + t.unit + "."
	case t.nulls == t.rows && t.subject.elems:
		return name + " has no element in any " + t.unit + "."
	case t.nulls == t.rows:
		return name + " is NULL in every " + t.unit + "."
	}
	var parts []string
	if len(t.values) > 0 {
		parts = append(parts, t.list())
	}
	if t.nulls > 0 {
		parts = append(parts, null+" in "+many(t.nulls, t.unit))
	}
	if t.failed > 0 {
		parts = append(parts, "cannot be computed for "+many(t.failed, t.unit))
	}
	return name + " " + strings.Join(parts, ", and ") + "."
}

func (t *valueCounts) list() string {
	const (
		all      = 20
		width    = 400
		examples = 3
	)
	what := "value"
	if t.subject.elems {
		what = "element"
	}
	if len(t.values) <= all {
		byRows := slices.Clone(t.values)
		slices.SortStableFunc(byRows, func(a, b valueCount) int { return b.rows - a.rows })
		var texts []string
		for i, c := range byRows {
			text := t.literal(c.value)
			switch {
			case byRows[0].rows == 1: // so is every other one
			case i == 0:
				text += " (" + many(c.rows, t.unit) + ")"
			default:
				text += fmt.Sprintf(" (%d)", c.rows)
			}
			texts = append(texts, text)
		}
		if list := strings.Join(texts, ", "); utf8.RuneCountInString(list) <= width {
			return "has " + many(len(t.values), what) + ": " + list
		}
	}
	list := "has " + many(len(t.values), "different "+what) + ", "
	if least, most, ok := t.ends(); ok {
		return list + "from " + t.literal(least) + " to " + t.literal(most)
	}
	var some []string
	for _, c := range t.values[:min(examples, len(t.values))] {
		some = append(some, t.literal(c.value))
	}
	return list + "such as " + strings.Join(some, ", ")
}

// ends returns the smallest and the largest value, if their order says something:
// for numbers, dates and times, and for a comparison that asks for the order.
func (t *valueCounts) ends() (least, most value.Value, ok bool) {
	if !t.subject.ranged && !ordered(t.typ.Kind) {
		return value.Null, value.Null, false
	}
	least, most = t.values[0].value, t.values[0].value
	for _, c := range t.values {
		if value.Compare(c.value, least) < 0 {
			least = c.value
		}
		if value.Compare(c.value, most) > 0 {
			most = c.value
		}
	}
	return least, most, true
}

// ordered reports whether a type is one of numbers, dates or times.
func ordered(k value.Kind) bool {
	switch k {
	case value.KindInteger, value.KindBigInt, value.KindHugeInt, value.KindUHugeInt, value.KindBigNum, value.KindDouble, value.KindDecimal,
		value.KindDate, value.KindTime, value.KindTimestamp, value.KindTimestampTZ:
		return true
	}
	return false
}

// literal is a value as SQL writes it, or its start if it is long.
func (t *valueCounts) literal(v value.Value) string {
	switch t.typ.Kind {
	case value.KindBoolean, value.KindInteger, value.KindBigInt, value.KindHugeInt, value.KindUHugeInt, value.KindBigNum, value.KindDouble, value.KindDecimal,
		value.KindList, value.KindStruct, value.KindMap:
		return shortened(t.text(v))
	case value.KindJSON:
		if !strings.HasPrefix(v.Str(), `"`) {
			return shortened(v.Str())
		}
	}
	return literal(t.text(v))
}

// text is a value as the input wrote it, or as a cast to VARCHAR gives it.
func (t *valueCounts) text(v value.Value) string {
	if source, ok := v.Source(); ok {
		return source
	}
	text, err := value.Cast(v, t.typ, value.VarcharType, t.zone)
	if err != nil {
		return v.Text()
	}
	return text.Str()
}

// literal is a text as SQL writes it, or its start if it is long.
func literal(text string) string { return quote(shortened(text)) }

func quote(text string) string { return "'" + strings.ReplaceAll(text, "'", "''") + "'" }

// shortened returns a text, or its start and "…" if it is long.
func shortened(text string) string { return start(text, 40) }

func start(text string, most int) string {
	for at := range text {
		if most == 0 {
			return text[:at] + "…"
		}
		most--
	}
	return text
}

func many(n int, name string) string {
	if n == 1 {
		return "1 " + name
	}
	return fmt.Sprintf("%d %ss", n, name)
}

// finding is what there is in place of a constant that no row has.
type finding struct {
	says, values []string
	swaps        []swap
}

// near looks for the values that a constant was probably meant to be. alone says
// that the condition has no other constant for the same subject. left is how many
// steps the search may still take, and near takes its own from it. It returns
// false, and looks for nothing, if it would need more.
func (s *search) near(t *valueCounts, w want, alone bool, left *int) (finding, bool) {
	eval, err := s.c.compile(w.constant)
	if err != nil {
		return finding{}, true
	}
	wanted, err := eval(nil) // it reads no column
	if err != nil || wanted.IsNull() {
		return finding{}, true
	}
	if wanted.Kind() != value.KindVarchar {
		as := t.as
		if isMixed(w.test) && as.Kind != wanted.Kind() && as.Kind != value.KindJSON {
			// The two sides of a comparison marked Mixed are brought to the type in
			// which they compare, for each entry of an IN on its own (compiler.mixed):
			// a HUGEINT that DuckDB has as a DOUBLE, beside a text of the input.
			common, ok := value.CompareType(as, w.constant.Type(), false)
			if !ok {
				return finding{}, true
			}
			if wanted, err = value.Cast(wanted, w.constant.Type(), common, t.zone); err != nil {
				return finding{}, true
			}
			as = common
		}
		return finding{values: t.around(wanted, as)}, true
	}
	found, ok := s.nearText(t, w, wanted.Str(), alone, left)
	return found, ok
}

// isMixed reports whether test is a comparison marked Mixed, whose sides are
// brought to a common type only when a row is read.
func isMixed(test plan.Expr) bool {
	switch e := test.(type) {
	case *plan.Compare:
		return e.Mixed
	case *plan.In:
		return e.Mixed
	}
	return false
}

// nearText is near for a constant that is the text written.
func (s *search) nearText(t *valueCounts, w want, written string, alone bool, left *int) (finding, bool) {
	compare, isCompare := w.test.(*plan.Compare)
	if written == `\N` && !t.subject.elems {
		if t.nulls == 0 {
			return finding{says: []string{`quern prints NULL as \N, and ` + t.subject.name + " is never NULL."}}, true
		}
		out := finding{says: []string{`quern prints NULL as \N.`}}
		if isCompare {
			out.swaps = []swap{{compare.Span, s.c.text(s.c.at(t.subject.expr)) + " is null"}}
		}
		return out, true
	}
	rows := make(map[string]int, len(t.values))
	texts := make([]string, 0, len(t.values))
	chars := 0
	for _, c := range t.values {
		v, err := value.Cast(c.value, t.typ, value.VarcharType, t.zone)
		if err != nil {
			return finding{}, true
		}
		rows[v.Str()] = c.rows
		texts = append(texts, v.Str())
		chars += utf8.RuneCountInString(v.Str())
	}
	if rows[written] > 0 {
		return finding{}, true // it is there, and something else drops its rows
	}
	if *left -= chars * utf8.RuneCountInString(written); *left < 0 {
		return finding{}, false
	}
	out := finding{values: hint.Values(texts, written)}
	if len(out.values) == 0 {
		return finding{}, true
	}
	best := out.values[0]
	if !alone {
		out.values = out.values[:1]
	}
	difference := hint.Difference(written, best)
	if difference != "" {
		out.says = []string{literal(best) + " differs from " + literal(written) + " only in " + difference + "."}
	} else if rows[best] < 2 {
		// The value of a single row is an id or a title, and another one of those is
		// a candidate, but not what to write instead.
		return out, true
	}
	if pattern, ok := hint.Pattern(best); !ok {
		out.swaps = []swap{{s.c.at(w.constant), quote(best)}}
	} else if isCompare {
		out.swaps = []swap{{compare.Span, s.c.text(s.c.at(t.subject.expr)) + " like " + quote(pattern)}}
	}
	return out, true
}

// around returns the values right below and above a number, a date or a time,
// compared as the type as.
func (t *valueCounts) around(wanted value.Value, as value.Type) []string {
	if !ordered(wanted.Kind()) || as.Kind != wanted.Kind() {
		return nil
	}
	var below, above value.Value
	var out [2]string
	for _, c := range t.values {
		v, err := value.Cast(c.value, t.typ, as, t.zone)
		if err != nil {
			continue
		}
		switch order := value.Compare(v, wanted); {
		case order < 0 && (below.IsNull() || value.Compare(v, below) > 0):
			below, out[0] = v, t.text(c.value)
		case order > 0 && (above.IsNull() || value.Compare(v, above) < 0):
			above, out[1] = v, t.text(c.value)
		}
	}
	return slices.DeleteFunc(out[:], func(text string) bool { return text == "" })
}

var likeWord = regexp.MustCompile(`(?i)\blike\b`)

// ilike says so if a LIKE would match some row without regard to case.
func (s *search) ilike(e *plan.Like) (says []string, instead []swap) {
	if e.Negated || e.IgnoreCase {
		return nil, nil
	}
	loose := *e
	loose.IgnoreCase = true
	n, ok := s.count(&loose)
	if !ok || n == 0 {
		return nil, nil
	}
	before := s.c.text(diag.Span{Offset: e.Span.Offset, Length: s.c.at(e.Pattern).Offset - e.Span.Offset})
	if words := likeWord.FindAllStringIndex(before, -1); len(words) > 0 {
		last := words[len(words)-1]
		instead = []swap{{diag.Span{Offset: e.Span.Offset + last[0], Length: last[1] - last[0]}, "ilike"}}
	}
	return []string{"Without regard to upper and lower case, it matches " + many(n, s.unit) + "."}, instead
}

// swap is another text for a part of the query.
type swap struct {
	at   diag.Span
	text string
}

// swapped returns the text of the query at a span with other texts in it, or ""
// if there are none, or if one is for a part that is somewhere else: an alias
// stands for an expression of the select list.
func (c compiler) swapped(at diag.Span, swaps []swap) string {
	swaps = slices.Clone(swaps)
	slices.SortStableFunc(swaps, func(a, b swap) int { return a.at.Offset - b.at.Offset })
	swaps = slices.Compact(swaps)
	text := c.text(at)
	if len(swaps) == 0 || text == "" {
		return ""
	}
	var out strings.Builder
	from := at.Offset
	for _, s := range swaps {
		if s.at.Length <= 0 || s.at.Offset < from || s.at.End() > at.End() {
			return ""
		}
		out.WriteString(c.run.query.SQL[from:s.at.Offset] + s.text)
		from = s.at.End()
	}
	return out.String() + c.run.query.SQL[from:at.End()]
}

// quoted is a part of the query in a message, or its start if it is long.
func (c compiler) quoted(at diag.Span) string {
	const most = 100
	if text := c.text(at); text != "" {
		return start(text, most)
	}
	return "the condition"
}

// columns returns the places of the input that an expression reads: a column, or a
// field or an element of one.
func (c compiler) columns(e plan.Expr) []string {
	if c.fromInput(e) {
		if text := c.text(c.at(e)); text != "" {
			return []string{text}
		}
		return nil
	}
	parts := operands(e)
	if l, ok := e.(*plan.Logic); ok {
		parts = c.sides(e, l.Op)
	}
	var out []string
	for _, operand := range parts {
		out = append(out, c.columns(operand)...)
	}
	return out
}

// fromInput reports whether e is a column of the input, or a field or an element of
// one. The column of a query in FROM is one, whatever its expression is (pos).
func (c compiler) fromInput(e plan.Expr) bool {
	for {
		if c.isNamed(e) {
			return true
		}
		switch x := e.(type) {
		case *plan.Column:
			return true
		case *plan.Field:
			e = x.X
		case *plan.Element:
			if !foldable(x.Index) {
				return false
			}
			e = x.X
		default:
			return false
		}
	}
}

// operands returns the expressions that e is made of. A call with a lambda has
// none: the lambda has no value for a row, so what looks at the parts of an
// expression and computes them one by one, as the warnings do, takes the call
// as a whole.
func operands(e plan.Expr) []plan.Expr {
	switch e := e.(type) {
	case *plan.Field:
		return []plan.Expr{e.X}
	case *plan.Element:
		return []plan.Expr{e.X, e.Index}
	case *plan.Slice:
		out := []plan.Expr{e.X}
		for _, bound := range []plan.Expr{e.Begin, e.End} {
			if bound != nil {
				out = append(out, bound)
			}
		}
		return out
	case *plan.Cast:
		return []plan.Expr{e.X}
	case *plan.Compare:
		return []plan.Expr{e.Left, e.Right}
	case *plan.Logic:
		return chain(e, e.Op)
	case *plan.Not:
		return []plan.Expr{e.X}
	case *plan.IsNull:
		return []plan.Expr{e.X}
	case *plan.IsBool:
		return []plan.Expr{e.X}
	case *plan.In:
		return append([]plan.Expr{e.X}, e.List...)
	case *plan.EqualsAny:
		return []plan.Expr{e.X, e.List}
	case *plan.Like:
		if e.Escape == nil {
			return []plan.Expr{e.X, e.Pattern}
		}
		return []plan.Expr{e.X, e.Pattern, e.Escape}
	case *plan.Call:
		if e.Impl.Each != nil {
			return nil
		}
		return e.Args
	}
	return nil
}
