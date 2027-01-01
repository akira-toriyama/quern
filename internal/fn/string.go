package fn

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

// stringFuncs is the string family: functions that take or return text, such as lower and split_part.
//
// A character is a code point, as in DuckDB: an emoji of several code points
// counts as several.
var stringFuncs = Group{Family: FamilyString, Funcs: []*Func{
	textFunc("lower(text)", "the text in lower case", value.VarcharType, params(textParam),
		func(args []value.Value) (value.Value, error) {
			return value.Varchar(strings.ToLower(args[0].Str())), nil
		}),
	textFunc("upper(text)", "the text in upper case", value.VarcharType, params(textParam),
		func(args []value.Value) (value.Value, error) { return value.Varchar(upper(args[0].Str())), nil }),
	textFunc("trim(text [, characters])", "the text without the spaces, or these characters, at both ends", value.VarcharType, params(textParam).or(textParam),
		trimmer(strings.TrimFunc, strings.Trim)),
	textFunc("ltrim(text [, characters])", "trim at the start only", value.VarcharType, params(textParam).or(textParam),
		trimmer(strings.TrimLeftFunc, strings.TrimLeft)),
	textFunc("rtrim(text [, characters])", "trim at the end only", value.VarcharType, params(textParam).or(textParam),
		trimmer(strings.TrimRightFunc, strings.TrimRight)),
	{
		Name:    "length",
		Usage:   "length(text or list)",
		Summary: "the number of characters of a text, or of elements of a list",
		Bind:    bindLength,
	},
	substringFunc("substring", "the characters from a place on, from 1; a negative start counts from the end"),
	substringFunc("substr", "another name of substring"),
	textFunc("left(text, count)", "the first characters; a negative count leaves out that many at the end", value.VarcharType, params(textParam, countParam), left),
	textFunc("right(text, count)", "the last characters; a negative count leaves out that many at the start", value.VarcharType, params(textParam, countParam), right),
	textFunc("replace(text, part, new)", "the text with every occurrence of a part replaced", value.VarcharType, params(textParam, textParam, textParam), replace),
	noZero(textFunc("split_part(text, separator, n)", "the nth part of the text, from 1; a negative n counts from the end", value.VarcharType, params(textParam, textParam, countParam), splitPart),
		2, 3, "split_part counts from 1, so there is no part 0: 1 is the first part, and -1 the last"),
	{
		Name:    "string_split",
		Usage:   "string_split(text, separator)",
		Summary: "the parts of the text between the separators, as a list",
		Bind:    byType(bindStringSplit),
	},
	textFunc("starts_with(text, prefix)", "whether the text starts with another", value.BooleanType, params(textParam, textParam), textTest(strings.HasPrefix)),
	textFunc("ends_with(text, suffix)", "whether the text ends with another", value.BooleanType, params(textParam, textParam), textTest(strings.HasSuffix)),
	{
		Name:    "contains",
		Usage:   "contains(text, part)",
		Summary: "whether the text has another in it",
		Bind:    bindContains,
	},
	{
		Name:    "concat",
		Usage:   "concat(value, ...)",
		Summary: "the values as one text, without the NULLs; or the lists as one list",
		Bind:    byType(bindConcat),
		Keeps:   &Keep{Shape: Elements},
	},
	{
		Name:    "concat_ws",
		Usage:   "concat_ws(separator, value or list, ...)",
		Summary: "the values and the elements of the lists as one text with a separator, without the NULLs",
		Bind:    byType(bindConcatWS),
	},
}}

func substringFunc(name, summary string) *Func {
	f := textFunc(name+"(text, start [, length])", summary, value.VarcharType, params(textParam, countParam).or(countParam), substringOf)
	// Without a length, a start of 0 gives the whole text, which is what it means
	// to somebody who counts from 0.
	return noZero(f, 1, 3, name+" counts from 1, so with a start of 0 the result has one character less than the length: 1 is the first character, and left(text, length) needs no start")
}

// noZero is f with an error for a 0 that the query writes as the argument at, a
// place that counts from 1 (D-005 in docs/duckdb-differences.md). A call with
// fewer than size arguments may have it. A 0 from the input is as in DuckDB, and
// so is a call that is NULL before any row is read (nullCall).
func noZero(f *Func, at, size int, why string) *Func {
	bind := f.Bind
	f.Bind = func(args []Operand) (*Impl, error) {
		impl, err := bind(args)
		if err == nil && !impl.Null && len(args) >= size && args[at].isZero() {
			return nil, &Mistake{Err: diag.Errorf(diag.ZeroIndex, "%s", why), Arg: at, Instead: map[int]string{at: "1"}}
		}
		return impl, err
	}
	return f
}

// isZero reports whether the query writes the number 0, also as '0'.
func (a Operand) isZero() bool {
	if a.Const == nil || a.Const.IsNull() {
		return false
	}
	from := a.Type
	if from.Kind == value.KindStringLiteral {
		from = value.VarcharType
	}
	n, err := value.Cast(*a.Const, from, value.BigIntType, nil)
	return err == nil && n.Int64() == 0
}

// param is what one parameter of a function of texts takes.
type param uint8

const (
	// textParam takes a text, and a value of a column that mixes types as its
	// text (D-013 in docs/duckdb-differences.md).
	textParam param = iota
	// countParam takes a whole number of 64 bits at most.
	countParam
	// smallCountParam takes a whole number as a query writes it, an INTEGER.
	smallCountParam
)

// typ is the type that an argument is cast to.
func (p param) typ() value.Type {
	switch p {
	case countParam:
		return value.BigIntType
	case smallCountParam:
		return value.IntegerType
	}
	return value.VarcharType
}

// takes reports whether DuckDB passes a value of the type t without a cast that
// the query writes. A NULL fits every parameter.
func (p param) takes(t value.Type) bool {
	switch t.Kind {
	case value.KindNull, value.KindStringLiteral:
		return true
	case value.KindVarchar, value.KindJSON:
		return p == textParam
	case value.KindInteger:
		return p != textParam
	case value.KindBigInt:
		return p == countParam
	}
	return false
}

// signature is the parameters of a function: those of its shortest form, and
// those that a call may add.
type signature struct {
	required, optional []param
}

func params(ps ...param) signature { return signature{required: ps} }

func (s signature) or(ps ...param) signature {
	s.optional = ps
	return s
}

// types returns the types that arguments of the types args are cast to, and
// false if the function does not take them.
func (s signature) types(args []value.Type) ([]value.Type, bool) {
	if len(args) < len(s.required) || len(args) > len(s.required)+len(s.optional) {
		return nil, false
	}
	out := make([]value.Type, len(args))
	for i, t := range args {
		p := s.at(i)
		if !p.takes(t) {
			return nil, false
		}
		out[i] = p.typ()
	}
	return out, true
}

// at returns the parameter i.
func (s signature) at(i int) param {
	if i < len(s.required) {
		return s.required[i]
	}
	return s.optional[i-len(s.required)]
}

// textFunc is a function that is NULL as soon as an argument is (strict). Its name
// is the one in usage.
func textFunc(usage, summary string, result value.Type, sig signature, f func(args []value.Value) (value.Value, error)) *Func {
	name, _, _ := strings.Cut(usage, "(")
	return &Func{Name: name, Usage: usage, Summary: summary, Bind: func(args []Operand) (*Impl, error) {
		types, ok := sig.types(typesOf(args))
		if !ok {
			return nil, sig.mismatch(usage, typesOf(args))
		}
		if null := nullCall(args, result); null != nil {
			return null, nil
		}
		return &Impl{Params: types, Result: result, Scalar: strict(f)}, nil
	}}
}

// mismatch is the error for arguments that the function does not take.
func (s signature) mismatch(usage string, args []value.Type) error {
	name, _, _ := strings.Cut(usage, "(")
	if len(args) == 0 {
		return diag.Errorf(diag.TypeMismatch, "%s needs arguments: write %s", name, usage)
	}
	names, cast := make([]string, len(args)), ""
	for i, t := range args {
		names[i] = describe(t)
		if cast == "" && i < len(s.required)+len(s.optional) && s.at(i) == textParam && !textParam.takes(t) && value.CheckCast(t, value.VarcharType) == nil {
			cast = "; write ::varchar after a value that is not a text"
		}
	}
	return diag.Errorf(diag.TypeMismatch, "%s does not take (%s): write %s%s", name, strings.Join(names, ", "), usage, cast)
}

func textTest(f func(s, part string) bool) func([]value.Value) (value.Value, error) {
	return func(args []value.Value) (value.Value, error) {
		return value.Boolean(f(args[0].Str(), args[1].Str())), nil
	}
}

// upper is strings.ToUpper, except for ß: the Unicode data that Go follows gives
// it no upper case of one character, and DuckDB has ẞ.
func upper(s string) string {
	s = strings.ToUpper(s)
	return strings.ReplaceAll(s, "ß", "ẞ")
}

// trimmer is a trim of spaces, or of the characters in the second argument. As
// in DuckDB, a space is one of the category Zs, so a tab or a newline stays.
func trimmer(spaces func(string, func(rune) bool) string, set func(s, cutset string) string) func([]value.Value) (value.Value, error) {
	return func(args []value.Value) (value.Value, error) {
		s := args[0].Str()
		if len(args) == 2 {
			return value.Varchar(set(s, args[1].Str())), nil
		}
		return value.Varchar(spaces(s, func(r rune) bool { return unicode.Is(unicode.Zs, r) })), nil
	}
}

func bindLength(operands []Operand) (*Impl, error) {
	sig, args := params(textParam), typesOf(operands)
	if len(args) != 1 {
		return nil, sig.mismatch("length(text)", args)
	}
	impl := &Impl{Params: []value.Type{value.VarcharType}, Result: value.BigIntType}
	impl.Scalar = strict(func(args []value.Value) (value.Value, error) {
		return value.BigInt(int64(utf8.RuneCountInString(args[0].Str()))), nil
	})
	switch {
	case args[0].Kind == value.KindList:
		impl.Params[0] = args[0]
		impl.Scalar = strict(func(args []value.Value) (value.Value, error) {
			return value.BigInt(int64(len(args[0].Elems()))), nil
		})
	case args[0].Kind == value.KindJSON:
		// DuckDB counts the characters of the JSON text (D-013 in
		// docs/duckdb-differences.md).
		return nil, diag.Errorf(diag.TypeMismatch, "length does not take a column that mixes types: it counts the characters of a text or the elements of a list. json_type tells what a value of the column is")
	case !textParam.takes(args[0]):
		return nil, sig.mismatch("length(text)", args)
	}
	if null := nullCall(operands, impl.Result); null != nil {
		return null, nil
	}
	return impl, nil
}

// The numbers that DuckDB takes for the start and the length of a substring.
const (
	minSubstring = -1 << 32
	maxSubstring = 1<<32 - 1
)

func checkSubstring(what string, n int64) error {
	if n < minSubstring || n > maxSubstring {
		return diag.Errorf(diag.Conversion, "the %s %d is out of range: it is from %d to %d", what, n, int64(minSubstring), int64(maxSubstring))
	}
	return nil
}

func substringOf(args []value.Value) (value.Value, error) {
	start, length := args[1].Int64(), int64(maxSubstring)
	if len(args) == 3 {
		length = args[2].Int64()
	}
	if err := checkSubstring("start", start); err != nil {
		return value.Null, err
	}
	if err := checkSubstring("length", length); err != nil {
		return value.Null, err
	}
	return value.Varchar(substring(args[0].Str(), start, length)), nil
}

// substring returns length characters from the place start, which counts from 1,
// or from the end if it is negative. Place 0 is in front of the first character,
// so substring(s, 0, 2) has one. A negative length takes the characters in front
// of start.
func substring(s string, start, length int64) string {
	from := start
	switch {
	case start > 0:
		from--
	case start < 0:
		from += int64(utf8.RuneCountInString(s))
	default:
		length--
		if length < 0 {
			return ""
		}
	}
	to := from + length
	if length < 0 {
		from, to = to, from
	}
	return characters(s, from, to)
}

// characters returns the characters from the index from, which counts from 0, up
// to the index to. Either may lie outside the text.
func characters(s string, from, to int64) string {
	from = max(from, 0)
	if to <= from {
		return ""
	}
	s = s[characterOffset(s, from):]
	return s[:characterOffset(s, to-from)]
}

// characterOffset returns the offset in bytes of the character n, which counts
// from 0, and the length of s if it has no such character.
func characterOffset(s string, n int64) int {
	if n >= int64(len(s)) {
		return len(s)
	}
	for i := range s {
		if n == 0 {
			return i
		}
		n--
	}
	return len(s)
}

func left(args []value.Value) (value.Value, error) {
	s, n := args[0].Str(), args[1].Int64()
	if n < 0 {
		n = max(int64(utf8.RuneCountInString(s))+n, 0)
	}
	if err := checkSubstring("count", n); err != nil {
		return value.Null, err
	}
	return value.Varchar(characters(s, 0, n)), nil
}

func right(args []value.Value) (value.Value, error) {
	s, n := args[0].Str(), args[1].Int64()
	size := int64(utf8.RuneCountInString(s))
	from := size - n
	if n < 0 {
		from = -max(n, -size) // the smallest BIGINT has no negation
	}
	return value.Varchar(characters(s, from, size)), nil
}

func replace(args []value.Value) (value.Value, error) {
	s, part := args[0].Str(), args[1].Str()
	if part == "" {
		return value.Varchar(s), nil
	}
	return value.Varchar(strings.ReplaceAll(s, part, args[2].Str())), nil
}

// splitPart gives an empty text for a part that is not there, also for a part 0
// that comes from the input.
func splitPart(args []value.Value) (value.Value, error) {
	parts, n := strings.Split(args[0].Str(), args[1].Str()), args[2].Int64()
	size := int64(len(parts))
	if n < 0 && n >= -size {
		n += size + 1
	}
	if n < 1 || n > size {
		return value.Varchar(""), nil
	}
	return value.Varchar(parts[n-1]), nil
}

// bindStringSplit is not a textFunc: with a NULL for the separator the text is
// one part.
func bindStringSplit(args []value.Type) (*Impl, error) {
	sig := params(textParam, textParam)
	types, ok := sig.types(args)
	if !ok {
		return nil, sig.mismatch("string_split(text, separator)", args)
	}
	return &Impl{Params: types, Result: value.ListOf(value.VarcharType), Scalar: Eager(func(args []value.Value) (value.Value, error) {
		if args[0].IsNull() {
			return value.Null, nil
		}
		parts := []string{args[0].Str()}
		if !args[1].IsNull() {
			parts = strings.Split(args[0].Str(), args[1].Str())
		}
		elems := make([]value.Value, len(parts))
		for i, p := range parts {
			elems[i] = value.Varchar(p)
		}
		return value.List(elems), nil
	})}, nil
}

func bindContains(operands []Operand) (*Impl, error) {
	args := typesOf(operands)
	if len(args) == 2 && (args[0].Kind == value.KindList || args[0].Kind == value.KindMap) {
		if args[0].Kind == value.KindMap {
			return nil, diag.Errorf(diag.UnsupportedSyntax, "quern cannot look in a %s with contains in this version: %s", describe(args[0]), diag.Elsewhere)
		}
		return nil, &Mistake{Name: "list_contains", Err: diag.Errorf(diag.UnsupportedSyntax,
			"quern cannot look in a list with contains in this version: list_contains(list, value) is another way to write it")}
	}
	sig := params(textParam, textParam)
	types, ok := sig.types(args)
	if !ok {
		return nil, sig.mismatch("contains(text, part)", args)
	}
	if null := nullCall(operands, value.BooleanType); null != nil {
		return null, nil
	}
	return &Impl{Params: types, Result: value.BooleanType, Scalar: strict(textTest(strings.Contains))}, nil
}

// bindConcat takes values of any type, each as its text, or else only lists.
func bindConcat(args []value.Type) (*Impl, error) {
	if len(args) == 0 {
		return nil, signature{}.mismatch("concat(value, ...)", args)
	}
	impl := &Impl{Params: make([]value.Type, len(args)), Result: value.VarcharType, Scalar: Eager(concat)}
	// The element of lists that all hold a "NULL" in DuckDB too is one there, as
	// MixType says of two of them. A NULL in place of a list is a list of what it
	// holds: DuckDB joins it to the lists only where it has it as a "NULL".
	elem, lists := value.Type{NullInDuckDB: true}, false
	for _, t := range args {
		lists = lists || t.Kind == value.KindList
	}
	for _, t := range args {
		if !lists {
			break
		}
		switch t.Kind {
		case value.KindNull:
			t = value.ListOf(value.NullIn(t))
		case value.KindList:
		default:
			return nil, diag.Errorf(diag.TypeMismatch, "concat does not join a list and a %s: give it only lists, or write concat_ws(separator, list, value) for a text", describe(t))
		}
		mixed, ok := value.MixType(elem, *t.Elem)
		if !ok {
			return nil, diag.Errorf(diag.TypeMismatch, "concat does not join a list of %s and a list of %s: give it lists of one type", describe(elem), describe(*t.Elem))
		}
		elem = mixed
	}
	if lists {
		impl.Result, impl.Scalar = value.ListOf(elem), Eager(concatLists)
	}
	for i := range impl.Params {
		impl.Params[i] = impl.Result
	}
	return impl, nil
}

func concat(args []value.Value) (value.Value, error) {
	var b strings.Builder
	for _, a := range args {
		if !a.IsNull() {
			b.WriteString(a.Str())
		}
	}
	return value.Varchar(b.String()), nil
}

func concatLists(args []value.Value) (value.Value, error) {
	var elems []value.Value
	for _, a := range args {
		elems = append(elems, a.Elems()...)
	}
	return value.List(elems), nil
}

func bindConcatWS(args []value.Type) (*Impl, error) {
	if len(args) < 2 || !textParam.takes(args[0]) {
		return nil, params(textParam).mismatch("concat_ws(separator, value, ...)", args)
	}
	impl := &Impl{Params: make([]value.Type, len(args)), Result: value.VarcharType, Scalar: Eager(concatWS)}
	for i, t := range args {
		impl.Params[i] = value.VarcharType
		if t.Kind != value.KindList {
			continue
		}
		if t.Elem.Kind == value.KindList {
			return nil, diag.Errorf(diag.TypeMismatch, "concat_ws does not take a list of lists (%s): give it texts and lists of texts", describe(t))
		}
		impl.Params[i] = value.ListOf(value.VarcharType)
	}
	return impl, nil
}

// concatWS leaves out a NULL together with its separator. An empty text keeps
// its separator.
func concatWS(args []value.Value) (value.Value, error) {
	if args[0].IsNull() {
		return value.Null, nil
	}
	var parts []string
	for _, a := range args[1:] {
		switch {
		case a.IsNull():
		case a.Kind() == value.KindList:
			for _, e := range a.Elems() {
				if !e.IsNull() {
					parts = append(parts, e.Str())
				}
			}
		default:
			parts = append(parts, a.Str())
		}
	}
	return value.Varchar(strings.Join(parts, args[0].Str())), nil
}
