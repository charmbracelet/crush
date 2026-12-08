package cron

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestNext(t *testing.T) {
	t.Parallel()

	// A Wednesday.
	base := time.Date(2026, time.March, 4, 10, 17, 42, 0, time.UTC)
	for _, tc := range []struct {
		expr string
		want time.Time
	}{
		{"* * * * *", time.Date(2026, 3, 4, 10, 18, 0, 0, time.UTC)},
		{"*/15 * * * *", time.Date(2026, 3, 4, 10, 30, 0, 0, time.UTC)},
		{"0 9 * * *", time.Date(2026, 3, 5, 9, 0, 0, 0, time.UTC)},
		{"0 9 * * mon-fri", time.Date(2026, 3, 5, 9, 0, 0, 0, time.UTC)},
		{"30 8 * * sat,sun", time.Date(2026, 3, 7, 8, 30, 0, 0, time.UTC)},
		{"0 0 1 * *", time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)},
		{"0 12 * jan *", time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)},
		{"0 9-17/4 * * *", time.Date(2026, 3, 4, 13, 0, 0, 0, time.UTC)},
		{"5/20 * * * *", time.Date(2026, 3, 4, 10, 25, 0, 0, time.UTC)},
		{"0 0 * * 7", time.Date(2026, 3, 8, 0, 0, 0, 0, time.UTC)},
		{"@hourly", time.Date(2026, 3, 4, 11, 0, 0, 0, time.UTC)},
		{"@daily", time.Date(2026, 3, 5, 0, 0, 0, 0, time.UTC)},
		{"@weekly", time.Date(2026, 3, 8, 0, 0, 0, 0, time.UTC)},
		{"@yearly", time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)},
		// Both day fields restricted: either may match, so the 13th
		// (a Friday) and every Monday both count.
		{"0 0 13 * mon", time.Date(2026, 3, 9, 0, 0, 0, 0, time.UTC)},
		{"0 0 29 2 *", time.Date(2028, 2, 29, 0, 0, 0, 0, time.UTC)},
		// A step past the end of the field matches only its start.
		{"5/9223372036854775807 * * * *", time.Date(2026, 3, 4, 11, 5, 0, 0, time.UTC)},
	} {
		sched, err := Parse(tc.expr)
		require.NoError(t, err, tc.expr)
		require.Equal(t, tc.want, sched.Next(base), tc.expr)
	}
}

func TestNextIsStrictlyAfter(t *testing.T) {
	t.Parallel()

	sched, err := Parse("0 9 * * *")
	require.NoError(t, err)
	at := time.Date(2026, 3, 4, 9, 0, 0, 0, time.UTC)
	require.Equal(t, at.AddDate(0, 0, 1), sched.Next(at))
}

func TestNextNeverMatches(t *testing.T) {
	t.Parallel()

	sched, err := Parse("0 0 30 2 *")
	require.NoError(t, err)
	require.True(t, sched.Next(time.Now()).IsZero())
}

func TestNextKeepsLocation(t *testing.T) {
	t.Parallel()

	loc := time.FixedZone("UTC+5", 5*60*60)
	sched, err := Parse("0 9 * * *")
	require.NoError(t, err)
	next := sched.Next(time.Date(2026, 3, 4, 10, 0, 0, 0, loc))
	require.Equal(t, time.Date(2026, 3, 5, 9, 0, 0, 0, loc), next)
	require.Equal(t, loc, next.Location())
}

func TestNextAcrossDaylightSaving(t *testing.T) {
	t.Parallel()

	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no time zone database")
	}
	// Clocks jump from 2:00 to 3:00 on 2026-03-08; 2:30 does not exist
	// that day, so the next 2:30 is the day after.
	sched, err := Parse("30 2 * * *")
	require.NoError(t, err)
	next := sched.Next(time.Date(2026, 3, 8, 1, 0, 0, 0, loc))
	require.Equal(t, time.Date(2026, 3, 9, 2, 30, 0, 0, loc), next)
}

func TestNextRunsARepeatedTimeOnce(t *testing.T) {
	t.Parallel()

	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no time zone database")
	}
	// Clocks fall back from 2:00 EDT to 1:00 EST on 2026-11-01, so 1:30
	// comes up twice that night; the job runs at the first one only.
	sched, err := Parse("30 1 * * *")
	require.NoError(t, err)
	first := time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC).In(loc)
	require.Equal(t, first, sched.Next(first.Add(-time.Hour)))
	require.Equal(t, time.Date(2026, 11, 2, 6, 30, 0, 0, time.UTC), sched.Next(first).UTC())

	// An hourly job does not run again in the repeated hour either.
	hourly, err := Parse("0 * * * *")
	require.NoError(t, err)
	one := time.Date(2026, 11, 1, 5, 0, 0, 0, time.UTC).In(loc)
	require.Equal(t, time.Date(2026, 11, 1, 7, 0, 0, 0, time.UTC), hourly.Next(one).UTC())
}

func TestParseErrors(t *testing.T) {
	t.Parallel()

	for expr, want := range map[string]string{
		"":              "expected 5 fields",
		"* * * *":       "expected 5 fields",
		"60 * * * *":    "minute: 60 is outside 0-59",
		"* 24 * * *":    "hour: 24 is outside 0-23",
		"* * 0 * *":     "day of month: 0 is outside 1-31",
		"* * * 13 *":    "month: 13 is outside 1-12",
		"* * * * 8":     "day of week: 8 is outside 0-7",
		"*/0 * * * *":   "minute: step \"0\" must be a positive number",
		"5-1 * * * *":   "minute: range \"5-1\" runs backwards",
		"x * * * *":     "minute: \"x\" is not a number",
		"* * * foo *":   "month: \"foo\" is not a number",
		"@sometimes":    "expected 5 fields",
		"1,,2 * * * *":  "minute: \"\" is not a number",
		"* * * * mon-x": "day of week: \"x\" is not a number",
	} {
		_, err := Parse(expr)
		require.ErrorContains(t, err, want, expr)
	}
}
