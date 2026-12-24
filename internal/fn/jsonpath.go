package fn

import (
	"math"
	"strings"

	"github.com/akira-toriyama/quern/internal/diag"
)

// Path says where in a JSON value to look. It has the two forms of DuckDB:
// $.a.b[0] and /a/b/0. A text that starts with neither $ nor / is one key, also
// if it has a dot in it.
type Path struct {
	steps []pathStep
	// Several says that the path has a * and finds any number of values. A
	// function then returns a list.
	Several bool
}

type pathStep struct {
	kind stepKind
	key  string
	n    uint64
}

type stepKind uint8

const (
	// stepKey is .key, a member of an object.
	stepKey stepKind = iota
	// stepIndex is [n], an element of an array, from 0.
	stepIndex
	// stepBack is [-n] or [#-n], an element counted from the end. The last is 1.
	stepBack
	// stepToken is a part of a path such as /a/0. It is a key in an object, and in
	// an array the index n, or noIndex.
	stepToken
	// stepNothing finds nothing, as [#] does: the place behind the last element.
	stepNothing
	// stepMembers is .*, every member of an object.
	stepMembers
	// stepElements is [*], every element of an array.
	stepElements
)

// noIndex is behind the end of every array.
const noIndex = math.MaxUint64

// IndexPath returns the path of element n of an array, from 0, or from the end
// if n is negative.
func IndexPath(n int64) Path {
	if n < 0 {
		return Path{steps: []pathStep{{kind: stepBack, n: -uint64(n)}}} // #nosec G115 -- the two's complement of n is what the minus sign negates
	}
	return Path{steps: []pathStep{{kind: stepIndex, n: uint64(n)}}}
}

// ParsePath reads a path. The error is a *diag.Error without a Span.
func ParsePath(text string) (Path, error) {
	switch {
	case text == "":
		return Path{}, nil
	case text[0] == '/':
		return pointer(text), nil
	case text[0] != '$' && strings.Contains(text, `"`):
		return pointer("/" + text), nil
	case text[0] != '$': // DuckDB reads it as $."text"
		step, _, problem := readQuotedKey(`"` + text + `"`)
		if problem != "" {
			return Path{}, diag.Errorf(diag.SQLSyntax, `the path '%s' cannot be read: write \\ for a backslash at the end of a key`, text)
		}
		return Path{steps: []pathStep{step}}, nil
	}
	var p Path
	for rest := text[1:]; rest != ""; {
		step, size, problem := readStep(rest)
		if problem == recursive {
			return Path{}, diag.Errorf(diag.UnsupportedSyntax, "quern cannot look at every depth of a JSON in this version, as the path '%s' does from '%s' on: name each key, or write * for every one", text, rest)
		}
		if problem != "" {
			return Path{}, diag.Errorf(diag.SQLSyntax, "the path '%s' cannot be read from '%s' on: %s", text, rest, problem)
		}
		p.steps = append(p.steps, step)
		p.Several = p.Several || step.kind == stepMembers || step.kind == stepElements
		rest = rest[size:]
	}
	return p, nil
}

// The problems of a path.
const (
	recursive  = ".."
	noStep     = "write .key or [index]"
	noKey      = `a key has to follow the dot, as in .name or ."a.b"`
	openKey    = `a key in quotes needs a character and a second quote, as in ."a.b"`
	wrongIndex = "an index is a number as in [0], [-1] for the last element, or [*]"
)

// readStep reads the step that text starts with, and returns its size. problem
// says why there is none.
func readStep(text string) (step pathStep, size int, problem string) {
	switch text[0] {
	case '.':
		step, size, problem = readKey(text[1:])
	case '[':
		step, size, problem = readIndex(text[1:])
	default:
		problem = noStep
	}
	return step, size + 1, problem
}

func readKey(text string) (step pathStep, size int, problem string) {
	switch {
	case text == "" || text == ".":
		return step, 0, noKey
	case text[0] == '.' || strings.HasPrefix(text, "**"):
		return step, 0, recursive
	case text[0] == '*':
		return pathStep{kind: stepMembers}, 1, ""
	case text[0] == '"':
		return readQuotedKey(text)
	}
	size = strings.IndexAny(text, ".[")
	switch size {
	case 0:
		return step, 0, noKey
	case -1:
		size = len(text)
	}
	return pathStep{kind: stepKey, key: text[:size]}, size, ""
}

// readQuotedKey reads a key between quotes. A backslash in it stands before a
// quote or a backslash, and is itself anywhere else.
func readQuotedKey(text string) (step pathStep, size int, problem string) {
	var key strings.Builder
	for i := 1; i < len(text); i++ {
		switch c := text[i]; {
		case c == '"':
			if key.Len() == 0 {
				return step, 0, openKey
			}
			return pathStep{kind: stepKey, key: key.String()}, i + 1, ""
		case c == '\\' && i+1 < len(text):
			i++
			if text[i] != '"' && text[i] != '\\' {
				key.WriteByte('\\')
			}
			key.WriteByte(text[i])
		default:
			key.WriteByte(c)
		}
	}
	return step, 0, openKey
}

func readIndex(text string) (step pathStep, size int, problem string) {
	end := strings.IndexByte(text, ']')
	if end < 0 {
		return step, 0, wrongIndex
	}
	index := text[:end]
	switch index {
	case "*":
		return pathStep{kind: stepElements}, end + 1, ""
	case "#":
		return pathStep{kind: stepNothing}, end + 1, ""
	}
	digits, back := strings.CutPrefix(strings.TrimPrefix(index, "#"), "-")
	n, ok := digitsOf(digits)
	if !ok || index[0] == '#' && !back {
		return step, 0, wrongIndex
	}
	if back && n > 0 { // [-0] is [0]
		return pathStep{kind: stepBack, n: n}, end + 1, ""
	}
	return pathStep{kind: stepIndex, n: n}, end + 1, ""
}

// digitsOf reads a number of 1 to 19 digits, as many as always fit in 64 bits.
func digitsOf(s string) (n uint64, ok bool) {
	if s == "" || len(s) > 19 {
		return 0, false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		n = n*10 + uint64(s[i]-'0')
	}
	return n, true
}

// pointer reads a path such as /a/b/0, a JSON pointer: ~1 in a key is a slash
// and ~0 is a tilde. One that is wrong finds nothing, as in DuckDB.
func pointer(text string) Path {
	var p Path
	for token := range strings.SplitSeq(text[1:], "/") {
		step := pathStep{kind: stepToken, n: noIndex}
		if n, ok := digitsOf(token); ok && (token == "0" || token[0] != '0') {
			step.n = n
		}
		if strings.Contains(token, "~") {
			rest := strings.NewReplacer("~0", "", "~1", "").Replace(token)
			if strings.Contains(rest, "~") {
				return Path{steps: []pathStep{{kind: stepNothing}}}
			}
			token = strings.NewReplacer("~0", "~", "~1", "/").Replace(token)
		}
		step.key = token
		p.steps = append(p.steps, step)
	}
	return p
}

// find calls found for each value that the path leads to from n: at most one,
// unless the path finds Several.
func (p Path) find(n node, found func(node)) { follow(p.steps, n, found) }

func follow(steps []pathStep, n node, found func(node)) {
	for i, s := range steps {
		if s.kind == stepMembers || s.kind == stepElements {
			want := shapeObject
			if s.kind == stepElements {
				want = shapeArray
			}
			if n.shape() == want {
				for _, child := range n.children() {
					follow(steps[i+1:], child, found)
				}
			}
			return
		}
		next, ok := s.next(n)
		if !ok {
			return
		}
		n = next
	}
	found(n)
}

// next returns the value that a step leads to from n, which is at most one. It
// reports false if there is none. A null that is there is one.
func (s pathStep) next(n node) (node, bool) {
	switch shape := n.shape(); {
	case shape == shapeObject && (s.kind == stepKey || s.kind == stepToken):
		for key, child := range n.children() {
			if key == s.key {
				return child, true
			}
		}
	case shape == shapeArray && s.kind == stepBack:
		size := uint64(0)
		for range n.children() {
			size++
		}
		if s.n <= size {
			return n.element(size - s.n)
		}
	case shape == shapeArray && (s.kind == stepIndex || s.kind == stepToken):
		return n.element(s.n)
	}
	return node{}, false
}
