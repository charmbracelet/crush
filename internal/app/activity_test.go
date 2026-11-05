package app

import (
	"errors"
	"testing"

	"github.com/charmbracelet/crush/internal/session"
	"github.com/stretchr/testify/require"
)

type activitySessions struct {
	*mockSessionService
	tracker session.ActivityTracker
}

func (s *activitySessions) Activities() *session.ActivityTracker { return &s.tracker }

func TestSessionActivityUnknownAndAncestryFailure(t *testing.T) {
	t.Parallel()
	root := session.Session{ID: "root"}
	a := &App{Sessions: &mockSessionService{sessions: []session.Session{root}}}
	activities, err := a.SessionActivity(t.Context(), []session.Session{root})
	require.NoError(t, err)
	require.Equal(t, session.ActivityUnknown, activities[root.ID].State)

	for _, test := range []struct {
		name  string
		child session.Session
	}{
		{name: "missing parent", child: session.Session{ID: "child", ParentSessionID: "missing"}},
		{name: "cycle", child: session.Session{ID: "child", ParentSessionID: "child"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			svc := &activitySessions{mockSessionService: &mockSessionService{sessions: []session.Session{root, test.child}}}
			a := &App{Sessions: svc}
			finish := svc.tracker.Begin(test.child.ID)
			defer finish(nil)
			activities, err := a.SessionActivity(t.Context(), []session.Session{root})
			require.Error(t, err)
			require.Nil(t, activities)
		})
	}
}

func TestSessionActivityDescendantsSupersedeRootError(t *testing.T) {
	t.Parallel()
	root := session.Session{ID: "root"}
	child := session.Session{ID: "child", ParentSessionID: root.ID}
	grandchild := session.Session{ID: "grandchild", ParentSessionID: child.ID}
	svc := &activitySessions{mockSessionService: &mockSessionService{sessions: []session.Session{root, child, grandchild}}}
	a := &App{Sessions: svc}
	finish := svc.tracker.Begin(root.ID)
	finish(errors.New("root failed"))
	finish = svc.tracker.Begin(grandchild.ID)
	activities, err := a.SessionActivity(t.Context(), []session.Session{root})
	require.NoError(t, err)
	require.Equal(t, session.ActivityWorking, activities[root.ID].State)
	require.Equal(t, svc.tracker.Snapshot()[grandchild.ID].StartedAt, activities[root.ID].StartedAt)
	finish(errors.New("child failed"))
	finish = svc.tracker.Begin(root.ID)
	finish(nil)
	activities, err = a.SessionActivity(t.Context(), []session.Session{root})
	require.NoError(t, err)
	require.Equal(t, session.ActivityIdle, activities[root.ID].State, "handled child failures do not fail the parent")
}

func TestSessionActivityIgnoresDeletedActiveSession(t *testing.T) {
	t.Parallel()
	root := session.Session{ID: "root"}
	svc := &activitySessions{mockSessionService: &mockSessionService{sessions: []session.Session{root}}}
	a := &App{Sessions: svc}
	finish := svc.tracker.Begin("deleted")
	defer finish(nil)
	activities, err := a.SessionActivity(t.Context(), []session.Session{root})
	require.NoError(t, err)
	require.Equal(t, session.ActivityIdle, activities[root.ID].State)
}
