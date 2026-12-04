// Package cron parses the five-field schedules crontab uses and works out
// when they next match.
package cron

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Schedule is a parsed cron expression. Each field is a bit set with bit n
// set when the value n matches.
type Schedule struct {
	minute, hour, dom, month, dow uint64
	// domStar and dowStar record a day field written with a leading "*",
	// which decides how the two day fields combine (see dayMatches).
	domStar, dowStar bool
}

// field describes the values one position of an expression may take.
type field struct {
	name     string
	min, max int
	names    map[string]int
}

var fields = [5]field{
	{name: "minute", min: 0, max: 59},
	{name: "hour", min: 0, max: 23},
	{name: "day of month", min: 1, max: 31},
	{name: "month", min: 1, max: 12, names: map[string]int{
		"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6,
		"jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12,
	}},
	// Sunday is both 0 and 7, as in crontab.
	{name: "day of week", min: 0, max: 7, names: map[string]int{
		"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6,
	}},
}

// macros are the named schedules crontab accepts in place of five fields.
var macros = map[string]string{
	"@yearly":   "0 0 1 1 *",
	"@annually": "0 0 1 1 *",
	"@monthly":  "0 0 1 * *",
	"@weekly":   "0 0 * * 0",
	"@daily":    "0 0 * * *",
	"@midnight": "0 0 * * *",
	"@hourly":   "0 * * * *",
}

// Parse reads an expression of five space-separated fields: minute (0-59),
// hour (0-23), day of month (1-31), month (1-12 or jan-dec), and day of week
// (0-7 or sun-sat, where both 0 and 7 are Sunday). Each field is a
// comma-separated list of *, a value, a range a-b, or either of those with a
// step, as in */15 or 9-17/2. The macros @hourly, @daily (@midnight),
// @weekly, @monthly, and @yearly (@annually) stand in for whole expressions.
func Parse(expr string) (Schedule, error) {
	expr = strings.TrimSpace(expr)
	if m, ok := macros[strings.ToLower(expr)]; ok {
		expr = m
	}
	parts := strings.Fields(expr)
	if len(parts) != len(fields) {
		return Schedule{}, fmt.Errorf("expected 5 fields (minute hour day-of-month month day-of-week), got %d", len(parts))
	}

	var sets [5]uint64
	var stars [5]bool
	for i, f := range fields {
		set, star, err := parseField(parts[i], f)
		if err != nil {
			return Schedule{}, fmt.Errorf("%s: %w", f.name, err)
		}
		sets[i], stars[i] = set, star
	}

	dow := sets[4]
	if dow&(1<<7) != 0 {
		dow = dow&^(1<<7) | 1
	}
	return Schedule{
		minute:  sets[0],
		hour:    sets[1],
		dom:     sets[2],
		month:   sets[3],
		dow:     dow,
		domStar: stars[2],
		dowStar: stars[4],
	}, nil
}

// parseField parses one field into a bit set and reports whether it starts
// with "*".
func parseField(text string, f field) (uint64, bool, error) {
	var set uint64
	for part := range strings.SplitSeq(text, ",") {
		span, stepText, hasStep := strings.Cut(part, "/")
		lo, hi := f.min, f.max
		switch {
		case span == "*":
		case strings.Contains(span, "-"):
			a, b, _ := strings.Cut(span, "-")
			var err error
			if lo, err = parseValue(a, f); err != nil {
				return 0, false, err
			}
			if hi, err = parseValue(b, f); err != nil {
				return 0, false, err
			}
			if lo > hi {
				return 0, false, fmt.Errorf("range %q runs backwards", span)
			}
		default:
			v, err := parseValue(span, f)
			if err != nil {
				return 0, false, err
			}
			lo = v
			// A bare value with a step, like 5/15, runs to the end of the
			// field; without one it is just that value.
			if !hasStep {
				hi = v
			}
		}
		step := 1
		if hasStep {
			n, err := strconv.Atoi(stepText)
			if err != nil || n < 1 {
				return 0, false, fmt.Errorf("step %q must be a positive number", stepText)
			}
			// A step past the end of the field matches only the first
			// value; capping it keeps v from overflowing.
			step = min(n, f.max+1)
		}
		for v := lo; v <= hi; v += step {
			set |= 1 << v
		}
	}
	return set, strings.HasPrefix(text, "*"), nil
}

// parseValue reads one number or name and checks it is in range.
func parseValue(text string, f field) (int, error) {
	if v, ok := f.names[strings.ToLower(text)]; ok {
		return v, nil
	}
	v, err := strconv.Atoi(text)
	if err != nil {
		return 0, fmt.Errorf("%q is not a number", text)
	}
	if v < f.min || v > f.max {
		return 0, fmt.Errorf("%d is outside %d-%d", v, f.min, f.max)
	}
	return v, nil
}

// searchLimit bounds how far ahead Next looks, so a schedule that can never
// match (like February 30th) ends the search instead of looping forever.
const searchLimit = 5 * 366 * 24 * time.Hour

// Next returns the first minute strictly after t at which the schedule
// matches, in t's location, or the zero time if none does within five years.
// When clocks fall back and an hour repeats, a wall-clock time matches only
// the first time it comes up.
func (s Schedule) Next(t time.Time) time.Time {
	loc := t.Location()
	from := wallMinute(t)
	t = t.Truncate(time.Minute).Add(time.Minute)
	limit := t.Add(searchLimit)
	for t.Before(limit) {
		var next time.Time
		switch {
		case s.month&(1<<int(t.Month())) == 0:
			next = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, loc)
		case !s.dayMatches(t):
			next = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, loc)
		case s.hour&(1<<t.Hour()) == 0:
			next = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, loc)
		case s.minute&(1<<t.Minute()) == 0, !wallMinute(t).After(from):
			next = t.Add(time.Minute)
		default:
			return t
		}
		// Daylight saving changes can make a wall-clock jump land on or
		// before t; always move forward.
		if !next.After(t) {
			next = t.Add(time.Minute)
		}
		t = next
	}
	return time.Time{}
}

// wallMinute is t's wall-clock time to the minute, comparable across the
// offsets of a time zone.
func wallMinute(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, time.UTC)
}

// dayMatches applies crontab's rule for the two day fields: when both are
// restricted (neither starts with "*"), a day matches if either does;
// otherwise both must.
func (s Schedule) dayMatches(t time.Time) bool {
	dom := s.dom&(1<<t.Day()) != 0
	dow := s.dow&(1<<int(t.Weekday())) != 0
	if s.domStar || s.dowStar {
		return dom && dow
	}
	return dom || dow
}
