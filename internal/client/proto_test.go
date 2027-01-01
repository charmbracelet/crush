package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/client/clienttest"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/stretchr/testify/require"
)

func TestSendEventAfterContextCancelIsIdempotent(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	events := make(chan any, 1)
	require.False(t, sendEvent(ctx, events, "one"))
	require.False(t, sendEvent(ctx, events, "two"))

	select {
	case ev := <-events:
		require.Failf(t, "unexpected event", "event: %v", ev)
	default:
	}
}

func TestSubscribeEventsContextCancelClosesEvents(t *testing.T) {
	t.Parallel()

	payload := marshalSSEPayload(t)
	firstEventSent := make(chan struct{})
	writeSecondEvent := make(chan struct{})

	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, ok := w.(http.Flusher)
		require.True(t, ok)

		_, err := fmt.Fprintf(w, "data: %s\n\n", payload)
		require.NoError(t, err)
		flusher.Flush()
		close(firstEventSent)

		select {
		case <-writeSecondEvent:
		case <-time.After(5 * time.Second):
			return
		}
		_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
		flusher.Flush()
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	c := captureClient(t, srv)
	events, err := c.SubscribeEvents(ctx, "ws1")
	require.NoError(t, err)

	select {
	case <-firstEventSent:
	case <-time.After(5 * time.Second):
		require.Fail(t, "timed out waiting for server event")
	}

	select {
	case <-events:
	case <-time.After(5 * time.Second):
		require.Fail(t, "timed out waiting for first event")
	}

	cancel()
	close(writeSecondEvent)

	select {
	case _, ok := <-events:
		require.False(t, ok)
	case <-time.After(5 * time.Second):
		require.Fail(t, "timed out waiting for event channel close")
	}
}

// TestSubscribeEventsAbortedStreamClosesEvents covers a server that dies
// mid-stream: the body fails with an unexpected EOF rather than a clean
// end, and the events channel must still close so the caller reconnects.
// It used to retry reading the dead body every 2s forever.
func TestSubscribeEventsAbortedStreamClosesEvents(t *testing.T) {
	t.Parallel()

	payload := marshalSSEPayload(t)
	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
		w.(http.Flusher).Flush()
		// Close the connection without the final chunk.
		panic(http.ErrAbortHandler)
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := captureClient(t, srv).SubscribeEvents(ctx, "ws1")
	require.NoError(t, err)

	select {
	case _, ok := <-events:
		require.True(t, ok, "the event written before the abort must arrive")
	case <-time.After(5 * time.Second):
		require.Fail(t, "timed out waiting for the first event")
	}
	select {
	case _, ok := <-events:
		require.False(t, ok, "no event follows the abort")
	case <-time.After(5 * time.Second):
		require.Fail(t, "the events channel stayed open after the stream died")
	}
}

// TestSubscribeEventsSkipsHeartbeats covers the comment lines the server
// sends every few seconds: they are neither events nor worth a warning.
func TestSubscribeEventsSkipsHeartbeats(t *testing.T) {
	var logs strings.Builder
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	payload := marshalSSEPayload(t)
	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, ": ping\n\ndata: %s\n\n: ping\n\n", payload)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	events, err := captureClient(t, srv).SubscribeEvents(ctx, "ws1")
	require.NoError(t, err)

	received := 0
	for range events {
		received++
	}
	require.Equal(t, 1, received)
	require.Empty(t, logs.String())
}

func TestSendMessageAcceptsStatusAccepted(t *testing.T) {
	t.Parallel()

	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	c := captureClient(t, srv)
	require.NoError(t, c.SendMessage(context.Background(), "ws1", "sess1", "", "hello"))
}

func TestSendMessageDropsClientSuppliedChannel(t *testing.T) {
	t.Parallel()

	// A client must not be able to mark its own turn as
	// channel-originated: the wire type has no channel field, so a
	// body that sends one is silently ignored by JSON decoding and
	// the run dispatches without a channel binding.
	var body []byte
	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		body, err = io.ReadAll(r.Body)
		require.NoError(t, err)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	c := captureClient(t, srv)
	require.NoError(t, c.SendMessage(context.Background(), "ws1", "sess1", "", "hello"))
	require.NotContains(t, string(body), "channel")
}

func TestSendMessageAcceptsStatusOK(t *testing.T) {
	t.Parallel()

	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := captureClient(t, srv)
	require.NoError(t, c.SendMessage(context.Background(), "ws1", "sess1", "", "hello"))
}

func TestSendMessageDecodesErrorBody(t *testing.T) {
	t.Parallel()

	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(proto.Error{Message: "session id is required"})
	}))
	defer srv.Close()

	c := captureClient(t, srv)
	err := c.SendMessage(context.Background(), "ws1", "", "", "hello")
	require.Error(t, err)
	require.Contains(t, err.Error(), "status code 400")
	require.Contains(t, err.Error(), "session id is required")
}

func TestSendMessageFallsBackOnMalformedErrorBody(t *testing.T) {
	t.Parallel()

	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("not json"))
	}))
	defer srv.Close()

	c := captureClient(t, srv)
	err := c.SendMessage(context.Background(), "ws1", "sess1", "", "hello")
	require.Error(t, err)
	require.Contains(t, err.Error(), "status code 500")
	require.NotContains(t, err.Error(), "not json")
}

func TestSendMessageFallsBackOnEmptyErrorBody(t *testing.T) {
	t.Parallel()

	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	c := captureClient(t, srv)
	err := c.SendMessage(context.Background(), "ws1", "sess1", "", "hello")
	require.Error(t, err)
	require.Contains(t, err.Error(), "status code 500")
}

func TestSetMainAgentSendsAgentID(t *testing.T) {
	t.Parallel()

	var gotPath string
	var got proto.AgentSetMainRequest
	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		require.NoError(t, json.NewDecoder(r.Body).Decode(&got))
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := captureClient(t, srv)
	require.NoError(t, c.SetMainAgent(context.Background(), "ws1", "plan"))

	require.Equal(t, "/v1/workspaces/ws1/agent/main", gotPath)
	require.Equal(t, "plan", got.AgentID)
}

func TestSetMainAgentPropagatesServerError(t *testing.T) {
	t.Parallel()

	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	c := captureClient(t, srv)
	err := c.SetMainAgent(context.Background(), "ws1", "plan")
	require.Error(t, err)
}

func marshalSSEPayload(t *testing.T) []byte {
	t.Helper()

	eventPayload, err := json.Marshal(pubsub.Event[proto.AgentEvent]{
		Type: pubsub.CreatedEvent,
		Payload: proto.AgentEvent{
			Type: proto.AgentEventTypeResponse,
		},
	})
	require.NoError(t, err)

	payload, err := json.Marshal(pubsub.Payload{
		Type:    pubsub.PayloadTypeAgentEvent,
		Payload: eventPayload,
	})
	require.NoError(t, err)
	return payload
}

func TestSendHiddenContinuation(t *testing.T) {
	t.Parallel()
	requests := make(chan proto.AgentMessage, 1)
	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg proto.AgentMessage
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		requests <- msg
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	c := captureClient(t, srv)
	require.NoError(t, c.SendMessage(message.WithHiddenUserMessage(t.Context()), "ws1", "sess1", "", "Implement the plan."))
	msg := <-requests
	require.True(t, msg.HiddenUserMessage)
	require.Equal(t, "Implement the plan.", msg.Prompt)
}

func TestSubscribeEventsDecodesPromptQueue(t *testing.T) {
	t.Parallel()

	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, `data: {"type":"prompt_queue_changed","payload":{"type":"updated",`+
			`"payload":{"session_id":"s1","count":2,"prompts":["first"]}}}`+"\n\n")
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	events, err := captureClient(t, srv).SubscribeEvents(ctx, "ws1")
	require.NoError(t, err)
	require.Equal(t, pubsub.Event[proto.PromptQueue]{
		Type:    pubsub.UpdatedEvent,
		Payload: proto.PromptQueue{SessionID: "s1", Count: 2, Prompts: []string{"first"}},
	}, <-events)
}

func TestDecodeEventPayloadTerminal(t *testing.T) {
	t.Parallel()

	ev, ok := decodeEventPayload(pubsub.Payload{
		Type:    pubsub.PayloadTypeTerminal,
		Payload: []byte(`{"type":"deleted","payload":{"id":"001","session_id":"s1","exited":true,"exit_code":137}}`),
	})
	require.True(t, ok)
	require.Equal(t, pubsub.Event[proto.Terminal]{
		Type:    pubsub.DeletedEvent,
		Payload: proto.Terminal{ID: "001", SessionID: "s1", Exited: true, ExitCode: 137},
	}, ev)
}

func TestQueuedPromptsFromNewAndOldServers(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		path, body string
		want       []message.QueuedPrompt
	}{
		"new": {"details", `[{"text":"hi","attachments":[{"name":"a.txt","mime_type":"text/plain"}]}]`, []message.QueuedPrompt{
			{Text: "hi", Attachments: []message.QueuedAttachment{{Name: "a.txt", MimeType: "text/plain"}}},
		}},
		"old": {"list", `["hi"]`, []message.QueuedPrompt{{Text: "hi"}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !strings.HasSuffix(r.URL.Path, "/prompts/"+tt.path) {
					http.NotFound(w, r)
					return
				}
				_, _ = fmt.Fprint(w, tt.body)
			}))
			t.Cleanup(srv.Close)
			got, err := captureClient(t, srv).GetAgentSessionQueuedPromptsList(t.Context(), "ws", "s1")
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}
