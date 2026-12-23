package load

import (
	"bytes"
	"fmt"
	"io"
	"strings"

	"github.com/akira-toriyama/quern/internal/diag"
)

// valuesColumn is the name of the one column of rows that are not objects.
const valuesColumn = "json"

// cell is the value that a row has in a column, as the text that the scanner
// kept. A row that is not an object is one cell in the column whole.
type cell struct {
	col  int
	text string
}

const whole = -1

// sheet is rows as they were read: only the cells that a row has, so a log with
// ten thousand different keys takes no more room than its values.
type sheet struct {
	names []string
	index map[string]int
	// kept says for each column whether its values are kept, and size how many
	// bytes they have.
	kept []bool
	size []int64
	rows [][]cell
	// block is where the cells of the next rows go.
	block []cell
	// others is the number of rows that are neither an object nor null.
	others int
}

// column returns the number of the column called name, which is probably the
// one after the column guess.
func (sh *sheet) column(name []byte, guess int, keep func(string) bool) int {
	if guess < len(sh.names) && sh.names[guess] == string(name) {
		return guess
	}
	col, ok := sh.index[string(name)]
	if !ok {
		col = len(sh.names)
		if sh.index == nil {
			sh.index = map[string]int{}
		}
		sh.index[string(name)] = col
		sh.names = append(sh.names, string(name))
		sh.kept = append(sh.kept, keep(string(name)))
		sh.size = append(sh.size, 0)
	}
	return col
}

func (sh *sheet) add(cells []cell) {
	const blockSize = 4096
	if cap(sh.block)-len(sh.block) < len(cells) {
		sh.block = make([]cell, 0, max(blockSize, len(cells)))
	}
	from := len(sh.block)
	sh.block = append(sh.block, cells...)
	sh.rows = append(sh.rows, sh.block[from:len(sh.block):len(sh.block)])
}

// level is what the objects at one step of Options.Place hold. Every spelling
// of a name has a level of its own, because which one is meant is only known at
// the end of the input.
type level struct {
	names  []string
	below  map[string]*level
	filled bool // a value here is neither null nor an object without keys
	null   bool // a value here is null
	array  bool // a value here is an array of rows
	sheet  sheet
}

func (l *level) child(name []byte) *level {
	next, ok := l.below[string(name)]
	if !ok {
		next = &level{}
		if l.below == nil {
			l.below = map[string]*level{}
		}
		l.below[string(name)] = next
		l.names = append(l.names, string(name))
	}
	return next
}

// reader finds the rows in what the scanner reads.
type reader struct {
	*scanner
	opts Options
	// all says that every value is kept: for a query that uses every column,
	// and for one that uses the column json, which can turn out to be the rows
	// themselves.
	all bool

	root level
	// here and depth are the step of Options.Place that is being read. sheet and
	// cells are the row that is being read, and next the column after the last.
	here  *level
	depth int
	sheet *sheet
	cells []cell
	next  int
	// bare says that the last row is the word NaN or Infinity itself.
	bare bool

	order order

	// The callbacks of the scanner, as fields for the reason of scanner.nested.
	onRow, onCell, onStep, onElement func(level int) error
}

func newReader(r io.Reader, opts Options, limit int64) *reader {
	rd := &reader{scanner: newScanner(r, limit), opts: opts}
	rd.all = opts.Columns == nil || opts.uses(valuesColumn)
	rd.onRow, rd.onCell, rd.onStep = rd.element, rd.cell, rd.step
	rd.onElement = func(level int) error { return rd.readRow(&rd.here.sheet, level+1) }
	return rd
}

func (rd *reader) keep(name string) bool { return rd.all || rd.opts.uses(name) }

var byteOrderMark = []byte("\ufeff")

// readAll reads the input to its end.
func (rd *reader) readAll() error {
	switch start := rd.ahead(len(byteOrderMark)); {
	case bytes.Equal(start, byteOrderMark):
		rd.pos += len(byteOrderMark)
		rd.lineStart = rd.offset()
	case bytes.HasPrefix(start, []byte{0xFF, 0xFE}), bytes.HasPrefix(start, []byte{0xFE, 0xFF}):
		return diag.Errorf(diag.InputParse, "quern reads UTF-8, and the input is UTF-16").
			WithHint("convert the input first: iconv -f utf-16 -t utf-8")
	}
	for {
		c := rd.outerSpace()
		if c < 0 {
			if rd.err != io.EOF {
				return rd.tooLarge(rd.ended())
			}
			return rd.order.finish(rd.alone)
		}
		rd.order.begin(rd.line)
		if err := rd.top(c); err != nil {
			return rd.tooLarge(err)
		}
	}
}

// top reads a value that no array or object is around, which begins with c.
func (rd *reader) top(c int) error {
	o := &rd.order
	if c == '[' {
		from := len(rd.root.sheet.rows)
		if err := rd.array(0, rd.onRow); err != nil {
			return err
		}
		o.arrays = append(o.arrays, span{from, len(rd.root.sheet.rows)})
		o.end(rd.line, '[')
		return nil
	}
	if c == int(byteOrderMark[0]) && bytes.HasPrefix(rd.ahead(len(byteOrderMark)), byteOrderMark) {
		return rd.unexpected(wantValue)
	}
	starts := c == '{' || c == '"' || c == '-' || isDigit(c) || rd.startsWord()
	if !starts {
		if rd.line == o.lastBracket {
			return rd.fault(rd.offset(), "expected a new value or the end of the input")
		}
		return rd.notJSON(o.values == 1)
	}
	if err := rd.row(0); err != nil {
		return err
	}
	if rd.bare && rd.peek() >= 0 {
		// DuckDB 2.0.1 reads it only as the last byte of the input.
		return rd.bareWord()
	}
	o.end(rd.line, rd.last)
	return nil
}

// element reads one element of a level 0 array.
func (rd *reader) element(above int) error {
	if err := rd.row(above); err != nil {
		return err
	}
	if rd.bare && rd.alone == nil {
		rd.alone = rd.bareWord()
	}
	return nil
}

// bareWord returns the error for the last row, which is NaN or Infinity.
func (rd *reader) bareWord() error {
	return diag.Errorf(diag.InputParse, "quern cannot read NaN or Infinity as a row of its own, as DuckDB cannot: row %d is one, at line %d", rd.rows, rd.line).
		WithHint("put null in its place, or put the number in an object")
}

// startsWord reports whether a word that is a value is next.
func (rd *reader) startsWord() bool {
	word := rd.ahead(len("infinity") + 1)
	n := 0
	for n < len(word) && isLetter(int(word[n])) {
		n++
	}
	switch text := string(word[:n]); strings.ToLower(text) {
	case "nan", "inf", "infinity":
		return true
	default:
		return text == "true" || text == "false" || text == "null" || n == len(word) && n > 0 && cutWord(text)
	}
}

// row reads one row, an element of a level 0 array or a value of its own. above
// is the level around it, 0.
func (rd *reader) row(above int) error {
	rd.inRow = true
	first := rd.peek()
	if first != '{' {
		rd.order.mixed = true
	}
	if len(rd.opts.Place) == 0 {
		if err := rd.readRow(&rd.root.sheet, above+1); err != nil {
			return err
		}
	} else {
		rd.here, rd.depth = &rd.root, 0
		if err := rd.descend(above + 1); err != nil {
			return err
		}
	}
	rd.bare = rd.last == 'N' && isLetter(first)
	rd.inRow, rd.level = false, 0
	rd.rows++
	return nil
}

// readRow reads one row of sh.
func (rd *reader) readRow(sh *sheet, at int) error {
	rd.origin = at - 1
	defer func() { rd.origin = 0 }()
	rd.sheet, rd.cells, rd.next = sh, rd.cells[:0], 0
	if rd.peek() == '{' {
		if err := rd.object(at, rd.onCell); err != nil {
			return err
		}
		rd.last = '{'
		sh.add(rd.cells)
		return nil
	}
	sh.others++ // before the value, because tooLarge asks for it
	if rd.all {
		rd.to = toKept
	}
	err := rd.value(at)
	rd.to = nowhere
	if err == nil {
		err = rd.checkSize()
	}
	if err != nil {
		return err
	}
	c := cell{col: whole, text: rd.kept.take()}
	if rd.last == 'n' {
		c.text = "null"
		sh.others--
	}
	rd.cells = append(rd.cells, c)
	sh.add(rd.cells)
	return nil
}

// cell reads the value of one key of a row.
func (rd *reader) cell(at int) error {
	sh := rd.sheet
	col := sh.column(rd.key, rd.next, rd.keep)
	rd.next = col + 1
	if !sh.kept[col] {
		return rd.value(at + 1)
	}
	rd.to = toKept
	before := rd.kept.size
	err := rd.value(at + 1)
	rd.to = nowhere
	sh.size[col] += rd.kept.size - before
	if err != nil {
		return err
	}
	rd.cells = append(rd.cells, cell{col: col, text: rd.kept.take()})
	return rd.checkSize()
}

func (rd *reader) checkSize() error {
	if rd.kept.full() {
		return errTooLarge
	}
	return nil
}

// tooLarge puts what the reader knows into errTooLarge, and returns any other
// error as it is.
func (rd *reader) tooLarge(err error) error {
	if err != errTooLarge {
		return err
	}
	sh := rd.sheet
	largest, name := int64(0), valuesColumn
	if sh.others == 0 || !rd.all { // or else the rows are the one column json, and the query uses it
		for col, size := range sh.size {
			if size > largest {
				largest, name = size, sh.names[col]
			}
		}
	}
	if largest == 0 {
		largest = rd.kept.size
	}
	name = sqlName(name)
	return diag.Errorf(diag.InputTooLarge, "quern cannot keep more than %s of values, and the columns that the query uses hold more: it stopped at row %d, and %d%% of that is %s",
		sizeText(rd.kept.limit), len(sh.rows)+1, largest*100/rd.kept.size, name).
		WithHint(fmt.Sprintf("leave out %s, filter the input before the pipe, or use DuckDB", name))
}

func sizeText(n int64) string {
	const gb = 1_000_000_000
	if n%gb == 0 {
		return fmt.Sprintf("%d GB", n/gb)
	}
	return fmt.Sprintf("%d bytes", n)
}

// descend reads a value on the way to the rows, at the step rd.here of the
// place.
func (rd *reader) descend(at int) error {
	here, depth := rd.here, rd.depth
	c := rd.peek()
	if depth < len(rd.opts.Place) {
		if c == '{' {
			keys := len(here.names)
			err := rd.object(at, rd.onStep)
			here.filled = here.filled || len(here.names) > keys
			rd.last = '{'
			return err
		}
		err := rd.value(at)
		if rd.last == 'n' {
			here.null = true
		} else {
			here.filled = true
		}
		return err
	}
	if c == '[' {
		here.array = true
		err := rd.array(at, rd.onElement)
		rd.last = '['
		return err
	}
	err := rd.readRow(&here.sheet, at)
	if err == nil && rd.last == 'n' {
		here.sheet.rows = here.sheet.rows[:len(here.sheet.rows)-1]
		here.null = true
	}
	return err
}

// step reads the value of one key of an object on the way to the rows.
func (rd *reader) step(at int) error {
	here, depth := rd.here, rd.depth
	next := here.child(rd.key)
	if !equalFold(string(rd.key), rd.opts.Place[depth]) {
		return rd.value(at + 1)
	}
	rd.here, rd.depth = next, depth+1
	err := rd.descend(at + 1)
	rd.here, rd.depth = here, depth
	return err
}

// place returns the rows of Options.Place, or why there are none.
func (rd *reader) place() (*level, *NoPlace) {
	here := &rd.root
	for i, name := range rd.opts.Place {
		if i > 0 && len(here.names) == 0 && !here.filled {
			// null, or an object that is empty in every row: its fields are NULL.
			return &level{null: true}, nil
		}
		key, ok := matchKey(here.names, name)
		if !ok {
			return nil, &NoPlace{Depth: i, Keys: here.names}
		}
		here = here.below[key]
	}
	return here, nil
}

// matchKey returns the key that name means: the one with the same spelling, or
// else the only one that differs in case alone.
func matchKey(keys []string, name string) (string, bool) {
	found, n := "", 0
	for _, key := range keys {
		if key == name {
			return key, true
		}
		if equalFold(key, name) {
			found = key
			n++
		}
	}
	return found, n == 1
}

// equalFold reports whether two names are equal but for the case of the letters
// of ASCII, as DuckDB compares them. strings.EqualFold also takes É for é.
func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range len(a) {
		x, y := a[i], b[i]
		if x != y && (x|0x20 != y|0x20 || !isLetter(int(x))) {
			return false
		}
	}
	return true
}

// span is the rows from and up to to that one array holds.
type span struct{ from, to int }

// order is how the values that no array or object is around follow one another.
type order struct {
	values int
	arrays []span
	// mixed says that a row, as an element of an array or as a value of its own,
	// is not an object.
	mixed bool

	// The lines and the kind of the last value.
	from, to int
	kind     kind
	// lastBracket is the line on which the last array or object ended.
	lastBracket int
	// byLine and refused are the rule of DuckDB for a mix of values: if the
	// first line is a complete value, each line has to be one. Otherwise nothing
	// can follow a number or a word. refused is the first line that breaks it.
	byLine  bool
	refused int
}

// oneArrayPerRow reports whether each array is one row. It is not if there is
// only one array, and not if every value is an object, an array of objects or
// an empty array: then the elements are the rows, however they are laid out.
func (o *order) oneArrayPerRow() bool { return o.values > 1 && o.mixed && len(o.arrays) > 0 }

// onlyNull reports whether the input is one null.
func (o *order) onlyNull() bool { return o.values == 1 && o.kind == 'n' }

func (o *order) begin(line int) {
	if o.values == 1 {
		o.byLine = o.from == 1 && o.to == 1 && line > 1
	}
	if o.values > 0 && o.refused == 0 {
		word := o.kind != '{' && o.kind != '[' && o.kind != '"'
		if o.byLine && (o.from != o.to || line == o.to) || !o.byLine && word {
			o.refused = line
		}
	}
	o.values++
	o.from = line
}

func (o *order) end(line int, kind kind) {
	o.to, o.kind = line, kind
	if kind == '[' || kind == '{' {
		o.lastBracket = line
	}
}

// finish returns the error for an order of values that DuckDB does not read.
// alone is scanner.alone.
func (o *order) finish(alone error) error {
	if o.values == 1 {
		return alone
	}
	if o.byLine && o.refused == 0 && o.from != o.to {
		o.refused = o.from
	}
	if o.refused == 0 || !o.mixed {
		return nil
	}
	return diag.Errorf(diag.InputParse, "quern cannot read these values one after another, as DuckDB cannot: they are not all objects, so each has to be alone on its line, and line %d breaks that", o.refused).
		WithHint("write one value per line: put jq -c . in front of quern")
}
