package load

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"hash/maphash"
	"io"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	// bufferSize is how much of the input the scanner holds at once.
	bufferSize = 256 << 10
	// lookBehind is how much of what was already read stays in the buffer, for
	// the text of an error.
	lookBehind = 4 << 10
	// chunkSize is the size of the blocks that kept text is collected in.
	chunkSize = 1 << 20
	// maxLevels is how deep the values of a row can lie, as in DuckDB: the row
	// is level 1, and a number inside it is a level too. So a row that is an
	// object can hold arrays nested 126 deep with something in them.
	maxLevels = 128
)

// errTooLarge ends a scan whose kept text passes the limit. The reader knows
// the rows and the columns, so it makes the error that the caller sees.
var errTooLarge = errors.New("the kept values are too large")

// scanner reads JSON from a stream, one value at a time, and holds no more of
// the input than its buffer and the text it was told to keep.
//
// It reads what DuckDB 2.0.1 reads, which is JSON (RFC 8259) and two things
// more: a comma after the last member of an object or the last element of an
// array, and the words NaN, Inf and Infinity in any case, with a minus or
// without. An object that has a key twice is an error at any depth.
//
// encoding/json/jsontext is not used here because it stops at both of those
// things, and because its errors do not say what the text at fault is.
type scanner struct {
	r   io.Reader
	buf []byte
	// buf[pos:end] is read and not used yet. base is the offset of buf[0] in the
	// input.
	pos, end int
	base     int64
	// err is why there is nothing more to read: io.EOF, the error of r or
	// errTooLarge. The bytes in buf come first.
	err error

	line      int
	lineStart int64

	// to is where the text of what is read goes.
	to   sink
	kept store
	// escaped says that the kept text of the last string has an escape.
	escaped bool
	// key is the last key that was read, without its escapes.
	key []byte
	// last is the kind of the last value that was read.
	last kind

	// The place in the input, for an error: the number of complete rows, whether
	// a row is being read, and the arrays and objects around the position, from
	// level 1 on. Level 0 is the array that holds the rows.
	rows   int
	inRow  bool
	level  int
	frames []*frame
	// origin is the level above the row that maxLevels counts from. It is not 0
	// for rows that lie inside an outer object.
	origin int
	// alone is the first error of a level 0 array that is one only if the array is
	// the whole input: DuckDB reads such an array beside other values. The reader
	// decides.
	alone error

	// nested reads a member or an element of a nested value. It is a field so
	// that not every array and object makes a new method value, and so that
	// reader.remember can put its own in its place.
	nested func(level int) error
}

func newScanner(r io.Reader, limit int64) *scanner {
	s := &scanner{r: r, buf: make([]byte, bufferSize), line: 1, kept: store{chunk: new(strings.Builder), limit: limit}}
	s.nested = func(level int) error { return s.value(level + 1) }
	return s
}

// sink is where the text of a value goes.
type sink uint8

const (
	nowhere sink = iota
	toKept
	toKey
)

// kind is the first byte of a value's kept text: { [ " t f n, 0 for any number
// and N for NaN and the infinities.
type kind byte

// store collects the text of values in chunks. The strings that take returns
// share the memory of their chunk.
type store struct {
	chunk *strings.Builder
	// start is where the value that is being written begins in chunk.
	start int
	// size is how much memory the values take, as size.go counts it.
	size, limit int64
}

func (t *store) room(n int) {
	if t.chunk.Cap()-t.chunk.Len() >= n {
		return
	}
	begun := t.chunk.String()[t.start:]
	next := new(strings.Builder)
	next.Grow(max(chunkSize, 2*(len(begun)+n)))
	next.WriteString(begun)
	t.chunk, t.start = next, 0
}

func (t *store) write(p []byte) {
	t.room(len(p))
	t.chunk.Write(p)
	t.size += int64(len(p))
}

func (t *store) writeByte(c byte) {
	t.room(1)
	t.chunk.WriteByte(c)
	t.size++
}

// take returns the value that was written since the last take.
func (t *store) take() string {
	text := t.chunk.String()[t.start:]
	t.start = t.chunk.Len()
	return text
}

func (t *store) full() bool { return t.size > t.limit }

// frame is an array or an object that is being read.
type frame struct {
	object bool
	// element is the number of the current element, from 1.
	element int
	keys    keySet
}

// keySet is the keys that an object has had so far.
type keySet struct {
	text []byte
	// ends[i] is where key i ends in text, and values[i] is the offset of its
	// value in the input.
	ends   []int
	values []int64
	// index finds a key by its hash, once there are more than a few.
	index map[uint64]int
}

var hashSeed = maphash.MakeSeed()

func (k *keySet) reset() {
	k.text, k.ends, k.values = k.text[:0], k.ends[:0], k.values[:0]
	if len(k.index) > 1000 {
		k.index = nil
	}
	clear(k.index)
}

func (k *keySet) at(i int) []byte {
	from := 0
	if i > 0 {
		from = k.ends[i-1]
	}
	return k.text[from:k.ends[i]]
}

// find returns the number of key, or -1.
func (k *keySet) find(key []byte) int {
	const few = 16
	if len(k.ends) > few {
		if len(k.index) == 0 {
			if k.index == nil {
				k.index = map[uint64]int{}
			}
			for i := range k.ends {
				k.index[maphash.Bytes(hashSeed, k.at(i))] = i
			}
		}
		i, ok := k.index[maphash.Bytes(hashSeed, key)]
		if !ok {
			return -1
		}
		if bytes.Equal(k.at(i), key) {
			return i
		}
		// Two keys have one hash, so only the keys themselves can tell.
	}
	for i := range k.ends {
		if bytes.Equal(k.at(i), key) {
			return i
		}
	}
	return -1
}

func (k *keySet) add(key []byte, value int64) {
	k.text = append(k.text, key...)
	k.ends = append(k.ends, len(k.text))
	k.values = append(k.values, value)
	if len(k.index) > 0 {
		k.index[maphash.Bytes(hashSeed, key)] = len(k.ends) - 1
	}
}

// fill reads more of the input behind buf[end], and reports whether there is
// more. It can move the bytes in buf, so an index into buf does not outlive it.
func (s *scanner) fill() bool {
	if s.err != nil {
		return false
	}
	if s.kept.full() {
		s.err = errTooLarge
		return false
	}
	if len(s.buf)-s.end < len(s.buf)/2 {
		from := max(0, s.pos-lookBehind)
		s.end = copy(s.buf, s.buf[from:s.end])
		s.pos -= from
		s.base += int64(from)
	}
	for range 100 {
		n, err := s.r.Read(s.buf[s.end:])
		s.end += n
		s.err = err
		if n > 0 {
			return true
		}
		if err != nil {
			return false
		}
	}
	s.err = io.ErrNoProgress
	return false
}

// peek returns the next byte, or -1 at the end of the input.
func (s *scanner) peek() int {
	if s.pos == s.end && !s.fill() {
		return -1
	}
	return int(s.buf[s.pos])
}

func (s *scanner) offset() int64 { return s.base + int64(s.pos) }

// space skips white space and returns the byte after it, as peek does.
func (s *scanner) space() int {
	for {
		c := s.peek()
		switch c {
		case ' ', '\t', '\r':
			s.pos++
		case '\n':
			s.pos++
			s.line++
			s.lineStart = s.offset()
		default:
			return c
		}
	}
}

// outerSpace is space between rows, where DuckDB skips two characters more.
func (s *scanner) outerSpace() int {
	for {
		c := s.space()
		if c != '\v' && c != '\f' {
			return c
		}
		s.pos++
	}
}

func (s *scanner) emit(p []byte) {
	switch s.to {
	case toKept:
		s.kept.write(p)
	case toKey:
		s.key = append(s.key, p...)
	}
}

func (s *scanner) emitByte(c byte) {
	switch s.to {
	case toKept:
		s.kept.writeByte(c)
	case toKey:
		s.key = append(s.key, c)
	}
}

// value reads one value. Its text goes to s.to in one spelling: without white
// space and trailing commas, with only the escapes that JSON needs, with every
// digit of a number, and with NaN, Infinity and -Infinity for those words. That
// is JSON apart from these three words.
func (s *scanner) value(level int) error {
	if level-s.origin > maxLevels {
		return s.tooDeep()
	}
	if s.to == toKept {
		s.kept.size += valueSize
	}
	switch c := s.peek(); {
	case c == '{':
		if err := s.object(level, s.nested); err != nil {
			return err
		}
		s.last = '{'
		return nil
	case c == '[':
		if err := s.array(level, s.nested); err != nil {
			return err
		}
		s.last = '['
		return nil
	case c == '"':
		s.last = '"'
		s.pos++
		before := s.kept.size
		s.escaped = false
		s.emitByte('"')
		if err := s.chars(); err != nil {
			return err
		}
		s.emitByte('"')
		if s.escaped {
			// Its characters are another text than the kept one, which stays in
			// memory with the values around it.
			s.kept.size += s.kept.size - before
		}
		return nil
	case c == '-' || isDigit(c):
		return s.number()
	case isLetter(c):
		return s.word(false)
	default:
		return s.unexpected(wantValue)
	}
}

func (s *scanner) enter(level int, object bool) *frame {
	for len(s.frames) <= level {
		s.frames = append(s.frames, new(frame))
	}
	f := s.frames[level]
	f.object, f.element = object, 0
	f.keys.reset()
	s.level = level
	return f
}

// object reads an object at its brace. It calls member at the value of each
// key, with s.key set, and member reads the value.
func (s *scanner) object(level int, member func(level int) error) error {
	f := s.enter(level, true)
	s.pos++
	s.emitByte('{')
	for {
		c := s.space()
		if c == '}' {
			break
		}
		if c != '"' {
			return s.unexpected(wantKey)
		}
		if err := s.readKey(); err != nil {
			return err
		}
		if s.space() != ':' {
			return s.unexpected(wantColon)
		}
		s.pos++
		s.space()
		if i := f.keys.find(s.key); i >= 0 {
			return s.keyTwice(f.keys.values[i])
		}
		f.keys.add(s.key, s.offset())
		if s.to == toKept {
			if len(f.keys.ends) > 1 {
				s.kept.writeByte(',')
			}
			s.kept.write(quote(s.key))
			s.kept.writeByte(':')
		}
		if err := member(level); err != nil {
			return err
		}
		if c := s.space(); c == ',' {
			s.pos++
		} else if c != '}' {
			return s.unexpected(wantComma)
		}
	}
	s.pos++
	s.emitByte('}')
	s.level = level - 1
	return nil
}

// quote returns text as a JSON string with only the escapes that JSON needs.
func quote(text []byte) []byte {
	// The error is about bytes that are not UTF-8, which the scanner refuses.
	quoted, _ := jsontext.AppendQuote(nil, text)
	return quoted
}

func (s *scanner) readKey() error {
	to := s.to
	s.to, s.key = toKey, s.key[:0]
	s.pos++
	err := s.chars()
	s.to = to
	return err
}

// array reads an array at its bracket. It calls element at each element.
func (s *scanner) array(level int, element func(level int) error) error {
	f := s.enter(level, false)
	space := s.space
	if level == 0 {
		space = s.outerSpace
	}
	s.pos++
	s.emitByte('[')
	for {
		c := space()
		if c < 0 {
			return s.ended()
		}
		if c == ']' {
			if f.element > 0 && level == 0 && s.alone == nil {
				s.alone = s.fault(s.offset(), "the array ends after a comma, so an element is missing")
			}
			break
		}
		f.element++
		if f.element > 1 {
			s.emitByte(',')
		}
		if err := element(level); err != nil {
			return err
		}
		if c := space(); c == ',' {
			s.pos++
		} else if c != ']' {
			return s.unexpected(wantCommaInArray)
		} else {
			break
		}
	}
	s.pos++
	s.emitByte(']')
	s.level = max(level-1, 0)
	return nil
}

// plain marks the bytes that stand for themselves in a string.
var plain = func() (table [256]bool) {
	for c := ' '; c < utf8.RuneSelf; c++ {
		table[c] = c != '"' && c != '\\'
	}
	return table
}()

// chars reads the rest of a string, after its first quote.
func (s *scanner) chars() error {
	for {
		i := s.pos
		for i < s.end && plain[s.buf[i]] {
			i++
		}
		s.emit(s.buf[s.pos:i])
		s.pos = i
		c := s.peek()
		switch {
		case c < 0:
			return s.ended()
		case plain[c]:
			// The buffer ended inside the run.
		case c == '"':
			s.pos++
			return nil
		case c == '\\':
			if err := s.escape(); err != nil {
				return err
			}
		case c < ' ':
			return s.controlCharacter(c)
		default:
			if err := s.runes(); err != nil {
				return err
			}
		}
	}
}

// runes reads characters outside ASCII.
func (s *scanner) runes() error {
	i := s.pos
	for i < s.end && s.buf[i] >= utf8.RuneSelf {
		r, size := utf8.DecodeRune(s.buf[i:s.end])
		if r == utf8.RuneError && size == 1 {
			break
		}
		i += size
	}
	if i > s.pos {
		s.emit(s.buf[s.pos:i])
		s.pos = i
		return nil
	}
	for !utf8.FullRune(s.buf[s.pos:s.end]) {
		if !s.fill() {
			return s.ended()
		}
	}
	if r, size := utf8.DecodeRune(s.buf[s.pos:s.end]); r == utf8.RuneError && size == 1 {
		return s.notUTF8(s.buf[s.pos])
	}
	return nil
}

// escape reads an escape at its backslash.
func (s *scanner) escape() error {
	at := s.offset()
	s.pos++
	c := s.peek()
	if c < 0 {
		return s.ended()
	}
	var r rune
	switch c {
	case '"', '\\', '/':
		r = rune(c)
	case 'b':
		r = '\b'
	case 'f':
		r = '\f'
	case 'n':
		r = '\n'
	case 'r':
		r = '\r'
	case 't':
		r = '\t'
	case 'u':
		s.pos++
		return s.unicodeEscape(at)
	default:
		return s.badEscape(at)
	}
	s.pos++
	s.emitRune(r)
	return nil
}

func (s *scanner) unicodeEscape(at int64) error {
	r, err := s.hex(at)
	if err != nil {
		return err
	}
	if utf16.IsSurrogate(r) {
		// A character past U+FFFF is two escapes in a row.
		half := r
		for _, want := range []int{'\\', 'u'} {
			switch c := s.peek(); {
			case c < 0:
				return s.ended()
			case c != want:
				return s.halfCharacter(at, half)
			}
			s.pos++
		}
		low, err := s.hex(at)
		if err != nil {
			return err
		}
		if r = utf16.DecodeRune(half, low); r == utf8.RuneError {
			return s.halfCharacter(at, half)
		}
	}
	s.emitRune(r)
	return nil
}

// hex reads the four digits of an escape that began at the offset at.
func (s *scanner) hex(at int64) (rune, error) {
	var r rune
	for range 4 {
		c := s.peek()
		switch {
		case c < 0:
			return 0, s.ended()
		case isDigit(c):
			r = r<<4 | rune(c-'0') // #nosec G115 -- c is a digit
		case 'a' <= c|0x20 && c|0x20 <= 'f':
			r = r<<4 | rune(c|0x20-'a'+10) // #nosec G115 -- c is a letter
		default:
			return 0, s.badEscape(at)
		}
		s.pos++
	}
	return r, nil
}

func (s *scanner) emitRune(r rune) {
	switch {
	case s.to == nowhere:
	case s.to == toKept && (r < ' ' || r == '"' || r == '\\'):
		s.escaped = true
		quoted := quote([]byte{byte(r)}) // #nosec G115 -- r is ASCII here
		s.kept.write(quoted[1 : len(quoted)-1])
	default:
		var text [utf8.UTFMax]byte
		s.emit(text[:utf8.EncodeRune(text[:], r)])
	}
}

const needsDigit = "a minus sign needs a digit after it"

func (s *scanner) number() error {
	at := s.offset()
	s.last = '0'
	if s.peek() == '-' {
		s.pos++
		if isLetter(s.peek()) {
			return s.word(true)
		}
		s.emitByte('-')
	}
	if s.peek() == '0' {
		s.digit()
		if isDigit(s.peek()) {
			return s.fault(at, "a number cannot start with 0")
		}
	} else if err := s.digits(needsDigit); err != nil {
		return err
	}
	if s.peek() == '.' {
		s.digit()
		if err := s.digits("a number needs a digit after the point"); err != nil {
			return err
		}
	}
	if c := s.peek(); c == 'e' || c == 'E' {
		s.digit()
		if c := s.peek(); c == '+' || c == '-' {
			s.digit()
		}
		if err := s.digits("a number needs a digit in its exponent"); err != nil {
			return err
		}
	}
	return nil
}

// digit passes on one byte of a number.
func (s *scanner) digit() {
	s.emitByte(s.buf[s.pos])
	s.pos++
}

// digits reads one digit or more. missing is what to say if there is none.
func (s *scanner) digits(missing string) error {
	if c := s.peek(); c < 0 {
		return s.ended()
	} else if !isDigit(c) {
		return s.fault(s.offset(), missing)
	}
	for isDigit(s.peek()) {
		i := s.pos
		for i < s.end && isDigit(int(s.buf[i])) {
			i++
		}
		s.emit(s.buf[s.pos:i])
		s.pos = i
	}
	return nil
}

// word reads a value that is spelled with letters. negative says that a minus
// was in front of it.
func (s *scanner) word(negative bool) error {
	at := s.offset()
	var word []byte
	for isLetter(s.peek()) && len(word) < shown {
		word = append(word, s.buf[s.pos])
		s.pos++
	}
	text := string(word)
	if !negative {
		switch text {
		case "true", "false", "null":
			s.last = kind(text[0])
			s.emit(word)
			return nil
		}
	}
	s.last = 'N'
	switch strings.ToLower(text) {
	case "nan":
		s.emit([]byte("NaN"))
	case "inf", "infinity":
		if negative {
			s.emitByte('-')
		}
		s.emit([]byte("Infinity"))
	default:
		switch {
		case negative:
			return s.fault(at, needsDigit)
		case s.peek() < 0 && cutWord(text):
			return s.ended()
		case isLetter(s.peek()):
			text += "…"
		}
		return s.badWord(at, text)
	}
	return nil
}

// cutWord reports whether text is the beginning of a word that JSON has.
func cutWord(text string) bool {
	return strings.HasPrefix("true", text) || strings.HasPrefix("false", text) || strings.HasPrefix("null", text)
}

func isDigit(c int) bool { return '0' <= c && c <= '9' }

func isLetter(c int) bool { return c >= 0 && 'a' <= c|0x20 && c|0x20 <= 'z' }
