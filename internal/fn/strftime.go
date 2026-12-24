package fn

import (
	"strconv"

	"github.com/akira-toriyama/quern/internal/value"
)

// This file writes a time by a format, as StrfTimeFormat in DuckDB 2.0.1's
// src/function/scalar/strftime_format.cpp does. strptime.go reads the format.

// write returns v, a date or a timestamp, as a text. A TIMESTAMPTZ is written as
// the clocks in the zone show it, and an infinity as its name.
func (f *Format) write(v value.Value, zone *value.Zone) (string, error) {
	switch {
	case finite(v):
	case v.Int64() > 0:
		return "infinity", nil
	default:
		return "-infinity", nil
	}
	c, err := civilOf(v, zone)
	if err != nil {
		return "", err
	}
	var out []byte
	for i, literal := range f.literals {
		out = append(out, literal...)
		if i == len(f.directives) {
			break
		}
		if d := f.directives[i]; d.letter != 'Z' {
			out = d.append(out, c)
		} else if c.zoned {
			out = append(out, nameOfZone(zone)...)
		}
	}
	return string(out), nil
}

// append adds what the directive stands for, which is any but %Z.
func (d directive) append(out []byte, c civil) []byte {
	date := c.date()
	pad := func(n int64, width int) []byte {
		if d.bare {
			width = 1
		}
		return appendPadded(out, n, width)
	}
	year := func(n int64) []byte {
		if n < 0 || n > 9999 {
			return strconv.AppendInt(out, n, 10)
		}
		return appendPadded(out, n, 4)
	}
	micros := c.clock % microsPerSecond
	switch d.letter {
	case 'a':
		return append(out, date.Weekday().String()[:3]...)
	case 'A':
		return append(out, date.Weekday().String()...)
	case 'b':
		return append(out, date.Month().String()[:3]...)
	case 'B':
		return append(out, date.Month().String()...)
	case 'p':
		if c.clock >= 12*microsPerHour {
			return append(out, "PM"...)
		}
		return append(out, "AM"...)
	case 'Y':
		return year(int64(date.Year()))
	case 'G':
		return year(c.part(unitISOYear))
	case 'y':
		return pad(max(int64(date.Year()), -int64(date.Year()))%100, 2)
	case 'm':
		return pad(c.part(unitMonth), 2)
	case 'd':
		return pad(c.part(unitDay), 2)
	case 'j':
		return pad(c.part(unitDayOfYear), 3)
	case 'w':
		return pad(c.part(unitDayOfWeek), 1)
	case 'u':
		return pad(c.part(unitISODayOfWeek), 1)
	case 'U':
		// The days before the first Sunday are week 0, and for %W before the first
		// Monday.
		return pad((int64(date.YearDay())+6-c.part(unitDayOfWeek))/7, 2)
	case 'W':
		return pad((int64(date.YearDay())+7-c.part(unitISODayOfWeek))/7, 2)
	case 'V':
		return pad(c.part(unitWeek), 2)
	case 'H':
		return pad(c.part(unitHour), 2)
	case 'I':
		return pad((c.part(unitHour)+11)%12+1, 2)
	case 'M':
		return pad(c.part(unitMinute), 2)
	case 'S':
		return pad(c.part(unitSecond), 2)
	case 'g':
		return pad(micros/microsPerMilli, 3)
	case 'f':
		return pad(micros, 6)
	case 'n':
		return pad(micros*1000, 9)
	}
	// %z, the last one.
	sign, seconds := byte('+'), c.offset/microsPerSecond
	if seconds < 0 {
		sign, seconds = '-', -seconds
	}
	out = appendPadded(append(out, sign), seconds/3600, 2)
	if seconds%3600 != 0 {
		out = appendPadded(append(out, ':'), seconds/60%60, 2)
	}
	if seconds%60 != 0 {
		out = appendPadded(append(out, ':'), seconds%60, 2)
	}
	return out
}

// appendPadded adds n, which is not negative, with zeros before it up to width.
func appendPadded(out []byte, n int64, width int) []byte {
	digits := strconv.FormatInt(n, 10)
	for i := len(digits); i < width; i++ {
		out = append(out, '0')
	}
	return append(out, digits...)
}
