package permission

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeReviewer answers with one scripted verdict and records every request
// it was asked about.
type fakeReviewer struct {
	verdict Verdict
	err     error
	asked   []PermissionRequest
}

func (r *fakeReviewer) Review(_ context.Context, req PermissionRequest) (Verdict, error) {
	r.asked = append(r.asked, req)
	return r.verdict, r.err
}

// reviewed returns a service in auto mode that asks reviewer about each
// request the user would otherwise see.
func reviewed(reviewer Reviewer) Service {
	service := NewPermissionService("/tmp", nil, nil)
	service.SetPermissionMode(PermissionModeAuto)
	service.SetReviewer(reviewer)
	return service
}

// promptFor asks service for req in the background and returns the prompt
// it shows, with a function that denies the prompt and reports what the
// request was answered.
func promptFor(t *testing.T, service Service, req CreatePermissionRequest) (PermissionRequest, func() bool) {
	t.Helper()
	events := service.Subscribe(t.Context())
	answered := make(chan bool, 1)
	go func() {
		granted, _ := service.Request(t.Context(), req)
		answered <- granted
	}()

	var prompt PermissionRequest
	select {
	case event := <-events:
		prompt = event.Payload
	case <-time.After(5 * time.Second):
		t.Fatal("no prompt was shown")
	}
	return prompt, func() bool {
		service.Deny(prompt)
		return <-answered
	}
}

func TestPermissionService_ReviewApprovesWithoutPrompt(t *testing.T) {
	t.Parallel()

	reviewer := &fakeReviewer{verdict: Verdict{Decision: DecisionApprove}}
	service := reviewed(reviewer)
	notifications := service.SubscribeNotifications(t.Context())

	granted, err := service.Request(t.Context(), CreatePermissionRequest{
		SessionID:   "s1",
		ToolCallID:  "call-1",
		ToolName:    "bash",
		Action:      "execute",
		Description: "run the tests",
		Params:      map[string]string{"command": "go test ./..."},
		Path:        "/tmp",
	})
	require.NoError(t, err)
	assert.True(t, granted, "an approved request runs without a prompt")

	require.Len(t, reviewer.asked, 1)
	assert.Equal(t, "run the tests", reviewer.asked[0].Description)
	assert.Equal(t, map[string]string{"command": "go test ./..."}, reviewer.asked[0].Params)
	assert.Empty(t, service.ActiveRequests(), "nothing is left waiting for the user")

	event := <-notifications
	assert.Equal(t, "call-1", event.Payload.ToolCallID)
	assert.True(t, event.Payload.Granted, "subscribers see the grant")
}

func TestPermissionService_ReviewLeavesRequestsToTheUser(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		verdict Verdict
		err     error
		warning string
	}{
		{
			name:    "a rejected request warns with the reviewer's reason",
			verdict: Verdict{Decision: DecisionReject, Reason: "deletes files outside the project"},
			warning: "deletes files outside the project",
		},
		{
			name:    "an undecided request prompts as usual",
			verdict: Verdict{Decision: DecisionAsk},
		},
		{
			name:    "a failed review prompts as usual",
			verdict: Verdict{Decision: DecisionApprove},
			err:     errors.New("model unavailable"),
			warning: "auto mode could not review this request: model unavailable",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			reviewer := &fakeReviewer{verdict: tt.verdict, err: tt.err}
			service := reviewed(reviewer)

			prompt, deny := promptFor(t, service, CreatePermissionRequest{
				SessionID:   "s1",
				ToolCallID:  "call-1",
				ToolName:    "bash",
				Action:      "execute",
				Description: "remove the documents folder",
				Path:        "/tmp",
			})
			require.Len(t, reviewer.asked, 1, "the reviewer is asked once")
			assert.Equal(t, tt.warning, prompt.Danger)
			assert.False(t, deny())
		})
	}
}

func TestPermissionService_ReviewAsksOnlyWhereTheUserWouldBeAsked(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		// service returns the service to ask; reviewer approves everything.
		service func(reviewer Reviewer) Service
		// arrange runs before the request and returns the context to ask with.
		arrange func(t *testing.T, service Service) context.Context
		req     CreatePermissionRequest
		prompt  bool
	}{
		{
			name:   "a dangerous request",
			req:    CreatePermissionRequest{Danger: "sudo"},
			prompt: true,
		},
		{
			name: "a request in another mode",
			arrange: func(t *testing.T, service Service) context.Context {
				service.SetPermissionMode(PermissionModeNormal)
				return t.Context()
			},
			prompt: true,
		},
		{
			name: "a request in yolo mode",
			arrange: func(t *testing.T, service Service) context.Context {
				service.SetPermissionMode(PermissionModeYolo)
				return t.Context()
			},
		},
		{
			name: "a request with no reviewer",
			arrange: func(t *testing.T, service Service) context.Context {
				service.SetReviewer(nil)
				return t.Context()
			},
			prompt: true,
		},
		{
			name: "an allowed tool",
			service: func(reviewer Reviewer) Service {
				service := NewPermissionService("/tmp", []string{"bash"}, nil)
				service.SetPermissionMode(PermissionModeAuto)
				service.SetReviewer(reviewer)
				return service
			},
		},
		{
			name: "a hook-approved call",
			arrange: func(t *testing.T, service Service) context.Context {
				return WithHookApproval(t.Context(), "call-1")
			},
		},
		{
			name: "a request of an auto-approved session",
			arrange: func(t *testing.T, service Service) context.Context {
				service.AutoApproveSession("s1")
				return t.Context()
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			reviewer := &fakeReviewer{verdict: Verdict{Decision: DecisionApprove}}
			service := reviewed(reviewer)
			if tt.service != nil {
				service = tt.service(reviewer)
			}
			ctx := t.Context()
			if tt.arrange != nil {
				ctx = tt.arrange(t, service)
			}
			req := tt.req
			req.SessionID = "s1"
			req.ToolCallID = "call-1"
			req.ToolName = "bash"
			req.Action = "execute"
			req.Description = "run the tests"
			req.Path = "/tmp"

			if tt.prompt {
				_, deny := promptFor(t, service, req)
				assert.False(t, deny(), "the request waits for the user")
			} else {
				granted, err := service.Request(ctx, req)
				require.NoError(t, err)
				assert.True(t, granted)
			}
			assert.Empty(t, reviewer.asked, "the reviewer is not asked")
		})
	}
}

func TestPermissionService_ReviewAsksOncePerSessionGrant(t *testing.T) {
	t.Parallel()

	reviewer := &fakeReviewer{verdict: Verdict{Decision: DecisionAsk}}
	service := reviewed(reviewer)
	req := CreatePermissionRequest{
		SessionID:  "s1",
		ToolName:   "bash",
		Action:     "execute",
		GrantKey:   "go test",
		ToolCallID: "call-1",
		Path:       "/tmp",
	}

	events := service.Subscribe(t.Context())
	answered := make(chan bool, 1)
	go func() {
		granted, _ := service.Request(t.Context(), req)
		answered <- granted
	}()
	service.GrantPersistent((<-events).Payload)
	require.True(t, <-answered)

	granted, err := service.Request(t.Context(), req)
	require.NoError(t, err)
	assert.True(t, granted, "the session grant still covers the request")
	assert.Len(t, reviewer.asked, 1, "a granted request costs no second review")
}
