package config

import (
	"encoding/json"
	"fmt"
	"time"
)

// TimestampFormat selects how completion timestamps appear in the TUI.
type TimestampFormat string

const (
	TimestampFormat12Hour TimestampFormat = "12h"
	TimestampFormat24Hour TimestampFormat = "24h"
	TimestampFormatOff    TimestampFormat = "off"
)

// UnmarshalJSON rejects unsupported timestamp formats.
func (f *TimestampFormat) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	format := TimestampFormat(value)
	switch format {
	case "", TimestampFormat12Hour, TimestampFormat24Hour, TimestampFormatOff:
		*f = format
		return nil
	default:
		return fmt.Errorf("timestamps expects 12h, 24h, or off, got %q", value)
	}
}

// Layout returns the time layout, or an empty string when timestamps are off.
// The zero value uses the default 24-hour format.
func (f TimestampFormat) Layout() string {
	switch f {
	case TimestampFormat12Hour:
		return "3:04 PM"
	case TimestampFormatOff:
		return ""
	default:
		return "15:04"
	}
}

// Format renders t for display, prefixing the date when t is not on the same
// day as now and the year when it is not in the same year. It returns an
// empty string when timestamps are off.
func (f TimestampFormat) Format(t, now time.Time) string {
	layout := f.Layout()
	if layout == "" {
		return ""
	}
	t, now = t.Local(), now.Local()
	switch y, m, d := t.Date(); {
	case y != now.Year():
		layout = "Jan 2, 2006 " + layout
	case m != now.Month() || d != now.Day():
		layout = "Jan 2 " + layout
	}
	return t.Format(layout)
}

// TimestampFormat returns the configured format, defaulting to 24-hour time.
func (c *Config) TimestampFormat() TimestampFormat {
	if c == nil || c.Options == nil || c.Options.TUI == nil || c.Options.TUI.Timestamps == "" {
		return TimestampFormat24Hour
	}
	return c.Options.TUI.Timestamps
}
