package fn

import (
	"errors"
	"regexp"
	"regexp/syntax"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

// regexpFuncs is the regexp family: functions that match text against a regular expression.
//
// DuckDB matches with RE2, whose syntax package regexp has too. checkPattern
// stops at the few patterns that only one of the two takes. One difference
// stays: RE2 refuses a pattern that compiles to more than its limit of memory,
// such as \pL{1000}, and package regexp runs it.
var regexpFuncs = Group{Family: FamilyRegexp, Funcs: []*Func{
	{
		Name:    "regexp_matches",
		Usage:   "regexp_matches(text, pattern [, options])",
		Summary: "whether a part of the text matches; the option 'i' ignores case",
		Bind: byType(func(args []value.Type) (*Impl, error) {
			return bindRegexp(regexpMatches, "regexp_matches(text, pattern [, 'options'])", args)
		}),
	},
	{
		Name:    "regexp_extract",
		Usage:   "regexp_extract(text, pattern [, group] [, options])",
		Summary: "the part of the text that matches, or a group of it from 1 to 9; empty without a match",
		Bind:    byType(bindRegexpExtract),
	},
	{
		Name:    "regexp_replace",
		Usage:   "regexp_replace(text, pattern, new [, options])",
		Summary: "the text with the first match replaced, or with the option 'g' every match; \\1 in new is group 1",
		Bind: byType(func(args []value.Type) (*Impl, error) {
			return bindRegexp(regexpReplace, "regexp_replace(text, pattern, new [, 'options'])", args)
		}),
	},
}}

// regexpFunc is a function with a pattern: the text is argument 0 and the
// pattern argument 1.
type regexpFunc struct {
	name string
	// params are the parameters without the options, which come last.
	params []param
	result value.Type
	// option is the one that only this function has, or 0.
	option rune
	// check, which may be nil, stops at a constant that is wrong in every row.
	check func(args []value.Value) error
	// eval sees neither a text nor a pattern that is NULL.
	eval func(p *program, args []value.Value) (value.Value, error)
}

var (
	regexpMatches = regexpFunc{
		name: "regexp_matches", params: []param{textParam, textParam}, result: value.BooleanType,
		eval: func(p *program, args []value.Value) (value.Value, error) {
			return value.Boolean(p.re.MatchString(args[0].Str())), nil
		},
	}
	regexpExtract = regexpFunc{
		name: "regexp_extract", params: []param{textParam, textParam}, result: value.VarcharType, option: 'k',
		eval: func(p *program, args []value.Value) (value.Value, error) { return p.extract(args[0], 0) },
	}
	regexpExtractGroup = regexpFunc{
		name: "regexp_extract", params: []param{textParam, textParam, smallCountParam}, result: value.VarcharType, option: 'k',
		check: func(args []value.Value) error {
			if group := args[2]; !group.IsNull() && (group.Int64() < 0 || group.Int64() > 9) {
				return diag.Errorf(diag.SQLSyntax, "regexp_extract has no group %d: write 0 for the whole match, or a group from 1 to 9", group.Int64())
			}
			return nil
		},
		eval: func(p *program, args []value.Value) (value.Value, error) {
			if args[2].IsNull() {
				return p.extract(args[0], -1)
			}
			return p.extract(args[0], int(args[2].Int64()))
		},
	}
	regexpReplace = regexpFunc{
		name: "regexp_replace", params: []param{textParam, textParam, textParam}, result: value.VarcharType, option: 'g',
		eval: func(p *program, args []value.Value) (value.Value, error) {
			if args[2].IsNull() {
				return value.Null, nil
			}
			return p.replace(args[0].Str(), args[2].Str())
		},
	}
)

func bindRegexpExtract(args []value.Type) (*Impl, error) {
	const usage = "regexp_extract(text, pattern [, group] [, 'options'])"
	switch {
	case len(args) < 3 || args[2].Kind == value.KindStringLiteral:
		return bindRegexp(regexpExtract, usage, args)
	case args[2].Kind == value.KindList:
		return nil, diag.Errorf(diag.UnsupportedSyntax, "regexp_extract with a list of names is not supported yet: write one call for each group").
			WithHint("regexp_extract(text, pattern, 1)")
	}
	return bindRegexp(regexpExtractGroup, usage, args)
}

func bindRegexp(f regexpFunc, usage string, args []value.Type) (*Impl, error) {
	n, sig := len(f.params), params(f.params...)
	types, ok := sig.types(args[:min(n, len(args))])
	if !ok || len(args) > n+1 {
		return nil, sig.mismatch(usage, args)
	}
	c := &compiler{f: f, literal: args[1].Kind == value.KindStringLiteral}
	if len(args) == n+1 {
		if args[n].Kind != value.KindStringLiteral {
			return nil, diag.Errorf(diag.TypeMismatch, "the options of %s are letters in quotes in the query, such as 'i': write %s", f.name, usage)
		}
		types = append(types, value.VarcharType)
	}
	literals := c.literal && args[n-1].Kind == value.KindStringLiteral
	return &Impl{Params: types, Result: f.result, Scalar: Eager(func(args []value.Value) (value.Value, error) {
		written := ""
		if len(args) > n {
			written = args[n].Str()
		}
		// DuckDB looks at the constants before the first row, so a mistake in one
		// is an error also where the text is NULL.
		if err := c.readOptions(written); err != nil {
			return value.Null, err
		}
		if f.check != nil {
			if err := f.check(args); err != nil {
				return value.Null, err
			}
		}
		if args[1].IsNull() || args[0].IsNull() && !c.literal {
			return value.Null, nil
		}
		p, err := c.program(args[1].Str())
		if err != nil || args[0].IsNull() {
			return value.Null, err
		}
		v, err := f.eval(p, args[:n])
		if de, ok := errors.AsType[*diag.Error](err); ok && !literals {
			de.Kind = diag.Conversion // a new text of the input is no mistake in the SQL
		}
		return v, err
	})}, nil
}

// compiler compiles the pattern of one call. It keeps the last one, because
// nearly every call has the same pattern for all rows.
type compiler struct {
	f regexpFunc
	// literal says that the query wrote the pattern, and that it does not come
	// from the input.
	literal bool
	options *options

	pattern string
	last    *program
}

// options are the letters after the pattern. fold is i, literal is l, newline is
// s, all is g and keep is k.
type options struct{ fold, literal, newline, all, keep bool }

// program is a compiled pattern with its options.
type program struct {
	options
	re *regexp.Regexp
}

// readOptions reads the options as DuckDB does: the later one of two that
// disagree counts. m, n and p say that . does not match a newline, which is so
// without them, and not that ^ matches at every line. The options are a literal,
// so one reading is for all rows.
func (c *compiler) readOptions(written string) error {
	if c.options != nil {
		return nil
	}
	var opts options
	for _, o := range written {
		switch {
		case o == 'c' || o == 'i':
			opts.fold = o == 'i'
		case o == 'l':
			opts.literal = true
		case o == 'm' || o == 'n' || o == 'p' || o == 's':
			opts.newline = o == 's'
		case o == 'g' && c.f.option == o:
			opts.all = true
		case o == 'k' && c.f.option == o:
			opts.keep = true
		case o == ' ' || o == '\t' || o == '\n':
		case o == 'g':
			return diag.Errorf(diag.SQLSyntax, "%s has no option 'g': only regexp_replace has it", c.f.name)
		case o == 'k':
			return diag.Errorf(diag.SQLSyntax, "%s has no option 'k': only regexp_extract has it", c.f.name)
		default:
			return diag.Errorf(diag.SQLSyntax, "%s has no option '%c': there are 'i' (ignore case), 'c' (do not), 's' (. matches a newline), 'l' (no special characters), 'g' in regexp_replace and 'k' in regexp_extract", c.f.name, o)
		}
	}
	c.options = &opts
	return nil
}

func (c *compiler) program(pattern string) (*program, error) {
	if c.last != nil && c.pattern == pattern {
		return c.last, nil
	}
	re, err := compile(pattern, *c.options)
	if err != nil {
		if !c.literal && err.Kind == diag.SQLSyntax {
			err.Kind = diag.Conversion
		}
		return nil, err
	}
	c.pattern, c.last = pattern, &program{options: *c.options, re: re}
	return c.last, nil
}

func compile(pattern string, opts options) (*regexp.Regexp, *diag.Error) {
	if opts.literal {
		pattern = regexp.QuoteMeta(pattern)
	} else if err := checkPattern(pattern); err != nil {
		return nil, err
	}
	flags := ""
	if opts.fold {
		flags += "(?i)"
	}
	if opts.newline {
		flags += "(?s)"
	}
	re, err := regexp.Compile(flags + pattern)
	if err != nil {
		return nil, patternError(pattern, err)
	}
	return re, nil
}

func patternError(pattern string, err error) *diag.Error {
	why := err.Error()
	if se, ok := errors.AsType[*syntax.Error](err); ok {
		why = string(se.Code) + ": " + se.Expr
		switch {
		case se.Code == syntax.ErrInvalidPerlOp:
			why = "there is no " + se.Expr + "…): look-ahead, look-behind and other extensions of Perl do not exist"
		case se.Code == syntax.ErrInvalidEscape && len(se.Expr) == 2 && asciiDigit(se.Expr[1]):
			why = "there is no " + se.Expr + ": a pattern cannot refer to its own groups"
		}
	}
	return diag.Errorf(diag.SQLSyntax, "the regular expression '%s' is not valid: %s", pattern, why)
}

func asciiDigit(c byte) bool { return c >= '0' && c <= '9' }

// checkPattern stops at what package regexp reads and RE2 in DuckDB 2.0.1 does
// not, and at what only RE2 reads. It leaves any other error to package regexp.
func checkPattern(pattern string) *diag.Error {
	class := false
	for i := 0; i < len(pattern); i++ {
		rest := pattern[i:]
		switch {
		case strings.HasPrefix(rest, `\Q`) && !class:
			end := strings.Index(rest, `\E`)
			if end < 0 {
				return nil
			}
			i += end + 1
		case strings.HasPrefix(rest, `\C`) && !class:
			return diag.Errorf(diag.UnsupportedSyntax, `\C in the regular expression '%s' is not supported: it matches one byte, and quern matches whole characters`, pattern)
		case strings.HasPrefix(rest, `\p`) || strings.HasPrefix(rest, `\P`):
			if name, ok := className(rest[2:]); ok && !isRE2Class(name) {
				return diag.Errorf(diag.SQLSyntax, `the regular expression '%s' is not valid: there is no class of characters '%s'; there are the categories such as \p{L} and \p{Lu}, and the scripts such as \p{Greek}`, pattern, name)
			}
			i++
		case rest[0] == '\\':
			i++
		case class:
			switch {
			case strings.HasPrefix(rest, "[:"):
				if end := strings.Index(rest, ":]"); end > 0 {
					i += end + 1
				}
			case rest[0] == ']':
				class = false
			}
		case rest[0] == '[':
			class = true
			if strings.HasPrefix(rest[1:], "^") {
				i++
			}
			if strings.HasPrefix(pattern[i+1:], "]") { // the first one is a character
				i++
			}
		case strings.HasPrefix(rest, "(?<=") || strings.HasPrefix(rest, "(?<!"):
			return patternError(pattern, &syntax.Error{Code: syntax.ErrInvalidPerlOp, Expr: rest[:4]})
		case strings.HasPrefix(rest, "(?<"):
			return diag.Errorf(diag.SQLSyntax, "the regular expression '%s' is not valid: a group with a name starts with (?P<", pattern)
		case strings.HasPrefix(rest, "(?P<"):
			name, _, ok := strings.Cut(rest[4:], ">")
			if ok && strings.ContainsFunc(name, func(r rune) bool { return r > unicode.MaxASCII }) {
				return diag.Errorf(diag.UnsupportedSyntax, "the name '%s' of a group in the regular expression '%s' is not supported: write it in ASCII letters", name, pattern)
			}
		}
	}
	return nil
}

// className returns the name after \p or \P: one letter, or what is between the
// braces, without the ^ that negates it.
func className(rest string) (string, bool) {
	if !strings.HasPrefix(rest, "{") {
		r, size := utf8.DecodeRuneInString(rest)
		return string(r), size > 0
	}
	name, _, ok := strings.Cut(rest[1:], "}")
	return strings.TrimPrefix(name, "^"), ok
}

// isRE2Class reports whether RE2 knows a class of Unicode. Package regexp also
// takes the long names, such as Letter, and any case.
func isRE2Class(name string) bool {
	switch name {
	case "Any":
		return true
	case "Cn", "LC":
		return false
	}
	return unicode.Categories[name] != nil || unicode.Scripts[name] != nil
}

// extract returns a group of the first match. It is an empty text if there is no
// match, no such group in the pattern, or nothing in the group. With the option k
// it is the whole text in the first two cases.
func (p *program) extract(text value.Value, group int) (value.Value, error) {
	s := text.Str()
	if group >= 0 && group <= p.re.NumSubexp() {
		if at := p.re.FindStringSubmatchIndex(s); at != nil {
			if at[2*group] < 0 {
				return value.Varchar(""), nil
			}
			return value.Varchar(s[at[2*group]:at[2*group+1]]), nil
		}
	}
	if p.keep {
		return value.Varchar(s), nil
	}
	return value.Varchar(""), nil
}

// replace puts repl in place of the first match, or of every match. In repl, \1
// is group 1, \0 the whole match and \\ a backslash.
func (p *program) replace(s, repl string) (value.Value, error) {
	if err := p.checkNew(repl); err != nil {
		return value.Null, err
	}
	matches := 1
	if p.all {
		matches = -1
	}
	var b strings.Builder
	end := 0
	for _, at := range p.re.FindAllStringSubmatchIndex(s, matches) {
		b.WriteString(s[end:at[0]])
		end = at[1]
		for i := 0; i < len(repl); i++ {
			if repl[i] != '\\' {
				b.WriteByte(repl[i])
				continue
			}
			i++
			if repl[i] == '\\' {
				b.WriteByte('\\')
			} else if group := 2 * int(repl[i]-'0'); at[group] >= 0 {
				b.WriteString(s[at[group]:at[group+1]])
			}
		}
	}
	b.WriteString(s[end:])
	return value.Varchar(b.String()), nil
}

func (p *program) checkNew(repl string) error {
	for i := 0; i < len(repl); i++ {
		if repl[i] != '\\' {
			continue
		}
		i++
		switch {
		case i < len(repl) && repl[i] == '\\':
		case i == len(repl) || !asciiDigit(repl[i]):
			return diag.Errorf(diag.SQLSyntax, `the new text '%s' of regexp_replace has a \ without a digit: \1 is group 1, \0 the whole match, and \\ a backslash`, repl)
		case int(repl[i]-'0') > p.re.NumSubexp():
			return diag.Errorf(diag.SQLSyntax, `the new text '%s' of regexp_replace has \%c, and the pattern has %d groups`, repl, repl[i], p.re.NumSubexp())
		}
	}
	return nil
}
