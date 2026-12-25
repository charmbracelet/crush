package model

import (
	"context"
	"errors"
	"fmt"
	"math"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/util"
)

// sessionShown is what the UI asks itself in a plugin's name once a session
// that the plugin opened is on screen.
type sessionShown struct{}

// openSessionFor shows a session for a plugin and answers it once it is
// there, so that the plugin finds it when it goes on.
func (m *UI) openSessionFor(msg pluginRequestMsg, sessionID string) tea.Cmd {
	switch {
	case m.state != uiLanding && m.state != uiChat:
		msg.reply(nil, errors.New("the user is still setting Crush up"))
		return nil
	case m.showsSession(sessionID):
		msg.reply(nil, nil)
		return nil
	}
	msg.request = sessionShown{}
	return tea.Sequence(m.loadSession(sessionID), util.CmdHandler(msg))
}

// pluginsHandle reports whether a plugin listens to an event of the UI's.
func (m *UI) pluginsHandle(event string) bool {
	return m.luaPlugins().HandlesEvent(event)
}

// goToSessionMsg says that no plugin objects to the user going to a session.
type goToSessionMsg struct{ sessionID string }

// goToSession is for the user going to another session, or to a new one if
// that is "". The plugins may hold them back.
func (m *UI) goToSession(sessionID string) tea.Cmd {
	if !m.pluginsHandle(lua.EventPreSessionChange) {
		return m.enterSession(sessionID)
	}
	plugins := m.luaPlugins()
	fields := lua.Event{"session": sessionID, "previous": m.currentSessionID()}
	return func() tea.Msg {
		ev := plugins.Emit(context.Background(), lua.EventPreSessionChange, "", fields)
		if !ev.Denied() {
			return goToSessionMsg{sessionID}
		}
		if ev.Reason() == "" {
			return nil
		}
		return util.NewWarnMsg(ev.Reason())
	}
}

func (m *UI) enterSession(sessionID string) tea.Cmd {
	if sessionID == "" {
		return m.newSession()
	}
	return m.loadSession(sessionID)
}

// showSubmitError says why a prompt did not run. One that a plugin held back
// stays in the history. With a reason it also goes back to the editor, unless
// the user has gone on there. Without one the plugin has seen to it itself.
func (m *UI) showSubmitError(sessionID string, err error) tea.Cmd {
	denied, ok := errors.AsType[*agent.PromptDeniedError](err)
	if !ok {
		return util.ReportError(err)
	}
	m.rememberDenied(denied.Prompt)
	if denied.Reason == "" {
		return nil
	}
	cmds := []tea.Cmd{util.ReportWarn(denied.Reason)}
	if m.currentSessionID() == sessionID && m.editorState().Text == "" && len(m.attachments.List()) == 0 {
		prevHeight := m.prompt.Height()
		m.setEditorText(denied.Prompt)
		m.changeAttachments(func() bool {
			for _, attachment := range denied.Attachments {
				m.attachments.Update(attachment)
			}
			return true
		})
		cmds = append(cmds, m.updateTextareaWithPrevHeight(nil, prevHeight))
	}
	return tea.Batch(cmds...)
}

// shellAskedMsg says that the plugins let a "!" command run, and how it reads
// by now.
type shellAskedMsg struct {
	ctx            context.Context
	run            *bangRun
	command        string
	isFirstMessage bool
}

// askAboutShell lets the plugins change a "!" command, block it or answer in
// its place.
func (m *UI) askAboutShell(ctx context.Context, run *bangRun, isFirstMessage bool) tea.Cmd {
	ws, plugins := m.com.Workspace, m.luaPlugins()
	command := run.command
	return func() tea.Msg {
		ev := plugins.Emit(ctx, lua.EventShell, "", lua.Event{"session": run.sessionID, "command": command})
		if ctx.Err() != nil {
			return shellResultMsg{run: run, exitCode: 130}
		}
		if ev.Denied() {
			return shellResultMsg{run: run, err: deniedShell(ev)}
		}
		if output, ok := ev["output"].(string); ok {
			number, _ := ev["code"].(float64)
			code := int(min(max(number, math.MinInt32), math.MaxInt32))
			err := ws.PersistShellCommand(ctx, run.sessionID, command, output, code)
			return shellResultMsg{run: run, output: output, exitCode: code, err: err}
		}
		return shellAskedMsg{ctx: ctx, run: run, command: ev.Text("command"), isFirstMessage: isFirstMessage}
	}
}

func deniedShell(ev lua.Event) error {
	if reason := ev.Reason(); reason != "" {
		return errors.New(reason)
	}
	return fmt.Errorf("the %s plugin blocked this command", ev.Decider())
}

// runAskedShell runs a command that the plugins are done with. What runs is
// what the transcript shows and the model reads.
func (m *UI) runAskedShell(msg shellAskedMsg) tea.Cmd {
	if msg.command != msg.run.command {
		msg.run.command = msg.command
		if item, ok := m.chat.MessageItem(msg.run.itemID).(*chat.ShellItem); ok {
			item.SetCommand(msg.command)
		}
	}
	return m.executeBangRun(msg.ctx, msg.run, msg.isFirstMessage)
}
