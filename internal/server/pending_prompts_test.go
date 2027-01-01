package server

import (
	"context"
	"net/url"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// TestE2E_PendingPromptsReplayedOnAttach checks which clients are sent a
// permission request and a question that came up before they connected: those
// that would have been sent them then, such as a phone that slept, once, and
// not the ones that view another session.
func TestE2E_PendingPromptsReplayedOnAttach(t *testing.T) {
	t.Parallel()
	h := newE2EHarness(t)

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	go func() {
		_, _ = h.app.Permissions.Request(ctx, permission.CreatePermissionRequest{
			SessionID: "asking", ToolCallID: "permission", ToolName: "view", Action: "read", Path: h.workspace.Path,
		})
	}()
	go func() {
		_, _ = h.app.Questions.Ask(ctx, question.Request{
			ID: "question", SessionID: "asking",
			Questions: []question.Question{{ID: "q", Type: question.TypeYesNo, Text: "Proceed?"}},
		})
	}()
	require.Eventually(t, func() bool {
		return len(h.app.Permissions.ActiveRequests()) == 1 && len(h.app.Questions.Pending()) == 1
	}, 10*time.Second, 5*time.Millisecond)

	both, none := map[string]int{"permission": 1, "question": 1}, map[string]int{}
	for name, tc := range map[string]struct {
		reported *string // Session reported before the stream dropped.
		named    *string // Session named on connecting.
		want     map[string]int
	}{
		"never said what it views":      {want: both},
		"names their session":           {named: new("asking"), want: both},
		"names another session":         {named: new("other"), want: none},
		"names no session":              {named: new(""), want: none},
		"reconnects to their session":   {reported: new("asking"), want: both},
		"reconnects to another session": {reported: new("other"), want: none},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			clientID := uuid.New().String()
			if tc.reported != nil {
				require.NoError(t, h.backend.AttachClient(h.workspace.ID, clientID))
				t.Cleanup(func() { h.backend.DetachClient(h.workspace.ID, clientID) })
				require.NoError(t, h.backend.SetCurrentSessionOnAttach(h.workspace.ID, clientID, *tc.reported))
			}
			evc, cancelStream := h.subscribeSSE(t, t.Context(), h.workspace.ID, clientID, func(q url.Values) {
				if tc.named != nil {
					q.Set("session_id", *tc.named)
				}
			})
			t.Cleanup(cancelStream)
			// Whatever connecting brought arrives ahead of this.
			h.app.SendEvent(pubsub.Event[notify.RunComplete]{Payload: notify.RunComplete{RunID: clientID}})

			got := map[string]int{}
			for {
				select {
				case ev := <-evc:
					switch ev := ev.(type) {
					case pubsub.Event[proto.PermissionRequest]:
						got[ev.Payload.ToolCallID]++
					case pubsub.Event[proto.QuestionRequest]:
						got[ev.Payload.ID]++
					case pubsub.Event[proto.RunComplete]:
						if ev.Payload.RunID == clientID {
							require.Equal(t, tc.want, got)
							return
						}
					}
				case <-time.After(10 * time.Second):
					require.FailNow(t, "timed out waiting for the stream's events")
				}
			}
		})
	}
}
