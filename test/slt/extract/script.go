package main

import (
	"fmt"
	"strconv"
	"strings"
)

// record is one statement or query of a .test file, with the variables of the
// loops around it filled in.
type record struct {
	// line is where the SQL starts, counted from 1.
	line int
	sql  string
	// fails says that the file expects DuckDB to refuse the SQL.
	fails bool
	// skip is the reason why the record is not for this DuckDB, or "".
	skip string
}

// script is a .test file as it runs from top to bottom.
type script struct {
	records []record
	// stop is why the records end before the file does, or "".
	stop string
}

// maxLoop is the most passes of one loop that are run. The longer loops only
// fill tables with rows.
const maxLoop = 100

// provided are the names after `require` that the pinned binary meets, or that
// make no difference to the result of a query. A file that requires anything
// else ends there.
var provided = words(`
json icu core_functions skip_reload noforcestorage no_force_storage no_alternative_verify
no_vector_verification notwindows notmingw 64bit longdouble strinline ram
no_extension_autoloading allow_unsigned_extensions vector_size exact_vector_size block_size
no_latest_storage linux
`)

// lists are the values that stand for a <name> in a foreach. The test runner of
// DuckDB defines them.
var lists = map[string]string{
	"<signed>":   "tinyint smallint integer bigint hugeint",
	"<unsigned>": "utinyint usmallint uinteger ubigint uhugeint",
	"<integral>": "tinyint smallint integer bigint hugeint utinyint usmallint uinteger ubigint uhugeint",
	"<numeric>":  "tinyint smallint integer bigint hugeint utinyint usmallint uinteger ubigint uhugeint float double",
	"<alltypes>": "tinyint smallint integer bigint hugeint utinyint usmallint uinteger ubigint uhugeint float double bool interval varchar",
}

func words(list string) map[string]bool {
	m := map[string]bool{}
	for w := range strings.FieldsSeq(list) {
		m[w] = true
	}
	return m
}

// parseScript reads the text of a .test file. The format is that of
// https://duckdb.org/docs/2.0/dev/sqllogictest/overview. It has no error: a
// directive that this function does not know ends the script and is named in
// stop.
func parseScript(text string) script {
	p := &scriptParser{lines: strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")}
	p.block(0, len(p.lines), nil)
	return p.out
}

type scriptParser struct {
	lines []string
	out   script
	// skipping is set between `mode skip` and `mode unskip`.
	skipping bool
}

// variable is a loop variable and its value in this pass.
type variable struct{ name, value string }

// block runs the lines from start up to end and reports whether the script goes
// on after them.
func (p *scriptParser) block(start, end int, vars []variable) bool {
	condition := ""
	for i := start; i < end; {
		line := strings.TrimSpace(p.lines[i])
		if line == "" || strings.HasPrefix(line, "#") {
			i++
			continue
		}
		fields := strings.Fields(line)
		switch fields[0] {
		case "skipif", "onlyif":
			condition = "it is under a skipif or an onlyif"
			i++
			continue
		case "statement", "query":
			r, next := p.record(i, end, fields, vars)
			if p.skipping {
				condition = "it is under mode skip"
			}
			r.skip = condition
			p.out.records = append(p.out.records, r)
			i = next
		case "loop", "foreach", "concurrentloop", "concurrentforeach":
			body := i + 1
			last, ok := p.endOfLoop(body, end)
			if !ok {
				return p.stopAt(i, "a loop without an endloop")
			}
			if strings.HasPrefix(fields[0], "concurrent") {
				return p.stopAt(i, fields[0])
			}
			passes, err := loopPasses(fields)
			if err != nil {
				return p.stopAt(i, err.Error())
			}
			for _, pass := range passes[:min(len(passes), maxLoop)] {
				if !p.block(body, last, append(vars[:len(vars):len(vars)], pass...)) {
					return false
				}
			}
			i = last + 1
		case "require":
			if len(fields) < 2 || !provided[strings.ToLower(fields[1])] {
				return p.stopAt(i, line)
			}
			i++
		case "mode":
			if len(fields) > 1 && (fields[1] == "skip" || fields[1] == "unskip") {
				p.skipping = fields[1] == "skip"
			}
			i++
		case "load", "require-env", "require-env-not", "unzip":
			// The database comes from a file.
			if fields[0] == "load" && len(p.out.records) == 0 && len(fields) < 3 {
				i++
				continue
			}
			return p.stopAt(i, fields[0])
		case "halt":
			return p.stopAt(i, "halt")
		case "restart", "reconnect", "hash-threshold", "set", "reset", "sleep", "tags", "test-env":
			i++
		default:
			return p.stopAt(i, "the directive "+fields[0])
		}
		condition = ""
	}
	return true
}

func (p *scriptParser) stopAt(i int, why string) bool {
	p.out.stop = fmt.Sprintf("line %d: %s", i+1, why)
	return false
}

// record reads the statement or query whose first line is i, and returns the
// line after it.
func (p *scriptParser) record(i, end int, fields []string, vars []variable) (record, int) {
	r := record{line: i + 2, fails: len(fields) > 1 && fields[1] == "error"}
	var sql []string
	for i++; i < end && p.lines[i] != "" && p.lines[i][0] != '#' && p.lines[i] != "----"; i++ {
		sql = append(sql, p.lines[i])
	}
	r.sql = strings.Join(sql, "\n")
	for _, v := range vars {
		// The form with a dollar sign is the older one, and both are in use.
		r.sql = strings.ReplaceAll(r.sql, "${"+v.name+"}", v.value)
		r.sql = strings.ReplaceAll(r.sql, "{"+v.name+"}", v.value)
	}
	// Nothing reads the expected result, which ends at an empty line. Without one,
	// the next line can be a directive.
	if i < end && p.lines[i] == "----" {
		for i < end && p.lines[i] != "" {
			i++
		}
	}
	return r, i
}

// endOfLoop returns the line of the endloop that closes a loop whose body
// starts at i.
func (p *scriptParser) endOfLoop(i, end int) (int, bool) {
	depth := 1
	for ; i < end; i++ {
		word, _, _ := strings.Cut(strings.TrimSpace(p.lines[i]), " ")
		switch word {
		case "loop", "foreach", "concurrentloop", "concurrentforeach":
			depth++
		case "endloop":
			if depth--; depth == 0 {
				return i, true
			}
		}
	}
	return 0, false
}

// loopPasses returns the variables of each pass: `loop i 0 10`, `foreach t a b`
// and `foreach t,n a,1 b,2`.
func loopPasses(fields []string) ([][]variable, error) {
	if fields[0] == "loop" {
		if len(fields) != 4 {
			return nil, fmt.Errorf("a loop with %d words", len(fields))
		}
		from, errFrom := strconv.Atoi(fields[2])
		to, errTo := strconv.Atoi(fields[3])
		if errFrom != nil || errTo != nil {
			return nil, fmt.Errorf("a loop from %s to %s", fields[2], fields[3])
		}
		var passes [][]variable
		for n := from; n < to && len(passes) < maxLoop; n++ {
			passes = append(passes, []variable{{fields[1], strconv.Itoa(n)}})
		}
		return passes, nil
	}
	if len(fields) < 3 {
		return nil, fmt.Errorf("a foreach with %d words", len(fields))
	}
	names := strings.Split(fields[1], ",")
	var values []string
	for _, v := range fields[2:] {
		if len(v) > 2 && v[0] == '<' && v[len(v)-1] == '>' {
			list, ok := lists[v]
			if !ok {
				return nil, fmt.Errorf("a foreach over %s", v)
			}
			values = append(values, strings.Fields(list)...)
			continue
		}
		values = append(values, v)
	}
	var passes [][]variable
	for _, v := range values {
		parts := []string{v}
		if len(names) > 1 {
			parts = strings.Split(v, ",")
		}
		if len(parts) != len(names) {
			return nil, fmt.Errorf("a foreach with %s for %s", v, fields[1])
		}
		pass := make([]variable, len(names))
		for i, name := range names {
			pass[i] = variable{name, parts[i]}
		}
		passes = append(passes, pass)
	}
	return passes, nil
}
