package session

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

// errSessionGone tells ActivityTracker that the session was deleted before its
// final activity write ran, so the entry should be dropped rather than retried.
var errSessionGone = errors.New("session no longer exists")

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
	count      int
	start      time.Time
	err        error
	finishedAt int64
	persistErr error
}

// ActivityTracker tracks overlapping run scopes and accepted reservations.
// The outer run owns the final outcome; nested calls cover subagents and
// queued continuations without making compaction or auth retries look idle.
// Its zero value is ready to use. A nil tracker represents unsupported reads.
type ActivityTracker struct {
	mu   sync.Mutex
	runs map[string]activityRun
	// Persist completion before exposing idle to an archive operation.
	// The service supplies a bounded write; standalone trackers need none.
	persist func(string, int64) error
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
		run.finishedAt = 0
		if t.persist != nil {
			// Stamp activity on start too so another local process running
			// idle-cutoff archiving does not treat an active turn as old.
			if err := t.persist(id, run.start.Unix()); err != nil && !errors.Is(err, errSessionGone) {
				slog.Error("Failed to persist session start activity", "session_id", id, "error", err)
			}
		}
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
		run.finishedAt = time.Now().Unix()
	}
	run.count--
	if run.count == 0 && t.persist != nil {
		// A reservation cancelled before execution still counts as activity.
		if run.finishedAt == 0 {
			run.finishedAt = time.Now().Unix()
		}
		err := t.persist(id, run.finishedAt)
		if errors.Is(err, errSessionGone) {
			delete(t.runs, id)
			return
		}
		run.persistErr = err
		if run.persistErr != nil {
			slog.Error("Failed to persist session activity", "session_id", id, "error", run.persistErr)
		}
	}
	if run.count == 0 && run.persistErr == nil && (run.err == nil || errors.Is(run.err, context.Canceled)) {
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

// Snapshot returns active, failed, and unpersisted sessions. Absent sessions
// are idle only when the tracker is non-nil.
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
			state = ActivityIdle
			if run.err != nil && !errors.Is(run.err, context.Canceled) {
				state = ActivityError
			}
		}
		activity := Activity{State: state, StartedAt: run.start}
		if state == ActivityIdle {
			activity.StartedAt = time.Time{}
		}
		result[id] = activity
	}
	return result
}
