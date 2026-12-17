package permission

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPermissionService_AllowedCommands(t *testing.T) {
	tests := []struct {
		name         string
		allowedTools []string
		toolName     string
		action       string
		expected     bool
	}{
		{
			name:         "tool in allowlist",
			allowedTools: []string{"bash", "view"},
			toolName:     "bash",
			action:       "execute",
			expected:     true,
		},
		{
			name:         "tool:action in allowlist",
			allowedTools: []string{"bash:execute", "edit:create"},
			toolName:     "bash",
			action:       "execute",
			expected:     true,
		},
		{
			name:         "tool not in allowlist",
			allowedTools: []string{"view", "ls"},
			toolName:     "bash",
			action:       "execute",
			expected:     false,
		},
		{
			name:         "tool:action not in allowlist",
			allowedTools: []string{"bash:read", "edit:create"},
			toolName:     "bash",
			action:       "execute",
			expected:     false,
		},
		{
			name:         "empty allowlist",
			allowedTools: []string{},
			toolName:     "bash",
			action:       "execute",
			expected:     false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := NewPermissionService("/tmp", tt.allowedTools, nil)

			// Create a channel to capture the permission request
			// Since we're testing the allowlist logic, we need to simulate the request
			ps := service.(*permissionService)

			// Test the allowlist logic directly
			commandKey := tt.toolName + ":" + tt.action
			allowed := false
			for _, cmd := range ps.allowedTools {
				if cmd == commandKey || cmd == tt.toolName {
					allowed = true
					break
				}
			}

			if allowed != tt.expected {
				t.Errorf("expected %v, got %v for tool %s action %s with allowlist %v",
					tt.expected, allowed, tt.toolName, tt.action, tt.allowedTools)
			}
		})
	}
}

func TestModeRace(t *testing.T) {
	svc := NewPermissionService("/tmp", nil, nil)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		svc.SetPermissionMode(PermissionModeYolo)
	}()
	go func() {
		defer wg.Done()
		svc.PermissionMode()
	}()
	wg.Wait()
}

func TestPermissionService_SkipMode(t *testing.T) {
	t.Run("yolo mode auto-approves non-dangerous commands", func(t *testing.T) {
		service := NewPermissionService("/tmp", []string{}, nil)
		service.SetPermissionMode(PermissionModeYolo)

		result, err := service.Request(t.Context(), CreatePermissionRequest{
			SessionID:   "test-session",
			ToolName:    "bash",
			Action:      "execute",
			Description: "test command",
			Path:        "/tmp",
			Danger:      "",
		})
		require.NoError(t, err)
		assert.True(t, result, "expected permission to be granted in skip mode")
	})

	t.Run("yolo mode auto-approves dangerous commands", func(t *testing.T) {
		service := NewPermissionService("/tmp", []string{}, nil)
		service.SetPermissionMode(PermissionModeYolo)

		// Yolo means stop asking. A dangerous command that only shows up
		// once the shell runs it is still caught at exec time, but it no
		// longer interrupts the user here.
		result, err := service.Request(t.Context(), CreatePermissionRequest{
			SessionID:   "test-session",
			ToolCallID:  "test-call",
			ToolName:    "bash",
			Action:      "execute",
			Description: "dangerous command",
			Path:        "/tmp",
			Danger:      "sudo",
		})
		require.NoError(t, err)
		assert.True(t, result, "expected dangerous permission to be granted in yolo mode")
	})

	t.Run("normal mode still prompts for dangerous commands", func(t *testing.T) {
		service := NewPermissionService("/tmp", []string{}, nil)
		service.SetPermissionMode(PermissionModeNormal)

		done := make(chan struct{})
		go func() {
			result, err := service.Request(t.Context(), CreatePermissionRequest{
				SessionID:   "test-session",
				ToolCallID:  "test-call",
				ToolName:    "bash",
				Action:      "execute",
				Description: "dangerous command",
				Path:        "/tmp",
				Danger:      "sudo",
			})
			require.NoError(t, err)
			assert.True(t, result)
			close(done)
		}()

		// Wait for permission request to be published.
		events := service.Subscribe(t.Context())
		event := <-events
		assert.Equal(t, "bash", event.Payload.ToolName)
		assert.Equal(t, "sudo", event.Payload.Danger)

		// Grant the permission.
		service.Grant(event.Payload)
		<-done
	})

	t.Run("sysadmin mode auto-approves dangerous commands", func(t *testing.T) {
		service := NewPermissionService("/tmp", []string{}, nil)
		service.SetPermissionMode(PermissionModeSysadmin)

		result, err := service.Request(t.Context(), CreatePermissionRequest{
			SessionID:   "test-session",
			ToolName:    "bash",
			Action:      "execute",
			Description: "dangerous command",
			Path:        "/tmp",
			Danger:      "sudo",
		})
		require.NoError(t, err)
		assert.True(t, result, "expected dangerous permission to be granted in sysadmin mode")
	})

	t.Run("permission mode cycling", func(t *testing.T) {
		service := NewPermissionService("/tmp", []string{}, nil)
		assert.Equal(t, PermissionModeNormal, service.PermissionMode())

		service.SetPermissionMode(PermissionModeYolo)
		assert.Equal(t, PermissionModeYolo, service.PermissionMode())

		service.SetPermissionMode(PermissionModeSysadmin)
		assert.Equal(t, PermissionModeSysadmin, service.PermissionMode())

		service.SetPermissionMode(PermissionModeNormal)
		assert.Equal(t, PermissionModeNormal, service.PermissionMode())
	})
}

func TestPermissionService_HookApproval(t *testing.T) {
	t.Parallel()

	t.Run("matching tool call ID short-circuits the prompt", func(t *testing.T) {
		t.Parallel()
		service := NewPermissionService("/tmp", nil, nil)

		ctx := WithHookApproval(t.Context(), "call-42")
		granted, err := service.Request(ctx, CreatePermissionRequest{
			SessionID:   "s1",
			ToolCallID:  "call-42",
			ToolName:    "bash",
			Action:      "execute",
			Description: "hook-approved command",
			Path:        "/tmp",
		})
		require.NoError(t, err)
		assert.True(t, granted, "hook-approved call should bypass the prompt")
	})

	t.Run("approval is scoped to the stamped tool call ID", func(t *testing.T) {
		t.Parallel()
		service := NewPermissionService("/tmp", nil, nil)

		// Stamp for call-42, ask for a different call ID — must not leak.
		ctx := WithHookApproval(t.Context(), "call-42")

		// Kick off a real request that will need a subscriber to resolve it.
		events := service.Subscribe(t.Context())
		var (
			wg      sync.WaitGroup
			granted bool
			err     error
		)
		wg.Go(func() {
			granted, err = service.Request(ctx, CreatePermissionRequest{
				SessionID:   "s1",
				ToolCallID:  "call-other",
				ToolName:    "bash",
				Action:      "execute",
				Description: "unrelated call",
				Path:        "/tmp",
			})
		})

		// Confirm the service published a real request (i.e. didn't bypass).
		event := <-events
		service.Deny(event.Payload)
		wg.Wait()
		require.NoError(t, err)
		assert.False(t, granted, "stamped approval must not apply to a different tool call")
	})

	t.Run("notifies subscribers that permission was granted", func(t *testing.T) {
		t.Parallel()
		service := NewPermissionService("/tmp", nil, nil)

		notifications := service.SubscribeNotifications(t.Context())

		ctx := WithHookApproval(t.Context(), "call-99")
		granted, err := service.Request(ctx, CreatePermissionRequest{
			SessionID:  "s1",
			ToolCallID: "call-99",
			ToolName:   "view",
			Action:     "read",
			Path:       "/tmp",
		})
		require.NoError(t, err)
		assert.True(t, granted)

		event := <-notifications
		assert.Equal(t, "call-99", event.Payload.ToolCallID)
		assert.True(t, event.Payload.Granted, "subscribers should see a granted notification")
	})
}

func TestPermissionService_SequentialProperties(t *testing.T) {
	t.Run("Sequential permission requests with persistent grants", func(t *testing.T) {
		service := NewPermissionService("/tmp", []string{}, nil)

		req1 := CreatePermissionRequest{
			SessionID:   "session1",
			ToolName:    "file_tool",
			Description: "Read file",
			Action:      "read",
			Params:      map[string]string{"file": "test.txt"},
			Path:        "/tmp/test.txt",
		}

		var result1 bool
		var wg sync.WaitGroup
		wg.Add(1)

		events := service.Subscribe(t.Context())

		go func() {
			defer wg.Done()
			result1, _ = service.Request(t.Context(), req1)
		}()

		var permissionReq PermissionRequest
		event := <-events

		permissionReq = event.Payload
		service.GrantPersistent(permissionReq)

		wg.Wait()
		assert.True(t, result1, "First request should be granted")

		// Second identical request should be automatically approved due to persistent permission
		req2 := CreatePermissionRequest{
			SessionID:   "session1",
			ToolName:    "file_tool",
			Description: "Read file again",
			Action:      "read",
			Params:      map[string]string{"file": "test.txt"},
			Path:        "/tmp/test.txt",
		}
		result2, err := service.Request(t.Context(), req2)
		require.NoError(t, err)
		assert.True(t, result2, "Second request should be auto-approved")
	})
	t.Run("Sequential requests with temporary grants", func(t *testing.T) {
		service := NewPermissionService("/tmp", []string{}, nil)

		req := CreatePermissionRequest{
			SessionID:   "session2",
			ToolName:    "file_tool",
			Description: "Write file",
			Action:      "write",
			Params:      map[string]string{"file": "test.txt"},
			Path:        "/tmp/test.txt",
		}

		events := service.Subscribe(t.Context())
		var result1 bool
		var wg sync.WaitGroup

		wg.Go(func() {
			result1, _ = service.Request(t.Context(), req)
		})

		var permissionReq PermissionRequest
		event := <-events
		permissionReq = event.Payload

		service.Grant(permissionReq)
		wg.Wait()
		assert.True(t, result1, "First request should be granted")

		var result2 bool

		wg.Go(func() {
			result2, _ = service.Request(t.Context(), req)
		})

		event = <-events
		permissionReq = event.Payload
		service.Deny(permissionReq)
		wg.Wait()
		assert.False(t, result2, "Second request should be denied")
	})
	t.Run("Concurrent requests with different outcomes", func(t *testing.T) {
		service := NewPermissionService("/tmp", []string{}, nil)

		events := service.Subscribe(t.Context())

		var wg sync.WaitGroup
		results := make([]bool, 3)

		requests := []CreatePermissionRequest{
			{
				SessionID:   "concurrent1",
				ToolName:    "tool1",
				Action:      "action1",
				Path:        "/tmp/file1.txt",
				Description: "First concurrent request",
			},
			{
				SessionID:   "concurrent2",
				ToolName:    "tool2",
				Action:      "action2",
				Path:        "/tmp/file2.txt",
				Description: "Second concurrent request",
			},
			{
				SessionID:   "concurrent3",
				ToolName:    "tool3",
				Action:      "action3",
				Path:        "/tmp/file3.txt",
				Description: "Third concurrent request",
			},
		}

		for i, req := range requests {
			wg.Add(1)
			go func(index int, request CreatePermissionRequest) {
				defer wg.Done()
				result, _ := service.Request(t.Context(), request)
				results[index] = result
			}(i, req)
		}

		for range 3 {
			event := <-events
			switch event.Payload.ToolName {
			case "tool1":
				service.Grant(event.Payload)
			case "tool2":
				service.GrantPersistent(event.Payload)
			case "tool3":
				service.Deny(event.Payload)
			}
		}
		wg.Wait()
		grantedCount := 0
		for _, result := range results {
			if result {
				grantedCount++
			}
		}

		assert.Equal(t, 2, grantedCount, "Should have 2 granted and 1 denied")
		secondReq := requests[1]
		secondReq.Description = "Repeat of second request"
		result, err := service.Request(t.Context(), secondReq)
		require.NoError(t, err)
		assert.True(t, result, "Repeated request should be auto-approved due to persistent permission")
	})
}

// TestPermissionService_ResolveIdempotency covers the multi-subscriber
// resolve guarantees added for client/server mode: exactly one
// notification per resolution, racing callers see "already resolved",
// and stray Grant/Deny calls for unknown IDs are safe no-ops.
func TestPermissionService_ResolveIdempotency(t *testing.T) {
	t.Parallel()

	t.Run("concurrent grants resolve exactly once", func(t *testing.T) {
		t.Parallel()
		service := NewPermissionService("/tmp", nil, nil)

		events := service.Subscribe(t.Context())
		notifications := service.SubscribeNotifications(t.Context())

		req := CreatePermissionRequest{
			SessionID:  "race-session",
			ToolCallID: "race-call",
			ToolName:   "tool",
			Action:     "act",
			Path:       "/tmp/race",
		}

		var (
			wg         sync.WaitGroup
			granted    bool
			requestErr error
		)
		wg.Go(func() {
			granted, requestErr = service.Request(t.Context(), req)
		})

		// Wait for the request to be published so we have a real
		// PermissionRequest (with its server-side ID) to race on.
		var pending PermissionRequest
		select {
		case ev := <-events:
			pending = ev.Payload
		case <-time.After(2 * time.Second):
			t.Fatal("permission request was never published")
		}

		// Drain the initial "request opened" notification (Granted ==
		// false && Denied == false) so the next read is the resolution
		// itself.
		select {
		case ev := <-notifications:
			require.False(t, ev.Payload.Granted, "initial notification must not be granted")
			require.False(t, ev.Payload.Denied, "initial notification must not be denied")
		case <-time.After(2 * time.Second):
			t.Fatal("initial notification was never published")
		}

		// Race two grants from two goroutines.
		var (
			resolvedCount atomic.Int32
			start         = make(chan struct{})
			racers        sync.WaitGroup
		)
		for range 2 {
			racers.Go(func() {
				<-start
				if service.Grant(pending) {
					resolvedCount.Add(1)
				}
			})
		}
		close(start)
		racers.Wait()

		// Original Request must return granted exactly once.
		wg.Wait()
		require.NoError(t, requestErr)
		assert.True(t, granted, "request should observe its grant")

		// Exactly one of the two grants resolved the request.
		assert.Equal(t, int32(1), resolvedCount.Load(),
			"exactly one Grant should report it resolved the request")

		// Exactly one resolution notification, and no further ones.
		select {
		case ev := <-notifications:
			assert.True(t, ev.Payload.Granted, "resolution notification should be granted")
			assert.Equal(t, "race-call", ev.Payload.ToolCallID)
		case <-time.After(2 * time.Second):
			t.Fatal("resolution notification was never published")
		}
		select {
		case ev := <-notifications:
			t.Fatalf("unexpected duplicate notification: %+v", ev.Payload)
		case <-time.After(50 * time.Millisecond):
			// good: no duplicate.
		}

		// pendingRequests must be empty: no goroutine is left blocked
		// on a send, and a future Grant for the same ID is a no-op.
		ps := service.(*permissionService)
		assert.Equal(t, 0, ps.pendingRequests.Len(),
			"pendingRequests must be empty after resolution")

		assert.False(t, service.Grant(pending),
			"a third Grant should report already-resolved")
	})

	t.Run("grant after deny is a no-op", func(t *testing.T) {
		t.Parallel()
		service := NewPermissionService("/tmp", nil, nil)

		events := service.Subscribe(t.Context())
		notifications := service.SubscribeNotifications(t.Context())

		req := CreatePermissionRequest{
			SessionID:  "deny-first",
			ToolCallID: "df-call",
			ToolName:   "tool",
			Action:     "act",
			Path:       "/tmp/df",
		}

		var (
			wg         sync.WaitGroup
			granted    bool
			requestErr error
		)
		wg.Go(func() {
			granted, requestErr = service.Request(t.Context(), req)
		})

		var pending PermissionRequest
		select {
		case ev := <-events:
			pending = ev.Payload
		case <-time.After(2 * time.Second):
			t.Fatal("permission request was never published")
		}

		// Drain the initial neither-granted-nor-denied notification.
		<-notifications

		assert.True(t, service.Deny(pending), "Deny should resolve the request")
		wg.Wait()
		require.NoError(t, requestErr)
		assert.False(t, granted, "request should observe denial")

		// A follow-up Grant must be a no-op and must not flip the
		// outcome or publish anything new.
		assert.False(t, service.Grant(pending),
			"Grant after Deny should report already-resolved")

		select {
		case ev := <-notifications:
			// The first resolution notification (denial) is expected;
			// anything after that is a bug.
			require.True(t, ev.Payload.Denied,
				"the only post-initial notification must be the denial")
		case <-time.After(2 * time.Second):
			t.Fatal("denial notification was never published")
		}
		select {
		case ev := <-notifications:
			t.Fatalf("Grant after Deny must not publish: %+v", ev.Payload)
		case <-time.After(50 * time.Millisecond):
			// good.
		}
	})

	t.Run("losing GrantPersistent does not record session permission", func(t *testing.T) {
		t.Parallel()
		service := NewPermissionService("/tmp", nil, nil)

		events := service.Subscribe(t.Context())
		notifications := service.SubscribeNotifications(t.Context())

		req := CreatePermissionRequest{
			SessionID:  "race-persist",
			ToolCallID: "rp-call",
			ToolName:   "tool",
			Action:     "act",
			Path:       "/tmp/rp",
		}

		var (
			wg         sync.WaitGroup
			granted    bool
			requestErr error
		)
		wg.Go(func() {
			granted, requestErr = service.Request(t.Context(), req)
		})

		// Wait for the request to be published so we have the real
		// pending PermissionRequest to race on.
		var pending PermissionRequest
		select {
		case ev := <-events:
			pending = ev.Payload
		case <-time.After(2 * time.Second):
			t.Fatal("permission request was never published")
		}

		// Drain the initial neither-granted-nor-denied notification.
		<-notifications

		// Deny wins, then a competing GrantPersistent loses.
		assert.True(t, service.Deny(pending), "Deny should resolve the request")
		assert.False(t, service.GrantPersistent(pending),
			"GrantPersistent after Deny should report already-resolved")

		wg.Wait()
		require.NoError(t, requestErr)
		assert.False(t, granted, "request should observe denial")

		// The losing GrantPersistent must not have inserted an
		// auto-approve entry. Issue a matching follow-up request and
		// confirm the service still publishes a pending request (i.e.
		// not auto-approved). We then Deny it to drain the goroutine.
		var (
			wg2         sync.WaitGroup
			granted2    bool
			requestErr2 error
		)
		wg2.Go(func() {
			granted2, requestErr2 = service.Request(t.Context(), req)
		})

		select {
		case ev := <-events:
			assert.Equal(t, pending.SessionID, ev.Payload.SessionID)
			service.Deny(ev.Payload)
		case <-time.After(2 * time.Second):
			t.Fatal("follow-up request was auto-approved; persistent grant leaked")
		}

		wg2.Wait()
		require.NoError(t, requestErr2)
		assert.False(t, granted2, "follow-up request should be denied, not auto-approved")
	})

	t.Run("grant for unknown id is a safe no-op", func(t *testing.T) {
		t.Parallel()
		service := NewPermissionService("/tmp", nil, nil)

		notifications := service.SubscribeNotifications(t.Context())

		bogus := PermissionRequest{
			ID:         "does-not-exist",
			ToolCallID: "ghost",
			ToolName:   "tool",
			Action:     "act",
			Path:       "/tmp/ghost",
		}

		assert.NotPanics(t, func() {
			assert.False(t, service.Grant(bogus),
				"Grant for unknown ID should report already-resolved")
			assert.False(t, service.GrantPersistent(bogus),
				"GrantPersistent for unknown ID should report already-resolved")
			assert.False(t, service.Deny(bogus),
				"Deny for unknown ID should report already-resolved")
		})

		select {
		case ev := <-notifications:
			t.Fatalf("unknown-ID resolution must not publish: %+v", ev.Payload)
		case <-time.After(50 * time.Millisecond):
			// good: no notification.
		}
	})
}

func TestActiveRequests(t *testing.T) {
	t.Parallel()

	t.Run("reports the pending request only while resolvable", func(t *testing.T) {
		t.Parallel()
		service := NewPermissionService("/tmp", nil, nil)

		assert.Empty(t, service.ActiveRequests(), "no request pending yet")

		events := service.Subscribe(t.Context())
		done := make(chan bool, 1)
		go func() {
			granted, _ := service.Request(t.Context(), CreatePermissionRequest{
				SessionID:   "s1",
				ToolCallID:  "call-1",
				ToolName:    "bash",
				Action:      "execute",
				Description: "run a command",
				Path:        "/tmp",
			})
			done <- granted
		}()

		event := <-events
		active := service.ActiveRequests()
		require.Len(t, active, 1, "request must be active while awaiting a decision")
		assert.Equal(t, event.Payload.ID, active[0].ID)
		assert.Equal(t, "s1", active[0].SessionID)

		assert.True(t, service.Grant(active[0]))
		assert.True(t, <-done)

		assert.Empty(t, service.ActiveRequests(), "resolved request must no longer be active")
	})

	t.Run("does not report a request whose waiter was cancelled", func(t *testing.T) {
		t.Parallel()
		service := NewPermissionService("/tmp", nil, nil)

		events := service.Subscribe(t.Context())
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = service.Request(ctx, CreatePermissionRequest{
				SessionID:   "s1",
				ToolCallID:  "call-2",
				ToolName:    "bash",
				Action:      "execute",
				Description: "run a command",
				Path:        "/tmp",
			})
		}()

		<-events
		require.Len(t, service.ActiveRequests(), 1, "request must be active before cancellation")

		cancel()
		<-done

		assert.Empty(t, service.ActiveRequests(), "cancelled request cannot be resolved and must not be reported")
	})
}

// TestRequestScopes guards that a pending prompt only holds back later
// requests in its own session scope, not every other session's.
func TestRequestScopes(t *testing.T) {
	t.Parallel()
	service := NewPermissionService("/tmp", nil, nil)
	service.SetSessionScope(func(_ context.Context, sessionID string) string {
		root, _, _ := strings.Cut(sessionID, "/")
		return root
	})
	events := service.Subscribe(t.Context())
	var wg sync.WaitGroup
	t.Cleanup(wg.Wait)
	request := func(sessionID string) {
		wg.Go(func() {
			_, _ = service.Request(t.Context(), CreatePermissionRequest{
				SessionID:  sessionID,
				ToolCallID: "call-" + sessionID,
				ToolName:   "bash",
				Action:     "execute",
				Path:       "/tmp",
			})
		})
	}
	next := func() PermissionRequest {
		select {
		case ev := <-events:
			return ev.Payload
		case <-time.After(2 * time.Second):
			t.Fatal("permission request was never published")
			return PermissionRequest{}
		}
	}

	request("s1")
	first := next()
	request("s1/child")
	request("s2")
	second := next()
	require.Equal(t, "s2", second.SessionID, "another scope's request must not wait")
	require.True(t, service.Grant(second))
	require.True(t, service.Grant(first))
	child := next()
	require.Equal(t, "s1/child", child.SessionID)
	require.True(t, service.Grant(child))
}

func TestNotificationsCarrySessionID(t *testing.T) {
	t.Parallel()
	service := NewPermissionService("/tmp", nil, nil)

	notifications := service.SubscribeNotifications(t.Context())
	events := service.Subscribe(t.Context())

	done := make(chan bool, 1)
	go func() {
		granted, _ := service.Request(t.Context(), CreatePermissionRequest{
			SessionID:   "s-notify",
			ToolCallID:  "call-3",
			ToolName:    "view",
			Action:      "read",
			Description: "read a file",
			Path:        "/tmp",
		})
		done <- granted
	}()

	// The request-start notification lands before the request event's
	// resolution; both it and the resolution must name the session.
	first := <-notifications
	assert.Equal(t, "s-notify", first.Payload.SessionID)
	assert.False(t, first.Payload.Granted)
	assert.False(t, first.Payload.Denied)

	event := <-events
	assert.True(t, service.Grant(event.Payload))
	assert.True(t, <-done)

	second := <-notifications
	assert.Equal(t, "s-notify", second.Payload.SessionID)
	assert.True(t, second.Payload.Granted)
}

func TestPermissionService_CancelledRequestNotifies(t *testing.T) {
	t.Parallel()
	service := NewPermissionService("/tmp", nil, nil)

	events := service.Subscribe(t.Context())
	notifications := service.SubscribeNotifications(t.Context())

	ctx, cancel := context.WithCancel(t.Context())
	req := CreatePermissionRequest{
		SessionID:  "cancel-session",
		ToolCallID: "cancel-call",
		ToolName:   "tool",
		Action:     "act",
		Path:       "/tmp/cancel",
	}
	done := make(chan error, 1)
	go func() {
		_, err := service.Request(ctx, req)
		done <- err
	}()

	var pending PermissionRequest
	select {
	case ev := <-events:
		pending = ev.Payload
	case <-time.After(2 * time.Second):
		t.Fatal("permission request was never published")
	}
	select {
	case ev := <-notifications:
		require.False(t, ev.Payload.Cancelled)
	case <-time.After(2 * time.Second):
		t.Fatal("initial notification was never published")
	}

	cancel()
	require.ErrorIs(t, <-done, context.Canceled)

	select {
	case ev := <-notifications:
		require.True(t, ev.Payload.Cancelled)
		require.False(t, ev.Payload.Granted)
		require.False(t, ev.Payload.Denied)
		require.Equal(t, "cancel-call", ev.Payload.ToolCallID)
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled notification was never published")
	}

	require.False(t, service.Grant(pending), "a cancelled request cannot be granted later")
}

type recordingObserver struct {
	events chan string
}

func (o recordingObserver) PromptShown(_ context.Context, req PermissionRequest) {
	o.events <- "shown " + req.ToolCallID
}

func (o recordingObserver) PromptResolved(_ context.Context, req PermissionRequest, outcome Outcome) {
	o.events <- "resolved " + req.ToolCallID + " " + string(outcome)
}

func TestPromptObserverHearsShownThenResolved(t *testing.T) {
	t.Parallel()
	obs := recordingObserver{events: make(chan string, 4)}
	service := NewPermissionService("/tmp", nil, obs)
	requests := service.Subscribe(t.Context())

	done := make(chan bool)
	go func() {
		granted, _ := service.Request(t.Context(), CreatePermissionRequest{
			SessionID: "s", ToolCallID: "c1", ToolName: "bash", Action: "execute", Path: "/tmp",
		})
		done <- granted
	}()
	require.True(t, service.Grant((<-requests).Payload))
	require.True(t, <-done)

	require.Equal(t, "shown c1", <-obs.events)
	require.Equal(t, "resolved c1 granted", <-obs.events)
}

func TestPermissionService_InheritAutoApproval(t *testing.T) {
	t.Parallel()

	request := func(service Service, ctx context.Context) (bool, error) {
		return service.Request(ctx, CreatePermissionRequest{
			SessionID: "child", ToolCallID: "c1", ToolName: "view", Action: "read", Path: "/tmp",
		})
	}

	t.Run("child of an auto-approved session is not asked", func(t *testing.T) {
		t.Parallel()
		service := NewPermissionService("/tmp", nil, nil)
		service.AutoApproveSession("parent")
		service.InheritAutoApproval("parent", "child")

		// A prompt would wait for an answer that never comes, so bound it.
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		granted, err := request(service, ctx)
		require.NoError(t, err)
		require.True(t, granted)
	})

	t.Run("child of any other session is still asked", func(t *testing.T) {
		t.Parallel()
		service := NewPermissionService("/tmp", nil, nil)
		service.InheritAutoApproval("parent", "child")
		requests := service.Subscribe(t.Context())

		done := make(chan bool, 1)
		go func() {
			granted, _ := request(service, t.Context())
			done <- granted
		}()
		select {
		case event := <-requests:
			require.Equal(t, "child", event.Payload.SessionID)
			require.True(t, service.Deny(event.Payload))
			require.False(t, <-done)
		case granted := <-done:
			t.Fatalf("answered without asking: granted=%v", granted)
		}
	})
}

// A granted prompt tells the caller, so it can restart the call's clock once
// the wait is over. Requests that never prompt, and denials, do not.
func TestPermissionService_PromptGranted(t *testing.T) {
	t.Parallel()

	ask := func(t *testing.T, service Service, ctx context.Context) <-chan bool {
		done := make(chan bool, 1)
		go func() {
			ok, _ := service.Request(ctx, CreatePermissionRequest{
				SessionID: "s", ToolCallID: "c", ToolName: "bash", Action: "execute", Path: "/tmp",
			})
			done <- ok
		}()
		return done
	}

	t.Run("granted prompt calls back", func(t *testing.T) {
		t.Parallel()
		service := NewPermissionService("/tmp", nil, nil)
		events := service.Subscribe(t.Context())
		var called int
		done := ask(t, service, WithPromptGranted(t.Context(), func() { called++ }))
		service.Grant((<-events).Payload)
		require.True(t, <-done)
		require.Equal(t, 1, called)
	})

	t.Run("denied prompt does not", func(t *testing.T) {
		t.Parallel()
		service := NewPermissionService("/tmp", nil, nil)
		events := service.Subscribe(t.Context())
		var called int
		done := ask(t, service, WithPromptGranted(t.Context(), func() { called++ }))
		service.Deny((<-events).Payload)
		require.False(t, <-done)
		require.Zero(t, called)
	})

	t.Run("no prompt, no callback", func(t *testing.T) {
		t.Parallel()
		service := NewPermissionService("/tmp", []string{"bash"}, nil)
		var called int
		require.True(t, <-ask(t, service, WithPromptGranted(t.Context(), func() { called++ })))
		require.Zero(t, called)
	})
}

// askForCall runs a permission request for toolCallID and delivers the
// answer on the returned channel.
func askForCall(t *testing.T, service Service, ctx context.Context, toolCallID string) <-chan bool {
	t.Helper()
	done := make(chan bool, 1)
	go func() {
		ok, _ := service.Request(ctx, CreatePermissionRequest{
			SessionID: "s", ToolCallID: toolCallID, ToolName: "bash", Action: "execute", Path: "/tmp",
		})
		done <- ok
	}()
	return done
}

// An announced prompt tells the caller, so it can time the wait from the
// prompt. A call waiting behind an earlier prompt is not announced yet, and
// requests that never prompt are not announced at all. A callback reports on
// a channel, not a counter: require.Never checks its condition in a
// goroutine it does not wait for, which the race detector reports against a
// later callback.
func TestPermissionService_PromptShown(t *testing.T) {
	t.Parallel()

	t.Run("announced as it opens, once", func(t *testing.T) {
		t.Parallel()
		service := NewPermissionService("/tmp", nil, nil)
		events := service.Subscribe(t.Context())
		shown := make(chan struct{}, 2)
		done := askForCall(t, service, WithPromptShown(t.Context(), func() { shown <- struct{}{} }), "c1")
		request := (<-events).Payload
		require.Equal(t, 1, len(shown), "before any answer")
		service.Deny(request)
		require.False(t, <-done)
		require.Equal(t, 1, len(shown), "an answer is not a second announcement")
	})

	t.Run("not while it waits behind an earlier prompt", func(t *testing.T) {
		t.Parallel()
		service := NewPermissionService("/tmp", nil, nil)
		events := service.Subscribe(t.Context())
		first := askForCall(t, service, t.Context(), "c1")
		earlier := (<-events).Payload
		shown := make(chan struct{}, 1)
		second := askForCall(t, service, WithPromptShown(t.Context(), func() { shown <- struct{}{} }), "c2")
		select {
		case <-shown:
			t.Fatal("announced while the earlier prompt is still open")
		case <-time.After(50 * time.Millisecond):
		}
		service.Deny(earlier)
		require.False(t, <-first)
		request := (<-events).Payload
		require.Equal(t, "c2", request.ToolCallID)
		select {
		case <-shown:
		case <-time.After(5 * time.Second):
			t.Fatal("never announced once the earlier prompt is gone")
		}
		service.Deny(request)
		require.False(t, <-second)
		select {
		case <-shown:
			t.Fatal("a prompt is not announced twice")
		default:
		}
	})

	t.Run("no prompt, no callback", func(t *testing.T) {
		t.Parallel()
		service := NewPermissionService("/tmp", []string{"bash"}, nil)
		shown := make(chan struct{}, 1)
		require.True(t, <-askForCall(t, service, WithPromptShown(t.Context(), func() { shown <- struct{}{} }), "c1"))
		select {
		case <-shown:
			t.Fatal("a request that never prompts is not announced")
		default:
		}
	})
}

// A call that has to wait for the prompts of earlier calls tells the caller
// before it waits, and before its own prompt is announced, so nothing is
// timed for that wait. A call with nothing ahead of it does not wait, nor
// does one granted without a prompt.
func TestPermissionService_PromptQueued(t *testing.T) {
	t.Parallel()

	t.Run("before it waits behind an earlier prompt", func(t *testing.T) {
		t.Parallel()
		service := NewPermissionService("/tmp", nil, nil)
		events := service.Subscribe(t.Context())
		first := askForCall(t, service, t.Context(), "c1")
		earlier := (<-events).Payload

		queued := make(chan struct{}, 1)
		shown := make(chan struct{}, 1)
		ctx := WithPromptQueued(t.Context(), func() { queued <- struct{}{} })
		ctx = WithPromptShown(ctx, func() { shown <- struct{}{} })
		second := askForCall(t, service, ctx, "c2")

		select {
		case <-queued:
		case <-time.After(5 * time.Second):
			t.Fatal("the second call never reported that it waits")
		}
		select {
		case <-shown:
			t.Fatal("announced while the earlier prompt is still open")
		default:
		}

		service.Deny(earlier)
		require.False(t, <-first)
		request := (<-events).Payload
		require.Equal(t, "c2", request.ToolCallID)
		select {
		case <-shown:
		case <-time.After(5 * time.Second):
			t.Fatal("never announced once the earlier prompt is gone")
		}
		service.Deny(request)
		require.False(t, <-second)
		select {
		case <-queued:
			t.Fatal("a prompt is not a second wait")
		default:
		}
	})

	t.Run("not with nothing ahead of it", func(t *testing.T) {
		t.Parallel()
		service := NewPermissionService("/tmp", nil, nil)
		events := service.Subscribe(t.Context())
		queued := make(chan struct{}, 1)
		done := askForCall(t, service, WithPromptQueued(t.Context(), func() { queued <- struct{}{} }), "c1")
		request := (<-events).Payload
		select {
		case <-queued:
			t.Fatal("a call with nothing ahead of it does not wait")
		default:
		}
		service.Deny(request)
		require.False(t, <-done)
		select {
		case <-queued:
			t.Fatal("reported once its prompt had opened")
		default:
		}
	})

	t.Run("not when granted without a prompt", func(t *testing.T) {
		t.Parallel()
		service := NewPermissionService("/tmp", []string{"bash"}, nil)
		queued := make(chan struct{}, 1)
		require.True(t, <-askForCall(t, service, WithPromptQueued(t.Context(), func() { queued <- struct{}{} }), "c1"))
		select {
		case <-queued:
			t.Fatal("a call that never prompts does not wait")
		default:
		}
	})
}
