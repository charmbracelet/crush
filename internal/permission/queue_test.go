package permission

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
)

// queueTest drives a service whose prompts nobody answers until asked to.
// synctest reports requests that never end.
type queueTest struct {
	*testing.T
	Service
	prompts []PermissionRequest
	notes   []PermissionNotification
	blocked bool // Of the next requests.
}

func testQueue(t *testing.T, test func(q *queueTest)) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		q := &queueTest{T: t, Service: NewPermissionService("/tmp", nil, nil)}
		prompts, notes := q.Subscribe(t.Context()), q.SubscribeNotifications(t.Context())
		go func() {
			for ev := range prompts {
				q.prompts = append(q.prompts, ev.Payload)
			}
		}()
		go func() {
			for ev := range notes {
				q.notes = append(q.notes, ev.Payload)
			}
		}()
		test(q)
	})
}

var errWaiting = errors.New("still waiting")

type answer struct {
	granted bool
	err     error
}

// ask requests permission to run command, returning once it waits or ends.
func (q *queueTest) ask(ctx context.Context, sessionID, command string) *answer {
	got := new(answer)
	*got = answer{err: errWaiting}
	go func() {
		granted, err := q.Request(ctx, CreatePermissionRequest{
			SessionID: sessionID, ToolCallID: sessionID + " " + command, ToolName: "bash",
			Action: "execute", Path: "/tmp", GrantKey: command, Blocked: q.blocked,
		})
		*got = answer{granted, err}
	}()
	synctest.Wait()
	return got
}

func TestCancelledRequestLeavesTheQueue(t *testing.T) {
	testQueue(t, func(q *queueTest) {
		first := q.ask(q.Context(), "a", "make")
		ctx, cancel := context.WithCancel(q.Context())
		stopped := q.ask(ctx, "b", "rm x")
		next := q.ask(q.Context(), "c", "ls")
		require.ErrorIs(q, stopped.err, errWaiting)

		cancel()
		synctest.Wait()
		require.ErrorIs(q, stopped.err, context.Canceled)
		require.Len(q, q.prompts, 1)

		require.True(q, q.Deny(q.prompts[0]))
		synctest.Wait()
		require.Equal(q, answer{}, *first)
		require.Len(q, q.prompts, 2)
		require.Equal(q, "c ls", q.prompts[1].ToolCallID, "the stopped call is never shown")
		require.True(q, q.Grant(q.prompts[1]))
		synctest.Wait()
		require.Equal(q, answer{granted: true}, *next)
		for _, n := range q.notes {
			require.NotEqual(q, "b rm x", n.ToolCallID)
		}
	})
}

func TestCancelledRequestShowsNoPrompt(t *testing.T) {
	testQueue(t, func(q *queueTest) {
		ctx, cancel := context.WithCancel(q.Context())
		cancel()
		for range 100 {
			require.ErrorIs(q, q.ask(ctx, "a", "ls").err, context.Canceled)
		}
		require.Empty(q, q.prompts)
	})
}

func TestApprovedRequestsSkipTheQueue(t *testing.T) {
	testQueue(t, func(q *queueTest) {
		q.AutoApproveSession("auto")
		q.ask(q.Context(), "a", "git")
		require.True(q, q.GrantPersistent(q.prompts[0]))

		q.ask(q.Context(), "b", "make")
		require.Len(q, q.prompts, 2, "a prompt nobody answers")
		require.Equal(q, answer{granted: true}, *q.ask(q.Context(), "a", "git"))
		require.Equal(q, answer{granted: true}, *q.ask(q.Context(), "auto", "rm x"))
		q.Deny(q.prompts[1])
	})
}

func TestQueuedRequestTakesTheGrantItWaitedFor(t *testing.T) {
	testQueue(t, func(q *queueTest) {
		q.ask(q.Context(), "a", "git")
		restarted := false
		queued := q.ask(WithPromptGranted(q.Context(), func() { restarted = true }), "a", "git")
		require.True(q, q.GrantPersistent(q.prompts[0]))
		synctest.Wait()
		require.Equal(q, answer{granted: true}, *queued)
		require.Len(q, q.prompts, 1)
		require.True(q, restarted, "the wait does not count as running")
		require.Equal(q, PermissionNotification{SessionID: "a", ToolCallID: "a git", Granted: true}, q.notes[len(q.notes)-1])
	})
}

func TestQueuedRequestsFollowTheMode(t *testing.T) {
	testQueue(t, func(q *queueTest) {
		q.ask(q.Context(), "a", "git")
		harmless := q.ask(q.Context(), "b", "ls")
		q.blocked = true
		blocked := q.ask(q.Context(), "c", "rm x")
		everything := q.ask(q.Context(), "d", "rm y")

		q.SetPermissionMode(PermissionModeYolo)
		q.Deny(q.prompts[0])
		synctest.Wait()
		require.Equal(q, answer{granted: true}, *harmless)
		require.ErrorIs(q, blocked.err, errWaiting, "yolo does not run blocked commands")
		require.Len(q, q.prompts, 2)

		q.SetPermissionMode(PermissionModeSysadmin)
		q.Deny(q.prompts[1])
		synctest.Wait()
		require.Equal(q, answer{granted: true}, *everything, "sysadmin does")
	})
}

func TestYoloAsksAboutABlockedCommand(t *testing.T) {
	testQueue(t, func(q *queueTest) {
		q.SetPermissionMode(PermissionModeYolo)
		q.blocked = true
		late := q.ask(q.Context(), "a", "rm x")
		require.ErrorIs(q, late.err, errWaiting, "the tool saw another mode")
		q.Deny(q.prompts[0])
	})
}

func TestAutoApprovedSessionRefusesBlockedCommands(t *testing.T) {
	testQueue(t, func(q *queueTest) {
		q.AutoApproveSession("auto")
		q.InheritAutoApproval("auto", "child")
		q.blocked = true
		for _, session := range []string{"auto", "child"} {
			for _, mode := range []PermissionMode{PermissionModeNormal, PermissionModeYolo} {
				q.SetPermissionMode(mode)
				require.Equal(q, answer{err: ErrDangerousAutoApproval}, *q.ask(q.Context(), session, "rm x"))
			}
		}
		require.Empty(q, q.prompts, "nobody could answer one")

		q.SetPermissionMode(PermissionModeSysadmin)
		require.Equal(q, answer{granted: true}, *q.ask(q.Context(), "auto", "rm x"))
	})
}

func TestAutoApprovedSessionRunsWhatOnlyDeservesAWarning(t *testing.T) {
	testQueue(t, func(q *queueTest) {
		q.AutoApproveSession("auto")
		granted, err := q.Request(q.Context(), CreatePermissionRequest{
			SessionID: "auto", ToolName: "bash", Action: "execute", Path: "/tmp", Danger: "substitution in arguments",
		})
		require.NoError(q, err)
		require.True(q, granted)
	})
}

// crush run --continue can approve a session whose call is still waiting.
func TestQueuedBlockedCommandIsRefusedOnceApprovedAutomatically(t *testing.T) {
	testQueue(t, func(q *queueTest) {
		q.ask(q.Context(), "a", "git")
		q.blocked = true
		queued := q.ask(q.Context(), "b", "rm x")
		q.AutoApproveSession("b")
		q.Deny(q.prompts[0])
		synctest.Wait()
		require.Equal(q, answer{err: ErrDangerousAutoApproval}, *queued)
		require.Len(q, q.prompts, 1)
	})
}

func TestSessionMode(t *testing.T) {
	t.Parallel()
	s := NewPermissionService("/tmp", nil, nil)
	s.AutoApproveSession("auto")
	for mode, want := range map[PermissionMode]PermissionMode{
		PermissionModeNormal:   PermissionModeYolo,
		PermissionModeYolo:     PermissionModeYolo,
		PermissionModeSysadmin: PermissionModeSysadmin,
	} {
		s.SetPermissionMode(mode)
		got, auto := s.SessionMode("auto")
		require.Equal(t, want, got)
		require.True(t, auto)
		got, auto = s.SessionMode("other")
		require.Equal(t, mode, got)
		require.False(t, auto)
	}
}

// A session can become approved between the checks of a request, so that
// approval never covers a blocked command by itself.
func TestAutomaticApprovalDoesNotCoverBlockedCommands(t *testing.T) {
	t.Parallel()
	s := NewPermissionService("/tmp", nil, nil).(*permissionService)
	s.AutoApproveSession("auto")
	require.True(t, s.isApproved(PermissionRequest{SessionID: "auto"}, false))
	require.False(t, s.isApproved(PermissionRequest{SessionID: "auto"}, true))
}

// A refusal needs no answer, so it does not wait behind another prompt.
func TestBlockedCommandIsRefusedWithoutWaiting(t *testing.T) {
	testQueue(t, func(q *queueTest) {
		q.AutoApproveSession("auto")
		q.ask(q.Context(), "a", "git")
		q.blocked = true
		require.Equal(q, answer{err: ErrDangerousAutoApproval}, *q.ask(q.Context(), "auto", "rm x"))
		q.Deny(q.prompts[0])
	})
}
