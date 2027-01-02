package value

// This file is DuckDB 2.0.1's rule for bringing two types to one, with two
// exceptions. One is JSON, the type of a column that mixes types. The other side
// then says how the two compare (D-013 in docs/duckdb-differences.md): as text
// beside a string, as numbers beside a number or a BOOLEAN, and as DuckDB does
// beside a date or a time. In DuckDB a string beside a JSON becomes a JSON. The
// other is a HUGEINT compared with a DECIMAL: the two compare as the numbers
// they are (KindNumber), where DuckDB brings both to a DECIMAL. The source
// is LogicalType::TryGetMaxLogicalType and ForceMaxLogicalType in
// src/common/types.cpp, the list in src/function/combine_types_rules.cpp, the
// costs in src/function/cast_rules.cpp and
// BoundComparisonExpression::TryBindComparison. The rule tests hold what
// DuckDB answers for every pair of kinds.
//
// An integer literal has its own type in DuckDB, which also knows the number.
// Here it has the type NumberLiteral gave it. The two agree except where one
// side is a non-negative integer literal and the other is a UHUGEINT that is
// not a literal: DuckDB then compares as UHUGEINT, and these rules as the
// type of the pair (BIGINT, HUGEINT or DOUBLE).
//
// A HUGEINT that DuckDB has as a DOUBLE (Type.DoubleInDuckDB) follows the rules
// of a DOUBLE wherever those give another answer than the rules of a HUGEINT:
//
//   - Mixed with a DECIMAL or a BIGNUM it is a DOUBLE, and it does not mix
//     with a BOOLEAN or order against one.
//   - A text of the input is equal to it as a number, with every digit of both
//     (KindNumber). DuckDB reads the text as a DOUBLE; as a HUGEINT, '0.5' would
//     be 1.
//   - A quoted string beside it is the DOUBLE that it shows (DoubleBeside).
//
// Beside a whole number it stays a HUGEINT, and the result keeps the mark.

// MixType returns the type that values of a and b have where they share one
// place: the arguments of coalesce, the branches of CASE, the entries of a
// list. It reports false when DuckDB refuses the pair ("Cannot mix values of
// type BIGINT and VARCHAR").
//
// A quoted string takes the type of the other side, and so does NULL. A
// VARCHAR that is not a literal mixes with nothing but a string and a JSON,
// which becomes a VARCHAR.
func MixType(a, b Type) (Type, bool) {
	return maxType(a, b, false)
}

// CompareType returns the type both sides of a comparison are cast to before
// they are compared. ordering is true for <, <=, > and >=, and false for =,
// <>, IN, IS DISTINCT FROM and their negations.
//
// The two differ: an ordering needs a pair that MixType accepts, while an
// equality always finds a type, so `n = id` casts the VARCHAR id to the BIGINT
// of n and `n < id` is refused. It reports false for a refused ordering. The
// type is not a promise that the cast exists: CheckCast says that.
func CompareType(a, b Type, ordering bool) (Type, bool) {
	res, ok := maxType(a, b, !ordering)
	if !ok {
		return Type{}, false
	}
	if k, l := a.Kind, b.Kind; k == KindHugeInt && l == KindDecimal || k == KindDecimal && l == KindHugeInt {
		// DuckDB compares the two as DECIMAL(38, scale), which holds no
		// HUGEINT past its digits before the point. But a column of whole
		// numbers is a HUGEINT here where DuckDB reads a DOUBLE (D-011 in
		// docs/duckdb-differences.md), and there no value fails.
		return Type{Kind: KindNumber, Elem: &HugeIntType}, true
	}
	switch res.Kind {
	case KindJSON:
		other := a
		if a.Kind == KindJSON {
			other = b
		}
		switch k := other.Kind; {
		case k == KindBoolean:
			res = Type{Kind: KindNumber, Elem: &BooleanType}
		case isNumeric(k) || k == KindBigNum:
			res = Type{Kind: KindNumber}
		case switchesFromString(k):
			res = other
		case k == KindUUID:
			// DuckDB compares the UUID in quotes with the text of the JSON. That
			// is the same for =, but it sorts every number after the UUID, and
			// this sorts 1 before one that starts with 5.
			res = VarcharType
		}
	case KindDecimal:
		// Wide enough for the digits before the point and after it of both.
		aw, as, aok := decimalDigits(a)
		bw, bs, bok := decimalDigits(b)
		if aok && bok {
			scale := max(as, bs)
			width := min(max(scale+max(aw-as, bw-bs), aw, bw), maxDecimalWidth)
			res = DecimalOf(width, scale)
		}
	case KindVarchar:
		// A string compared with a number or a time is read as one.
		switch {
		case a.DoubleInDuckDB || b.DoubleInDuckDB:
			// DuckDB reads the string as a DOUBLE and rounds the HUGEINT to one.
			// As numbers, both keep their digits.
			res = Type{Kind: KindNumber}
		case switchesFromString(a.Kind):
			res = a
		case switchesFromString(b.Kind):
			res = b
		}
	}
	res.Allowed = nil
	return res, true
}

// DoubleBeside returns the DOUBLE that the quoted string s is beside a value of
// the type t, and false where s takes the type of t, as MixType and CompareType
// say for a quoted string.
//
// It is a DOUBLE beside a HUGEINT that DuckDB has as a DOUBLE, where DuckDB
// reads it as one. A whole number that the HUGEINT holds is none: it keeps
// every digit, as an integer in the query does. Neither is a text that is no
// number, which the conversion to HUGEINT refuses.
func DoubleBeside(s string, t Type) (Value, bool) {
	if t.Kind != KindHugeInt || !t.DoubleInDuckDB {
		return Null, false
	}
	d, how := parseDouble(s)
	if how != converted {
		return Null, false
	}
	if _, how := parseInteger(s, KindHugeInt); how == converted {
		if change, _ := ChangeIn(s, t); change == Unchanged {
			return Null, false
		}
	}
	return d, true
}

func switchesFromString(k Kind) bool {
	switch k {
	case KindBoolean, KindInteger, KindBigInt, KindHugeInt, KindUHugeInt, KindDouble, KindDecimal,
		KindDate, KindTime, KindTimestamp, KindTimestampTZ:
		return true
	}
	return false
}

// maxType is TryGetMaxLogicalType, or ForceMaxLogicalType when force is set:
// that one never fails, and falls back on the type with the higher score.
func maxType(a, b Type, force bool) (Type, bool) {
	a.Allowed, b.Allowed = nil, nil
	if a.Kind == KindDocument || b.Kind == KindDocument {
		// DuckDB reads the other side as JSON, also a text, which then has to hold
		// one. Here a JSON that a query makes stands beside another one or a NULL.
		switch {
		case a.Kind == b.Kind, b.Kind == KindNull:
			return a, true
		case a.Kind == KindNull:
			return b, true
		}
		return Type{}, false
	}
	if res, ok := tryMaxType(a, b, force); ok {
		return res, true
	}
	if !force {
		return Type{}, false
	}
	if typeScore(a.Kind) < typeScore(b.Kind) {
		return b, true
	}
	return a, true
}

func tryMaxType(a, b Type, force bool) (Type, bool) {
	// In DuckDB a JSON wins over a string too.
	if a.Kind == KindJSON || b.Kind == KindJSON {
		for _, k := range [...]Kind{a.Kind, b.Kind} {
			if k == KindVarchar || k == KindStringLiteral {
				return VarcharType, true
			}
		}
		return JSONType, true
	}
	if a.Kind != b.Kind {
		switch {
		case a.Kind == KindNull:
			return normalize(b), true
		case b.Kind == KindNull:
			return normalize(a), true
		case a.Kind == KindStringLiteral:
			return b, true
		case b.Kind == KindStringLiteral:
			return a, true
		}
		return maxUnequal(a, b)
	}
	switch a.Kind {
	case KindStringLiteral:
		return VarcharType, true
	case KindDecimal:
		before := max(a.Width-a.Scale, b.Width-b.Scale)
		scale := max(a.Scale, b.Scale)
		if before+scale > maxDecimalWidth {
			scale = maxDecimalWidth - before
		}
		return DecimalOf(before+scale, scale), true
	case KindHugeInt:
		a.DoubleInDuckDB = a.DoubleInDuckDB || b.DoubleInDuckDB
	case KindNull:
		// A VARCHAR beside a NULL is a VARCHAR in DuckDB, and a JSON beside a NULL
		// is a JSON: the two are a "NULL" there only where each is one.
		a.NullInDuckDB = a.NullInDuckDB && b.NullInDuckDB
	case KindList:
		elem, ok := maxType(*a.Elem, *b.Elem, force)
		return ListOf(elem), ok
	case KindMap:
		key, ok := maxType(*a.Key, *b.Key, force)
		if !ok {
			return Type{}, false
		}
		val, ok := maxType(*a.Elem, *b.Elem, force)
		return MapOf(key, val), ok
	case KindStruct:
		return maxStruct(a, b, force)
	}
	return a, true
}

func normalize(t Type) Type {
	if t.Kind == KindStringLiteral {
		return VarcharType
	}
	return t
}

// maxStruct returns the STRUCT with the fields of both: those of a in their
// order, each joined with the field of b that has its name (pairFields), then
// the fields only b has.
func maxStruct(a, b Type, force bool) (Type, bool) {
	fields := make([]Field, 0, len(a.Fields)+len(b.Fields))
	used := make([]bool, len(b.Fields))
	for i, at := range pairFields(a.Fields, b.Fields) {
		f := a.Fields[i]
		if at >= 0 {
			typ, ok := maxType(f.Type, b.Fields[at].Type, force)
			if !ok {
				return Type{}, false
			}
			f.Type, used[at] = typ, true
		}
		fields = append(fields, f)
	}
	for i, g := range b.Fields {
		if !used[i] {
			fields = append(fields, g)
		}
	}
	return StructOf(fields...), true
}

// maxUnequal joins two types of different kinds, neither of them NULL, JSON
// or a string literal.
func maxUnequal(a, b Type) (Type, bool) {
	for _, pair := range [...][2]Type{{a, b}, {b, a}} {
		if !pair[0].DoubleInDuckDB {
			continue
		}
		// The rules of the DOUBLE that DuckDB has there.
		switch pair[1].Kind {
		case KindDecimal, KindBigNum:
			return DoubleType, true
		case KindBoolean:
			return Type{}, false
		}
	}
	ab, ba := implicitCost(a.Kind, b.Kind), implicitCost(b.Kind, a.Kind)
	switch {
	case ab >= 0 && (ab < ba || ba < 0):
		return widenDecimal(a, b), true
	case ba >= 0:
		return widenDecimal(b, a), true
	}
	if isNumeric(a.Kind) && isNumeric(b.Kind) {
		// A signed and an unsigned integer that do not cast either way. DuckDB
		// orders the pair by its type ids, where INTEGER and BIGINT come before
		// UHUGEINT and UHUGEINT before HUGEINT, and then looks at the first.
		lo, hi := a.Kind, b.Kind
		if hi != KindUHugeInt {
			lo, hi = hi, lo
		}
		switch {
		case hi != KindUHugeInt:
			return Type{}, false
		case lo == KindBigInt:
			return HugeIntType, true
		case lo == KindInteger:
			return BigIntType, true
		case lo == KindHugeInt:
			return DoubleType, true
		}
		return Type{}, false
	}
	if a.Kind == KindBoolean && isIntegerKind(b.Kind) {
		return b, true
	}
	if b.Kind == KindBoolean && isIntegerKind(a.Kind) {
		return a, true
	}
	return Type{}, false
}

func isNumeric(k Kind) bool {
	return isIntegerKind(k) || k == KindDouble || k == KindDecimal
}

// implicitCost is the cost of the cast DuckDB adds without being asked, from
// one scalar kind to another, or -1 when it adds none. The cheaper direction
// decides which of two types the pair becomes.
func implicitCost(from, to Kind) int {
	const bigInt, hugeInt, double, decimal, bigNum, timestamp, timestampTZ = 101, 103, 104, 105, 106, 120, 123
	switch from {
	case KindInteger:
		switch to {
		case KindBigInt:
			return bigInt
		case KindHugeInt:
			return hugeInt
		case KindDouble:
			return double
		case KindDecimal:
			return decimal
		case KindBigNum:
			return bigNum
		}
	case KindBigInt:
		switch to {
		case KindHugeInt:
			return hugeInt
		case KindDouble:
			return double
		case KindDecimal:
			return decimal
		case KindBigNum:
			return bigNum
		}
	case KindHugeInt, KindUHugeInt:
		switch to {
		case KindDouble:
			return double
		case KindDecimal:
			return decimal
		case KindBigNum:
			return bigNum
		}
	case KindDouble:
		if to == KindBigNum {
			return bigNum
		}
	case KindDecimal, KindBigNum:
		if to == KindDouble {
			return double
		}
	case KindDate:
		switch to {
		case KindTimestamp:
			return timestamp
		case KindTimestampTZ:
			return timestampTZ
		}
	case KindTimestamp:
		if to == KindTimestampTZ {
			return timestampTZ
		}
	}
	return -1
}

// widenDecimal returns to, the type from casts to. A DECIMAL grows to hold
// every digit of the integer type beside it.
func widenDecimal(from, to Type) Type {
	if to.Kind != KindDecimal {
		return to
	}
	width, _, ok := decimalDigits(from)
	if ok && width > to.Width-to.Scale {
		return DecimalOf(min(width+to.Scale, maxDecimalWidth), to.Scale)
	}
	return to
}

// decimalDigits is the DECIMAL that holds every value of t: its width and its
// scale. It reports false for a type that is not a whole number or a DECIMAL.
// A HUGEINT gets the widest DECIMAL, which does not hold all of its values.
func decimalDigits(t Type) (width, scale uint8, ok bool) {
	switch t.Kind {
	case KindNull:
		return 0, 0, true
	case KindBoolean:
		return 1, 0, true
	case KindInteger:
		return 10, 0, true
	case KindBigInt:
		return 19, 0, true
	case KindHugeInt, KindUHugeInt:
		return maxDecimalWidth, 0, true
	case KindDecimal:
		return t.Width, t.Scale, true
	}
	return 0, 0, false
}

// typeScore ranks the kinds for an equality between two that do not mix: the
// side with the lower score is cast to the other.
func typeScore(k Kind) int {
	switch k {
	case KindBoolean:
		return 10
	case KindInteger:
		return 16
	case KindBigInt:
		return 18
	case KindUHugeInt:
		return 19
	case KindHugeInt:
		return 20
	case KindDecimal:
		return 21
	case KindDouble:
		return 23
	case KindTime:
		return 50
	case KindDate:
		return 52
	case KindTimestamp, KindTimestampTZ:
		return 55
	case KindVarchar, KindJSON:
		return 77
	case KindUUID:
		return 102
	case KindBigNum:
		return 103
	case KindStruct:
		return 125
	case KindList:
		return 126
	case KindMap:
		return 127
	}
	return 0
}
