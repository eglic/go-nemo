// SPDX-License-Identifier: MIT

package engine

import (
	"fmt"
	"strings"
	"time"

	"git.ziima.cn/eglic/nss-core/timezone"
)

// nemoTimezoneLocation validates and resolves the database-wide TIMEZONE
// setting. The whitelist lives in nss-core/timezone (CST and UTC only).
func nemoTimezoneLocation(name string) (*time.Location, error) {
	loc, err := timezone.Parse(name)
	if err != nil {
		return nil, fmt.Errorf("nemo.cnf timezone: %w", err)
	}
	return loc, nil
}

func defaultTimezoneLocation() *time.Location { return timezone.CST() }

// location returns the database-wide floating timezone. A zero DB or an
// incompletely initialised DB falls back to the built-in default CST.
func (d *DB) location() *time.Location {
	if d != nil && d.timezoneLoc != nil {
		return d.timezoneLoc
	}
	return defaultTimezoneLocation()
}

func (d *DB) timezoneName() string {
	if d != nil && d.nemoConfig.Timezone != "" {
		return d.nemoConfig.Timezone
	}
	return timezone.NameCST
}

// isoTemporalLayout describes one accepted ISO-like input shape. hasSecond is
// used by the OOID time predicates to decide whether :00 / :59 must be filled.
type isoTemporalLayout struct {
	layout    string
	zoned     bool
	hasSecond bool
}

var isoTemporalLayouts = []isoTemporalLayout{
	{"2006-01-02T15:04:05.999999Z07:00", true, true},
	{"2006-01-02T15:04:05Z07:00", true, true},
	{"2006-01-02 15:04:05.999999Z07:00", true, true},
	{"2006-01-02 15:04:05Z07:00", true, true},
	{"2006-01-02 15:04:05.999999", false, true},
	{"2006-01-02T15:04:05.999999", false, true},
	{"2006-01-02 15:04:05", false, true},
	{"2006-01-02T15:04:05", false, true},
	{"2006-01-02 15:04", false, false},
	{"2006-01-02T15:04", false, false},
	{"2006-01-02", false, false},
}

// parseISOTimeDetail parses a temporal literal in the database timezone when
// the literal itself has no explicit offset.
func parseISOTimeDetail(s string, loc *time.Location) (time.Time, bool, error) {
	s = strings.TrimSpace(s)
	if loc == nil {
		loc = defaultTimezoneLocation()
	}
	for _, item := range isoTemporalLayouts {
		var t time.Time
		var err error
		if item.zoned {
			t, err = time.Parse(item.layout, s)
		} else {
			t, err = time.ParseInLocation(item.layout, s, loc)
		}
		if err == nil {
			return t, item.hasSecond, nil
		}
	}
	return time.Time{}, false, fmt.Errorf("cannot parse temporal value %q", s)
}

func parseISOTimeInLocation(s string, loc *time.Location) (time.Time, error) {
	t, _, err := parseISOTimeDetail(s, loc)
	return t, err
}

// ooidTimeBound parses the threshold used by ooid_time_before/after. When the
// input has no seconds, before uses :00 and after uses :59 as the second.
func ooidTimeBound(s string, loc *time.Location, after bool) (time.Time, error) {
	t, hasSecond, err := parseISOTimeDetail(s, loc)
	if err != nil {
		return time.Time{}, err
	}
	if !hasSecond {
		sec := 0
		if after {
			sec = 59
		}
		t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), sec, 0, t.Location())
	}
	return t, nil
}

// dateDayFromTime returns the civil date of t in loc encoded as days since
// 1970-01-01 (the NEMO DATE representation).
func dateDayFromTime(t time.Time, loc *time.Location) int64 {
	y, m, d := t.In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400
}

func dateTimeFromDays(days int64, loc *time.Location) time.Time {
	y, m, d := time.Unix(days*86400, 0).UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, loc)
}

func timeOfDayMicros(t time.Time) int64 {
	return int64(t.Hour())*3600*1e6 + int64(t.Minute())*60*1e6 + int64(t.Second())*1e6 + int64(t.Nanosecond())/1000
}

// castValueInLocation performs an implicit coercion using the database's
// floating timezone for textual temporal values.
func (d *DB) castValueInLocation(v Value, typ Type) (Value, error) {
	return v.castToInLocation(typ, false, d.location())
}

func (d *DB) castExplicitInLocation(v Value, typ Type) (Value, error) {
	return v.castToInLocation(typ, true, d.location())
}
