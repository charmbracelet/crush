package model

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/stretchr/testify/require"
)

func (w *pluginWorkspace) AgentRunShellCommand(_ context.Context, _, command string, _ int, _ func(string, bool), _ bool) (proto.ShellCommandResponse, error) {
	w.logf("ran %s", command)
	return proto.ShellCommandResponse{Output: "hi\n"}, nil
}

func (w *pluginWorkspace) PersistShellCommand(_ context.Context, _, command, output string, code int) error {
	w.logf("stored %s: %s (%d)", command, output, code)
	return nil
}

// recordNotices returns where all that the status bar says from now on goes.
func (p *pluginUI) recordNotices() *[]util.InfoMsg {
	var notices []util.InfoMsg
	last := p.status.msgSeq
	p.eachFrame = func() {
		if p.status.msgSeq != last {
			last = p.status.msgSeq
			notices = append(notices, p.status.msg)
		}
	}
	return &notices
}

func TestPluginsAndShellCommands(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		source, shown string
		log, notices  []string
	}{
		"left alone":             {`crush.on("shell", function(ev) assert(ev.session == "s1" and ev.command == "echo hi") end)`, "echo hi", []string{"ran echo hi"}, nil},
		"changed":                {`crush.on("shell", function(ev) ev.command = "time " .. ev.command end)`, "time echo hi", []string{"ran time echo hi"}, nil},
		"answered":               {`crush.on("shell", function(ev) ev.output = "from afar" ev.code = 3 end)`, "echo hi", []string{"stored echo hi: from afar (3)"}, nil},
		"answered with too much": {`crush.on("shell", function(ev) ev.output = "x" ev.code = -1e300 end)`, "echo hi", []string{"stored echo hi: x (-2147483648)"}, nil},
		"answered with nothing":  {`crush.on("shell", function(ev) ev.output = "" end)`, "echo hi", []string{"stored echo hi:  (0)"}, nil},
		"denied":                 {`crush.on("shell", function(ev) ev:deny("not here") end)`, "echo hi", nil, []string{"shell: not here"}},
		"denied without a word":  {`crush.on("shell", function(ev) ev:deny() end)`, "echo hi", nil, []string{"shell: the test plugin blocked this command"}},
		"broken":                 {`crush.on("shell", function(ev) ev.command = 3 end)`, "echo hi", nil, []string{"test: the shell handler failed: command must be a string, not a number", "shell: the test plugin's handler failed: command must be a string, not a number"}},
		"denied, then broken":    {`crush.on("shell", function(ev) ev:deny("not here") ev.typo() end)`, "echo hi", nil, []string{"test: the shell handler failed: test.lua:1: attempt to call a non-function object", "shell: not here"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newPluginUI(t, test.source)
			notices := p.recordNotices()
			p.run(p.runShellCommand("echo hi"))
			p.until("the command ending", func() bool { return len(p.bang.running) == 0 })
			p.until("saying why", func() bool { return len(*notices) >= len(test.notices) })
			p.settle()
			require.Equal(t, test.log, p.ws.done())
			var texts []string
			for _, notice := range *notices {
				texts = append(texts, notice.Msg)
			}
			require.ElementsMatch(t, test.notices, texts)
			ids := transcriptIDs(p.UI)
			require.Len(t, ids, 1)
			item := p.chat.MessageItem(ids[0]).(*chat.ShellItem)
			require.False(t, item.Spinning())
			require.Equal(t, test.shown, item.FilterValue())

			// The stored copy of what is on screen does not show again.
			if test.log != nil {
				p.appendSessionMessage(storedBangCommand("m1", test.shown))
				require.Equal(t, ids, transcriptIDs(p.UI))
			}
		})
	}
}

// Esc ends a command that a plugin is still thinking about.
func TestCancelAShellCommandAPluginHolds(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, `crush.on("shell", function() crush.sleep(600) end)`)
	p.run(p.runShellCommand("echo hi"))
	require.True(t, p.isAgentBusy())
	p.bang.cancelAll()
	p.shows("(exit 130)")
	require.Empty(t, p.bang.running)
	require.Empty(t, p.ws.done())
}

func TestDeniedPromptGoesBackToTheEditor(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, ``)
	p.historyReset()
	notices := p.recordNotices()
	// fail returns the notices about a prompt that did not run.
	fail := func(session string, err error) []util.InfoMsg {
		p.pending.sessionID, *notices = "s1", nil
		_, cmd := p.Update(agentRunSubmittedMsg{sessionID: session, err: err})
		p.await("saying why", func() { p.runNow(cmd) })
		return *notices
	}
	picture := message.Attachment{FileName: "image", MimeType: "image/png", Content: []byte("a")}
	deny := func(reason, session string) []util.InfoMsg {
		return fail(session, fmt.Errorf("run: %w", &agent.PromptDeniedError{
			Plugin: "test", Prompt: "my secret", Attachments: []message.Attachment{picture, picture}, Reason: reason,
		}))
	}
	clearEditor := func() {
		p.setEditorText("")
		p.attachments.Reset()
	}
	require.Empty(t, deny("", "s1"))
	require.Empty(t, p.textarea.Value(), "the plugin has seen to the prompt")
	require.Empty(t, p.attachments.List())
	require.Empty(t, p.pending.sessionID)

	require.Equal(t, []util.InfoMsg{util.NewWarnMsg("There is a key in it.")}, deny("There is a key in it.", "s1"))
	require.Equal(t, "my secret", p.textarea.Value())
	require.Equal(t, []message.Attachment{picture, picture}, p.attachments.List())

	for _, typed := range []string{"the next one", "!"} {
		clearEditor()
		p.setEditorText(typed)
		require.Len(t, deny("no", "s1"), 1)
		require.Equal(t, typed, p.editorState().Text, "what the user typed since stays")
		require.Empty(t, p.attachments.List())
	}
	clearEditor()
	p.attachments.Update(picture)
	require.Len(t, deny("no", "s1"), 1)
	require.Empty(t, p.textarea.Value(), "the picture is for the next prompt")

	clearEditor()
	require.Len(t, deny("no", "another"), 1)
	require.Empty(t, p.textarea.Value())

	require.Equal(t, []util.InfoMsg{util.NewErrorMsg(errors.New("no provider"))}, fail("s1", errors.New("no provider")))
}

// No session has a prompt that a plugin held back, but the history does.
func TestDeniedPromptStaysInTheHistory(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, ``)
	now := time.Now().Unix()
	sent := func(text string, at int64) message.Message {
		return message.Message{Role: message.User, CreatedAt: at, Parts: []message.ContentPart{message.TextContent{Text: text}}}
	}
	load := func() []string {
		for _, msg := range runCmdSync(p.loadPromptHistory()) {
			p.Update(msg)
		}
		return p.promptHistory.messages
	}
	deny := func(prompt, reason string) {
		p.Update(agentRunSubmittedMsg{sessionID: "s1", err: &agent.PromptDeniedError{Prompt: prompt, Reason: reason}})
	}
	p.ws.history = []message.Message{sent("before", now-10)}
	require.Equal(t, []string{"before"}, load())

	// The user is on the way through the history.
	p.setEditorText("a draft")
	require.True(t, p.historyPrev())
	deny("denied", "no")
	deny("answered", "")
	deny("", "only a picture")
	require.Equal(t, []string{"answered", "denied", "before"}, p.promptHistory.messages)
	require.Equal(t, "before", p.textarea.Value())
	for _, want := range []string{"denied", "answered", "a draft"} {
		require.True(t, p.historyNext())
		require.Equal(t, want, p.textarea.Value())
	}

	p.ws.history = []message.Message{sent("after", now+10), sent("before", now-10)}
	require.Equal(t, []string{"after", "answered", "denied", "before"}, load())
}

func TestPluginsHoldBackSessionSwitches(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, `
		crush.on("pre_session_change", function(ev)
			if ev.session == "" then return ev:deny("Commit first.") end
			if ev.session == "silent" then return ev:deny() end
			assert(ev.previous == "s1" and ev.session == "s2")
		end)`)
	require.Equal(t, []tea.Msg{util.NewWarnMsg("Commit first.")}, runCmdSync(p.handleDialogAction(dialog.ActionNewSession{})))
	require.Equal(t, "s1", p.currentSessionID())
	require.Empty(t, runCmdSync(p.handleDialogAction(dialog.ActionSelectSession{Session: session.Session{ID: "silent"}})))
	require.Equal(t, []tea.Msg{goToSessionMsg{"s2"}}, runCmdSync(p.handleDialogAction(dialog.ActionSelectSession{Session: session.Session{ID: "s2"}})))

	p.Update(goToSessionMsg{""})
	require.Empty(t, p.currentSessionID())
}

func TestPluginRequestsAboutTheAgent(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, ``)
	ask := func(request any) (tea.Cmd, <-chan pluginAnswer) {
		msg := pluginRequestMsg{ctx: t.Context(), request: request, answer: make(chan pluginAnswer, 1)}
		return p.handlePluginRequest(msg), msg.answer
	}
	cmd, answer := ask(lua.SetMode{Mode: "plan"})
	require.Equal(t, pluginAnswer{}, <-answer)
	require.Equal(t, []tea.Msg{agentModelChangedMsg{}}, runCmdSync(cmd))
	cmd, answer = ask(lua.UseModel{Name: "x"})
	require.Equal(t, pluginAnswer{}, <-answer)
	require.Equal(t, []tea.Msg{agentModelChangedMsg{}}, runCmdSync(cmd))
	cmd, answer = ask(lua.SendPrompt{Text: "hi", Session: "s1"})
	require.Equal(t, pluginAnswer{}, <-answer)
	require.Equal(t, []tea.Msg{agentRunSubmittedMsg{sessionID: "s1"}}, runCmdSync(cmd))
}

// A plugin that opens a session goes on once it is on screen, not before.
func TestPluginOpensASession(t *testing.T) {
	t.Parallel()
	m, _ := newSessionLoadUI()
	msg := pluginRequestMsg{ctx: t.Context(), request: lua.OpenSession{ID: "open"}, answer: make(chan pluginAnswer, 1)}
	// The type of a sequence is not exported.
	steps := reflect.ValueOf(m.handlePluginRequest(msg)())
	require.Equal(t, 2, steps.Len())
	for i := range steps.Len() {
		require.Empty(t, msg.answer, "the session is not there yet")
		for _, next := range runCmdSync(steps.Index(i).Interface().(tea.Cmd)) {
			m.Update(next)
		}
	}
	require.Equal(t, "open", m.currentSessionID())
	require.Equal(t, pluginAnswer{}, <-msg.answer)

	// It is there already.
	msg.answer = make(chan pluginAnswer, 1)
	require.Nil(t, m.handlePluginRequest(msg))
	require.Equal(t, pluginAnswer{}, <-msg.answer)

	// There is no place to show one yet.
	m.state = uiOnboarding
	require.Nil(t, m.handlePluginRequest(msg))
	require.Error(t, (<-msg.answer).err)
	require.Equal(t, uiOnboarding, m.state)
}
