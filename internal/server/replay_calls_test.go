package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/backend"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/terminal"
)

// A client that comes back is asked to run only the calls the agent still
// waits for: one given up on meanwhile would write a file or run a command
// long after the turn it belonged to.
func TestWriteSequencedSkipsAbandonedCalls(t *testing.T) {
	t.Parallel()

	term := terminal.NewService()
	b := backend.New(t.Context(), nil, "", nil)
	ws := &backend.Workspace{ID: "ws", App: &app.App{Terminal: term}}
	backend.InsertWorkspaceForTest(b, ws)
	c := &controllerV1{backend: b}
	delivered := func(ev any) bool {
		enc, ok := encodeEvent(ev)
		require.True(t, ok)
		rec := httptest.NewRecorder()
		require.NoError(t, c.writeSequenced(rec, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil), http.NewResponseController(rec), ws.ID, "client-a",
			backend.SequencedEvent{ID: "e-1", Seq: 1, EncodedEvent: enc}))
		return rec.Body.Len() > 0
	}

	term.SetRouter(func(string, string) (string, error) { return "client-a", nil })
	calls := term.SubscribeCalls(t.Context())
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _, _ = term.Exec(ctx, terminal.Call{SessionID: "s", Op: "start"})
	}()
	call := <-calls
	require.True(t, delivered(call))
	cancel()
	<-done
	require.False(t, delivered(call))
	require.True(t, delivered(<-calls), "the cancel still goes out")

	write := proto.HostCall{ID: "gone", ClientID: "client-a", Op: "write"}
	require.False(t, delivered(pubsub.Event[proto.HostCall]{Payload: write}))
	write.Op = proto.HostCallCancel
	require.True(t, delivered(pubsub.Event[proto.HostCall]{Payload: write}))
}
