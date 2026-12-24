package value

import "strings"

// This file finds the quoted strings that a cast reads as another value than they
// show. DuckDB compares with that value and does not say so. quern stops (D-020 in
// docs/duckdb-differences.md).

// Change is how the value of a cast differs from the string it was read from.
type Change uint8

const (
	// Unchanged: the value is the one that the string shows.
	Unchanged Change = iota
	// Rounded: the string is a number with a fraction and the type holds whole
	// numbers, so '2.5' is 3.
	Rounded
	// ShortYear: the year has less than four digits, so '26-12-16' is in the
	// year 26.
	ShortYear
	// TimeDropped: the string is a date with an offset or with a time that is not
	// midnight, and the type is DATE.
	TimeDropped
)

// ChangeIn returns how the cast of s to the type to changes it, and what to write
// for the value that s shows: for Rounded a number without quotes, and else the
// text of a date. s is a string that the cast reads. Any other is Unchanged.
//
// It is Unchanged too if s has more digits than the type keeps, in a DECIMAL or
// below a microsecond.
func ChangeIn(s string, to Type) (how Change, instead string) {
	switch {
	case isIntegerKind(to.Kind):
		s = strings.Trim(s, " \t\n\v\f\r")
		whole, frac, exponent, ok := decimalParts(s)
		if !ok {
			return Unchanged, ""
		}
		if _, frac = movePoint(whole, frac, exponent); strings.Trim(frac, "0") == "" {
			return Unchanged, ""
		}
		number := strings.ReplaceAll(strings.TrimPrefix(s, "+"), "_", "")
		if exponent != 0 {
			number = strings.TrimSuffix(number, ".")
		}
		return Rounded, number
	case to.Kind == KindDate || to.Kind == KindTimestamp || to.Kind == KindTimestampTZ:
		return changeInDate(s, to.Kind)
	}
	return Unchanged, ""
}

func changeInDate(s string, to Kind) (how Change, instead string) {
	_, end, named, ok := parseDate(s)
	if !ok || named {
		return Unchanged, ""
	}
	start := skipSpaces(s, 0)
	negative := s[start] == '-'
	digits := start
	if negative {
		digits++
	}
	yearEnd := digits
	for isDigit(s[yearEnd]) {
		yearEnd++
	}
	year, rest := s[digits:yearEnd], s[end:]
	if len(year) < 4 {
		how = ShortYear
		century := strings.Repeat("0", 4-len(year))
		if len(year) == 2 && !negative && s[end-1] != ')' {
			// As strptime reads a %y. A year BC is meant as it is written.
			if century = "20"; year >= "69" {
				century = "19"
			}
		}
		year = century + year
	}
	if to == KindDate && skipSpaces(s, end) != len(s) {
		if clock, st, ok := parseAfterDate(s, end); ok && (clock != 0 || st.hasOffset || st.zone != "") {
			rest = ""
			if how == Unchanged {
				how = TimeDropped
			}
		}
	}
	if how == Unchanged {
		return Unchanged, ""
	}
	return how, s[start:digits] + year + s[yearEnd:end] + rest
}
