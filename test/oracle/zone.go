package oracle

import (
	"bytes"
	"encoding/json/jsontext"
	"regexp"
)

// timeWithOffset is a whole string that DuckDB can infer to be a TIMESTAMP WITH
// TIME ZONE. The group is its offset.
var timeWithOffset = regexp.MustCompile(`^\s*\d{4}-\d{1,2}-\d{1,2}[T ]\d{1,2}:\d{2}(?::\d{2}(?:\.\d+)?)?(Z|[+-]\d{2}(?::?\d{2})?)\s*$`)

// Zone returns the DuckDB TimeZone that gives a query over input the meaning it
// has in quern (docs/design.md, "Dates and times"): the offset that every time
// in the input was written with, or UTC if there are several offsets or none.
//
// It looks at every string, not only at the columns that DuckDB makes a
// TIMESTAMP WITH TIME ZONE of. The two differ when a column of other strings
// also holds a time with a second offset, which no input here does.
func Zone(input []byte) string {
	zone := ""
	dec := jsontext.NewDecoder(bytes.NewReader(input), jsontext.AllowDuplicateNames(true))
	for {
		token, err := dec.ReadToken()
		if err != nil {
			break
		}
		if token.Kind() != jsontext.KindString {
			continue
		}
		m := timeWithOffset.FindStringSubmatch(token.String())
		if m == nil {
			continue
		}
		found := spell(m[1])
		if zone != "" && zone != found {
			return "UTC"
		}
		zone = found
	}
	if zone == "" {
		return "UTC"
	}
	return zone
}

// spell writes an offset the way TimeZone takes it: GMT+09:00.
func spell(offset string) string {
	if offset == "Z" {
		return "UTC"
	}
	hours, minutes := offset[:3], "00"
	if len(offset) > 3 {
		minutes = offset[len(offset)-2:]
	}
	if hours[1:] == "00" && minutes == "00" {
		return "UTC"
	}
	return "GMT" + hours + ":" + minutes
}
