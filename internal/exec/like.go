package exec

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

func (c compiler) like(e *plan.Like) (evaluator, error) {
	exprs := []plan.Expr{e.X, e.Pattern}
	if e.Escape != nil {
		exprs = append(exprs, e.Escape)
	}
	args, err := c.compileAll(exprs...)
	if err != nil {
		return nil, err
	}
	if alwaysNull(e.X) {
		return null, nil
	}
	if e.IgnoreCase {
		for i, eval := range args {
			args[i] = lowered(eval)
			if constant(exprs[i]) {
				args[i] = c.once(args[i])
			}
		}
	}
	return func(row []value.Value) (value.Value, error) {
		var vals [3]value.Value
		for i, eval := range args {
			v, err := eval(row)
			if err != nil {
				return value.Null, err
			}
			vals[i] = v
		}
		x, pattern, escape := vals[0], vals[1], vals[2]
		if x.IsNull() || pattern.IsNull() || e.Escape != nil && escape.IsNull() {
			return value.Null, nil
		}
		if len(escape.Str()) > 1 {
			return value.Null, diag.Errorf(diag.SQLSyntax, "the text after ESCAPE is one ASCII character, or empty, and '%s' is neither: write one character, as in escape '\\'", escape.Str()).At(e.Escape.Pos())
		}
		found, ok := like(x.Str(), pattern.Str(), escape.Str())
		if !ok {
			return value.Null, diag.Errorf(diag.SQLSyntax, "the pattern ends with its escape character %s, which needs a character after it: write %s%s for the character itself", escape.Str(), escape.Str(), escape.Str()).At(e.Pattern.Pos())
		}
		return value.Boolean(found != e.Negated), nil
	}, nil
}

// lowered is a text in lower case. ILIKE compares both sides that way, and it
// takes one character for each, as utf8proc in DuckDB does.
func lowered(eval evaluator) evaluator {
	return func(row []value.Value) (value.Value, error) {
		v, err := eval(row)
		if err != nil || v.IsNull() {
			return v, err
		}
		return value.Varchar(strings.Map(unicode.ToLower, v.Str())), nil
	}
}

// like reports whether pattern matches all of s, as TemplatedLikeOperator in
// DuckDB 2.0.1's src/function/scalar/string/like.cpp does: % is any run of
// characters, _ is one, and the character after escape is itself. An empty
// escape is none, and a backslash is then an ordinary character.
//
// ok is false when the pattern ends with its escape character and the match gets
// that far. DuckDB does not look at a pattern before it, so `'zz' like 'a$' escape
// '$'` is false and no error.
func like(s, pattern, escape string) (found, ok bool) {
	p, at := 0, 0
	// Where to go on after a mismatch: behind the last %, one character further.
	again, retryP, retryAt := false, 0, 0
	for at < len(s) {
		if p < len(pattern) {
			switch {
			case escape != "" && pattern[p] == escape[0]:
				if p+1 == len(pattern) {
					return false, false
				}
				if pattern[p+1] == s[at] {
					p, at = p+2, at+1
					continue
				}
			case pattern[p] == '_':
				p, at = p+1, at+1
				for at < len(s) && !utf8.RuneStart(s[at]) {
					at++
				}
				continue
			case pattern[p] == '%':
				for p < len(pattern) && pattern[p] == '%' {
					p++
				}
				if p == len(pattern) {
					return true, true
				}
				again, retryP, retryAt = true, p, at
				continue
			case pattern[p] == s[at]:
				p, at = p+1, at+1
				continue
			}
		}
		if !again {
			return false, true
		}
		retryAt++
		p, at = retryP, retryAt
	}
	for p < len(pattern) {
		if escape != "" && pattern[p] == escape[0] {
			// The escaped character has nothing left to match.
			return false, p+1 < len(pattern)
		}
		if pattern[p] != '%' {
			return false, true
		}
		p++
	}
	return true, true
}
