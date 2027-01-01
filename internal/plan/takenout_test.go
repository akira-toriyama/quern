package plan

import (
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/value"
)

// The expressions of these tests: columns by their place, and the comparisons,
// ANDs, ORs and NOTs over them.
func tcol(i int, name string, typ value.Type) *Column { return &Column{Index: i, Name: name, Typ: typ} }
func tint(n int32) *Const                             { return &Const{Value: value.Integer(n), Typ: value.IntegerType} }
func ttext(s string) *Const                           { return &Const{Value: value.Varchar(s), Typ: value.VarcharType} }
func tcmp(op CompareOp, l, r Expr) Expr               { return &Compare{Op: op, Left: l, Right: r} }
func tand(l, r Expr) *Logic                           { return &Logic{Op: And, Left: l, Right: r} }
func tor(l, r Expr) *Logic                            { return &Logic{Op: Or, Left: l, Right: r} }
func tnot(x Expr) *Not                                { return &Not{X: x} }
func tsplit(x Expr) *Not                              { return &Not{X: x, Split: SplitNot(x)} }

var (
	tid = tcol(0, "id", value.IntegerType)
	ts  = tcol(1, "s", value.VarcharType)
	tp  = tcol(2, "p", value.IntegerType)
	tq  = tcol(3, "q", value.IntegerType)
)

// marked prints a condition as show does, with what says where an AND or an OR
// comes from: `*` after one that a NOT became (Apart), `'` after another that
// DuckDB made of a NOT (Made), and nothing after one that the query writes.
func marked(e Expr) string {
	switch e := e.(type) {
	case nil:
		return "nothing"
	case *Column:
		return e.Name
	case *Not:
		return "not " + marked(e.X)
	case *Logic:
		op, mark := " and ", ""
		if e.Op == Or {
			op = " or "
		}
		switch {
		case e.Apart && !e.Made:
			mark = "?"
		case e.Apart:
			mark = "*"
		case e.Made:
			mark = "'"
		}
		return "(" + marked(e.Left) + op + marked(e.Right) + ")" + mark
	}
	return "?"
}

// names prints a list of conditions.
func names(list []Expr) string {
	out := make([]string, len(list))
	for i, e := range list {
		out[i] = show(e)
	}
	return strings.Join(out, ", ")
}

// Every AND and OR of what DuckDB makes of a NOT says that it is made, and the
// one that a NOT became says that too, also after an item has come into the
// place of a column.
func TestSplitNot_MarksWhatANotBecame(t *testing.T) {
	col := func(name string) Expr { return &Column{Name: name, Typ: value.BooleanType} }
	a, b, c, d := col("a"), col("b"), col("c"), col("d")
	for _, tc := range []struct {
		name string
		x    Expr
		want string
	}{
		{"the and that a not became", tor(a, b), "(not a and not b)*"},
		{"a run below it is made, and not apart", tor(tor(a, b), c), "((not a and not b)' and not c)*"},
		{"so is an or below the and", tor(a, tand(b, c)), "(not a and (not b or not c)')*"},
		{"a not inside became an and of its own", tor(a, tsplit(tand(b, c))), "(not a and (not not b and not not c)*)*"},
		{"and below two nots", tand(a, tsplit(tsplit(tor(b, c)))), "(not a or (not b and not c)*)*"},
		{"a not of a not alone", tsplit(tor(a, b)), "(not not a or not not b)*"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := marked(SplitNot(tc.x)); got != tc.want {
				t.Errorf("not %s is %s, want %s", show(tc.x), got, tc.want)
			}
		})
	}
	t.Run("what is written has no mark", func(t *testing.T) {
		not := tsplit(tor(a, tand(b, c)))
		if got, want := marked(not.X), "(a or (b and c))"; got != want {
			t.Errorf("X is %s, want %s", got, want)
		}
	})
	t.Run("the marks follow another X", func(t *testing.T) {
		not := tsplit(tor(tor(a, b), tsplit(tand(c, d))))
		got := not.WithX(tor(tor(a, d), tsplit(tand(c, b))))
		if s, want := marked(got.Split), "((not a and not d)' and (not not c and not not b)*)*"; s != want {
			t.Errorf("Split is %s, want %s", s, want)
		}
	})
}

// The sides of an AND or an OR are those of the run at its top. What a NOT
// became is one side of a run of its own kind.
func TestRun(t *testing.T) {
	col := func(name string) Expr { return &Column{Name: name, Typ: value.BooleanType} }
	a, b, c, d := col("a"), col("b"), col("c"), col("d")
	made := func(x Expr) Expr { return SplitNot(x) }
	for _, tc := range []struct {
		name string
		e    *Logic
		want string
	}{
		{"two sides", tor(a, b), "a, b"},
		{"a run to the left", tor(tor(a, b), c), "a, b, c"},
		{"a run to the right", tor(a, tor(b, c)), "a, b, c"},
		{"both ways", tor(tor(a, b), tor(c, d)), "a, b, c, d"},
		{"an and in an or is one side", tor(a, tand(b, c)), "a, (b and c)"},
		{"an or that a not became is one side of an or", tor(a, made(tand(b, c)).(*Logic)), "a, (not b or not c)"},
		{"and an and that a not became one of an and", tand(tand(a, made(tor(b, c))), d), "a, (not b and not c), d"},
		{"the run inside what a not became is one run", made(tor(tor(a, b), c)).(*Logic), "not a, not b, not c"},
		{"with one that a not inside became as one side", made(tor(a, tsplit(tand(b, c)))).(*Logic), "not a, (not not b and not not c)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := names(Run(tc.e)); got != tc.want {
				t.Errorf("the sides of %s are %s, want %s", show(tc.e), got, tc.want)
			}
		})
	}
	t.Run("a side for which whole is true stays whole", func(t *testing.T) {
		inner := tor(b, c)
		got := RunOf(tor(a, tor(inner, d)), func(side *Logic) bool { return side == inner })
		if s, want := names(got), "a, (b or c), d"; s != want {
			t.Errorf("the sides are %s, want %s", s, want)
		}
	})
	t.Run("a long run", func(t *testing.T) {
		e := tor(a, b)
		for range 100000 {
			e = tor(e, c)
		}
		if got := len(Run(e)); got != 100002 {
			t.Errorf("the run has %d sides, want 100002", got)
		}
	})
}

// The parts that every side of an OR has are those of the first side that each
// other side has too, in the order of the first.
func TestShared(t *testing.T) {
	big := tcmp(Gt, tp, tint(100))
	small := tcmp(Le, tp, tint(100))
	isP := tcmp(Eq, ts, ttext("p"))
	one := tcmp(Eq, tid, tint(1))
	three := tcmp(Eq, tid, tint(3))
	notSmall := tnot(small)
	for _, tc := range []struct {
		name  string
		lists [][]Expr
		want  []Expr
	}{
		{"one part of two sides", [][]Expr{{isP, big}, {one, big}}, []Expr{big}},
		{"wherever it stands", [][]Expr{{big, isP}, {one, big}}, []Expr{big}},
		{"two parts, in the order of the first side", [][]Expr{{isP, three, big}, {one, big, three}}, []Expr{three, big}},
		{"none where one side lacks it", [][]Expr{{isP, big}, {one, big}, {three}}, nil},
		{"a side that is the part itself", [][]Expr{{big}, {one, big}}, []Expr{big}},
		{"the not of a comparison is the opposite one", [][]Expr{{isP, notSmall}, {one, big}}, []Expr{notSmall}},
		{"another comparison is none", [][]Expr{{isP, big}, {one, small}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Shared(tc.lists)
			if !slices.Equal(got, tc.want) {
				t.Errorf("the shared parts are %s, want %s", names(got), names(tc.want))
			}
		})
	}
}

// An AND that DuckDB made of the NOT of an OR is one filter where it had taken
// a part out of that OR: every side has the part, and none is the part alone.
func TestOneFilter(t *testing.T) {
	big := tcmp(Gt, tp, tint(100))
	wide := tcmp(Gt, tq, tint(100))
	isP := tcmp(Eq, ts, ttext("p"))
	one := tcmp(Eq, tid, tint(1))
	nine := tcmp(Eq, tid, tint(9))
	for _, tc := range []struct {
		name string
		e    Expr
		want bool
	}{
		// not ((s = 'p' and q > 100) or (s = 'p' and id = 1)): DuckDB has s <> 'p' or (q <= 100 and id <> 1).
		{"the not of an or with a part in both sides", SplitNot(tor(tand(isP, wide), tand(isP, one))), true},
		{"in three sides", SplitNot(tor(tor(tand(isP, wide), tand(one, isP)), tand(isP, nine))), true},
		{"two parts", SplitNot(tor(tand(tand(isP, big), wide), tand(tand(isP, one), big))), true},
		{"none where the sides have no part in common", SplitNot(tor(tand(isP, wide), tand(nine, one))), false},
		{"nor where one side of three lacks it", SplitNot(tor(tor(tand(isP, wide), tand(isP, one)), nine)), false},
		{"nor where a side is the part alone", SplitNot(tor(isP, tand(isP, one))), false},
		{"nor where a side has nothing but the parts", SplitNot(tor(tand(isP, big), tand(tand(isP, one), big))), false},
		{"an and that the query writes is none", tand(tor(tnot(isP), wide), tor(tnot(isP), one)), false},
		{"nor is an or", SplitNot(tand(tor(isP, wide), tor(isP, one))), false},
		{"nor a comparison", big, false},
		// not (not ((s = 'p' or q > 100) and (s = 'p' or id = 1))): the NOT inside became the OR of two ANDs.
		{"a not of a not that became such an or", SplitNot(tsplit(tand(tor(isP, wide), tor(isP, one)))), true},
		// not (id = 9 or not (…)): the AND of id <> 9 and what the NOT inside became, which is one side.
		{"none where the part is in a side of a side", SplitNot(tor(nine, tsplit(tand(tor(isP, wide), tor(isP, one))))), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := OneFilter(tc.e); got != tc.want {
				t.Errorf("OneFilter(%s) = %t, want %t", marked(tc.e), got, tc.want)
			}
		})
	}
}

// Two parts are the same where DuckDB takes them for the same expression, and
// in a little more than that, never in less.
func TestAlike(t *testing.T) {
	lower, length := &fn.Func{Name: "lower"}, &fn.Func{Name: "length"}
	call := func(f *fn.Func, args ...Expr) Expr {
		return &Call{Func: f, Impl: &fn.Impl{Result: value.VarcharType}, Args: args}
	}
	cast := func(x Expr, to value.Type) Expr { return &Cast{X: x, To: to} }
	like := func(x Expr, pattern string, negated bool) Expr {
		return &Like{X: x, Pattern: ttext(pattern), Negated: negated}
	}
	in := func(x Expr, negated bool, entries ...Expr) Expr { return &In{X: x, List: entries, Negated: negated} }
	big := tcmp(Gt, tp, tint(100))
	isP := tcmp(Eq, ts, ttext("p"))
	one := tcmp(Eq, tid, tint(1))
	tags := tcol(4, "tags", value.ListOf(value.VarcharType))
	row := tcol(5, "row", value.VarcharType)
	query := &Subquery{Typ: value.IntegerType}
	for _, tc := range []struct {
		name string
		x, y Expr
		want bool
	}{
		{"a column", tp, tcol(2, "P", value.IntegerType), true},
		{"another column", tp, tq, false},
		{"a comparison", big, tcmp(Gt, tp, tint(100)), true},
		{"with another constant", big, tcmp(Gt, tp, tint(101)), false},
		{"with a constant of another type", big, tcmp(Gt, tp, &Const{Value: value.BigInt(100), Typ: value.BigIntType}), false},
		{"with another operator", big, tcmp(Ge, tp, tint(100)), false},
		{"with its sides the other way around", big, tcmp(Lt, tint(100), tp), false},
		{"the not of the opposite comparison", big, tnot(tcmp(Le, tp, tint(100))), true},
		{"the opposite comparison itself", big, tcmp(Le, tp, tint(100)), false},
		{"its own not", big, tnot(big), false},
		{"below two nots", big, tnot(tnot(big)), true},
		{"<> and the not of =", tcmp(Ne, tp, tint(3)), tnot(tcmp(Eq, tp, tint(3))), true},
		{"is distinct from and the not of is not distinct from", tcmp(Distinct, tp, tint(3)), tnot(tcmp(NotDistinct, tp, tint(3))), true},
		{"a constant under a conversion", big, tcmp(Gt, tp, cast(ttext("100"), value.IntegerType)), true},
		{"a function of constants", tcmp(Eq, ts, ttext("p")), tcmp(Eq, ts, call(lower, ttext("P"))), true},
		{"a conversion to the type that the value has", big, tcmp(Gt, cast(tp, value.IntegerType), tint(100)), true},
		{"a conversion to another type", big, tcmp(Gt, cast(tp, value.BigIntType), tint(100)), false},
		{"the same conversion", cast(ts, value.IntegerType), cast(ts, value.IntegerType), true},
		{"a conversion that is tried and one that is not", cast(ts, value.IntegerType), &Cast{X: ts, To: value.IntegerType, Try: true}, false},
		{"an and with its sides in another order", tand(isP, big), tand(big, isP), true},
		{"a run of ors", tor(isP, tor(big, one)), tor(tor(one, isP), big), true},
		{"a run with one side more", tor(isP, tor(big, one)), tor(isP, big), false},
		{"an and and an or", tand(isP, big), tor(isP, big), false},
		{"is null", &IsNull{X: tp}, &IsNull{X: tp}, true},
		{"is not null and the not of is null", &IsNull{X: tp, Negated: true}, tnot(&IsNull{X: tp}), true},
		{"is null and is not null", &IsNull{X: tp}, &IsNull{X: tp, Negated: true}, false},
		{"is true", &IsBool{X: big, Value: true}, &IsBool{X: big, Value: true}, true},
		{"is not true and the not of is true", &IsBool{X: big, Value: true, Negated: true}, tnot(&IsBool{X: big, Value: true}), true},
		{"is true and is false", &IsBool{X: big, Value: true}, &IsBool{X: big, Value: false}, false},
		{"an in", in(tp, false, tint(1), tint(2)), in(tp, false, tint(1), tint(2)), true},
		{"with its entries in another order", in(tp, false, tint(1), tint(2)), in(tp, false, tint(2), tint(1)), false},
		{"not in and the not of in", in(tp, true, tint(1), tint(2)), tnot(in(tp, false, tint(1), tint(2))), true},
		{"a like", like(ts, "p%", false), like(ts, "p%", false), true},
		{"not like and the not of like", like(ts, "p%", true), tnot(like(ts, "p%", false)), true},
		{"like and ilike", like(ts, "p%", false), &Like{X: ts, Pattern: ttext("p%"), IgnoreCase: true}, false},
		{"a like with an escape and one without", like(ts, "p%", false), &Like{X: ts, Pattern: ttext("p%"), Escape: ttext("!")}, false},
		{"a function", call(lower, ts), call(lower, ts), true},
		{"another function", call(lower, ts), call(length, ts), false},
		{"of another column", call(lower, ts), call(lower, row), false},
		{"a field by its name in any case", &Field{X: row, Name: "Kind", Index: 1}, &Field{X: row, Name: "kind", Index: 1}, true},
		{"another field", &Field{X: row, Name: "kind", Index: 1}, &Field{X: row, Name: "size", Index: 2}, false},
		{"an element", &Element{X: tags, Index: tint(1)}, &Element{X: tags, Index: tint(1)}, true},
		{"another element", &Element{X: tags, Index: tint(1)}, &Element{X: tags, Index: tint(2)}, false},
		{"a slice without an end and one with it", &Slice{X: tags, Begin: tint(1)}, &Slice{X: tags, Begin: tint(1), End: tint(2)}, false},
		{"= any", &EqualsAny{X: ts, List: tags}, &EqualsAny{X: ts, List: tags}, true},
		{"a query inside is itself alone", tcmp(Gt, tp, query), tcmp(Gt, tp, query), true},
		{"and no other", tcmp(Gt, tp, query), tcmp(Gt, tp, &Subquery{Typ: value.IntegerType}), false},
		{"a comparison and a column", big, tp, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Alike(tc.x, tc.y); got != tc.want {
				t.Errorf("Alike = %t, want %t", got, tc.want)
			}
			if got := Alike(tc.y, tc.x); got != tc.want {
				t.Errorf("Alike the other way around = %t, want %t", got, tc.want)
			}
		})
	}
}
