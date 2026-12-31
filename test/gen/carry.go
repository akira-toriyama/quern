package gen

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// carry returns the SQL for DuckDB of changed, which a list makes of base, the SQL
// of a case: duck, the SQL of the case for DuckDB, with the changes that changed
// makes. It compares the texts by their parts (parts), so a part that duck writes
// in another form changes whole. So does a part that the texts may pair in more
// than one way, as each of the keys that duck writes four times for an ORDER BY of
// a column that mixes types (edits).
//
// changed may delete such a part with text around it, and it may add text next to
// one. Else carry says which part it is: its form for DuckDB depends on what it
// is. What changed adds goes to DuckDB as it is.
func carry(base, duck, changed string) (string, error) {
	if changed == base {
		return duck, nil
	}
	if duck == base {
		return changed, nil
	}
	b := parts(base)
	mine, theirs := edits(b, parts(changed)), edits(b, parts(duck))
	all := slices.Clone(mine)
	for _, d := range theirs {
		gone := false
		for _, u := range mine {
			if d.clashes(b, u) {
				return "", d.clash(b)
			}
			gone = gone || d.in(b, u)
		}
		if !gone {
			all = append(all, d)
		}
	}
	// An insertion comes before the part that starts where it is.
	slices.SortFunc(all, func(x, y edit) int { return cmp.Or(x.from-y.from, b2i(x.from < x.to)-b2i(y.from < y.to)) })
	var out strings.Builder
	at := 0
	for _, e := range all {
		out.WriteString(strings.Join(b[at:e.from], ""))
		out.WriteString(e.text)
		at = e.to
	}
	out.WriteString(strings.Join(b[at:], ""))
	return out.String(), nil
}

// edit replaces the parts of base from from up to to with text. An edit with from
// == to inserts text.
type edit struct {
	from, to int
	text     string
}

// loose reports that e replaces nothing but spaces of base. Its text may then
// belong to the part in front of them or to the one after them.
func (e edit) loose(base []string) bool {
	return !slices.ContainsFunc(base[e.from:e.to], func(p string) bool { return !space(p) })
}

// in reports that e, an edit of duck, goes away with u, an edit of changed that
// leaves nothing but spaces, commas and parentheses in the place of the parts that
// hold e. A loose e has to be inside u, and not at an end of it. Any other e has to
// end in a comma if and only if its text does, and to start in one if and only if
// its text does. Else some of its text belongs to the part next to it, as `t."a"
// as` that ends the text of `* exclude (b),` belongs to the "a" after it in `t."a"
// as "a"`.
func (e edit) in(base []string, u edit) bool {
	if strings.TrimFunc(u.text, delimiter) != "" || u.from > e.from || e.to > u.to {
		return false
	}
	if e.loose(base) {
		return u.from < e.from && e.to < u.to
	}
	first, last := ends(base[e.from:e.to])
	textFirst, textLast := ends(parts(e.text))
	return (first == ",") == (textFirst == ",") && (last == ",") == (textLast == ",")
}

// delimiter reports that r is a space, a comma or a parenthesis.
func delimiter(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune(",()", r) }

// ends returns the first and the last of the parts that are not spaces, or "".
func ends(ps []string) (first, last string) {
	for _, p := range ps {
		if !space(p) {
			first = cmp.Or(first, p)
			last = p
		}
	}
	return first, last
}

// clashes reports that e, an edit of duck, and u, an edit of changed, change the
// same part, or that the order of their texts is not known: e is loose and next to
// u or in it, or u inserts text inside the parts that e replaces. Else an
// insertion of changed next to the parts that duck changes comes before or after
// them.
func (e edit) clashes(base []string, u edit) bool {
	switch {
	case e.in(base, u):
		return false
	case e.loose(base):
		return e.from <= u.to && u.from <= e.to
	case u.from == u.to:
		return e.from < u.from && u.from < e.to
	}
	return e.from < u.to && u.from < e.to
}

// clash says which part of base duck has in another form.
func (e edit) clash(base []string) error {
	if !e.loose(base) {
		return fmt.Errorf("the case gives DuckDB %q as %q, and sql changes it", strings.Join(base[e.from:e.to], ""), e.text)
	}
	before, after := "the start", "the end"
	for i := e.from - 1; i >= 0; i-- {
		if !space(base[i]) {
			before = fmt.Sprintf("%q", base[i])
			break
		}
	}
	for _, p := range base[e.to:] {
		if !space(p) {
			after = fmt.Sprintf("%q", p)
			break
		}
	}
	return fmt.Errorf("the case adds %q for DuckDB between %s and %s, and sql changes what is there", e.text, before, after)
}

// edits returns the edits that make b of a. A part of a is kept if it pairs with
// the same part of b in the pairing that keeps the most parts and pairs each as
// early as it can, and in the one that pairs each as late as it can. Each edit
// changes the parts between two kept ones, and takes in a kept part other than a
// comma between it and the edit before it: that part is in what they change, as
// v is in `case when v is null then … end`. An edit whose text opens or closes more
// parentheses than its parts is a piece of a change that goes on after it: it
// takes in the next edit, and the kept parts between them. An edit that replaces
// more than spaces keeps the spaces at its ends that its text has there too.
func edits(a, b []string) []edit {
	first, last := pairs(a, b, false), pairs(a, b, true)
	var found []edit
	i, j := 0, 0 // the first parts after the last kept ones
	for k := 0; k <= len(a); k++ {
		next := len(b)
		if k < len(a) {
			if first[k] < 0 || first[k] != last[k] {
				continue
			}
			next = first[k]
		}
		if k > i || next > j {
			e := edit{from: i, to: k, text: strings.Join(b[j:next], "")}
			if n := len(found); n > 0 && found[n-1].to == i-1 && !space(a[i-1]) && a[i-1] != "," {
				e = edit{from: found[n-1].from, to: k, text: found[n-1].text + a[i-1] + e.text}
				found = found[:n-1]
			}
			found = append(found, e)
		}
		i, j = k+1, next+1
	}
	// The pieces are as `null as flag from (select unnest(r) from (select
	// unnest(tasks)` and `stdin))` of `… as flag from stdin.tasks`, where `as flag
	// from` pairs with `as r from`.
	var whole []edit
	open := 0 // how many more parentheses the last edit opens than its parts
	for _, e := range found {
		if open != 0 {
			p := whole[len(whole)-1]
			e = edit{from: p.from, to: e.to, text: p.text + strings.Join(a[p.to:e.from], "") + e.text}
			whole = whole[:len(whole)-1]
		}
		open = depth(e.text) - depth(strings.Join(a[e.from:e.to], ""))
		whole = append(whole, e)
	}
	found = whole
	for n, e := range found {
		if e.loose(a) {
			continue
		}
		for space(a[e.from]) && strings.HasPrefix(e.text, a[e.from]) {
			e.text = e.text[len(a[e.from]):]
			e.from++
		}
		for space(a[e.to-1]) && strings.HasSuffix(e.text, a[e.to-1]) {
			e.text = e.text[:len(e.text)-len(a[e.to-1])]
			e.to--
		}
		found[n] = e
	}
	return found
}

// pairs returns, for each part of a, the part of b that it pairs with in a
// pairing that keeps the most parts, or -1: of those pairings, the one in which
// each part pairs as early as it can, or as late as it can if late is set.
func pairs(a, b []string, late bool) []int {
	n, m := len(a), len(b)
	if late {
		a, b = slices.Clone(a), slices.Clone(b)
		slices.Reverse(a)
		slices.Reverse(b)
	}
	// most[i][j] is how many parts a[i:] and b[j:] keep.
	most := make([][]int32, n+1)
	for i := range most {
		most[i] = make([]int32, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				most[i][j] = most[i+1][j+1] + 1
			} else {
				most[i][j] = max(most[i+1][j], most[i][j+1])
			}
		}
	}
	pair := make([]int, n)
	for i := range pair {
		pair[i] = -1
	}
	for i, j := 0, 0; i < n && j < m; {
		switch {
		case a[i] == b[j] && most[i][j] == most[i+1][j+1]+1:
			pair[i] = j
			i, j = i+1, j+1
		case most[i+1][j] == most[i][j]:
			i++ // so that the parts after it pair early
		default:
			j++
		}
	}
	if late {
		slices.Reverse(pair)
		for i, j := range pair {
			if j >= 0 {
				pair[i] = m - 1 - j
			}
		}
	}
	return pair
}

// parts splits SQL into runs of spaces, commas, and the runs of other text between
// them, each without the closing parentheses at its end, which are parts of their
// own: a clause that ends inside parentheses ends before them. A text or a name in
// quotes is never split, though it holds a space, a comma or a parenthesis. Joined,
// the parts are the SQL.
func parts(sql string) []string {
	var out []string
	for len(sql) > 0 {
		end, closed := 0, 0
		switch {
		case space(sql):
			end = len(sql) - len(strings.TrimLeftFunc(sql, unicode.IsSpace))
		case sql[0] == ',':
			end = 1
		default:
			for end < len(sql) && !space(sql[end:]) && sql[end] != ',' {
				r, size := utf8.DecodeRuneInString(sql[end:])
				end += size
				if r == '\'' || r == '"' {
					end = closing(sql, end, r)
					closed = end
				}
			}
		}
		text := sql[:closed] + strings.TrimRight(sql[closed:end], ")")
		if text != "" {
			out = append(out, text)
		}
		for range end - len(text) {
			out = append(out, ")")
		}
		sql = sql[end:]
	}
	return out
}

// closing returns where the text in quotes that starts before at ends: after the
// first quote from at that is not doubled, or at the end of sql.
func closing(sql string, at int, quote rune) int {
	for {
		i := strings.IndexRune(sql[at:], quote)
		if i < 0 {
			return len(sql)
		}
		at += i + 1
		if at == len(sql) || rune(sql[at]) != quote {
			return at
		}
		at++
	}
}

// depth returns how many more parentheses sql opens than it closes, outside
// quotes.
func depth(sql string) int {
	n := 0
	for i := 0; i < len(sql); i++ {
		switch sql[i] {
		case '(':
			n++
		case ')':
			n--
		case '\'', '"':
			i = closing(sql, i+1, rune(sql[i])) - 1
		}
	}
	return n
}

// space reports that the text starts with a space.
func space(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return unicode.IsSpace(r)
}
