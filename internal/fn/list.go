package fn

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

// listFuncs is the list family: functions that take or return a list, such as len and list_contains.
var listFuncs = Group{Family: FamilyList, Funcs: []*Func{
	{
		Name:    "len",
		Usage:   "len(list or text)",
		Summary: "the number of elements of a list, or of characters of a text",
		Bind:    bindLen,
	},
	{
		Name:    "list_contains",
		Usage:   "list_contains(list, value)",
		Summary: "whether an element of the list equals the value; NULL for a NULL list",
		Bind:    bindListContains,
	},
	{
		Name:    "list_sum",
		Usage:   "list_sum(list)",
		Summary: "the sum of the elements; NULL if there are none",
		Bind:    foldList("list_sum", bindElementSum),
	},
	{
		Name:    "list_min",
		Usage:   "list_min(list)",
		Summary: "the smallest element",
		Bind:    foldList("list_min", func(elem value.Type) (*Impl, error) { return bindExtreme("list_min", -1, []value.Type{elem}) }),
	},
	{
		Name:    "list_max",
		Usage:   "list_max(list)",
		Summary: "the largest element",
		Bind:    foldList("list_max", func(elem value.Type) (*Impl, error) { return bindExtreme("list_max", 1, []value.Type{elem}) }),
	},
	{
		Name:    "list_sort",
		Usage:   "list_sort(list [, order [, nulls]])",
		Summary: "the list in order: 'asc' or 'desc', and 'nulls last' or 'nulls first'",
		Bind:    bindListSort,
	},
	{
		Name:    "array_to_string",
		Usage:   "array_to_string(list, separator)",
		Summary: "the elements as one text with a separator, without the NULLs; NULL for a NULL list",
		Bind:    bindArrayToString,
	},
}}

func bindLen(args []Operand) (*Impl, error) {
	const want = "it counts the elements of one list or the characters of one text"
	if len(args) != 1 {
		return nil, refuse("len", want, args)
	}
	impl := &Impl{Params: []value.Type{args[0].Type}, Result: value.BigIntType}
	switch args[0].Type.Kind {
	case value.KindList, value.KindNull:
		impl.Scalar = strict(func(args []value.Value) (value.Value, error) {
			return value.BigInt(int64(len(args[0].Elems()))), nil
		})
	case value.KindVarchar, value.KindStringLiteral:
		impl.Params[0] = value.VarcharType
		impl.Scalar = strict(func(args []value.Value) (value.Value, error) {
			return value.BigInt(int64(utf8.RuneCountInString(args[0].Str()))), nil
		})
	case value.KindJSON:
		// DuckDB counts the characters of the JSON text (D-013 in
		// docs/duckdb-differences.md).
		return nil, diag.Errorf(diag.TypeMismatch, "len does not take a column that mixes types: "+want)
	default:
		return nil, refuse("len", want, args)
	}
	return impl, nil
}

// bindListContains brings the elements and the value to one type as DuckDB does:
// to the type that a list of both would have. Where the elements mix types, each
// compares by the type of the value (D-013 in docs/duckdb-differences.md).
func bindListContains(args []Operand) (*Impl, error) {
	const want = "write list_contains(list, value)"
	if len(args) != 2 {
		return nil, refuse("list_contains", want, args)
	}
	list, elem := args[0].Type, args[1].Type
	impl := &Impl{Result: value.BooleanType}
	switch list.Kind {
	case value.KindNull:
		impl.Params = []value.Type{list, elem}
		if elem.Kind == value.KindStringLiteral {
			impl.Params[1] = value.VarcharType
		}
		impl.Scalar = alwaysNull
		return impl, nil
	case value.KindVarchar, value.KindStringLiteral:
		return nil, diag.Errorf(diag.TypeMismatch, "list_contains looks in a list, and this is a text: write text like '%%part%%'")
	case value.KindList:
	default:
		return nil, refuse("list_contains", want, args)
	}
	common, ok := value.MixType(*list.Elem, elem)
	if !ok {
		return nil, diag.Errorf(diag.TypeMismatch, "list_contains cannot look for the type %s in a list of %s", describe(elem), list.Elem)
	}
	if list.Elem.Kind == value.KindJSON || elem.Kind == value.KindJSON {
		if common, ok = value.CompareType(*list.Elem, elem, false); !ok {
			common = value.JSONType
		}
	}
	if common.Kind != value.KindNumber {
		impl.Params = []value.Type{value.ListOf(common), common}
		impl.Scalar = Eager(func(args []value.Value) (value.Value, error) { return contains(args[0], args[1]), nil })
		return impl, nil
	}
	// No plan has the type KindNumber, so the conversion is not a Cast of the
	// binder.
	impl.Params = []value.Type{list, elem}
	impl.Scalar = Eager(func(args []value.Value) (value.Value, error) {
		elems, err := value.Cast(args[0], list, value.ListOf(common), nil)
		if err != nil {
			return value.Null, err
		}
		v, err := value.Cast(args[1], elem, common, nil)
		if err != nil {
			return value.Null, err
		}
		return contains(elems, v), nil
	})
	return impl, nil
}

// contains is list_contains over values of one type. A NULL element equals
// nothing and does not make the result NULL, as it would with `= any(list)`. The
// value NULL does, but not for an empty list.
func contains(list, v value.Value) value.Value {
	switch {
	case list.IsNull():
		return value.Null
	case len(list.Elems()) == 0:
		return value.Boolean(false)
	case v.IsNull():
		return value.Null
	}
	for _, e := range list.Elems() {
		if !e.IsNull() && value.Compare(e, v) == 0 {
			return value.Boolean(true)
		}
	}
	return value.Boolean(false)
}

// strict is Eager for a function that is NULL as soon as an argument is.
func strict(f func(args []value.Value) (value.Value, error)) func(Args) (value.Value, error) {
	return Eager(func(args []value.Value) (value.Value, error) {
		for _, a := range args {
			if a.IsNull() {
				return value.Null, nil
			}
		}
		return f(args)
	})
}

// alwaysNull is a function of a list whose argument has the type "NULL". That is
// NULL, or an object of a column in which no object has a key.
var alwaysNull = Eager(func([]value.Value) (value.Value, error) { return value.Null, nil })

// foldList is the function name, which runs an aggregate over the elements of one
// list. aggregate binds that to the type of an element. The NULL elements are left
// out, and a list without any other gives NULL.
func foldList(name string, aggregate func(elem value.Type) (*Impl, error)) func([]Operand) (*Impl, error) {
	return func(args []Operand) (*Impl, error) {
		switch {
		case len(args) == 1 && args[0].Type.Kind == value.KindNull:
			return &Impl{Params: []value.Type{value.NullType}, Result: value.NullType, Scalar: alwaysNull}, nil
		case len(args) != 1 || args[0].Type.Kind != value.KindList:
			return nil, refuse(name, "write "+name+"(list)", args)
		}
		fold, err := aggregate(*args[0].Type.Elem)
		if err != nil {
			return nil, err
		}
		return &Impl{Params: []value.Type{value.ListOf(fold.Params[0])}, Result: fold.Result, Scalar: strict(func(args []value.Value) (value.Value, error) {
			state := fold.Aggregate()
			for _, e := range args[0].Elems() {
				if err := state.Step([]value.Value{e}); err != nil {
					return value.Null, err
				}
			}
			return state.Result()
		})}, nil
	}
}

func bindElementSum(elem value.Type) (*Impl, error) {
	sum := sumOf("list_sum", elem)
	if sum == nil {
		return nil, diag.Errorf(diag.TypeMismatch, "list_sum adds numbers and booleans, and the elements of this list have the type %s", elem)
	}
	return sum, nil
}

func bindListSort(args []Operand) (*Impl, error) {
	const want = "write list_sort(list), or list_sort(list, 'desc', 'nulls first')"
	if len(args) == 0 || len(args) > 3 || args[0].Type.Kind != value.KindList && args[0].Type.Kind != value.KindNull {
		return nil, refuse("list_sort", want, args)
	}
	impl := &Impl{Params: []value.Type{args[0].Type}, Result: args[0].Type}
	null := args[0].Type.Kind == value.KindNull
	var desc, nullsFirst bool
	for i, a := range args[1:] {
		if !isText(a.Type) {
			return nil, refuse("list_sort", want, args)
		}
		what := [...]string{"order", "place of the NULLs"}[i]
		c, err := constantText("list_sort", what, "list_sort(list, 'desc', 'nulls first')", a)
		if err != nil {
			return nil, err
		}
		impl.Params = append(impl.Params, value.VarcharType)
		null = null || c.IsNull()
		switch order := strings.ToUpper(c.Str()); {
		case c.IsNull(), order == "DEFAULT", order == "ORDER_DEFAULT":
		case i == 0 && (order == "ASC" || order == "ASCENDING"):
		case i == 0 && (order == "DESC" || order == "DESCENDING"):
			desc = true
		case i == 1 && (order == "NULLS LAST" || order == "NULLS_LAST"):
		case i == 1 && (order == "NULLS FIRST" || order == "NULLS_FIRST"):
			nullsFirst = true
		default:
			choice := [...]string{"'asc' or 'desc'", "'nulls first' or 'nulls last'"}[i]
			return nil, diag.Errorf(diag.SQLSyntax, "the %s in list_sort is %s, and not '%s'", what, choice, c.Str())
		}
	}
	if null {
		impl.Result, impl.Scalar = value.NullType, alwaysNull
		return impl, nil
	}
	impl.Scalar = strict(func(args []value.Value) (value.Value, error) {
		elems := slices.Clone(args[0].Elems())
		slices.SortStableFunc(elems, func(a, b value.Value) int { return value.Order(a, b, desc, nullsFirst) })
		return value.List(elems), nil
	})
	return impl, nil
}

// constantText returns the value of an argument that DuckDB needs as a constant:
// a text or NULL. what says what it is, and example shows the call.
func constantText(name, what, example string, a Operand) (value.Value, error) {
	switch {
	case a.Const != nil:
		return *a.Const, nil
	case a.Inferred:
		return value.Null, diag.Errorf(diag.TypeMismatch, "the %s in %s cannot be a column: it has to be a string in the query, as in %s", what, name, example)
	}
	return value.Null, diag.Errorf(diag.UnsupportedSyntax, "the %s in %s has to be one string in the query, as in %s: a calculated one is not supported yet", what, name, example)
}

// bindArrayToString casts the elements to texts, as DuckDB does with
// arr::varchar[]. The elements of a list that mixes types lose the quotes of JSON
// (D-013 in docs/duckdb-differences.md).
func bindArrayToString(args []Operand) (*Impl, error) {
	const example = "array_to_string(list, ', ')"
	if len(args) != 2 || !isText(args[1].Type) {
		return nil, refuse("array_to_string", "write "+example, args)
	}
	c, err := constantText("array_to_string", "separator", example, args[1])
	if err != nil {
		return nil, err
	}
	separator := ","
	if !c.IsNull() { // DuckDB drops a NULL here, and its string_agg then takes a comma
		separator = c.Str()
	}
	impl := &Impl{Params: []value.Type{value.ListOf(value.VarcharType), value.VarcharType}, Result: value.VarcharType}
	switch t := args[0].Type; t.Kind {
	case value.KindList, value.KindNull:
	case value.KindVarchar, value.KindStringLiteral, value.KindJSON:
		// DuckDB reads a text such as '[a, b]' as a list, and fails for any other.
		what := "a text"
		if t.Kind == value.KindJSON {
			what = "a column that mixes types"
		}
		return nil, diag.Errorf(diag.UnsupportedSyntax, "array_to_string joins the elements of a list, and %s in place of one is not supported yet", what)
	default:
		// DuckDB fails only for a value that is not NULL.
		impl.Params[0] = t
		impl.Scalar = Eager(func(vals []value.Value) (value.Value, error) {
			if vals[0].IsNull() {
				return value.Null, nil
			}
			return value.Null, refuse("array_to_string", "write "+example, args)
		})
		return impl, nil
	}
	impl.Scalar = Eager(func(args []value.Value) (value.Value, error) {
		elems := args[0].Elems()
		switch {
		case args[0].IsNull():
			return value.Null, nil
		case len(elems) == 0:
			return value.Varchar(""), nil
		}
		var parts []string
		for _, e := range elems {
			if !e.IsNull() {
				parts = append(parts, e.Str())
			}
		}
		if parts == nil {
			return value.Null, nil
		}
		return value.Varchar(strings.Join(parts, separator)), nil
	})
	return impl, nil
}
