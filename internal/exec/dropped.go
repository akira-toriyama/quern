package exec

import (
	"fmt"
	"iter"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/keyword"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// dropped reports the rows that the WHERE, HAVING or a FILTER of an aggregate lost
// because of a NULL (diag.RowsDroppedByNull).
func dropped(f *facts) []diag.Warning {
	var out []diag.Warning
	if f.where != nil {
		out = append(out, droppedByNull(f.run, "WHERE", f.run.ofInput(), f.where, f.in.Rows, f.null, f.left, nil)...)
	}
	if f.grouped != nil && f.agg != nil {
		cond := f.grouped.Grouped
		if f.grouped.Having {
			cond = f.grouped.Cond
		}
		filter := &plan.Filter{Input: f.grouped.Input, Cond: cond}
		reps := f.groupRows(f.toGroup)
		rows := make([][]value.Value, len(reps))
		for i, at := range reps {
			rows[i] = f.in.Rows[at]
		}
		out = append(out, droppedByNull(f.run, "HAVING", among{"group", func(at int) string { return f.groupName(reps[at]) }}, filter, rows, nullFor(f.run, filter, rows), nil, f.agg.Groups)...)
	}
	if f.having != nil {
		out = append(out, droppedByNull(f.run, "HAVING", f.ofGroups(), f.having, f.groups, f.havingNull, f.havingLeft, nil)...)
	}
	if f.agg != nil {
		for i := range f.agg.Calls {
			call := &f.agg.Calls[i]
			if call.Filter == nil {
				continue
			}
			filter := &plan.Filter{Input: f.agg.Input, Cond: call.Filter}
			out = append(out, droppedByNull(f.run, "FILTER", among{"row", func(at int) string { return f.run.ofInput().name(f.aggIn.input(at)) }}, filter, f.aggIn.vals, nullFor(f.run, filter, f.aggIn.vals), nil, nil)...)
		}
	}
	return out
}

// among is what the rows that a notice looks at are to its reader: rows of the
// input, or groups. name names the one at a position.
type among struct {
	unit string
	name func(at int) string
}

// ofInput is among for the rows of the input. A row that an UNNEST of FROM made
// has the number of the row that it came from.
func (r *run) ofInput() among {
	return among{"row", r.rowName}
}

// ofGroups is among for the groups of the query.
func (f *facts) ofGroups() among {
	return among{"group", func(at int) string {
		if i := f.firstIn[at]; i != noRow {
			return f.groupNameOf(f.aggIn.vals[i], f.first[at])
		}
		return f.groupName(noRow)
	}}
}

// groupName names the group of a row of the input by what the query groups by:
// the group where lane = 'ready'.
func (f *facts) groupName(row int) string {
	if row == noRow {
		return f.groupNameOf(nil, row)
	}
	return f.groupNameOf(f.in.Rows[row], row)
}

// groupNameOf names the group of vals, a row that the plan.Aggregate read, which
// came from row of the input.
func (f *facts) groupNameOf(vals []value.Value, row int) string {
	switch {
	case len(f.agg.Groups) == 0:
		// Also where no row is left: the query aggregates all of them.
		return "the group of all rows"
	case row == noRow:
		return "the group of no row"
	}
	c := f.run.quiet(f.agg.Input)
	aliases := f.groupAliases(c)
	var parts []string
	for i, g := range f.agg.Groups {
		eval, err := c.compile(g)
		if err != nil {
			return "the group of " + f.run.rowName(row)
		}
		v, err := eval(vals)
		if err != nil {
			return "the group of " + f.run.rowName(row)
		}
		name := aliases[i]
		if name == "" {
			name = c.quoted(c.at(g))
		}
		if v.IsNull() {
			parts = append(parts, name+" is NULL")
			continue
		}
		parts = append(parts, name+" = "+(&valueCounts{typ: g.Type(), zone: c.run.zone}).literal(v))
	}
	return "the group where " + strings.Join(parts, " and ")
}

// groupAliases returns for each group of f.agg the alias that an item of the
// select list that is the group gives it, as an identifier, or "". A group is
// called by the column of the result that shows it, so the alias tag goes before
// the expression unnest(tags) that it stands for.
func (f *facts) groupAliases(c compiler) []string {
	out := make([]string, len(f.agg.Groups))
	list := listOver(f.query.Root, f.agg)
	if list == nil {
		return out
	}
	for _, item := range list.Items {
		col, ok := item.Expr.(*plan.Column)
		if !ok || col.Index >= len(out) || out[col.Index] != "" {
			continue
		}
		// After the expression come the parentheses around it, and then the alias,
		// with AS or a comment before it: `(g) /* c */ as x`.
		expr := col.Pos()
		rest := strings.TrimSpace(c.text(diag.Span{Offset: expr.End(), Length: item.Span.End() - expr.End()}))
		if expr.Offset < item.Span.Offset || rest == "" || strings.HasSuffix(rest, ")") {
			continue // no alias, or a column of a *
		}
		out[col.Index] = keyword.Quote(item.Name)
	}
	return out
}

// listOver returns the select list that reads the groups of agg: the Project
// above it in the plan under root, or nil.
func listOver(root plan.Node, agg *plan.Aggregate) *plan.Project {
	var list *plan.Project
	for n := root; n != nil; {
		switch x := n.(type) {
		case *plan.Project:
			list, n = x, x.Input
		case *plan.Limit:
			n = x.Input
		case *plan.Sort:
			n = x.Input
		case *plan.DistinctRows:
			n = x.Input
		case *plan.Filter:
			n = x.Input
		case *plan.Aggregate:
			if x == agg {
				return list
			}
			n = x.Input
		case *plan.Unnest:
			n = x.Input
		case *plan.Scan:
			n = x.From
		default:
			return nil
		}
	}
	return nil
}

// groupRows returns of the rows of the input at the positions, one for each group:
// the first one. The groups are those of the GROUP BY, which can have no rows
// yet, because a side of HAVING dropped them before.
func (f *facts) groupRows(positions []int) []int {
	if len(f.agg.Groups) == 0 {
		return positions[:min(len(positions), 1)]
	}
	c := f.run.quiet(f.agg.Input)
	keys := make([]evaluator, len(f.agg.Groups))
	for i, g := range f.agg.Groups {
		var err error
		if keys[i], err = c.compile(g); err != nil {
			return nil
		}
	}
	seen := map[string]bool{}
	var out []int
	var text []byte
	for _, at := range positions {
		text = text[:0]
		for _, key := range keys {
			v, err := key(f.in.Rows[at])
			if err != nil {
				return nil
			}
			text = v.AppendKey(text)
		}
		if !seen[string(text)] {
			seen[string(text)] = true
			out = append(out, at)
		}
	}
	return out
}

// nullFor returns the positions of the rows for which the condition of a filter is
// NULL, as the query computes it.
func nullFor(r *run, filter *plan.Filter, rows [][]value.Value) []int {
	cond, err := r.quiet(filter.Input).condition(filter.Cond)
	if err != nil {
		return nil
	}
	var null []int
	for i, row := range rows {
		if v, err := cond(row); err == nil && v.IsNull() {
			null = append(null, i)
		}
	}
	return null
}

// droppedByNull reports the rows that a filter dropped although its condition
// would have been true with the empty value of the type in the place of each
// NULL: "Rows that a NULL drops" in docs/design.md. clause is what the message
// calls the filter, rows are the rows that it read, of, what they are, and null has
// the positions of those for which the condition was NULL, in ascending order.
//
// A warning keeps two promises, which test/gen checks (Dropped): the query with
// Hint in the place of Span runs, and it has exactly Rows more rows. So there is
// one warning for each test of the condition that is enough to change, and tests
// that some row needs changed together share one. Where no rewrite keeps the
// promises, there is no warning. They end at the condition: the select list can
// still fail for a row that is back, and that error names the row.
//
// left has the positions of the rows that the filter left out, because a query
// around it drops them (plan.Node, Wanted), in ascending order. The condition
// failed for them, and no rewrite brings them into the result, so the promises
// are not about them.
//
// groups are what the query groups by, for the sides of HAVING that are tested on
// the rows of the input (plan.Filter.Grouped), and nil for any other filter.
func droppedByNull(r *run, clause string, of among, filter *plan.Filter, rows [][]value.Value, null, left []int, groups []plan.Expr) []diag.Warning {
	if len(null) == 0 {
		return nil
	}
	quiet := *r // as in facts.eval
	quiet.zone = &value.Zone{Loc: r.zone.Loc}
	d := &drops{c: compiler{run: &quiet, width: len(filter.Input.Columns())}, groups: map[string]*lost{}, left: left}
	d.written = d.c.writtenGroups(groups)
	at, named := d.pos(filter.Cond)
	root, err := d.part(filter.Cond, at, !named, spot{place: split})
	if err != nil {
		return nil // a bug, because the filter has compiled; it costs only the notice
	}
	d.root = root
	for _, at := range null {
		d.count(rows[at], at)
	}
	if len(d.groups) == 0 {
		return nil
	}
	for at, row := range rows {
		if _, gone := slices.BinarySearch(left, at); gone {
			continue
		}
		if slices.ContainsFunc(d.tests, func(t *test) bool { _, err := t.eval(row); return err != nil }) {
			d.failed = append(d.failed, at)
		}
	}
	for _, t := range d.tests {
		if t.counts {
			d.rewrite(t)
		}
	}
	for _, t := range d.tests {
		for len(t.fixes) > 0 && !d.right(t, rows, null) {
			t.fixes = t.fixes[1:]
		}
	}
	return d.warnings(clause, of, rows)
}

// drops looks for the rows that one condition dropped.
type drops struct {
	c     compiler
	root  *part
	tests []*test
	// groups are the rows that count, together where the same tests would keep
	// them. The key names those tests.
	groups map[string]*lost
	// failed has the positions of the rows for which a test fails. The rest of the
	// condition kept that error from the query, and a rewrite can bring it out.
	// left are the rows that the filter left out (droppedByNull), which are not
	// among them.
	failed []int
	left   []int
	// found are the sets of tests of the last call of ways, one after the other, and
	// ends is where each ends. key is that of the group. They are here to be used
	// again for the next row.
	found []*test
	ends  []int
	key   []byte
	// written are what the query groups by, but for its columns, where the
	// condition is a side of HAVING that reads the groups. Such a side writes a
	// group again to read it, as in `group by x <= 1 having x <= 1`, and a rewrite
	// that changes the inside of one no longer reads the group: the binder refuses
	// x there. A fix keeps each of them whole.
	written []plan.Expr
}

// lost are dropped rows that count. A change of any one of the tests in keeps,
// with the tests that share its warning, keeps them.
type lost struct {
	keeps       []*test
	rows, first int
}

// A part is an AND, OR or NOT of the condition, or a test, which is anything else.
type part struct {
	kind  partKind
	parts []*part // a chain of AND or OR is one part, however long
	test  *test
	// at is the text of the part in the query, without parentheses around it. It
	// has no length if the plan does not say where that is.
	at diag.Span
	spot
	is truth // for the row at hand
}

// A spot is where a part stands in the condition, which decides what an error in
// it does to the row. asValue says that it is below a NOT, where the parts are
// computed with compiler.compile. Elsewhere compiler.part computes them, at a
// place.
type spot struct {
	place   place
	asValue bool
}

// sides are the spots of the first side of a chain of op that is at s, and of the
// others.
func (s spot) sides(op plan.LogicOp) (leftmost, others spot) {
	if s.asValue || s.place == split && op == plan.And {
		return s, s
	}
	if s.place == split {
		s.place = first
	}
	return s, spot{place: later}
}

func (d *drops) compile(e plan.Expr, at spot) (evaluator, error) {
	if at.asValue {
		return d.c.compile(e)
	}
	return d.c.part(e, at.place)
}

type partKind uint8

const (
	isTest partKind = iota
	isAnd
	isOr
	isNot
)

type truth uint8

const (
	isFalse truth = iota
	isTrue
	isNull
	// fails is an error that did not reach the query (compiler.condition).
	fails
)

func truthOf(v value.Value, err error) truth {
	switch {
	case err != nil:
		return fails
	case v.IsNull():
		return isNull
	case v.Bool():
		return isTrue
	}
	return isFalse
}

type test struct {
	index int
	expr  plan.Expr
	part  *part
	// own says that part.at is the text of expr, and not an alias that stands for
	// it. not is the NOT right in front of the test, or nil.
	own bool
	not *part
	// group says that the test is a group that the query writes again (written),
	// which a fix can only test as a whole: `(x <= 1) is not false`.
	group bool

	eval  evaluator
	empty *reading
	// is and read are what the test gives for the row at hand, as it is and with
	// empty values. read is isNull if that does not decide the row.
	is, read truth

	// counts says that a warning is about the test. shares is another test with the
	// same warning, up to the one that is its own.
	counts bool
	shares *test
	// fixes are the rewrites that are left to try, the best one first.
	fixes []fix
}

// A fix is another text for a test, and what the test is worth with it.
type fix struct {
	at   diag.Span
	text string
	eval evaluator
}

// part returns the tree of e. at is its text, and own says that this is the text
// of e, and not an alias that stands for it. Behind an alias, a condition is one
// test: its text is in the select list, where other parts can use it too.
func (d *drops) part(e plan.Expr, at diag.Span, own bool, where spot) (*part, error) {
	p := &part{at: at, spot: where}
	group := own && d.c.isWritten(e, d.written)
	var err error
	switch e := e.(type) {
	case *plan.Not:
		if own && !group {
			p.kind = isNot
			from := diag.Span{Offset: at.Offset + len("not"), Length: at.Length - len("not")}
			err = d.side(p, e.X, at, spot{asValue: true}, func() diag.Span { return d.name(from, atStart) })
			return p, err
		}
	case *plan.Logic:
		if own && !group {
			if p.kind = isOr; e.Op == plan.And {
				p.kind = isAnd
			}
			chain := []*plan.Logic{e}
			for {
				last := chain[len(chain)-1]
				left, ok := last.Left.(*plan.Logic)
				if !ok || left.Op != e.Op || !within(left.Span, last.Span) {
					break
				}
				chain = append(chain, left)
			}
			slices.Reverse(chain)
			left, right := where.sides(e.Op)
			if err = d.side(p, chain[0].Left, chain[0].Span, left, func() diag.Span { return d.name(chain[0].Span, atStart) }); err != nil {
				return nil, err
			}
			for _, link := range chain {
				if err = d.side(p, link.Right, link.Span, right, func() diag.Span { return d.name(link.Span, atEnd) }); err != nil {
					return nil, err
				}
			}
			return p, nil
		}
	}
	t := &test{index: len(d.tests), expr: e, part: p, own: own && !group, group: group}
	p.test, t.shares = t, t
	if t.eval, err = d.compile(e, where); err != nil {
		return nil, err
	}
	if t.empty, err = d.reading(e); err != nil {
		return nil, err
	}
	d.tests = append(d.tests, t)
	return p, nil
}

// side adds e to the parts of p. whole is the text that e is in, and alias finds
// the name that stands for e there.
func (d *drops) side(p *part, e plan.Expr, whole diag.Span, where spot, alias func() diag.Span) error {
	at, named := d.pos(e)
	own := !named
	if own && !within(at, whole) {
		at, own = alias(), false
	}
	side, err := d.part(e, at, own, where)
	if err != nil {
		return err
	}
	if p.kind == isNot && side.test != nil {
		side.test.not = p
	}
	p.parts = append(p.parts, side)
	return nil
}

func within(at, whole diag.Span) bool {
	return at.Length > 0 && at.Offset >= whole.Offset && at.End() <= whole.End()
}

// pos is compiler.pos: the column of a query in FROM is a column of the outer
// query here, as a place.
func (d *drops) pos(e plan.Expr) (at diag.Span, named bool) { return d.c.pos(e) }

// An alias has the span of what it stands for, in the select list. These find the
// alias itself as the first or the last name in a text.
var (
	atStart = regexp.MustCompile(`^(?:[\s(]|--[^\n]*\n|/\*(?s:.*?)\*/)*((?:(?i:alias)\s*\.\s*)?(?:"(?:[^"]|"")*"|[\pL\pN_$]+))`)
	atEnd   = regexp.MustCompile(`((?:(?i:alias)\s*\.\s*)?(?:"(?:[^"]|"")*"|[\pL\pN_$]+))(?:[\s)]|--[^\n]*\n|/\*(?:[^*]|\*+[^*/])*\*+/)*$`)
)

func (d *drops) name(in diag.Span, where *regexp.Regexp) diag.Span {
	at := where.FindStringSubmatchIndex(d.c.text(in))
	if at == nil {
		return diag.Span{}
	}
	return diag.Span{Offset: in.Offset + at[2], Length: at[3] - at[2]}
}

// rebuilt returns e with change made to each of its operands, in their order.
func rebuilt(e plan.Expr, change func(plan.Expr) plan.Expr) plan.Expr {
	switch e := e.(type) {
	case *plan.Field:
		out := *e
		out.X = change(e.X)
		return &out
	case *plan.Element:
		out := *e
		out.X, out.Index = change(e.X), change(e.Index)
		return &out
	case *plan.Cast:
		out := *e
		out.X = change(e.X)
		return &out
	case *plan.Compare:
		out := *e
		out.Left, out.Right = change(e.Left), change(e.Right)
		return &out
	case *plan.Logic:
		out := *e
		out.Left, out.Right = change(e.Left), change(e.Right)
		return &out
	case *plan.Not:
		out := *e
		out.X = change(e.X)
		return &out
	case *plan.IsNull:
		out := *e
		out.X = change(e.X)
		return &out
	case *plan.IsBool:
		out := *e
		out.X = change(e.X)
		return &out
	case *plan.In:
		out := *e
		out.X, out.List = change(e.X), make([]plan.Expr, len(e.List))
		for i, entry := range e.List {
			out.List[i] = change(entry)
		}
		return &out
	case *plan.EqualsAny:
		out := *e
		out.X, out.List = change(e.X), change(e.List)
		return &out
	case *plan.Like:
		out := *e
		out.X, out.Pattern = change(e.X), change(e.Pattern)
		if e.Escape != nil {
			out.Escape = change(e.Escape)
		}
		return &out
	case *plan.Call:
		if e.Impl.Each != nil {
			return e // computed whole, as operands says
		}
		out := *e
		out.Args = make([]plan.Expr, len(e.Args))
		for i, arg := range e.Args {
			out.Args[i] = change(arg)
		}
		return &out
	}
	return e // a column or a constant
}

// A reading computes an expression with empty values in the place of NULLs. It
// goes into the operands only of what is NULL, so a test that answers for a NULL,
// such as IS NULL or coalesce, keeps its answer. That is also why it needs no list
// of operators.
type reading struct {
	expr plan.Expr
	eval evaluator
	kids []*reading
	// again computes expr from the values of kids, which are its row vals.
	again evaluator
	vals  []value.Value
	// nothing is the empty value of the type, and unlike says that there is none.
	nothing value.Value
	unlike  bool
	// constant is a NULL that the query wrote, and no row has. place is a column of
	// the input, or a field or an element of one.
	constant, place bool
	// null says that expr is NULL in a row that a warning counts, and origin that no
	// operand of it is: the NULL begins here.
	null, origin bool
	isNull       bool // for the row at hand
}

func (d *drops) reading(e plan.Expr) (*reading, error) {
	_, named := d.pos(e)
	r := &reading{expr: e, constant: foldable(e), place: d.isPlace(e)}
	empty, ok := emptyValue(e.Type())
	r.nothing, r.unlike = empty, !ok
	var err error
	if r.eval, err = d.c.compile(e); err != nil || r.constant || named {
		return r, err // the column of a query in FROM is empty as a whole
	}
	over := rebuilt(e, func(kid plan.Expr) plan.Expr {
		var k *reading
		if err == nil {
			k, err = d.reading(kid)
		}
		r.kids = append(r.kids, k)
		return &plan.Column{Span: kid.Pos(), Index: len(r.kids) - 1, Typ: kid.Type()}
	})
	if err != nil {
		return nil, err
	}
	if r.vals = make([]value.Value, len(r.kids)); len(r.kids) > 0 {
		r.again, err = compiler{run: d.c.run, width: len(r.kids)}.compile(over)
	}
	return r, err
}

// isPlace reports whether e is a column of the input, or a field or an element
// of one. The column of a query in FROM that has a name is one too.
func (d *drops) isPlace(e plan.Expr) bool {
	for {
		if _, named := d.pos(e); named {
			return true
		}
		switch at := e.(type) {
		case *plan.Column:
			return true
		case *plan.Field:
			e = at.X
		case *plan.Element:
			e = at.X
		default:
			return false
		}
	}
}

// mark notes what is NULL in the row at hand, which a warning counts. It reports
// whether the expression is.
func (r *reading) mark() bool {
	if !r.isNull || r.constant {
		return false
	}
	r.null = true
	below := false
	if !r.place {
		for _, kid := range r.kids {
			below = kid.mark() || below
		}
	}
	r.origin = r.origin || !below
	return true
}

// each calls f for the expression and what is below it, until f returns false.
func (r *reading) each(f func(*reading) bool) {
	if !f(r) {
		return
	}
	for _, kid := range r.kids {
		kid.each(f)
	}
}

// value returns the value for a row. It is NULL in two cases: unlike is set for
// one of a type that has no empty value, and for what is computed from it. Such a
// value is equal to nothing, not even to another one. Otherwise the query wrote a
// NULL, and nothing is said about the row.
func (r *reading) value(row []value.Value) (v value.Value, unlike bool, err error) {
	v, err = r.eval(row)
	if r.isNull = err == nil && v.IsNull(); !r.isNull {
		return v, false, err
	}
	return r.filled(row)
}

// filled is value for a row in which the expression is NULL.
func (r *reading) filled(row []value.Value) (v value.Value, unlike bool, err error) {
	if r.isNull = true; r.constant {
		return value.Null, false, nil
	}
	written, derived := false, false
	for i, kid := range r.kids {
		if r.vals[i], unlike, err = kid.value(row); err != nil {
			return value.Null, false, err
		}
		written = written || r.vals[i].IsNull() && !unlike
		// A column that is NULL in every row can be of any type, and the one that it is
		// converted to says what is empty.
		derived = derived || unlike && kid.expr.Type().Kind != value.KindNull
	}
	if r.again != nil {
		if v, err = r.again(r.vals); err != nil || !v.IsNull() {
			return v, false, err
		}
		// = ANY is NULL for a NULL in the list too.
		for i, kid := range r.kids {
			r.vals[i] = filledList(r.vals[i], kid.expr.Type())
		}
		if v, err = r.again(r.vals); err != nil || !v.IsNull() {
			return v, false, err
		}
	}
	if written {
		return value.Null, false, nil
	}
	if !r.place { // a column of a query in FROM is empty as a whole, as any place
		switch e := r.expr.(type) {
		case *plan.Logic, *plan.Not:
			return value.Null, false, nil
		case *plan.Compare:
			return value.Boolean(e.Op == plan.Ne), false, nil
		case *plan.In:
			return value.Boolean(e.Negated), false, nil
		case *plan.Like:
			return value.Boolean(e.Negated), false, nil
		case *plan.EqualsAny:
			return value.Boolean(false), false, nil
		}
	}
	if derived && r.nothing.Kind() != value.KindBoolean {
		return value.Null, true, nil
	}
	return r.nothing, r.unlike, nil
}

// emptyValue returns the empty value of a type. A date, a time, a UUID, a map and
// a value of a column that mixes types have none.
func emptyValue(t value.Type) (value.Value, bool) {
	switch t.Kind {
	case value.KindBoolean:
		return value.Boolean(false), true
	case value.KindInteger, value.KindBigInt, value.KindHugeInt, value.KindUHugeInt, value.KindBigNum, value.KindDouble, value.KindDecimal:
		v, err := value.Cast(value.BigInt(0), value.BigIntType, t, nil)
		return v, err == nil
	case value.KindVarchar:
		return value.Varchar(""), true
	case value.KindList:
		return value.List(nil), true
	case value.KindStruct:
		fields := make([]value.Value, len(t.Fields))
		for i, f := range t.Fields {
			fields[i], _ = emptyValue(f.Type)
		}
		return value.Struct(fields), true
	}
	return value.Null, false
}

// filledList returns a list with empty values in the place of its NULLs, and any
// other value as it is.
func filledList(v value.Value, t value.Type) value.Value {
	if t.Kind != value.KindList || v.IsNull() || !slices.ContainsFunc(v.Elems(), value.Value.IsNull) {
		return v
	}
	elems := slices.Clone(v.Elems())
	for i, elem := range elems {
		if elem.IsNull() {
			elems[i], _ = emptyValue(*t.Elem)
		}
	}
	return value.List(elems)
}

// look computes the tests for a row, with the empty reading of the ones that are
// NULL, and then the condition.
func (d *drops) look(row []value.Value) {
	for _, t := range d.tests {
		t.look(row)
	}
	d.root.settle()
}

// settle computes a part from what its tests are, as the query does: with the
// rules of compiler.condition, and below a NOT with those of compiler.compile.
func (p *part) settle() truth {
	switch p.kind {
	case isTest:
		p.is = p.test.is
	case isNot:
		if p.is = p.parts[0].settle(); p.is == isTrue || p.is == isFalse {
			p.is = opposite(p.is)
		}
	default:
		ends := isFalse
		if p.kind == isOr {
			ends = isTrue
		}
		p.is = opposite(ends)
		for _, side := range p.parts {
			is := side.settle()
			switch {
			case p.asValue:
				if p.is != fails && (is == fails || is == ends || is == isNull && p.is != ends) {
					p.is = is
				}
			case p.kind == isOr: // the first side that is true or fails
				if p.is != isTrue && p.is != fails && is != isFalse {
					p.is = is
				}
			case is == isFalse || p.is == isFalse:
				p.is = isFalse
			case is == isNull || p.is == isNull:
				p.is = isNull
			case is == fails:
				p.is = fails
			}
		}
	}
	return p.is
}

func opposite(t truth) truth { return isTrue + isFalse - t }

func (t *test) look(row []value.Value) {
	t.is = truthOf(t.eval(row))
	if t.read = t.is; t.is == isNull {
		v, _, err := t.empty.filled(row)
		if t.read = truthOf(v, err); t.read == fails {
			t.read = isNull
		}
	}
}

// ways adds to d.found the sets of tests that each make p, which look has just
// computed, become want if they read their NULLs as empty values. It reports
// whether there is one. A part that fails can have one too: `n < 3 or x > 1` does
// not read x if n is a small number.
func (d *drops) ways(p *part, want truth) bool {
	switch {
	case p.is != isNull && (p.is != fails || p.asValue):
		return false
	case p.kind == isTest:
		if p.is != isNull || p.test.read != want {
			return false
		}
		d.found = append(d.found, p.test)
		d.ends = append(d.ends, len(d.found))
		return true
	case p.kind == isNot:
		return d.ways(p.parts[0], opposite(want))
	}
	start, tests, sides := len(d.ends), len(d.found), 0
	one := (p.kind == isOr) == (want == isTrue)
	for _, side := range p.parts {
		switch {
		case !one && side.is == want:
		case d.ways(side, want):
			sides++
		case !one:
			d.ends, d.found = d.ends[:start], d.found[:tests]
			return false
		}
		if one && side.is == fails {
			break // the query does not get past it
		}
	}
	if !one && sides > 1 {
		d.ends = append(d.ends[:start], len(d.found))
	}
	return sides > 0
}

// keepers yields the sets of tests that would each keep a row for which the
// condition is NULL.
func (d *drops) keepers(row []value.Value) iter.Seq[[]*test] {
	d.found, d.ends = d.found[:0], d.ends[:0]
	d.look(row)
	d.ways(d.root, isTrue)
	return func(yield func([]*test) bool) {
		from := 0
		for _, end := range d.ends {
			if !yield(d.found[from:end]) {
				return
			}
			from = end
		}
	}
}

// count adds a row for which the condition is NULL to the groups, if it counts.
// at is its position.
func (d *drops) count(row []value.Value, at int) {
	d.key = d.key[:0]
	ways := d.keepers(row)
	for way := range ways {
		d.key = append(strconv.AppendInt(d.key, int64(way[0].index), 10), ' ')
		for _, t := range way {
			t.counts = true
			if t.top() != way[0].top() {
				t.top().shares = way[0].top()
			}
			t.empty.mark()
		}
	}
	if len(d.key) == 0 {
		return
	}
	group := d.groups[string(d.key)]
	if group == nil {
		group = &lost{first: at}
		for way := range ways {
			group.keeps = append(group.keeps, way[0])
		}
		d.groups[string(d.key)] = group
	}
	group.rows++
}

// top is the test that stands for all that share a warning.
func (t *test) top() *test {
	for t.shares != t {
		t.shares = t.shares.shares
		t = t.shares
	}
	return t
}

// rewrite sets the fixes of a test, the best one first. They are guesses, which
// right puts to the test.
func (d *drops) rewrite(t *test) {
	at := t.part.at
	if at.Length == 0 {
		return
	}
	inside := d.writtenIn(t)
	add := func(at diag.Span, text string, as plan.Expr) {
		if text == "" || as == nil {
			return
		}
		if d.c.changesGroup(at, text, inside) {
			return
		}
		if eval, err := d.compile(as, t.part.spot); err == nil {
			t.fixes = append(t.fixes, fix{at: at, text: text, eval: eval})
		}
	}
	text := d.c.text(at)
	operand := text
	if t.own || t.group {
		operand = grouped(t.expr, text)
	}
	isBool := func(x plan.Expr, is, negated bool) plan.Expr { return &plan.IsBool{X: x, Value: is, Negated: negated} }
	if t.not != nil && t.not.at == at {
		// `x not in list`, which the binder makes NOT list_contains(list, x), and both
		// have the text of the query. Only the whole can be written again.
		if not := notIn.FindStringIndex(text); not != nil {
			add(at, "("+text[:not[0]]+text[not[0]+len("not "):]+") is not true", isBool(t.expr, true, false))
		}
		return
	}
	if t.not != nil {
		// The value of the test, which the NOT around it turns over.
		as := isBool(t.expr, true, false)
		if e, ok := t.expr.(*plan.EqualsAny); ok && t.own {
			add(t.not.at, d.listContains(t, e), as)
		}
		add(t.not.at, operand+" is not true", as)
	}
	if t.own {
		if e, ok := t.expr.(*plan.Compare); ok {
			if i, is, ok := besideBool(e); ok {
				x := t.empty.kids[i].expr
				span := d.operand(t, i)
				operand := d.c.text(span)
				if at, named := d.pos(x); span == at && !named {
					operand = grouped(x, operand)
				}
				if operand != "" {
					is = is == (e.Op == plan.Eq)
					add(at, operand+choose(is, " is true", " is not true"), isBool(x, true, !is))
				}
			}
			if e.Op == plan.Ne {
				as := *e
				as.Op = plan.Distinct
				left, right := d.c.text(diag.Span{Offset: at.Offset, Length: e.OpSpan.Offset - at.Offset}), d.c.text(diag.Span{Offset: e.OpSpan.End(), Length: at.End() - e.OpSpan.End()})
				add(at, strings.TrimRight(left, " ")+" is distinct from "+strings.TrimLeft(right, " "), &as)
			}
		}
		add(d.operands(t))
		add(d.inner(t))
		if e, ok := t.expr.(*plan.In); ok && e.Negated {
			x, rest := text, ""
			if from := d.operand(t, 0); from.Length > 0 {
				x, rest = text[:from.End()-at.Offset], text[from.End()-at.Offset:]
			}
			if not := notIn.FindStringIndex(rest); not != nil {
				add(at, "("+x+rest[:not[0]]+rest[not[0]+len("not "):]+") is not true", isBool(t.expr, false, true))
			}
		}
	}
	add(at, operand+" is true", isBool(t.expr, true, false))
	add(at, operand+" is not false", isBool(t.expr, false, true))
}

// writtenIn returns where the query writes a group again inside a test of its own
// (drops.written).
func (d *drops) writtenIn(t *test) []diag.Span {
	if !t.own {
		return nil
	}
	return d.c.groupsIn(t.expr, d.written)
}

// writtenGroups returns what the query groups by that a side of HAVING writes
// again to read it, and that a change inside would no longer let it read: `group
// by x <= 1 having x <= 1` (drops.written). They are all groups but the columns,
// and but those that read only groups: a rewrite inside such a group still reads
// groups, as `coalesce(x, 0) <= 1` in `group by x, y, x <= 1 or y > 3 having x <=
// 1 or y > 3` does.
func (c compiler) writtenGroups(groups []plan.Expr) []plan.Expr {
	var out []plan.Expr
	for _, g := range groups {
		if c.isNamed(g) || isPlaceOfInput(g) {
			continue
		}
		if kids := operands(g); len(kids) > 0 && !slices.ContainsFunc(kids, func(x plan.Expr) bool { return !c.readsGroups(x, groups) }) {
			continue
		}
		if c.text(g.Pos()) != "" {
			out = append(out, g)
		}
	}
	return out
}

// groupsIn returns where e has one of the groups of written (writtenGroups). It
// does not look inside one.
func (c compiler) groupsIn(e plan.Expr, written []plan.Expr) []diag.Span {
	if len(written) == 0 {
		return nil
	}
	var out []diag.Span
	var look func(e plan.Expr)
	look = func(e plan.Expr) {
		at, named := c.pos(e)
		switch {
		case named:
		case c.isWritten(e, written):
			out = append(out, at)
		default:
			for _, x := range operands(e) {
				look(x)
			}
		}
	}
	look(e)
	return out
}

// isWritten reports whether e is one of the groups of written (writtenGroups), as
// the binder reads it (sameGroup). A column of a query in FROM is none: the query
// writes its name, and not its expression (pos).
func (c compiler) isWritten(e plan.Expr, written []plan.Expr) bool {
	return !c.isNamed(e) && !isPlaceOfInput(e) && slices.ContainsFunc(written, func(g plan.Expr) bool { return c.sameGroup(e, g) })
}

// sameGroup reports whether x and y are written as the same expression, as the
// binder compares an expression above the groups with an entry of GROUP BY (same
// in internal/bind/group.go): the same operators and functions over the same
// columns and constants, whatever the space between them and the case of the
// names and the keywords. So `wf  =  'CI'` and `WF = 'CI'` are the group `wf =
// 'CI'`, and `wf = 'ci'` is not.
//
// It takes for the same all that the binder does, and a few more that the plan
// does not tell apart, such as `x in xs` and `list_contains(xs, x)`. A conversion
// that the query does not write is no part of either: it is not in the syntax
// tree. A name of a query in FROM is the same only as a name of the same item, as
// in readsGroups: to the binder, `s.k2 = 'B'` is no group of `group by s.k = 'B'`,
// though samePlace takes the two names for the same value.
func (c compiler) sameGroup(x, y plan.Expr) bool {
	x, y = c.unconverted(x), c.unconverted(y)
	if c.isNamed(x) || c.isNamed(y) {
		return c.isNamed(x) && c.isNamed(y) && x.Pos() == y.Pos()
	}
	if isPlaceOfInput(x) || isPlaceOfInput(y) {
		return c.samePlace(x, y)
	}
	switch x := x.(type) {
	case *plan.Const:
		y, ok := y.(*plan.Const)
		return ok && c.sameLiteral(x, y)
	case *plan.Field:
		y, ok := y.(*plan.Field)
		return ok && x.Index == y.Index && value.EqualName(x.Name, y.Name) && c.sameGroup(x.X, y.X)
	case *plan.Lambda:
		y, ok := y.(*plan.Lambda)
		return ok && c.sameGroup(x.Body, y.Body)
	case *plan.Param:
		y, ok := y.(*plan.Param)
		return ok && x.Up == y.Up && x.Place == y.Place && value.EqualName(x.Name, y.Name)
	}
	return sameNode(x, y, c.sameGroup)
}

// sameNode reports whether x and y are the same operator or function, with the
// same settings, over parts that part takes for the same: the steps that
// sameGroup and sameValue share. It leaves to them what they compare in ways of
// their own: a column, a constant, a field, a lambda and its Param. To anything
// else, as a query inside, it says no.
func sameNode(x, y plan.Expr, part func(x, y plan.Expr) bool) bool {
	// A bound that a slice leaves out and an ESCAPE that a LIKE leaves out are nil.
	same := func(x, y plan.Expr) bool { return x == nil && y == nil || x != nil && y != nil && part(x, y) }
	switch x := x.(type) {
	case *plan.Element:
		y, ok := y.(*plan.Element)
		return ok && same(x.X, y.X) && same(x.Index, y.Index)
	case *plan.Slice:
		y, ok := y.(*plan.Slice)
		return ok && same(x.X, y.X) && same(x.Begin, y.Begin) && same(x.End, y.End)
	case *plan.Cast:
		y, ok := y.(*plan.Cast)
		return ok && x.Try == y.Try && x.AsWritten == y.AsWritten && x.To.String() == y.To.String() && same(x.X, y.X)
	case *plan.Compare:
		y, ok := y.(*plan.Compare)
		return ok && x.Op == y.Op && same(x.Left, y.Left) && same(x.Right, y.Right)
	case *plan.Logic:
		// A run of ANDs or of ORs is the list of its sides, however parentheses group
		// them (sidesOf in internal/bind/group.go).
		y, ok := y.(*plan.Logic)
		return ok && x.Op == y.Op && slices.EqualFunc(chain(x, x.Op), chain(y, y.Op), same)
	case *plan.Not:
		y, ok := y.(*plan.Not)
		return ok && same(x.X, y.X)
	case *plan.IsNull:
		y, ok := y.(*plan.IsNull)
		return ok && x.Negated == y.Negated && same(x.X, y.X)
	case *plan.IsBool:
		y, ok := y.(*plan.IsBool)
		return ok && x.Negated == y.Negated && x.Value == y.Value && same(x.X, y.X)
	case *plan.In:
		y, ok := y.(*plan.In)
		return ok && x.Negated == y.Negated && same(x.X, y.X) && slices.EqualFunc(x.List, y.List, same)
	case *plan.EqualsAny:
		y, ok := y.(*plan.EqualsAny)
		return ok && same(x.X, y.X) && same(x.List, y.List)
	case *plan.Like:
		y, ok := y.(*plan.Like)
		return ok && x.Negated == y.Negated && x.IgnoreCase == y.IgnoreCase && same(x.X, y.X) && same(x.Pattern, y.Pattern) && same(x.Escape, y.Escape)
	case *plan.Call:
		// A function has one Func for each of its names (fn.Func).
		y, ok := y.(*plan.Call)
		return ok && x.Func == y.Func && slices.EqualFunc(x.Args, y.Args, same)
	}
	return false
}

// unconverted returns e without the conversions around it that the query does not
// write (plan.Cast.Implicit). One that the query has a name for is a column to it
// (pos), and stays.
func (c compiler) unconverted(e plan.Expr) plan.Expr {
	for {
		cast, ok := e.(*plan.Cast)
		if !ok || !cast.Implicit || c.isNamed(cast) {
			return e
		}
		e = cast.X
	}
}

// sameLiteral reports whether two constants are written as the same literal
// (ast.Literal): a number as the same token, with its signs, a quoted text as the
// same text, and true, false and NULL in any case. The space between a sign and
// its number, and parentheses around the number, are no part of it.
func (c compiler) sameLiteral(x, y *plan.Const) bool {
	a, b := c.text(x.Span), c.text(y.Span)
	return a != "" && b != "" && literalForm(a) == literalForm(b)
}

// literalForm is the text of a literal without what sameLiteral leaves out.
func literalForm(text string) string {
	if strings.ContainsAny(text, `'"`) {
		return text
	}
	return strings.ToLower(strings.Map(func(r rune) rune {
		if r == '(' || r == ')' || unicode.IsSpace(r) {
			return -1
		}
		return r
	}, text))
}

// changesGroup reports whether text in the place of at changes one of the groups
// at groups (groupsIn): the binder no longer reads it as the group. Text that
// keeps a whole group as it is does not change it.
func (c compiler) changesGroup(at diag.Span, text string, groups []diag.Span) bool {
	return slices.ContainsFunc(groups, func(g diag.Span) bool {
		return at.Offset < g.End() && g.Offset < at.End() && (!within(g, at) || !strings.Contains(text, c.text(g)))
	})
}

// readsGroups reports whether e reads nothing but what the query groups by: the
// columns that are groups, and the groups that are no column, which a fix keeps
// whole where they read another column (drops.written). Where operands does not
// look inside e, it says no. A name is a group only where the query groups by the
// same item of the query in FROM: to the binder, `s.k2` is no group of `group by
// s.k`, though samePlace takes it for the same value.
func (c compiler) readsGroups(e plan.Expr, groups []plan.Expr) bool {
	switch {
	case c.isNamed(e):
		return slices.ContainsFunc(groups, func(g plan.Expr) bool { return c.isNamed(g) && g.Pos() == e.Pos() })
	case isPlaceOfInput(e):
		// A field of a group is one too, as to the binder: `a.b` of `group by a`.
		f, ok := e.(*plan.Field)
		return slices.ContainsFunc(groups, func(g plan.Expr) bool { return c.samePlace(e, g) }) || ok && c.readsGroups(f.X, groups)
	}
	if _, ok := e.(*plan.Const); ok {
		return true
	}
	if slices.ContainsFunc(groups, func(g plan.Expr) bool { return !c.isNamed(g) && !isPlaceOfInput(g) && c.sameGroup(e, g) }) {
		return true
	}
	kids := operands(e)
	return len(kids) > 0 && !slices.ContainsFunc(kids, func(x plan.Expr) bool { return !c.readsGroups(x, groups) })
}

// isPlaceOfInput reports whether e is a column of the input, or a field in one,
// which the binder reads as a group wherever the query names it.
func isPlaceOfInput(e plan.Expr) bool {
	for {
		switch x := e.(type) {
		case *plan.Column:
			return true
		case *plan.Field:
			e = x.X
		default:
			return false
		}
	}
}

// notIn finds NOT IN in the text after its first operand.
var notIn = regexp.MustCompile(`(?i)\bnot\s+in\b`)

func choose(yes bool, a, b string) string {
	if yes {
		return a
	}
	return b
}

// grouped returns text, which is e in the query, with parentheses around it if IS
// after it would be hard to read without.
func grouped(e plan.Expr, text string) string {
	for {
		c, ok := e.(*plan.Cast)
		if !ok || !c.Implicit {
			break
		}
		e = c.X
	}
	switch e.(type) {
	case *plan.Column, *plan.Field, *plan.Element, *plan.Cast, *plan.Call:
		return text
	}
	return "(" + text + ")"
}

// besideBool finds a comparison with true or false. It returns the position of the
// other side, and the value that is written.
func besideBool(e *plan.Compare) (other int, is, ok bool) {
	if e.Mixed || e.Op != plan.Eq && e.Op != plan.Ne || e.Left.Type().Kind != value.KindBoolean {
		return 0, false, false
	}
	sides := [...]plan.Expr{e.Left, e.Right}
	for i, side := range sides {
		_, converted := sides[1-i].(*plan.Cast)
		if c, constant := side.(*plan.Const); constant && !converted && !c.Value.IsNull() {
			return 1 - i, c.Value.Bool(), true
		}
	}
	return 0, false, false
}

// operand returns where the query has operand i of a test. It is the empty span if
// that is an alias at a place where this cannot find it.
func (d *drops) operand(t *test, i int) diag.Span {
	at := t.part.at
	if span, _ := d.pos(t.empty.kids[i].expr); within(span, at) {
		return span
	}
	if e, ok := t.expr.(*plan.Compare); ok && i == 1 {
		return d.name(diag.Span{Offset: e.OpSpan.End(), Length: at.End() - e.OpSpan.End()}, atStart)
	}
	if _, call := t.expr.(*plan.Call); call || i > 0 {
		return diag.Span{}
	}
	return d.name(at, atStart)
}

// listContains returns "list_contains(list, x) is not true" for `not (x =
// any(list))`, or "" if the function could compare other values than = ANY does.
func (d *drops) listContains(t *test, e *plan.EqualsAny) string {
	for _, x := range [...]plan.Expr{e.X, e.List} {
		if c, converted := x.(*plan.Cast); converted && c.Implicit {
			return ""
		}
	}
	x, list := d.c.text(d.operand(t, 0)), d.c.text(d.operand(t, 1))
	if x == "" || list == "" || e.Mixed || e.List.Type().Kind != value.KindList || !e.List.Type().Elem.Equal(e.X.Type()) {
		return ""
	}
	return "list_contains(" + list + ", " + x + ") is not true"
}

// operands is the test with coalesce around each operand that is NULL in a row
// that counts.
func (d *drops) operands(t *test) (diag.Span, string, plan.Expr) {
	at := t.part.at
	switch t.expr.(type) {
	case *plan.Compare, *plan.In, *plan.Like, *plan.EqualsAny:
	default:
		return at, "", nil // a call can have another answer for coalesce than for NULL
	}
	var edits []edit
	i, ok := -1, true
	as := rebuilt(t.expr, func(kid plan.Expr) plan.Expr {
		if i++; !t.empty.kids[i].null {
			return kid
		}
		span := d.operand(t, i)
		filled, literal := coalesced(kid)
		if filled == nil || span.Length == 0 {
			ok = false
			return kid
		}
		edits = append(edits, edit{span, "coalesce(" + d.c.text(span) + ", " + literal + ")"})
		return filled
	})
	if !ok || len(edits) == 0 {
		return at, "", nil
	}
	return at, d.c.spliced(at, edits), as
}

// inner is the test with coalesce around each column, field or element that is
// NULL in a row that counts.
func (d *drops) inner(t *test) (diag.Span, string, plan.Expr) {
	at := t.part.at
	var edits []edit
	filled := map[plan.Expr]plan.Expr{}
	ok := true
	t.empty.each(func(r *reading) bool {
		if !r.place || !r.null {
			return !r.place
		}
		span, _ := d.pos(r.expr)
		as, literal := coalesced(r.expr)
		if as == nil || !within(span, at) {
			ok = false
			return false
		}
		filled[r.expr] = as
		edits = append(edits, edit{span, "coalesce(" + d.c.text(span) + ", " + literal + ")"})
		return false
	})
	if !ok || len(edits) == 0 {
		return at, "", nil
	}
	var fill func(e plan.Expr) plan.Expr
	fill = func(e plan.Expr) plan.Expr {
		if as := filled[e]; as != nil {
			return as
		}
		return rebuilt(e, fill)
	}
	return at, d.c.spliced(at, edits), fill(t.expr)
}

// coalesced returns `coalesce(x, literal)` as the binder makes it, for the x that
// the query wrote inside e, and the literal of the empty value. It is nil if the
// type of e has no such literal in the SQL that quern reads.
func coalesced(e plan.Expr) (plan.Expr, string) {
	var literal string
	empty := &plan.Const{}
	operand := fn.Operand{Const: &empty.Value}
	switch v, ok := emptyValue(e.Type()); {
	case !ok, e.Type().Kind == value.KindList, e.Type().Kind == value.KindStruct:
		return nil, ""
	case v.Kind() == value.KindBoolean:
		literal, empty.Value, empty.Typ = "false", v, value.BooleanType
	case v.Kind() == value.KindVarchar:
		literal, empty.Value, empty.Typ = "''", v, value.VarcharType
	default:
		literal = "0"
		empty.Value, empty.Typ, _ = value.NumberLiteral(literal)
	}
	if operand.Type = empty.Typ; literal == "''" {
		operand.Type = value.StringLiteralType
	}
	x := e
	for {
		c, ok := x.(*plan.Cast)
		if !ok || !c.Implicit {
			break
		}
		x = c.X
	}
	f, ok := fn.Builtins().Lookup("coalesce")
	if !ok {
		return nil, ""
	}
	impl, err := f.Bind([]fn.Operand{{Type: x.Type()}, operand})
	if err != nil {
		return nil, ""
	}
	convert := func(x plan.Expr, to value.Type) plan.Expr {
		if x.Type().Equal(to) {
			return x
		}
		if value.CheckCast(x.Type(), to) != nil {
			ok = false
		}
		return &plan.Cast{Span: x.Pos(), X: x, To: to, Implicit: true, AsWritten: impl.AsWritten}
	}
	call := &plan.Call{Span: e.Pos(), Func: f, Impl: impl, Args: []plan.Expr{convert(x, impl.Params[0]), convert(empty, impl.Params[1])}}
	out := convert(call, e.Type())
	if !ok {
		return nil, ""
	}
	return out, literal
}

// right reports whether the first fix of a test keeps the promises of
// droppedByNull. The test then has to give what the empty reading gives for each
// row in which it was NULL, and else what it gave before. It may stay NULL in a row
// that does not count because of the test. In a row that the condition decided
// although the test was NULL, it only must not fail.
func (d *drops) right(t *test, rows [][]value.Value, null []int) bool {
	for i, row := range rows {
		dropped := len(null) > 0 && null[0] == i
		if dropped {
			null = null[1:]
		}
		if _, gone := slices.BinarySearch(d.left, i); gone {
			continue
		}
		is, got := truthOf(t.eval(row)), truthOf(t.fixes[0].eval(row))
		if is == isNull && !dropped {
			if got == fails {
				return false
			}
			continue
		}
		want := is
		if is == isNull {
			t.look(row)
			want = t.read
		}
		if got == want {
			continue
		}
		if got != isNull || is != isNull {
			return false
		}
		for way := range d.keepers(row) {
			if slices.Contains(way, t) {
				return false
			}
		}
	}
	return true
}

// exact reports whether the first fixes of tests, which share a warning, keep its
// promises in the rows where a test fails too. A fix can bring that error out, and
// also hide it: `n < 3 or x > 1` stops at a side that is true. right looks at one
// test at a time, which is enough for all other rows.
func (d *drops) exact(tests []*test, rows [][]value.Value) bool {
	return !slices.ContainsFunc(d.failed, func(at int) bool {
		ways := d.keepers(rows[at])
		stays := d.root.is == isTrue
		for way := range ways {
			stays = stays || way[0].top() == tests[0].top()
		}
		for _, t := range tests {
			t.is = truthOf(t.fixes[0].eval(rows[at]))
		}
		is := d.root.settle()
		return is == fails || (is == isTrue) != stays
	})
}

// warnings makes a warning for each test that has its own, and for the ones that
// share one.
func (d *drops) warnings(clause string, of among, rows [][]value.Value) []diag.Warning {
	shared := map[*test][]*test{}
	for _, t := range d.tests {
		if t.counts {
			shared[t.top()] = append(shared[t.top()], t)
		}
	}
	var out []diag.Warning
	for _, top := range d.tests {
		tests := shared[top]
		if len(tests) == 0 || slices.ContainsFunc(tests, func(t *test) bool { return len(t.fixes) == 0 }) || !d.exact(tests, rows) {
			continue
		}
		var edits []edit
		var origins, columns []string
		for _, t := range tests {
			edits = append(edits, edit{t.fixes[0].at, t.fixes[0].text})
			t.empty.each(func(r *reading) bool {
				if r.origin {
					origins = append(origins, d.origin(r))
					r.each(func(r *reading) bool {
						if r.place {
							at, _ := d.pos(r.expr)
							columns = append(columns, d.c.text(at))
						}
						return !r.place
					})
				}
				return !r.place
			})
		}
		count, first := 0, -1
		for _, group := range d.groups {
			if slices.ContainsFunc(group.keeps, func(t *test) bool { return t.top() == top }) {
				count += group.rows
				if first < 0 || group.first < first {
					first = group.first
				}
			}
		}
		at := d.root.around(edits)
		out = append(out, diag.Warning{
			Kind:    diag.RowsDroppedByNull,
			Message: message(clause, of, count, first, unique(origins)),
			Span:    &at,
			Rows:    count,
			Columns: unique(columns),
			Hint:    d.c.spliced(at, edits),
		})
	}
	slices.SortStableFunc(out, func(a, b diag.Warning) int {
		if a.Span.Offset != b.Span.Offset {
			return a.Span.Offset - b.Span.Offset
		}
		return a.Span.Length - b.Span.Length
	})
	return out
}

// origin is what the message says has the NULL.
func (d *drops) origin(r *reading) string {
	e := r.expr
	if x, ok := e.(*plan.EqualsAny); ok && !r.place {
		e = x.List // an element of it is NULL
	}
	at, _ := d.pos(e)
	return d.c.text(at)
}

// unique returns names without the ones that are there twice, in the same order.
func unique(names []string) []string {
	var out []string
	for _, name := range names {
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// around returns the text of the smallest part that has all of the edits. If they
// are in no part together, because an alias is one of them, it is the text from
// the first to the last.
func (p *part) around(edits []edit) diag.Span {
	has := func(p *part) bool {
		return !slices.ContainsFunc(edits, func(e edit) bool { return !within(e.at, p.at) })
	}
	if !has(p) {
		at := edits[0].at
		for _, e := range edits {
			at = at.Cover(e.at)
		}
		return at
	}
	for {
		i := slices.IndexFunc(p.parts, has)
		if i < 0 {
			return p.at
		}
		p = p.parts[i]
	}
}

// message says what happened. first is the position of a row, from 0.
func message(clause string, of among, rows, first int, origins []string) string {
	const most = 3
	names := origins
	if len(names) > most {
		names = append(names[:most:most], fmt.Sprintf("%d more", len(origins)-most))
	}
	what := strings.Join(names, ", ")
	if n := len(names); n > 1 {
		what = strings.Join(names[:n-1], ", ") + " or " + names[n-1]
	}
	if rows == 1 {
		return fmt.Sprintf("%s dropped 1 %s because of a NULL in %s, which makes the condition NULL and not true. It is %s.", clause, of.unit, what, of.name(first))
	}
	return fmt.Sprintf("%s dropped %d %ss because of a NULL in %s, which makes the condition NULL and not true. The first is %s.", clause, rows, of.unit, what, of.name(first))
}
