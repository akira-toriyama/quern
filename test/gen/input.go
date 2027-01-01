package gen

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
)

// shape is how the rows are written.
type shape uint8

const (
	array  shape = iota
	lines        // one object per line
	nested       // an array inside an outer object: from stdin.tasks
)

// input is the JSON of a case. Every row is an object.
type input struct {
	shape shape
	rows  []value
	// place are the keys that lead to the rows of a nested input.
	place []string
	// derived says that the rows are those of a query in FROM or of WITH, as the
	// generator knows them, and not the input of the case.
	derived bool
}

// uniqueKey is in every row, with another value in each. An ORDER BY ends with it,
// so that it settles the order of all rows.
const uniqueKey = "id"

// json is the text of the input.
func (in *input) json() string {
	switch in.shape {
	case lines:
		var b strings.Builder
		for _, row := range in.rows {
			b.WriteString(row.json() + "\n")
		}
		return b.String()
	case nested:
		v := list(in.rows...)
		for _, key := range slices.Backward(in.place) {
			v = object(member{"total", number(fmt.Sprint(len(in.rows)))}, member{key, v})
		}
		return v.json()
	}
	return list(in.rows...).json()
}

// column is a key of the rows. In DuckDB it has another name if a key before it
// differs only in case: ID becomes ID_1 (D-015).
type column struct {
	name, duck string
	typ        *typ
	// made says that a query in FROM calculates the column: it is no place of the
	// input. unknown says that its values are not known. old says that it holds a
	// time that can be before the clocks of today (node.old).
	made, unknown, old bool
}

func (in *input) columns() []column {
	var cols []column
	for _, f := range inferFields(in.rows, infer) {
		c := column{name: f.name, duck: f.name, typ: f.typ}
		if slices.ContainsFunc(cols, func(d column) bool { return strings.EqualFold(d.name, c.name) }) {
			c.duck += "_1"
		}
		cols = append(cols, c)
	}
	return cols
}

// twins reports that two keys differ only in case.
func twins(cols []column) bool {
	return slices.ContainsFunc(cols, func(c column) bool { return c.name != c.duck })
}

// maxRows keeps an input in the first 2,048 rows, where DuckDB infers the types
// from all of them.
const maxRows = 14

var keyNames = []string{
	"lane", "title", "n", "value", "size", "done", "due", "updated", "tags", "labels", "meta", "steps", "port",
	"type", "user", "Name", "order", "group", "a b", `x"y`, "日本", "nested_key", "_x", "end",
}

// recipe makes the values of a column that belong together.
type recipe struct {
	weight int
	make   func(r *rand.Rand) func() value
}

// newInput makes an input: some columns, each with a recipe, and rows in which a
// value can be null or its key can be missing.
func newInput(r *rand.Rand) *input {
	in := &input{}
	switch n := r.IntN(20); {
	case n < 3:
		in.shape = lines
	case n < 5:
		in.shape = nested
		in.place = [][]string{{"tasks"}, {"data", "items"}, {"order"}}[r.IntN(3)]
	}
	type source struct {
		name         string
		next         func() value
		null, absent float64
	}
	var sources []source
	addOf := func(name string, recipe func(*rand.Rand) func() value) {
		s := source{name: name, next: recipe(r)}
		s.null = []float64{0, 0.2, 0.5}[r.IntN(3)]
		s.absent = []float64{0, 0, 0.3}[r.IntN(3)]
		if chance(r, 0.06) {
			s.null = 1
		}
		sources = append(sources, s)
	}
	add := func(name string) { addOf(name, pick(r, recipes).make) }
	for _, i := range r.Perm(len(keyNames))[:1+r.IntN(6)] {
		add(keyNames[i])
	}
	// A time beside a list that mixes types is where quern stops (D-047). Chance
	// alone gives both to one input in 2,000. No key of keyNames has these names.
	if chance(r, 0.08) {
		addOf("day", pickOf([]recipe{{3, dates}, {1, clocks}, {2, stamps}, {2, instants}}))
		addOf("marks", listOf(pickOf(mixes)))
	}
	// DuckDB reads no nested object with two such keys.
	if in.shape != nested && chance(r, 0.05) {
		name := sources[0].name
		if chance(r, 0.3) {
			name = uniqueKey
		}
		if other := strings.ToUpper(name); other != name {
			add(other)
		}
	}
	at := r.IntN(len(sources) + 1)
	textID := chance(r, 0.2)
	order := r.Perm(maxRows)
	for i := range 1 + r.IntN(maxRows) {
		id := number(fmt.Sprint(order[i] + 1))
		if textID {
			id = text(fmt.Sprintf("t%d", order[i]+1))
		}
		row := object()
		for j, s := range sources {
			if j == at {
				row.members = append(row.members, member{uniqueKey, id})
			}
			switch v := s.next(); {
			case chance(r, s.absent):
			case chance(r, s.null):
				row.members = append(row.members, member{s.name, null})
			default:
				row.members = append(row.members, member{s.name, v})
			}
		}
		if at == len(sources) {
			row.members = append(row.members, member{uniqueKey, id})
		}
		in.rows = append(in.rows, row)
	}
	return in
}

func chance(r *rand.Rand, p float64) bool { return r.Float64() < p }

func oneOf[T any](r *rand.Rand, list []T) T { return list[r.IntN(len(list))] }

// pick chooses by weight.
func pick(r *rand.Rand, recipes []recipe) recipe {
	total := 0
	for _, c := range recipes {
		total += c.weight
	}
	n := r.IntN(total)
	for _, c := range recipes {
		if n -= c.weight; n < 0 {
			return c
		}
	}
	panic("unreachable")
}

// from is a recipe with values of the pool. A column takes only a few of them, so
// that its values repeat.
func from(convert func(string) value, pool ...string) func(*rand.Rand) func() value {
	return func(r *rand.Rand) func() value {
		few := make([]value, 0, 5)
		for _, i := range r.Perm(len(pool))[:min(len(pool), 2+r.IntN(4))] {
			few = append(few, convert(pool[i]))
		}
		return func() value { return oneOf(r, few) }
	}
}

func truth(s string) value { return boolean(s == "true") }

// The pools. A string stays clear of the words and the forms that only DuckDB
// reads as a time (D-014).
var (
	wholeNumbers    = from(number, "0", "1", "2", "3", "5", "7", "10", "40", "100", "2147483648", "9007199254740993")
	negativeNumbers = from(number, "-1", "-3", "-40", "0", "2", "7")
	belowZero       = from(number, "-1", "-2", "-9007199254740993")
	largeNumbers    = from(number, "9223372036854775807", "9223372036854775808", "18446744073709551615", "1")
	decimals        = from(number, "0.1", "1.5", "2.50", "-2.5", "0", "3", "1e3", "0.30000000000000004", "1e-7", "1e21", "-0.0", "12.0")
	words           = from(text, "ready", "done", "review", "", "Ready", "web", "it's", "a%b", "a_b", "é", "特設ページ", "NULL", `\N`, "a\tb", "x\ny", `back\slash`, `say "hi"`, " padded ", "10", "true")
	numerals        = from(text, "10", "9", "100", "007", "2")
	somedays        = from(text, "2026-12-14", "2026-12-16 09:30:00", "2026-12-16T09:00:00Z", "soon", "", "2026-02-30")
	slashDays       = from(text, "22/12/2026", "05/01/2027", "31/12/1999")
	anySlashDays    = from(text, "22/12/2026", "05/01/2027", "12/22/2026", "later")
	dates           = from(text, "2026-12-14", "2026-12-16", "1999-12-31", "2024-02-29", "2027-01-05")
	clocks          = from(text, "09:00", "17:10:00", "23:59:59", "00:00")
	stamps          = from(text, "2026-12-14 00:00:00", "2026-12-16 17:10:00", "2024-02-29 23:59:59", "1999-12-31 12:00:00")
	stampsWithT     = from(text, "2026-12-14T00:00:00", "2026-12-16T17:10:00", "2024-02-29T23:59:59")
	instants        = from(text, "2026-12-14T00:00:00+09:00", "2026-12-13T15:00:00Z", "2026-12-16T17:10:00+09:00", "2026-12-16T08:10:00.123456Z", "2026-07-01T00:00:00-07:00", "1999-12-31T23:59:59Z")
	uuids           = from(text, "550e8400-e29b-41d4-a716-446655440000", "550E8400-E29B-41D4-A716-446655440000", "00000000-0000-0000-0000-000000000001")
	flags           = from(truth, "true", "false")
)

// steady are the recipes of one type whose numbers DuckDB prints inside a JSON as
// the input spells them. A mix has no others, because quern keeps the spelling.
var steady = []recipe{
	{8, words}, {6, wholeNumbers}, {3, negativeNumbers}, {1, belowZero}, {1, largeNumbers}, {4, flags},
	{2, numerals}, {2, somedays}, {1, slashDays}, {1, anySlashDays},
	{3, dates}, {1, clocks}, {2, stamps}, {1, stampsWithT}, {3, instants}, {1, uuids},
}

// scalars are the recipes of a column, a field or an element with one type.
var scalars = append(slices.Clone(steady), recipe{4, decimals})

// simpleMixes are the recipes of values that mix types.
var simpleMixes = []recipe{
	{3, mixOf(from(number, "10", "9", "100", "2.5"), numerals)},
	{3, mixOf(from(number, "10", "9", "2.5", "-1"), words)},
	{1, mixOf(from(number, "1", "0", "10"), numerals, flags)},
	{1, mixOf(flags, words)},
	{1, mixOf(from(number, "10", "2.5"), pickOf([]recipe{{3, somedays}, {1, clocks}, {1, uuids}}))},
	{2, mixOf(words, listOf(words))},
}

var mixes = append(slices.Clone(simpleMixes),
	recipe{2, mixOf(words, objectOf(steady))},
	recipe{1, mixOf(wholeNumbers, listOf(wholeNumbers), objectOf(steady))},
)

// recipes are those of a column.
var recipes = append(slices.Clone(scalars),
	recipe{9, func(r *rand.Rand) func() value { return listOf(pick(r, scalars).make)(r) }},
	recipe{3, listOf(objectOf(scalars))},
	recipe{1, listOf(listOf(wholeNumbers))},
	recipe{1, listOf(pickOf(mixes))},
	recipe{7, objectOf(scalars)},
	recipe{5, keyedOf(scalars)},
	recipe{7, pickOf(mixes)},
	recipe{2, func(*rand.Rand) func() value { return func() value { return list() } }},
	recipe{2, func(*rand.Rand) func() value { return func() value { return object() } }},
)

func pickOf(recipes []recipe) func(*rand.Rand) func() value {
	return func(r *rand.Rand) func() value { return pick(r, recipes).make(r) }
}

func mixOf(parts ...func(*rand.Rand) func() value) func(*rand.Rand) func() value {
	return func(r *rand.Rand) func() value {
		var made []func() value
		for _, part := range parts {
			made = append(made, part(r))
		}
		return func() value { return oneOf(r, made)() }
	}
}

func listOf(element func(*rand.Rand) func() value) func(*rand.Rand) func() value {
	return func(r *rand.Rand) func() value {
		next := element(r)
		holes := 0.0
		if chance(r, 0.3) {
			holes = 0.2
		}
		return func() value {
			var elements []value
			for range r.IntN(4) {
				if chance(r, holes) {
					elements = append(elements, null)
				} else {
					elements = append(elements, next())
				}
			}
			return list(elements...)
		}
	}
}

// keyedOf is a recipe for an object whose keys are data: an object has some of
// the keys, and under each a value of one recipe, which json_each makes a column
// of. Such a value can be an object or a list too. No value is null: DuckDB has a
// key that an object lacks as a null, and cannot tell the two apart.
func keyedOf(scalars []recipe) func(*rand.Rand) func() value {
	return func(r *rand.Rand) func() value {
		names := []string{"2026-12-16", "2026-12-17", "web", "db", "a b"}
		keys := r.Perm(len(names))[:2+r.IntN(3)]
		next := pick(r, scalars).make(r)
		switch r.IntN(6) {
		case 0:
			next = objectOf(steady)(r)
		case 1:
			next = listOf(words)(r)
		}
		lacks := []float64{0, 0.3, 0.6}[r.IntN(3)]
		return func() value {
			o := object()
			for _, i := range keys {
				if v := next(); !chance(r, lacks) {
					o.members = append(o.members, member{names[i], v})
				}
			}
			return o
		}
	}
}

// objectOf is a recipe for an object with one to three fields, some of them null
// or missing. scalars are the recipes for a field with one type.
func objectOf(scalars []recipe) func(*rand.Rand) func() value {
	return func(r *rand.Rand) func() value {
		names := []string{"text", "owner", "count", "done", "tags", "due"}
		type part struct {
			name string
			next func() value
		}
		var parts []part
		for _, i := range r.Perm(len(names))[:1+r.IntN(3)] {
			next := pick(r, scalars).make(r)
			switch r.IntN(8) {
			case 0:
				next = listOf(words)(r)
			case 1:
				next = pick(r, simpleMixes).make(r)
			}
			parts = append(parts, part{names[i], next})
		}
		return func() value {
			o := object()
			for _, p := range parts {
				switch v := p.next(); r.IntN(8) {
				case 0:
				case 1:
					o.members = append(o.members, member{p.name, null})
				default:
					o.members = append(o.members, member{p.name, v})
				}
			}
			return o
		}
	}
}
