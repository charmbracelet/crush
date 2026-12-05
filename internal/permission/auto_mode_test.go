package permission

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubHooks is a configurable PermissionHooks for tests. It records the mode
// each evaluation saw, which is how auto mode's "only speak when asked" rule
// is checked without pulling the classifier in here.
type stubHooks struct {
	mu        sync.Mutex
	pre       func(PermissionRequest, PermissionMode) PreHookResult
	decisions []PermissionMode
	denied    []string
	observed  []string
	// grants, when non-nil, receives each human approval so a test can wait
	// for it.
	grants chan string
}

func (h *stubHooks) PrePermission(_ context.Context, req PermissionRequest, mode PermissionMode) PreHookResult {
	h.mu.Lock()
	h.decisions = append(h.decisions, mode)
	h.mu.Unlock()
	if h.pre == nil {
		return PreHookResult{Decision: HookDecisionNone}
	}
	return h.pre(req, mode)
}

func (h *stubHooks) PermissionDenied(_ context.Context, req PermissionRequest) {
	h.mu.Lock()
	h.denied = append(h.denied, req.ToolCallID)
	h.mu.Unlock()
}

func (h *stubHooks) OnAutoModeGrant(sessionID string) {
	h.mu.Lock()
	h.observed = append(h.observed, sessionID)
	h.mu.Unlock()
	if h.grants != nil {
		h.grants <- sessionID
	}
}

func (h *stubHooks) modes() []PermissionMode {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]PermissionMode(nil), h.decisions...)
}

func (h *stubHooks) deniedCalls() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.denied...)
}

func allowAll(PermissionRequest, PermissionMode) PreHookResult {
	return PreHookResult{Decision: HookDecisionAllow}
}

func denyWithReason(PermissionRequest, PermissionMode) PreHookResult {
	return PreHookResult{Decision: HookDecisionDeny, Reason: "writes outside the repo need review"}
}

func TestPermissionModeAutoRung(t *testing.T) {
	t.Parallel()

	assert.False(t, PermissionModeNormal.SkipsPrompts())
	assert.False(t, PermissionModeAuto.SkipsPrompts(), "auto escalates, so it must still prompt")
	assert.True(t, PermissionModeYolo.SkipsPrompts())
	assert.True(t, PermissionModeSysadmin.SkipsPrompts())

	assert.True(t, PermissionModeAuto.AutoClassifies())
	assert.False(t, PermissionModeNormal.AutoClassifies())
	assert.False(t, PermissionModeYolo.AutoClassifies())

	assert.False(t, PermissionModeNormal.RefusesDangerous())
	assert.True(t, PermissionModeAuto.RefusesDangerous(), "dangerous commands are refused, not classified")
	assert.True(t, PermissionModeYolo.RefusesDangerous())
	assert.False(t, PermissionModeSysadmin.RefusesDangerous())
}

func TestPrePermissionHookDecides(t *testing.T) {
	t.Parallel()

	t.Run("allow short-circuits the prompt", func(t *testing.T) {
		t.Parallel()
		service := NewPermissionService("/tmp", nil, nil)
		hooks := &stubHooks{pre: allowAll}
		service.SetPermissionHooks(hooks)

		granted, err := service.Request(t.Context(), CreatePermissionRequest{
			SessionID:  "s1",
			ToolCallID: "call-1",
			ToolName:   "bash",
			Action:     "execute",
			Path:       "/tmp",
		})
		require.NoError(t, err)
		assert.True(t, granted)
		assert.Equal(t, []PermissionMode{PermissionModeNormal}, hooks.modes(),
			"the hook should see the mode the request arrived under")
		assert.Empty(t, service.ActiveRequests(), "nothing should be left prompting")
	})

	t.Run("deny records the reason and notifies", func(t *testing.T) {
		t.Parallel()
		service := NewPermissionService("/tmp", nil, nil)
		service.SetPermissionHooks(&stubHooks{pre: denyWithReason})

		notifications := service.SubscribeNotifications(t.Context())
		granted, err := service.Request(t.Context(), CreatePermissionRequest{
			SessionID:  "s1",
			ToolCallID: "call-2",
			ToolName:   "write",
			Action:     "create",
			Path:       "/tmp/outside",
		})
		require.NoError(t, err)
		assert.False(t, granted)

		var reason string
		for reason == "" {
			event := <-notifications
			if event.Payload.ToolCallID == "call-2" && event.Payload.Denied {
				reason = event.Payload.Reason
			}
		}
		assert.Equal(t, "writes outside the repo need review", reason)
		assert.Equal(t, reason, service.DenialReason("call-2"),
			"the tool needs the reason to tell the model")
		assert.Empty(t, service.DenialReason("call-2"), "a reason is surfaced once")
	})

	t.Run("no opinion falls through to the prompt", func(t *testing.T) {
		t.Parallel()
		service := NewPermissionService("/tmp", nil, nil)
		hooks := &stubHooks{}
		service.SetPermissionHooks(hooks)

		requests := service.Subscribe(t.Context())
		var wg sync.WaitGroup
		wg.Go(func() {
			_, _ = service.Request(t.Context(), CreatePermissionRequest{
				SessionID:  "s1",
				ToolCallID: "call-3",
				ToolName:   "bash",
				Action:     "execute",
				Path:       "/tmp",
			})
		})

		event := <-requests
		require.True(t, service.Grant(event.Payload))
		wg.Wait()
		assert.Equal(t, []PermissionMode{PermissionModeNormal}, hooks.modes())
	})
}

func TestHooksStayOutOfSkipModes(t *testing.T) {
	t.Parallel()

	service := NewPermissionService("/tmp", nil, nil)
	hooks := &stubHooks{pre: denyWithReason}
	service.SetPermissionHooks(hooks)
	service.SetPermissionMode(PermissionModeSysadmin)

	granted, err := service.Request(t.Context(), CreatePermissionRequest{
		SessionID:  "s1",
		ToolCallID: "call-4",
		ToolName:   "bash",
		Action:     "execute",
		Path:       "/tmp",
	})
	require.NoError(t, err)
	assert.True(t, granted, "sysadmin answers before any policy hook runs")
	assert.Empty(t, hooks.modes())
}

func TestEscalationNoteAfterHumanApproval(t *testing.T) {
	t.Parallel()

	service := NewPermissionService("/tmp", nil, nil)
	// The classifier is installed but unsure, which is what auto mode
	// escalating looks like from here.
	service.SetPermissionHooks(&stubHooks{})
	service.SetPermissionMode(PermissionModeAuto)

	requests := service.Subscribe(t.Context())
	var wg sync.WaitGroup
	wg.Go(func() {
		_, _ = service.Request(t.Context(), CreatePermissionRequest{
			SessionID:  "s1",
			ToolCallID: "call-5",
			ToolName:   "bash",
			Action:     "execute",
			Path:       "/tmp",
		})
	})

	event := <-requests
	require.True(t, service.Grant(event.Payload))
	wg.Wait()

	note := service.EscalationNote("call-5")
	assert.Contains(t, note, "manual approval")
	assert.Empty(t, service.EscalationNote("call-5"), "the note is delivered once")
}

func TestModeChangeReevaluatesOpenPrompts(t *testing.T) {
	t.Parallel()

	service := NewPermissionService("/tmp", nil, nil)
	service.SetPermissionHooks(&stubHooks{})

	requests := service.Subscribe(t.Context())
	results := make(chan bool, 1)
	go func() {
		granted, _ := service.Request(context.Background(), CreatePermissionRequest{
			SessionID:  "s1",
			ToolCallID: "call-6",
			ToolName:   "bash",
			Action:     "execute",
			Path:       "/tmp",
		})
		results <- granted
	}()

	<-requests
	require.Len(t, service.ActiveRequests(), 1, "the prompt is waiting on a human")

	// Switching into auto mode with a classifier that now approves should
	// settle the prompt the user is looking at.
	service.SetPermissionHooks(&stubHooks{pre: allowAll})
	service.SetPermissionMode(PermissionModeAuto)
	service.(*permissionService).waitForReevaluation()

	select {
	case granted := <-results:
		assert.True(t, granted, "auto mode should have answered the open prompt")
	case <-time.After(2 * time.Second):
		t.Fatal("open prompt was left waiting after switching to auto mode")
	}
}

func TestHumanGrantResetsClassifierTally(t *testing.T) {
	t.Parallel()

	service := NewPermissionService("/tmp", nil, nil)
	hooks := &stubHooks{grants: make(chan string, 4)}
	service.SetPermissionHooks(hooks)

	requests := service.Subscribe(t.Context())
	var wg sync.WaitGroup
	wg.Go(func() {
		_, _ = service.Request(t.Context(), CreatePermissionRequest{
			SessionID:  "s1",
			ToolCallID: "call-7",
			ToolName:   "bash",
			Action:     "execute",
			Path:       "/tmp",
		})
	})

	event := <-requests
	require.True(t, service.Grant(event.Payload))
	assert.Equal(t, "s1", <-hooks.grants)
}

func TestClassifyingBracketsPolicyHooks(t *testing.T) {
	t.Parallel()

	// classifyOrder runs one request and returns the notifications for it in
	// the order they were published, so the bracketing is checked rather than
	// merely hoped for.
	classifyOrder := func(t *testing.T, mode PermissionMode) []PermissionNotification {
		t.Helper()
		service := NewPermissionService("/tmp", nil, nil)
		service.SetPermissionHooks(&stubHooks{pre: allowAll})
		service.SetPermissionMode(mode)

		notifications := service.SubscribeNotifications(t.Context())
		var (
			wg      sync.WaitGroup
			granted bool
		)
		wg.Go(func() {
			granted, _ = service.Request(t.Context(), CreatePermissionRequest{
				SessionID:  "s1",
				ToolCallID: "call-8",
				ToolName:   "bash",
				Action:     "execute",
				Path:       "/tmp",
			})
		})

		var seen []PermissionNotification
		for !granted {
			event := <-notifications
			if event.Payload.ToolCallID != "call-8" {
				continue
			}
			seen = append(seen, event.Payload)
			granted = event.Payload.Granted
		}
		wg.Wait()
		return seen
	}

	t.Run("auto mode brackets the classifier", func(t *testing.T) {
		t.Parallel()
		seen := classifyOrder(t, PermissionModeAuto)
		require.Len(t, seen, 3)
		assert.True(t, seen[0].Classifying, "the first notification says work has started")
		assert.False(t, seen[1].Classifying, "the second says the classifier is done")
		assert.True(t, seen[2].Granted, "and only then does the decision arrive")
	})

	t.Run("normal mode stays quiet", func(t *testing.T) {
		t.Parallel()
		for _, n := range classifyOrder(t, PermissionModeNormal) {
			assert.False(t, n.Classifying, "no classifier runs outside auto mode")
		}
	})
}
