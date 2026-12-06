package model

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// probeWorkspace points the probe at a temporary directory.
type probeWorkspace struct {
	workspace.Workspace
	dir string
}

func (w *probeWorkspace) Config() *config.Config { return &config.Config{} }
func (w *probeWorkspace) WorkingDir() string     { return w.dir }
func (w *probeWorkspace) ListSessions(context.Context) ([]session.Session, error) {
	return nil, nil
}

func TestFirstScreenProbeCmd(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/x\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("# Notes\n"), 0o644))
	t.Setenv("ANTHROPIC_API_KEY", "test-key")

	ui := &UI{com: common.DefaultCommon(&probeWorkspace{dir: dir})}
	msg, ok := ui.firstScreenProbeCmd()().(firstScreenProbeMsg)
	require.True(t, ok)

	require.Equal(t, "go", msg.probe.Language)
	require.Contains(t, msg.probe.ContextFiles, "AGENTS.md")
	require.Equal(t, "ANTHROPIC_API_KEY detected", msg.probe.Provider)
	// A temp directory is not a Git work tree, with or without git on PATH.
	require.True(t, msg.probe.Scratchpad)
}

func TestFirstScreenViewScratchpad(t *testing.T) {
	t.Parallel()

	ui := newPrismTestUI()
	ui.state = uiOnboarding
	ui.height = 34
	ui.firstScreenProbe = firstScreenProbe{Scratchpad: true}

	view := ansi.Strip(ui.firstScreenView(80, 19))
	require.Contains(t, view, "scratchpad · / · no git checkpoints")
	require.Contains(t, view, "c r u s h")
	require.NotContains(t, view, "Less noise. More presence.")
}

func TestFirstScreenViewCompact(t *testing.T) {
	t.Parallel()

	ui := newPrismTestUI()
	ui.state = uiOnboarding
	ui.height = 16

	view := ansi.Strip(ui.firstScreenView(80, 8))
	require.NotContains(t, view, "Less noise. More presence.")
	require.NotContains(t, view, "What shall we build?")
}

func TestFirstScreenQuickStartKeyGate(t *testing.T) {
	t.Parallel()

	ui := newPrismTestUI()
	ui.state = uiOnboarding
	ui.focus = uiFocusEditor
	ui.textarea = textarea.New()
	ui.textarea.SetWidth(60)
	ui.textarea.SetHeight(3)
	ui.attachments = attachments.New(nil, attachments.Keymap{})
	ui.firstScreenProbe = firstScreenProbe{GitStatus: "2 modified"}

	_, _ = ui.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	require.Equal(t, "Review the unstaged diff and explain the changes.", ui.textarea.Value())

	// Once there is text, the single key no longer triggers a quick start.
	ui.textarea.SetValue("custom prompt")
	_, _ = ui.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	require.Equal(t, "custom prompt", ui.textarea.Value())
}
