package value

import (
	"errors"
	"math"
	"math/big"
	"strconv"
	"strings"
)

// This file reads a string as a number, a boolean or a UUID, as DuckDB 2.0.1's
// casts from VARCHAR do. The integer reader follows IntegerCastLoop in
// integer_cast_operator.hpp, the DOUBLE reader TryDoubleCast and the UUID
// reader BaseUUID::FromString.

// outcome is how reading a string went.
type outcome uint8

const (
	// converted: the string is a value of the type.
	converted outcome = iota
	// malformed: DuckDB refuses the string too.
	malformed
	// notYet: DuckDB reads a string of this form and this reader does not.
	notYet
)

// digitRun reads digits at pos. One underscore may stand between two digits.
func digitRun(s string, pos int) (digits string, end int, ok bool) {
	var b strings.Builder
	for pos < len(s) && isDigit(s[pos]) {
		b.WriteByte(s[pos])
		if pos++; pos < len(s) && s[pos] == '_' {
			if pos++; pos == len(s) || !isDigit(s[pos]) {
				return "", pos, false
			}
		}
	}
	return b.String(), pos, true
}

// parseInteger reads a whole number of kind k. It takes spaces around the
// number, a sign, 0x and 0b, a fraction and an exponent, and rounds half away
// from zero: '2.5' is 3 and '15e-1' is 2.
func parseInteger(s string, k Kind) (Value, outcome) {
	s = s[skipSpaces(s, 0):]
	if s == "" {
		return Null, malformed
	}
	negative := s[0] == '-'
	if negative && k == KindUHugeInt && strings.Trim(s[1:], "0") != "" {
		return Null, malformed
	}
	if !negative && len(s) > 1 && s[0] == '0' {
		switch s[1] {
		case 'x', 'X':
			return parseRadix(s[2:], 16, k)
		case 'b', 'B':
			return parseRadix(s[2:], 2, k)
		}
	}
	whole, frac, exponent, ok := decimalParts(s)
	if !ok {
		return Null, malformed
	}
	// DuckDB collects the digits on either side of the point before it looks at
	// the exponent, so they have to fit on their own: in 64 bits for an INTEGER
	// and a BIGINT, where digits after the point that do not fit are dropped,
	// and else in the type itself, where they are an error. The dropped digits
	// still round here: '0.9999999999999999999e18' is 10^18, one less in DuckDB.
	store := k
	if k == KindInteger {
		store = KindBigInt
	}
	if _, ok := integerOf(store, signedDigits(whole, negative)); !ok {
		return Null, malformed
	}
	if _, ok := integerOf(store, signedDigits(frac, false)); !ok && store != KindBigInt && exponent >= 0 {
		return Null, malformed
	}
	whole, frac = movePoint(whole, frac, exponent)
	n := signedDigits(whole, negative)
	if frac != "" && frac[0] >= '5' {
		if negative {
			n.Sub(n, bigOne)
		} else {
			n.Add(n, bigOne)
		}
	}
	if v, ok := integerOf(k, n); ok {
		return v, converted
	}
	return Null, malformed
}

// decimalParts splits the text of a number, without spaces in front, into the
// digits on either side of the point and the exponent. A sign may come first, and
// spaces last. ok is false for any other text, 0x1f and 0b1 included.
func decimalParts(s string) (whole, frac string, exponent int, ok bool) {
	start := 0
	if s != "" && (s[0] == '-' || s[0] == '+') {
		start = 1
	}
	whole, pos, ok := digitRun(s, start)
	if ok && pos < len(s) && s[pos] == '.' {
		frac, pos, ok = digitRun(s, pos+1)
	}
	if !ok || whole+frac == "" {
		return "", "", 0, false
	}
	if pos < len(s) && lower(s[pos]) == 'e' {
		exponent, ok = parseExponent(s[pos+1:])
		return whole, frac, exponent, ok
	}
	return whole, frac, 0, skipSpaces(s, pos) == len(s)
}

// movePoint moves the point between the digits whole and frac by the exponent.
func movePoint(whole, frac string, exponent int) (string, string) {
	if exponent < 0 {
		whole = strings.Repeat("0", max(-exponent-len(whole), 0)) + whole
		return whole[:len(whole)+exponent], whole[len(whole)+exponent:] + frac
	}
	if strings.Trim(whole+frac, "0") == "" {
		// Zero times any power of ten: no digits to move.
		exponent = 0
	}
	frac += strings.Repeat("0", max(exponent-len(frac), 0))
	return whole + frac[:exponent], frac[exponent:]
}

func signedDigits(digits string, negative bool) *big.Int {
	n := new(big.Int)
	if digits != "" {
		n.SetString(digits, 10)
	}
	if negative {
		n.Neg(n)
	}
	return n
}

// parseExponent reads what follows the e: a sign, digits that fit 16 bits, and
// after them a point with no digits, or not, and spaces.
func parseExponent(s string) (int, bool) {
	start := 0
	if s != "" && (s[0] == '-' || s[0] == '+') {
		start = 1
	}
	digits, pos, ok := digitRun(s, start)
	if !ok || digits == "" {
		return 0, false
	}
	if pos < len(s) && s[pos] == '.' {
		pos++
	}
	if skipSpaces(s, pos) != len(s) {
		return 0, false
	}
	n, err := strconv.ParseInt(s[:start]+digits, 10, 16)
	return int(n), err == nil
}

// parseRadix reads the digits after 0x or 0b. Neither takes a sign or spaces.
func parseRadix(s string, base int, k Kind) (Value, outcome) {
	valid := func(c byte) bool {
		if base == 2 {
			return c == '0' || c == '1'
		}
		return isDigit(c) || lower(c) >= 'a' && lower(c) <= 'f'
	}
	var digits strings.Builder
	for pos := 0; pos < len(s); {
		if !valid(s[pos]) {
			return Null, malformed
		}
		digits.WriteByte(s[pos])
		if pos++; pos < len(s) && s[pos] == '_' {
			if pos++; pos == len(s) || !valid(s[pos]) {
				return Null, malformed
			}
		}
	}
	n, ok := new(big.Int).SetString(digits.String(), base)
	if !ok {
		return Null, malformed
	}
	if v, ok := integerOf(k, n); ok {
		return v, converted
	}
	return Null, malformed
}

// parseBigNum reads a whole number of any size: a sign, digits and a point,
// with nothing around them and no exponent. A fraction rounds half away from
// zero.
func parseBigNum(s string) (Value, outcome) {
	negative := strings.HasPrefix(s, "-")
	if negative || strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	whole, frac, _ := strings.Cut(s, ".")
	if whole+frac == "" || !allDigits(whole) || !allDigits(frac) {
		return Null, malformed
	}
	n := signedDigits(whole, false)
	if frac != "" && frac[0] >= '5' {
		n.Add(n, bigOne)
	}
	if negative {
		n.Neg(n)
	}
	return BigNum(n.String()), converted
}

// parseDecimal reads a DECIMAL(width, scale): spaces around it, a sign, digits
// with a point, and an exponent. Digits past the scale round half away from
// zero. It follows DecimalCastOperation in decimal_cast_operators.hpp.
//
// DuckDB counts the digits before the point as they are written, before it
// looks at the exponent: '15e-1' is no DECIMAL(2,1), though 1.5 is one.
func parseDecimal(s string, width, scale uint8) (Value, outcome) {
	s = s[skipSpaces(s, 0):]
	negative := strings.HasPrefix(s, "-")
	if negative || strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	whole, pos, ok := digitRun(s, 0)
	frac := ""
	if ok && pos < len(s) && s[pos] == '.' {
		frac, pos, ok = digitRun(s, pos+1)
	}
	if !ok || whole+frac == "" {
		return Null, malformed
	}
	exponent := 0
	if pos < len(s) && lower(s[pos]) == 'e' {
		if exponent, ok = parseExponent(s[pos+1:]); !ok {
			return Null, malformed
		}
	} else if skipSpaces(s, pos) != len(s) {
		return Null, malformed
	}
	whole = strings.TrimLeft(whole, "0")
	free := int(width) - int(scale) - len(whole)
	if free < 0 {
		return Null, malformed
	}

	// With an exponent, DuckDB keeps the digits after the point that its integer
	// for this width has room for, and leaves out the rest without a rounding.
	keep := int(scale) + 1
	if exponent != 0 {
		keep = decimalRoom(width) - len(whole)
	}
	kept := frac[:min(len(frac), keep)]
	n := signedDigits(whole+kept, false)
	past := max(len(kept)-int(scale), 0)
	n.Mul(n, pow10(max(int(scale)-len(kept), 0)))
	switch {
	case exponent > 0:
		moved := min(exponent, past)
		n = dropDigits(n, past-moved)
		if zeros := exponent - moved; n.Sign() != 0 {
			if zeros > free {
				return Null, malformed
			}
			n.Mul(n, pow10(zeros))
		}
	case exponent < 0:
		n.Quo(n, pow10(past))
		if _, ok := decimalOf(n, width, scale); !ok {
			return Null, malformed
		}
		// More places than a DECIMAL has digits leave nothing.
		n = dropDigits(n, min(-exponent, maxDecimalWidth+1))
	default:
		n = dropDigits(n, past)
	}
	if negative {
		n.Neg(n)
	}
	if v, ok := decimalOf(n, width, scale); ok {
		return v, converted
	}
	return Null, malformed
}

// decimalRoom is how many digits the integer holds in which DuckDB keeps a
// DECIMAL of this width.
func decimalRoom(width uint8) int {
	for _, digits := range [...]int{4, 9, 18} {
		if int(width) <= digits {
			return digits
		}
	}
	return maxDecimalWidth
}

// parseDouble reads a DOUBLE: spaces around it, a sign, digits with a point
// and an exponent, or nan, inf and infinity in any case. A number past the
// range is an infinity, and one too small is zero.
func parseDouble(s string) (Value, outcome) {
	s = s[skipSpaces(s, 0):]
	if s == "" {
		return Null, malformed
	}
	if s[0] == '+' {
		s = s[1:]
	}
	body, sign := s, ""
	if strings.HasPrefix(body, "-") {
		body, sign = body[1:], "-"
	}
	for _, word := range [...]string{"infinity", "inf", "nan"} {
		if len(body) >= len(word) && strings.EqualFold(body[:len(word)], word) {
			if skipSpaces(body, len(word)) != len(body) {
				return Null, malformed
			}
			f := math.Inf(1)
			if word == "nan" {
				f = math.NaN()
			}
			if sign == "-" {
				// -nan keeps its sign: DuckDB prints it back as -nan.
				f = math.Copysign(f, -1)
			}
			return Double(f), converted
		}
	}
	whole, pos, ok := digitRun(body, 0)
	if !ok {
		return Null, malformed
	}
	frac := ""
	if pos < len(body) && body[pos] == '.' {
		if frac, pos, ok = digitRun(body, pos+1); !ok {
			return Null, malformed
		}
	}
	if whole == "" && frac == "" {
		return Null, malformed
	}
	number := sign + whole + "." + frac
	if pos < len(body) && (body[pos] == 'e' || body[pos] == 'E') {
		start := pos + 1
		if start < len(body) && (body[start] == '+' || body[start] == '-') {
			start++
		}
		digits, end, ok := digitRun(body, start)
		if !ok || digits == "" {
			return Null, malformed
		}
		number, pos = number+"e"+body[pos+1:start]+digits, end
	}
	if skipSpaces(body, pos) != len(body) {
		return Null, malformed
	}
	f, err := strconv.ParseFloat(number, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return Null, malformed
	}
	return Double(f), converted
}

// parseBoolean reads true, t, yes, y and 1, or false, f, no, n and 0, in any
// case and with nothing around them.
func parseBoolean(s string) (Value, outcome) {
	switch strings.ToLower(s) {
	case "true", "t", "yes", "y", "1":
		return Boolean(true), converted
	case "false", "f", "no", "n", "0":
		return Boolean(false), converted
	}
	return Null, malformed
}

// parseUUID reads 32 hexadecimal digits. Hyphens may stand anywhere among
// them, and braces around the whole.
func parseUUID(s string) (Value, outcome) {
	if s == "" {
		return Null, malformed
	}
	if s[0] == '{' {
		if len(s) < 2 || s[len(s)-1] != '}' {
			return Null, malformed
		}
		s = s[1 : len(s)-1]
	}
	var hi, lo uint64
	count := 0
	for i := 0; i < len(s); i++ {
		c := lower(s[i])
		if c == '-' {
			continue
		}
		var digit uint64
		switch {
		case isDigit(c):
			digit = uint64(c - '0')
		case c >= 'a' && c <= 'f':
			digit = uint64(c-'a') + 10
		default:
			return Null, malformed
		}
		if count >= 32 {
			return Null, malformed
		}
		if count < 16 {
			hi = hi<<4 | digit
		} else {
			lo = lo<<4 | digit
		}
		count++
	}
	if count != 32 {
		return Null, malformed
	}
	return UUID(hi, lo), converted
}
