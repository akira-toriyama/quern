// Package parse turns SQL text into the syntax tree of package ast. It decides
// only what the text says: it knows no column, no type and no function, so the
// same text parses the same way over any input.
//
// It separates two failures, because the caller's next step differs. A query
// that DuckDB would run and quern cannot read yet is unsupported-syntax; text
// that is not SQL is sql-syntax. Both carry the span of the token that stopped
// the parse.
//
// This build reads `select <columns> from <table>` and `select * from <table>`
// and stops at anything else with unsupported-syntax.
package parse

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/keyword"
)

const supported = `this build runs only "select <columns> from stdin" and "select * from stdin"`

// Parse reads one query. The error, if any, is a *diag.Error.
func Parse(sql string) (*ast.Query, error) {
	tokens, err := lex(sql)
	if err != nil {
		return nil, err
	}
	p := &parser{sql: sql, tokens: tokens}
	return p.query()
}

type tokenKind uint8

const (
	tokEOF tokenKind = iota
	tokIdent
	tokQuotedIdent
	tokStar
	tokComma
	tokSemicolon
	// tokOther is text this build's grammar has no use for: a number, a
	// string, an operator.
	tokOther
)

type token struct {
	kind tokenKind
	span diag.Span
	// text is the name of an identifier, with the quotes of a quoted one
	// removed and a doubled quote undone.
	text string
}

func lex(sql string) ([]token, error) {
	var tokens []token
	for i := 0; i < len(sql); {
		r, size := utf8.DecodeRuneInString(sql[i:])
		start := i
		switch {
		case unicode.IsSpace(r):
			i += size
			continue
		case r == '*':
			i += size
			tokens = append(tokens, token{kind: tokStar, span: diag.Span{Offset: start, Length: size}})
		case r == ',':
			i += size
			tokens = append(tokens, token{kind: tokComma, span: diag.Span{Offset: start, Length: size}})
		case r == ';':
			i += size
			tokens = append(tokens, token{kind: tokSemicolon, span: diag.Span{Offset: start, Length: size}})
		case r == '"':
			name, end, ok := quotedIdent(sql, start)
			if !ok {
				return nil, diag.Errorf(diag.SQLSyntax, "the quoted name that starts here has no closing %q", `"`).
					At(diag.Span{Offset: start, Length: len(sql) - start})
			}
			i = end
			tokens = append(tokens, token{kind: tokQuotedIdent, span: diag.Span{Offset: start, Length: end - start}, text: name})
		case isIdentStart(r):
			i += size
			for i < len(sql) {
				r, size := utf8.DecodeRuneInString(sql[i:])
				if !isIdentPart(r) {
					break
				}
				i += size
			}
			tokens = append(tokens, token{kind: tokIdent, span: diag.Span{Offset: start, Length: i - start}, text: sql[start:i]})
		default:
			i += size
			tokens = append(tokens, token{kind: tokOther, span: diag.Span{Offset: start, Length: size}})
		}
	}
	return append(tokens, token{kind: tokEOF, span: diag.Span{Offset: len(sql)}}), nil
}

// quotedIdent reads the "quoted name" that starts at start and returns the
// name and the offset just past its closing quote.
func quotedIdent(sql string, start int) (name string, end int, ok bool) {
	var b strings.Builder
	for i := start + 1; i < len(sql); i++ {
		if sql[i] != '"' {
			b.WriteByte(sql[i])
			continue
		}
		if i+1 < len(sql) && sql[i+1] == '"' {
			b.WriteByte('"')
			i++
			continue
		}
		return b.String(), i + 1, true
	}
	return "", 0, false
}

func isIdentStart(r rune) bool { return r == '_' || unicode.IsLetter(r) }

func isIdentPart(r rune) bool { return isIdentStart(r) || unicode.IsDigit(r) || r == '$' }

type parser struct {
	sql    string
	tokens []token
	at     int
}

func (p *parser) peek() token { return p.tokens[p.at] }

func (p *parser) next() token {
	t := p.tokens[p.at]
	if t.kind != tokEOF {
		p.at++
	}
	return t
}

func (t token) isKeyword(word string) bool {
	return t.kind == tokIdent && strings.EqualFold(t.text, word)
}

// stop is the error for a token this build cannot read. It is
// unsupported-syntax whether or not DuckDB would accept the query: telling the
// two apart needs the whole grammar.
func (p *parser) stop(t token) *diag.Error {
	switch t.kind {
	case tokEOF:
		return diag.Errorf(diag.UnsupportedSyntax, "the query ends early: %s", supported).At(t.span)
	case tokIdent:
		return diag.Errorf(diag.UnsupportedSyntax, "%s is not supported yet: %s", strings.ToUpper(t.text), supported).At(t.span)
	default:
		return diag.Errorf(diag.UnsupportedSyntax, "%q is not supported yet: %s", p.sql[t.span.Offset:t.span.End()], supported).At(t.span)
	}
}

func (p *parser) query() (*ast.Query, error) {
	first := p.next()
	if first.kind == tokEOF || first.kind == tokSemicolon && p.peek().kind == tokEOF {
		return nil, diag.Errorf(diag.SQLSyntax, "the query is empty").
			At(diag.Span{Length: len(p.sql)}).
			WithHint("select * from stdin")
	}
	if !first.isKeyword("select") {
		return nil, p.stop(first)
	}
	q := &ast.Query{Text: p.sql}

	if star := p.peek(); star.kind == tokStar {
		p.next()
		q.Select = []ast.SelectItem{{Span: star.span, Expr: &ast.Star{Span: star.span}}}
	} else {
		for {
			col, err := p.column()
			if err != nil {
				return nil, err
			}
			q.Select = append(q.Select, ast.SelectItem{Span: col.Span, Expr: col})
			if p.peek().kind != tokComma {
				break
			}
			p.next()
		}
	}

	if from := p.next(); !from.isKeyword("from") {
		return nil, p.stop(from)
	}
	table := p.next()
	if table.kind != tokIdent && table.kind != tokQuotedIdent {
		return nil, p.stop(table)
	}
	q.From = &ast.TableRef{Span: table.span, Name: ident(table)}
	q.Span = first.span.Cover(table.span)

	if p.peek().kind == tokSemicolon {
		p.next()
	}
	if rest := p.peek(); rest.kind != tokEOF {
		return nil, p.stop(rest)
	}
	return q, nil
}

// column reads one plain column name. A keyword that DuckDB does not take as a
// column stops the parse, so `select null from stdin` is not a column that the
// input lacks.
func (p *parser) column() (*ast.ColumnRef, error) {
	t := p.next()
	class := keyword.Lookup(t.text)
	plain := t.kind == tokIdent && (class == 0 || class&(keyword.Unreserved|keyword.ColumnName) != 0)
	if !plain && t.kind != tokQuotedIdent {
		return nil, p.stop(t)
	}
	return &ast.ColumnRef{Span: t.span, Path: []ast.Ident{ident(t)}}, nil
}

func ident(t token) ast.Ident {
	return ast.Ident{Span: t.span, Name: t.text, Quoted: t.kind == tokQuotedIdent}
}
