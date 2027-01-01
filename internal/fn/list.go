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
		Name:    "list_extract",
		Usage:   "list_extract(list or text, n)",
		Summary: "the element at the place n, as list[n]: 1 is the first, -1 the last, and 0 an error; of a text, a character",
		Bind:    bindListExtract,
		Keeps:   &Keep{Shape: AnElement, Of: []int{0}},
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
		Keeps:   &Keep{Shape: AnElement},
	},
	{
		Name:    "list_max",
		Usage:   "list_max(list)",
		Summary: "the largest element",
		Bind:    foldList("list_max", func(elem value.Type) (*Impl, error) { return bindExtreme("list_max", 1, []value.Type{elem}) }),
		Keeps:   &Keep{Shape: AnElement},
	},
	{
		Name:    "list_sort",
		Usage:   "list_sort(list [, order [, nulls]])",
		Summary: "the list in order: 'asc' or 'desc', and 'nulls last' or 'nulls first'",
		Bind:    bindListSort,
		Keeps:   &Keep{Shape: Elements, Of: []int{0}},
	},
	{
		Name:    "list_distinct",
		Usage:   "list_distinct(list)",
		Summary: "the list without its NULLs, and with each value once, where it is first",
		Bind:    bindListDistinct,
		Keeps:   &Keep{Shape: Elements},
	},
	{
		Name:    "list_filter",
		Usage:   "list_filter(list, lambda x: condition)",
		Summary: "the elements that the condition is true for; lambda x, i: also names the place of the element, from 1",
		Bind:    bindListFilter,
		Lambda:  true,
		Keeps:   &Keep{Shape: Elements, Of: []int{0}},
	},
	{
		Name:    "list_transform",
		Usage:   "list_transform(list, lambda x: value)",
		Summary: "a list of the value for each element, as in lambda x: x.name; NULL for a NULL list, as list_filter",
		Bind:    bindListTransform,
		Lambda:  true,
		Keeps:   &Keep{Shape: ListOf, Of: []int{1}},
	},
	{
		Name:    "array_to_string",
		Usage:   "array_to_string(list, separator)",
		Summary: "the elements as one text with a separator, without the NULLs; NULL for a NULL list",
		Bind:    bindArrayToString,
	},
}}

// eachOf returns the type of the list of a call of f, a function that computes
// its lambdas, the arguments after the list, for each element of it. A NULL
// instead of the list, and a column that is null in every row (D-010 in
// docs/duckdb-differences.md), make the call NULL, as in DuckDB: null is then the
// Impl.
func eachOf(f, want string, args []Operand) (list value.Type, null *Impl, err error) {
	switch list = args[0].Type; list.Kind {
	case value.KindList:
		return list, nil, nil
	case value.KindNull:
		null = &Impl{
			Params: []value.Type{list}, Result: value.NullIn(list), Null: true,
			Each: func(value.Value, ...Body) (value.Value, error) { return value.Null, nil },
		}
		for _, lambda := range args[1:] {
			null.Params = append(null.Params, lambdaType(lambda))
		}
		return list, null, nil
	}
	return list, nil, refuse(f, want, args[:1])
}

// lambdaType is the type of what a lambda computes. A quoted string there is a
// VARCHAR, as in DuckDB.
func lambdaType(lambda Operand) value.Type {
	if lambda.Type.Kind == value.KindStringLiteral {
		return value.VarcharType
	}
	return lambda.Type
}

func bindListFilter(args []Operand) (*Impl, error) {
	const want = "it takes a list and a lambda with a condition for an element, as in list_filter(tags, lambda x: x = 'web')"
	if len(args) != 2 {
		return nil, refuse("list_filter", want, args)
	}
	list, null, err := eachOf("list_filter", want, args)
	if null != nil || err != nil {
		return null, err
	}
	// DuckDB reads what the lambda gives as a BOOLEAN.
	return &Impl{Params: []value.Type{list, value.BooleanType}, Result: list, Each: func(list value.Value, body ...Body) (value.Value, error) {
		if list.IsNull() {
			return value.Null, nil
		}
		kept := []value.Value{}
		for i, elem := range list.Elems() {
			keep, err := body[0](elem, int64(i+1))
			if err != nil {
				return value.Null, err
			}
			if !keep.IsNull() && keep.Bool() {
				kept = append(kept, elem)
			}
		}
		return value.List(kept), nil
	}}, nil
}

func bindListTransform(args []Operand) (*Impl, error) {
	const want = "it takes a list and a lambda with a value for an element, as in list_transform(labels, lambda x: x.name)"
	if len(args) != 2 {
		return nil, refuse("list_transform", want, args)
	}
	list, null, err := eachOf("list_transform", want, args)
	if null != nil || err != nil {
		return null, err
	}
	lambda := lambdaType(args[1])
	return &Impl{Params: []value.Type{list, lambda}, Result: value.ListOf(lambda), Each: func(list value.Value, body ...Body) (value.Value, error) {
		if list.IsNull() {
			return value.Null, nil
		}
		out := make([]value.Value, len(list.Elems()))
		for i, elem := range list.Elems() {
			var err error
			if out[i], err = body[0](elem, int64(i+1)); err != nil {
				return value.Null, err
			}
		}
		return value.List(out), nil
	}}, nil
}

// Comprehension is a list comprehension with a condition whose value DuckDB
// 2.0.1 computes for every element: `[x = i for x, i in sizes if x > 0]`. It is
// in no Table, because no query calls it by a name: the binder binds it to the
// list, the condition and the value, in that order.
//
// It computes the condition and then the value for every element, with the
// place that the element has in the list, and keeps the values of the elements
// that the condition is true for. So a value that fails stops the query, also
// for an element that the condition drops.
//
// That is how DuckDB's parser writes every comprehension with a condition. Its
// optimizer then writes one as list_transform(list_filter(list, …), …), where
// the value of a dropped element is not computed, and the binder binds such a
// comprehension to those two functions. The optimizer leaves the others as they
// are (bind's comprehension lists them; ListComprehensionRewriteRule in
// src/optimizer/rule/list_comprehension_rewrite.cpp).
var Comprehension = &Func{Name: "list comprehension", Lambda: true, Bind: bindComprehension, Keeps: &Keep{Shape: ListOf, Of: []int{2}}}

func bindComprehension(args []Operand) (*Impl, error) {
	const want = "it takes a list after IN, as in [x.name for x in labels if x.n > 1]"
	if len(args) != 3 {
		return nil, refuse("a list comprehension", want, args)
	}
	list, null, err := eachOf("a list comprehension", want, args)
	if null != nil || err != nil {
		return null, err
	}
	result := lambdaType(args[2])
	// DuckDB reads the condition as a BOOLEAN, as list_filter does.
	return &Impl{Params: []value.Type{list, value.BooleanType, result}, Result: value.ListOf(result), Each: func(list value.Value, body ...Body) (value.Value, error) {
		if list.IsNull() {
			return value.Null, nil
		}
		elems := list.Elems()
		keep := make([]bool, len(elems))
		for i, elem := range elems {
			cond, err := body[0](elem, int64(i+1))
			if err != nil {
				return value.Null, err
			}
			keep[i] = !cond.IsNull() && cond.Bool()
		}
		kept := []value.Value{}
		for i, elem := range elems {
			v, err := body[1](elem, int64(i+1))
			if err != nil {
				return value.Null, err
			}
			if keep[i] {
				kept = append(kept, v)
			}
		}
		return value.List(kept), nil
	}}, nil
}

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
		return nil, diag.Errorf(diag.TypeMismatch, "len does not take a column that mixes types: "+want+". json_type tells what a value of the column is")
	default:
		return nil, refuse("len", want, args)
	}
	if null := nullCall(args, impl.Result); null != nil {
		return null, nil
	}
	return impl, nil
}

// bindListExtract takes the element of a list, or the character of a text, at a
// position that the query writes, as list[n] does: from 1, and from the end for
// a negative one. An element outside the list is NULL, and a character outside
// the text is empty. DuckDB 2.0.1 has the same function under the name
// list_element. Its array_extract, which [n] calls, also reads a key of an
// object.
//
// It differs from DuckDB where list[n] does:
//
//   - A 0 that the query writes is the error zero-index (D-005 in
//     docs/duckdb-differences.md). A call that is NULL before any row is read is
//     NULL there, as in DuckDB (nullCall), as split_part and substr are.
//   - A column that mixes types is the error type-mismatch, as it is for len:
//     DuckDB takes a character of its JSON text (D-013). Its [n] takes an
//     element, from 1.
//   - A list or a text that is NULL or empty in every row gives NULL, as [n]
//     does (D-009, D-010). DuckDB takes a character of the JSON text of an
//     object that is empty in every row.
//   - The position is a number that the query writes, as that of [n]. DuckDB
//     also takes one that a row gives.
func bindListExtract(args []Operand) (*Impl, error) {
	const example = "list_extract(tags, 1)"
	if len(args) != 2 {
		return nil, refuse("list_extract", "it takes a list or a text and the position of an element, as in "+example, args)
	}
	list, at := args[0], args[1]
	part, whole := "element", "list"
	var pick func(x value.Value, n int64) (value.Value, error)
	result := value.NullType
	switch list.Type.Kind {
	case value.KindList:
		result, pick = *list.Type.Elem, elementAt
	case value.KindVarchar, value.KindStringLiteral:
		part, whole = "character", "text"
		result, pick = value.VarcharType, characterAt
	case value.KindNull:
	case value.KindJSON:
		err := diag.Errorf(diag.TypeMismatch, "list_extract does not take a column that mixes types: DuckDB takes a character of its JSON text, and [n] takes an element of a list in it, from 1")
		return nil, &Mistake{Err: err, Arg: 0, Call: "$1[$2]"}
	case value.KindStruct:
		err := diag.Errorf(diag.TypeMismatch, "list_extract takes a list or a text, and this is an object: a key of an object is after a dot, as in meta.owner")
		return nil, &Mistake{Err: err, Arg: 0}
	default:
		// No hint, as for x[n]: the character of the text of a number or a date is
		// rarely what a query is after.
		err := diag.Errorf(diag.TypeMismatch, "list_extract takes a list or a text, and this one has the type %s: write it by itself", describe(list.Type))
		return nil, &Mistake{Err: err, Arg: 0}
	}
	switch at.Type.Kind {
	case value.KindNull, value.KindInteger, value.KindBigInt, value.KindStringLiteral:
	default:
		err := diag.Errorf(diag.TypeMismatch, "the position in list_extract is a whole number, and the first %s is 1: this one has the type %s", part, describe(at.Type))
		return nil, &Mistake{Err: err, Arg: 1}
	}
	if list.Type.Kind == value.KindList && at.Type.Kind == value.KindNull && at.Type.NullInDuckDB {
		// DuckDB has the element of a list at the position NULL as a "NULL" too, as
		// it has list[NULL].
		result = value.Type{NullInDuckDB: true}
	}
	if null := nullCall(args, result); null != nil {
		return null, nil
	}
	if at.Const == nil {
		err := diag.Errorf(diag.UnsupportedSyntax, "quern cannot calculate the position of an element in this version: write a number, as in %s", example)
		return nil, &Mistake{Err: err, Arg: 1}
	}
	from := at.Type
	if from.Kind == value.KindStringLiteral {
		from = value.VarcharType
	}
	n, err := value.Cast(*at.Const, from, value.BigIntType, nil)
	if err != nil {
		err := diag.Errorf(diag.Conversion, "%s is no position in a %s: list_extract takes a whole number, and the first %s is 1", quoted(at.Const.Str()), whole, part)
		return nil, &Mistake{Err: err, Arg: 1}
	}
	if n.Int64() == 0 {
		err := diag.Errorf(diag.ZeroIndex, "the position 0 in list_extract is no %s: a %s starts at 1, and -1 is the last %s", part, whole, part)
		return nil, &Mistake{Err: err, Arg: 1, Instead: map[int]string{1: "1"}}
	}
	if pick == nil {
		return nullFor(args, result), nil
	}
	params := []value.Type{list.Type, value.BigIntType}
	if whole == "text" {
		params[0] = value.VarcharType
	}
	return &Impl{Params: params, Result: result, Scalar: strict(func(args []value.Value) (value.Value, error) {
		return pick(args[0], args[1].Int64())
	})}, nil
}

// elementAt returns the element of a list at the position n, which counts from
// 1, or from the end if it is negative. It is NULL outside the list.
func elementAt(list value.Value, n int64) (value.Value, error) {
	elems := list.Elems()
	if n < 0 {
		n += int64(len(elems)) + 1
	}
	if n < 1 || n > int64(len(elems)) {
		return value.Null, nil
	}
	return elems[n-1], nil
}

// characterAt returns the character of a text at the position n, as
// substring(text, n, 1) does. DuckDB stops at a position that a substring
// cannot start at.
func characterAt(text value.Value, n int64) (value.Value, error) {
	if err := checkSubstring("position", n); err != nil {
		return value.Null, err
	}
	return value.Varchar(substring(text.Str(), n, 1)), nil
}

// bindListContains brings the elements and the value to one type as DuckDB does:
// to the type that a list of both would have. Where the elements or the value mix
// types, a text is compared as a text (D-013 in docs/duckdb-differences.md), and a
// number or a boolean only with its own type (D-035). A quoted string is a DOUBLE
// where DuckDB reads it as one (besideDouble).
func bindListContains(args []Operand) (*Impl, error) {
	const want = "write list_contains(list, value)"
	if len(args) != 2 {
		return nil, refuse("list_contains", want, args)
	}
	list, elem := args[0].Type, args[1].Type
	if list.Kind == value.KindList {
		elem = besideDouble(args[1], *list.Elem)
	}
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
		return nil, diag.Errorf(diag.TypeMismatch, "list_contains cannot look for the type %s in a list of %s: look for a value of the type of the elements", describe(elem), list.Elem)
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
		if list.Elem.Kind == value.KindJSON || elem.Kind == value.KindJSON {
			return contains(OfOneType(args[0], args[1], list, elem, common)), nil
		}
		v, err := value.Cast(args[1], elem, common, nil)
		if err != nil {
			return value.Null, err
		}
		elems, err := value.Cast(args[0], list, value.ListOf(common), nil)
		if err != nil {
			return value.Null, err
		}
		return contains(elems, v), nil
	})
	return impl, nil
}

// OfOneType returns the elements of a list that x can be equal to and x itself, as
// values of the type common, where the elements or x are of a column that mixes
// types and the others are numbers or BOOLEANs. listType and xType are the types of
// the two. The elements are those of the type of x, and the NULLs. No other can be
// equal to x, and none stops the query (D-035 in docs/duckdb-differences.md).
// Nothing is compared with an x that is NULL, so every element is NULL then.
func OfOneType(list, x value.Value, listType, xType, common value.Type) (elems, sought value.Value) {
	if list.IsNull() {
		return list, x
	}
	shape := node{typ: xType, val: x}.shape()
	out := []value.Value{}
	for _, e := range list.Elems() {
		n := value.Null
		if !e.IsNull() && !x.IsNull() {
			if (node{typ: *listType.Elem, val: e}).shape() != shape {
				continue
			}
			var err error
			if n, err = value.Cast(e, *listType.Elem, common, nil); err != nil {
				continue
			}
		}
		out = append(out, n)
	}
	sought, err := value.Cast(x, xType, common, nil)
	if err != nil {
		// A text, an array or an object: only NULLs are left to compare with it.
		sought = x
	}
	return value.List(out), sought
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
			return &Impl{Params: []value.Type{value.NullType}, Result: value.NullIn(args[0].Type), Scalar: alwaysNull}, nil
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
		return nil, diag.Errorf(diag.TypeMismatch, "list_sum adds numbers and booleans, and the elements of this list have the type %s. quern cannot convert the elements of a list in this version: %s", elem, diag.Elsewhere)
	}
	return sum, nil
}

func bindListSort(args []Operand) (*Impl, error) {
	const want = "write list_sort(list), or list_sort(list, 'desc', 'nulls first')"
	if len(args) == 0 || len(args) > 3 || args[0].Type.Kind != value.KindList && args[0].Type.Kind != value.KindNull {
		return nil, refuse("list_sort", want, args)
	}
	impl := &Impl{Params: []value.Type{args[0].Type}, Result: args[0].Type}
	for _, a := range args[1:] {
		if !isText(a.Type) {
			return nil, refuse("list_sort", want, args)
		}
		impl.Params = append(impl.Params, value.VarcharType)
	}
	// DuckDB declares a list of the type of the elements, which it knows only from
	// a list that is not a NULL of no type: the call is a "NULL" there if an
	// argument is one (value.Type.NullInDuckDB). DuckDB refuses a list that it has
	// as a JSON or a VARCHAR, which is a NULL without that mark.
	result := args[0].Type
	switch {
	case result.Kind == value.KindNull && !result.NullInDuckDB:
		result = value.NullType
	case slices.ContainsFunc(args, func(a Operand) bool { return a.Type.Kind == value.KindNull && a.Type.NullInDuckDB }):
		result = value.Type{NullInDuckDB: true}
	}
	if null := nullCall(args, result); null != nil {
		return null, nil
	}
	if slices.ContainsFunc(args, func(a Operand) bool { return a.Type.Kind == value.KindNull }) {
		// A list, an order or a place of the NULLs that is NULL in every row: the
		// call is NULL as for a NULL that the query writes (D-010 in
		// docs/duckdb-differences.md).
		return nullFor(args, result), nil
	}
	var desc, nullsFirst bool
	for i, a := range args[1:] {
		what := [...]string{"order", "place of the NULLs"}[i]
		c, err := constantText("list_sort", what, "list_sort(list, 'desc', 'nulls first')", i+1, a)
		if err != nil {
			return nil, err
		}
		switch order := strings.ToUpper(c.Str()); {
		case order == "DEFAULT", order == "ORDER_DEFAULT":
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
	impl.Scalar = strict(func(args []value.Value) (value.Value, error) {
		elems := slices.Clone(args[0].Elems())
		slices.SortStableFunc(elems, func(a, b value.Value) int { return value.Order(a, b, desc, nullsFirst) })
		return value.List(elems), nil
	})
	return impl, nil
}

// bindListDistinct keeps the first of the elements that are the same value, as
// `select distinct` does. The order that DuckDB gives them is that of a hash
// table.
func bindListDistinct(args []Operand) (*Impl, error) {
	if len(args) != 1 || args[0].Type.Kind != value.KindList && args[0].Type.Kind != value.KindNull {
		return nil, refuse("list_distinct", "write list_distinct(list)", args)
	}
	if args[0].Type.Kind == value.KindNull {
		return nullFor(args, value.NullIn(args[0].Type)), nil
	}
	if null := nullCall(args, args[0].Type); null != nil {
		return null, nil
	}
	return &Impl{Params: []value.Type{args[0].Type}, Result: args[0].Type, Scalar: strict(func(args []value.Value) (value.Value, error) {
		seen := map[string]bool{}
		var out []value.Value
		for _, e := range args[0].Elems() {
			if key := string(e.AppendKey(nil)); !e.IsNull() && !seen[key] {
				seen[key] = true
				out = append(out, e)
			}
		}
		return value.List(out), nil
	})}, nil
}

// constantText returns the value of an argument that DuckDB needs as a constant:
// a text or NULL. what says what it is, at is its place among the arguments of
// the call, and example shows the call.
//
// An argument that has a value for each row is no constant (Operand.PerRow), and
// DuckDB stops at it too, whatever it reads: a column, a field of one, a column
// of a query in FROM or a call such as upper(sep). One that is NULL before any
// row is read is NULL, as in DuckDB, also if it reads a column, as left(sep,
// NULL) does. quern computes no other constant here, as upper('-'), which
// DuckDB computes.
func constantText(name, what, example string, at int, a Operand) (value.Value, error) {
	var err *diag.Error
	switch {
	case a.Const != nil:
		return *a.Const, nil
	case a.isNull():
		return value.Null, nil
	case a.PerRow:
		err = diag.Errorf(diag.TypeMismatch, "the %s in %s has to be one string for all the rows, and this one has a value for each row: write it in quotes, as in %s", what, name, example)
	default:
		err = diag.Errorf(diag.UnsupportedSyntax, "quern cannot calculate the %s in %s in this version: write it as one string in the query, as in %s", what, name, example)
	}
	return value.Null, &Mistake{Err: err, Arg: at}
}

// bindArrayToString casts the elements to texts, as DuckDB does with
// arr::varchar[]. The elements of a list that mixes types lose the quotes of JSON
// (D-013 in docs/duckdb-differences.md).
func bindArrayToString(args []Operand) (*Impl, error) {
	const example = "array_to_string(list, ', ')"
	if len(args) != 2 || !isText(args[1].Type) {
		return nil, refuse("array_to_string", "write "+example, args)
	}
	if args[0].isNull() {
		// The text of a list that is NULL, whatever its type, and whatever the
		// separator.
		return nullFor(args, value.VarcharType), nil
	}
	c, err := constantText("array_to_string", "separator", example, 1, args[1])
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
		return nil, diag.Errorf(diag.UnsupportedSyntax, "quern cannot read %s as a list in this version: array_to_string joins the elements of a list, as in array_to_string(tags, ', ')", what)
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
