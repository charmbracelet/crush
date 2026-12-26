package common

import (
	"fmt"
	"sync"
	"time"
)

// ElapsedSince is how long a timer started at started shows at end. Both
// ends snap to the wall-clock second so every running timer changes on the
// same frame, and a finished timer never reads less than it last showed.
func ElapsedSince(started, end time.Time) time.Duration {
	return max(0, end.Truncate(time.Second).Sub(started.Truncate(time.Second)))
}

// turnClock tracks when each session's current turn started. Turns in
// different sessions run concurrently, so one clock per session: a turn
// finishing in one session must not reset the elapsed time shown in
// another.
var turnClock = struct {
	mu      sync.Mutex
	current string
	started map[string]time.Time
}{started: map[string]time.Time{}}

// StartTurn starts sessionID's turn clock from now, replacing any earlier
// start.
func StartTurn(sessionID string) {
	StartTurnAt(sessionID, time.Now())
}

// StartTurnAt starts sessionID's turn clock from at, for a turn that began
// before this client saw it.
func StartTurnAt(sessionID string, at time.Time) {
	if sessionID == "" {
		return
	}
	turnClock.mu.Lock()
	defer turnClock.mu.Unlock()
	turnClock.started[sessionID] = at
	turnClock.current = sessionID
}

// StopTurn stops tracking sessionID's turn.
func StopTurn(sessionID string) {
	turnClock.mu.Lock()
	defer turnClock.mu.Unlock()
	delete(turnClock.started, sessionID)
	if turnClock.current == sessionID {
		turnClock.current = ""
	}
}

// CurrentElapsed returns the formatted elapsed time for the most recently
// started turn still running, or an empty string when no turn is running.
// Render paths that show a live timer but do not know which session they
// belong to, such as in-flight tool calls, use this instead of Elapsed.
func CurrentElapsed() string {
	turnClock.mu.Lock()
	sessionID := turnClock.current
	turnClock.mu.Unlock()
	if sessionID == "" {
		return ""
	}
	return Elapsed(sessionID)
}

// Elapsed returns the formatted elapsed time for sessionID's turn, or an
// empty string when that session is not timing one.
func Elapsed(sessionID string) string {
	elapsed, timing := turnTime(sessionID)
	if !timing {
		return ""
	}

	return FormatDuration(elapsed)
}

// TurnTime returns the elapsed time for sessionID's turn, or 0 when that
// session is not timing one.
func TurnTime(sessionID string) time.Duration {
	elapsed, _ := turnTime(sessionID)
	return elapsed
}

func turnTime(sessionID string) (elapsed time.Duration, timing bool) {
	turnClock.mu.Lock()
	startTime, timing := turnClock.started[sessionID]
	turnClock.mu.Unlock()
	if !timing {
		return 0, false
	}
	return ElapsedSince(startTime, time.Now()), true
}

// FormatDuration formats a duration as a human friendly string.
func FormatDuration(elapsed time.Duration) string {
	totalSeconds := int(elapsed.Seconds())
	minutes := int(elapsed.Minutes())
	hours := int(elapsed.Hours())

	switch {
	case hours >= 1:
		return fmt.Sprintf("%dh %dm", hours, minutes%60)
	case minutes >= 1:
		return fmt.Sprintf("%dm %ds", minutes, totalSeconds%60)
	default:
		return fmt.Sprintf("%ds", totalSeconds)
	}
}
