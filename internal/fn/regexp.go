package fn

import (
	"errors"
	"regexp"
	"regexp/syntax"
	"strconv"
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
		Bind: func(args []Operand) (*Impl, error) {
			return bindRegexp(regexpMatches, "regexp_matches(text, pattern [, 'options'])", args)
		},
	},
	{
		Name:    "regexp_extract",
		Usage:   "regexp_extract(text, pattern [, group] [, options])",
		Summary: "the part of the text that matches, or a group of it from 1 to 9; empty without a match",
		Bind:    bindRegexpExtract,
	},
	{
		Name:    "regexp_replace",
		Usage:   "regexp_replace(text, pattern, new [, options])",
		Summary: "the text with the first match replaced, or with the option 'g' every match; \\1 in new is group 1",
		Bind: func(args []Operand) (*Impl, error) {
			return bindRegexp(regexpReplace, "regexp_replace(text, pattern, new [, 'options'])", args)
		},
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
		eval: func(p *program, args []value.Value) (value.Value, error) {
			switch group := args[2]; {
			case group.IsNull():
				return p.extract(args[0], -1)
			case group.Int64() < 0 || group.Int64() > 9:
				return value.Null, noGroup(group.Int64())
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

func bindRegexpExtract(args []Operand) (*Impl, error) {
	const usage = "regexp_extract(text, pattern [, group] [, 'options'])"
	switch {
	case len(args) < 3 || args[2].Type.Kind == value.KindStringLiteral:
		return bindRegexp(regexpExtract, usage, args)
	case args[2].Type.Kind == value.KindList:
		return nil, diag.Errorf(diag.UnsupportedSyntax, "quern cannot give the groups of regexp_extract names in this version: write one call for each group, as in regexp_extract(text, pattern, 1)")
	}
	return bindRegexp(regexpExtractGroup, usage, args)
}

// bindRegexp stops at a mistake in the options, in the number of the group and in
// a pattern that the query writes before any row is read, as DuckDB does, and at
// two that DuckDB takes without a word (D-030 in docs/duckdb-differences.md). A
// pattern from the input that is not valid is left to the rows, also as in
// DuckDB.
func bindRegexp(f regexpFunc, usage string, args []Operand) (*Impl, error) {
	n, sig := len(f.params), params(f.params...)
	given := make([]value.Type, len(args))
	for i, a := range args {
		given[i] = a.Type
	}
	types, ok := sig.types(given[:min(n, len(args))])
	if !ok || len(args) > n+1 {
		return nil, sig.mismatch(usage, given)
	}
	c := &compiler{literal: given[1].Kind == value.KindStringLiteral}
	// DuckDB reads the pattern, the options and the group of these functions also
	// where a text is NULL in every row, and the result is NULL then. The stops of
	// quern alone (D-030) are for a result that is not.
	null := false
	for i, p := range f.params {
		null = null || p == textParam && args[i].isNull()
	}
	if len(args) == n+1 {
		if given[n].Kind != value.KindStringLiteral {
			return nil, diag.Errorf(diag.TypeMismatch, "the options of %s are letters in quotes in the query, such as 'i': write %s", f.name, usage)
		}
		types = append(types, value.VarcharType)
		var err error
		if c.options, err = f.readOptions(args[n].Const.Str()); err != nil {
			return nil, err
		}
	}
	withGroup := n == 3 && f.params[2] == smallCountParam
	if withGroup {
		if err := groupInRange(args[2]); err != nil {
			return nil, err
		}
	}
	// DuckDB reads the options and the group as it binds the call, and compiles
	// a pattern that the query writes before it reads a row (RegexInitLocalState
	// in DuckDB 2.0.1). So one that is not valid stops the query wherever the call
	// is, also where no row computes it, as in `where id < 0 and
	// regexp_matches(t, '(')`, and where a text is NULL in every row.
	if c.literal && args[1].Const != nil {
		if _, err := c.compiled(args[1].Const.Str()); err != nil {
			return nil, &Mistake{Arg: 1, Err: err}
		}
	}
	if len(args) == n+1 && !null {
		if err := f.everyLine(args); err != nil {
			return nil, err
		}
	}
	if withGroup && !null {
		if err := c.checkGroup(args); err != nil {
			return nil, err
		}
	}
	literals := c.literal && given[n-1].Kind == value.KindStringLiteral
	return &Impl{Params: types, Result: f.result, Scalar: Eager(func(args []value.Value) (value.Value, error) {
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
	// literal says that the query wrote the pattern, and that it does not come
	// from the input.
	literal bool
	options options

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
// without them, and not that ^ matches at every line (everyLine).
func (f regexpFunc) readOptions(written string) (options, error) {
	var opts options
	for _, o := range written {
		switch {
		case o == 'c' || o == 'i':
			opts.fold = o == 'i'
		case o == 'l':
			opts.literal = true
		case o == 'm' || o == 'n' || o == 'p' || o == 's':
			opts.newline = o == 's'
		case o == 'g' && f.option == o:
			opts.all = true
		case o == 'k' && f.option == o:
			opts.keep = true
		case o == ' ' || o == '\t' || o == '\n':
		case o == 'g':
			return opts, diag.Errorf(diag.SQLSyntax, "%s has no option 'g': only regexp_replace has it", f.name)
		case o == 'k':
			return opts, diag.Errorf(diag.SQLSyntax, "%s has no option 'k': only regexp_extract has it", f.name)
		default:
			return opts, diag.Errorf(diag.SQLSyntax, "%s has no option '%c': there are 'i' (ignore case), 'c' (do not), 's' (. matches a newline), 'l' (no special characters), 'g' in regexp_replace and 'k' in regexp_extract", f.name, o)
		}
	}
	return opts, nil
}

// everyLine stops at the options m and n, with which ^ and $ match at every line
// in other tools and not in DuckDB. The option p means that nowhere.
func (f regexpFunc) everyLine(args []Operand) error {
	at := len(args) - 1
	written := args[at].Const.Str()
	i := strings.IndexAny(written, "mn")
	if i < 0 {
		return nil
	}
	m := &Mistake{Arg: at, Err: diag.Errorf(diag.SQLSyntax,
		"the option '%c' of %s does not make ^ and $ match at every line, but only keeps . from matching a newline, as it does without the option: start the pattern with (?m) for every line", written[i], f.name)}
	if pattern := args[1]; pattern.Type.Kind == value.KindStringLiteral && !strings.Contains(written, "l") {
		m.Instead = map[int]string{1: quoted("(?m)" + strings.TrimPrefix(pattern.Const.Str(), "(?m)")), at: ""}
		if rest := strings.NewReplacer("m", "", "n", "").Replace(written); strings.TrimSpace(rest) != "" {
			m.Instead[at] = quoted(rest)
		}
	}
	return m
}

// groupInRange stops at a group that the query writes and that regexp_extract
// does not have, as DuckDB does (RegexExtractBind), also where a text is NULL in
// every row.
func groupInRange(arg Operand) error {
	if arg.Const == nil || arg.Const.IsNull() {
		return nil
	}
	if group := arg.Const.Int64(); group < 0 || group > 9 {
		return noGroup(group)
	}
	return nil
}

// checkGroup stops at a group that the query writes and that the pattern does
// not have, where the query writes the pattern too. With a number or a pattern
// from the input, a group that is not there gives an empty text, as in DuckDB.
// The caller has checked the range of the group and the pattern, and calls it
// only where the result can be other than NULL.
func (c *compiler) checkGroup(args []Operand) error {
	if args[2].Const == nil || args[2].Const.IsNull() || !c.literal || args[1].Const == nil {
		return nil
	}
	group := args[2].Const.Int64()
	p, err := c.program(args[1].Const.Str())
	if err != nil || group <= int64(p.re.NumSubexp()) {
		return nil
	}
	has := p.re.NumSubexp()
	m := &Mistake{Arg: 2, Instead: map[int]string{2: strconv.Itoa(has)}}
	switch has {
	case 0:
		m.Err = diag.Errorf(diag.SQLSyntax, "the pattern has no group, and regexp_extract asks for group %d: write 0 for the whole match, or put the part to extract in ( )", group)
	case 1:
		m.Err = diag.Errorf(diag.SQLSyntax, "the pattern has 1 group, and regexp_extract asks for group %d: write 1 for it, or 0 for the whole match", group)
	default:
		m.Err = diag.Errorf(diag.SQLSyntax, "the pattern has %d groups, and regexp_extract asks for group %d: write a group from 1 to %d, or 0 for the whole match", has, group, has)
	}
	return m
}

func noGroup(group int64) *diag.Error {
	return diag.Errorf(diag.SQLSyntax, "regexp_extract has no group %d: write 0 for the whole match, or a group from 1 to 9", group)
}

func (c *compiler) program(pattern string) (*program, error) {
	p, err := c.compiled(pattern)
	if err != nil {
		return nil, err
	}
	return p, nil
}

// compiled is program with the error as a *diag.Error.
func (c *compiler) compiled(pattern string) (*program, *diag.Error) {
	if c.last != nil && c.pattern == pattern {
		return c.last, nil
	}
	re, err := compile(pattern, c.options)
	if err != nil {
		if !c.literal && err.Kind == diag.SQLSyntax {
			err.Kind = diag.Conversion
		}
		return nil, err
	}
	c.pattern, c.last = pattern, &program{options: c.options, re: re}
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
		return nil, patternError(pattern, err, flags)
	}
	return re, nil
}

// patternError is the error of a pattern that is not valid. flags are the ones
// that the options put before the pattern, which an error about a parenthesis
// quotes with the whole pattern and which the query does not have.
func patternError(pattern string, err error, flags string) *diag.Error {
	why := err.Error()
	if se, ok := errors.AsType[*syntax.Error](err); ok {
		expr := se.Expr
		if expr == flags+pattern {
			expr = pattern
		}
		why = string(se.Code) + ": " + expr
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
			return diag.Errorf(diag.UnsupportedSyntax, `quern does not match one byte, the \C in the regular expression '%s': write . for one whole character`, pattern)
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
			return patternError(pattern, &syntax.Error{Code: syntax.ErrInvalidPerlOp, Expr: rest[:4]}, "")
		case strings.HasPrefix(rest, "(?<"):
			return diag.Errorf(diag.SQLSyntax, "the regular expression '%s' is not valid: a group with a name starts with (?P<", pattern)
		case strings.HasPrefix(rest, "(?P<"):
			name, _, ok := strings.Cut(rest[4:], ">")
			if ok && strings.ContainsFunc(name, func(r rune) bool { return r > unicode.MaxASCII }) {
				return diag.Errorf(diag.UnsupportedSyntax, "quern cannot read the name '%s' of a group in the regular expression '%s' in this version: write it in ASCII letters", name, pattern)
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
			return diag.Errorf(diag.SQLSyntax, `the new text '%s' of regexp_replace has \%c, and the pattern has %d groups: write a group that it has, or \\ for a backslash`, repl, repl[i], p.re.NumSubexp())
		}
	}
	return nil
}
