package parse

import (
	"strings"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
)

// This file reads -> and ->>, which read a value in a JSON: `meta -> 'owner'` is
// json_extract(meta, 'owner'), and `meta ->> 'owner'` is
// json_extract_string(meta, 'owner').
//
// The two bind as the grammar of DuckDB 2.0.1 has them
// (src/parser/peg/grammar/statements/expression.gram), where they are among the
// operators of quantified (OtherOperatorExpression), tighter than a comparison:
//
//   - ->> takes one operand on its right: `meta ->> 'owner' = 'kim'` compares
//     the text.
//   - -> takes one operand too if an arrow follows it, so a chain reads from the
//     left: `meta -> 'a' -> 'b' ->> 'c'`.
//   - The last -> of a chain, with no arrow after its operand, takes the whole
//     expression that follows, up to the end of an OR (ArrowFullBody). It is the
//     arrow of a lambda in the grammar, whose body is an expression. So
//     `meta -> 'owner' = 'kim'` is json_extract(meta, 'owner' = 'kim'), which
//     DuckDB refuses, as it refuses every such query: what follows makes the
//     right side a BOOLEAN. Here it is an error of the syntax (arrowRest), with
//     the query as it was meant.

// arrowTails reads the arrows after x, an operand that started at start, and
// their operands. It returns x if none follows.
func (p *parser) arrowTails(start int, x ast.Expr) (ast.Expr, error) {
	for links := 1; ; links++ {
		op := p.peek()
		kind := ast.OpArrow
		switch {
		case op.isOp("->>"):
			kind = ast.OpArrowText
		case !op.isOp("->"):
			return x, nil
		}
		if err := p.enter(op, links); err != nil {
			return nil, err
		}
		p.depth -= links
		if err := p.lambdaArrow(x, op); err != nil {
			return nil, err
		}
		p.next()
		// An operator after the key of ->> takes the chain as its left side, as
		// DuckDB reads `meta->>'a' || 'b'`. The last -> takes it into the key.
		from := start
		if kind == ast.OpArrow {
			from = p.peek().span.Offset
		}
		right, err := p.operandFrom(from)
		if err != nil {
			return nil, err
		}
		x = &ast.Binary{Span: p.since(start), OpSpan: op.span, Op: kind, Left: x, Right: right}
		if next := p.peek(); kind == ast.OpArrow && !next.isOp("->") && !next.isOp("->>") && p.goesOnAfterArrow() {
			return nil, p.arrowRest(start, op)
		}
	}
}

// goesOnAfterArrow reports that the next token goes on with the expression in
// front of it at a level looser than an arrow: a comparison, a test, IN, LIKE,
// AND or OR.
func (p *parser) goesOnAfterArrow() bool {
	t := p.peek()
	switch {
	case t.kind == tokOp:
		return comparisons[t.text] != 0
	case t.kind != tokWord:
		return false
	}
	return arrowRests[strings.ToLower(t.text)]
}

// arrowRests are the words that go on with an expression after an operand, where
// the arrow in front of that operand takes them into its right side.
var arrowRests = words("and or is isnull notnull not in like ilike between glob similar")

// arrowRest is the error for the -> at arrow, the last of a chain that started
// at start and ends at p.end, where the expression goes on after its operand.
// The hint has ->> in its place, which reads a text and takes no more than its
// operand. Before a test for NULL it has the chain in parentheses instead: the
// text of a JSON null is NULL, and the JSON is not.
func (p *parser) arrowRest(start int, arrow token) error {
	next := p.peek()
	rest := p.sql[next.span.Offset:next.span.End()]
	err := diag.Errorf(diag.SQLSyntax,
		"-> takes all that follows as its right side, so DuckDB reads the %s after it as a part of the key: write ->> to read a text, which takes the key alone, or put the -> and its key in parentheses",
		rest).At(arrow.span)
	nullTest := next.is("isnull") || next.is("notnull") ||
		next.is("is") && (p.peekAt(1).is("null") || p.peekAt(1).is("not") && p.peekAt(2).is("null"))
	if nullTest {
		chain := p.since(start)
		return err.WithHint(p.rewrite(chain, "("+p.sql[chain.Offset:chain.End()]+")"))
	}
	return err.WithHint(p.rewrite(arrow.span, "->>"))
}

// lambdaArrow is the error for `x -> x.a`, a lambda with an arrow where no
// function takes a lambda: the name in front of the arrow at arrow is the first
// thing after it too. DuckDB 2.0.1 reads the arrow as json_extract there. It is
// nil for any other arrow. arrowLambda has the arrow in a function that takes a
// lambda.
func (p *parser) lambdaArrow(left ast.Expr, arrow token) error {
	ref, ok := left.(*ast.ColumnRef)
	after := p.peekAt(1)
	if !ok || len(ref.Path) != 1 || !arrow.isOp("->") || !after.isName() || !strings.EqualFold(after.text, ref.Path[0].Name) {
		return nil
	}
	return diag.Errorf(diag.SQLSyntax, "-> reads a value in a JSON, as in meta -> 'owner', and a lambda starts with LAMBDA: %s", withLambda).At(arrow.span)
}

// strayArrow is the error for the arrow t where nothing reads one: no value
// stands in front of it.
func (p *parser) strayArrow(t token) *diag.Error {
	return diag.Errorf(diag.SQLSyntax, "%s reads a value in the JSON in front of it, as in meta %s 'owner', and no value that it can read stands in front of this one", t.text, t.text).At(t.span)
}
