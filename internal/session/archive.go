package session

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/charmbracelet/crush/internal/db"
	"github.com/charmbracelet/crush/internal/pubsub"
)

// ErrSessionActive means archiving or deleting cannot prove the session is
// inactive.
var ErrSessionActive = errors.New("session is active or its activity is unavailable")

// ErrChildSession means a child must be archived through its root conversation.
var ErrChildSession = errors.New("archive the parent conversation instead of a child session")

func (s *service) ListArchived(ctx context.Context) ([]Session, error) {
	rows, err := s.q.ListArchivedSessions(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]Session, len(rows))
	for i, row := range rows {
		result[i] = s.fromDBItem(row)
		s.applyEstimatedUsageState(&result[i])
	}
	return result, nil
}

func (s *service) SetArchived(ctx context.Context, id string, archived bool) (Session, error) {
	return s.setArchived(ctx, id, archived, 0)
}

// ArchiveBefore checks age under the same lock as run admission. A false
// result means the session is already archived or no longer old enough.
func (s *service) ArchiveBefore(ctx context.Context, id string, cutoff int64) (bool, error) {
	if cutoff <= 0 {
		return false, fmt.Errorf("archive cutoff must be positive")
	}
	saved, err := s.setArchived(ctx, id, true, cutoff)
	return saved.ID != "", err
}

func (s *service) setArchived(ctx context.Context, id string, archived bool, cutoff int64) (Session, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// Begin/Hold use this same lock: checking activity and writing the flag
	// is one operation relative to accepting work, including descendants.
	s.activities.mu.Lock()
	defer s.activities.mu.Unlock()
	sess, err := s.q.GetSessionByID(ctx, id)
	if err != nil {
		return Session{}, err
	}
	if sess.ParentSessionID.Valid && sess.ParentSessionID.String != "" {
		return Session{}, ErrChildSession
	}
	if archived {
		for activeID, run := range s.activities.runs {
			if run.count == 0 && run.persistErr == nil {
				continue
			}
			belongs, err := s.activityBelongsTo(ctx, activeID, id)
			if err != nil {
				return Session{}, err
			}
			if !belongs {
				continue
			}
			if run.count != 0 {
				return Session{}, ErrSessionActive
			}
			// Retry a failed completion write before trusting the saved age.
			if err := s.recordActivity(activeID, run.finishedAt); err != nil {
				return Session{}, fmt.Errorf("persist activity before archiving: %w", err)
			}
			run.persistErr = nil
			if run.err == nil || errors.Is(run.err, context.Canceled) {
				delete(s.activities.runs, activeID)
			} else {
				s.activities.runs[activeID] = run
			}
		}
	}
	if cutoff > 0 {
		// A retry above may have advanced the timestamp, including ancestors.
		sess, err = s.q.GetSessionByID(ctx, id)
		if err != nil {
			return Session{}, err
		}
		if sess.Archived || sess.LastActivityAt >= cutoff {
			return Session{}, nil
		}
	}
	saved, err := s.q.SetSessionArchived(ctx, db.SetSessionArchivedParams{ID: id, Archived: archived})
	if err != nil {
		return Session{}, err
	}
	result := s.fromDBItem(saved)
	s.applyEstimatedUsageState(&result)
	s.Publish(pubsub.UpdatedEvent, result)
	return result, nil
}

func (s *service) activityBelongsTo(ctx context.Context, id, root string) (bool, error) {
	for range 256 {
		if id == root {
			return true, nil
		}
		sess, err := s.q.GetSessionByID(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !sess.ParentSessionID.Valid || sess.ParentSessionID.String == "" {
			return false, nil
		}
		id = sess.ParentSessionID.String
	}
	return false, fmt.Errorf("activity ancestry exceeds 256 sessions")
}
