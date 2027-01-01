package fn

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/value"
)

func bindNothing([]Operand) (*Impl, error) { return &Impl{Result: value.NullType}, nil }

func TestNewTable_LookupIgnoresCase(t *testing.T) {
	lower := &Func{Name: "lower", Bind: bindNothing}
	table, err := NewTable(Group{Family: FamilyString, Funcs: []*Func{lower}})
	if err != nil {
		t.Fatalf("NewTable: %v", err)
	}
	for _, name := range []string{"lower", "LOWER", "Lower"} {
		got, ok := table.Lookup(name)
		if !ok || got != lower {
			t.Errorf("Lookup(%q) = %v, %v, want the lower function", name, got, ok)
		}
	}
	if got, ok := table.Lookup("upper"); ok {
		t.Errorf("Lookup(%q) found %v, want nothing", "upper", got)
	}
}

func TestNewTable_RejectsBadDeclarations(t *testing.T) {
	cases := []struct {
		name    string
		groups  []Group
		wantErr string
	}{
		{
			name:    "no name",
			groups:  []Group{{Family: FamilyString, Funcs: []*Func{{Bind: bindNothing}}}},
			wantErr: "must be lower case and not empty",
		},
		{
			name:    "upper case name",
			groups:  []Group{{Family: FamilyString, Funcs: []*Func{{Name: "Lower", Bind: bindNothing}}}},
			wantErr: `"Lower"`,
		},
		{
			name:    "no Bind",
			groups:  []Group{{Family: FamilyString, Funcs: []*Func{{Name: "lower"}}}},
			wantErr: "has no Bind",
		},
		{
			name: "same name in two families",
			groups: []Group{
				{Family: FamilyString, Funcs: []*Func{{Name: "len", Bind: bindNothing}}},
				{Family: FamilyList, Funcs: []*Func{{Name: "len", Bind: bindNothing}}},
			},
			wantErr: `"len" is declared twice`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := NewTable(c.groups...)
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("NewTable error = %v, want it to contain %q", err, c.wantErr)
			}
		})
	}
}

// The help text prints the families in this order, so the built-in table must
// keep it.
func TestBuiltins_HasEveryFamilyInOrder(t *testing.T) {
	want := []Family{FamilyUtility, FamilyString, FamilyRegexp, FamilyDateTime, FamilyList, FamilyJSON, FamilyAggregate}
	groups := Builtins().Groups()
	if len(groups) != len(want) {
		t.Fatalf("Builtins has %d groups, want %d", len(groups), len(want))
	}
	for i, g := range groups {
		if g.Family != want[i] {
			t.Errorf("group %d is %q, want %q", i, g.Family, want[i])
		}
	}
}

func TestEager_PassesEveryArgument(t *testing.T) {
	sum := Eager(func(args []value.Value) (value.Value, error) {
		var n int64
		for _, a := range args {
			n += a.Int64()
		}
		return value.BigInt(n), nil
	})
	got, err := sum(Values{value.BigInt(1), value.BigInt(2), value.BigInt(4)})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if got.Int64() != 7 {
		t.Fatalf("result = %d, want 7", got.Int64())
	}
}

// lazyArgs fails on one argument and records which ones were asked for.
type lazyArgs struct {
	n      int
	failAt int
	asked  []int
}

func (a *lazyArgs) Len() int { return a.n }

func (a *lazyArgs) Zone() *value.Zone { return nil }

func (a *lazyArgs) Arg(i int) (value.Value, error) {
	a.asked = append(a.asked, i)
	if i == a.failAt {
		return value.Null, errors.New("division by zero")
	}
	return value.BigInt(int64(i)), nil
}

func TestEager_StopsAtTheFirstFailingArgument(t *testing.T) {
	called := false
	f := Eager(func([]value.Value) (value.Value, error) {
		called = true
		return value.Null, nil
	})
	args := &lazyArgs{n: 3, failAt: 1}
	_, err := f(args)
	if err == nil || err.Error() != "division by zero" {
		t.Fatalf("error = %v, want the argument's error", err)
	}
	if called {
		t.Errorf("the function ran although an argument failed")
	}
	if len(args.asked) != 2 || args.asked[0] != 0 || args.asked[1] != 1 {
		t.Errorf("asked for arguments %v, want [0 1]", args.asked)
	}
}

// The functions that return values of their arguments unchanged, and how
// (Keep). The binder gives the mark of a value of the input to the result of no
// other: every other one makes its result, also of values of the input, as
// list_sum, avg and median do.
func TestKeeps(t *testing.T) {
	want := map[string]Keep{
		"coalesce":       {Shape: Itself},
		"concat":         {Shape: Elements},
		"list_min":       {Shape: AnElement},
		"list_max":       {Shape: AnElement},
		"list_extract":   {Shape: AnElement, Of: []int{0}},
		"list_sort":      {Shape: Elements, Of: []int{0}},
		"list_distinct":  {Shape: Elements},
		"list_filter":    {Shape: Elements, Of: []int{0}},
		"list_transform": {Shape: ListOf, Of: []int{1}},
		"min":            {Shape: Itself},
		"max":            {Shape: Itself},
		"list":           {Shape: ListOf},
		"arg_max":        {Shape: Itself, Of: []int{0}},
		"arg_min":        {Shape: Itself, Of: []int{0}},
		"arg_max_null":   {Shape: Itself, Of: []int{0}},
		"arg_min_null":   {Shape: Itself, Of: []int{0}},
		"any_value":      {Shape: Itself},
		"first":          {Shape: Itself},
		"last":           {Shape: Itself},
	}
	seen := 0
	for _, g := range Builtins().Groups() {
		for _, f := range g.Funcs {
			k, keeps := want[f.Name]
			if keeps {
				seen++
			}
			switch {
			case !keeps && f.Keeps != nil:
				t.Errorf("%s keeps %+v, and makes its result", f.Name, *f.Keeps)
			case keeps && (f.Keeps == nil || f.Keeps.Shape != k.Shape || !slices.Equal(f.Keeps.Of, k.Of)):
				t.Errorf("%s keeps %+v, want %+v", f.Name, f.Keeps, k)
			}
		}
	}
	if seen != len(want) {
		t.Errorf("%d of the %d functions are in the table", seen, len(want))
	}
	// The value of the lambda after the condition.
	if k := Comprehension.Keeps; k == nil || k.Shape != ListOf || !slices.Equal(k.Of, []int{2}) {
		t.Errorf("a list comprehension keeps %+v, want the values of its third argument", k)
	}
}
