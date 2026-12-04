package common

import (
	"fmt"
	"math"
	"sync"
	"time"
)

// retryStatus is the turn spinner's view of a scheduled provider retry.
type retryStatus struct {
	attempt int
	next    time.Time
}

var retryClock = struct {
	mu       sync.Mutex
	sessions map[string]retryStatus
}{sessions: map[string]retryStatus{}}

// SetRetryStatus records that sessionID is waiting to retry after attempt.
func SetRetryStatus(sessionID string, attempt int, next time.Time) {
	if sessionID == "" || attempt <= 0 {
		return
	}
	retryClock.mu.Lock()
	defer retryClock.mu.Unlock()
	retryClock.sessions[sessionID] = retryStatus{attempt: attempt, next: next}
}

// ClearRetryStatus forgets sessionID's retry status.
func ClearRetryStatus(sessionID string) {
	retryClock.mu.Lock()
	defer retryClock.mu.Unlock()
	delete(retryClock.sessions, sessionID)
}

// RetrySuffix returns the spinner suffix while sessionID waits to retry, and
// false when no retry is pending.
func RetrySuffix(sessionID string) (string, bool) {
	retryClock.mu.Lock()
	status, ok := retryClock.sessions[sessionID]
	retryClock.mu.Unlock()
	if !ok {
		return "", false
	}
	remaining := time.Until(status.next)
	if remaining <= 0 {
		return fmt.Sprintf("Retrying (%d)", status.attempt), true
	}
	seconds := int(math.Ceil(remaining.Seconds()))
	return fmt.Sprintf("Retrying (%d) · next in %ds", status.attempt, seconds), true
}
