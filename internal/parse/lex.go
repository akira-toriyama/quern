package parse

import (
	"strings"
	"unicode/utf8"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
)

type tokenKind uint8

const (
	tokEOF tokenKind = iota
	// tokWord is a name or a keyword without quotes.
	tokWord
	tokQuoted
	tokString
	tokNumber
	// tokOp is an operator or a punctuation mark.
	tokOp
	tokSemicolon
)

type token struct {
	kind tokenKind
	span diag.Span
	// text is the token as written, except for a quoted name and a string:
	// there the quotes are removed and a doubled quote is undone.
	text string
	// prefix is the letter in front of a string, in lower case: the e of
	// e'\n'. Zero is a string without one.
	prefix byte
	// newline reports a line break between the previous token and this one.
	newline bool
}

func (t token) is(word string) bool { return t.kind == tokWord && strings.EqualFold(t.text, word) }

func (t token) isOp(op string) bool { return t.kind == tokOp && t.text == op }

// isName reports a token that can be a name wherever every keyword can be one.
func (t token) isName() bool { return t.kind == tokWord || t.kind == tokQuoted }

func (t token) ident() ast.Ident {
	return ast.Ident{Span: t.span, Name: t.text, Quoted: t.kind != tokWord}
}

// lex splits sql into tokens and ends the list with a tokEOF. It cuts the text
// where the tokenizer of DuckDB does (src/parser/peg/tokenizer/base_tokenizer.cpp
// at v2.0.1), also where that surprises: `n!=-1` holds the operator `!=-`, and
// every character outside ASCII that is not a space belongs to a word.
func lex(sql string) ([]token, error) {
	for at, r := range sql {
		if _, size := utf8.DecodeRuneInString(sql[at:]); r == utf8.RuneError && size == 1 {
			return nil, diag.Errorf(diag.SQLSyntax, "the query is not valid UTF-8 at byte %d: check the encoding of the terminal or of the file that the query comes from", at+1).At(diag.Span{Offset: at, Length: 1})
		}
	}
	l := &lexer{sql: sql}
	for l.at < len(sql) {
		if err := l.next(); err != nil {
			return nil, err
		}
	}
	return append(l.tokens, token{kind: tokEOF, span: diag.Span{Offset: len(sql)}, newline: l.newline}), nil
}

type lexer struct {
	sql     string
	at      int
	newline bool
	tokens  []token
}

// byteAt returns the byte at i, or 0 past the end.
func (l *lexer) byteAt(i int) byte {
	if i < len(l.sql) {
		return l.sql[i]
	}
	return 0
}

// push adds the token that runs from l.at to end and moves past it.
func (l *lexer) push(kind tokenKind, end int, text string) {
	l.tokens = append(l.tokens, token{
		kind: kind, span: diag.Span{Offset: l.at, Length: end - l.at}, text: text, newline: l.newline,
	})
	l.at, l.newline = end, false
}

func (l *lexer) next() error {
	if size := spaceAt(l.sql[l.at:]); size > 0 {
		l.newline = l.newline || l.sql[l.at] == '\n' || l.sql[l.at] == '\r'
		l.at += size
		return nil
	}
	c, after := l.sql[l.at], l.byteAt(l.at+1)
	switch {
	case c == '-' && after == '-':
		end := strings.IndexAny(l.sql[l.at:], "\r\n")
		if end < 0 {
			end = len(l.sql) - l.at
		}
		l.at += end
	case c == '/' && after == '*':
		return l.blockComment()
	case c == ';':
		l.push(tokSemicolon, l.at+1, ";")
	case c == '\'':
		return l.quoted(tokString, l.at)
	case after == '\'' && strings.IndexByte("eExXbBnN", c) >= 0:
		return l.quoted(tokString, l.at+1)
	case c == '"' || c == '`':
		return l.quoted(tokQuoted, l.at)
	case c == '$':
		return l.dollar()
	case isDigit(c) || c == '.' && isDigit(after):
		l.number()
	case strings.IndexByte("(){}[],?#.", c) >= 0:
		l.push(tokOp, l.at+1, string(c))
	case c == ':':
		end := l.at + 1
		if after == ':' || after == '=' {
			end++
		}
		l.push(tokOp, end, l.sql[l.at:end])
	case isOperator(c):
		l.operator()
	case c == '\\':
		l.push(tokOp, l.at+1, `\`)
	default:
		end := l.at + 1
		for end < len(l.sql) && isWord(l.sql[end]) && spaceAt(l.sql[end:]) == 0 {
			end++
		}
		l.push(tokWord, end, l.sql[l.at:end])
	}
	return nil
}

// quoted reads a string or a quoted name whose opening quote is at open.
func (l *lexer) quoted(kind tokenKind, open int) error {
	quote := l.sql[open]
	escapes := open > l.at && (l.sql[l.at] == 'e' || l.sql[l.at] == 'E')
	var b strings.Builder
	for i := open + 1; i < len(l.sql); i++ {
		switch c := l.sql[i]; {
		case c == '\\' && escapes && i+1 < len(l.sql):
			// The escape stays undecoded: no caller reads such a string.
			b.WriteString(l.sql[i : i+2])
			i++
		case c != quote:
			b.WriteByte(c)
		case l.byteAt(i+1) == quote:
			b.WriteByte(c)
			i++
		default:
			if kind == tokQuoted && b.Len() == 0 {
				// Two quotes of the shell around nothing arrive as nothing, so these two
				// are in the query.
				err := diag.Errorf(diag.SQLSyntax, "%c%c is a name, and a name cannot be empty: an empty text is ''", quote, quote).At(diag.Span{Offset: open, Length: 2})
				if quote == '"' {
					err.Hint = l.sql[:open] + "''" + l.sql[open+2:]
				}
				return err
			}
			var prefix byte
			if open > l.at {
				prefix = l.sql[l.at] | 0x20
			}
			l.push(kind, i+1, b.String())
			l.tokens[len(l.tokens)-1].prefix = prefix
			return nil
		}
	}
	at := diag.Span{Offset: l.at, Length: len(l.sql) - l.at}
	if kind == tokQuoted {
		return diag.Errorf(diag.SQLSyntax, "the quoted name that starts at %s has no closing %c: close it, and write %c%c for a %c inside a name", l.start(), quote, quote, quote, quote).At(at)
	}
	return diag.Errorf(diag.SQLSyntax, "the text that starts at %s has no closing ': close it, and write '' for a ' inside a text", l.start()).At(at)
}

// start returns the query from l.at on as a message can hold it: enough to find
// the place in what was typed.
func (l *lexer) start() string {
	const most = 20
	text := l.sql[l.at:]
	if runes := []rune(text); len(runes) > most {
		text = string(runes[:most]) + "…"
	}
	return "`" + text + "`"
}

// dollar reads a string between dollar signs, `$$it's$$` or `$tag$it's$tag$`,
// or the $ of a parameter.
func (l *lexer) dollar() error {
	end := l.at + 1
	if !isDigit(l.byteAt(end)) {
		for end < len(l.sql) && (isWord(l.sql[end]) && l.sql[end] != '$') {
			end++
		}
	}
	if l.byteAt(end) != '$' {
		l.push(tokOp, l.at+1, "$")
		return nil
	}
	mark := l.sql[l.at : end+1]
	length := strings.Index(l.sql[end+1:], mark)
	if length < 0 {
		return diag.Errorf(diag.SQLSyntax, "the text that starts at %s has no closing %s: close it, or write the text in single quotes", l.start(), mark).
			At(diag.Span{Offset: l.at, Length: len(l.sql) - l.at})
	}
	l.push(tokString, end+1+length+len(mark), l.sql[end+1:end+1+length])
	return nil
}

func (l *lexer) blockComment() error {
	depth := 0
	for i := l.at; i < len(l.sql); i++ {
		switch {
		case l.sql[i] == '/' && l.byteAt(i+1) == '*':
			depth++
			i++
		case l.sql[i] == '*' && l.byteAt(i+1) == '/':
			depth--
			i++
			if depth == 0 {
				l.at = i + 1
				return nil
			}
		}
	}
	return diag.Errorf(diag.SQLSyntax, "the comment that starts at %s has no closing */: close it, or take the /* out", l.start()).
		At(diag.Span{Offset: l.at, Length: len(l.sql) - l.at})
}

// number reads digits, dots and an exponent. What it reads may still not be a
// number, as in 1.5.2: validNumber tells.
func (l *lexer) number() {
	end := l.at + 1
	for ; end < len(l.sql); end++ {
		c, before := l.sql[end], l.sql[end-1]
		exponent := before == 'e' || before == 'E'
		switch {
		case isDigit(c) || c == '.':
			continue
		case c == '_' && isDigit(before) && isDigit(l.byteAt(end+1)):
			continue
		case (c == 'e' || c == 'E') && !exponent && (isDigit(l.sql[l.at]) || isDigit(before)):
			continue
		case (c == '+' || c == '-') && exponent:
			continue
		}
		break
	}
	for !isDigit(l.sql[end-1]) && l.sql[end-1] != '.' {
		end--
	}
	l.push(tokNumber, end, l.sql[l.at:end])
}

// validNumber reports a number with at most one dot and one exponent, and no
// dot in the exponent.
func validNumber(text string) bool {
	mantissa, exponent, _ := strings.Cut(strings.ToLower(text), "e")
	return strings.Count(mantissa, ".") <= 1 && !strings.ContainsAny(exponent, ".e")
}

// operator reads a run of operator characters. As in PostgreSQL, the run gives
// back a + or a - at its end, so that `a=-1` is a comparison with -1, unless
// one of ~!@%^&| is in it.
func (l *lexer) operator() {
	end := l.at
	for end < len(l.sql) && isOperator(l.sql[end]) {
		if end > l.at && (strings.HasPrefix(l.sql[end:], "--") || strings.HasPrefix(l.sql[end:], "/*")) {
			break
		}
		end++
	}
	if !strings.ContainsAny(l.sql[l.at:end], "~!@%^&|") {
		for end > l.at+1 && (l.sql[end-1] == '+' || l.sql[end-1] == '-') {
			end--
		}
	}
	l.push(tokOp, end, l.sql[l.at:end])
}

func isDigit(c byte) bool { return '0' <= c && c <= '9' }

func isOperator(c byte) bool { return strings.IndexByte("+-*/%^<>=~!@&|", c) >= 0 }

// isWord reports a byte that continues a word. A byte of a character outside
// ASCII does.
func isWord(c byte) bool {
	switch {
	case c == '_' || c == '$' || isDigit(c) || c >= utf8.RuneSelf:
		return true
	case c == ' ' || '\t' <= c && c <= '\r':
		return false
	}
	return c < '!' || c > '~' || 'a' <= c|0x20 && c|0x20 <= 'z'
}

// spaceAt returns the size of the space that s starts with, or 0. The spaces
// outside ASCII are the ones that DuckDB replaces before it reads a query
// (Parser::StripUnicodeSpaces).
func spaceAt(s string) int {
	if s[0] == ' ' || '\t' <= s[0] && s[0] <= '\r' {
		return 1
	}
	if s[0] < utf8.RuneSelf {
		return 0
	}
	switch r, size := utf8.DecodeRuneInString(s); {
	case r == 0xA0, 0x2000 <= r && r <= 0x200B, r == 0x202F, r == 0x205F, r == 0x2060, r == 0x3000, r == 0xFEFF:
		return size
	}
	return 0
}
