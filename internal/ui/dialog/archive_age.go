package dialog

import (
	"fmt"
	"time"
)

// ArchiveUnit is an elapsed-time or calendar unit in the archive form.
type ArchiveUnit uint8

const (
	ArchiveHours ArchiveUnit = iota
	ArchiveDays
	ArchiveWeeks
	ArchiveMonths
)

// ArchiveAge describes the user's inactivity threshold.
type ArchiveAge struct {
	Amount int
	Unit   ArchiveUnit
}

func (a ArchiveAge) String() string {
	return fmt.Sprintf("%d %s", a.Amount, a.Unit.label(a.Amount))
}

func (u ArchiveUnit) label(amount int) string {
	labels := [...]string{"hour", "day", "week", "month"}
	if u > ArchiveMonths {
		return "invalid unit"
	}
	label := labels[u]
	if amount != 1 {
		label += "s"
	}
	return label
}

// Cutoff fixes elapsed units in seconds and clamps calendar month-end days.
func (a ArchiveAge) Cutoff(now time.Time) (int64, error) {
	if a.Amount < 1 || a.Amount > 999999 || a.Unit > ArchiveMonths {
		return 0, fmt.Errorf("enter a positive whole number up to 999999")
	}
	var cutoff int64
	if a.Unit == ArchiveMonths {
		first := time.Date(now.Year(), now.Month(), 1, now.Hour(), now.Minute(), now.Second(), 0, now.Location()).AddDate(0, -a.Amount, 0)
		lastDay := first.AddDate(0, 1, -1).Day()
		cutoff = time.Date(first.Year(), first.Month(), min(now.Day(), lastDay), now.Hour(), now.Minute(), now.Second(), 0, now.Location()).Unix()
	} else {
		seconds := [...]int64{3600, 86400, 7 * 86400}
		cutoff = now.Unix() - int64(a.Amount)*seconds[a.Unit]
	}
	// All saved activity timestamps are positive. Older thresholds match none.
	return max(1, cutoff), nil
}
