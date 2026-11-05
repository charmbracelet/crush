package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/charmbracelet/crush/internal/session"
)

// ListSessionActivity returns root-session activity without delivering prompts.
// Runtime failures survive client reconnects, but not a server restart.
func (app *App) ListSessionActivity(ctx context.Context) (map[string]session.Activity, error) {
	sessions, err := app.Sessions.List(ctx)
	if err != nil {
		return nil, err
	}
	return app.SessionActivity(ctx, sessions)
}

// SessionActivity decorates an existing root-session list with runtime state.
// Descendant work and pending prompts contribute to their root. A descendant
// error alone does not: the parent agent may have handled that tool failure.
func (app *App) SessionActivity(ctx context.Context, sessions []session.Session) (map[string]session.Activity, error) {
	tracker := session.Activities(app.Sessions)
	running := tracker.Snapshot()
	state := session.ActivityIdle
	if tracker == nil {
		state = session.ActivityUnknown
	}
	var blocked []string
	if app.Permissions != nil {
		if source, ok := app.Permissions.(interface{ PendingSessionIDs() []string }); ok {
			blocked = source.PendingSessionIDs()
		} else {
			// Older/custom services cannot prove that hidden requests are
			// absent. Never infer idle from only the most recent prompt.
			state = session.ActivityUnknown
			for _, request := range app.Permissions.ActiveRequests() {
				blocked = append(blocked, request.SessionID)
			}
		}
	}
	if app.Questions != nil {
		for _, request := range app.Questions.Pending() {
			blocked = append(blocked, request.SessionID)
		}
	}

	result := make(map[string]session.Activity, len(sessions))
	roots := make(map[string]string, len(sessions))
	for _, sess := range sessions {
		roots[sess.ID] = sess.ID
		activity, ok := running[sess.ID]
		if !ok {
			activity.State = state
		}
		result[sess.ID] = activity
	}
	for id, activity := range running {
		if activity.State != session.ActivityWorking {
			continue
		}
		root, err := app.activityRoot(ctx, id, roots)
		if err != nil {
			return nil, err
		}
		previous, ok := result[root]
		if !ok {
			continue
		}
		if previous.State != session.ActivityWorking || activity.StartedAt.Before(previous.StartedAt) {
			result[root] = activity
		}
	}
	for _, id := range blocked {
		root, err := app.activityRoot(ctx, id, roots)
		if err != nil {
			return nil, err
		}
		activity, ok := result[root]
		if !ok {
			continue
		}
		activity.State = session.ActivityBlocked
		result[root] = activity
	}
	return result, nil
}

// activityRoot bounds corrupt/cyclic parent chains and caches shared ancestry
// for this snapshot. No runtime locks are held while reading the database.
func (app *App) activityRoot(ctx context.Context, id string, roots map[string]string) (string, error) {
	var path []string
	for range 256 {
		if root, ok := roots[id]; ok {
			for _, child := range path {
				roots[child] = root
			}
			return root, nil
		}
		path = append(path, id)
		sess, err := app.Sessions.Get(ctx, id)
		if errors.Is(err, sql.ErrNoRows) && len(path) == 1 {
			return "", nil
		}
		if err != nil {
			return "", fmt.Errorf("read activity ancestry for %s: %w", id, err)
		}
		if sess.ParentSessionID == "" {
			roots[id] = id
		} else {
			id = sess.ParentSessionID
		}
	}
	return "", fmt.Errorf("activity ancestry exceeds 256 sessions for %s", id)
}

// requireInactive returns [session.ErrSessionActive] unless the
// conversation is idle or ended in an error. Work in its descendants, held
// prompts and pending permission requests or questions count as activity,
// so archiving and deleting never pull a conversation out from under a run.
func (app *App) requireInactive(ctx context.Context, sess session.Session) error {
	states, err := app.SessionActivity(ctx, []session.Session{sess})
	if err != nil {
		return err
	}
	switch states[sess.ID].State {
	case session.ActivityIdle, session.ActivityError:
		return nil
	default:
		return session.ErrSessionActive
	}
}

// SetSessionArchived changes archive state without stopping work or dismissing
// prompts. The service rechecks run reservations under its activity lock.
func (app *App) SetSessionArchived(ctx context.Context, id string, archived bool) (session.Session, error) {
	if archived {
		sess, err := app.Sessions.Get(ctx, id)
		if err != nil {
			return session.Session{}, err
		}
		if err := app.requireInactive(ctx, sess); err != nil {
			return session.Session{}, err
		}
	}
	return app.Sessions.SetArchived(ctx, id, archived)
}

// DeleteSession deletes a conversation that is not working or blocked.
func (app *App) DeleteSession(ctx context.Context, id string) error {
	sess, err := app.Sessions.Get(ctx, id)
	if err != nil {
		return err
	}
	if err := app.requireInactive(ctx, sess); err != nil {
		return err
	}
	return app.Sessions.Delete(ctx, id)
}

// ArchiveIdleSessions archives old root conversations without stopping work.
// The count remains meaningful if a later write fails.
func (app *App) ArchiveIdleSessions(ctx context.Context, cutoff int64) (int, error) {
	if cutoff <= 0 {
		return 0, fmt.Errorf("archive cutoff must be positive")
	}
	sessions, err := app.Sessions.List(ctx)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, sess := range sessions {
		if sess.LastActivityAt >= cutoff {
			continue
		}
		if err := ctx.Err(); err != nil {
			return count, err
		}
		if err := app.requireInactive(ctx, sess); errors.Is(err, session.ErrSessionActive) {
			continue
		} else if err != nil {
			return count, err
		}
		changed, err := app.Sessions.ArchiveBefore(ctx, sess.ID, cutoff)
		if errors.Is(err, session.ErrSessionActive) || errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return count, err
		}
		if changed {
			count++
		}
	}
	return count, nil
}
