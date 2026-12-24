package parse

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/keyword"
)

// This file finds what to type in place of SQL that this package does not read.
// It keeps two kinds of advice apart:
//
//   - The Hint of an unsupported-syntax error is a query with the same answer as
//     the one that came in, in DuckDB. The tests compare the two.
//   - Anything else that helps, such as the rows of a group next to each other in
//     place of GROUP BY, is a part of the message, which says what it lacks.
//
// Either is a whole query that this package reads (mended).

const (
	// maxFixes is how many parts of a query one hint corrects at most.
	maxFixes = 20
	// maxNested is how deep suggestions go into one another. The error of a
	// suggestion can have a suggestion of its own, which is read in turn: without an
	// end, the time doubles with each part that stops.
	maxNested = 2
)

// elsewhere ends the message where no SQL of this package comes near.
const elsewhere = diag.Elsewhere

// cannot is the error for SQL that DuckDB runs and this package does not read.
func cannot(at diag.Span, what, instead string) *diag.Error { return diag.Cannot(at, what, instead) }

// settled returns the error of Parse with a hint that this package reads. If
// more parts of the hint stop, the errors of those parts correct it. If one of
// them has no correction, there is no hint, and the message says why.
func (p *parser) settled(err error) error {
	first, ok := errors.AsType[*diag.Error](err)
	if !ok || first.Kind != diag.UnsupportedSyntax || first.Hint == "" || isCommand(first.Hint) {
		return err
	}
	out := *first
	sql, _, stop := p.mended(out.Hint)
	out.Hint = sql
	out.Message += afterThat(stop)
	return &out
}

// mended returns sql with every part corrected that has a correction, and the
// parser that read the result. The result can be a command, if the table is a
// file. It is "" if a part has no correction or calls a function that does not
// run, and stop is the error of that part.
func (p *parser) mended(sql string) (fixed string, reader *parser, stop *diag.Error) {
	if p.nested >= maxNested {
		return "", &parser{}, nil
	}
	// BETWEEN in a BETWEEN writes its operand twice each time. Other corrections of
	// the parts of a query stay far below this.
	longest := 4*len(p.sql) + 1000
	for range maxFixes {
		var err error
		if reader, _, err = read(sql, p.known, p.nested+1); err == nil {
			if stop = reader.refusedCall(); stop != nil {
				return "", reader, stop
			}
			return sql, reader, nil
		}
		stop, _ = errors.AsType[*diag.Error](err)
		if stop == nil || stop.Hint == "" {
			return "", reader, stop
		}
		if sql = stop.Hint; isCommand(sql) {
			return sql, reader, nil
		}
		if len(sql) > longest {
			break
		}
	}
	return "", reader, stop
}

// refusedCall is the error for the first call of a function that does not run, or
// nil.
func (p *parser) refusedCall() *diag.Error {
	if p.refuse == nil {
		return nil
	}
	for _, name := range p.calls {
		if err := p.refuse(name); err != nil {
			return err
		}
	}
	return nil
}

// afterThat goes on with a message about the part that stops the corrected
// query.
func afterThat(stop *diag.Error) string {
	if stop == nil || stop.Kind != diag.UnsupportedSyntax && stop.Kind != diag.FunctionNotFound {
		return ""
	}
	return ". After that, " + stop.Message
}

// isCommand reports that a hint is a command for the shell, and no query.
func isCommand(hint string) bool {
	return strings.HasPrefix(hint, "quern ") || strings.Contains(hint, " -dc ") && strings.Contains(hint, " | quern ")
}

// orElse ends a message with a query whose answer is another one, if this
// package reads the query. lead says what the query gives.
func (p *parser) orElse(instead, lead, sql string) string {
	if fixed, _, _ := p.mended(sql); fixed != "" && !isCommand(fixed) {
		return instead + ". " + lead + ": " + fixed
	}
	return instead
}

// text is the query from the token at index from up to the one at index to,
// which it leaves out. A comment at either end is left out too, because it could
// swallow what is put after it.
func (p *parser) text(from, to int) string {
	if from >= to {
		return ""
	}
	return p.sql[p.tokens[from].span.Offset:p.tokens[to-1].span.End()]
}

// clauseStart are the words that start a part of a query.
var clauseStart = words("select from where group having window qualify order limit offset fetch union except intersect")

// parts cuts the query between two tokens into its clauses, by their first word.
// Each is the indexes of its first token and of the one after its last. What is
// inside parentheses belongs to the clause around it. The second of two clauses
// with the same name ends the search, because it belongs to another query.
func (p *parser) parts(from, to int) map[string][2]int {
	found := map[string][2]int{}
	depth, open := 0, ""
	for i := from; i <= to; i++ {
		t := p.tokens[i]
		word := strings.ToLower(t.text)
		switch {
		case i == to, t.kind == tokEOF, t.kind == tokSemicolon:
			if open != "" {
				found[open] = [2]int{found[open][0], i}
			}
			return found
		case t.isOp("("), t.isOp("["):
			depth++
		case t.isOp(")"), t.isOp("]"):
			depth--
		case depth != 0, t.kind != tokWord, !clauseStart[word], t.is("from") && i > 0 && p.tokens[i-1].is("distinct"):
		default:
			if open != "" {
				found[open] = [2]int{found[open][0], i}
			}
			if _, twice := found[word]; twice || word == "union" || word == "except" || word == "intersect" {
				return found
			}
			found[word], open = [2]int{i, i}, word
		}
	}
	return found
}

// clauseText is the text of a clause, or "" if the query does not have it.
func (p *parser) clauseText(parts map[string][2]int, word string) string {
	return p.text(parts[word][0], parts[word][1])
}

// joined puts the parts of a query together that are not "".
func joined(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), " ")
}

// grouping is the error for a query that groups its rows, at any part of it.
func (p *parser) grouping(at diag.Span, what string) *diag.Error {
	parts := p.parts(0, len(p.tokens)-1)
	instead := elsewhere
	if by := p.groupedBy(parts); by != "" {
		sql := joined("select", by, p.clauseText(parts, "from"), p.clauseText(parts, "where"), "order by", by)
		instead = p.orElse(instead, "Without the groups, this puts the rows of each one next to each other", sql)
	}
	return cannot(at, what, instead)
}

// groupedBy returns what GROUP BY groups by, with the item of the select list in
// place of its position, its alias or ALL. It is "" if one of them is no column or
// expression that this package reads.
func (p *parser) groupedBy(parts map[string][2]int) string {
	group := parts["group"]
	if group[1] <= group[0]+2 {
		return ""
	}
	items := p.entries(parts["select"][0]+1, parts["select"][1])
	aliases := make([]token, len(items))
	for i, item := range items {
		if n := item[1] - item[0]; n > 1 {
			last, before := p.tokens[item[1]-1], p.tokens[item[1]-2]
			switch {
			case before.is("as"):
				aliases[i], items[i][1] = last, item[1]-2
			case isColumn(last) && (before.kind != tokOp || before.isOp(")") || before.isOp("]")):
				aliases[i], items[i][1] = last, item[1]-1
			}
		}
	}
	// A column goes before an alias of the same name.
	hides := func(i int, name string) bool {
		for at := items[i][0]; at < items[i][1]; at++ {
			if t := p.tokens[at]; t.isName() && strings.EqualFold(t.text, name) && !p.tokens[max(at-1, 0)].isOp(".") {
				return true
			}
		}
		return false
	}
	var by []string
	for _, entry := range p.entries(group[0]+2, group[1]) {
		text, only := p.text(entry[0], entry[1]), p.tokens[entry[0]]
		switch {
		case entry[1] != entry[0]+1:
		case only.is("all"):
			for _, item := range items {
				// What does not run here is an aggregate, and ALL is what is none.
				if one, _, err := read(joined("select", p.text(item[0], item[1])), p.known, maxNested); err == nil && one.refusedCall() == nil {
					by = append(by, p.text(item[0], item[1]))
				}
			}
			continue
		case only.kind == tokNumber:
			n, err := strconv.Atoi(only.text)
			if err != nil || n < 1 || n > len(items) {
				return ""
			}
			text = p.text(items[n-1][0], items[n-1][1])
		case only.isName():
			for i, alias := range aliases {
				if alias.isName() && strings.EqualFold(alias.text, only.text) && !hides(i, only.text) {
					text = p.text(items[i][0], items[i][1])
				}
			}
		}
		by = append(by, text)
	}
	return strings.Join(by, ", ")
}

// entries cuts the tokens from one index to another at the commas that are in no
// brackets. Each entry is the indexes of its first token and of the one after its
// last.
func (p *parser) entries(from, to int) [][2]int {
	var found [][2]int
	depth, start := 0, from
	for i := from; i < to; i++ {
		switch t := p.tokens[i]; {
		case t.isOp("("), t.isOp("["):
			depth++
		case t.isOp(")"), t.isOp("]"):
			depth--
		case depth == 0 && t.isOp(","):
			found, start = append(found, [2]int{start, i}), i+1
		}
	}
	if start < to {
		found = append(found, [2]int{start, to})
	}
	return found
}

// counting is the error for count(*), and for the count() and count(1) at at that
// count the rows too. closing is the index of its closing parenthesis. The line
// on stderr with the number of rows has the answer, if the query has no groups.
// The condition of a FILTER after it goes into the WHERE of the query that the
// message has: without it, that query would count other rows.
func (p *parser) counting(at diag.Span, closing int) *diag.Error {
	what := "count rows (" + strings.ToLower(strings.Join(strings.Fields(p.sql[at.Offset:at.End()]), "")) + ")"
	parts := p.parts(0, len(p.tokens)-1)
	if _, ok := parts["group"]; ok {
		return p.grouping(at, what)
	}
	const instead = `the line "rows:" on stderr has the number of rows that a query finds, as "rows: 1 of 5, cut by limit 1"`
	if where, ok := parts["where"]; ok && p.tokens[where[0]].span.Offset < at.Offset && at.Offset < p.tokens[where[1]].span.Offset {
		// It counts the rows that its own condition finds, which DuckDB refuses too.
		return cannot(at, what, instead)
	}
	where, moved := p.clauseText(parts, "where"), ""
	if filter := p.filterAfter(closing); filter != "" {
		moved = ". The condition of FILTER is in its WHERE"
		if strings.Count(strings.ToLower(p.sql), "filter") > 1 {
			moved += ", and each FILTER needs a run of its own"
		}
		if where != "" {
			where = "where (" + p.text(parts["where"][0]+1, parts["where"][1]) + ") and (" + filter + ")"
		} else {
			where = "where " + filter
		}
	}
	sql := joined("select 1", p.clauseText(parts, "from"), where, "limit 1")
	fixed, _, stop := p.mended(sql)
	if fixed == "" || isCommand(fixed) {
		return cannot(at, what, instead+afterThat(stop))
	}
	return cannot(at, what, instead+", after: "+fixed+moved)
}

// filterAfter returns the condition of the `filter (where …)` that follows the
// token at index closing, or "".
func (p *parser) filterAfter(closing int) string {
	at := func(i int) token { return p.tokens[min(i, len(p.tokens)-1)] }
	open := closing + 2
	if !at(closing+1).is("filter") || !at(open).isOp("(") {
		return ""
	}
	first := open + 1
	if at(first).is("where") {
		first++
	}
	return p.text(first, p.closes(open))
}

// distinctRows is the error for SELECT DISTINCT. word is the token DISTINCT.
func (p *parser) distinctRows(word token) *diag.Error {
	if p.peekAt(1).is("on") {
		return cannot(word.span, "keep one row for each value (DISTINCT ON)",
			elsewhere+". The rows of each value are next to each other if the query sorts by it")
	}
	const what = "leave out the rows that repeat (DISTINCT)"
	parts := p.parts(0, len(p.tokens)-1)
	if _, ok := parts["group"]; ok {
		return p.grouping(word.span, what)
	}
	all := diag.Span{Offset: word.span.Offset, Length: p.peekAt(1).span.Offset - word.span.Offset}
	leftIn := func() *diag.Error {
		return cannot(word.span, what, p.orElse(elsewhere, "This leaves them in", p.rewrite(all, "")))
	}
	if _, ok := parts["order"]; ok || parts["select"][1] == 0 {
		return leftIn()
	}
	_, q, err := read(joined("select", p.text(p.at+1, parts["select"][1])), known{}, p.nested+1)
	if err != nil {
		return leftIn()
	}
	// The values as they are written, without their aliases.
	var by []string
	for i, item := range q.Select {
		switch item.Expr.(type) {
		case *ast.Star:
			return leftIn()
		case *ast.ColumnRef:
			at := item.Expr.Pos()
			by = append(by, q.Text[at.Offset:at.End()])
		default:
			by = append(by, strconv.Itoa(i+1))
		}
	}
	sql := joined("select", p.text(p.at+1, parts["select"][1]), p.clauseText(parts, "from"), p.clauseText(parts, "where"),
		"order by", strings.Join(by, ", "))
	return cannot(word.span, what, p.orElse(elsewhere, "This leaves them in, next to each other", sql))
}

// combined is the error for UNION, EXCEPT and INTERSECT, the token at which the
// first query ends.
func (p *parser) combined(word token) *diag.Error {
	name := strings.ToUpper(word.text)
	what := "combine two queries (" + name + ")"
	const instead = "run each query by itself"
	second := p.at + 1
	if p.tokens[min(second, len(p.tokens)-1)].is("all") {
		second++
	}
	left, right := p.parts(0, p.at), p.parts(min(second, len(p.tokens)-1), len(p.tokens)-1)
	same := func(word string) bool {
		return p.clauseText(left, word) != "" && strings.EqualFold(p.clauseText(left, word), p.clauseText(right, word))
	}
	if !same("select") || !same("from") || len(left) != 3 || p.clauseText(left, "where") == "" || p.clauseText(right, "where") == "" {
		return cannot(word.span, what, instead)
	}
	condition := func(parts map[string][2]int) string {
		return "(" + p.text(parts["where"][0]+1, parts["where"][1]) + ")"
	}
	join, end, lead := " or ", "", "Both read the same table, so this finds the rows of either, each of them once"
	switch {
	case word.is("except"):
		// NOT alone would drop the rows for which the second condition is NULL.
		join, end, lead = " and ", " is not true", "Both read the same table, so if no two rows have the same values in these columns, this finds the rows of the first that are not in the second"
	case word.is("intersect"):
		join, lead = " and ", "Both read the same table, so if no two rows have the same values in these columns, this finds the rows that are in both"
	}
	sql := joined(p.clauseText(left, "select"), p.clauseText(left, "from"), "where", condition(left)+join+condition(right)+end)
	return cannot(word.span, what, p.orElse(instead, lead, sql))
}

// asCall returns the query with name(args) in place of the text at span. A NOT in front of it gets
// parentheses where it could take in what stands next to it.
func (p *parser) asCall(at diag.Span, not bool, name string, args ...string) string {
	text := name + "(" + strings.Join(args, ", ") + ")"
	if not {
		text = "not " + text
		if !p.alone(at) {
			text = "(" + text + ")"
		}
	}
	return p.rewrite(at, text)
}

// alone reports that the text at span is a whole condition: what stands on
// either side of it is no operator that binds tighter than NOT.
func (p *parser) alone(at diag.Span) bool {
	before, after := token{kind: tokEOF}, token{kind: tokEOF}
	for _, t := range p.tokens {
		if t.span.End() <= at.Offset && t.kind != tokEOF {
			before = t
		}
		if t.span.Offset >= at.End() {
			after = t
			break
		}
	}
	free := func(t token, words ...string) bool {
		return t.kind == tokEOF || t.kind == tokSemicolon || t.isOp("(") || t.isOp(")") || t.isOp(",") ||
			slices.ContainsFunc(words, t.is)
	}
	return free(before, "where", "and", "or", "not", "select", "by") &&
		free(after, "and", "or", "as", "from", "order", "limit", "offset", "asc", "desc")
}

// operands reads the operator that is next and the operand after it. left is the
// text in front of the operator, which starts at start, right is what follows it,
// and at is the place of all three. It reports false if what follows is no
// operand that this package reads.
func (p *parser) operands(start int) (left, right string, at diag.Span, ok bool) {
	left = p.sql[start:p.end]
	p.next()
	from := p.peek().span.Offset
	_, err := p.prefixed(ast.OpNeg, func(t token) bool { return t.isOp("-") }, p.primary)
	return left, p.after(from), p.since(start), err == nil
}

// after returns the text from start to the end of the last token read. It is "" if
// nothing after start was read.
func (p *parser) after(start int) string { return p.sql[start:max(start, p.end)] }

// jsonPath returns the path of a JSON function for the operand of -> or ->>: a
// key, a path or the place of an element, from 0.
func jsonPath(operand ast.Expr) (string, bool) {
	l, ok := operand.(*ast.Literal)
	switch {
	case !ok || l.Text == "" && l.Kind == ast.LiteralString:
		return "", false
	case l.Kind == ast.LiteralNumber && !strings.ContainsAny(l.Text, ".eE_"):
		return "[" + l.Text + "]", true
	case l.Kind != ast.LiteralString || l.Text[0] == '$' || l.Text[0] == '/' || strings.ContainsAny(l.Text, `"\`):
		return "", false
	case keyword.Quote(l.Text) != l.Text && keyword.Lookup(l.Text) == 0:
		return `."` + l.Text + `"`, true
	}
	return "." + l.Text, true
}

// quoteString returns text as a string of SQL.
func quoteString(text string) string { return "'" + strings.ReplaceAll(text, "'", "''") + "'" }

// laterClause is the error for the clause that starts with t, which is next.
func (p *parser) laterClause(t token) *diag.Error {
	const sorted = elsewhere + ". The rows of a group are next to each other if the query sorts by it"
	switch strings.ToLower(t.text) {
	case "group":
		return p.grouping(t.span, "group rows (GROUP BY)")
	case "having":
		return p.grouping(t.span, "group rows (HAVING)")
	case "window":
		return cannot(t.span, "compare a row with the rows around it (WINDOW)", sorted)
	case "qualify":
		return cannot(t.span, "compare a row with the rows around it (QUALIFY)", sorted)
	case "using":
		return cannot(t.span, "take rows at random (USING SAMPLE)", "limit 10 gives the first 10 rows")
	case "fetch":
		return p.fetch(t)
	}
	return p.combined(t)
}

// fetch is the error for `fetch first 5 rows only`, the LIMIT of the SQL
// standard.
func (p *parser) fetch(t token) *diag.Error {
	err := cannot(t.span, "read FETCH", "limit 5 is another way to write fetch first 5 rows only")
	count, rest := "1", 2
	if number := p.peekAt(2); number.kind == tokNumber {
		count, rest = number.text, 3
	}
	first, row, only := p.peekAt(1), p.peekAt(rest), p.peekAt(rest+1)
	if (first.is("first") || first.is("next")) && (row.is("row") || row.is("rows")) && only.is("only") {
		return err.WithHint(p.rewrite(t.span.Cover(only.span), "limit "+count))
	}
	return err
}

// orderByAll is the error for ORDER BY ALL, whose ALL is next. The places of the
// columns say the same, if the select list shows how many there are.
func (p *parser) orderByAll(q *ast.Query, all token) *diag.Error {
	err := cannot(all.span, "sort by all the columns at once (ORDER BY ALL)", "write them one by one, as in order by 1, 2")
	p.next()
	how := p.end
	for t := p.peek(); t.is("asc") || t.is("desc") || t.is("nulls") || t.is("first") || t.is("last"); t = p.peek() {
		p.next()
	}
	direction := p.sql[how:p.end]
	var places []string
	for i, item := range q.Select {
		if _, star := item.Expr.(*ast.Star); star {
			return err
		}
		places = append(places, strconv.Itoa(i+1)+direction)
	}
	if places == nil {
		return err
	}
	return err.WithHint(p.rewrite(p.since(all.span.Offset), strings.Join(places, ", ")))
}

// otherQuantifier is the error for a comparison with ANY, SOME or ALL that is not
// = ANY. The operand in front of it starts at start.
func (p *parser) otherQuantifier(start int, op, word token) *diag.Error {
	name := op.text + " " + strings.ToUpper(word.text)
	at := op.span.Cover(word.span)
	switch comparison := comparisons[op.text]; {
	case comparison == ast.OpEq && word.is("some"):
		return cannot(at, "read "+name, "= any is another way to write it").WithHint(p.rewrite(word.span, "any"))
	case comparison == ast.OpNe && word.is("all"):
		left := p.sql[start:op.span.Offset]
		err := cannot(at, "read "+name, "not 'a' = any(tags) is another way to write 'a' <> all(tags)")
		if _, bad := p.primary(); bad == nil {
			all := p.since(start)
			text := "not " + strings.TrimSpace(left) + " = any" + p.sql[word.span.End():p.end]
			if !p.alone(all) {
				text = "(" + text + ")"
			}
			err.Hint = p.rewrite(all, text)
		}
		return err
	case comparison == ast.OpEq || comparison == ast.OpNe:
		return cannot(at, "compare a value with a list ("+name+")", "'a' = any(tags) tells whether the list has the value. For the rest, "+elsewhere)
	}
	most := "list_max(numbers), the largest element"
	if greater := op.text[0] == '>'; greater != word.is("all") {
		most = "list_min(numbers), the smallest element"
	}
	return cannot(at, "compare a value with a list ("+name+")", "compare it with "+most)
}

// inList is the error for `'web' in tags`, which reads a list without
// parentheses. left and list are its two sides, and left starts at start.
func (p *parser) inList(start int, in token, left, list string, isNot bool) *diag.Error {
	at := p.since(start)
	const what = "read IN without parentheses"
	if !isNot && p.alone(at) && p.filters(at) {
		return cannot(in.span, what, "'a' = any(tags) finds the rows whose list has a value").WithHint(p.rewrite(at, left+" = any("+list+")"))
	}
	if !isNot {
		return cannot(in.span, what, "list_contains(tags, 'a') tells whether a list has a value").WithHint(p.asCall(at, false, "list_contains", list, left))
	}
	sql := p.rewrite(at, "list_contains("+list+", "+left+") is not true")
	return cannot(in.span, what, p.orElse("list_contains(tags, 'a') tells whether a list has a value", "To keep the rows without a list too", sql)).
		WithHint(p.asCall(at, true, "list_contains", list, left))
}

// filters reports that the condition at span is all of a WHERE, or joined with
// others by nothing but AND and OR. There, NULL and false are the same.
func (p *parser) filters(at diag.Span) bool {
	where := p.parts(0, len(p.tokens)-1)["where"]
	for _, t := range p.tokens[where[0]:where[1]] {
		switch {
		case t.span.Offset >= at.Offset:
			return t.span.Offset == at.Offset // or the condition is in front of WHERE
		case t.is("not"), t.isOp("("):
			return false
		}
	}
	return false
}

// sortKey reports that the text at span is all of an entry of ORDER BY, but for
// its direction.
func (p *parser) sortKey(at diag.Span) bool {
	order := p.parts(0, len(p.tokens)-1)["order"]
	if order[1] <= order[0]+2 {
		return false
	}
	for _, entry := range p.entries(order[0]+2, order[1]) {
		if first, last := entry[0], entry[1]-1; first <= last && p.tokens[first].span.Offset == at.Offset {
			for last > first && (p.tokens[last].is("asc") || p.tokens[last].is("desc") || p.tokens[last].is("nulls") || p.tokens[last].is("first") || p.tokens[last].is("last")) {
				last--
			}
			return p.tokens[last].span.End() == at.End()
		}
	}
	return false
}

// pattern is the error for GLOB and SIMILAR TO, the token t. The text in front
// of it starts at start.
func (p *parser) pattern(start int, isNot bool, t token) *diag.Error {
	if t.is("glob") {
		return cannot(t.span, "match with GLOB", globs)
	}
	err := cannot(t.span, "match with SIMILAR TO", "regexp_matches(a, '^(?:b)$') is another way to write a similar to 'b'")
	left := p.after(start)
	if isNot {
		p.next()
	}
	p.next()
	if pattern := p.peekAt(1); p.accept("to") && pattern.kind == tokString && pattern.prefix == 0 {
		p.next()
		err.Hint = p.asCall(p.since(start), isNot, "regexp_matches", left, quoteString("^(?:"+pattern.text+")$"))
	}
	return err
}

// insideCall is the error for the word t inside the parentheses of the function
// call, which open.
func (p *parser) insideCall(open, t token, call string) *diag.Error {
	word := strings.ToLower(t.text)
	name := strings.ToUpper(call)
	at := func(i int) token { return p.tokens[min(i, len(p.tokens)-1)] }
	first := slices.IndexFunc(p.tokens, func(other token) bool { return other.span == open.span }) + 1
	last := p.closes(first - 1)
	whole := at(first - 2).span.Cover(at(last).span)
	switch {
	case word == "distinct" && strings.EqualFold(call, "count"):
		return cannot(t.span, "count the different values (count(distinct …))", elsewhere+". The equal values are next to each other if the query sorts by them")
	case word == "distinct" || word == "order" || word == "all" || word == "ignore" || word == "respect":
		return cannot(t.span, "read "+clauseName(word)+" inside a function ("+call+")", elsewhere)
	case strings.EqualFold(call, "trim"):
		err := cannot(t.span, "read "+strings.ToUpper(word)+" inside TRIM", "trim(a, 'x'), ltrim(a, 'x') and rtrim(a, 'x') take the characters after the text")
		from, function := first, "trim"
		switch {
		case at(first).is("leading"):
			from, function = first+1, "ltrim"
		case at(first).is("trailing"):
			from, function = first+1, "rtrim"
		case at(first).is("both"):
			from++
		}
		for i := from; i < last; i++ {
			if at(i).is("from") {
				args := []string{p.text(i+1, last), p.text(from, i)}
				err.Hint = p.asCall(whole, false, function, slices.DeleteFunc(args, func(s string) bool { return s == "" })...)
			}
		}
		return err
	case strings.EqualFold(call, "substring") || strings.EqualFold(call, "substr"):
		err := cannot(t.span, "read "+strings.ToUpper(word)+" inside "+name, "substring(a, 1, 3) takes the start and the length after the text")
		args, begin := []string{}, first
		for i := first; i < last; i++ {
			if at(i).is("from") || at(i).is("for") {
				args, begin = append(args, p.text(begin, i)), i+1
			}
		}
		if args = append(args, p.text(begin, last)); len(args) > 1 && t.is("from") {
			err.Hint = p.asCall(whole, false, "substring", args...)
		}
		return err
	}
	return cannot(t.span, "read "+clauseName(word)+" inside a function ("+call+")", "write the arguments with commas between them")
}

// closes returns the index of the token that closes the parenthesis at index
// open, or open itself.
func (p *parser) closes(open int) int {
	if p.closing == nil {
		p.closing = closingBrackets(p.tokens)
	}
	if end, ok := p.closing[open]; ok {
		return end
	}
	return open
}

// listLiteral is the error for a list or a list comprehension, which starts at t.
func (p *parser) listLiteral(t token) *diag.Error {
	end := p.closes(p.at)
	if end == p.at {
		return cannot(t.span, "make a list ([…])", makeList)
	}
	depth, loop := 0, -1
	for i := p.at + 1; i < end; i++ {
		switch u := p.tokens[i]; {
		case u.isOp("("), u.isOp("["):
			depth++
		case u.isOp(")"), u.isOp("]"):
			depth--
		case depth == 0 && u.is("for") && loop < 0:
			loop = i
		}
	}
	if loop < 0 {
		return cannot(t.span, "make a list ([…])", makeList)
	}
	err := cannot(t.span, "run an expression for each element of a list ([… for … in …])", eachElement)
	err.Hint = p.keyOfEach(t, loop, end)
	return err
}

// keyOfEach returns the query with `[x.name for x in labels]` as a JSON function,
// or "". loop and end are the indexes of its FOR and its closing bracket. The
// function gives texts, so it has the same answer only where the list is searched
// for a text.
func (p *parser) keyOfEach(t token, loop, end int) string {
	at := func(i int) token { return p.tokens[max(0, min(i, len(p.tokens)-1))] }
	name := p.at + 1
	if !isColumn(at(name)) || !strings.EqualFold(at(loop+1).text, at(name).text) || !at(loop+2).is("in") {
		return ""
	}
	path := "$[*]"
	for i := name + 1; i < loop; i += 2 {
		if !at(i).isOp(".") || !at(i+1).isName() {
			return ""
		}
		step, ok := jsonPath(&ast.Literal{Kind: ast.LiteralString, Text: at(i + 1).text})
		if !ok {
			return ""
		}
		path += step
	}
	for i := loop + 3; i < end; i++ {
		if at(i).is("if") {
			return ""
		}
	}
	before, after := at(p.at-2), at(end+1)
	contains := (before.is("list_contains") || before.is("array_contains") || before.is("list_has") || before.is("array_has")) &&
		after.isOp(",") && at(end+2).kind == tokString && at(end+3).isOp(")")
	anyOf := before.is("any") && after.isOp(")") && at(p.at-3).isOp("=") && at(p.at-4).kind == tokString
	if !contains && !anyOf || path == "$[*]" {
		return ""
	}
	return p.rewrite(t.span.Cover(at(end).span), "json_extract_string("+p.text(loop+3, end)+", "+quoteString(path)+")")
}

// unescaped returns the text of a string with escapes, and false if one of them
// is not a letter.
func unescaped(text string) (string, bool) {
	var b strings.Builder
	for i := 0; i < len(text); i++ {
		if text[i] != '\\' {
			b.WriteByte(text[i])
			continue
		}
		i++
		if i == len(text) {
			return "", false
		}
		switch text[i] {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case '\\', '\'', '"':
			b.WriteByte(text[i])
		default:
			return "", false
		}
	}
	return b.String(), true
}
