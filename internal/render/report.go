package render

import (
	"encoding/json/jsontext"
	"math"
	"strconv"
	"strings"

	"github.com/akira-toriyama/quern/internal/value"
)

// Report is what a writer did to the values that the text does not say. TSV
// fills in only Clipped: its cells are text. It does not count the numbers in
// the JSON of a nested value, which a reader of that cell may round too.
type Report struct {
	// Clipped are the cells that ShortTSV or ShortJSON cut. The two fields
	// below do not count them, because a cut cell is a string.
	Clipped Cells
	// NonFinite are the cells in which JSON has a string in place of a DOUBLE,
	// because it has no number for NaN and the infinities. A reader that
	// compares such a cell with a number gets a wrong answer without an error:
	// jq sorts every string after every number.
	NonFinite Cells
	// Imprecise are the cells with a number that a reader may round, because
	// it has more digits than a 64-bit float keeps: an integer past 2^53, or a
	// fraction that such a float changes. JSON has every digit. A DOUBLE never
	// counts, because it is such a float.
	Imprecise Cells
	// Rounded is the first number in the Imprecise cells that a 64-bit float
	// changes, or nil when it changes none of them.
	Rounded *Rounded
}

// Cells counts cells and says where they are. A cell counts once, however many
// values in it have the property.
type Cells struct {
	Count int
	// Columns names each column that has one, in the order of the table.
	Columns []string
}

// Rounded is a number that a 64-bit float changes.
type Rounded struct {
	Column string
	// Written is the number as JSON has it, and Float what is left of it in a
	// 64-bit float.
	Written, Float string
}

// tally counts the cells of one part of a Report, by column.
type tally []int

func (t tally) cells(columns []value.Field) Cells {
	var c Cells
	for col, n := range t {
		if n > 0 {
			c.Count += n
			c.Columns = append(c.Columns, columns[col].Name)
		}
	}
	return c
}

// numbers is what inspect finds in one cell.
type numbers struct {
	nonFinite, imprecise bool
	// written and float are the first number that a 64-bit float changes.
	written, float string
}

// inspect looks at v and at the values inside it. The keys of a MAP do not
// count: JSON writes them as strings.
func (n *numbers) inspect(v value.Value) {
	switch v.Kind() {
	case value.KindDouble:
		if f := v.Float64(); math.IsNaN(f) || math.IsInf(f, 0) {
			n.nonFinite = true
		}
	case value.KindInteger, value.KindBigInt, value.KindHugeInt, value.KindUHugeInt, value.KindBigNum, value.KindDecimal:
		n.add(v.Text())
	case value.KindJSON:
		dec := jsontext.NewDecoder(strings.NewReader(v.Str()), jsontext.AllowDuplicateNames(true))
		for {
			token, err := dec.ReadToken()
			if err != nil { // the end: a JSON value is always valid JSON
				return
			}
			if token.Kind() == jsontext.KindNumber {
				n.add(token.String())
			}
		}
	case value.KindList, value.KindStruct:
		for _, elem := range v.Elems() {
			n.inspect(elem)
		}
	case value.KindMap:
		for i, elem := range v.Elems() {
			if i%2 == 1 {
				n.inspect(elem)
			}
		}
	}
}

func (n *numbers) add(number string) {
	if !imprecise(number) {
		return
	}
	n.imprecise = true
	if n.written != "" {
		return
	}
	if float := throughFloat(number); significant(float) != significant(number) {
		n.written, n.float = number, float
	}
}

// imprecise reports whether a 64-bit float may lose digits of a number.
//
// Every integer past 2^53 counts, though a float holds some of them: 2^53+2 is
// one. A number with a point or an exponent counts only when the float is
// another number, both in its shortest form and rounded to as many digits as
// number has. So neither the 0.1 nor the 0.10000000000000001 that a program
// writes for the same float counts, and a result such as 0.3333333333333333
// does not either.
func imprecise(number string) bool {
	if !strings.ContainsAny(number, ".eE") {
		const most = "9007199254740992" // 2^53
		digits := strings.TrimPrefix(number, "-")
		return len(digits) > len(most) || (len(digits) == len(most) && digits > most)
	}
	f, _ := strconv.ParseFloat(number, 64) // out of range is an infinity or 0
	digits := significant(number)
	return digits != significant(strconv.FormatFloat(f, 'e', -1, 64)) &&
		digits != significant(strconv.FormatFloat(f, 'e', len(digits)-1, 64))
}

// throughFloat is number after a 64-bit float, in the notation of number.
func throughFloat(number string) string {
	f, _ := strconv.ParseFloat(number, 64) // out of range is an infinity
	switch {
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case strings.ContainsAny(number, "eE"):
		return strconv.FormatFloat(f, 'g', -1, 64)
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// significant is the digits of a number from the first that is not 0 to the
// last that is not 0.
func significant(number string) string {
	if i := strings.IndexAny(number, "eE"); i >= 0 {
		number = number[:i]
	}
	return strings.Trim(strings.Replace(strings.TrimPrefix(number, "-"), ".", "", 1), "0")
}
