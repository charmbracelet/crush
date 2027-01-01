package backend

import (
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/charmbracelet/crush/internal/agent/agenttest"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/hooks"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/stretchr/testify/require"
)

// Shutdown waits for a run as long as it takes, so the run's Interrupt must
// fire during that wait: the server may be killed before it is over.
func TestWorkspaceShutdown_InterruptsBusyRun(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "hooks.log")
		runner := agenttest.LogHooks(t, logPath, hooks.EventTurnStart, hooks.EventInterrupt, hooks.EventTurnEnd)
		coord := agenttest.NewSlowUnwind(t, runner, time.Minute)
		b, _ := newTestBackend(t)
		ws := insertRunCompleteWorkspace(t, b, t.Context(), coord)
		ws.LSPManager = lsp.NewManager(config.NewTestStore(&config.Config{}))
		require.NoError(t, b.SendMessage(ws.ID, proto.AgentMessage{SessionID: coord.SessionID, Prompt: "hi"}))
		synctest.Wait()

		done := make(chan struct{})
		go func() {
			defer close(done)
			ws.Shutdown()
		}()
		t.Cleanup(func() { <-done })
		time.Sleep(30 * time.Second)
		select {
		case <-done:
			t.Error("Shutdown did not wait for the run")
		default:
		}
		log, err := os.ReadFile(logPath)
		require.NoError(t, err)
		require.Equal(t, "TurnStart\nInterrupt\n", string(log))

		<-done
		log, err = os.ReadFile(logPath)
		require.NoError(t, err)
		require.Equal(t, "TurnStart\nInterrupt\n", string(log), "neither the run nor App.Shutdown fires it again")
	})
}
