package fn

import (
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
		impl.Scalar = func(args Args) (value.Value, error) { return args.Arg(0) }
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
