package model

import (
	"context"
	"errors"
	"fmt"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/util"
)

// bangRun is one shell command this UI shows live: a "!" command, or a user
// terminal whose result is being stored.
type bangRun struct {
	sessionID string
	command   string
	// itemID is the run's transcript item, which exists only while its
	// session is on screen.
	itemID string
	cancel context.CancelFunc
	// canceled is set once the user stopped it, though it may take a while
	// to exit.
	canceled bool
}

// waitingBang is a "!" command typed before its new session had loaded.
type waitingBang struct{ sessionID, command string }

// bangRunner owns the shell commands of this UI.
type bangRunner struct {
	waiting *waitingBang
	running []*bangRun
	// unstored are the runs whose stored copy has not been published back.
	unstored []*bangRun
}

// cancelIn stops every command running in sessionID. Each stays running
// until its result arrives.
func (b *bangRunner) cancelIn(sessionID string) {
	for _, run := range b.running {
		if run.sessionID == sessionID {
			run.cancel()
			run.canceled = true
		}
	}
}

// busy reports whether a command the user has not stopped is running.
func (b *bangRunner) busy() bool {
	return slices.ContainsFunc(b.running, func(run *bangRun) bool { return !run.canceled })
}

// busyIn is busy for the commands of one session.
func (b *bangRunner) busyIn(sessionID string) bool {
	return slices.ContainsFunc(b.running, func(run *bangRun) bool {
		return !run.canceled && run.sessionID == sessionID
	})
}

// busySessions returns the sessions with a command that busy counts.
func (b *bangRunner) busySessions() []string {
	var ids []string
	for _, run := range b.running {
		if !run.canceled {
			ids = append(ids, run.sessionID)
		}
	}
	return ids
}

// shellResultMsg ends run, whether it finished, failed or was cancelled.
type shellResultMsg struct {
	run      *bangRun
	output   string
	exitCode int
	err      error
}

// shellStreamMsg carries output for the shell item itemID: what is new, or,
// with replace set, what takes the place of all that came before.
type shellStreamMsg struct {
	itemID  string
	chunk   string
	replace bool
	chunks  <-chan shellStreamMsg
}

// readShellStream waits for the next chunk of a command's output.
func readShellStream(chunks <-chan shellStreamMsg) tea.Cmd {
	return func() tea.Msg {
		msg, ok := <-chunks
		if !ok {
			return nil
		}
		return msg
	}
}

// runShellCommand executes a shell command server-side without triggering
// the LLM. The result is displayed as a tool-style item in the chat.
func (m *UI) runShellCommand(command string) tea.Cmd {
	if m.hasSession() {
		return m.startShellCommand(command, false)
	}
	loadCmd, err := m.ensureSession()
	if err != nil {
		return util.ReportError(err)
	}
	// Loading replaces the chat list, so the command starts after it.
	m.bang.waiting = &waitingBang{sessionID: m.currentSessionID(), command: command}
	return loadCmd
}

// startWaitingBang runs the command that was waiting for the session that
// just loaded.
func (m *UI) startWaitingBang() tea.Cmd {
	waiting := m.bang.waiting
	m.bang.waiting = nil
	switch {
	case waiting == nil:
		return nil
	case waiting.sessionID != m.currentSessionID():
		return util.ReportWarn("Not run, its session was closed: !" + waiting.command)
	}
	return m.startShellCommand(waiting.command, true)
}

// startShellCommand runs command in the current session. isFirstMessage
// triggers title generation for a newly created session.
func (m *UI) startShellCommand(command string, isFirstMessage bool) tea.Cmd {
	// Bang mode runs without the agent, so re-enable the animation clock
	// that a non-busy session reload may have frozen.
	m.animClock.frozen = false
	m.turnOutcome = ""
	ctx, run := m.addBangRun(command)

	ws := m.com.Workspace
	contentWidth := min(m.layout.main.Dx()-2, 120)
	chunks := make(chan shellStreamMsg, 64)
	onProgress := func(output string, replace bool) {
		select {
		case chunks <- shellStreamMsg{itemID: run.itemID, chunk: output, replace: replace, chunks: chunks}:
		default:
			// Drop if UI can't keep up.
		}
	}
	execute := func() tea.Msg {
		resp, err := ws.AgentRunShellCommand(ctx, run.sessionID, command, contentWidth, onProgress, isFirstMessage)
		close(chunks)
		if errors.Is(err, context.Canceled) {
			// 130 is the conventional SIGINT exit code.
			return shellResultMsg{run: run, output: resp.Output, exitCode: 130}
		}
		return shellResultMsg{run: run, output: resp.Output, exitCode: resp.ExitCode, err: err}
	}
	return tea.Batch(execute, readShellStream(chunks))
}

// persistTerminalResult stores a user-run interactive session the same way
// bang-mode shell commands are stored: as a shell command message the
// agent sees, plus a transcript item.
func (m *UI) persistTerminalResult(command string, result dialog.TerminalResult) tea.Cmd {
	ctx, run := m.addBangRun(command)
	ws := m.com.Workspace
	return func() tea.Msg {
		msg := shellResultMsg{run: run, output: result.Output, exitCode: result.ExitCode}
		if run.sessionID != "" {
			msg.err = ws.PersistShellCommand(ctx, run.sessionID, command, result.Output, result.ExitCode)
		}
		return msg
	}
}

// addBangRun shows command as running in the current session. Every run
// added must be answered by a shellResultMsg.
func (m *UI) addBangRun(command string) (context.Context, *bangRun) {
	item := chat.NewPendingShellItem(m.com.Styles, command)
	m.chat.AppendMessages(item)
	m.chat.ScrollToBottom()

	ctx, cancel := context.WithCancel(context.Background())
	run := &bangRun{sessionID: m.currentSessionID(), command: command, itemID: item.ID(), cancel: cancel}
	m.bang.running = append(m.bang.running, run)
	m.bang.unstored = append(m.bang.unstored, run)
	return ctx, run
}

// appendShellOutput shows a chunk of a running command's output.
func (m *UI) appendShellOutput(msg shellStreamMsg) tea.Cmd {
	if item, ok := m.chat.MessageItem(msg.itemID).(*chat.ShellItem); ok {
		if msg.replace {
			item.SetOutput(msg.chunk)
		} else {
			item.AppendOutput(msg.chunk)
		}
		m.chat.ScrollToBottom()
	}
	return readShellStream(msg.chunks)
}

// finishBangRun releases a run and completes its transcript item. A run
// whose session left the screen has none; its stored copy shows instead.
func (m *UI) finishBangRun(msg shellResultMsg) tea.Cmd {
	msg.run.cancel()
	m.bang.running = slices.DeleteFunc(m.bang.running, func(run *bangRun) bool { return run == msg.run })
	m.noteFinished(msg.run.sessionID, msg.run.canceled)

	var report tea.Cmd
	if msg.err != nil {
		err := fmt.Errorf("shell: %w", msg.err)
		report = util.ReportError(err)
		if msg.output == "" {
			msg.output = err.Error()
		}
		msg.exitCode = max(1, msg.exitCode)
	}
	if item, ok := m.chat.MessageItem(msg.run.itemID).(*chat.ShellItem); ok {
		item.Complete(msg.output, msg.exitCode)
		m.chat.ScrollToBottom()
	}
	if m.hasSession() {
		// Storing the command already recorded it.
		return report
	}
	return tea.Batch(report, m.loadPromptHistory())
}

// takeLiveBangRun reports whether msg is the stored copy of a run this UI
// already shows live, and if so stops waiting for it.
func (m *UI) takeLiveBangRun(msg message.Message) bool {
	cmds := msg.ShellCommands()
	if len(cmds) == 0 {
		return false
	}
	m.bang.unstored = slices.DeleteFunc(m.bang.unstored, func(run *bangRun) bool {
		return m.chat.MessageItem(run.itemID) == nil
	})
	i := slices.IndexFunc(m.bang.unstored, func(run *bangRun) bool {
		return run.sessionID == msg.SessionID && run.command == cmds[0].Command
	})
	if i < 0 {
		return false
	}
	m.bang.unstored = slices.Delete(m.bang.unstored, i, i+1)
	return true
}
