package fn

import (
	"math"
	"math/big"
	"math/bits"
	"strings"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

// aggregateFuncs is the aggregate family: functions that fold the rows of a group into one value, such as count and sum.
var aggregateFuncs = Group{Family: FamilyAggregate, Funcs: aggregates}

// aggregates are the functions of the aggregate family. The caller of one
//
//   - binds count(*) as count without an argument, as DuckDB does. Step then
//     gets no arguments, once for each row. No other aggregate binds without an
//     argument, so sum(*) is an error.
//   - calls Step for every row of the group in the order of the input, or in
//     that of the ORDER BY inside the call (Impl.Reversed), also where the
//     argument is NULL. The order decides the last digits of a sum of DOUBLE,
//     the order of a list, which of two equal values min returns, which of two
//     rows arg_max takes if they are equal in what it orders by, and what
//     any_value, first and last return. A Repeater may take the rows of a value
//     that reads no column with Repeat instead, where DuckDB takes them so.
//   - applies DISTINCT and FILTER itself, by leaving out the call of Step.
//   - calls Result for a group without rows too. It is 0 for count and NULL for
//     the others, also for list and count_if.
var aggregates = []*Func{
	{
		Name:    "count",
		Usage:   "count(*) or count(value)",
		Summary: "the number of rows, or of the values that are not NULL",
		Bind:    byType(bindCount),
	},
	{
		Name:    "sum",
		Usage:   "sum(number)",
		Summary: "the sum of the values; NULL if there are none",
		Bind:    byType(bindSum),
	},
	{
		Name:    "min",
		Usage:   "min(value)",
		Summary: "the smallest value",
		Bind:    byType(func(args []value.Type) (*Impl, error) { return bindExtreme("min", -1, args) }),
		Keeps:   &Keep{Shape: Itself},
	},
	{
		Name:    "max",
		Usage:   "max(value)",
		Summary: "the largest value",
		Bind:    byType(func(args []value.Type) (*Impl, error) { return bindExtreme("max", 1, args) }),
		Keeps:   &Keep{Shape: Itself},
	},
	{
		Name:    "avg",
		Usage:   "avg(number or time)",
		Summary: "the average of the values; NULL if there are none",
		Bind:    byType(bindAvg),
	},
	{
		Name:    "list",
		Usage:   "list(value)",
		Summary: "a list of the values, with the NULLs; NULL if there are no rows",
		Bind:    byType(bindList),
		Keeps:   &Keep{Shape: ListOf},
	},
	{
		Name:    "string_agg",
		Usage:   "string_agg(value, separator)",
		Summary: "the values as one text; without a separator, a comma is between them",
		Bind:    byType(bindStringAgg),
	},
	{
		Name:    "arg_max",
		Usage:   "arg_max(value, order)",
		Summary: "the value in the row with the largest order; skips the rows where one of them is NULL",
		Bind:    byType(func(args []value.Type) (*Impl, error) { return bindArgExtreme("arg_max", 1, false, args) }),
		Keeps:   &Keep{Shape: Itself, Of: []int{0}},
	},
	{
		Name:    "arg_min",
		Usage:   "arg_min(value, order)",
		Summary: "the value in the row with the smallest order; skips the rows where one of them is NULL",
		Bind:    byType(func(args []value.Type) (*Impl, error) { return bindArgExtreme("arg_min", -1, false, args) }),
		Keeps:   &Keep{Shape: Itself, Of: []int{0}},
	},
	{
		Name:    "arg_max_null",
		Usage:   "arg_max_null(value, order)",
		Summary: "the value in the row with the largest order, also if that value is NULL",
		Bind:    byType(func(args []value.Type) (*Impl, error) { return bindArgExtreme("arg_max_null", 1, true, args) }),
		Keeps:   &Keep{Shape: Itself, Of: []int{0}},
	},
	{
		Name:    "arg_min_null",
		Usage:   "arg_min_null(value, order)",
		Summary: "the value in the row with the smallest order, also if that value is NULL",
		Bind:    byType(func(args []value.Type) (*Impl, error) { return bindArgExtreme("arg_min_null", -1, true, args) }),
		Keeps:   &Keep{Shape: Itself, Of: []int{0}},
	},
	{
		Name:    "any_value",
		Usage:   "any_value(value)",
		Summary: "the first value that is not NULL",
		Bind:    byType(bindAnyValue),
		Keeps:   &Keep{Shape: Itself},
	},
	{
		Name:    "first",
		Usage:   "first(value)",
		Summary: "the value in the first row, also if it is NULL",
		Bind:    byType(func(args []value.Type) (*Impl, error) { return bindTaken("first", false, args) }),
		Keeps:   &Keep{Shape: Itself},
	},
	{
		Name:    "last",
		Usage:   "last(value)",
		Summary: "the value in the last row, also if it is NULL; of the rows that order by puts last, the first",
		Bind:    byType(func(args []value.Type) (*Impl, error) { return bindTaken("last", true, args) }),
		Keeps:   &Keep{Shape: Itself},
	},
	{
		Name:    "count_if",
		Usage:   "count_if(condition)",
		Summary: "the number of rows where the condition is true; NULL if it is NULL in all of them",
		Bind:    byType(bindCountIf),
	},
	{
		Name:    "bool_or",
		Usage:   "bool_or(condition)",
		Summary: "whether the condition is true in a row; skips the rows where it is NULL",
		Bind:    byType(func(args []value.Type) (*Impl, error) { return bindBool("bool_or", true, args) }),
	},
	{
		Name:    "bool_and",
		Usage:   "bool_and(condition)",
		Summary: "whether the condition is true in every row; skips the rows where it is NULL",
		Bind:    byType(func(args []value.Type) (*Impl, error) { return bindBool("bool_and", false, args) }),
	},
	{
		Name:    "median",
		Usage:   "median(value)",
		Summary: "the value in the middle; halfway between the two if there are two numbers or times",
		Bind:    byType(bindMedian),
	},
}

// oneArgument returns the type of the only argument of the aggregate name.
func oneArgument(name string, args []value.Type) (value.Type, error) {
	if len(args) != 1 {
		return value.Type{}, diag.Errorf(diag.TypeMismatch, "%s takes one argument, and this call has %d", name, len(args))
	}
	return plainType(args[0]), nil
}

// plainType is the type of an argument that keeps its own: a quoted string is a
// VARCHAR.
func plainType(t value.Type) value.Type {
	if t.Kind == value.KindStringLiteral {
		return value.VarcharType
	}
	return t
}

// refuseNumbers is the error for an argument that sum or avg cannot add. takes
// says what the aggregate name does take.
func refuseNumbers(name, takes string, t value.Type) error {
	switch t.Kind {
	case value.KindJSON:
		return diag.Errorf(diag.TypeMismatch, "%s does not take a column that mixes types: it takes %s. Convert the values first, as in %s(try_cast(v as double))", name, takes, name)
	case value.KindVarchar:
		return diag.Errorf(diag.TypeMismatch, "%s does not take a text: it takes %s. Convert the values first, as in %s(try_cast(v as double))", name, takes, name)
	}
	return diag.Errorf(diag.TypeMismatch, "%s does not take %s: it takes %s", name, t, takes)
}

func bindCount(args []value.Type) (*Impl, error) {
	if len(args) > 1 {
		return nil, diag.Errorf(diag.TypeMismatch, "count takes one argument or *, and this call has %d", len(args))
	}
	impl := &Impl{Result: value.BigIntType, Aggregate: func() Accumulator { return &rowCount{} }}
	for _, t := range args {
		impl.Params = append(impl.Params, plainType(t))
	}
	return impl, nil
}

type rowCount struct{ n int64 }

func (c *rowCount) Step(args []value.Value) error {
	if len(args) == 0 || !args[0].IsNull() {
		c.n++
	}
	return nil
}

func (c *rowCount) Result() (value.Value, error) { return value.BigInt(c.n), nil }

func bindSum(args []value.Type) (*Impl, error) {
	t, err := oneArgument("sum", args)
	if err != nil {
		return nil, err
	}
	if t.Kind == value.KindBigNum {
		return nil, diag.Errorf(diag.UnsupportedSyntax, "quern cannot add up values of the type %s in this version: %s", t, diag.Elsewhere)
	}
	if impl := sumOf("sum", t); impl != nil {
		return impl, nil
	}
	return nil, refuseNumbers("sum", "numbers and booleans", t)
}

// sumOf returns the sum of values of the type t for the aggregate name, or nil
// if they are not numbers.
func sumOf(name string, t value.Type) *Impl {
	impl := &Impl{Params: []value.Type{t}, Result: value.HugeIntType}
	// DuckDB adds a column that it has as a DOUBLE to a DOUBLE.
	impl.Result.DoubleInDuckDB = t.DoubleInDuckDB
	switch t.Kind {
	case value.KindInteger, value.KindBigInt, value.KindHugeInt:
	case value.KindBoolean, value.KindNull:
		impl.Params[0] = value.HugeIntType
	case value.KindDecimal:
		impl.Result = value.DecimalOf(38, t.Scale)
	case value.KindDouble, value.KindUHugeInt:
		impl.Params[0], impl.Result = value.DoubleType, value.DoubleType
		impl.Aggregate = func() Accumulator { return &doubleSum{} }
		return impl
	default:
		return nil
	}
	impl.Aggregate = func() Accumulator { return &wholeSum{name: name, typ: impl.Result} }
	return impl
}

// wholeSum adds whole numbers, or the unscaled numbers of a DECIMAL, in 128
// bits. It stops at the row whose value takes the sum out of that range, even if
// a later one would bring it back, as DuckDB does.
type wholeSum struct {
	int128Sum
	name string
	typ  value.Type
	any  bool
}

func (s *wholeSum) Step(args []value.Value) error {
	if args[0].IsNull() {
		return nil
	}
	s.any = true
	if !s.add(args[0].Int128()) {
		return s.overflow()
	}
	return nil
}

func (s *wholeSum) Result() (value.Value, error) {
	sum := value.HugeInt(s.hi, s.lo)
	switch {
	case !s.any:
		return value.Null, nil
	case s.typ.Kind != value.KindDecimal:
		return sum, nil
	}
	// A DECIMAL ends at 38 digits, which is before the 128 bits do.
	if _, err := value.Cast(sum, value.HugeIntType, value.DecimalOf(38, 0), nil); err != nil {
		return value.Null, s.overflow()
	}
	return value.Decimal(s.hi, s.lo, s.typ.Scale), nil
}

func (s *wholeSum) overflow() error {
	return diag.Errorf(diag.Conversion, "%s cannot add these values: their sum is outside the range of a %s. Add them as DOUBLE, which rounds, as in %s(n::double)", s.name, s.typ, s.name)
}

// int128Sum is a sum in 128 bits: hi*2^64 + lo, two's complement.
type int128Sum struct {
	hi int64
	lo uint64
}

// add adds a number, and reports false if the sum is out of range.
func (s *int128Sum) add(hi int64, lo uint64) bool {
	low, carry := bits.Add64(s.lo, lo, 0)
	high, _ := bits.Add64(uint64(s.hi), uint64(hi), carry) // #nosec G115 -- two's complement reinterpretation
	sum := int64(high)                                     // #nosec G115 -- two's complement reinterpretation
	// Out of range: both numbers have one sign and the sum has the other.
	fits := (s.hi < 0) != (hi < 0) || (sum < 0) == (hi < 0)
	s.hi, s.lo = sum, low
	return fits
}

// doubleSum adds DOUBLE values one after the other without a correction for
// rounding, as DuckDB does for a column. Repeat adds a value times the number of
// its rows, as DuckDB adds a value that reads no column in a query without GROUP
// BY (RepeatedStateValue in
// extension/core_functions/include/core_functions/aggregate/sum_helpers.hpp).
type doubleSum struct {
	sum float64
	any bool
}

func (s *doubleSum) Step(args []value.Value) error {
	if !args[0].IsNull() {
		s.sum += args[0].Float64()
		s.any = true
	}
	return nil
}

func (s *doubleSum) Repeat(args []value.Value, n int64) {
	if !args[0].IsNull() {
		// The conversion rounds the product before the sum, as DuckDB does. Go
		// may otherwise fuse the two into one operation that rounds once.
		s.sum += float64(args[0].Float64() * float64(n))
		s.any = true
	}
}

func (s *doubleSum) Result() (value.Value, error) {
	if !s.any {
		return value.Null, nil
	}
	return value.Double(s.sum), nil
}

func bindAvg(args []value.Type) (*Impl, error) {
	t, err := oneArgument("avg", args)
	if err != nil {
		return nil, err
	}
	switch t.Kind {
	case value.KindBoolean:
		return nil, diag.Errorf(diag.TypeMismatch, "avg does not take BOOLEAN: count the true ones with count(*) filter (where …)")
	case value.KindDate:
		return nil, diag.Errorf(diag.UnsupportedSyntax, "quern cannot average a DATE in this version: write avg(d::timestamp)")
	case value.KindTime, value.KindTimestamp, value.KindTimestampTZ:
		return &Impl{Params: []value.Type{t}, Result: t, Aggregate: func() Accumulator { return &timeAverage{kind: t.Kind} }}, nil
	case value.KindBigNum:
		t = value.DoubleType
	}
	sum := sumOf("avg", t)
	if sum == nil {
		return nil, refuseNumbers("avg", "numbers and times", t)
	}
	return &Impl{Params: sum.Params, Result: value.DoubleType, Aggregate: func() Accumulator {
		acc := sum.Aggregate()
		if _, ok := acc.(Repeater); ok {
			return &repeatedAverage{average{sum: acc, typ: sum.Result}}
		}
		return &average{sum: acc, typ: sum.Result}
	}}, nil
}

// average is sum(x)::double / count(x). DuckDB plans avg like that in a query
// without GROUP BY. With one it divides the unscaled sum of a DECIMAL by
// count * 10^scale, so the last digit can differ: the average of 0.1, 0.2 and
// 0.4 is 0.2333333333333333 without a group and 0.23333333333333334 in one (D-042
// in docs/duckdb-differences.md).
type average struct {
	sum Accumulator
	typ value.Type // of the sum
	n   int64
}

func (a *average) Step(args []value.Value) error {
	if !args[0].IsNull() {
		a.n++
	}
	return a.sum.Step(args)
}

func (a *average) Result() (value.Value, error) {
	sum, err := a.sum.Result()
	if err != nil || sum.IsNull() {
		return value.Null, err
	}
	if sum, err = value.Cast(sum, a.typ, value.DoubleType, nil); err != nil {
		return value.Null, err
	}
	return value.Double(sum.Float64() / float64(a.n)), nil
}

// repeatedAverage is an average whose sum is a Repeater, as that of DOUBLE is.
// It is that sum divided by the count in Repeat as well.
type repeatedAverage struct{ average }

func (a *repeatedAverage) Repeat(args []value.Value, n int64) {
	if !args[0].IsNull() {
		a.n += n
	}
	a.sum.(Repeater).Repeat(args, n)
}

// timeAverage is the average of TIME, TIMESTAMP or TIMESTAMPTZ values, in
// microseconds. An infinity makes the average that infinity, and both make it
// NULL.
type timeAverage struct {
	kind         value.Kind
	sum          int128Sum
	n            int64
	above, below bool // infinity and -infinity were there
}

func (a *timeAverage) Step(args []value.Value) error {
	if args[0].IsNull() {
		return nil
	}
	switch args[0].Int64() {
	case math.MaxInt64:
		a.above = true
	case -math.MaxInt64:
		a.below = true
	default:
		a.n++
		a.sum.add(args[0].Int128()) // 2^64 values of 64 bits fit in 128
	}
	return nil
}

func (a *timeAverage) Result() (value.Value, error) {
	var micros int64
	switch {
	case a.above && a.below, a.n == 0 && !a.above && !a.below:
		return value.Null, nil
	case a.above:
		micros = math.MaxInt64
	case a.below:
		micros = -math.MaxInt64
	default:
		// DuckDB rounds toward zero, and then up if the remainder is more than
		// half of the count. A remainder below zero never is.
		sum := new(big.Int).Lsh(big.NewInt(a.sum.hi), 64)
		sum.Add(sum, new(big.Int).SetUint64(a.sum.lo))
		quotient, rest := sum.QuoRem(sum, big.NewInt(a.n), new(big.Int))
		micros = quotient.Int64()
		if rest.Int64() > a.n/2 {
			micros++
		}
	}
	switch a.kind {
	case value.KindTime:
		return value.Time(micros), nil
	case value.KindTimestamp:
		return value.Timestamp(micros), nil
	}
	return value.TimestampTZ(micros), nil
}

// bindExtreme binds min, for which sign is -1, and max, for which it is 1.
func bindExtreme(name string, sign int, args []value.Type) (*Impl, error) {
	if len(args) == 2 {
		return nil, diag.Errorf(diag.UnsupportedSyntax, "quern cannot keep more than one value with %s in this version: %s", name, diag.Elsewhere)
	}
	t, err := oneArgument(name, args)
	if err != nil {
		return nil, err
	}
	return &Impl{Params: []value.Type{t}, Result: t, Aggregate: func() Accumulator { return &extreme{sign: sign} }}, nil
}

// extreme keeps the first of the smallest or the largest values as it came, so
// that it is printed as the input wrote it (D-006 in
// docs/duckdb-differences.md). value.Compare orders a column that mixes types by
// the type first (D-013).
type extreme struct {
	sign int
	best value.Value
}

func (e *extreme) Step(args []value.Value) error {
	if v := args[0]; !v.IsNull() && (e.best.IsNull() || e.sign*value.Compare(v, e.best) > 0) {
		e.best = v
	}
	return nil
}

func (e *extreme) Result() (value.Value, error) { return e.best, nil }

func bindList(args []value.Type) (*Impl, error) {
	t, err := oneArgument("list", args)
	if err != nil {
		return nil, err
	}
	return &Impl{Params: []value.Type{t}, Result: value.ListOf(t), Aggregate: func() Accumulator { return &collected{} }}, nil
}

type collected struct{ elems []value.Value }

func (c *collected) Step(args []value.Value) error {
	c.elems = append(c.elems, args[0])
	return nil
}

func (c *collected) Result() (value.Value, error) {
	if c.elems == nil {
		return value.Null, nil
	}
	return value.List(c.elems), nil
}

// bindStringAgg takes only a quoted string or NULL as the separator. DuckDB
// needs a constant there, and a type does not say whether the argument is one.
func bindStringAgg(args []value.Type) (*Impl, error) {
	impl := &Impl{Params: []value.Type{value.VarcharType}, Result: value.VarcharType}
	switch len(args) {
	case 1:
		impl.Aggregate = func() Accumulator { return &joined{} }
		return impl, nil
	case 2:
	default:
		return nil, diag.Errorf(diag.TypeMismatch, "string_agg takes a value and a separator, and this call has %d arguments", len(args))
	}
	switch args[1].Kind {
	case value.KindStringLiteral, value.KindNull:
	case value.KindVarchar:
		return nil, diag.Errorf(diag.UnsupportedSyntax, "quern cannot calculate the separator of string_agg in this version: write it as a text in quotes, as in string_agg(v, ', ')")
	default:
		return nil, diag.Errorf(diag.TypeMismatch, "the separator of string_agg has to be a text, not %s: write string_agg(v, ', ')", args[1])
	}
	impl.Params = append(impl.Params, value.VarcharType)
	impl.Aggregate = func() Accumulator { return &joined{} }
	return impl, nil
}

// joined is the text of the values that are not NULL. A separator that is NULL
// makes the result NULL.
type joined struct {
	text strings.Builder
	any  bool
}

func (j *joined) Step(args []value.Value) error {
	separator := ","
	if len(args) == 2 {
		if args[1].IsNull() {
			return nil
		}
		separator = args[1].Str()
	}
	if args[0].IsNull() {
		return nil
	}
	if j.any {
		j.text.WriteString(separator)
	}
	j.text.WriteString(args[0].Str())
	j.any = true
	return nil
}

func (j *joined) Result() (value.Value, error) {
	if !j.any {
		return value.Null, nil
	}
	return value.Varchar(j.text.String()), nil
}

// bindArgExtreme binds arg_min, for which sign is -1, and arg_max, for which it
// is 1. withNull is that of argExtreme.
func bindArgExtreme(name string, sign int, withNull bool, args []value.Type) (*Impl, error) {
	switch {
	case len(args) == 3 && !withNull: // DuckDB has no such form of arg_max_null
		return nil, diag.Errorf(diag.UnsupportedSyntax, "quern cannot keep more than one value with %s in this version: %s", name, diag.Elsewhere)
	case len(args) != 2:
		return nil, diag.Errorf(diag.TypeMismatch, "%s takes two arguments, a value and what to order by, as in %s(id, day), and this call has %d", name, name, len(args))
	}
	of, by := plainType(args[0]), plainType(args[1])
	return &Impl{Params: []value.Type{of, by}, Result: of, Aggregate: func() Accumulator {
		return &argExtreme{sign: sign, withNull: withNull}
	}}, nil
}

// argExtreme keeps the value of the first of the rows with the smallest or the
// largest order. A row whose order is NULL never counts. One whose value is NULL
// counts only if withNull is set: without it, arg_max(ok, day) is the last ok
// that is there, and not that of the last day.
type argExtreme struct {
	sign     int
	withNull bool
	best     value.Value
	order    value.Value // of best, and NULL before the first row that counts
}

func (e *argExtreme) Step(args []value.Value) error {
	v, order := args[0], args[1]
	if order.IsNull() || v.IsNull() && !e.withNull {
		return nil
	}
	if e.order.IsNull() || e.sign*value.Compare(order, e.order) > 0 {
		e.best, e.order = v, order
	}
	return nil
}

func (e *argExtreme) Result() (value.Value, error) { return e.best, nil }

func bindAnyValue(args []value.Type) (*Impl, error) {
	t, err := oneArgument("any_value", args)
	if err != nil {
		return nil, err
	}
	return &Impl{Params: []value.Type{t}, Result: t, Aggregate: func() Accumulator { return &firstValue{} }}, nil
}

type firstValue struct{ v value.Value }

func (f *firstValue) Step(args []value.Value) error {
	if f.v.IsNull() {
		f.v = args[0]
	}
	return nil
}

func (f *firstValue) Result() (value.Value, error) { return f.v, nil }

// bindTaken binds first and last, which take the value of one row as it is, also
// where it is NULL. any_value is first without the NULLs.
//
// DuckDB runs first and last with ORDER BY inside the call as arg_min_null and
// arg_max_null by the keys (RewriteOrderedFirst in
// src/function/aggregate/distributive/first_last_any.cpp of DuckDB 2.0.1): of
// the rows that the keys rank alike, either takes the first one of the input.
// Sorted by the keys, the rows give that one to first. last takes it as the first
// of the rows sorted the other way round (Impl.Reversed). A number ranks all the
// rows alike, so last(x order by 1) is the x of the first row.
func bindTaken(name string, last bool, args []value.Type) (*Impl, error) {
	t, err := oneArgument(name, args)
	if err != nil {
		return nil, err
	}
	impl := &Impl{Params: []value.Type{t}, Result: t, Aggregate: func() Accumulator { return &taken{last: last} }}
	if last {
		impl.Reversed = func() Accumulator { return &taken{} }
	}
	return impl, nil
}

// taken is the value of the first row, or of the last one.
type taken struct {
	last bool
	v    value.Value
	any  bool // a row came
}

func (t *taken) Step(args []value.Value) error {
	if t.last || !t.any {
		t.v, t.any = args[0], true
	}
	return nil
}

func (t *taken) Result() (value.Value, error) { return t.v, nil }

// oneCondition checks the only argument of the aggregate name, which has to be a
// BOOLEAN. DuckDB converts a quoted text to one, and nothing else.
func oneCondition(name string, args []value.Type) error {
	t, err := oneArgument(name, args)
	if err != nil {
		return err
	}
	what, example := t.String(), "v = 'x'"
	switch {
	case t.Kind == value.KindBoolean, t.Kind == value.KindNull, args[0].Kind == value.KindStringLiteral:
		return nil
	case t.Kind == value.KindJSON:
		what = "a column that mixes types"
	case t.Kind == value.KindVarchar:
		what = "a text"
	case sumOf(name, t) != nil:
		example = "n > 0"
	}
	return diag.Errorf(diag.TypeMismatch, "%s does not take %s: it takes a condition, as in %s(%s)", name, what, name, example)
}

func bindCountIf(args []value.Type) (*Impl, error) {
	if err := oneCondition("count_if", args); err != nil {
		return nil, err
	}
	return &Impl{Params: []value.Type{value.BooleanType}, Result: value.HugeIntType, Aggregate: func() Accumulator { return &trueCount{} }}, nil
}

// trueCount is a sum of ones and zeros, so it is NULL where a sum is and count
// is 0.
type trueCount struct {
	n   uint64
	any bool
}

func (c *trueCount) Step(args []value.Value) error {
	if !args[0].IsNull() {
		c.any = true
		if args[0].Bool() {
			c.n++
		}
	}
	return nil
}

func (c *trueCount) Result() (value.Value, error) {
	if !c.any {
		return value.Null, nil
	}
	return value.HugeInt(0, c.n), nil
}

// bindBool binds bool_or, which one true value decides, and bool_and, which one
// false value decides.
func bindBool(name string, decides bool, args []value.Type) (*Impl, error) {
	if err := oneCondition(name, args); err != nil {
		return nil, err
	}
	return &Impl{Params: []value.Type{value.BooleanType}, Result: value.BooleanType, Aggregate: func() Accumulator {
		return &decision{decides: decides}
	}}, nil
}

type decision struct {
	decides bool
	v       value.Value
}

func (d *decision) Step(args []value.Value) error {
	if v := args[0]; !v.IsNull() && (d.v.IsNull() || v.Bool() == d.decides) {
		d.v = v
	}
	return nil
}

func (d *decision) Result() (value.Value, error) { return d.v, nil }
