package dialog

import "time"

// inputGrace absorbs keystrokes and clicks for a moment after a view opens
// on its own, so input meant for the previous view does not act on it.
type inputGrace struct {
	openedAt    time.Time
	lastInputAt time.Time
}

func (g *inputGrace) start(now time.Time) {
	g.openedAt, g.lastInputAt = now, now
}

func (g *inputGrace) stop() {
	*g = inputGrace{}
}

// absorb reports whether input at now falls within the grace period, which
// each absorbed input extends up to graceMaxDelay.
func (g *inputGrace) absorb(now time.Time) bool {
	if g.openedAt.IsZero() ||
		now.Sub(g.openedAt) >= graceMaxDelay ||
		now.Sub(g.lastInputAt) >= graceQuietPeriod {
		return false
	}
	g.lastInputAt = now
	return true
}
