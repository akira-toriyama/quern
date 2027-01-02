package fn

import (
	"slices"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

// utilityFuncs is the utility family: functions that work on a value of any type, such as coalesce.
var utilityFuncs = Group{Family: FamilyUtility, Funcs: []*Func{
	{
		Name:    "coalesce",
		Usage:   "coalesce(value, ...)",
		Summary: "the first value that is not NULL; of a date and a text that is no date, as coalesce(due, '-'), a text to print: compare and sort coalesce(due::varchar, '-')",
		Bind:    bindCoalesce,
		Keeps:   &Keep{Shape: Itself},
	},
}}

func bindCoalesce(args []Operand) (*Impl, error) {
	if len(args) == 0 {
		return nil, refuse("coalesce", "write coalesce(value, default)", args)
	}
	impl := &Impl{Scalar: coalesce}
	common, err := mixArgs(args)
	switch {
	case datesAsText(args, common, err):
		common, impl.AsWritten = value.VarcharType, true
	case err != nil:
		return nil, err
	}
	common = common.NotWritten()
	for range args {
		impl.Params = append(impl.Params, common)
	}
	// What it returns of a date of the input beside a text is a text that a
	// query only prints and passes on (value.Type.Written). It passes its
	// arguments on, so a result that can be such a text of one of them is one.
	impl.Result = common
	impl.Result.Written = impl.AsWritten
	for _, a := range args {
		impl.Result = impl.Result.WrittenAs(a.Type)
	}
	// DuckDB computes a call whose arguments are all constants before it reads a
	// row, and a function of it then sees a NULL (Impl.Null). A column is no
	// constant, also where it has the type "NULL".
	impl.Null = !slices.ContainsFunc(args, func(a Operand) bool { return !a.isNull() })
	return impl, nil
}

// coalesce asks for one argument after the other, so the ones after the first
// value are not computed, and cannot fail.
func coalesce(args Args) (value.Value, error) {
	for i := range args.Len() {
		v, err := args.Arg(i)
		if err != nil || !v.IsNull() {
			return v, err
		}
	}
	return value.Null, nil
}

// mixArgs returns the type that all of args have together, from the first to
// the last, as DuckDB does. A quoted string beside a HUGEINT that DuckDB has as
// a DOUBLE counts as what it is there (besideDouble).
func mixArgs(args []Operand) (value.Type, error) {
	if at := slices.IndexFunc(args, func(a Operand) bool { return a.Type.DoubleInDuckDB }); at >= 0 {
		beside := slices.Clone(args)
		for i := range beside {
			beside[i].Type = besideDouble(beside[i], args[at].Type)
		}
		args = beside
	}
	common := args[0].Type
	for _, a := range args[1:] {
		mixed, ok := value.MixType(common, a.Type)
		if !ok {
			if common.HoldsDocument() || a.Type.HoldsDocument() {
				return value.Type{}, unmixedDocument(common, a.Type)
			}
			if why := unmixedNested(common, a.Type); why != "" {
				return value.Type{}, diag.Errorf(diag.TypeMismatch, "coalesce cannot mix %s and %s: %s. to_json makes a JSON of any value, and a JSON mixes with another one", describe(common), describe(a.Type), why)
			}
			return value.Type{}, diag.Errorf(diag.TypeMismatch, "coalesce cannot mix %s and %s: convert one of them, for example with ::varchar", describe(common), describe(a.Type))
		}
		common = mixed
	}
	if common.Kind == value.KindStringLiteral {
		common = value.VarcharType
	}
	return common, nil
}

// unmixedDocument is the error for coalesce of values of the types a and b, of
// which one is a JSON that the query made or holds one, and which do not mix.
// DuckDB makes a JSON of the other value in the rows that reach it: of a text
// the JSON that the text holds, which stops at a text that holds none, and of
// any other value the JSON that to_json makes of it, which the binder writes in
// the hint (asJSONs). A column that mixes types is a JSON to DuckDB as well, so
// the message names it apart from the JSON that the query made.
func unmixedDocument(a, b value.Type) error {
	other := b
	if b.Kind == value.KindDocument {
		other = a
	}
	name := func(t value.Type) string {
		if t.Kind == value.KindJSON {
			return "a column that mixes types"
		}
		return describe(t)
	}
	if (a.Kind == value.KindDocument || b.Kind == value.KindDocument) && other.Kind != value.KindVarchar && other.Kind != value.KindStringLiteral {
		return diag.Errorf(diag.UnsupportedSyntax, "quern cannot mix %s and %s in coalesce in this version: DuckDB makes a JSON of the other value there, as to_json does", name(a), name(b))
	}
	return diag.Errorf(diag.UnsupportedSyntax, "quern cannot mix %s and %s in coalesce in this version: DuckDB reads the other value as a JSON there, and stops at a text that holds none. ->> reads a value of a JSON as a text, and to_json makes a JSON of any value", name(a), name(b))
}

// unmixedNested says why values of the types a and b, which have no type
// together, do not mix, where one of them is an object or a list, and is "" for
// any other pair. No cast makes a text of such a value in quern, and a text does
// not mix with it either, so ::varchar is no way out there. A JSON of each is:
// the binder writes the call with to_json around the arguments (asJSONs).
func unmixedNested(a, b value.Type) string {
	switch {
	case (a.Kind == value.KindStruct) != (b.Kind == value.KindStruct):
		return "an object mixes only with another object"
	case (a.Kind == value.KindList) != (b.Kind == value.KindList):
		return "a list mixes only with another list"
	case a.Kind == value.KindStruct:
		return "two objects mix only where each key of both holds values that mix"
	case a.Kind == value.KindList:
		return "two lists mix only where their elements do"
	}
	return ""
}

// besideDouble returns the type of the argument a beside a value of the type
// other: DOUBLE for a quoted string that DuckDB reads as one there
// (value.DoubleBeside), and else its own.
func besideDouble(a Operand, other value.Type) value.Type {
	if a.Type.Kind == value.KindStringLiteral && a.Const != nil {
		if _, ok := value.DoubleBeside(a.Const.Str(), other); ok {
			return value.DoubleType
		}
	}
	return a.Type
}

// datesAsText reports whether the values are texts because a date, a time or a
// UUID of the input stands beside a text that is not one (D-022 in
// docs/duckdb-differences.md). common and mixErr are what mixArgs returned.
func datesAsText(args []Operand, common value.Type, mixErr error) bool {
	dated, texts := false, false
	for _, a := range args {
		switch a.Type.Kind {
		case value.KindDate, value.KindTime, value.KindTimestamp, value.KindTimestampTZ, value.KindUUID:
			if !a.Type.Inferred {
				return false
			}
			dated = true
		case value.KindVarchar:
			texts = true
		case value.KindStringLiteral:
			// Beside a date and a UUID, no text is both.
			texts = texts || mixErr != nil
			if mixErr == nil && a.Const != nil {
				_, err := value.Cast(*a.Const, value.VarcharType, common, nil)
				texts = texts || err != nil
			}
		case value.KindNull:
		default:
			return false
		}
	}
	return dated && texts
}
