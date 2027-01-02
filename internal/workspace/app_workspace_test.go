package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/lsp/lsptest"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) { lsptest.Main(m) }

// A stopped server stays listed, but its old diagnostics must not count.
func TestAppWorkspace_LSPGetDiagnosticCountsAfterStop(t *testing.T) {
	t.Parallel()

	for name, stop := range map[string]func(*lsp.Manager, context.Context){
		"StopAll": (*lsp.Manager).StopAll,
		"KillAll": (*lsp.Manager).KillAll,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			path := filepath.Join(dir, "main.go")
			require.NoError(t, os.WriteFile(path, []byte("package main\n"), 0o644))
			autoLSP := false
			store := config.NewTestStoreAt(dir, &config.Config{
				LSP:     config.LSPs{"fake": lsptest.Config(t, "go")},
				Options: &config.Options{AutoLSP: &autoLSP},
			})
			manager := lsp.NewManager(store)
			t.Cleanup(func() { manager.KillAll(context.Background()) })
			w := NewAppWorkspace(&app.App{LSPManager: manager}, store)

			manager.Start(t.Context(), path)
			client, ok := manager.Clients().Get("fake")
			require.True(t, ok)
			require.NoError(t, client.OpenFile(t.Context(), path))
			require.Eventually(t, func() bool {
				return w.LSPGetDiagnosticCounts("fake") == lsp.DiagnosticCounts{Error: 1}
			}, 5*time.Second, 10*time.Millisecond)

			stop(manager, t.Context())

			require.Equal(t, lsp.StateStopped, w.LSPGetStates()["fake"].State)
			require.Zero(t, w.LSPGetDiagnosticCounts("fake"))
		})
	}
}

func TestAppWorkspace_PendingQuestions(t *testing.T) {
	t.Parallel()

	questions := question.NewService()
	w := NewAppWorkspace(&app.App{Questions: questions}, nil)
	asked := questions.Subscribe(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = questions.Ask(t.Context(), question.Request{
			ID: "b1", SessionID: "s1",
			Questions: []question.Question{{ID: "q", Type: question.TypeYesNo, Text: "Proceed?"}},
		})
	}()
	<-asked

	ids, err := w.PendingQuestions(t.Context())
	require.NoError(t, err)
	require.Equal(t, []string{"b1"}, ids)

	require.True(t, w.QuestionCancel("b1"))
	<-done
	ids, err = w.PendingQuestions(t.Context())
	require.NoError(t, err)
	require.Empty(t, ids)
}
