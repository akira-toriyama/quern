package bind

import (
	"fmt"
	"slices"
	"strings"

	"github.com/akira-toriyama/quern/internal/ast"
	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/internal/keyword"
	"github.com/akira-toriyama/quern/internal/plan"
	"github.com/akira-toriyama/quern/internal/value"
)

// This file has the errors for a key that no row has. The key is often there, at
// another place: inside an object, or in the rows of a list in one outer object.

// Step is one key on the way to an InnerKey.
type Step struct {
	Key string
	// Arrays is how many arrays, one inside the other, are between this key and
	// the next step.
	Arrays int
}

// InnerKey is a key inside the values of a column that the query does not use.
type InnerKey struct {
	// Path leads from a row to the key: the column is the first step, and the key
	// the last.
	Path []Step
	// Has is how many objects have the key, of the Objects that are there.
	Has, Objects int
}

const (
	// maxKeys is how many keys a message lists. A row with more of them is not
	// read at a glance, and the candidates name the closest.
	maxKeys = 20
	// maxPlaces is how many places a message names.
	maxPlaces = 3
)

// cannot is the error for SQL that DuckDB runs and this package does not.
func cannot(at diag.Span, what, instead string) *diag.Error { return diag.Cannot(at, what, instead) }

// elsewhere ends the message where nothing that quern runs comes near.
const elsewhere = diag.Elsewhere

// written returns name as a query has to spell it.
func written(name string) string {
	if keyword.IsColumn(name) && keyword.Shown(name) == name {
		return name
	}
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// afterDot is written for a name after a dot, where any keyword can stand.
func afterDot(name string) string {
	if keyword.Shown(name) == name {
		return name
	}
	return written(name)
}

// pathText is the way to a key as SQL: labels[1].name, with the first element of
// a list. marked writes labels[].name instead, for all of them.
func pathText(path []Step, marked bool) string {
	var b strings.Builder
	for i, step := range path {
		if i > 0 {
			b.WriteString("." + afterDot(step.Key))
		} else {
			b.WriteString(written(step.Key))
		}
		element := "[1]"
		if marked {
			element = "[]"
		}
		b.WriteString(strings.Repeat(element, step.Arrays))
	}
	return b.String()
}

func inLists(path []Step) bool {
	return slices.ContainsFunc(path, func(s Step) bool { return s.Arrays > 0 })
}

// places returns where in the input a key called name is, but for the top of a
// row. The keys with that very spelling go before all others.
func (b *binder) places(name string) []InnerKey {
	var exact, folded []InnerKey
	add := func(key InnerKey) {
		switch last := key.Path[len(key.Path)-1].Key; {
		case last == name:
			exact = append(exact, key)
		case value.EqualName(last, name):
			folded = append(folded, key)
		}
	}
	for _, key := range b.inner() {
		add(key)
	}
	if exact != nil {
		return exact
	}
	return folded
}

// inner returns the keys inside all columns: those of Source.Inner, and those in
// the types of the columns that the query uses.
func (b *binder) inner() []InnerKey {
	keys := slices.Clone(b.src.Inner)
	var walk func(path []Step, t value.Type)
	walk = func(path []Step, t value.Type) {
		if len(path) > 20 {
			return
		}
		for t.Elem != nil && len(t.Fields) == 0 {
			t = *t.Elem
			path = slices.Clone(path)
			path[len(path)-1].Arrays++
		}
		for _, field := range t.Fields {
			next := append(slices.Clone(path), Step{Key: field.Name})
			keys = append(keys, InnerKey{Path: next})
			walk(next, field.Type)
		}
	}
	for _, column := range b.src.Columns {
		walk([]Step{{Key: column.Name}}, column.Type)
	}
	return keys
}

// tableText is the table as FROM has it, without an alias. A query in
// parentheses has only its alias, or the name that it has without one.
func (b *binder) tableText() string {
	from := b.query.From
	switch {
	case from == nil && len(b.query.Unnests) == 0:
		// A query without FROM, which readsAColumn binds over no table.
		return b.src.Name
	case from == nil:
		// A query inside an expression, whose FROM starts with an UNNEST.
		return textOf(b.sql, b.query.Unnests[0].Span)
	}
	if from.Query != nil {
		if from.Alias == nil {
			return "the query in FROM"
		}
		return b.from
	}
	at := from.Name.Span
	if n := len(from.Place); n > 0 {
		at = at.Cover(from.Place[n-1].Span)
	}
	return textOf(b.sql, at)
}

// noKey says that no row has the key name.
func (b *binder) noKey(name string) string {
	switch n := b.src.Rows; {
	case n > 1:
		return fmt.Sprintf("none of the %d rows of %s has the key %q", n, b.tableText(), name)
	case n == 1:
		return fmt.Sprintf("the one row of %s has no key %q", b.tableText(), name)
	}
	return fmt.Sprintf("%s has no column %q", b.tableText(), name)
}

// missing is the error for name, which is no key of the rows.
func (b *binder) missing(name ast.Ident) *diag.Error {
	err := diag.Errorf(diag.ColumnNotFound, "%s", b.noKey(name.Name)).At(name.Span)
	places := b.places(name.Name)
	if len(places) == 0 {
		if slices.ContainsFunc(b.lists, func(t *listTable) bool { return t.from.Each }) {
			// A column that json_each has in DuckDB, and no key of the rows.
			if err := b.documentColumn(name); err != nil {
				return err
			}
		}
		names := b.names()
		if b.derived {
			// What the query around another one can read are the columns of its result.
			text, unique := columnsText(names)
			err.Message += text
			return err.WithCandidates(similar(unique, name.Name)...)
		}
		err.Message += keysText("Its keys are", "Its only key is", names)
		if len(names) == 1 && names[0] == "json" {
			err.Message += ". That is also the column of rows that are not objects: json[1] is the first element of a row that is an array"
		}
		if b.src.InnerCut {
			err.Message += ". It can still be inside one of them: not all of what they hold was searched"
		}
		var columns []string
		each := false
		for _, t := range b.lists {
			columns = append(columns, t.names()...)
			each = each || t.from.Each
		}
		switch {
		case len(columns) == 1:
			err.Message += ". The UNNEST " + written(b.lists[0].table) + " has the column " + written(columns[0])
		case len(b.lists) == 1 && value.EqualName(b.lists[0].table, fn.JSONEach.Name):
			err.Message += keysText("json_each has the columns", "", columns)
		case len(b.lists) == 1:
			err.Message += keysText("The json_each "+written(b.lists[0].table)+" has the columns", "", columns)
		case each:
			err.Message += keysText("The other tables of FROM have the columns", "", columns)
		case len(columns) > 1:
			err.Message += keysText("The UNNESTs have the columns", "", columns)
		}
		return err.WithCandidates(similar(append(slices.Clone(names), columns...), name.Name)...)
	}
	if b.inOuterObject(err, name, places) {
		return err
	}
	if len(places) > 1 {
		var at []string
		for _, place := range places[:min(len(places), maxPlaces)] {
			at = append(at, pathText(place.Path, true))
		}
		err.Message += ". It is inside: " + strings.Join(at, ", ")
		if more := len(places) - maxPlaces; more > 0 {
			err.Message += fmt.Sprintf(" and %d more", more)
		}
		if first := places[0].Path; b.src.Rows == 1 && first[0].Arrays == 1 {
			err.Message += ". A list is read as rows by its name in FROM, as in from " + b.tableText() + "." + afterDot(first[0].Key)
		}
		b.keysAsData(err, name, places)
		return err
	}
	path := places[0].Path
	if !inLists(path) {
		text := pathText(path, false)
		err.Message += ". It is inside: " + text
		return err.WithHint(b.everywhere(name, text))
	}
	err.Message += fmt.Sprintf(". It is in a list, %s: %s is that of the first element", pathText(path, true), pathText(path, false))
	return err
}

// everywhere returns the query with text in place of name, a key that no row
// has, at every place where the query reads a column of that spelling. The same
// name twice is the same mistake twice, and a query with only the first one
// corrected stops at the second. Where the select list gives the name to an
// alias, another place can mean the alias, so only name itself is corrected.
func (b *binder) everywhere(name ast.Ident, text string) string {
	at := []diag.Span{name.Span}
	isAlias := slices.ContainsFunc(b.query.Select, func(item ast.SelectItem) bool {
		return item.Alias != nil && value.EqualName(item.Alias.Name, name.Name)
	})
	for _, ref := range newReads(b.query, b.src.Name).refs {
		column := ref.Path[0]
		for _, table := range b.tables {
			if n := len(table); table.starts(ref.Path) && n < len(ref.Path) {
				column = ref.Path[n]
				break
			}
		}
		if !isAlias && column.Name == name.Name && !slices.Contains(at, column.Span) {
			at = append(at, column.Span)
		}
	}
	// The last one first, so that the places of the others stay right.
	slices.SortFunc(at, func(a, b diag.Span) int { return b.Offset - a.Offset })
	sql := b.sql
	for _, span := range at {
		sql = rewrite(sql, span, text)
	}
	return sql
}

// columnsText lists the columns of the result of a query for a message, each
// name once. Two columns of one name keep it, and the name means the first of
// them (derived.go), which the text then says. unique are the names in the list.
func columnsText(names []string) (text string, unique []string) {
	count := map[string]int{}
	for _, name := range names {
		if count[name] == 0 {
			unique = append(unique, name)
		}
		count[name]++
	}
	if len(unique) == len(names) {
		return keysText("Its columns are", "Its only column is", names), unique
	}
	if len(names) > maxKeys {
		return "", unique
	}
	list := make([]string, len(unique))
	for i, name := range unique {
		switch n := count[name]; n {
		case 1:
			list[i] = written(name)
		case 2:
			list[i] = written(name) + " (twice)"
		default:
			list[i] = fmt.Sprintf("%s (%d times)", written(name), n)
		}
	}
	return ". Its columns are: " + strings.Join(list, ", ") + ". A name means the first column that has it: give each column a name of its own with AS", unique
}

// keysText lists names for a message, or is "" if there are too many. many and
// one lead to the list.
func keysText(many, one string, names []string) string {
	switch {
	case len(names) == 0 || len(names) > maxKeys:
		return ""
	case len(names) == 1:
		return ". " + one + " " + written(names[0])
	}
	list := make([]string, len(names))
	for i, name := range names {
		list[i] = written(name)
	}
	return ". " + many + ": " + strings.Join(list, ", ")
}

// inOuterObject adds to err that the input is one object with the rows in a list
// inside it, if all the places are in the elements of one list. It adds the query
// over that list, if the list has everything that the query reads.
func (b *binder) inOuterObject(err *diag.Error, name ast.Ident, places []InnerKey) bool {
	if b.src.Rows != 1 {
		return false
	}
	var list []Step
	best := places[0]
	for i, place := range places {
		n := slices.IndexFunc(place.Path, func(s Step) bool { return s.Arrays > 0 })
		if n < 0 || place.Path[n].Arrays != 1 || i > 0 && !slices.Equal(list, place.Path[:n+1]) {
			return false
		}
		list = place.Path[:n+1]
		if len(place.Path) < len(best.Path) {
			best = place
		}
	}
	table := b.tableText()
	for _, step := range list {
		table += "." + afterDot(step.Key)
	}
	rest := best.Path[len(list):]
	what := pathText(best.Path[:len(list)], true)
	what = strings.TrimSuffix(what, "[]")
	alone := len(places) == 1 || len(rest) == 1
	switch {
	case !alone:
		var at []string
		for _, place := range places[:min(len(places), maxPlaces)] {
			at = append(at, pathText(place.Path, true))
		}
		err.Message += fmt.Sprintf(". It is inside: %s. from %s reads the objects in %s as rows", strings.Join(at, ", "), table, what)
		return true
	case len(rest) == 1 && best.Objects > 0:
		err.Message += fmt.Sprintf(". %d of the %d objects in %s have it, and from %s reads those objects as rows", best.Has, best.Objects, what, table)
	case len(rest) == 1:
		err.Message += fmt.Sprintf(". The objects in %s have it, and from %s reads those objects as rows", what, table)
	case inLists(rest):
		err.Message += fmt.Sprintf(". It is inside: %s. from %s reads the objects in %s as rows, and the list %s is then in a column", pathText(best.Path, true), table, what, strings.TrimSuffix(pathText(rest[:len(rest)-1], true), "[]"))
		return true
	default:
		err.Message += fmt.Sprintf(". It is inside: %s. from %s reads the objects in %s as rows, and it is then %s", pathText(best.Path, true), table, what, pathText(rest, false))
	}
	if !b.allIn(list, name) {
		if hint := b.besideOuter(list, what, name, best.Path[len(list):]); hint != "" {
			err.Message += fmt.Sprintf(". With the other keys of %s beside them: from %s, unnest(%s) as u(item), and item.%s", b.tableText(), b.tableText(), what, pathText(rest, false))
			err.Hint = hint
		}
		return true
	}
	sql := b.sql
	from := b.query.From.Name.Span
	if n := len(b.query.From.Place); n > 0 {
		from = from.Cover(b.query.From.Place[n-1].Span)
	}
	key := textOf(b.sql, name.Span)
	if len(rest) > 1 {
		key = pathText(rest, false)
	}
	// The later part goes first, so that the place of the other stays right.
	if from.Offset > name.Span.Offset {
		sql = rewrite(rewrite(sql, from, table), name.Span, key)
	} else {
		sql = rewrite(rewrite(sql, name.Span, key), from, table)
	}
	err.Hint = sql
	return true
}

// besideOuter returns the query that reads the objects in list with an UNNEST,
// and beside them the keys of the one row, as total in {"total": 3, "items": […]}:
// from stdin, unnest(items) as u(item), with item.id in the place of id, the key
// name of those objects at rest. It is "" unless every other column of the query
// is a key of the row or of those objects, or if the query reads a whole row or
// has an UNNEST already.
func (b *binder) besideOuter(list []Step, what string, name ast.Ident, rest []Step) string {
	const table, column = "u", "item"
	if len(b.lists) > 0 || len(rest) == 0 || b.query.From == nil {
		return ""
	}
	var keys []string
	for _, key := range b.inner() {
		if len(key.Path) == len(list)+1 && slices.Equal(key.Path[:len(list)], list) {
			keys = append(keys, key.Path[len(list)].Key)
		}
	}
	if at, _ := find(b.src.Names, column); at >= 0 || slices.ContainsFunc(b.src.Names, func(n string) bool { return value.EqualName(n, table) }) {
		return ""
	}
	r := newReads(b.query, b.src.Name)
	if r.row || r.all {
		return ""
	}
	type edit struct {
		at   diag.Span
		text string
	}
	edits := []edit{{b.query.From.Span, textOf(b.sql, b.query.From.Span) + ", unnest(" + what + ") as " + table + "(" + column + ")"}}
	for _, ref := range r.refs {
		first := ref.Path[0]
		for _, t := range r.tables {
			if t.starts(ref.Path) && len(t) < len(ref.Path) {
				first = ref.Path[len(t)]
				break
			}
		}
		isAlias := slices.ContainsFunc(b.query.Select, func(item ast.SelectItem) bool {
			return item.Alias != nil && value.EqualName(item.Alias.Name, first.Name)
		})
		outer, _ := find(b.src.Names, first.Name)
		inner, _ := find(keys, first.Name)
		switch {
		case first.Span == name.Span && first.Span == ref.Path[0].Span:
			edits = append(edits, edit{name.Span, column + "." + pathText(rest, false)})
		case outer >= 0 || isAlias && len(ref.Path) == 1:
		case inner >= 0 && first.Span == ref.Path[0].Span:
			edits = append(edits, edit{first.Span, column + "." + textOf(b.sql, first.Span)})
		default:
			return ""
		}
	}
	// The last one first, so that the places of the others stay right.
	slices.SortFunc(edits, func(x, y edit) int { return y.at.Offset - x.at.Offset })
	sql := b.sql
	for i, e := range edits {
		if i > 0 && e.at == edits[i-1].at {
			continue
		}
		sql = rewrite(sql, e.at, e.text)
	}
	return sql
}

// allIn reports whether every column of the query but the one at except is a key
// of the objects in list.
func (b *binder) allIn(list []Step, except ast.Ident) bool {
	var keys []string
	for _, key := range b.inner() {
		if len(key.Path) == len(list)+1 && slices.Equal(key.Path[:len(list)], list) {
			keys = append(keys, key.Path[len(list)].Key)
		}
	}
	r := newReads(b.query, b.src.Name)
	if r.row {
		return false
	}
	for _, ref := range r.refs {
		path := ref.Path
		for _, table := range r.tables {
			if table.starts(path) && len(table) < len(path) {
				path = path[len(table):]
				break
			}
		}
		name := path[0]
		isAlias := slices.ContainsFunc(b.query.Select, func(item ast.SelectItem) bool {
			return item.Alias != nil && value.EqualName(item.Alias.Name, name.Name)
		})
		if at, _ := find(keys, name.Name); at < 0 && name.Span != except.Span && (!isAlias || len(path) > 1) {
			return false
		}
	}
	return true
}

// quotedText is err, the error of operand for the side e of a comparison, unless
// e is a name in double quotes that is no key. Then a text was meant, which SQL
// has in single quotes.
func (b *binder) quotedText(e ast.Expr, err error) error {
	ref, ok := e.(*ast.ColumnRef)
	if !ok || len(ref.Path) != 1 || !ref.Path[0].Quoted || kindOf(err) != diag.ColumnNotFound || len(b.places(ref.Path[0].Name)) > 0 {
		return err
	}
	name := ref.Path[0]
	return diag.Errorf(diag.ColumnNotFound, "%s in double quotes is a name, and %s. A text is in single quotes", textOf(b.sql, name.Span), b.noKey(name.Name)).
		At(name.Span).
		WithHint(rewrite(b.sql, name.Span, "'"+strings.ReplaceAll(name.Name, "'", "''")+"'"))
}

// compared is operand for one side of a comparison.
func (b *binder) compared(e ast.Expr) (plan.Expr, error) {
	x, err := b.operand(e)
	if err != nil {
		return nil, b.quotedText(e, err)
	}
	return x, nil
}
