// Package compare says whether quern gave the result of DuckDB for one query. It
// holds what the tests on DuckDB share, whatever their queries come from: the
// cases of test/parity, the SQL that test/gen makes, and the tests of DuckDB.
//
//	duck, err := db.Run(ctx, query) // test/oracle
//	got := compare.Quern(input, sql)
//	problem := compare.Results(duck, got, compare.EndsInOrderBy(sql))
//
// quern prints a value that the query did not change as the input wrote it, and
// DuckDB prints it in the form of its type. So the type that DuckDB gives the
// column decides how a value is compared: numbers as numbers, dates and times as
// points in time, lists and structs member by member, and everything else as
// text. A key that DuckDB adds to a struct as null may be missing, and the keys
// may be in another order. A string in quern's output that looks like a time does
// not pass for one where DuckDB has a VARCHAR.
//
// It decides nothing about listed differences and about SQL that quern does not
// run yet. The caller knows which result it expects.
package compare

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/akira-toriyama/quern/test/oracle"
)

// Results returns how quern's result differs from DuckDB's, or "". The order of
// the rows counts only if ordered is set.
func Results(duck *oracle.Result, got *Output, ordered bool) string {
	names := make([]string, len(duck.Columns))
	types := make([]*sqlType, len(duck.Columns))
	for i, col := range duck.Columns {
		names[i] = col.Name
		typ, err := parseType(col.Type)
		if err != nil {
			return err.Error()
		}
		types[i] = typ
	}
	if !slices.Equal(names, got.Columns) {
		return fmt.Sprintf("the columns differ: DuckDB has %q, quern has %q", names, got.Columns)
	}
	equal := func(want []jsontext.Value, cells []string) bool {
		for i, v := range want {
			if !cellEqual(types[i], v, cells[i]) {
				return false
			}
		}
		return true
	}
	missing, extra := unmatched(duck.Rows, got.Rows, equal)
	if len(missing)+len(extra) > 0 {
		var b strings.Builder
		b.WriteString("the rows differ:")
		for _, row := range missing {
			fmt.Fprintf(&b, "\n    only DuckDB: %q", Cells(row, duck.Columns))
		}
		for _, row := range extra {
			fmt.Fprintf(&b, "\n    only quern:  %q", row)
		}
		return b.String()
	}
	if ordered {
		for i, row := range duck.Rows {
			if !equal(row, got.Rows[i]) {
				return fmt.Sprintf("the order of the rows differs, from row %d on", i+1)
			}
		}
	}
	return ""
}

// unmatched pairs every row of want with an equal row of got and returns the
// rows that are left over.
func unmatched(want [][]jsontext.Value, got [][]string, equal func([]jsontext.Value, []string) bool) (missing [][]jsontext.Value, extra [][]string) {
	extra = slices.Clone(got)
	for _, row := range want {
		at := slices.IndexFunc(extra, func(cells []string) bool { return equal(row, cells) })
		if at < 0 {
			missing = append(missing, row)
			continue
		}
		extra = slices.Delete(extra, at, at+1)
	}
	return missing, extra
}

// cellEqual reports whether a cell of quern's TSV is the value v of DuckDB,
// which has the type t.
func cellEqual(t *sqlType, v jsontext.Value, cell string) bool {
	if v.Kind() == jsontext.KindNull || cell == null {
		// DuckDB prints the null of JSON as it prints a NULL, and quern tells the
		// two apart. A case that has to tell them apart tests the value with IS
		// NULL.
		return v.Kind() == jsontext.KindNull && (cell == null || t.name == "JSON" && cell == "null")
	}
	switch t.name {
	case "LIST", "STRUCT", "MAP", "JSON":
		parsed := jsontext.Value(cell)
		return parsed.IsValid(jsontext.AllowDuplicateNames(true)) && jsonEqual(t, v, parsed)
	default:
		return scalarEqual(t, cellText(v), unescape.Replace(cell))
	}
}

// jsonEqual reports whether a, a JSON value of DuckDB, and b, one of quern, are
// equal as values of the type t. quern prints a nested value as the input wrote
// it (D-006), so two things do not count: how a number is written, and in a
// STRUCT the order of the members and those that DuckDB has as null and quern
// does not have. The members of any other object have to be in the same order.
func jsonEqual(t *sqlType, a, b jsontext.Value) bool {
	switch t.name {
	case "LIST", "STRUCT", "MAP", "JSON":
	default:
		// DuckDB writes a number that JSON readers may round, such as a
		// HUGEINT, as a string.
		if a.Kind() != b.Kind() && (!t.isNumber() || a.Kind() != jsontext.KindString || b.Kind() != jsontext.KindNumber) {
			return false
		}
		return a.Kind() == jsontext.KindNull || scalarEqual(t, cellText(a), cellText(b))
	}
	if a.Kind() != b.Kind() {
		return false
	}
	switch a.Kind() {
	case jsontext.KindBeginArray, jsontext.KindBeginObject:
		as, bs := elements(a), elements(b)
		if t.name == "STRUCT" {
			return structEqual(t, as, bs)
		}
		if len(as) != len(bs) {
			return false
		}
		for i := range as {
			if as[i].name != bs[i].name || !jsonEqual(t.member(i), as[i].value, bs[i].value) {
				return false
			}
		}
		return true
	case jsontext.KindNumber:
		return numbersEqual(string(a), string(b)) || !isWhole(string(a)) && doublesEqual(string(a), string(b))
	default:
		return cellText(a) == cellText(b)
	}
}

// structEqual compares the members of a STRUCT. as are those of DuckDB, which
// writes every field of the type t, in the order of the type.
func structEqual(t *sqlType, as, bs []element) bool {
	rest := slices.Clone(bs)
	for i, a := range as {
		at := slices.IndexFunc(rest, func(b element) bool { return a.name == b.name })
		switch {
		case at < 0:
			if a.value.Kind() != jsontext.KindNull {
				return false
			}
		case !jsonEqual(t.member(i), a.value, rest[at].value):
			return false
		default:
			rest = slices.Delete(rest, at, at+1)
		}
	}
	return len(rest) == 0
}

// element is a member of a JSON object, or an element of an array with no name.
type element struct {
	name  string
	value jsontext.Value
}

// elements returns what a JSON array or object holds, in order. v is valid JSON.
func elements(v jsontext.Value) []element {
	dec := jsontext.NewDecoder(strings.NewReader(string(v)), jsontext.AllowDuplicateNames(true))
	open, _ := dec.ReadToken()
	isObject := open.Kind() == jsontext.KindBeginObject
	var out []element
	for dec.PeekKind() != jsontext.KindEndObject && dec.PeekKind() != jsontext.KindEndArray {
		var e element
		if isObject {
			name, _ := dec.ReadToken()
			e.name = name.String()
		}
		member, _ := dec.ReadValue()
		e.value = member.Clone()
		out = append(out, e)
	}
	return out
}

// scalarEqual compares the text of two values of the type t.
func scalarEqual(t *sqlType, a, b string) bool {
	switch {
	case a == b:
		return true
	case t.isNumber() && (!isJSONNumber(a) || !isJSONNumber(b)):
		return false
	case t.name == "DOUBLE" || t.name == "FLOAT":
		return doublesEqual(a, b)
	case t.isNumber():
		return numbersEqual(a, b)
	case t.name == "UUID":
		return strings.EqualFold(a, b)
	}
	layouts := timeLayouts[t.name]
	x, okX := parseTime(layouts, a)
	y, okY := parseTime(layouts, b)
	return okX && okY && x.Equal(y)
}

// isJSONNumber reports whether s is spelled as a number of JSON. The parsers of
// Go also take spellings that quern must not print, such as 3/2 and 1_000.
func isJSONNumber(s string) bool {
	v := jsontext.Value(s)
	return v.Kind() == jsontext.KindNumber && v.IsValid()
}

// isWhole reports whether a number is written without a point and an exponent.
// Inside a JSON, DuckDB keeps the digits of such a number and writes any other
// one as a DOUBLE.
func isWhole(number string) bool { return !strings.ContainsAny(number, ".eE") }

func doublesEqual(a, b string) bool {
	x, errX := strconv.ParseFloat(a, 64)
	y, errY := strconv.ParseFloat(b, 64)
	return errX == nil && errY == nil && x == y
}

func numbersEqual(a, b string) bool {
	x, okX := new(big.Rat).SetString(a)
	y, okY := new(big.Rat).SetString(b)
	return okX && okY && x.Cmp(y) == 0
}

// timeLayouts are the ISO 8601 spellings of each kind of time, for time.Parse,
// which also takes a fraction after the seconds. DuckDB infers the types from
// more spellings than these (docs/duckdb-2.0.1.md, "Which type a string gets").
// A case that uses another one fails until its layout is added here. The offset
// with seconds is that of a zone before it had a standard time: Asia/Tokyo is at
// +09:18:59 until 1888.
var timeLayouts = map[string][]string{
	"DATE":      {"2006-1-2"},
	"TIME":      {"15:04:05", "15:04"},
	"TIMESTAMP": {"2006-1-2 15:04:05", "2006-1-2T15:04:05"},
	"TIMESTAMP WITH TIME ZONE": {
		"2006-1-2 15:04:05Z07:00", "2006-1-2T15:04:05Z07:00", "2006-1-2 15:04Z07:00", "2006-1-2T15:04Z07:00",
		"2006-1-2 15:04:05-07", "2006-1-2T15:04:05-07", "2006-1-2T15:04:05-0700", "2006-1-2 15:04:05Z07:00:00",
	},
}

// A year at the start of a time, and the mark that DuckDB puts after the day of
// a year before 1.
var (
	leadingYear = regexp.MustCompile(`^(-?)(\d{4,})-`)
	beforeYear1 = " (BC)"
)

// parseTime reads s with one of the layouts. time.Parse knows only years of four
// digits, so the year is read apart: it can have more digits, and a year before 1
// is 0044-03-13 (BC) in DuckDB and -0043-03-13 in quern, which counts the year
// before the year 1 as 0.
func parseTime(layouts []string, s string) (time.Time, bool) {
	year, hasYear := 0, false
	if m := leadingYear.FindStringSubmatch(s); m != nil {
		n, err := strconv.Atoi(m[2])
		if err != nil {
			return time.Time{}, false
		}
		year, hasYear = n, true
		if m[1] != "" {
			year = -year
		}
		// 2000 has every day that a year can have.
		s = "2000-" + s[len(m[0]):]
		if day, rest, ok := strings.Cut(s, beforeYear1); ok {
			year, s = 1-year, day+rest
		}
	}
	for _, layout := range layouts {
		t, err := time.Parse(layout, s)
		switch {
		case err != nil:
		case !hasYear:
			return t, true
		default:
			return time.Date(year, t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), t.Location()), true
		}
	}
	return time.Time{}, false
}

// sqlType is a type as DuckDB's DESCRIBE prints it.
type sqlType struct {
	// name is LIST for T[] and T[3], STRUCT or MAP, and otherwise the name
	// without its parameters, such as DECIMAL.
	name string
	// members are the element of a LIST, the value of a MAP or the fields of a
	// STRUCT.
	members []*sqlType
}

// member returns the type of element i of a value of type t. Inside a JSON,
// everything is a JSON.
func (t *sqlType) member(i int) *sqlType {
	switch {
	case t.name == "JSON":
		return t
	case t.name == "STRUCT" && i < len(t.members):
		return t.members[i]
	default:
		return t.members[0]
	}
}

func (t *sqlType) isNumber() bool {
	switch t.name {
	case "TINYINT", "SMALLINT", "INTEGER", "BIGINT", "HUGEINT",
		"UTINYINT", "USMALLINT", "UINTEGER", "UBIGINT", "UHUGEINT",
		"BIGNUM", "DECIMAL", "FLOAT", "DOUBLE":
		return true
	}
	return false
}

func parseType(text string) (*sqlType, error) {
	p := &typeParser{text: text}
	t := p.typ()
	if p.failed || p.at != len(text) {
		return nil, fmt.Errorf("cannot read the DuckDB type %q", text)
	}
	return t, nil
}

type typeParser struct {
	text   string
	at     int
	failed bool
}

// take consumes s if the text goes on with it.
func (p *typeParser) take(s string) bool {
	if !strings.HasPrefix(p.text[p.at:], s) {
		return false
	}
	p.at += len(s)
	return true
}

func (p *typeParser) expect(s string) {
	if !p.take(s) {
		p.failed = true
	}
}

// until consumes the text up to the first of stops, or to the end.
func (p *typeParser) until(stops string) string {
	rest := p.text[p.at:]
	end := strings.IndexAny(rest, stops)
	if end < 0 {
		end = len(rest)
	}
	p.at += end
	return rest[:end]
}

func (p *typeParser) typ() *sqlType {
	t := &sqlType{}
	switch {
	case p.take(`"NULL"`):
		t.name = "NULL"
	case p.take("STRUCT("):
		t.name = "STRUCT"
		for !p.failed {
			p.name()
			p.expect(" ")
			t.members = append(t.members, p.typ())
			if !p.take(", ") {
				break
			}
		}
		p.expect(")")
	case p.take("MAP("):
		t.name = "MAP"
		p.typ()
		p.expect(", ")
		t.members = []*sqlType{p.typ()}
		p.expect(")")
	default:
		t.name = p.until("([,)")
		if p.take("(") {
			p.until(")")
			p.expect(")")
		}
		if t.name == "" {
			p.failed = true
		}
	}
	for !p.failed && p.take("[") {
		p.until("]")
		p.expect("]")
		t = &sqlType{name: "LIST", members: []*sqlType{t}}
	}
	return t
}

// name consumes the name of a STRUCT field, which is in quotes unless it is a
// plain word.
func (p *typeParser) name() {
	if !p.take(`"`) {
		p.until(" ")
		return
	}
	for !p.failed {
		p.until(`"`)
		p.expect(`"`)
		if !p.take(`"`) {
			return
		}
	}
}

// EndsInOrderBy reports whether the query itself has an ORDER BY. One inside
// parentheses orders a subquery or the input of a function.
func EndsInOrderBy(sql string) bool {
	var outer strings.Builder
	depth := 0
	quote := rune(0)
	for _, r := range sql {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '\'' || r == '"':
			quote = r
			outer.WriteString(" ? ")
		case r == '(':
			depth++
		case r == ')':
			depth--
			outer.WriteString(" ? ")
		case depth == 0:
			outer.WriteRune(r)
		}
	}
	words := strings.Fields(strings.ToLower(outer.String()))
	for i := 1; i < len(words); i++ {
		if words[i-1] == "order" && words[i] == "by" {
			return true
		}
	}
	return false
}

// ResultText is a result of DuckDB in the form of TableText.
func ResultText(res *oracle.Result) string {
	columns := make([]string, len(res.Columns))
	for i, col := range res.Columns {
		columns[i] = col.Name
	}
	rows := make([][]string, len(res.Rows))
	for i, row := range res.Rows {
		rows[i] = Cells(row, res.Columns)
	}
	return TableText(columns, rows)
}

// TypedText is a result of DuckDB for a report: the message of an error, or the
// columns with their types and then the rows as JSON.
func TypedText(res *oracle.Result) string {
	if res.Err != "" {
		return res.Err
	}
	var b strings.Builder
	for i, col := range res.Columns {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(col.Name + " " + col.Type)
	}
	b.WriteByte('\n')
	for _, row := range res.Rows {
		// The values came from a JSON decoder, so they can be written as JSON.
		line, _ := json.Marshal(row)
		fmt.Fprintf(&b, "%s\n", line)
	}
	if len(res.Rows) == 0 {
		b.WriteString("(no rows)\n")
	}
	return b.String()
}
