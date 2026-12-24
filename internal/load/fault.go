package load

import (
	"bytes"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/akira-toriyama/quern/internal/diag"
)

// The errors about the text of the input. Each says where the text is wrong
// (the line and the column, and the row and the path that a query would use)
// and shows the text itself, because the reader has a pipe and no file to open.
// A column counts bytes from 1, as the position in the SQL does.

// What unexpected can expect.
const (
	wantValue        = "a value"
	wantKey          = "a key in double quotes"
	wantColon        = "a colon after the key"
	wantComma        = "a comma or }"
	wantCommaInArray = "a comma or ]"
)

// fault returns the error for text that is not JSON. at is its offset in the
// input, on the current line.
func (s *scanner) fault(at int64, what string) *diag.Error {
	where := ""
	if in := s.where(); in != "" {
		where = " (" + in + ")"
	}
	return diag.Errorf(diag.InputParse, "the input is not valid JSON at line %d, column %d%s: %s; the text there is: %s",
		s.line, at-s.lineStart+1, where, what, s.around(at)).
		WithHint(notJSON)
}

// notJSON is the next step for an input that some command wrote wrongly: quern
// does not repair it.
const notJSON = "run the command before the pipe alone and look at what it prints there: quern reads only valid JSON"

// unexpected returns the error for the byte at the position, or for the end of
// the input if that is what is there.
func (s *scanner) unexpected(want string) error {
	c := s.peek()
	at := s.offset()
	switch {
	case c < 0:
		return s.ended()
	case c == 0xEF && bytes.HasPrefix(s.ahead(len(byteOrderMark)), byteOrderMark):
		return s.fault(at, "a byte order mark can only be at the start of the input").
			WithHint("remove the mark from each file before joining them")
	case c == '\'':
		return s.fault(at, "JSON puts strings and keys in double quotes").WithHint(fromPython)
	case c == '/' || c == '#':
		return s.fault(at, "JSON has no comments")
	case c == '+' && want == wantValue:
		return s.fault(at, "a number cannot start with +")
	case c == '.' && want == wantValue:
		return s.fault(at, "a number needs a digit before the point")
	}
	return s.fault(at, "expected "+want)
}

// fromPython is the hint for the text that Python prints for a dict.
const fromPython = "if Python printed this, print json.dumps(value) instead"

func (s *scanner) badWord(at int64, word string) error {
	what := word + " is not a JSON value"
	switch lower := strings.ToLower(word); lower {
	case "true", "false", "null":
		what += "; JSON writes " + lower
	case "none", "nil", "undefined":
		what += "; JSON writes null"
	}
	err := s.fault(at, what)
	if word == "True" || word == "False" || word == "None" {
		err = err.WithHint(fromPython)
	}
	return err
}

func (s *scanner) badEscape(at int64) error {
	return s.fault(at, `a string has a \ that does not begin an escape of JSON`)
}

func (s *scanner) halfCharacter(at int64, half rune) error {
	return s.fault(at, fmt.Sprintf(`\u%04x is half of a character`, half))
}

func (s *scanner) controlCharacter(c int) error {
	if c == '\n' || c == '\r' {
		return s.fault(s.offset(), "a string has a line break in it, or its closing quote is missing")
	}
	return s.fault(s.offset(), fmt.Sprintf(`a string has the control character U+%04X in it, which JSON writes as an escape`, c))
}

func (s *scanner) notUTF8(c byte) error {
	return s.fault(s.offset(), fmt.Sprintf("the byte 0x%02X is not UTF-8", c)).
		WithHint("convert the input to UTF-8 first, for example with iconv -f latin1 -t utf-8")
}

func (s *scanner) tooDeep() error {
	// The whole path would be more than a hundred steps.
	s.level = s.origin + 1
	return diag.Errorf(diag.InputTooLarge, "quern cannot read arrays and objects nested more than %d levels deep in a row, as DuckDB cannot: %s is deeper, at line %d, column %d",
		maxLevels-2, s.where(), s.line, s.offset()-s.lineStart+1).
		WithHint("flatten the input first, for example with jq")
}

// keyTwice returns the error for an object that has s.key a second time. first
// is the offset of the first value, and the position is at the second.
func (s *scanner) keyTwice(first int64) error {
	values := ""
	second := s.valueAt(s.offset())
	if text := s.valueAt(first); text != "" && second != "" {
		values = " (" + text + ", then " + second + ")"
	}
	path := s.path(s.level - 1)
	if path != "" {
		path += "."
	}
	return diag.Errorf(diag.InputParse, "row %d has the key %s twice%s at line %d, and quern does not choose between the two values",
		s.rows+1, path+sqlName(s.key), values, s.line).
		WithHint("to keep the last value of each key, put jq -c . in front of quern")
}

// ended returns the error for an input that stops inside a value, or whatever
// else stopped the scanner.
func (s *scanner) ended() error {
	if s.err == errTooLarge {
		return s.err
	}
	if s.err != io.EOF {
		return diag.Errorf(diag.Internal, "read the input: %v", s.err)
	}
	inside := "inside an array that is never closed"
	if s.inRow {
		inside = "inside " + s.where()
	}
	before := "no row before that point is complete"
	switch {
	case s.rows == 1:
		before = "1 row before that point is complete"
	case s.rows > 1:
		before = fmt.Sprintf("%d rows before that point are complete", s.rows)
	}
	return diag.Errorf(diag.InputParse, "the input ends at line %d, column %d, %s; %s", s.line, s.offset()-s.lineStart+1, inside, before).
		WithHint("the command before the pipe failed or was cut off, as by head: run it alone and check its exit code")
}

// notJSON returns the error for a line that holds something else than JSON.
// first says that no value was before it. It reads on to say where the JSON
// begins, if it does.
func (s *scanner) notJSON(first bool) error {
	line, text := s.line, s.lineText()
	next := 0
	for range 1000 {
		for c := s.peek(); c >= 0 && c != '\n'; c = s.peek() {
			s.pos++
		}
		c := s.space()
		if c < 0 {
			break
		}
		if c == '{' || c == '[' {
			next = s.line
			break
		}
	}
	if next == 0 && first {
		return diag.Errorf(diag.InputParse, `the input is not JSON: it starts with "%s"`, text).
			WithHint("run the command before the pipe alone: it printed this in place of JSON")
	}
	message := fmt.Sprintf(`line %d is not JSON: "%s"`, line, text)
	switch {
	case next > 0 && first:
		message += fmt.Sprintf("; JSON starts on line %d", next)
	case next > 0:
		message += fmt.Sprintf("; JSON goes on at line %d", next)
	}
	return diag.Errorf(diag.InputParse, "%s", message).
		WithHint("keep other output of the command out of the pipe: 2>/dev/null, not 2>&1")
}

// where names the row that is being read and the path in it, or is "" between
// two rows.
func (s *scanner) where() string {
	if !s.inRow {
		return ""
	}
	where := "row " + strconv.Itoa(s.rows+1)
	if path := s.path(s.level); path != "" {
		where += ", at " + path
	}
	return where
}

// path is the way from the row to the array or object at level, as SQL writes
// it: o.items[2].id, with elements counted from 1. A long one is cut.
func (s *scanner) path(level int) string {
	const most = 60
	var b strings.Builder
	for i := 1; i <= level && i < len(s.frames); i++ {
		if b.Len() > most {
			b.WriteString("…")
			break
		}
		f := s.frames[i]
		switch n := len(f.keys.ends); {
		case !f.object && f.element > 0:
			fmt.Fprintf(&b, "[%d]", f.element)
		case f.object && n > 0:
			if b.Len() > 0 {
				b.WriteByte('.')
			}
			b.WriteString(sqlName(f.keys.at(n - 1)))
		}
	}
	return b.String()
}

var plainName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// sqlName is a key as SQL writes it.
func sqlName[T string | []byte](key T) string {
	if plainName.MatchString(string(key)) {
		return string(key)
	}
	return `"` + strings.ReplaceAll(visible([]byte(key)), `"`, `""`) + `"`
}

// shown is how many bytes of the input an error shows on each side of the
// position. One more has to be read, to tell whether the line goes on.
const shown = 40

// ahead returns the next n bytes, or fewer at the end of the input.
func (s *scanner) ahead(n int) []byte {
	for s.end-s.pos < n {
		if !s.fill() {
			break
		}
	}
	return s.buf[s.pos:min(s.pos+n, s.end)]
}

// around is the text of the current line on both sides of the offset at.
func (s *scanner) around(at int64) string {
	s.ahead(shown + 1)
	middle := max(int(at-s.base), 0)
	from := max(int(s.lineStart-s.base), middle-shown, 0)
	return s.excerpt(from, middle+shown)
}

// lineText is the beginning of the current line.
func (s *scanner) lineText() string {
	s.ahead(2*shown + 1)
	from := max(int(s.lineStart-s.base), 0)
	return s.excerpt(from, from+2*shown)
}

// excerpt is buf[from:to] up to the end of the line, with "…" at an end where
// the line goes on.
func (s *scanner) excerpt(from, to int) string {
	before, after := "", ""
	if s.base+int64(from) > s.lineStart {
		before = "…"
		for from < s.end && !utf8.RuneStart(s.buf[from]) {
			from++
		}
	}
	if to < s.end {
		for to > from && !utf8.RuneStart(s.buf[to]) {
			to--
		}
		after = "…"
	}
	text := s.buf[from:min(to, s.end)]
	if i := bytes.IndexByte(text, '\n'); i >= 0 {
		text, after = text[:i], ""
	}
	return before + visible(bytes.TrimRight(text, " \t\r")) + after
}

// valueAt is the beginning of the value at an offset, or "" if the buffer does
// not hold it any more. An array or an object is only its bracket and "…".
func (s *scanner) valueAt(at int64) string {
	s.ahead(shown + 1)
	if at < s.base {
		return ""
	}
	from := int(at - s.base)
	text := s.buf[from:min(from+shown, s.end)]
	if len(text) == 0 {
		return ""
	}
	n := 0
	switch text[0] {
	case '{', '[':
		return string(text[0]) + "…"
	case '"':
		for n = 1; n < len(text) && text[n] != '"'; n++ {
			if text[n] == '\\' {
				n++
			}
		}
		n++
	default:
		for n < len(text) && !bytes.ContainsRune([]byte(",}] \t\r\n"), rune(text[n])) {
			n++
		}
	}
	if n >= len(text) && from+len(text) < s.end {
		n = len(text)
		for n > 0 && !utf8.RuneStart(s.buf[from+n]) {
			n--
		}
		return visible(text[:n]) + "…"
	}
	return visible(text[:min(n, len(text))])
}

// visible is text with the bytes that a terminal would not show written out.
func visible(text []byte) string {
	var b strings.Builder
	for len(text) > 0 {
		r, size := utf8.DecodeRune(text)
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&b, `\x%02X`, text[0])
		case r == '\t':
			b.WriteString(`\t`)
		case unicode.IsControl(r):
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
		text = text[size:]
	}
	return b.String()
}
