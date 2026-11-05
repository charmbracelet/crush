package session

import (
	"context"
	"errors"
	"sync"
	"time"
)

// ActivityState describes runtime activity, independently of saved sessions.
type ActivityState string

const (
	ActivityUnknown ActivityState = ""
	ActivityIdle    ActivityState = "idle"
	ActivityWorking ActivityState = "working"
	ActivityBlocked ActivityState = "blocked"
	ActivityError   ActivityState = "error"
)

// Activity identifies a continuous period of work. Blocking does not reset it.
// Idle and unknown activities have no start time.
type Activity struct {
	State     ActivityState `json:"state"`
	StartedAt time.Time     `json:"started_at"`
}

type activityRun struct {
	count int
	start time.Time
	err   error
}

// ActivityTracker tracks overlapping run scopes and accepted reservations.
// The outer run owns the final outcome; nested calls cover subagents and
// queued continuations without making compaction or auth retries look idle.
// Its zero value is ready to use. A nil tracker represents unsupported reads.
type ActivityTracker struct {
	mu   sync.Mutex
	runs map[string]activityRun
}

// Activities returns the session service's runtime tracker, or nil when the
// service does not support activity snapshots. It does not guess idle.
func Activities(s Service) *ActivityTracker {
	if source, ok := s.(interface{ Activities() *ActivityTracker }); ok {
		return source.Activities()
	}
	return nil
}

// Activities returns the tracker shared by all agents using this service.
func (s *service) Activities() *ActivityTracker { return &s.activities }

// Begin starts a run scope. Call the returned function exactly once with its
// final result. Scopes may nest; the outer result supersedes inner attempts.
func (t *ActivityTracker) Begin(id string) func(error) {
	t.begin(id)
	return func(err error) { t.end(id, err, true) }
}

// Hold keeps an accepted dispatch visible until its handoff to a run scope.
// Releasing a reservation does not overwrite the run's terminal outcome.
func (t *ActivityTracker) Hold(id string) func() {
	t.begin(id)
	return func() { t.end(id, nil, false) }
}

func (t *ActivityTracker) begin(id string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.runs == nil {
		t.runs = make(map[string]activityRun)
	}
	run := t.runs[id]
	if run.count == 0 {
		run.start = time.Now()
	}
	run.count++
	run.err = nil
	t.runs[id] = run
}

func (t *ActivityTracker) end(id string, err error, outcome bool) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	run := t.runs[id]
	if outcome {
		run.err = err
	}
	run.count--
	if run.count == 0 && (run.err == nil || errors.Is(run.err, context.Canceled)) {
		delete(t.runs, id)
		return
	}
	t.runs[id] = run
}

// forget drops a deleted session from the tracker once no runs remain.
func (t *ActivityTracker) forget(id string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if run, ok := t.runs[id]; ok && run.count == 0 {
		delete(t.runs, id)
	}
}

// Snapshot returns active and failed sessions. Absent sessions are idle only
// when the tracker is non-nil. Successful and canceled runs are not retained.
func (t *ActivityTracker) Snapshot() map[string]Activity {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	result := make(map[string]Activity, len(t.runs))
	for id, run := range t.runs {
		state := ActivityWorking
		if run.count == 0 {
			state = ActivityError
		}
		result[id] = Activity{State: state, StartedAt: run.start}
	}
	return result
}
