package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/backend"
	"github.com/charmbracelet/crush/internal/db"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// nopMessageQuerier is a [db.Querier] that accepts every message write, so a
// real [message.Service] can run its debounce, flush and publish logic
// without a database.
type nopMessageQuerier struct {
	db.Querier
}

func (nopMessageQuerier) UpdateMessage(context.Context, db.UpdateMessageParams) error {
	return nil
}

// orderingCoordinator drives a run the way sessionAgent.Run does: it
// streams assistant updates through a real message service, finishes the
// message, flushes, and only then publishes RunComplete on the run
// completion broker. The two go through separate brokers and separate
// fan-in goroutines before they reach the SSE stream.
type orderingCoordinator struct {
	*scriptedCoordinator
	msgs message.Service
}

const orderingFinalText = "final answer"

func (c *orderingCoordinator) RunAccepted(ctx context.Context, _ *agent.AcceptedRun, sessionID, prompt string, attachments ...message.Attachment) (*fantasy.AgentResult, error) {
	return c.Run(ctx, sessionID, prompt, attachments...)
}

func (c *orderingCoordinator) Run(ctx context.Context, sessionID, _ string, _ ...message.Attachment) (*fantasy.AgentResult, error) {
	id := "a-" + agent.RunIDFromContext(ctx)
	msg := message.Message{ID: id, SessionID: sessionID, Role: message.Assistant}
	for i := range 20 {
		msg.Parts = []message.ContentPart{message.TextContent{Text: fmt.Sprintf("delta %d", i)}}
		if err := c.msgs.Update(ctx, msg); err != nil {
			return nil, err
		}
	}
	msg.Parts = []message.ContentPart{
		message.TextContent{Text: orderingFinalText},
		message.Finish{Reason: message.FinishReasonEndTurn, Time: time.Now().Unix()},
	}
	if err := c.msgs.Update(ctx, msg); err != nil {
		return nil, err
	}
	if err := c.msgs.FlushAll(ctx); err != nil {
		return nil, err
	}
	c.app.RunCompletions().PublishMustDeliver(ctx, pubsub.UpdatedEvent, notify.RunComplete{
		SessionID: sessionID,
		RunID:     agent.RunIDFromContext(ctx),
		MessageID: id,
		Text:      orderingFinalText,
	})
	agent.MarkRunCompletePublished(ctx)
	return nil, nil
}

// postAgentRun posts a prompt carrying runID to POST /v1/workspaces/{id}/agent
// and returns the status code.
func (h *agentE2EHarness) postAgentRun(t *testing.T, ctx context.Context, sessionID, runID string) int {
	t.Helper()
	body, err := json.Marshal(proto.AgentMessage{SessionID: sessionID, RunID: runID, Prompt: "hi"})
	require.NoError(t, err)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		h.httpSrv.URL+"/v1/workspaces/"+h.workspace.ID+"/agent", bytes.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := h.httpSrv.Client().Do(req)
	require.NoError(t, err)
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp.StatusCode
}

// newOrderingHarness is like [newAgentE2EHarness], but its app carries a real
// message service and runs [orderingCoordinator].
func newOrderingHarness(t *testing.T) *agentE2EHarness {
	t.Helper()

	h := &e2eHarness{}
	appCtx, cancel := context.WithCancel(context.Background())
	msgs := message.NewService(nopMessageQuerier{})
	a := app.NewForTestWithMessages(appCtx, msgs)
	coord := newScriptedCoordinator(a)
	a.AgentCoordinator = &orderingCoordinator{scriptedCoordinator: coord, msgs: msgs}
	t.Cleanup(func() {
		cancel()
		a.ShutdownForTest()
	})

	h.installServer(t)
	ws := &backend.Workspace{
		ID:   uuid.New().String(),
		Path: t.TempDir(),
		App:  a,
	}
	backend.SetWorkspaceShutdownFnForTest(ws, func() {})
	backend.InsertWorkspaceForTest(h.backend, ws)
	h.workspace = ws
	h.app = a
	return &agentE2EHarness{e2eHarness: h, coord: coord}
}

// TestE2E_RunCompleteFollowsFinalMessageUpdate pins the ordering clients
// rely on: every message event for a run's reply, in particular the final
// one carrying the finish part, reaches the SSE stream before the run's
// run_complete event.
func TestE2E_RunCompleteFollowsFinalMessageUpdate(t *testing.T) {
	t.Parallel()
	h := newOrderingHarness(t)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)

	evc, cancelSSE := h.subscribeSSE(t, ctx, h.workspace.ID, uuid.New().String())
	t.Cleanup(cancelSSE)
	h.waitForAttached(t, 1)

	const runID = "run-order"
	require.Equal(t, http.StatusAccepted, h.postAgentRun(t, ctx, "s-order", runID))

	var (
		sawFinal  bool
		sawRunEnd bool
	)
	timeout := time.After(5 * time.Second)
	for !sawRunEnd {
		select {
		case ev, ok := <-evc:
			require.True(t, ok, "SSE stream closed before run_complete")
			switch e := ev.(type) {
			case pubsub.Event[proto.Message]:
				if e.Payload.ID != "a-"+runID {
					continue
				}
				if _, done := finishReason(e.Payload); done {
					sawFinal = true
				}
			case pubsub.Event[proto.RunComplete]:
				if e.Payload.RunID != runID {
					continue
				}
				sawRunEnd = true
				require.True(t, sawFinal,
					"run_complete arrived before the final message update")
			}
		case <-timeout:
			t.Fatal("timed out waiting for run_complete")
		}
	}

	// Nothing for the reply may trail run_complete either.
	tail := time.After(25 * time.Millisecond)
	for {
		select {
		case ev := <-evc:
			if e, ok := ev.(pubsub.Event[proto.Message]); ok {
				require.NotEqual(t, "a-"+runID, e.Payload.ID,
					"message event arrived after run_complete")
			}
		case <-tail:
			return
		}
	}
}
