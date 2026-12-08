package model

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync/atomic"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/charmbracelet/crush/internal/update"
	"github.com/charmbracelet/crush/internal/workspace"
)

// updateDetectedMsg says how this Crush updates to a newer release. It is
// worked out off the UI thread, since it can ask package managers.
type updateDetectedMsg struct {
	info   app.UpdateAvailableMsg
	method update.Method
	// installed is true when the new version is already on disk, put there
	// by another Crush or by hand, and only a restart is missing.
	installed bool
	// unattended is true when the update can install without the user,
	// which automatic updates need.
	unattended bool
}

// updateProgressMsg reports how a running update is going.
type updateProgressMsg struct{ progress update.Progress }

// updateDoneMsg reports how an update ended.
type updateDoneMsg struct{ err error }

// updateSudoMsg reports whether sudo runs without asking for a password.
type updateSudoMsg struct {
	ready bool
	// afterLogin is true when the user just gave their password.
	afterLogin bool
}

// updateLoginMsg reports how asking for the password in the terminal went.
type updateLoginMsg struct{ err error }

// updateTickMsg animates the update dialog while an update runs.
type updateTickMsg struct{}

// handleUpdateAvailable decides what to do about a newer release of Crush.
// Development builds and pre-releases are only told about it; releases
// find out how they update, then offer or install the update.
func (m *UI) handleUpdateAvailable(msg app.UpdateAvailableMsg) tea.Cmd {
	current := strings.TrimPrefix(msg.CurrentVersion, "v")
	latest := strings.TrimPrefix(msg.LatestVersion, "v")
	if !update.IsStable(current) {
		text := fmt.Sprintf("Crush update available: v%s → v%s.", current, latest)
		if msg.IsDevelopment {
			text = fmt.Sprintf("This is a development version of Crush. The latest version is v%s.", latest)
		}
		return m.updateNotice(text)
	}
	if m.selfUpdate != nil || !update.Newer(latest, current) {
		return nil
	}
	return detectUpdate(msg, m.com.Config().Options.AutoUpdate)
}

// detectUpdate finds out how this Crush updates.
func detectUpdate(info app.UpdateAvailableMsg, auto bool) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		msg := updateDetectedMsg{info: info, method: update.DetectMethod(ctx)}
		if v, err := update.InstalledVersion(ctx, msg.method.Target()); err == nil {
			msg.installed = !update.Newer(info.LatestVersion, v)
		}
		// Only automatic updates check sudo up front: the check is not
		// worth a fingerprint reader lighting up for a popup.
		if auto && !msg.installed {
			msg.unattended = msg.method.Unattended(msg.method.Root && update.SudoReady(ctx))
		}
		return msg
	}
}

// handleUpdateDetected offers the update, or installs it right away when
// automatic updates are on and it needs nothing from the user.
func (m *UI) handleUpdateDetected(msg updateDetectedMsg) tea.Cmd {
	if m.selfUpdate != nil {
		return nil
	}
	latest := strings.TrimPrefix(msg.info.LatestVersion, "v")
	st := &dialog.UpdateState{
		Current: strings.TrimPrefix(msg.info.CurrentVersion, "v"),
		Latest:  latest,
		Notes:   msg.info.Notes,
		URL:     cmp.Or(msg.info.URL, "https://github.com/charmbracelet/crush/releases/tag/v"+latest),
		Method:  msg.method,
	}
	m.selfUpdate = st
	tui := m.com.Config().Options.TUI
	switch {
	case msg.installed:
		st.Stage = dialog.UpdateInstalled
		return m.updateNotice(fmt.Sprintf("Crush v%s is installed and runs the next time Crush starts.", latest))
	case tui != nil && tui.UpdateSkipped == latest:
		// The user chose not to be offered this version, so it does not
		// install on its own either. Update Crush in the commands still
		// offers it.
		return nil
	case msg.unattended:
		return tea.Batch(
			m.runUpdate(),
			m.updateNotice(fmt.Sprintf("Updating Crush to v%s in the background.", latest)),
		)
	}
	return m.offerUpdate()
}

// offerUpdate opens the update popup, unless the user turned it off. When
// it cannot open now, a notice says where to find the update instead.
func (m *UI) offerUpdate() tea.Cmd {
	st := m.selfUpdate
	tui := m.com.Config().Options.TUI
	if !tui.ShowUpdatePrompt() || m.state == uiOnboarding || m.dialog.HasDialogs() {
		return m.updateNotice(fmt.Sprintf("Crush update available: v%s → v%s. Update it from the commands.", st.Current, st.Latest))
	}
	// The popup opens while the user may already be typing.
	m.dialog.OpenDialogWithGrace(dialog.NewUpdate(m.com, st))
	return nil
}

// openUpdateDialog shows the update, for the commands.
func (m *UI) openUpdateDialog() tea.Cmd {
	if m.selfUpdate == nil {
		return nil
	}
	if m.dialog.ContainsDialog(dialog.UpdateID) {
		m.dialog.BringToFront(dialog.UpdateID)
	} else {
		m.dialog.OpenDialog(dialog.NewUpdate(m.com, m.selfUpdate))
	}
	if m.selfUpdate.Stage == dialog.UpdateRunning {
		return m.updateTick()
	}
	return nil
}

// startUpdate installs the offered update. Package managers that ask
// questions run in the terminal; one that needs administrator rights first
// lets sudo ask for the password there.
func (m *UI) startUpdate() tea.Cmd {
	st := m.selfUpdate
	if st == nil || !st.Method.Automatic() || st.Stage == dialog.UpdateRunning || st.Stage == dialog.UpdateInstalled {
		return nil
	}
	m.updateFromDialog = true
	st.Stage = dialog.UpdateRunning
	st.Err = nil
	st.Progress = update.Progress{Fraction: -1}
	switch {
	case st.Method.Interactive:
		st.Progress.Status = st.Method.Name + " is running in the terminal"
		return m.updateInTerminal()
	case st.Method.Root:
		st.Progress.Status = "Checking for administrator rights"
		return tea.Batch(checkSudo(false), m.updateTick())
	}
	return tea.Batch(m.runUpdate(), m.updateTick())
}

// checkSudo finds out whether sudo runs without asking for a password.
func checkSudo(afterLogin bool) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return updateSudoMsg{ready: update.SudoReady(ctx), afterLogin: afterLogin}
	}
}

// handleUpdateSudo runs the update once sudo is ready, and otherwise hands
// the terminal to sudo to ask for the password.
func (m *UI) handleUpdateSudo(msg updateSudoMsg) tea.Cmd {
	st := m.selfUpdate
	if st == nil || st.Stage != dialog.UpdateRunning {
		return nil
	}
	switch {
	case msg.ready:
		return m.runUpdate()
	case msg.afterLogin:
		// sudo asks every time, so the update runs where it can ask.
		return m.updateInTerminal()
	}
	st.Progress.Status = "Waiting for your password in the terminal"
	return tea.Exec(lentCommand{update.SudoLogin(context.Background())}, func(err error) tea.Msg {
		return updateLoginMsg{err: err}
	})
}

func (m *UI) handleUpdateLogin(msg updateLoginMsg) tea.Cmd {
	if msg.err != nil {
		return m.handleUpdateDone(updateDoneMsg{err: fmt.Errorf("installing it needs administrator rights, and sudo did not get them: %w", msg.err)})
	}
	return checkSudo(true)
}

// runUpdate installs the update in the background and reports its
// progress.
func (m *UI) runUpdate() tea.Cmd {
	st := m.selfUpdate
	st.Stage = dialog.UpdateRunning
	method, version := st.Method, st.Latest
	events := make(chan tea.Msg, 64)
	m.updateEvents = events
	go func() {
		// Not tied to the UI: a package manager must not be stopped
		// halfway through because Crush quit.
		ctx := context.Background()
		err := update.Apply(ctx, method, version, update.ApplyOptions{
			Progress: func(p update.Progress) {
				select {
				case events <- updateProgressMsg{progress: p}:
				default:
					// The UI is behind; a later report catches it up.
				}
			},
		})
		if err == nil {
			err = update.Verify(ctx, method, version)
		}
		events <- updateDoneMsg{err: err}
	}()
	return waitForUpdate(events)
}

// waitForUpdate delivers the next report of a running update.
func waitForUpdate(events <-chan tea.Msg) tea.Cmd {
	return func() tea.Msg {
		return <-events
	}
}

func (m *UI) handleUpdateProgress(msg updateProgressMsg) tea.Cmd {
	if m.selfUpdate != nil && m.selfUpdate.Stage == dialog.UpdateRunning {
		m.selfUpdate.Progress = msg.progress
	}
	if m.updateEvents == nil {
		return nil
	}
	return waitForUpdate(m.updateEvents)
}

// handleUpdateDone shows how the update ended. With the dialog closed, a
// notice says it instead.
func (m *UI) handleUpdateDone(msg updateDoneMsg) tea.Cmd {
	st := m.selfUpdate
	m.updateEvents = nil
	if st == nil {
		return nil
	}
	open := m.dialog.ContainsDialog(dialog.UpdateID)
	if msg.err != nil {
		slog.Warn("Failed to update Crush", "version", st.Latest, "method", st.Method.Name, "error", msg.err)
		st.Stage = dialog.UpdateFailed
		st.Err = msg.err
		if open {
			return nil
		}
		return util.ReportError(fmt.Errorf("could not update Crush: %w", msg.err))
	}
	st.Stage = dialog.UpdateInstalled
	st.Progress = update.Progress{}
	var cmds []tea.Cmd
	if m.updateFromDialog {
		// The notes were on screen while it installed; the new version
		// need not offer them again.
		cmds = append(cmds, markReleaseNotesSeen(m.com.Workspace, st.Latest))
	}
	if !open {
		cmds = append(cmds, m.updateNotice(fmt.Sprintf("Crush v%s is installed and runs the next time Crush starts.", st.Latest)))
	}
	return tea.Batch(cmds...)
}

// updateInTerminal runs the update in the terminal, with Crush out of the
// way until it is done.
func (m *UI) updateInTerminal() tea.Cmd {
	st := m.selfUpdate
	return tea.Exec(&terminalUpdate{method: st.Method, version: st.Latest}, func(err error) tea.Msg {
		return updateDoneMsg{err: err}
	})
}

// terminalUpdate is an update that runs in the terminal, for package
// managers that ask questions and for sudo that asks for a password every
// time.
type terminalUpdate struct {
	method  update.Method
	version string
	stdin   io.Reader
	stdout  io.Writer
	stderr  io.Writer
}

func (t *terminalUpdate) SetStdin(r io.Reader)  { t.stdin = r }
func (t *terminalUpdate) SetStdout(w io.Writer) { t.stdout = w }
func (t *terminalUpdate) SetStderr(w io.Writer) { t.stderr = w }

// Run implements [tea.ExecCommand].
func (t *terminalUpdate) Run() error {
	return lendTerminal(t.run)
}

// errUpdateCancelled is how an update ends when it is cancelled with
// Ctrl+C.
var errUpdateCancelled = errors.New("the update was cancelled")

func (t *terminalUpdate) run() error {
	stdin, stdout := t.stdin, t.stdout
	if stdin == nil {
		stdin = os.Stdin
	}
	if stdout == nil {
		stdout = os.Stdout
	}
	// Crush leaves Ctrl+C to the commands it lends the terminal to, which
	// stop on it themselves, so the update stops on it where it waits or
	// downloads.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	fmt.Fprintf(stdout, "\nUpdating Crush to v%s %s.\n\n", t.version, t.method.Via())
	var last string
	err := update.Apply(ctx, t.method, t.version, update.ApplyOptions{
		Terminal: true,
		Stdin:    stdin,
		Stdout:   stdout,
		Stderr:   t.stderr,
		Progress: func(p update.Progress) {
			if p.Status != last {
				fmt.Fprintln(stdout, p.Status)
				last = p.Status
			}
		},
	})
	if err == nil {
		err = update.Verify(ctx, t.method, t.version)
	}
	if err != nil && ctx.Err() != nil {
		err = errUpdateCancelled
	}
	if err != nil {
		// Crush redraws over the terminal next, so keep the output on
		// screen until it has been read.
		fmt.Fprintf(stdout, "\n%v\n\nPress enter to go back to Crush.", err)
		_, _ = bufio.NewReader(stdin).ReadString('\n')
	}
	return err
}

// lent is set while a command Crush runs has the terminal, such as sudo
// asking for a password, and lentUntil is when the last one gave it back.
var (
	lent      atomic.Bool
	lentUntil atomic.Int64
)

// lentGrace is how long after a command gives the terminal back a Ctrl+C
// is still taken to be its own. It is a variable so tests can shorten it.
var lentGrace = time.Second

// TerminalLent reports whether a command Crush runs has the terminal, or
// gave it back a moment ago. Ctrl+C there is the command's to stop on, but
// it reaches Crush as SIGINT too, as Crush shares the command's process
// group, and Crush can read the signal only once the command is done.
func TerminalLent() bool {
	return lent.Load() || time.Since(time.Unix(0, lentUntil.Load())) < lentGrace
}

// lendTerminal runs run, which hands the terminal to a command.
func lendTerminal(run func() error) error {
	lent.Store(true)
	defer func() {
		lentUntil.Store(time.Now().UnixNano())
		lent.Store(false)
	}()
	return run()
}

// lentCommand is a command that has the terminal while it runs, as
// [tea.ExecProcess] runs it.
type lentCommand struct{ cmd *exec.Cmd }

// SetStdin implements [tea.ExecCommand].
func (c lentCommand) SetStdin(r io.Reader) {
	if c.cmd.Stdin == nil {
		c.cmd.Stdin = r
	}
}

// SetStdout implements [tea.ExecCommand].
func (c lentCommand) SetStdout(w io.Writer) {
	if c.cmd.Stdout == nil {
		c.cmd.Stdout = w
	}
}

// SetStderr implements [tea.ExecCommand].
func (c lentCommand) SetStderr(w io.Writer) {
	if c.cmd.Stderr == nil {
		c.cmd.Stderr = w
	}
}

// Run implements [tea.ExecCommand].
func (c lentCommand) Run() error {
	return lendTerminal(c.cmd.Run)
}

// updateTick keeps the spinner of the update dialog turning.
func (m *UI) updateTick() tea.Cmd {
	if m.updateTicking {
		return nil
	}
	m.updateTicking = true
	return tea.Tick(spinner.MiniDot.FPS, func(time.Time) tea.Msg { return updateTickMsg{} })
}

func (m *UI) handleUpdateTick() tea.Cmd {
	m.updateTicking = false
	if m.selfUpdate == nil || m.selfUpdate.Stage != dialog.UpdateRunning || !m.dialog.ContainsDialog(dialog.UpdateID) {
		return nil
	}
	return m.updateTick()
}

// skipUpdate stops offering version.
func (m *UI) skipUpdate(version string) tea.Cmd {
	m.dialog.CloseDialog(dialog.UpdateID)
	return tea.Batch(
		setUpdateSkipped(m.com.Workspace, version),
		util.CmdHandler(util.NewInfoMsg(fmt.Sprintf("Crush v%s won't be offered again. Update Crush is in the commands if you change your mind", version))),
	)
}

func setUpdateSkipped(ws workspace.Workspace, version string) tea.Cmd {
	return func() tea.Msg {
		if err := ws.SetConfigField(config.ScopeGlobal, "options.tui.update_skipped", version); err != nil {
			slog.Warn("Failed to remember the skipped update", "error", err)
		}
		return nil
	}
}

// restartForUpdate quits so the command can start the updated Crush again
// with the same session. It waits for the agent, which a restart would cut
// off.
func (m *UI) restartForUpdate() tea.Cmd {
	if m.isAgentBusy() {
		return util.ReportWarn("Crush is still working. Restart once it is done, or cancel it first")
	}
	m.restart = true
	m.quitting = true
	return tea.Quit
}

// RestartRequested reports whether the user asked to restart Crush to run
// the update that was installed.
func (m *UI) RestartRequested() bool {
	return m.restart
}

// updateNotice shows a message about updates in the status bar.
func (m *UI) updateNotice(text string) tea.Cmd {
	return m.status.Show(util.InfoMsg{
		Type: util.InfoTypeUpdate,
		Msg:  text,
		TTL:  10 * time.Second,
	})
}
