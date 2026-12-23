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
//
// It is empty because quern cannot group yet: a function in the table is one
// that the help text lists. Funcs: aggregates adds them all.
var aggregateFuncs = Group{Family: FamilyAggregate}

// aggregates are the functions of the aggregate family. The caller of one
//
//   - binds count(*) as count without an argument, as DuckDB does. Step then
//     gets no arguments, once for each row. No other aggregate binds without an
//     argument, so sum(*) is an error.
//   - calls Step for every row of the group in the order of the input, also
//     where the argument is NULL. The order decides the last digits of a sum of
//     DOUBLE, the order of a list, and which of two equal values min returns.
//   - applies DISTINCT and FILTER itself, by leaving out the call of Step.
//   - calls Result for a group without rows too. It is 0 for count and NULL for
//     the others, also for list.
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
	},
	{
		Name:    "max",
		Usage:   "max(value)",
		Summary: "the largest value",
		Bind:    byType(func(args []value.Type) (*Impl, error) { return bindExtreme("max", 1, args) }),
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
	},
	{
		Name:    "string_agg",
		Usage:   "string_agg(value, separator)",
		Summary: "the values as one text; without a separator, a comma is between them",
		Bind:    byType(bindStringAgg),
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
		return nil, diag.Errorf(diag.UnsupportedSyntax, "sum of a %s is not supported yet", t)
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
// rounding, as DuckDB does for a column.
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
		return nil, diag.Errorf(diag.UnsupportedSyntax, "avg of a DATE is not supported yet: write avg(d::timestamp)")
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
		return &average{sum: sum.Aggregate(), typ: sum.Result}
	}}, nil
}

// average is sum(x)::double / count(x). DuckDB plans avg like that in a query
// without GROUP BY. With one it divides the unscaled sum of a DECIMAL by
// count * 10^scale, so the last digit can differ: the average of 0.1, 0.2 and
// 0.4 is 0.2333333333333333 without a group and 0.23333333333333334 in one.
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
		return nil, diag.Errorf(diag.UnsupportedSyntax, "%s with a number of values is not supported yet", name)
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
		return nil, diag.Errorf(diag.UnsupportedSyntax, "a separator of string_agg that is not a quoted text is not supported yet: write string_agg(v, ', ')")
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
