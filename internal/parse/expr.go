package parse

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/keyword"
)

// The functions below are the levels of an expression, the loosest first, with
// the names that the grammar of DuckDB gives them:
//
//	logical     OR, then AND
//	not         NOT
//	predicate   IS NULL, IS TRUE and IS FALSE, and what may follow them (IsExpression)
//	distinct    IS DISTINCT FROM
//	comparison  = != < <= > >=
//	membership  IN, LIKE and ILIKE (BetweenInLikeExpression)
//	quantified  -> and ->>, then = ANY (OtherOperatorExpression)
//	operand     the sign
//	primary     a value, a name, a call, parentheses, then .field, [index] and ::type
//
// Each starts its node at the first token it reads. A parenthesis in front of
// an operand is thereby in the span of the operator and not in the span of the
// operand, as package ast wants it.

// maxDepth is how deep an expression can nest. DuckDB stops at 1000
// (max_expression_depth) and counts some levels differently, by one or two in
// all. This limit is higher by more than that, so it stops no query that DuckDB
// runs.
const maxDepth = 1100

var comparisons = map[string]ast.BinaryOp{
	"=": ast.OpEq, "==": ast.OpEq, "!=": ast.OpNe, "<>": ast.OpNe,
	"<": ast.OpLt, "<=": ast.OpLe, ">": ast.OpGt, ">=": ast.OpGe,
}

// enter goes levels deeper into the expression that starts at t, or stops at
// maxDepth. The caller gives the levels back with p.depth -= levels.
func (p *parser) enter(t token, levels int) error {
	p.depth += levels
	if p.depth > maxDepth {
		return diag.Errorf(diag.SQLSyntax, "the expression is nested more than %d levels deep, where quern stops reading: write it with fewer parentheses", maxDepth).At(t.span)
	}
	return nil
}

func (p *parser) expr() (ast.Expr, error) {
	if err := p.enter(p.peek(), 1); err != nil {
		return nil, err
	}
	defer func() { p.depth-- }()
	return p.logical(ast.OpOr, "or", func() (ast.Expr, error) {
		return p.logical(ast.OpAnd, "and", p.not)
	})
}

func (p *parser) logical(op ast.BinaryOp, word string, operand func() (ast.Expr, error)) (ast.Expr, error) {
	start := p.peek().span.Offset
	left, err := operand()
	if err != nil {
		return nil, err
	}
	for {
		t := p.peek()
		if !p.accept(word) {
			return left, nil
		}
		right, err := operand()
		if err != nil {
			return nil, err
		}
		left = &ast.Binary{Span: p.since(start), OpSpan: t.span, Op: op, Left: left, Right: right}
	}
}

func (p *parser) not() (ast.Expr, error) { return p.negated(p.predicate) }

// negated reads any number of NOT and the operand after them. NOT takes a value,
// which can start with what bothWaysAt reports, as in `not -n` and `not not
// null`. Before what goes on with a value, the word is a name, as in `where not
// is null`. Before what ends a value, it is kept, and its value is missing, as a
// shell variable that is empty leaves it in `where not $condition`: the error
// says so.
func (p *parser) negated(operand func() (ast.Expr, error)) (ast.Expr, error) {
	return p.prefixed(ast.OpNot, func(t token) bool { return t.is("not") && !p.goesOn(1) }, operand)
}

// prefixed reads any number of prefix operators and what they stand in front
// of.
func (p *parser) prefixed(op ast.UnaryOp, isPrefix func(token) bool, operand func() (ast.Expr, error)) (ast.Expr, error) {
	var starts []int
	defer func() { p.depth -= len(starts) }()
	for isPrefix(p.peek()) {
		t := p.next()
		starts = append(starts, t.span.Offset)
		if err := p.enter(t, 1); err != nil {
			return nil, err
		}
	}
	x, err := operand()
	if err != nil {
		return nil, err
	}
	for i := len(starts) - 1; i >= 0; i-- {
		x = &ast.Unary{Span: p.since(starts[i]), Op: op, X: x}
	}
	return x, nil
}

func (p *parser) predicate() (ast.Expr, error) {
	start := p.peek().span.Offset
	x, err := p.tested()
	if err != nil || !p.quantifierAhead() {
		return x, err
	}
	// The operand in front of `= any` has taken every one that it can, so this
	// one follows an IN. DuckDB reads it only after a test.
	left := p.since(start)
	return nil, diag.Errorf(diag.SQLSyntax, "%s %s cannot follow IN: put what is in front of it in parentheses", p.peek().text, strings.ToUpper(p.peekAt(1).text)).
		At(left).
		WithHint(p.rewrite(left, "("+p.sql[left.Offset:left.End()]+")"))
}

// tested reads an operand, the tests after it, and what may follow a test. It
// leaves a `= any` that follows an IN, and no test, to the caller.
func (p *parser) tested() (ast.Expr, error) {
	start := p.peek().span.Offset
	x, err := p.distinct()
	if err != nil {
		return nil, err
	}
	// Once a test such as IS NULL has been read, comparisons may follow it in any
	// number, as long as two of a kind do not meet: `a is null = b is null`. A
	// cast after the test converts its result: `a is null::varchar`.
	const (
		nothing = iota
		test
		comparison
		distinct
		other
	)
	for last, links := nothing, 0; ; links++ {
		t := p.peek()
		if err := p.enter(t, links); err != nil {
			return nil, err
		}
		p.depth -= links
		if tested := p.test(start, x); tested != nil {
			x, last = tested, test
			continue
		}
		_, ok := comparisons[t.text]
		switch {
		case last == nothing:
			return x, p.badTest()
		case t.isOp("::"):
			x, err = p.castTo(start, x)
			last = other
		case p.quantifierAhead():
			x, err = p.equalsAny(start, x)
			last = other
		case t.kind == tokOp && ok:
			if last == comparison {
				return nil, p.chained(t)
			}
			x, err = p.compare(start, x)
			last = comparison
		case p.distinctAhead():
			if last == distinct {
				return nil, p.chained(t)
			}
			x, err = p.distinctFrom(start, x)
			last = distinct
		default:
			return x, p.badTest()
		}
		if err != nil {
			return nil, err
		}
	}
}

// test reads IS [NOT] TRUE, FALSE or NULL after x, which started at start. It
// is nil if none is next.
func (p *parser) test(start int, x ast.Expr) ast.Expr {
	if isNot, ok := p.nullTest(); ok {
		return &ast.IsNull{Span: p.since(start), X: x, Not: isNot}
	}
	word, length := p.peekAt(1), 2
	isNot := word.is("not")
	if isNot {
		word, length = p.peekAt(2), 3
	}
	if !p.peek().is("is") || !word.is("true") && !word.is("false") {
		return nil
	}
	for range length {
		p.next()
	}
	return &ast.IsBool{Span: p.since(start), X: x, Value: word.is("true"), Not: isNot}
}

// nullTest reads IS [NOT] NULL in any of its spellings, if it is next.
func (p *parser) nullTest() (isNot, ok bool) {
	t, second, third := p.peek(), p.peekAt(1), p.peekAt(2)
	length := 0
	switch {
	case t.is("isnull"):
		length = 1
	case t.is("notnull"):
		length, isNot = 1, true
	case t.is("not") && second.is("null"):
		length, isNot = 2, true
	case t.is("is") && isNull(second):
		length = 2
	case t.is("is") && second.is("not") && isNull(third):
		length, isNot = 3, true
	}
	for range length {
		p.next()
	}
	return isNot, length > 0
}

// isNull reports what IS NULL ends with. DuckDB reads UNKNOWN as NULL.
func isNull(t token) bool { return t.is("null") || t.is("unknown") }

// badTest is the error for an IS that no test follows. It is nil if the next
// token is no IS.
func (p *parser) badTest() error {
	is := p.peek()
	if !is.is("is") {
		return nil
	}
	word, equal := is.span, "="
	t, n := p.peekAt(1), 1
	if t.is("not") {
		word, equal = is.span.Cover(t.span), "is distinct from"
		t, n = p.peekAt(2), 2
	}
	if t.is("distinct") {
		return p.expected(p.peekAt(n+1), "FROM after IS DISTINCT")
	}
	err := diag.Errorf(diag.SQLSyntax, "IS compares only with NULL, TRUE, FALSE and DISTINCT FROM").At(word)
	if t.kind != tokString && t.kind != tokNumber && !isColumn(t) {
		return err
	}
	asEqual := p.rewrite(word, equal)
	// With = for IS, the word after it is a column. Where the query then stops at
	// the next word, as `done is nott true` does, the word is no column, and the
	// correction of `done = nott true` would be `done = not true`, which leaves
	// out the rows where done is NULL. So the word is corrected, and IS stays.
	// In a select list the next word can read as an alias: then the one after it stops.
	// A word that the caller knows to be no column is no column either.
	absent := p.absent != nil && !p.peekAt(n+1).isOp(".") && p.absent(t.text)
	if shift := len(equal) - word.Length; t.kind == tokWord && (absent || p.stopsAt(asEqual, p.peekAt(n+1).span.Offset+shift, p.peekAt(n+2).span.Offset+shift)) {
		if meant, fixed, _ := p.slipOf(t, afterIs); len(meant) > 0 {
			err.Message += ". " + p.quote(t) + " is close to " + strings.Join(meant, " and ")
			err.Hint = fixed
			return err
		}
	}
	err.Hint = asEqual
	return err
}

// afterIs are the words that can follow IS.
var afterIs = []string{"not", "null", "true", "false", "distinct"}

// stopsAt reports that the query sql, read as it is, stops at offset. It reads
// the query once: the reader corrects nothing, and a reader that corrects
// nothing does not ask, or a query with an IS in each condition would be read
// once more for each of them.
func (p *parser) stopsAt(sql string, offset ...int) bool {
	if p.nested >= maxNested {
		return false
	}
	_, _, err := read(sql, p.known, maxNested)
	stop, _ := errors.AsType[*diag.Error](err)
	return stop != nil && stop.Span != nil && slices.Contains(offset, stop.Span.Offset)
}

// stops returns the offset where the query sql, read as it is, stops: its length
// if it is read to the end, and -1 if nothing says where. Like stopsAt, it reads
// the query once.
func (p *parser) stops(sql string) int {
	if p.nested >= maxNested {
		return -1
	}
	_, _, err := read(sql, p.known, maxNested)
	stop, isError := errors.AsType[*diag.Error](err)
	switch {
	case err == nil:
		return len(sql)
	case isError && stop.Span != nil:
		return stop.Span.Offset
	}
	return -1
}

// distinctAhead reports that IS [NOT] DISTINCT FROM is next.
func (p *parser) distinctAhead() bool {
	n := 1
	if p.peekAt(1).is("not") {
		n = 2
	}
	return p.peek().is("is") && p.peekAt(n).is("distinct") && p.peekAt(n+1).is("from")
}

func (p *parser) distinct() (ast.Expr, error) {
	start := p.peek().span.Offset
	x, err := p.comparison()
	if err != nil || !p.distinctAhead() {
		return x, err
	}
	if x, err = p.distinctFrom(start, x); err != nil {
		return nil, err
	}
	if t := p.peek(); p.distinctAhead() {
		return nil, p.chained(t)
	}
	return x, nil
}

// distinctFrom reads IS [NOT] DISTINCT FROM and what follows it. left started
// at start.
func (p *parser) distinctFrom(start int, left ast.Expr) (ast.Expr, error) {
	at, op := p.next().span.Offset, ast.OpDistinct
	if p.accept("not") {
		op = ast.OpNotDistinct
	}
	p.next()
	p.next()
	opSpan := p.since(at)
	right, err := p.comparison()
	if err != nil {
		return nil, err
	}
	return &ast.Binary{Span: p.since(start), OpSpan: opSpan, Op: op, Left: left, Right: right}, nil
}

func (p *parser) comparison() (ast.Expr, error) {
	start := p.peek().span.Offset
	x, err := p.membership()
	if err != nil {
		return nil, err
	}
	first := p.peek()
	if _, ok := comparisons[first.text]; first.kind != tokOp || !ok || p.quantifierAhead() {
		return x, nil
	}
	if x, err = p.compare(start, x); err != nil {
		return nil, err
	}
	second := p.peek()
	if _, ok := comparisons[second.text]; second.kind != tokOp || !ok || p.quantifierAhead() {
		return x, nil
	}
	chained := p.chained(second)
	isOrder := func(t token) bool { return t.text[0] == '<' || t.text[0] == '>' }
	if isOrder(first) && isOrder(second) {
		chained.Hint = p.splitChain(start, first)
	}
	return nil, chained
}

// splitChain returns the query with `a < b < c` as `(a < b and b < c)`, or "" if
// what follows is no operand or one more comparison. The chain starts at start,
// first is its first operator, and the second one is next. The parentheses keep
// `not a < b < c` one condition.
func (p *parser) splitChain(start int, first token) string {
	left, middle := p.sql[start:p.end], strings.TrimSpace(p.sql[first.span.End():p.end])
	second := p.next()
	if _, bad := p.membership(); bad != nil {
		return ""
	}
	if t := p.peek(); t.kind == tokOp && comparisons[t.text] != 0 {
		return ""
	}
	return p.rewrite(p.since(start), "("+left+" and "+middle+" "+p.sql[second.span.Offset:p.end]+")")
}

// chained is the error for the comparison operator t, which is next, after a
// comparison.
func (p *parser) chained(t token) *diag.Error {
	return diag.Errorf(diag.SQLSyntax, "comparisons cannot be chained: join them with AND, or put one in parentheses").At(t.span)
}

// compare reads the comparison operator that is next and what follows it. left
// started at start.
func (p *parser) compare(start int, left ast.Expr) (ast.Expr, error) {
	op := p.next()
	operand := p.membership
	if p.peek().is("not") {
		// NOT is looser than the comparison, so it takes all that follows it:
		// `a = not b = c` is `a = (not (b = c))`. Only a `= any` after an IN is
		// left. It belongs to a test in front of all this, if there is one:
		// `a is null = not b in (1) = any(c)`.
		operand = func() (ast.Expr, error) { return p.negated(p.tested) }
	}
	right, err := operand()
	if err != nil {
		return nil, err
	}
	return &ast.Binary{Span: p.since(start), OpSpan: op.span, Op: comparisons[op.text], Left: left, Right: right}, nil
}

// quantifierAhead reports that a comparison operator and ANY, SOME or ALL are
// next: `'x' = any(repos)`. The word takes a value, which can start with what
// bothWaysAt reports, as in `n = any [1, 2]`. Before what goes on with a value,
// the word is a name, as in `n = all is null`. Before what ends a value, the
// word is kept, and its value is missing, as a shell variable that is empty
// leaves it in `n = any $ids`: the error says so.
func (p *parser) quantifierAhead() bool {
	op, word := p.peek(), p.peekAt(1)
	return op.kind == tokOp && comparisons[op.text] != 0 && (word.is("any") || word.is("some") || word.is("all")) && !p.goesOn(2)
}

// quantified reads an operand, the arrows after it (arrow.go) and the
// `= any(list)` after them. DuckDB counts both among the operators, which bind
// tighter than a comparison: `n < 2 = any(flags)` is `n < (2 = any(flags))`.
//
// A second = ANY right after the first is an error. DuckDB reads
// `a = any(b) = any(c)` and silently drops the `= any(c)`.
func (p *parser) quantified() (ast.Expr, error) {
	start := p.peek().span.Offset
	x, err := p.operand()
	if err == nil {
		x, err = p.arrowTails(start, x)
	}
	if err != nil || !p.quantifierAhead() {
		return x, err
	}
	if x, err = p.equalsAny(start, x); err != nil || !p.quantifierAhead() {
		return x, err
	}
	first := p.since(start)
	return nil, cannot(p.peek().span.Cover(p.peekAt(1).span), "read "+strings.ToUpper(p.peekAt(1).text)+" right after = ANY", "put the first one in parentheses").
		WithHint(p.rewrite(first, "("+p.sql[first.Offset:first.End()]+")"))
}

// equalsAny reads `= any` and the list. x started at start. Any other operator
// or quantifier is an error.
func (p *parser) equalsAny(start int, x ast.Expr) (ast.Expr, error) {
	op, word := p.next(), p.next()
	if comparisons[op.text] != ast.OpEq || !word.is("any") {
		return nil, p.otherQuantifier(start, op, word)
	}
	if open := p.peek(); open.isOp("(") && p.queryAhead(1) {
		// The rows of the query, and not a list that it gives, as IN (select …).
		return nil, p.queryInside(0, open.span, "run a query inside a query")
	}
	list, err := p.operand()
	if err != nil {
		return nil, err
	}
	return &ast.EqualsAny{Span: p.since(start), X: x, List: list}, nil
}

func (p *parser) membership() (ast.Expr, error) {
	start := p.peek().span.Offset
	x, err := p.quantified()
	if err != nil {
		return nil, err
	}
	for links := 1; ; links++ {
		t := p.peek()
		isNot := t.is("not")
		if isNot {
			t = p.peekAt(1)
		}
		if err := p.enter(t, links); err != nil {
			return nil, err
		}
		p.depth -= links
		switch {
		case t.is("in"):
			if isNot {
				p.next()
			}
			if x, err = p.in(start, x, isNot); err != nil {
				return nil, err
			}
		case !isNot && t.isOp("::"):
			// Only an IN leaves a cast here, and the cast converts its result.
			if x, err = p.castTo(start, x); err != nil {
				return nil, err
			}
		case t.is("like"), t.is("ilike"):
			if isNot {
				p.next()
			}
			p.next()
			like := &ast.Like{X: x, Not: isNot, IgnoreCase: t.is("ilike")}
			if like.Pattern, err = p.quantified(); err != nil {
				return nil, err
			}
			if p.accept("escape") {
				if like.Escape, err = p.quantified(); err != nil {
					return nil, err
				}
			}
			like.Span = p.since(start)
			return like, nil
		case t.is("between"):
			return nil, p.between(start, isNot)
		case t.is("glob"), t.is("similar"):
			return nil, p.pattern(start, isNot, t)
		case isNot && operators[t.text] != "":
			return nil, p.operatorError(t)
		case isNot && !t.is("null"):
			return nil, p.expected(t, "IN, LIKE or NULL after NOT")
		default:
			return x, nil
		}
	}
}

// in reads IN and the list in parentheses or the value after it. x started at
// start. NOT is read already if isNot is set.
func (p *parser) in(start int, x ast.Expr, isNot bool) (ast.Expr, error) {
	in, open := p.next(), p.peek()
	switch {
	case !open.isOp("("):
		right, err := p.quantified()
		if err != nil {
			return nil, err
		}
		if text, ok := right.(*ast.Literal); ok && text.Kind == ast.LiteralString {
			return &ast.InText{Span: p.since(start), X: x, Text: text, Not: isNot}, nil
		}
		// DuckDB takes a list here, `'x' in tags`, and also a text. Only the binder
		// knows the type of the value: it takes a list, and stops at a text (D-033)
		// and at any other value, as `n in 5` is, in one way for all of them.
		return &ast.InList{Span: p.since(start), In: in.span, X: x, List: right, Not: isNot}, nil
	case p.queryAhead(1):
		return nil, p.queryInside(0, open.span, "run a query inside a query")
	case p.peekAt(1).isOp(")"):
		return nil, cannot(open.span, "read IN with an empty list", "no value is in it, so leave the condition out if it has NOT, and expect no row if it does not")
	}
	p.next()
	list, err := p.list(open, "")
	if err != nil {
		return nil, err
	}
	return &ast.In{Span: p.since(start), X: x, List: list, Not: isNot}, nil
}

// between is the error for BETWEEN. Its hint says the same with >= and <=. The
// value in front of it starts at start and ends at p.end. A bound takes the
// arrows after it, as in DuckDB: `between 'a' and meta->>'k'`.
func (p *parser) between(start int, isNot bool) error {
	left := p.sql[start:p.end]
	at := p.peek().span.Offset
	if isNot {
		p.next()
	}
	p.next()
	err := cannot(p.since(at), "read BETWEEN", "a >= 1 and a <= 5 is another way to write a between 1 and 5")
	p.accept("asymmetric")
	at = p.peek().span.Offset
	if _, bad := p.quantified(); bad != nil {
		return p.dateOr(bad, err)
	}
	low := p.sql[at:p.end]
	if !p.accept("and") {
		return err
	}
	at = p.peek().span.Offset
	if _, bad := p.quantified(); bad != nil {
		return p.dateOr(bad, err)
	}
	high := p.sql[at:p.end]
	if isNot {
		return err.WithHint(p.rewrite(p.since(start), "("+left+" < "+low+" or "+left+" > "+high+")"))
	}
	return err.WithHint(p.rewrite(p.since(start), "("+left+" >= "+low+" and "+left+" <= "+high+")"))
}

// dateOr returns bad, the error of an operand of BETWEEN, if it is the one for a
// date without its quotes, and else err, the error for BETWEEN. With the quotes
// the query is read, and without them the other way to write BETWEEN is of no
// use.
func (p *parser) dateOr(bad error, err *diag.Error) error {
	if de, ok := errors.AsType[*diag.Error](bad); ok && de == p.undated {
		return bad
	}
	return err
}

// list reads the entries up to the closing parenthesis. open, the opening one,
// is already read. The last entry may have a comma after it. call is the name
// of the function whose arguments these are, or "".
func (p *parser) list(open token, call string) ([]ast.Expr, error) {
	var entries []ast.Expr
	for {
		x, err := p.expr()
		if err != nil {
			return nil, err
		}
		entries = append(entries, x)
		comma := p.acceptOp(",")
		if p.acceptOp(")") {
			return entries, nil
		}
		if comma {
			continue
		}
		t := p.peek()
		if call != "" && t.kind == tokWord && inCall[strings.ToLower(t.text)] {
			return nil, p.insideCall(open, t, call)
		}
		return nil, p.unclosed(open, t, "a comma or )")
	}
}

// inCall are the words that DuckDB allows after an argument.
var inCall = words("order ignore respect from for placing")

// startingAt returns the query from the token t on as a message can hold it:
// enough to find the place in what was typed.
func (p *parser) startingAt(t token) string {
	const most = 20
	text := p.sql[t.span.Offset:]
	if runes := []rune(text); len(runes) > most {
		text = string(runes[:most]) + "…"
	}
	return "`" + text + "`"
}

// unclosed is the error for a token that stands where want, the way to go on
// inside the parentheses or brackets that start at open, should.
func (p *parser) unclosed(open, t token, want string) error {
	if t.kind == tokEOF || t.kind == tokSemicolon {
		closing := map[string]string{"(": ")", "[": "]", "{": "}"}[open.text]
		return diag.Errorf(diag.SQLSyntax, "the %s that opens at %s is never closed: add the %s that closes it", open.text, p.startingAt(open), closing).At(open.span)
	}
	return p.unexpected(t, want)
}

func (p *parser) operand() (ast.Expr, error) { return p.operandFrom(p.peek().span.Offset) }

// operandFrom is operand, where what an operator after it takes as its left side
// starts at start.
func (p *parser) operandFrom(start int) (ast.Expr, error) {
	x, err := p.prefixed(ast.OpNeg, func(t token) bool { return t.isOp("-") }, p.primary)
	if err != nil {
		return nil, err
	}
	t := p.peek()
	switch {
	case t.is("collate"):
		err := cannot(t.span, "compare texts by the rules of a language (COLLATE)", "lower(a) = lower(b) and order by lower(a) ignore upper and lower case")
		// Anywhere else, lower would change the value, or one side of a comparison.
		if at := (diag.Span{Offset: start, Length: p.peekAt(1).span.End() - start}); p.peekAt(1).is("nocase") && p.sortKey(at) {
			err.Hint = p.rewrite(at, "lower("+p.after(start)+")")
		}
		return nil, err
	case t.is("at") && p.peekAt(1).is("time"):
		return nil, cannot(t.span, "convert a time to a time zone in the query (AT TIME ZONE)", "the environment variable TZ sets the zone of all of them, as in TZ=UTC quern \"…\"")
	}
	return x, p.operatorAfter(start)
}

// primary reads one value and the .field and [index] after it.
func (p *parser) primary() (ast.Expr, error) {
	start := p.peek().span.Offset
	x, err := p.value()
	if err != nil {
		return nil, err
	}
	for links := 1; ; links++ {
		t, after := p.peek(), p.peekAt(1)
		if err := p.enter(t, links); err != nil {
			return nil, err
		}
		p.depth -= links
		switch {
		case t.isOp("."):
			if after.isOp("*") {
				err := diag.Errorf(diag.SQLSyntax, "only a table name can stand in front of .*").At(p.since(start).Cover(after.span))
				if last := p.lastOfPlace(start); last != "" {
					err.Message = "only one name can stand in front of .*, and it is the last one of the table"
					err.Hint = p.rewrite(p.since(start), last)
				}
				return nil, err
			}
			if !after.isName() {
				return nil, p.expected(after, "a name after the dot")
			}
			left := p.since(start)
			p.next()
			name := p.next().ident()
			if p.peek().isOp("(") {
				return nil, p.method(start, left, name)
			}
			x = &ast.Field{Span: p.since(start), X: x, Name: name}
		case t.isOp("["):
			if x, err = p.index(start, x); err != nil {
				return nil, err
			}
		case t.isOp("::"):
			if x, err = p.castTo(start, x); err != nil {
				return nil, err
			}
		case t.kind == tokNumber && t.text[0] == '.' && t.span.Offset == p.end:
			// `repos.0` of jq.
			err := diag.Errorf(diag.SQLSyntax, "a list element is read with [n], and the first one is [1]").At(t.span)
			if n, bad := strconv.Atoi(t.text[1:]); bad == nil {
				return nil, err.WithHint(p.rewrite(t.span, "["+strconv.Itoa(n+1)+"]"))
			}
			return nil, err
		default:
			return x, nil
		}
	}
}

// lastOfPlace returns b of `stdin.a.b`, which starts at start and ends at p.end,
// if that is what FROM reads, and else "".
func (p *parser) lastOfPlace(start int) string {
	from := p.parts(0, len(p.tokens)-1)["from"]
	name := p.after(start)
	if dot := strings.LastIndexByte(name, '.'); from[1] > from[0]+1 && dot > 0 && p.text(from[0]+1, from[1]) == name {
		return name[dot+1:]
	}
	return ""
}

// method is the error for `x.f(…)`, which DuckDB reads as `f(x, …)`. x is the
// text at left, which starts at start.
func (p *parser) method(start int, left diag.Span, name ast.Ident) error {
	at := p.since(start)
	call := p.sql[name.Span.Offset:name.Span.End()] + "(" + p.sql[left.Offset:left.End()]
	open := p.next()
	if !p.peek().isOp(")") {
		call += ", "
	}
	return cannot(at, "read a call with a dot in front of the function", "f(a, b) is another way to write a.f(b)").
		WithHint(p.rewrite(at.Cover(open.span), call))
}

// index reads `[i]` after x, which starts at start, or a slice: `[a:b]`, `[a:]`,
// `[:b]` or `[:]`.
func (p *parser) index(start int, x ast.Expr) (ast.Expr, error) {
	open := p.next()
	if t := p.peek(); t.isOp("]") {
		return nil, diag.Errorf(diag.SQLSyntax, "the brackets need an index, and the first element is [1]").At(open.span.Cover(t.span))
	}
	var begin ast.Expr
	if !p.peek().isOp(":") {
		var err error
		if begin, err = p.expr(); err != nil {
			return nil, err
		}
		if t := p.peek(); !t.isOp(":") {
			if !p.acceptOp("]") {
				return nil, p.unclosed(open, t, "]")
			}
			return &ast.Index{Span: p.since(start), X: x, Index: begin}, nil
		}
	}
	p.next() // the colon
	const step = "take every other element of a slice ([a:b:step])"
	if t := p.peek(); t.isOp("-") && p.peekAt(1).isOp(":") {
		// DuckDB reads `-` there as the end of the list.
		return nil, cannot(t.span.Cover(p.peekAt(1).span), step, "write the slice without a step, as in tags[1:3]. For the rest, "+elsewhere)
	}
	var end ast.Expr
	if t := p.peek(); !t.isOp("]") && !t.isOp(":") {
		var err error
		if end, err = p.expr(); err != nil {
			return nil, err
		}
	}
	switch t := p.peek(); {
	case t.isOp(":"):
		return nil, cannot(t.span, step, "write the slice without a step, as in tags[1:3]. For the rest, "+elsewhere)
	case !p.acceptOp("]"):
		return nil, p.unclosed(open, t, "]")
	}
	return &ast.Slice{Span: p.since(start), X: x, Begin: begin, End: end}, nil
}

func (p *parser) value() (ast.Expr, error) {
	t := p.peek()
	switch t.kind {
	case tokNumber:
		if !validNumber(t.text) {
			return nil, diag.Errorf(diag.SQLSyntax, "%s is not a number: write it as 12, 1.5 or 1e3, and a text in single quotes", t.text).At(t.span)
		}
		p.next()
		return &ast.Literal{Span: t.span, Kind: ast.LiteralNumber, Text: t.text}, nil
	case tokString:
		return p.str()
	case tokOp:
		return p.punctuation()
	case tokWord, tokQuoted:
		return p.name()
	}
	return nil, p.noOperand(t)
}

func (p *parser) str() (ast.Expr, error) {
	t := p.next()
	switch t.prefix {
	case 'e':
		err := cannot(t.span, "read a string with escapes (e'…')", "write the characters themselves between the quotes")
		if text, ok := unescaped(t.text); ok {
			err.Hint = p.rewrite(t.span, quoteString(text))
		}
		return nil, err
	case 'x':
		return nil, cannot(t.span, "read a string of bytes (x'…')", elsewhere)
	case 'b':
		return nil, cannot(t.span, "read a string of bits (b'…')", elsewhere)
	}
	if second := p.peek(); second.kind == tokString && second.newline {
		text := t.text
		for part := p.peek(); part.kind == tokString && part.newline && part.prefix == 0; part = p.peek() {
			text += p.next().text
		}
		return nil, cannot(t.span.Cover(second.span), "join the two parts of a string that has a line break between them", "write it as one string").
			WithHint(p.rewrite(p.since(t.span.Offset), quoteString(text)))
	}
	return &ast.Literal{Span: t.span, Kind: ast.LiteralString, Text: t.text}, nil
}

// punctuation reads an expression that starts with a mark: only the
// parenthesis starts one that this package reads.
func (p *parser) punctuation() (ast.Expr, error) {
	t := p.peek()
	switch t.text {
	case "(":
	case "*":
		return nil, cannot(t.span, "calculate with *", columnByColumn)
	case "[":
		if p.loops() {
			return p.comprehension()
		}
		return nil, cannot(t.span, "make a list ([…])", makeList)
	case "{":
		return nil, cannot(t.span, "make an object ({…})", makeJSON)
	case "#":
		err := cannot(t.span, "name a column by its number (#1)", "write its name. In order by, 1 is the first column of the result")
		if number := p.peekAt(1); number.kind == tokNumber && p.at > 0 && p.tokens[p.at-1].is("by") {
			err.Hint = p.rewrite(t.span, "")
		}
		return nil, err
	case "+":
		without := ""
		if strings.HasSuffix(p.sql[:t.span.Offset], "-") {
			without = " " // two dashes would start a comment
		}
		return nil, cannot(t.span, "read a + in front of a value", "leave it out").WithHint(p.rewrite(t.span, without))
	case "@", "~":
		return nil, p.operatorError(t)
	default:
		return nil, p.noOperand(t)
	}
	switch {
	case p.queryAhead(1) && p.readsLists(0):
		return p.subquery(t, false)
	case p.queryAhead(1):
		return nil, p.queryInside(0, t.span, "run a query inside a query")
	case p.peekAt(1).isOp(")"):
		return nil, cannot(t.span, "make a row of values", rowOfValues)
	}
	p.next()
	x, err := p.expr()
	if err != nil {
		return nil, err
	}
	if comma := p.peek(); comma.isOp(",") {
		return nil, cannot(t.span.Cover(comma.span), "make a row of values", rowOfValues)
	} else if !p.acceptOp(")") {
		return nil, p.unclosed(t, comma, ")")
	}
	return x, nil
}

// name reads what a word or a quoted name starts: a constant, a call or a
// column.
func (p *parser) name() (ast.Expr, error) {
	t, after := p.peek(), p.peekAt(1)
	word := ""
	if t.kind == tokWord {
		word = strings.ToLower(t.text)
	}
	switch {
	case word == "null":
		p.next()
		return &ast.Literal{Span: t.span, Kind: ast.LiteralNull}, nil
	case word == "true", word == "false":
		p.next()
		return &ast.Literal{Span: t.span, Kind: ast.LiteralBoolean, Text: word}, nil
	case word == "case" && !p.usedAsName(0):
		return nil, cannot(t.span, "choose between values (CASE)", "coalesce(a, b) puts b in place of a NULL. For any other choice, "+elsewhere)
	case word == "lambda" && after.isName() && !p.usedAsName(0):
		return p.lambda()
	case word == "map" && after.isOp("{"):
		return nil, cannot(t.span, "make an object (MAP)", makeJSON)
	case word == "array" && after.isOp("["):
		return nil, cannot(t.span, "make a list (ARRAY […])", makeList)
	case word == "interval" && (after.kind == tokString || after.kind == tokNumber || needsAs(after)):
		return nil, cannot(t.span, ownSyntax["interval"][0], ownSyntax["interval"][1])
	case (word == "cast" || word == "try_cast") && after.isOp("("):
		return p.cast()
	case word == "extract" && after.isOp("("):
		return nil, p.extract(t)
	case word == "exists" && after.isOp("(") && p.queryAhead(2) && p.readsLists(1):
		p.next()
		return p.subquery(t, true)
	case word == "exists" && after.isOp("(") && p.queryAhead(2):
		return nil, p.queryInside(1, t.span, ownSyntax[word][0])
	case ownSyntax[word][0] != "" && after.isOp("("):
		return nil, cannot(t.span, ownSyntax[word][0], ownSyntax[word][1])
	}
	if x, err := p.typedString(); x != nil || err != nil {
		return x, err
	}
	switch {
	case after.isOp("(") && (t.kind == tokQuoted || keyword.IsFunction(word)):
		return p.call()
	case !isColumn(t):
		return nil, p.noOperand(t)
	case after.isOp("("):
		return nil, diag.Errorf(diag.SQLSyntax, "%s is a keyword and not a function: quern --help lists the functions", strings.ToUpper(t.text)).At(t.span)
	}
	return p.column()
}

// readsLists reports whether the query in the parentheses n tokens ahead reads
// lists of the row around it and no table: whether the first FROM of it that
// stands in no parentheses is followed by UNNEST. Such a query inside an
// expression is a Subquery, and any other one stops at queryInside.
func (p *parser) readsLists(n int) bool {
	end := p.skipBrackets(n, "(")
	if end == n || p.peekAt(n+1).is("with") {
		return false
	}
	for i := n + 1; i < end-1; i++ {
		t := p.peekAt(i)
		switch {
		case t.isOp("("), t.isOp("["):
			if skip := p.skipBrackets(i, t.text); skip > i {
				i = skip - 1
			}
		case t.is("from") && !p.peekAt(i-1).is("distinct"):
			return opensRows(p.peekAt(i+1), p.peekAt(i+2))
		}
	}
	return false
}

// subquery reads a query inside an expression that reads lists of the row
// around it: `exists (select …)` if exists is set, and else `(select …)`. Its
// parenthesis is next, and start is its first token: EXISTS or the parenthesis.
func (p *parser) subquery(start token, exists bool) (ast.Expr, error) {
	was := p.listsAt
	p.listsAt = p.inner + 1
	q, err := p.inParens()
	p.listsAt = was
	if err != nil {
		return nil, err
	}
	return &ast.Subquery{Span: p.since(start.span.Offset), Query: q, Exists: exists}, nil
}

// queryInside is the error for a query in the parentheses n tokens ahead, inside
// an expression. If the inner query stops quern too, it says that as well, as
// queryInFrom does: else the inner query that a reader runs first stops again.
func (p *parser) queryInside(n int, at diag.Span, what string) *diag.Error {
	end := p.skipBrackets(n, "(")
	if end == n {
		return cannot(at, what, insideAnother)
	}
	inner := p.text(p.at+n+1, p.at+end-1)
	first, _, stop := p.mended(inner)
	if after := afterThat(stop); first == "" && after != "" {
		return cannot(at, what, innerFirst+after+". If the inner query needs the row of the outer one, "+listsOfTheRow)
	}
	return cannot(at, what, insideAnother)
}

// extract is the error for EXTRACT, the token t, which is next. Its advice is
// about the part and the value of the query where EXTRACT has them, as in
// extract(hour from updated::timestamp), and else about an example.
func (p *parser) extract(t token) *diag.Error {
	instead := ownSyntax["extract"][1]
	if part := p.peekAt(2); part.kind == tokWord && p.peekAt(3).is("from") {
		// end is after the closing parenthesis, and the value is in front of it.
		if end := p.skipBrackets(1, "("); end > 5 {
			of := p.text(p.at+4, p.at+end-1)
			instead = "date_part('" + strings.ToLower(part.text) + "', " + of + ") takes the same part"
		}
	}
	return cannot(t.span, ownSyntax["extract"][0], instead)
}

// column reads a name and the names after its dots.
func (p *parser) column() (ast.Expr, error) {
	first := p.next()
	ref := &ast.ColumnRef{Path: []ast.Ident{first.ident()}}
	for p.peek().isOp(".") {
		after := p.peekAt(1)
		if after.isOp("*") && len(ref.Path) == 1 {
			return nil, cannot(first.span.Cover(after.span), "calculate with *", columnByColumn)
		}
		if !after.isName() || p.peekAt(2).isOp("(") {
			// The loop in primary has the errors for these.
			break
		}
		p.next()
		ref.Path = append(ref.Path, p.next().ident())
	}
	ref.Span = p.since(first.span.Offset)
	return ref, nil
}

// lambda reads `lambda x: x.a` and `lambda x, i: i > 1`. Where one may stand,
// and how many names it takes, are the binder's questions.
func (p *parser) lambda() (ast.Expr, error) {
	start := p.next()
	l := &ast.Lambda{}
	for {
		name := p.peek()
		if !isColumn(name) { // DuckDB 2.0.1 takes the keywords that can be a column (2026-12-27)
			return nil, p.expected(name, "the name of a parameter")
		}
		p.next()
		l.Params = append(l.Params, name.ident())
		if !p.acceptOp(",") || p.peek().isOp(":") { // DuckDB reads `lambda x, :` too
			break
		}
	}
	if colon := p.peek(); !p.acceptOp(":") {
		return nil, p.unexpected(colon, "a colon and the expression of the lambda")
	}
	body, err := p.expr()
	if err != nil {
		return nil, err
	}
	l.Body, l.Span = body, p.since(start.span.Offset)
	return l, nil
}

// loops reports whether the bracket that is next starts a list comprehension:
// whether a FOR stands in it, outside the parentheses and brackets that it
// holds. A bracket that is never closed counts up to the end of the query. Any
// other bracket is a list that is written out, as in [1, 2].
func (p *parser) loops() bool {
	depth := 0
	for _, t := range p.tokens[p.at+1:] {
		switch {
		case t.isOp("("), t.isOp("["):
			depth++
		case t.isOp(")"), t.isOp("]"):
			if depth--; depth < 0 {
				return false
			}
		case depth == 0 && t.is("for"):
			return true
		}
	}
	return false
}

// comprehension reads a list comprehension, whose bracket is next: `[x.name for
// x in labels]`, `[x for x in tags if x <> 'web']`, and `for x, i in` for the
// place of the element too. DuckDB 2.0.1 reads a name in single quotes there,
// and a comma after the last name, as after those of a lambda. How many names
// there can be is the binder's question.
func (p *parser) comprehension() (ast.Expr, error) {
	open := p.next()
	c := &ast.Comprehension{}
	var err error
	if c.Result, err = p.expr(); err != nil {
		return nil, err
	}
	if t := p.peek(); !p.accept("for") {
		return nil, p.unclosed(open, t, "FOR and a name for an element")
	}
	for {
		name := p.peek()
		if !isColumn(name) && (name.kind != tokString || name.prefix != 0) {
			return nil, p.expected(name, "a name for an element after FOR")
		}
		p.next()
		c.Params = append(c.Params, name.ident())
		if !p.acceptOp(",") || p.peek().is("in") {
			break
		}
	}
	if t := p.peek(); !p.accept("in") {
		return nil, p.unexpected(t, "IN and the list")
	}
	if c.List, err = p.expr(); err != nil {
		return nil, err
	}
	want := "IF or ]"
	if p.accept("if") {
		if c.If, err = p.expr(); err != nil {
			return nil, err
		}
		want = "]"
	}
	if t := p.peek(); !p.acceptOp("]") {
		return nil, p.unclosed(open, t, want)
	}
	c.Span = p.since(open.span.Offset)
	return c, nil
}

// takesLambda are the functions of DuckDB whose argument is a lambda.
var takesLambda = words("list_filter array_filter filter list_transform array_transform list_apply array_apply apply list_reduce array_reduce reduce")

// arrowLambda is the error for a lambda with an arrow, `x -> x.a` or
// `(x, i) -> i > 1`, as the next argument of call, or nil. DuckDB 2.0.1 refuses
// that way to write one, so it is no SQL that quern does not read yet. The hint
// has the query with LAMBDA.
func (p *parser) arrowLambda(call *ast.Call) error {
	if !takesLambda[strings.ToLower(call.Name.Name)] || len(call.Args) == 0 {
		return nil
	}
	first, n := p.peek(), 1
	var names []string
	name := func(t token) string { return p.sql[t.span.Offset:t.span.End()] }
	switch {
	case first.isName():
		names = []string{name(first)}
	case first.isOp("("):
		for ; ; n += 2 {
			t := p.peekAt(n)
			if !t.isName() {
				return nil
			}
			names = append(names, name(t))
			if p.peekAt(n + 1).isOp(")") {
				n += 2
				break
			}
			if !p.peekAt(n + 1).isOp(",") {
				return nil
			}
		}
	default:
		return nil
	}
	arrow := p.peekAt(n)
	if !arrow.isOp("->") {
		return nil
	}
	at, with := first.span.Cover(arrow.span), "lambda "+strings.Join(names, ", ")+":"
	return diag.Errorf(diag.SQLSyntax, "a lambda starts with LAMBDA, as in %s(tags, lambda x: x = 'web'). The arrow is the older way to write one, which DuckDB 2.0.1 refuses too: write %s in its place", strings.ToLower(call.Name.Name), with).
		At(at).WithHint(p.rewrite(at, with))
}

// call reads a function and its arguments, with what only an aggregate takes:
// DISTINCT in front of them, ORDER BY after them, a * in their place, and a
// FILTER after the call. Whether the function is an aggregate is the binder's
// question.
func (p *parser) call() (ast.Expr, error) {
	t := p.next()
	open := p.next()
	call := &ast.Call{Name: t.ident()}
	switch {
	case p.keywordAt("distinct"):
		p.next()
		call.Distinct = true
	case p.keywordAt("all") && !p.peekAt(1).isOp("("):
		// ALL is what a call does without DISTINCT.
		p.next()
	}
	switch arg, word := p.peek(), strings.ToLower(p.peek().text); {
	case arg.kind == tokWord && (trimSides[word] || inCall[word] && !isColumn(arg)) && !p.usedAsName(0):
		return nil, p.insideCall(open, arg, t.text)
	case arg.isOp("*"):
		// DuckDB reads a * here only as all there is between the parentheses.
		if after := p.peekAt(1); call.Distinct || !after.isOp(")") {
			return nil, diag.Errorf(diag.SQLSyntax, "a * stands alone in a call, as in count(*), which counts the rows: name a column to count its values, as in count(distinct lane)").At(arg.span)
		}
		p.next()
		p.next()
		call.Star = true
	case p.acceptOp(")"):
		if t.is("coalesce") || t.is("nullif") {
			return nil, diag.Errorf(diag.SQLSyntax, "%s needs an argument: write the values in the parentheses, as in %s(a, b)", t.text, strings.ToLower(t.text)).At(p.since(t.span.Offset))
		}
	default:
		if err := p.arguments(open, call); err != nil {
			return nil, err
		}
	}
	call.ArgsEnd = p.end
	if p.peek().is("filter") && p.peekAt(1).isOp("(") {
		p.next()
		inner := p.next()
		// DuckDB reads the condition without WHERE too.
		p.accept("where")
		var err error
		if call.Filter, err = p.expr(); err != nil {
			return nil, err
		}
		if after := p.peek(); !p.acceptOp(")") {
			return nil, p.unclosed(inner, after, ")")
		}
	}
	call.Span = p.since(t.span.Offset)
	p.calls = append(p.calls, call.Name)
	if after := p.peek(); after.kind == tokWord {
		if refused, ok := afterCall[strings.ToLower(after.text)]; ok {
			return nil, cannot(after.span, refused[0], refused[1])
		}
	}
	return call, nil
}

// arguments reads the arguments of call up to its closing parenthesis, and the
// ORDER BY that may stand after them. open, the opening parenthesis, is already
// read. The last argument may have a comma after it.
func (p *parser) arguments(open token, call *ast.Call) error {
	for {
		if err := p.arrowLambda(call); err != nil {
			return err
		}
		x, err := p.expr()
		if err != nil {
			return err
		}
		call.Args = append(call.Args, x)
		comma := p.acceptOp(",")
		t := p.peek()
		switch {
		case p.acceptOp(")"):
			return nil
		case comma:
			continue
		case t.is("order") && p.peekAt(1).is("by"):
			p.next()
			p.next()
			if all := p.peek(); p.allAt() {
				return p.orderByAllInCall(all, call)
			}
			if call.OrderBy, err = p.orderItems(false); err != nil {
				return err
			}
			if after := p.peek(); !p.acceptOp(")") {
				return p.unclosed(open, after, "a comma, ASC, DESC or )")
			}
			return nil
		case t.kind == tokWord && inCall[strings.ToLower(t.text)]:
			return p.insideCall(open, t, call.Name.Name)
		}
		return p.unclosed(open, t, "a comma or )")
	}
}

// orderByAllInCall is the error for ORDER BY ALL in the parentheses of a call.
// DuckDB 2.0.1 makes of it one call for each column of the input, each sorted by
// that column, so no query of quern gives its answer, and there is no hint: the
// message names the arguments that are not constants, which are what one sorts
// by most often.
func (p *parser) orderByAllInCall(all token, call *ast.Call) error {
	var names []string
	for _, arg := range call.Args {
		if _, constant := arg.(*ast.Literal); !constant {
			names = append(names, p.sql[arg.Pos().Offset:arg.Pos().End()])
		}
	}
	instead := "DuckDB makes of it one column for each column of the input, each sorted by that column. Name what it sorts by"
	if len(names) > 0 {
		instead += ", as in order by " + strings.Join(names, ", ")
	}
	return cannot(all.span, "sort the rows of an aggregate by ALL", instead)
}

// castTo reads `::type`. x started at start.
func (p *parser) castTo(start int, x ast.Expr) (ast.Expr, error) {
	p.next()
	to, err := p.typeName()
	if err != nil {
		return nil, err
	}
	return &ast.Cast{Span: p.since(start), X: x, Type: to}, nil
}

// cast reads CAST(x AS type) and TRY_CAST(x AS type).
func (p *parser) cast() (ast.Expr, error) {
	t, open := p.next(), p.next()
	x, err := p.expr()
	if err != nil {
		return nil, err
	}
	if after := p.peek(); !p.accept("as") {
		return nil, p.unclosed(open, after, "AS and a type")
	}
	to, err := p.typeName()
	if err != nil {
		return nil, err
	}
	if after := p.peek(); !p.acceptOp(")") {
		return nil, p.unclosed(open, after, ")")
	}
	return &ast.Cast{Span: p.since(t.span.Offset), X: x, Type: to, Try: t.is("try_cast")}, nil
}

// castTypes are the types that a cast can name, with the names that DuckDB
// 2.0.1 has for them. A DECIMAL may have its digits after the name.
var castTypes = map[string]ast.TypeKind{
	"varchar": ast.TypeVarchar, "text": ast.TypeVarchar, "string": ast.TypeVarchar,
	"char": ast.TypeVarchar, "character": ast.TypeVarchar, "char varying": ast.TypeVarchar, "character varying": ast.TypeVarchar,
	"bpchar": ast.TypeVarchar, "nvarchar": ast.TypeVarchar,
	"boolean": ast.TypeBoolean, "bool": ast.TypeBoolean, "logical": ast.TypeBoolean,
	"integer": ast.TypeInteger, "int": ast.TypeInteger, "int4": ast.TypeInteger, "int32": ast.TypeInteger,
	"integral": ast.TypeInteger, "signed": ast.TypeInteger,
	"bigint": ast.TypeBigInt, "int8": ast.TypeBigInt, "int64": ast.TypeBigInt, "long": ast.TypeBigInt, "oid": ast.TypeBigInt,
	"hugeint": ast.TypeHugeInt, "int128": ast.TypeHugeInt,
	"double": ast.TypeDouble, "double precision": ast.TypeDouble, "float8": ast.TypeDouble,
	"decimal": ast.TypeDecimal, "numeric": ast.TypeDecimal, "dec": ast.TypeDecimal,
	"date": ast.TypeDate,
	"time": ast.TypeTime, "time without time zone": ast.TypeTime,
	"timestamp": ast.TypeTimestamp, "timestamp without time zone": ast.TypeTimestamp,
	"datetime": ast.TypeTimestamp, "timestamp_us": ast.TypeTimestamp,
	"timestamptz": ast.TypeTimestampTZ, "timestamp with time zone": ast.TypeTimestampTZ,
	"uuid": ast.TypeUUID, "guid": ast.TypeUUID,
}

// CastTypes names castTypes for the reader of an error or of the help, each by
// its first name.
const CastTypes = "varchar, boolean, integer, bigint, hugeint, double, decimal, date, time, timestamp, timestamptz and uuid"

// castType returns the type that the next n tokens name, without a Span, and
// false if a cast cannot name it.
func (p *parser) castType(n int) (t ast.TypeName, ok bool, err error) {
	name := n
	if p.peekAt(1).isOp("(") && p.skipBrackets(1, "(") == n {
		name = 1
	}
	words := p.words(name)
	t.Kind, ok = castTypes[words]
	switch {
	case p.peek().kind == tokQuoted && (words == "character" || strings.Contains(words, " ") && words != "timestamp with time zone"):
		// These are words of the grammar. In quotes, no type has such a name.
		return t, false, nil
	case t.Kind == ast.TypeDecimal:
		err = p.decimalDigits(n, &t)
		return t, true, err
	}
	return t, ok && name == n, nil
}

// decimalDigits reads the brackets after the name of the DECIMAL t, which is the
// first of the next n tokens. As in DuckDB, it has 18 digits without them, 3 of
// them after the point, and none after the point with only a width.
func (p *parser) decimalDigits(n int, t *ast.TypeName) error {
	at := p.peek().span.Cover(p.peekAt(n - 1).span)
	var digits []uint8
	var written []string
	for i := 2; i < n-1; i += 2 {
		number, bad := strconv.ParseUint(strings.ReplaceAll(p.peekAt(i).text, "_", ""), 10, 8) // 255 past the range
		comma := i == n-2 || p.peekAt(i+1).isOp(",")
		if p.peekAt(i).kind != tokNumber || errors.Is(bad, strconv.ErrSyntax) || !comma || len(digits) == 2 {
			return diag.Errorf(diag.SQLSyntax, "a DECIMAL takes a width and a scale, two whole numbers: decimal(18, 3)").At(at)
		}
		digits = append(digits, uint8(number)) // #nosec G115 -- parsed as 8 bits
		written = append(written, p.peekAt(i).text)
	}
	switch len(digits) {
	case 0:
		t.Width, t.Scale = 18, 3
		return nil
	case 1:
		t.Width = digits[0]
	default:
		t.Width, t.Scale = digits[0], digits[1]
	}
	t.Digits = "(" + strings.Join(written, ", ") + ")"
	if t.Width < 1 || t.Width > 38 || t.Scale > t.Width {
		return diag.Errorf(diag.SQLSyntax, "a DECIMAL has a width from 1 to 38 and a scale of at most the width: decimal(18, 3)").At(at)
	}
	return nil
}

// typeName reads the type of a cast.
func (p *parser) typeName() (ast.TypeName, error) {
	first := p.peek()
	n, known := p.typeAhead(0)
	switch {
	case (first.is("varchar") || first.is("timestamp")) && p.peekAt(1).isOp("."):
		// These two are keywords, which no schema can stand in front of, so the
		// dot is a call on the result: `n::varchar.length()`.
		n = 1
	case first.kind == tokQuoted && !p.peekAt(1).isOp("."):
		// A quoted name is the whole name, and WITH TIME ZONE belongs to the keyword.
		n = p.skipBrackets(p.skipBrackets(1, "("), "[")
	case !known && first.isName() && (isColumn(first) || keyword.IsFunction(first.text)):
		n = p.skipBrackets(n+1, "(")
	case !known:
		return ast.TypeName{}, p.expected(first, "a type")
	}
	to, ok, err := p.castType(n)
	if err != nil {
		return ast.TypeName{}, err
	}
	for range n {
		p.next()
	}
	to.Span = p.since(first.span.Offset)
	if ok {
		return to, nil
	}
	name := strings.Join(strings.Fields(p.sql[to.Span.Offset:to.Span.End()]), " ")
	unsupported := cannot(to.Span, "convert to "+name, "it converts to "+CastTypes)
	if strings.EqualFold(name, "json") {
		unsupported = cannot(to.Span, "convert to "+name, "to_json(value) makes a JSON of a value, and json_extract(text, '$') reads the JSON that a text holds")
	}
	// DuckDB ignores the length of a text.
	if length := strings.IndexByte(name, '('); length > 0 && castTypes[strings.ToLower(name[:length])] == ast.TypeVarchar {
		unsupported.Hint = p.rewrite(to.Span, name[:length])
	}
	return ast.TypeName{}, unsupported
}

// typedString reads a string with a type in front of it, such as
// `date '2026-12-16'`, which is another way to write a cast. It returns nil if
// none is next. Of the types that a cast can name, only those of a date or a time
// are read. For the others there is the cast.
func (p *parser) typedString() (ast.Expr, error) {
	n, ok := p.typeAhead(0)
	text := p.peekAt(n)
	if !ok || text.kind != tokString {
		return nil, nil
	}
	first, at := p.peek(), p.peek().span.Cover(p.peekAt(n-1).span)
	kind := castTypes[p.words(n)]
	if first.kind == tokQuoted && n > 1 {
		kind = 0 // WITH TIME ZONE belongs to the keyword
	}
	switch kind {
	case ast.TypeDate, ast.TypeTime, ast.TypeTimestamp, ast.TypeTimestampTZ:
		p.at += n
		x, err := p.str()
		if err != nil {
			return nil, err
		}
		return &ast.Cast{Span: p.since(first.span.Offset), X: x, Type: ast.TypeName{Span: at, Kind: kind}}, nil
	}
	name := p.sql[at.Offset:at.End()]
	if to, known, bad := p.castType(n); known && bad == nil && first.kind == tokWord {
		kind = to.Kind
	}
	err := cannot(at.Cover(text.span), "read a string with the type "+name+" in front of it", "it converts to "+CastTypes)
	word := strings.ToLower(first.text)
	switch {
	case kind != 0 && text.prefix == 0:
		err = cannot(at.Cover(text.span), "read a string with the type "+name+" in front of it", "write the type after it, with ::").
			WithHint(p.rewrite(at.Cover(text.span), quoteString(text.text)+"::"+name))
	case p.at > 0 && comparisons[p.tokens[p.at-1].text] != 0 && (strings.HasPrefix(word, "date") || strings.HasPrefix(word, "time")):
		err.Message += ". Without the type, the string gets the type of what it is compared with"
		// Next to a DATE, a string loses its time of day and a TIMESTAMP does not,
		// so only a string without one gets a hint.
		if _, bad := time.Parse(time.DateOnly, text.text); bad == nil {
			err.Hint = p.rewrite(diag.Span{Offset: at.Offset, Length: text.span.Offset - at.Offset}, "")
		}
	}
	return nil, err
}

// words returns the next n tokens in lower case, with a space between two.
func (p *parser) words(n int) string {
	texts := make([]string, n)
	for i := range texts {
		texts[i] = strings.ToLower(p.peekAt(i).text)
	}
	return strings.Join(texts, " ")
}

// typeAhead returns how many tokens, from the one n ahead, make up a type, and
// whether they do. It checks no more than that the words belong together.
func (p *parser) typeAhead(n int) (int, bool) {
	t := p.peekAt(n)
	for t.isName() && p.peekAt(n+1).isOp(".") {
		n += 2
		t = p.peekAt(n)
	}
	word := strings.ToLower(t.text)
	if !t.isName() || !typeNames[word] {
		return n, false
	}
	n++
	switch {
	case word == "setof":
		return p.typeAhead(n)
	case word == "double" && p.peekAt(n).is("precision"):
		n++
	case word == "national" && (p.peekAt(n).is("character") || p.peekAt(n).is("char")):
		n++
	}
	if p.peekAt(n).is("varying") {
		n++
	}
	n = p.skipBrackets(n, "(")
	if (p.peekAt(n).is("with") || p.peekAt(n).is("without")) && p.peekAt(n+1).is("time") && p.peekAt(n+2).is("zone") {
		n += 3
	}
	for {
		before := n
		if p.peekAt(n).is("array") {
			n++
		}
		if n = p.skipBrackets(n, "["); n == before {
			return n, true
		}
	}
}

// skipBrackets returns the place after the brackets that open n tokens ahead,
// or n if none do or they never close.
func (p *parser) skipBrackets(n int, open string) int {
	if !p.peekAt(n).isOp(open) {
		return n
	}
	if p.closing == nil {
		p.closing = closingBrackets(p.tokens)
	}
	if end, ok := p.closing[p.at+n]; ok {
		return end + 1 - p.at
	}
	return n
}

// closingBrackets maps the index of each opening parenthesis and bracket to the
// index of the one that closes it.
func closingBrackets(tokens []token) map[int]int {
	closing := map[int]int{}
	var open []int
	for i, t := range tokens {
		switch {
		case t.isOp("("), t.isOp("["):
			open = append(open, i)
		case len(open) == 0:
		case t.isOp(")") && tokens[open[len(open)-1]].isOp("("), t.isOp("]") && tokens[open[len(open)-1]].isOp("["):
			closing[open[len(open)-1]] = i
			open = open[:len(open)-1]
		}
	}
	return closing
}
