package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/backend"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// flushRecorder is a ResponseWriter that records what was flushed, which is
// what a client has received.
type flushRecorder struct {
	*httptest.ResponseRecorder
	flushed string
}

func (w *flushRecorder) Flush() { w.flushed = w.Body.String() }

// TestEventStreamHeartbeat guards against an idle event stream that sends
// nothing, which a client cannot tell from a dead connection.
func TestEventStreamHeartbeat(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		a := app.NewForTest(t.Context())
		defer a.ShutdownForTest()
		srv := &Server{backend: backend.New(t.Context(), nil, "", func() {})}
		srv.installHandler()
		ws := &backend.Workspace{ID: uuid.NewString(), Path: t.TempDir(), App: a}
		backend.InsertWorkspaceForTest(srv.backend, ws)

		ctx, cancel := context.WithCancel(t.Context())
		req := httptest.NewRequestWithContext(ctx, http.MethodGet,
			"/v1/workspaces/"+ws.ID+"/events?client_id="+uuid.NewString(), nil)
		req.Host = "localhost"
		w := &flushRecorder{ResponseRecorder: httptest.NewRecorder()}
		served := make(chan struct{})
		go func() {
			defer close(served)
			srv.Handler().ServeHTTP(w, req)
		}()

		// Clients count on a beat every 15 seconds.
		time.Sleep(50 * time.Second)
		synctest.Wait()
		require.Equal(t, http.StatusOK, w.Code)
		require.Equal(t, strings.Repeat(": ping\n\n", 3), w.flushed)

		cancel()
		<-served
	})
}
