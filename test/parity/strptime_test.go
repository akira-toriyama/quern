//go:build parity

package parity

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/akira-toriyama/quern/internal/fn"
	"github.com/akira-toriyama/quern/test/oracle"
)

// strptimeCases has, for each directive of strptime, a text that fits and the
// edges of what does.
var strptimeCases = []struct {
	format string
	texts  []string
}{
	{"%Y-%m-%d", []string{"2026-12-16", " 2026-1-6 ", "2026-02-29", "2024-02-29", "2026-13-01", "2026-00-01", "2026-01-00", "2026-01-32", "2026-12-16 x", "0000-01-01", "26-12-16", "12026-01-01", "", "infinity", "-Infinity ", "epoch", "epochs", "inf"}},
	{"%-d/%-m/%y", []string{"16/12/26", "6/1/69", "6/1/68", "31/04/26", "1/1/100"}},
	{"%d %b %Y", []string{"16 Dec 2026", "16 dec 2026", "16 December 2026", "16  dec\t2026", "31 Feb 2026"}},
	{"%h %B", []string{"Jan may", "Jan Ma"}},
	{"%a, %d %b %Y %H:%M:%S %Z", []string{"Tue, 22 Dec 2026 08:30:00 GMT", "Mon, 22 Dec 2026 08:30:00 JST", "Tue, 30 Feb 2026 08:30:00 utc", "Xyz, 22 Dec 2026 08:30:00 GMT", "Tue, 22 Dec 2026 08:30:00 XYZ", "Tue, 22 Dec 2026 08:30:00 "}},
	{"%A %Y", []string{"tuesday 2026", "Tue 2026"}},
	{"%H:%M:%S", []string{"23:59:59", "24:00:00", "1:2:3", "00:60:00", "00:00:60"}},
	{"%-H %-M %-S", []string{"1 2 3", "01 02 03"}},
	{"%I:%M %p", []string{"12:00 AM", "12:00 pm", "1:05 PM", "0:05 PM", "13:00 PM", "11:00 xm", "11:00 p"}},
	{"%-I%p", []string{"12am", "9PM"}},
	{"%H %p", []string{"0 pm", "12 am", "13 am"}},
	{"%S.%f", []string{"1.5", "1.123456", "1.1234567", "1."}},
	{"%S.%g", []string{"1.5", "1.123", "1.1234"}},
	{"%Y-%m-%d %z", []string{"2026-07-01 +09", "2026-07-01 -0330", "2026-07-01 +05:45", "2026-07-01 +01:00:30", "2026-07-01 Z", "2026-07-01 +9", "2026-02-30 +09"}},
	{"%z%-d", []string{"+095", "+095 ", "+0905", "+09055"}},
	// A time that the clocks of the named time zone show twice or skip, as
	// "2026-11-01 01:30 America/New_York", is the first instant at which they show
	// it or a later time (D-054), and not what DuckDB gives. The package clocks is
	// the reference for it in TestTimeToTimestampTZ_AroundEveryChangeOfTheClocks
	// of internal/fn.
	{"%Y-%m-%d %H:%M %Z", []string{
		"2026-03-08 03:30 America/New_York", "2026-11-01 02:30 America/New_York", "2026-07-01 00:00 asia/tokyo", "2026-07-01 00:00 est",
		"2026-07-01 00:00 GMT+9", "2026-07-01 00:00 gmt-0930", "2026-07-01 00:00 GMT+09:30:15", "2026-07-01 00:00 GMT+24", "2026-07-01 00:00 GMT+9:5", "2026-07-01 00:00 GMT+930", "2026-07-01 00:00 GMT+",
		"2026-07-01 00:00 UTC+9", "2026-07-01 00:00 UTC-09:30", "2026-07-01 00:00 UTC+0930", "2026-07-01 00:00 UTC+15", "2026-07-01 00:00 utc+9", "2026-07-01 00:00 UTC+0", "2026-07-01 00:00 Local", "2026-07-01 00:00 +09",
	}},
	{"%Y-%m-%d %z %Z", []string{"2026-07-01 +0100 America/New_York", "2026-07-01 +0100 Nowhere"}},
	{"%c", []string{"2026-12-16 08:09:10"}},
	{"%x %X", []string{"2026-12-16 08:09:10"}},
	{"%xT%T", []string{"2026-12-16T08:09:10"}},
	{"%Y-%j", []string{"2026-1", "2026-365", "2026-366", "2024-366", "2026-0", "2026-367"}},
	{"%-j %Y", []string{"32 2026"}},
	{"%Y-%U-%w", []string{"2026-0-0", "2026-1-0", "2026-53-6", "2023-0-3", "2023-1-0", "2026-54-0", "2026-1-7"}},
	{"%Y-%W-%w", []string{"2026-0-0", "2026-1-1", "2024-1-1", "2024-0-1", "2026-53-6"}},
	{"%Y %U", []string{"2026 10"}},
	{"%Y %W", []string{"2026 10"}},
	{"%G-%V-%u", []string{"2026-1-1", "2026-53-7", "2020-53-7", "2026-0-1", "2026-54-1", "2026-1-0", "2026-1-8"}},
	{"%G", []string{"2026"}},
	{"%V", []string{"10"}},
	// Which directives count, by their order.
	{"%Y-%V", []string{"2026-10"}},
	{"%V-%Y", []string{"10-2026"}},
	{"%G-%Y", []string{"2020-2026"}},
	{"%Y-%G", []string{"2026-2020"}},
	{"%U-%G", []string{"10-2020"}},
	{"%j-%m-%Y", []string{"100-02-2026"}},
	{"%m-%j-%Y", []string{"02-100-2026"}},
	{"%Y-%j-%U", []string{"2026-100-10"}},
	{"%Y-%U-%W", []string{"2026-10-10"}},
	{"%G-%G", []string{"2020-2021"}},
	{"%V-%V", []string{"10-11"}},
	{"%u-%u", []string{"1-2"}},
	{"%d-%V-%G", []string{"16-10-2020"}},
	{"%Y-%b-%j", []string{"2026-Mar-10"}},
	{"100%% %Y", []string{"100% 2026", "100 2026"}},
	{"%Y  é", []string{"2026 é", "2026é"}},
}

// TestStrptime reads every text with every format of strptimeCases in quern and
// in DuckDB, and compares the types and the values. try_strptime gives NULL
// where strptime stops.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestStrptime(t *testing.T) {
	db := oracle.Open(t)
	for _, c := range strptimeCases {
		f, err := fn.ParseFormat(c.format)
		if err != nil {
			t.Errorf("ParseFormat(%q): %v", c.format, err)
			continue
		}
		t.Run(c.format, func(t *testing.T) {
			var cols []string
			for i, text := range c.texts {
				call := fmt.Sprintf("try_strptime(%s, %s)", quoted(text), quoted(c.format))
				cols = append(cols, fmt.Sprintf("typeof(%s) || ' ' || coalesce(case when isfinite(%s) then epoch_us(%s)::varchar else %s::varchar end, 'NULL') as c%d", call, call, call, call, i))
			}
			q := oracle.Query{JSON: `[{"a":1}]`, SQL: "select " + strings.Join(cols, ", ") + " from stdin"}
			res, err := db.Run(t.Context(), q)
			if err != nil || res.Err != "" {
				t.Fatalf("DuckDB: %v %s", err, res.Err)
			}
			for i, text := range c.texts {
				var want string
				if err := json.Unmarshal(res.Rows[0][i], &want); err != nil {
					t.Fatalf("%s: %v", res.Rows[0][i], err)
				}
				v, _ := f.TryParse(text)
				got := f.Type().String() + " " + v.Text()
				if inf := strings.HasSuffix(v.Text(), "infinity"); !v.IsNull() && !inf {
					got = fmt.Sprintf("%s %d", f.Type(), v.Int64())
				}
				if got != want {
					t.Errorf("%q: quern %s, DuckDB %s", text, got, want)
				}
			}
		})
	}
}

// TestStrptimeZones reads a time in winter and one in summer in every time zone
// that DuckDB has a name for. They are in 2020, so that the time zone databases
// of DuckDB and of the machine agree on them.
//
// bite-exempt: needs the build tag parity, which go-bite does not pass
func TestStrptimeZones(t *testing.T) {
	const format = "%Y-%m-%d %H:%M %Z"
	f, err := fn.ParseFormat(format)
	if err != nil {
		t.Fatalf("ParseFormat: %v", err)
	}
	// Go has none of the names of SystemV/ (internal/fn/zones.go).
	sql := "select d || name as text, epoch_us(strptime(d || name, " + quoted(format) + ")) as us " +
		"from (select distinct name from pg_timezone_names() where not starts_with(name, 'SystemV/')), " +
		"unnest(['2020-01-15 12:00 ', '2020-07-15 12:00 ']) as u(d)"
	res, err := oracle.Open(t).Run(t.Context(), oracle.Query{JSON: `[{"a":1}]`, SQL: sql})
	if err != nil || res.Err != "" {
		t.Fatalf("DuckDB: %v %s", err, res.Err)
	}
	if len(res.Rows) < 1000 {
		t.Fatalf("DuckDB read %d times, want two for each of about 600 zones", len(res.Rows))
	}
	for _, row := range res.Rows {
		var text string
		var want int64
		if err := errors.Join(json.Unmarshal(row[0], &text), json.Unmarshal(row[1], &want)); err != nil {
			t.Fatalf("%s: %v", row, err)
		}
		v, err := f.Parse(text)
		if err != nil {
			t.Errorf("%s: %v", text, err)
		} else if v.Int64() != want {
			t.Errorf("%s: quern %d, DuckDB %d", text, v.Int64(), want)
		}
	}
}

func quoted(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
