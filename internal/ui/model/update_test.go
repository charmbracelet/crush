package model

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/charmbracelet/crush/internal/update"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/stretchr/testify/require"
)

// updateWorkspace serves a config and records the fields the UI writes.
type updateWorkspace struct {
	workspace.Workspace
	cfg    *config.Config
	fields map[string]any
}

func (w *updateWorkspace) Config() *config.Config {
	return w.cfg
}

func (w *updateWorkspace) SetConfigField(_ config.Scope, key string, value any) error {
	w.fields[key] = value
	return nil
}

func newUpdateUI(opts config.Options) (*UI, *updateWorkspace) {
	sty := styles.CharmtonePantera()
	ws := &updateWorkspace{cfg: &config.Config{Options: &opts}, fields: map[string]any{}}
	com := &common.Common{Workspace: ws, Styles: &sty}
	return &UI{
		com:    com,
		dialog: dialog.NewOverlay(),
		state:  uiLanding,
		status: NewStatus(com, nil),
	}, ws
}

var testUpdateInfo = app.UpdateAvailableMsg{
	CurrentVersion: "1.2.2",
	LatestVersion:  "1.2.3",
	Notes:          "## Fixed\n\n- Everything",
}

var testBrew = update.Method{Name: "Homebrew", Steps: [][]string{{"brew", "upgrade", "crush"}}}

func TestHandleUpdateAvailable(t *testing.T) {
	t.Parallel()

	m, _ := newUpdateUI(config.Options{})
	require.NotNil(t, m.handleUpdateAvailable(app.UpdateAvailableMsg{CurrentVersion: "devel", LatestVersion: "1.2.3", IsDevelopment: true}))
	require.Equal(t, "This is a development version of Crush. The latest version is v1.2.3.", m.status.msg.Msg)
	require.Nil(t, m.selfUpdate, "development builds are not updated")

	require.NotNil(t, m.handleUpdateAvailable(app.UpdateAvailableMsg{CurrentVersion: "1.2.3-beta.1", LatestVersion: "1.2.3"}))
	require.Equal(t, "Crush update available: v1.2.3-beta.1 → v1.2.3.", m.status.msg.Msg)
	require.Nil(t, m.selfUpdate, "pre-releases are not updated")

	require.Nil(t, m.handleUpdateAvailable(app.UpdateAvailableMsg{CurrentVersion: "1.2.3", LatestVersion: "1.2.2"}), "never a downgrade")
	require.NotNil(t, m.handleUpdateAvailable(testUpdateInfo), "a release finds out how it updates")
}

func TestHandleUpdateDetectedOffersTheUpdate(t *testing.T) {
	t.Parallel()

	m, _ := newUpdateUI(config.Options{})
	require.Nil(t, m.handleUpdateDetected(updateDetectedMsg{info: testUpdateInfo, method: testBrew}))
	require.True(t, m.dialog.ContainsDialog(dialog.UpdateID))
	st := m.selfUpdate
	require.Equal(t, dialog.UpdateOffered, st.Stage)
	require.Equal(t, "1.2.2", st.Current)
	require.Equal(t, "1.2.3", st.Latest)
	require.Equal(t, "## Fixed\n\n- Everything", st.Notes)
	require.Equal(t, "https://github.com/charmbracelet/crush/releases/tag/v1.2.3", st.URL, "a link to the release even when the event has none")

	// A second report of the same update changes nothing.
	m.dialog.CloseDialog(dialog.UpdateID)
	require.Nil(t, m.handleUpdateAvailable(testUpdateInfo))
	require.Nil(t, m.handleUpdateDetected(updateDetectedMsg{info: testUpdateInfo, method: testBrew}))
	require.False(t, m.dialog.ContainsDialog(dialog.UpdateID))
}

func TestHandleUpdateDetectedWithoutThePopup(t *testing.T) {
	t.Parallel()

	off := false
	for _, tc := range []struct {
		name   string
		opts   config.Options
		setup  func(*UI)
		notice string
	}{
		{
			name: "skipped version",
			opts: config.Options{TUI: &config.TUIOptions{UpdateSkipped: "1.2.3"}},
		},
		{
			name:   "popup turned off",
			opts:   config.Options{TUI: &config.TUIOptions{UpdatePrompt: &off}},
			notice: "Crush update available: v1.2.2 → v1.2.3. Update it from the commands.",
		},
		{
			name:   "another dialog is open",
			setup:  func(m *UI) { m.dialog.OpenDialog(dialog.NewQuit(m.com, 0)) },
			notice: "Crush update available: v1.2.2 → v1.2.3. Update it from the commands.",
		},
		{
			name:   "onboarding",
			setup:  func(m *UI) { m.state = uiOnboarding },
			notice: "Crush update available: v1.2.2 → v1.2.3. Update it from the commands.",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, _ := newUpdateUI(tc.opts)
			if tc.setup != nil {
				tc.setup(m)
			}
			m.handleUpdateDetected(updateDetectedMsg{info: testUpdateInfo, method: testBrew})
			require.False(t, m.dialog.ContainsDialog(dialog.UpdateID))
			require.Equal(t, tc.notice, m.status.msg.Msg)
			require.NotNil(t, m.selfUpdate, "the update stays in the commands")
		})
	}
}

func TestHandleUpdateDetectedAlreadyInstalled(t *testing.T) {
	t.Parallel()

	m, _ := newUpdateUI(config.Options{})
	m.handleUpdateDetected(updateDetectedMsg{info: testUpdateInfo, method: testBrew, installed: true})
	require.Equal(t, dialog.UpdateInstalled, m.selfUpdate.Stage)
	require.False(t, m.dialog.HasDialogs())
	require.Equal(t, "Crush v1.2.3 is installed and runs the next time Crush starts.", m.status.msg.Msg)
}

// isolateUpdateLock keeps the lock that keeps updates apart out of the
// user's cache. Tests that install an update call it, so they cannot run in
// parallel.
func isolateUpdateLock(t *testing.T) {
	t.Helper()
	t.Setenv("CRUSH_CACHE_DIR", t.TempDir())
}

// fakePackageManager is a method whose package manager runs script, and
// whose crush reports version afterwards.
func fakePackageManager(t *testing.T, script, version string) update.Method {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake package manager is a shell script")
	}
	exe := filepath.Join(t.TempDir(), "crush")
	require.NoError(t, os.WriteFile(exe, fmt.Appendf(nil, "#!/bin/sh\necho crush version v%s\n", version), 0o755))
	return update.Method{Name: "fakepm", Steps: [][]string{{"sh", "-c", script}}, Executable: exe}
}

// runQuickCmds runs cmd, and the commands it batches, and returns their
// messages. Unlike runCmd, it leaves a command that takes longer than a
// moment running, such as the tick that clears a status message.
func runQuickCmds(t *testing.T, cmd tea.Cmd) []tea.Msg {
	t.Helper()
	if cmd == nil {
		return nil
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	select {
	case msg := <-done:
		batch, ok := msg.(tea.BatchMsg)
		if !ok {
			return []tea.Msg{msg}
		}
		var msgs []tea.Msg
		for _, cmd := range batch {
			msgs = append(msgs, runQuickCmds(t, cmd)...)
		}
		return msgs
	case <-time.After(300 * time.Millisecond):
		return nil
	}
}

// drainUpdate feeds the reports of a running update to the UI until it
// ends, and returns what the UI did about the end.
func drainUpdate(t *testing.T, m *UI, cmd tea.Cmd) tea.Cmd {
	t.Helper()
	for range 1000 {
		require.NotNil(t, cmd, "the update stopped reporting before it ended")
		switch msg := cmd().(type) {
		case updateProgressMsg:
			cmd = m.handleUpdateProgress(msg)
		case updateDoneMsg:
			return m.handleUpdateDone(msg)
		default:
			t.Fatalf("unexpected message %T", msg)
		}
	}
	t.Fatal("the update did not end")
	return nil
}

func TestAutomaticUpdateInstallsInTheBackground(t *testing.T) {
	isolateUpdateLock(t)

	m, ws := newUpdateUI(config.Options{AutoUpdate: true})
	method := fakePackageManager(t, "echo installing", "1.2.3")
	cmd := m.handleUpdateDetected(updateDetectedMsg{info: testUpdateInfo, method: method, unattended: true})
	require.Equal(t, dialog.UpdateRunning, m.selfUpdate.Stage)
	require.False(t, m.dialog.HasDialogs(), "an automatic update needs no popup")
	require.Equal(t, "Updating Crush to v1.2.3 in the background.", m.status.msg.Msg)
	require.NotNil(t, cmd)

	runQuickCmds(t, drainUpdate(t, m, waitForUpdate(m.updateEvents)))
	require.Equal(t, dialog.UpdateInstalled, m.selfUpdate.Stage)
	require.Equal(t, "Crush v1.2.3 is installed and runs the next time Crush starts.", m.status.msg.Msg)
	require.NotContains(t, ws.fields, "options.tui.release_notes_seen", "the notes of an automatic update were not shown, so the new version offers them")
}

func TestAutomaticUpdateLeavesASkippedVersion(t *testing.T) {
	isolateUpdateLock(t)

	m, _ := newUpdateUI(config.Options{AutoUpdate: true, TUI: &config.TUIOptions{UpdateSkipped: "1.2.3"}})
	method := fakePackageManager(t, "echo installing", "1.2.3")
	require.Nil(t, m.handleUpdateDetected(updateDetectedMsg{info: testUpdateInfo, method: method, unattended: true}))
	require.Nil(t, m.updateEvents, "a skipped version does not install on its own")
	require.NotEqual(t, dialog.UpdateRunning, m.selfUpdate.Stage)
	require.False(t, m.dialog.HasDialogs())
	require.Empty(t, m.status.msg.Msg)
	require.NotNil(t, m.selfUpdate, "Update Crush in the commands still offers it")
}

func TestUpdateFromTheDialog(t *testing.T) {
	isolateUpdateLock(t)

	m, ws := newUpdateUI(config.Options{})
	method := fakePackageManager(t, "echo installing", "1.2.3")
	m.handleUpdateDetected(updateDetectedMsg{info: testUpdateInfo, method: method})
	require.True(t, m.dialog.ContainsDialog(dialog.UpdateID))

	require.NotNil(t, m.handleDialogAction(dialog.ActionStartUpdate{}))
	require.Equal(t, dialog.UpdateRunning, m.selfUpdate.Stage)
	require.True(t, m.updateTicking, "the spinner turns while it installs")
	require.Nil(t, m.startUpdate(), "an update that runs is not started twice")

	runQuickCmds(t, drainUpdate(t, m, waitForUpdate(m.updateEvents)))
	require.Equal(t, dialog.UpdateInstalled, m.selfUpdate.Stage)
	require.True(t, m.dialog.ContainsDialog(dialog.UpdateID), "the dialog stays open on the restart button")
	require.Empty(t, m.status.msg.Msg, "the open dialog says it is installed")
	require.Equal(t, "1.2.3", ws.fields["options.tui.release_notes_seen"], "the notes were on screen while it installed, so the new version need not offer them")
}

func TestUpdateFailure(t *testing.T) {
	isolateUpdateLock(t)

	m, _ := newUpdateUI(config.Options{})
	method := fakePackageManager(t, "echo 'Error: no bottle' >&2; exit 1", "1.2.2")
	m.handleUpdateDetected(updateDetectedMsg{info: testUpdateInfo, method: method})
	m.handleDialogAction(dialog.ActionStartUpdate{})
	drainUpdate(t, m, waitForUpdate(m.updateEvents))
	require.Equal(t, dialog.UpdateFailed, m.selfUpdate.Stage)
	require.ErrorContains(t, m.selfUpdate.Err, "Error: no bottle")

	// With the dialog closed, the status bar reports it.
	m.dialog.CloseDialog(dialog.UpdateID)
	m.handleDialogAction(dialog.ActionStartUpdate{})
	cmd := drainUpdate(t, m, waitForUpdate(m.updateEvents))
	require.Equal(t, dialog.UpdateFailed, m.selfUpdate.Stage)
	require.NotNil(t, cmd)
	report, ok := cmd().(util.InfoMsg)
	require.True(t, ok)
	require.Equal(t, util.InfoTypeError, report.Type)
	require.Contains(t, report.Msg, "could not update Crush: sh -c")
}

func TestUpdateThatDidNotInstall(t *testing.T) {
	isolateUpdateLock(t)

	// The package manager succeeds without the new version, as Homebrew
	// does before its tap has the release.
	m, _ := newUpdateUI(config.Options{})
	m.handleUpdateDetected(updateDetectedMsg{info: testUpdateInfo, method: fakePackageManager(t, "true", "1.2.2")})
	m.handleDialogAction(dialog.ActionStartUpdate{})
	drainUpdate(t, m, waitForUpdate(m.updateEvents))
	require.Equal(t, dialog.UpdateFailed, m.selfUpdate.Stage)
	require.EqualError(t, m.selfUpdate.Err, "fakepm finished, but Crush is still v1.2.2. The new version may not be available with fakepm yet")
}

func TestUpdateWithAdministratorRights(t *testing.T) {
	t.Parallel()

	m, _ := newUpdateUI(config.Options{})
	method := testBrew
	method.Root = true
	m.handleUpdateDetected(updateDetectedMsg{info: testUpdateInfo, method: method})
	require.NotNil(t, m.startUpdate())
	require.Equal(t, "Checking for administrator rights", m.selfUpdate.Progress.Status)

	// sudo needs the password, so it gets the terminal to ask for it.
	require.NotNil(t, m.handleUpdateSudo(updateSudoMsg{}))
	require.Equal(t, "Waiting for your password in the terminal", m.selfUpdate.Progress.Status)

	// Without the password there is no update.
	m.handleUpdateLogin(updateLoginMsg{err: errors.New("exit status 1")})
	require.Equal(t, dialog.UpdateFailed, m.selfUpdate.Stage)
	require.ErrorContains(t, m.selfUpdate.Err, "needs administrator rights")

	// A sudo that asks every time gets the whole update in the terminal.
	m.selfUpdate.Stage = dialog.UpdateRunning
	require.NotNil(t, m.handleUpdateSudo(updateSudoMsg{afterLogin: true}))
}

func TestUpdateInteractive(t *testing.T) {
	t.Parallel()

	m, _ := newUpdateUI(config.Options{})
	method := update.Method{Name: "yay", Interactive: true, Steps: [][]string{{"yay", "-S", "crush-bin"}}}
	m.handleUpdateDetected(updateDetectedMsg{info: testUpdateInfo, method: method})
	require.NotNil(t, m.startUpdate())
	require.Equal(t, "yay is running in the terminal", m.selfUpdate.Progress.Status)
}

func TestTerminalUpdate(t *testing.T) {
	isolateUpdateLock(t)

	var out bytes.Buffer
	tu := &terminalUpdate{method: fakePackageManager(t, "echo installing", "1.2.3"), version: "1.2.3"}
	tu.SetStdin(strings.NewReader(""))
	tu.SetStdout(&out)
	tu.SetStderr(&out)
	require.NoError(t, tu.Run())
	require.Contains(t, out.String(), "Updating Crush to v1.2.3 with fakepm.")
	require.Contains(t, out.String(), "installing")
	require.NotContains(t, out.String(), "Press enter")

	// A failure stays on screen until the user has read it.
	out.Reset()
	// A file, like the terminal Crush hands over: the package manager gets
	// it directly instead of a copy of what is typed.
	stdin, enter, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = stdin.Close(); _ = enter.Close() })
	tu = &terminalUpdate{method: fakePackageManager(t, "exit 1", "1.2.2"), version: "1.2.3"}
	tu.SetStdin(stdin)
	tu.SetStdout(&out)
	tu.SetStderr(&out)
	done := make(chan error, 1)
	go func() { done <- tu.Run() }()
	select {
	case <-done:
		t.Fatal("it went back to Crush before enter was pressed")
	case <-time.After(100 * time.Millisecond):
	}
	_, err = enter.Write([]byte("\n"))
	require.NoError(t, err)
	require.Error(t, <-done)
	require.Contains(t, out.String(), "Press enter to go back to Crush.")
}

func TestSkipUpdate(t *testing.T) {
	t.Parallel()

	m, ws := newUpdateUI(config.Options{})
	m.handleUpdateDetected(updateDetectedMsg{info: testUpdateInfo, method: testBrew})
	cmd := m.handleDialogAction(dialog.ActionSkipUpdate{Version: "1.2.3"})
	require.False(t, m.dialog.ContainsDialog(dialog.UpdateID))
	runQuickCmds(t, cmd)
	require.Equal(t, "1.2.3", ws.fields["options.tui.update_skipped"])
}

func TestRestartForUpdate(t *testing.T) {
	t.Parallel()

	m, _ := newUpdateUI(config.Options{})
	m.agentBusyCache.val = true
	require.NotNil(t, m.restartForUpdate())
	require.False(t, m.RestartRequested(), "a restart would cut the agent off")

	m.agentBusyCache.val = false
	cmd := m.handleDialogAction(dialog.ActionRestart{})
	require.True(t, m.RestartRequested())
	require.True(t, m.quitting)
	require.NotNil(t, cmd)
}

// TestLendTerminal verifies that the terminal counts as lent while a
// command has it, and for a moment after, so Crush leaves a Ctrl+C there
// to the command.
func TestLendTerminal(t *testing.T) {
	// Not parallel: the terminal is the whole process's.
	old := lentGrace
	t.Cleanup(func() { lentGrace = old })

	lentGrace = 0
	var during bool
	require.NoError(t, lendTerminal(func() error {
		during = TerminalLent()
		return nil
	}))
	require.True(t, during, "the terminal is lent while the command runs")
	require.False(t, TerminalLent(), "and given back once it is done")

	lentGrace = time.Minute
	require.NoError(t, lendTerminal(func() error { return nil }))
	require.True(t, TerminalLent(), "a Ctrl+C read just after is still the command's")
}
