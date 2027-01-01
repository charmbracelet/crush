package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestTimestampFormatConfig(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name   string
		json   string
		format TimestampFormat
		layout string
	}{
		{name: "unset", json: `{}`, format: TimestampFormat24Hour, layout: "15:04"},
		{name: "empty", json: `{"options":{"tui":{"timestamps":""}}}`, format: TimestampFormat24Hour, layout: "15:04"},
		{name: "12-hour", json: `{"options":{"tui":{"timestamps":"12h"}}}`, format: TimestampFormat12Hour, layout: "3:04 PM"},
		{name: "24-hour", json: `{"options":{"tui":{"timestamps":"24h"}}}`, format: TimestampFormat24Hour, layout: "15:04"},
		{name: "off", json: `{"options":{"tui":{"timestamps":"off"}}}`, format: TimestampFormatOff},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg, err := loadFromBytes([][]byte{[]byte(tt.json)})
			require.NoError(t, err)
			cfg.NormalizeOptions()
			require.Equal(t, tt.format, cfg.Options.TUI.Timestamps)
			require.Equal(t, tt.format, cfg.TimestampFormat())
			require.Equal(t, tt.layout, cfg.TimestampFormat().Layout())
			cfg.NormalizeOptions()
			require.Equal(t, tt.format, cfg.Options.TUI.Timestamps, "normalization must preserve explicit settings")
		})
	}
}

func TestTimestampFormatRejectsInvalidJSON(t *testing.T) {
	t.Parallel()

	for _, value := range []string{`"auto"`, `"25h"`, `"OFF"`, `true`, `24`} {
		t.Run(value, func(t *testing.T) {
			t.Parallel()

			_, err := loadFromBytes([][]byte{[]byte(`{"options":{"tui":{"timestamps":` + value + `}}}`)})
			require.Error(t, err)
		})
	}
}

func TestTimestampFormatDefaultWithoutOptions(t *testing.T) {
	t.Parallel()

	for _, cfg := range []*Config{nil, {}, {Options: &Options{}}, {Options: &Options{TUI: &TUIOptions{}}}} {
		require.Equal(t, TimestampFormat24Hour, cfg.TimestampFormat())
	}
}

func TestTimestampFormatIncludesDateForEarlierDays(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.March, 10, 9, 0, 0, 0, time.Local)
	for _, tt := range []struct {
		name   string
		at     time.Time
		format TimestampFormat
		want   string
	}{
		{name: "today", at: time.Date(2026, time.March, 10, 8, 5, 0, 0, time.Local), format: TimestampFormat24Hour, want: "08:05"},
		{name: "yesterday", at: time.Date(2026, time.March, 9, 23, 23, 0, 0, time.Local), format: TimestampFormat24Hour, want: "Mar 9 23:23"},
		{name: "same day last month", at: time.Date(2026, time.February, 10, 8, 5, 0, 0, time.Local), format: TimestampFormat12Hour, want: "Feb 10 8:05 AM"},
		{name: "last year", at: time.Date(2025, time.March, 10, 23, 23, 0, 0, time.Local), format: TimestampFormat24Hour, want: "Mar 10, 2025 23:23"},
		{name: "off", at: time.Date(2025, time.March, 10, 23, 23, 0, 0, time.Local), format: TimestampFormatOff, want: ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, tt.format.Format(tt.at, now))
		})
	}
}
