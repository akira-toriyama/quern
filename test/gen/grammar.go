package gen

import (
	"math"
	"math/rand/v2"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// rule is one way to make a T. A stage of docs/design.md adds its syntax as rules
// of its own; nothing else has to change.
type rule[T any] struct {
	stage  int
	weight int
	name   string
	// make returns false if nothing in scope fits.
	make func(g *maker) (T, bool)
}

// choose tries the rules of the stage, by weight, until one fits.
func choose[T any](g *maker, rules []rule[T]) (T, bool) {
	rest := slices.DeleteFunc(slices.Clone(rules), func(r rule[T]) bool { return r.stage > g.stage })
	for len(rest) > 0 {
		total := 0
		for _, r := range rest {
			total += r.weight
		}
		n, at := g.r.IntN(total), 0
		for n >= rest[at].weight {
			n -= rest[at].weight
			at++
		}
		if made, ok := rest[at].make(g); ok {
			return made, true
		}
		rest = slices.Delete(rest, at, at+1)
	}
	var none T
	return none, false
}

// operand is a value that a condition can test, with values that it may have.
type operand struct {
	node   *node
	values []value
	// column is the key that it reads, or the alias, or "" for a calculated value.
	column string
	// of returns the values of a place for the rows of an input, which Shrink
	// changes. It is nil for anything but a place of the input of the case.
	of func(rows []value) []value
}

func (o operand) kind() kind { return o.node.typ.kind }

// maker makes the SQL of one case.
type maker struct {
	r     *rand.Rand
	in    *input
	cols  []column
	stage int
	depth int
	// table is the name in front of a qualified column.
	table string
	// scope is every place in a row that an expression can read, and the aliases.
	// In a query with groups, it is what the select list can read after GROUP BY:
	// the keys, some aggregates and the aliases.
	scope []operand
	// rows are the places in a row, which an aggregate and WHERE read.
	rows []operand
	// keys are those of GROUP BY, and grouping says that there are some.
	// constantKeys says that every key is a constant in the form for DuckDB
	// (fixed), and that no unnest of the select list is one (adds).
	keys         []operand
	grouping     bool
	constantKeys bool
	// folding says that what is made is a key of GROUP BY or in an aggregate.
	folding bool
	// hidden are the columns whose names ORDER BY reads as an alias.
	hidden []string
	// inTime says that a function of a time is being made, whose time is not
	// another such function then.
	inTime bool
	// from are the tables of unnest in FROM.
	from []*opened
	// key is the column with another value in each row: uniqueKey, or the name
	// that a query in FROM gives it.
	key string
	// beyond says that the input of the case holds a whole number of more than
	// 53 bits (beyondDouble).
	beyond bool
	// queries says that a query inside an expression may be made here. opened
	// says that the select list opens a list, and asked that such a query was
	// made: quern runs none beside an unnest of the select list. nest is how many
	// such queries are around what is made.
	queries, opened, asked bool
	nest                   int
	// unnested is the list whose unnest in the select list GROUP BY names
	// (asksTheUnnested), or nil.
	unnested *node
	// levels is how many queries are around the one that is made: 1 for a query
	// in FROM or of WITH.
	levels int
	// guard is a condition on the key that the WHERE of the query has to hold, or
	// nil, and watch is the column that it guards.
	guard *node
	watch string
	// lambdas is how many lambdas and list comprehensions are around what is
	// made, chain says that a list for one is being made, and having that HAVING
	// is.
	lambdas       int
	chain, having bool
}

// places returns the columns and everything inside them.
func (g *maker) places() []operand {
	var out []operand
	both := twins(g.cols)
	for _, c := range g.cols {
		values := make([]value, 0, len(g.in.rows))
		for _, row := range g.in.rows {
			values = append(values, row.get(c.name))
		}
		if c.unknown {
			values = nil
		}
		form := name(c.name)
		switch {
		case both:
			// DuckDB takes the first of two such keys for both spellings.
		case word.MatchString(c.name) && chance(g.r, 0.05) && form == c.name:
			form = strings.ToUpper(form)
		case chance(g.r, 0.08):
			form = g.table + "." + form
		}
		n := leaf(c.typ, form)
		n.reads, n.place, n.old = c.name, !c.made, c.old
		if both {
			n.inDuckDB("D-015", g.table+"."+quoted(c.duck))
		}
		var of func([]value) []value
		if !g.in.derived && !c.made && !c.unknown {
			of = func(rows []value) []value {
				return mapRows(rows, func(row value) value { return row.get(c.name) })
			}
		}
		g.expand(operand{node: n, values: values, column: c.name, of: of}, 2, &out)
	}
	return out
}

func nothing(value) value { return null }

// tableColumn reports that quern reads the field of column n as a column of the
// table: the rows are at a place of the input with the name of n, and have a
// column of the name of the field (D-023). The form for DuckDB names the table
// stdin, so DuckDB reads the field.
func (g *maker) tableColumn(n *node, field string) bool {
	return len(n.kids) == 0 && n.reads != "" && len(g.in.place) > 0 && strings.EqualFold(n.reads, g.in.place[len(g.in.place)-1]) &&
		slices.ContainsFunc(g.cols, func(c column) bool { return strings.EqualFold(c.name, field) })
}

// noNull is the form for a value inside a JSON. There DuckDB keeps the null of
// JSON apart from NULL.
func noNull(form string) string { return "nullif({0}" + form + ", 'null'::json)" }

// expand adds o and the places inside it.
func (g *maker) expand(o operand, depth int, out *[]operand) {
	*out = append(*out, o)
	if depth == 0 {
		return
	}
	inside := func(form, duck, diff string, t *typ, get func(value) value) {
		n := op(primaryLevel, t, "{0}"+form, []int{primaryLevel}, o.node)
		n.place = true
		if diff != "" {
			n.inDuckDB(diff, duck)
		}
		var values []value
		for _, v := range o.values {
			values = append(values, get(v))
		}
		var of func([]value) []value
		if o.of != nil {
			of = func(rows []value) []value { return mapRows(o.of(rows), get) }
		}
		g.expand(operand{node: n, values: values, column: o.column, of: of}, depth-1, out)
	}
	index := func(n int) func(value) value { return func(v value) value { return v.at(n) } }
	t := o.node.typ
	switch t.kind {
	case kNull:
		if o.node.duck == "null" {
			return
		}
		inside(".owner", "", "", t, nothing)
		// An element of a NULL is a NULL::VARCHAR.
		inside("[1]", "", "", scalar(kText), nothing)
	case kList:
		for _, n := range []int{1, 2, -1, 9} {
			if t.elem.kind == kNull {
				inside("["+itoa(n)+"]", "null", "D-009", t.elem, index(n))
				return
			}
			inside("["+itoa(n)+"]", "", "", t.elem, index(n))
		}
	case kStruct:
		if len(t.fields) == 0 {
			inside(".owner", "null", "D-009", scalar(kNull), nothing)
		}
		for _, f := range t.fields {
			if !g.tableColumn(o.node, f.name) {
				inside("."+name(f.name), "", "", f.typ, func(v value) value { return v.get(f.name) })
			}
		}
	case kMixed:
		for _, f := range t.fields {
			if g.tableColumn(o.node, f.name) {
				continue
			}
			form := "." + name(f.name)
			inside(form, noNull(form), "D-013", f.typ, func(v value) value { return v.get(f.name) })
		}
		if t.deep && len(t.fields) == 0 {
			// A place of the lists can hold any JSON: a list, an object, or a text
			// that is no number. The values of [1] tell more, if the operand holds
			// values. An alias holds none, and no values would make [1] a mix of
			// numbers alone, as which asNumber converts a text that is no number,
			// and DuckDB refuses the query.
			first := &typ{kind: kMixed, deep: true}
			if len(o.values) > 0 {
				var firsts []value
				for _, v := range o.values {
					firsts = append(firsts, v.at(1))
				}
				first = inferMixed(slices.DeleteFunc(firsts, value.isNull))
			}
			inside("[1]", noNull("[0]"), "D-013", first, index(1))
			inside("[-1]", noNull("[-1]"), "D-013", &typ{kind: kMixed, deep: true}, index(-1))
		}
	}
}

// find picks a place that fits: a column first, so that one with many places
// inside is not picked more often than another.
func (g *maker) find(fits func(operand) bool) (operand, bool) {
	var columns []string
	found := map[string][]operand{}
	for _, o := range g.scope {
		if !fits(o) {
			continue
		}
		if found[o.column] == nil {
			columns = append(columns, o.column)
		}
		found[o.column] = append(found[o.column], o)
	}
	if len(columns) == 0 {
		return operand{}, false
	}
	o := oneOf(g.r, found[oneOf(g.r, columns)])
	if o.kind() == kNull && chance(g.r, 0.7) {
		// A condition on it keeps no row, so another column is worth more.
		o = oneOf(g.r, found[oneOf(g.r, columns)])
	}
	return o, true
}

func (g *maker) ofKind(kinds ...kind) (operand, bool) {
	return g.find(func(o operand) bool { return slices.Contains(kinds, o.kind()) })
}

func isWhole(k kind) bool { return k == kInt || k == kHuge }

func isScalar(k kind) bool { return k != kList && k != kStruct && k != kMixed }

// alike are the kinds whose values DuckDB compares without a cast in the query.
var alike = [][]kind{{kInt, kHuge, kDouble, kDecimal}, {kDate, kStamp, kStampTZ}, {kBool}, {kText}, {kTime}, {kUUID}}

func sameFamily(a, b kind) bool {
	return slices.ContainsFunc(alike, func(f []kind) bool { return slices.Contains(f, a) && slices.Contains(f, b) })
}

// asText is a value of a column that mixes types beside a text.
func asText(n *node) *node {
	return op(n.level, scalar(kText), "{0}", nil, n).inDuckDB("D-013", "({0}->>'$')")
}

// asNumber is one beside a number. Every string in the column is a number.
func asNumber(n *node) *node {
	return op(n.level, scalar(kDouble), "{0}", nil, n).inDuckDB("D-013",
		"(case when json_type({0}) = 'BOOLEAN' then ({0}->>'$')::boolean::integer::double else ({0}->>'$')::double end)")
}

// exact reports that a DOUBLE tells each of the numbers from every other whole
// number. DuckDB gets a DOUBLE for a value of a column that mixes types, and quern
// does not round it.
func exact(values []value) bool {
	return !slices.ContainsFunc(values, func(v value) bool {
		n, err := strconv.ParseFloat(v.text, 64)
		return err == nil && math.Abs(n) >= 1<<53
	})
}

// contents are the texts inside the values of a column that mixes types.
func contents(values []value) []value {
	var out []value
	for _, v := range values {
		switch {
		case v.isNull():
		case v.kind == stringValue:
			out = append(out, v)
		default:
			out = append(out, text(v.json()))
		}
	}
	return out
}

// The literals that a value of each kind is compared with, besides the values of
// the input.
var near = map[kind][]string{
	kBool:    {"true", "false", "'true'"},
	kInt:     {"0", "1", "3", "10", "41", "-1", "2.5", "1e1", "'10'", "'2.5'", "9007199254740992"},
	kDouble:  {"0", "1", "1.5", "-2.5", "0.3", "1000", "1e3", "'2.5'"},
	kDecimal: {"0", "1", "2.5", "-1.5", "0.25", "10", "'2.5'", "'10'"},
	kText:    {"'done'", "'m'", "''", "'Z'", "'2026-12-15'", "'é'"},
	kDate:    {"'2026-12-15'", "'2026-12-16'", "'2026-12-16 00:00:00'", "'2026-12-16 10:00:00'", "'2026-12-16T10:00:00Z'"},
	kTime:    {"'12:00'", "'17:10:00'", "'08:59:59.5'"},
	kStamp:   {"'2026-12-16'", "'2026-12-16 17:10'", "'2026-12-16T17:10:00'", "'2026-12-16T00:00:00Z'"},
	kStampTZ: {"'2026-12-14'", "'2026-12-16'", "'2026-12-16 17:10:00'", "'2026-12-16T00:00:00Z'", "'2026-12-13T15:00:00+00:00'"},
	kUUID:    {"'550e8400-e29b-41d4-a716-446655440001'"},
}

// literal is a literal to compare a value of kind k with.
func (g *maker) literal(k kind, values []value) *node {
	if k == kHuge {
		k = kInt
	}
	values = slices.DeleteFunc(slices.Clone(values), func(v value) bool { return v.isNull() || v.nested() })
	if len(values) > 0 && chance(g.r, 0.85) {
		v := oneOf(g.r, values)
		if v.kind == stringValue {
			return leaf(scalar(k), literalText(v.text))
		}
		return leaf(scalar(k), v.text)
	}
	return leaf(scalar(k), oneOf(g.r, near[k]))
}

// compared is a literal that a value of kind k is compared with by an operator.
// quern stops at one in quotes that the type of the value changes (D-020).
func (g *maker) compared(k kind, values []value) *node {
	n := g.literal(k, values)
	switch {
	case isWhole(k) && fraction.MatchString(n.form):
		return leaf(n.typ, "10")
	case k == kDate && partOfDay.MatchString(n.form):
		return leaf(n.typ, "'2026-12-16'")
	case k == kStamp && offset.MatchString(n.form):
		return leaf(n.typ, "'2026-12-16 17:10'")
	}
	return n
}

var (
	fraction  = regexp.MustCompile(`^'.*\.\d*[1-9]`)
	partOfDay = regexp.MustCompile(`^'[^ T]+[ T].*[1-9Z+-]`)
	offset    = regexp.MustCompile(`^'[^ T]+[ T].*[Z+-]`)
)

func (g *maker) nullLiteral() *node { return leaf(scalar(kNull), "null") }

// writtenNull reports whether n is the word NULL of nullLiteral.
func (n *node) writtenNull() bool { return n.form == "null" && len(n.kids) == 0 }

// sides makes the two sides of a comparison, and more for the right side if n is
// above 1. ordering is for < and the like, which DuckDB allows for fewer types.
// null says that the right side can be the word NULL, at which quern stops beside
// some operators (D-044).
func (g *maker) sides(ordering, null bool, n int) (*node, []*node, bool) {
	o, ok := choose(g, operands)
	if !ok {
		return nil, nil, false
	}
	left, k, values := o.node, o.kind(), o.values
	if k == kNull {
		// All the literals have one type.
		k = oneOf(g.r, []kind{kInt, kDouble, kText, kBool, kDate})
	}
	switch {
	case k == kMixed && o.node.typ.numeric && !o.node.typ.deep && exact(o.values) && chance(g.r, 0.5):
		left, k = asNumber(left), kDouble
		// Without a value in quotes: a text compares as a text.
		values = slices.DeleteFunc(slices.Clone(values), func(v value) bool { return v.kind != numberValue })
	case k == kMixed:
		left, k, values = asText(left), kText, contents(values)
	case k == kList || k == kStruct:
		if !o.node.typ.plain() {
			return nil, nil, false
		}
		other, _ := g.find(func(p operand) bool { return p.node.typ.equal(o.node.typ) })
		if other.node == nil || n > 1 || null && chance(g.r, 0.2) {
			return left, []*node{g.nullLiteral()}, null
		}
		return left, []*node{other.node}, true
	case k == kText && o.node.typ.numeric && !ordering && chance(g.r, 0.3):
		// DuckDB converts the column to the type of the number.
		var right []*node
		for range n {
			right = append(right, leaf(scalar(kInt), oneOf(g.r, []string{"10", "9", "7", "2", "0"})))
		}
		return left, right, true
	}
	var right []*node
	for range n {
		other, found := g.find(func(p operand) bool { return p.column != o.column && sameFamily(k, p.kind()) })
		switch {
		case null && chance(g.r, 0.05):
			right = append(right, g.nullLiteral())
		case found && chance(g.r, 0.15):
			right = append(right, other.node)
		case k == kDouble && o.kind() == kMixed:
			right = append(right, g.unquoted(values))
		case k == kBool && n == 1 && chance(g.r, 0.1):
			right = append(right, leaf(scalar(kInt), oneOf(g.r, []string{"0", "1"})))
		default:
			right = append(right, g.compared(k, values))
		}
	}
	if o.kind() == kNull {
		right = unquotedBeside(right)
	}
	return left, right, true
}

// unquotedBeside writes the numbers in quotes of a list after IN without them, if
// the list has a number without quotes. It is the list of a value that is null in
// every row: a column of nulls, or the word null in the form for DuckDB, as of
// `date_trunc('year', z.owner)` (D-009, D-010). DuckDB gives such a list the type
// of its numbers, which a text has to fit: of `null in ('10', 2.5)`,
// DECIMAL(2,1), which '10' does not fit. It stops there in a key of GROUP BY and
// in a side of an OR (measured with DuckDB 2.0.1, beside the word null and beside
// a column of nulls), and not where the text fits, as of ('2.5', 10) or
// ('10', 1e1).
func unquotedBeside(list []*node) []*node {
	number := func(n *node) bool { return len(n.kids) == 0 && numeral.MatchString(n.form) }
	if !slices.ContainsFunc(list, number) {
		return list
	}
	out := slices.Clone(list)
	for i, n := range out {
		if text := strings.Trim(n.form, "'"); len(n.kids) == 0 && text != n.form && numeral.MatchString(text) {
			out[i] = leaf(n.typ, text)
		}
	}
	return out
}

var numeral = regexp.MustCompile(`^-?\d+(\.\d+)?(e\d+)?$`)

// unquoted is a number that is not in quotes.
func (g *maker) unquoted(values []value) *node {
	n := g.literal(kDouble, values)
	if strings.HasPrefix(n.form, "'") {
		return leaf(n.typ, "10")
	}
	return n
}

// operands are the values that a condition tests, an ORDER BY sorts by and a
// select list prints.
var operands = []rule[operand]{
	{1, 70, "place", func(g *maker) (operand, bool) {
		return g.find(func(operand) bool { return true })
	}},
	{1, 5, "len", func(g *maker) (operand, bool) {
		o, ok := g.ofKind(kList, kText, kNull)
		return operand{node: call(scalar(kInt), "len({0})", o.node), values: []value{number("0"), number("1"), number("2"), number("4")}}, ok
	}},
	// A minus in front of a column is a calculation, which stage 4 has.
	{4, 3, "sign", func(g *maker) (operand, bool) {
		o, ok := g.ofKind(kInt, kHuge, kDouble, kDecimal)
		if !ok {
			return o, false
		}
		// The sign can change whether the numbers are a BIGINT.
		return operand{node: op(signLevel, o.node.typ, "-{0}", []int{primaryLevel}, o.node), values: o.values}, true
	}},
	{1, 14, "coalesce", (*maker).coalesce},
	{1, 5, "cast to varchar", func(g *maker) (operand, bool) {
		// Not a list or an object: no stage has the text that DuckDB makes of one.
		o, ok := g.find(func(o operand) bool { return isScalar(o.kind()) })
		return g.cast(o, kText, "varchar", "text", "string"), ok
	}},
	{1, 8, "cast to a time", func(g *maker) (operand, bool) {
		o, ok := g.ofKind(kDate, kStamp, kStampTZ, kNull)
		switch g.r.IntN(3) {
		case 0:
			return g.cast(o, kDate, "date"), ok
		case 1:
			return g.cast(o, kStamp, "timestamp"), ok
		}
		return g.cast(o, kStampTZ, "timestamptz", "timestamp with time zone"), ok
	}},
	{1, 6, "try_cast to a time", func(g *maker) (operand, bool) {
		o, ok := g.ofKind(kText, kMixed)
		if !ok {
			return o, false
		}
		return tryCast(o, oneOf(g.r, timeTypes)), true
	}},
	{1, 14, "cast to a number", func(g *maker) (operand, bool) {
		to := oneOf(g.r, numberTypes)
		o, ok := g.ofKind(kText, kMixed, kText, kMixed, kBool, kInt, kHuge, kDouble, kDecimal, kNull)
		switch {
		case !ok:
			return o, false
		case o.kind() == kNull || fits(o, to):
			return g.cast(o, to.kind, to.name), true
		}
		return tryCast(o, to), true
	}},
	{1, 2, "cast to a time of day", func(g *maker) (operand, bool) {
		o, ok := g.ofKind(kTime, kStamp, kNull)
		return g.cast(o, kTime, "time", "time without time zone"), ok
	}},
	{1, 1, "cast to a uuid", func(g *maker) (operand, bool) {
		o, ok := g.ofKind(kUUID, kNull)
		return g.cast(o, kUUID, "uuid", "guid"), ok
	}},
	{1, 2, "literal cast", func(g *maker) (operand, bool) {
		l := oneOf(g.r, []struct{ to, text string }{
			{"date", "2026-12-16"}, {"date", "2026-12-16 17:10:00"}, {"timestamp", "2026-12-16 17:10"}, {"time", "17:10"},
			{"bigint", "2.5"}, {"double", "1e1"}, {"decimal(5, 2)", "9.995"}, {"bool", "t"},
		})
		k := map[string]kind{"date": kDate, "timestamp": kStamp, "time": kTime, "bigint": kInt, "double": kDouble, "bool": kBool}[l.to]
		if k == kNull {
			k = kDecimal
		}
		if slices.Contains([]kind{kDate, kStamp, kTime}, k) && chance(g.r, 0.5) {
			return operand{node: leaf(scalar(k), l.to+" "+literalText(l.text))}, true
		}
		return g.cast(operand{node: leaf(scalar(kText), literalText(l.text))}, k, l.to), true
	}},
	{1, 4, "strptime", func(g *maker) (operand, bool) {
		o, ok := g.find(func(o operand) bool { return o.kind() == kText && !o.node.typ.numeric })
		if !ok {
			return o, false
		}
		format := oneOf(g.r, []string{"'%d/%m/%Y'", "'%Y-%m-%d'", "'%Y-%m-%d %H:%M:%S'"})
		f := "try_strptime"
		if texts := contents(o.values); len(texts) > 0 && !slices.ContainsFunc(texts, func(v value) bool { return !dayFirst(v.text) }) {
			f, format = "strptime", "'%d/%m/%Y'"
		}
		return operand{node: call(scalar(kStamp), f+"({0}, "+format+")", o.node)}, true
	}},
	{1, 22, "a function of a time", (*maker).timeFunction},
	{3, 4, "slice", func(g *maker) (operand, bool) {
		o, ok := g.find(sliceable)
		if !ok {
			return o, false
		}
		return g.slice(o), true
	}},
	{3, 4, "a query over a list", (*maker).valueQuery},
	{3, 6, "a text that ->> reads", (*maker).arrowText},
	{3, 3, "the text of a JSON", (*maker).jsonText},
}

func dayFirst(s string) bool {
	_, err := time.Parse("02/01/2006", s)
	return err == nil
}

// castType is a type that a cast names. Every number below limit, and above
// -limit, fits in it.
type castType struct {
	kind  kind
	name  string
	limit float64
}

var numberTypes = []castType{
	{kDouble, "double", math.Inf(1)}, {kDouble, "float8", math.Inf(1)}, {kDouble, "double precision", math.Inf(1)},
	{kInt, "bigint", 1 << 63}, {kInt, "int8", 1 << 63}, {kInt, "integer", 1<<31 - 1}, {kInt, "int", 1<<31 - 1},
	{kHuge, "hugeint", 1 << 126},
	{kBool, "boolean", math.Inf(1)}, {kBool, "bool", math.Inf(1)},
	{kDecimal, "decimal(5, 2)", 999}, {kDecimal, "decimal(9)", 1e8}, {kDecimal, "numeric", 1e14}, {kDecimal, "decimal(38, 10)", 1e27},
}

var timeTypes = []castType{
	{kind: kDate, name: "date"}, {kind: kStamp, name: "timestamp"}, {kind: kStamp, name: "datetime"}, {kind: kStampTZ, name: "timestamptz"},
	{kind: kTime, name: "time"}, {kind: kUUID, name: "uuid"},
}

// fits reports that a cast of o to a type of numberTypes has a value for every
// row. Without TRY, another one stops the query. It says no where it is not sure,
// as of an alias, whose values it does not know.
func fits(o operand, to castType) bool {
	if o.values == nil {
		return o.kind() == kBool || o.kind() != kText && o.kind() != kMixed && math.IsInf(to.limit, 1)
	}
	return !slices.ContainsFunc(o.values, func(v value) bool {
		switch v.kind {
		case nullValue, boolValue:
			return false
		case stringValue:
			if !digits.MatchString(v.text) || len(v.text) > 1 && v.text[0] == '0' || to.kind == kBool {
				return true
			}
		case numberValue:
		default:
			return true
		}
		n, err := strconv.ParseFloat(v.text, 64)
		return err != nil || !math.IsInf(to.limit, 1) && math.Abs(n) >= to.limit
	})
}

func tryCast(o operand, to castType) operand {
	n := call(scalar(to.kind), "try_cast({0} as "+to.name+")", o.node)
	if o.kind() == kMixed && to.kind == kStampTZ {
		// As a JSON, a time without an offset would be in UTC for DuckDB.
		n = n.inDuckDB("D-013", "try_cast(({0}->>'$') as "+to.name+")")
	}
	return operand{node: n}
}

// cast writes a cast in one of its forms.
func (g *maker) cast(o operand, to kind, names ...string) operand {
	if o.node == nil {
		return o
	}
	as := oneOf(g.r, names)
	switch g.r.IntN(4) {
	case 0:
		return operand{node: call(scalar(to), "cast({0} as "+as+")", o.node)}
	case 1:
		return operand{node: call(scalar(to), "try_cast({0} as "+as+")", o.node)}
	}
	return operand{node: op(primaryLevel, scalar(to), "{0}::"+as, []int{primaryLevel}, o.node)}
}

func (g *maker) coalesce() (operand, bool) {
	o, ok := g.find(func(o operand) bool { return o.kind() == kMixed || o.kind() == kNull || o.node.typ.plain() })
	if !ok {
		return o, false
	}
	t, k := o.node.typ, o.kind()
	args := []*node{o.node}
	values := o.values
	switch {
	case k == kMixed:
		args[0], t, values = asText(o.node), scalar(kText), contents(values)
		args = append(args, g.quotedLiteral(values))
	case k == kDate && chance(g.r, 0.3) && o.node.place:
		// A date of the input beside a text is a text that a query only prints
		// (D-022), and shown makes that one. Here the query makes a text of the
		// date first, as the message of quern says, and the text is one in both.
		// Only this type is printed by DuckDB as every input writes it.
		return operand{node: textOrDefault(g.r, o.node), values: values}, true
	case !isScalar(k):
		other, _ := g.find(func(p operand) bool { return p.node.typ.equal(t) })
		args = append(args, other.node, g.nullLiteral())[:2+g.r.IntN(2)]
	case k == kText:
		args = append(args, g.quotedLiteral(values))
		t = scalar(kText)
	case k == kNull:
		k = oneOf(g.r, []kind{kInt, kText, kBool})
		n := map[kind]string{kInt: "0", kText: "'-'", kBool: "false"}[k]
		args, t = append(args, leaf(scalar(k), n)), scalar(k)
	default:
		last := g.literal(k, values)
		if k == kBool {
			// With a number, the result is a number.
			last = leaf(scalar(k), oneOf(g.r, []string{"true", "false"}))
		}
		if other, found := g.find(func(p operand) bool { return p.kind() == k }); found && chance(g.r, 0.3) {
			args = append(args, other.node)
		}
		args = append(args, last)
		if isWhole(k) && strings.ContainsAny(last.form, ".e") && !strings.HasPrefix(last.form, "'") {
			t = scalar(kDouble)
		}
	}
	if chance(g.r, 0.1) {
		args = append([]*node{g.nullLiteral()}, args...)
	}
	return operand{node: call(t, "coalesce({0+})", args...), values: values}, true
}

// defaults are the texts that stand beside a date in a coalesce, none of which
// is a date.
var defaults = []string{"'-'", "''", "'none'"}

// textOrDefault is `coalesce(date::varchar, '-')`: the text of a date of the
// input, or a text that is no date.
func textOrDefault(r *rand.Rand, date *node) *node {
	text := op(primaryLevel, scalar(kText), "{0}::varchar", []int{primaryLevel}, date)
	return call(scalar(kText), "coalesce({0+})", text, leaf(scalar(kText), oneOf(r, defaults)))
}

// dateOrDefault is `coalesce(date, '-')` over a date of the input, which quern
// has as the string of the input or the text, and which a query only prints and
// passes on (D-022). DuckDB is given the date as a text.
func dateOrDefault(r *rand.Rand, date *node) *node {
	n := call(scalar(kText), "coalesce({0+})", date, leaf(scalar(kText), oneOf(r, defaults)))
	return n.inDuckDB("D-022", "coalesce({0}::varchar, {1+})")
}

func (g *maker) quotedLiteral(values []value) *node {
	n := g.literal(kText, values)
	if !strings.HasPrefix(n.form, "'") {
		return leaf(scalar(kText), "'-'")
	}
	return n
}

// words is a value that is a text to a function or to LIKE.
func (g *maker) words() (operand, bool) {
	o, ok := g.find(func(o operand) bool { return o.kind() == kText || o.kind() == kMixed || o.kind() == kNull })
	if ok && o.kind() == kMixed {
		return operand{node: asText(o.node), values: contents(o.values)}, true
	}
	return o, ok
}

var comparisons = []string{"=", "=", "=", "!=", "!=", "<>", "==", "<", "<=", ">", ">="}

// conditions are the expressions that are true, false or NULL.
var conditions []rule[*node]

func init() {
	truth := scalar(kBool)
	// These refer to the function that chooses among them.
	conditions = []rule[*node]{
		{1, 30, "comparison", func(g *maker) (*node, bool) {
			sign := oneOf(g.r, comparisons)
			ordering := sign[0] == '<' && sign != "<>" || sign[0] == '>'
			left, right, ok := g.sides(ordering, ordering, 1)
			if !ok {
				return nil, false
			}
			if chance(g.r, 0.1) {
				left, right[0] = right[0], left
			}
			return op(comparisonLevel, truth, "{0} "+sign+" {1}", []int{memberLevel}, left, right[0]), true
		}},
		{1, 10, "in", func(g *maker) (*node, bool) {
			form := oneOf(g.r, []string{"{0} in ({1+})", "{0} not in ({1+})"})
			left, right, ok := g.sides(false, !strings.Contains(form, "not"), 1+g.r.IntN(4))
			// quern stops at a list of the word NULL alone, as at n = null (D-044). The
			// mistake "a written NULL" makes it.
			if !ok || !slices.ContainsFunc(right, func(n *node) bool { return !n.writtenNull() }) {
				return nil, false
			}
			return op(memberLevel, truth, form, []int{anyOfLevel, anyLevel}, append([]*node{left}, right...)...), true
		}},
		{1, 7, "distinct", func(g *maker) (*node, bool) {
			left, right, ok := g.sides(false, true, 1)
			if !ok {
				return nil, false
			}
			form := oneOf(g.r, []string{"{0} is distinct from {1}", "{0} is not distinct from {1}"})
			return op(distinctLevel, truth, form, []int{comparisonLevel}, left, right[0]), true
		}},
		{1, 10, "is null", func(g *maker) (*node, bool) {
			o, ok := choose(g, operands)
			if !ok {
				return nil, false
			}
			return op(testLevel, truth, "{0} "+oneOf(g.r, []string{"is null", "is not null", "is null", "is not null", "isnull", "notnull"}), []int{testLevel}, o.node), true
		}},
		{1, 7, "is true", func(g *maker) (*node, bool) {
			x, ok := g.condition()
			form := "{0} " + oneOf(g.r, []string{"is true", "is not true", "is false", "is not false"})
			return op(testLevel, truth, form, []int{testLevel}, x), ok
		}},
		{1, 10, "like", func(g *maker) (*node, bool) {
			o, ok := g.words()
			if !ok {
				return nil, false
			}
			form := "{0} " + oneOf(g.r, []string{"like", "not like", "ilike", "not ilike"}) + " {1}"
			pattern, escape := g.pattern(contents(o.values))
			if escape {
				form += " escape '!'"
			}
			return op(memberLevel, truth, form, []int{anyOfLevel}, o.node, leaf(scalar(kText), literalText(pattern))), true
		}},
		{1, 3, "part of a text", func(g *maker) (*node, bool) {
			o, ok := g.words()
			if !ok {
				return nil, false
			}
			n := call(truth, "contains({1}, {0})", o.node, leaf(scalar(kText), oneOf(g.r, []string{"'ready or done'", "'10'", "'webweb'", "''"})))
			if o.kind() == kNull {
				n.inDuckDB("D-010", nullOf(n, "boolean"))
			}
			return n, true
		}},
		{1, 9, "= any", func(g *maker) (*node, bool) { return g.contains("{0} = any({1})", anyOfLevel) }},
		{1, 7, "list_contains", func(g *maker) (*node, bool) { return g.contains("list_contains({1}, {0})", primaryLevel) }},
		{3, 6, "in a list", func(g *maker) (*node, bool) { return g.contains("{0} in {1}", memberLevel) }},
		{3, 7, "in a picked list", (*maker).inPicked},
		{1, 12, "flag", func(g *maker) (*node, bool) {
			o, ok := g.ofKind(kBool, kNull)
			return o.node, ok
		}},
		{1, 1, "a number as a flag", func(g *maker) (*node, bool) {
			o, ok := g.ofKind(kInt, kHuge, kDouble, kDecimal)
			return o.node, ok
		}},
		{1, 4, "coalesce to a flag", func(g *maker) (*node, bool) {
			x, ok := g.condition()
			if ok && x.typ.kind != kBool && x.typ.kind != kNull {
				// The result would be a number.
				return nil, false
			}
			return call(truth, "coalesce({0+})", x, leaf(truth, oneOf(g.r, []string{"true", "false"}))), ok
		}},
		{1, 5, "constant", func(g *maker) (*node, bool) {
			switch form := oneOf(g.r, []string{"true", "false", "null", "cast(null as boolean)", "1 = 1", "1 = 2", "'a' = 'a'", "2 > 1"}); {
			case form == "null":
				return g.nullLiteral(), true
			case strings.Contains(form, " "):
				return op(comparisonLevel, truth, form, nil), true
			default:
				return leaf(truth, form), true
			}
		}},
		{1, 4, "a conversion that fails", (*maker).failing},
		{1, 9, "not", func(g *maker) (*node, bool) {
			x, ok := g.condition()
			return op(notLevel, truth, "not {0}", []int{notLevel}, x), ok
		}},
		{1, 11, "and", func(g *maker) (*node, bool) { return g.both("{0} and {1}", andLevel) }},
		{1, 15, "or", func(g *maker) (*node, bool) { return g.both("{0} or {1}", orLevel) }},
		{3, 5, "exists", (*maker).exists},
	}
}

// failing makes a condition with a conversion that has no value: of a constant,
// which fails for every row, or of a column, which fails for the rows whose value
// does not fit. Beside a column that is null in every row, DuckDB does not compute
// the other side at all. Which of the two programs stops at such a condition is
// not decided here: judge counts the cases in which only one does.
const inTheListWithItsValue = "a constant in a list with the value"

// inAFold is a list after IN, with a conversion that fails, whose value is null in
// every row, in an aggregate or a key of GROUP BY. DuckDB computes the elements
// there, also where the IN is a side of an AND or an OR, and stops (D-049).
const inAFold = "in a list beside nulls, in an aggregate or a key"

// The forms of a condition with a conversion that fails beside a column that is
// null in every row, or beside a place in one, but for inAFold.
const (
	besideNulls        = "beside a column of nulls"
	besidePlaceOfNulls = "beside a place in a column of nulls"
)

func (g *maker) failing() (*node, bool) {
	if g.lambdas > 0 {
		// Which elements a lambda computes is another matter (picked).
		return nil, false
	}
	truth := scalar(kBool)
	day := leaf(scalar(kDate), oneOf(g.r, []string{"cast('zz' as date)", "'zz'::date", "cast('2026-02-30' as date)"}))
	text := op(primaryLevel, scalar(kText), "{0}::varchar", []int{primaryLevel}, day)
	number := leaf(scalar(kInt), oneOf(g.r, []string{"cast('zz' as bigint)", "'1.5.2'::double"}))
	// In an aggregate or a key, a list after IN beside nulls is inAFold, which few
	// conditions reach, so it goes first there, and is mostly a list.
	beside := 3
	if g.folding {
		beside = 40
	}
	n, ok := choose(g, []rule[*node]{
		{1, 3, "a constant", func(g *maker) (*node, bool) {
			n := oneOf(g.r, []*node{
				op(comparisonLevel, truth, "{0} = date '2026-12-16'", []int{memberLevel}, day),
				op(testLevel, truth, "{0} is null", []int{testLevel}, day),
				op(comparisonLevel, truth, "{0} > 1", []int{memberLevel}, number),
				op(memberLevel, truth, "'a' in ({0}, 'a')", []int{anyLevel}, text),
			})
			n.fails = "a constant"
			if strings.Contains(n.form, " in ") {
				n.fails = inTheListWithItsValue
			}
			return n, true
		}},
		{1, beside, "beside a column of nulls", func(g *maker) (*node, bool) {
			nulls := func(o operand) bool { return o.kind() == kNull && o.node.place && o.node.duck == "" }
			o, ok := operand{}, false
			if chance(g.r, 0.3) {
				// The column itself, which find picks seldom among its places.
				o, ok = g.find(func(o operand) bool { return nulls(o) && o.node.reads != "" })
			}
			if !ok {
				o, ok = g.find(nulls)
			}
			if !ok {
				return nil, false
			}
			lists := []string{"{0} in ({1}, 'a')", "{0} not in ('a', {1})"}
			form := oneOf(g.r, append([]string{"{0} = {1}", "{0} <> {1}", "{1} = {0}", "{0} like {1}"}, lists...))
			if g.folding && chance(g.r, 0.75) {
				form = oneOf(g.r, lists)
			}
			level, slots := comparisonLevel, []int{memberLevel}
			if strings.Contains(form, " in ") || strings.Contains(form, " like ") {
				level, slots = memberLevel, []int{anyOfLevel, anyLevel}
			}
			n := op(level, truth, form, slots, o.node, text)
			switch {
			case g.folding && strings.Contains(form, " in "):
				n.fails = inAFold
			case o.node.reads == "":
				n.fails = besidePlaceOfNulls
			default:
				n.fails = besideNulls
			}
			return n, true
		}},
		{1, 4, "of a column", func(g *maker) (*node, bool) {
			o, ok := g.find(func(o operand) bool { return o.kind() == kText && o.node.place && len(contents(o.values)) > 0 })
			if !ok {
				return nil, false
			}
			to := oneOf(g.r, []string{"date", "bigint", "timestamp"})
			cast := op(primaryLevel, scalar(kNull), "{0}::"+to, []int{primaryLevel}, o.node)
			n := op(testLevel, truth, "{0} "+oneOf(g.r, []string{"is null", "is not null"}), []int{testLevel}, cast)
			n.fails = "of a column"
			return n, true
		}},
	})
	return n, ok
}

// condition makes a condition. At the depth limit it is one that has no condition
// inside.
func (g *maker) condition() (*node, bool) {
	g.depth++
	defer func() { g.depth-- }()
	rules := conditions
	if g.depth > 3 {
		rules = conditions[:4]
	}
	n, ok := choose(g, rules)
	if ok && chance(g.r, 0.04) {
		wrapped := *n
		wrapped.extra = true
		n = &wrapped
	}
	return n, ok
}

func (g *maker) both(form string, level int) (*node, bool) {
	a, ok := g.condition()
	b, too := g.condition()
	return op(level, scalar(kBool), form, []int{level, level + 1}, a, b), ok && too
}

// contains makes a test for a value in a list. {1} in form is the list. DuckDB
// reads `= any(…)` as a query, which it refuses in a lambda.
func (g *maker) contains(form string, level int) (*node, bool) {
	asks := strings.Contains(form, "= any(")
	if asks && g.lambdas > 0 {
		return nil, false
	}
	l, ok := g.find(func(o operand) bool {
		if asks && (o.node.foldsNoColumn() || o.node.foldsAPickInAPick() || g.shadowsAKey(o.node)) {
			return false
		}
		return searchable(o, form)
	})
	if !ok {
		return nil, false
	}
	return g.containsIn(form, level, l), true
}

// searchable reports that the form of contains can look for a value in o. DuckDB
// finds no function for IN with a NULL without parentheses. A list that starts
// with a parenthesis, as the element (x) of a lambda in HAVING, cannot follow
// IN without them: both read `v in (x)` as IN of a list of values, which compares
// v with the list x and is D-020 in quern, and `v in (x)[1:2]` as an error of the
// syntax (measured with DuckDB 2.0.1).
func searchable(o operand, form string) bool {
	bare := strings.HasSuffix(form, " in {1}")
	if bare && (strings.HasPrefix(o.node.sql(anyLevel, false), "(") || strings.HasPrefix(o.node.sql(anyLevel, true), "(")) {
		return false
	}
	return o.kind() == kNull && !bare || o.kind() == kList && isScalar(o.node.typ.elem.kind) || o.kind() == kList && o.node.typ.elem.kind == kMixed
}

// containsIn is the test of contains for a value in the list l.
func (g *maker) containsIn(form string, level int, l operand) *node {
	bare := strings.HasSuffix(form, " in {1}")
	listed, elem := l.node, scalar(kNull)
	var values []value
	if l.kind() == kList {
		elem = l.node.typ.elem
		for _, v := range l.values {
			values = append(values, v.list...)
		}
	}
	var x *node
	k := elem.kind
	switch {
	case k == kMixed && chance(g.r, 0.5):
		// Only the elements of the type of x, and the NULLs, count.
		types, to := "'UBIGINT', 'BIGINT', 'DOUBLE'", "double"
		if chance(g.r, 0.2) {
			x, types, to = leaf(scalar(kBool), oneOf(g.r, []string{"true", "false"})), "'BOOLEAN'", "boolean"
		} else {
			x = g.unquoted(slices.DeleteFunc(values, func(v value) bool { return v.kind != numberValue }))
		}
		listed = call(listed.typ, "{0}", listed).inDuckDB("D-035",
			"list_transform(list_filter({0}, lambda x: x is null or json_type(x) in ("+types+")), lambda x: (x->>'$')::"+to+")")
	case k == kMixed:
		x = g.quotedLiteral(contents(values))
		listed = call(listed.typ, "{0}", listed).inDuckDB("D-013", "list_transform({0}, lambda x: x->>'$')")
	case k == kNull && l.kind() == kList:
		x = leaf(scalar(kText), "'web'")
		listed = call(listed.typ, "{0}", listed).inDuckDB("D-009", "{0}::varchar[]")
	case k == kNull:
		x = leaf(scalar(kText), oneOf(g.r, []string{"'web'", "3"}))
	default:
		x = g.literal(k, values)
		if strings.Contains(form, "=") {
			x = g.compared(k, values)
		}
		if o, found := g.find(func(o operand) bool { return o.kind() == k }); found && chance(g.r, 0.3) {
			x = o.node
		}
		if o, found := g.ofKind(kMixed); found && chance(g.r, 0.5) && (k == kText || k == kBool || sameFamily(k, kInt) && exact(o.values)) {
			x, listed = mixedIn(o.node, l.node)
		}
	}
	if chance(g.r, 0.04) {
		x = g.nullLiteral()
		if k == kMixed {
			// DuckDB agrees here. A list without the elements of another type can
			// be empty, and then the result is false and not NULL.
			listed = l.node
		}
	}
	n := op(level, scalar(kBool), form, []int{signLevel, anyLevel}, x, listed)
	if n.asks() || bare {
		n.kids[1] = listed.change(g.qualifyUser)
	}
	return n
}

// mixedIn is x, a value of a column that mixes types, and the list that it is
// looked for in, whose elements are texts, numbers or booleans. DuckDB gets a
// number that no element is for a value of another type, because a NULL would make
// the result NULL.
func mixedIn(x, list *node) (sought, elems *node) {
	const form = "(case when ({0}->>'$') is null then null when json_type({0}) "
	switch list.typ.elem.kind {
	case kText:
		return asText(x), list
	case kBool:
		return op(x.level, scalar(kBool), "{0}", nil, x).inDuckDB("D-035", form+"= 'BOOLEAN' then ({0}->>'$')::boolean::integer else 2 end)"),
			call(list.typ, "{0}", list).inDuckDB("D-035", "list_transform({0}, lambda x: x::integer)")
	}
	return op(x.level, scalar(kDouble), "{0}", nil, x).inDuckDB("D-035", form+"in ('UBIGINT', 'BIGINT', 'DOUBLE') then ({0}->>'$')::double else 'nan'::double end)"), list
}

// qualifyUser names the table of a column user. DuckDB reads `user` in
// `= any(user)` as the user of the session, although there is such a column.
func (g *maker) qualifyUser(n *node) *node {
	if n.reads != "user" || n.duck != "" || strings.Contains(n.form, ".") {
		return n
	}
	changed := *n
	return changed.inDuckDB("D-021", g.table+"."+n.form)
}

// pattern makes a pattern that has a chance to match one of the values, and says
// whether it needs an ESCAPE. Half of the patterns have the letters of the value
// in the other case, which LIKE tells apart and ILIKE does not.
func (g *maker) pattern(values []value) (string, bool) {
	s := oneOf(g.r, []string{"web", "a%b", "done"})
	if len(values) > 0 {
		s = oneOf(g.r, values).text
	}
	if chance(g.r, 0.5) {
		s = otherCase(s)
	}
	runes := []rune(s)
	escape := chance(g.r, 0.15)
	var b strings.Builder
	part := runes
	if len(runes) > 1 {
		from := g.r.IntN(len(runes))
		part = runes[from : from+1+g.r.IntN(len(runes)-from)]
		if from > 0 || chance(g.r, 0.2) {
			b.WriteString("%")
		}
	}
	for _, c := range part {
		switch {
		case escape && (c == '%' || c == '_' || c == '!'):
			b.WriteString("!" + string(c))
		case chance(g.r, 0.1):
			b.WriteByte('_')
		default:
			b.WriteRune(c)
		}
	}
	if chance(g.r, 0.6) {
		b.WriteString("%")
	}
	if escape {
		return b.String(), true
	}
	// quern stops at a backslash before a wildcard (D-045).
	return beforeWildcard.ReplaceAllString(b.String(), "$1"), false
}

var beforeWildcard = regexp.MustCompile(`\\+([%_])`)

// otherCase writes the letters a to z of s in the other case. LIKE then tells the
// pattern from the value, and ILIKE does not.
func otherCase(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case 'a' <= r && r <= 'z':
			return r - 'a' + 'A'
		case 'A' <= r && r <= 'Z':
			return r - 'A' + 'a'
		}
		return r
	}, s)
}
