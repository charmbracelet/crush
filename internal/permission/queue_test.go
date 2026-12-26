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
		last := q.notes[len(q.notes)-1]
		require.Equal(q, PermissionNotification{RequestID: last.RequestID, SessionID: "a", ToolCallID: "a git", Granted: true}, last)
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

// A tool call can ask more than once, as a plugin's does that asks and then
// calls bash. What settles one of its requests says nothing about the others.
func TestNotificationsNameTheirRequest(t *testing.T) {
	testQueue(t, func(q *queueTest) {
		q.ask(q.Context(), "a", "make")
		require.True(q, q.Grant(q.prompts[0]))
		ctx, cancel := context.WithCancel(q.Context())
		q.ask(ctx, "a", "make")
		cancel()
		synctest.Wait()
		first, second := q.prompts[0], q.prompts[1]
		require.Equal(q, first.ToolCallID, second.ToolCallID)
		q.ask(WithHookApproval(q.Context(), first.ToolCallID), "a", "make")

		type about struct{ first, second bool }
		var notes []about
		for _, n := range q.notes {
			require.Equal(q, first.ToolCallID, n.ToolCallID)
			require.NotEmpty(q, n.RequestID)
			notes = append(notes, about{n.IsFor(first.ID, first.ToolCallID), n.IsFor(second.ID, second.ToolCallID)})
		}
		require.Equal(q, []about{{first: true}, {first: true}, {second: true}, {second: true}, {}}, notes)

		// Servers of earlier versions only name the call.
		old := PermissionNotification{ToolCallID: first.ToolCallID}
		require.True(q, old.IsFor(first.ID, first.ToolCallID))
		require.False(q, old.IsFor(first.ID, "another"))
	})
}
