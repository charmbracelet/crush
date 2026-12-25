package model

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/notification"
	"github.com/charmbracelet/crush/internal/ui/util"
)

type (
	// pluginRequestMsg is something a Lua plugin asks of the UI. Whoever
	// handles it answers exactly once with reply, right away or, for a
	// dialog, once the user has.
	pluginRequestMsg struct {
		// ctx ends when the plugin no longer waits for the answer.
		ctx     context.Context
		request any
		answer  chan pluginAnswer
	}

	// pluginRedrawMsg says that a view of a plugin shows something new.
	pluginRedrawMsg struct{}

	// pluginsChangedMsg says that plugins registered or removed something.
	pluginsChangedMsg struct{}
)

type pluginAnswer struct {
	value any
	err   error
}

// reply answers the request. Only the first answer counts.
func (m pluginRequestMsg) reply(value any, err error) {
	select {
	case m.answer <- pluginAnswer{value, err}:
	default:
	}
}

// pluginFrame is the shortest time between two frames that plugins cause.
// Nobody would see more of them.
const pluginFrame = time.Second / 60

// pluginHost is the UI as Lua plugins see it. It turns their requests into
// messages, so all of the UI's state stays on its own goroutine.
type pluginHost struct {
	plugins *lua.Manager
	send    func(tea.Msg)
	// redrawing is set while a pluginRedrawMsg is on its way, and changing
	// while a pluginsChangedMsg is.
	redrawing, changing atomic.Bool

	mu sync.Mutex
	// nextFrame is when the next one of these may go out.
	nextFrame time.Time
}

var _ lua.UI = (*pluginHost)(nil)

// Do implements [lua.UI].
func (h *pluginHost) Do(ctx context.Context, request any) (any, error) {
	msg := pluginRequestMsg{ctx: ctx, request: request, answer: make(chan pluginAnswer, 1)}
	h.send(msg)
	select {
	case answer := <-msg.answer:
		return answer.value, answer.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Redraw implements [lua.UI].
func (h *pluginHost) Redraw() { h.sendOnce(&h.redrawing, pluginRedrawMsg{}) }

// changed says that plugins registered or removed something.
func (h *pluginHost) changed() { h.sendOnce(&h.changing, pluginsChangedMsg{}) }

// sendOnce sends a message that leads to a frame, unless it is on its way
// already. It keeps a distance of [pluginFrame] to the one before, however
// busy the plugins are. A frame that anything else causes comes when it comes,
// and shows what is new of the plugins too.
func (h *pluginHost) sendOnce(onItsWay *atomic.Bool, msg tea.Msg) {
	if !onItsWay.CompareAndSwap(false, true) {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	if h.nextFrame.Before(now) {
		h.nextFrame = now
	}
	time.AfterFunc(h.nextFrame.Sub(now), func() { h.send(msg) })
	h.nextFrame = h.nextFrame.Add(pluginFrame)
}

// attachPlugins connects the UI to the Lua plugins.
func (m *UI) attachPlugins(send func(tea.Msg)) {
	plugins := m.com.Workspace.Plugins()
	if plugins == nil {
		return
	}
	m.pluginHost = &pluginHost{plugins: plugins, send: send}
	plugins.OnChange(m.pluginHost.changed)
	m.pluginTheme.added = plugins.Themes()
	m.tellPluginsTheme()
	// What follows depends on what plugins decide, such as whether a command is
	// available. From here on they say when that changes.
	plugins.AttachUI(m.pluginHost)
	m.resetKeyMap()
	m.syncPluginCommands()
	m.chat.AttachPlugins(plugins)
	m.syncPluginScreen()
}

// luaPlugins returns the Lua plugins, nil without any.
func (m *UI) luaPlugins() *lua.Manager {
	if m.pluginHost == nil {
		return nil
	}
	return m.pluginHost.plugins
}

// syncPlugins takes over what the plugins registered and removed. During a
// reload it does nothing, as nothing must go away that comes back at once.
// Another message comes when that is over.
func (m *UI) syncPlugins() (cmd tea.Cmd) {
	m.luaPlugins().Steady(func() {
		m.readPluginCommands()
		m.syncPluginScreen()
		m.updateLayoutAndSize()
		cmd = tea.Batch(m.syncPluginThemes(), m.chat.RefreshPlugins())
	})
	return cmd
}

// handlePluginMsg handles the messages of the Lua plugins.
func (m *UI) handlePluginMsg(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case pluginRedrawMsg:
		// The next frame reads the views. Anything that changes from here
		// on asks for another one.
		m.pluginHost.redrawing.Store(false)
		m.syncPluginCommands()
	case pluginsChangedMsg:
		m.pluginHost.changing.Store(false)
		return m.syncPlugins()
	case pluginsLoadedMsg:
		return m.showLoadedPlugins(msg)
	case pluginRequestMsg:
		typing := m.editorHasKeyboard()
		return tea.Batch(m.handlePluginRequest(msg), m.keyRequested(msg.ctx, typing))
	case pluginKeyMsg:
		return m.keyReturned(msg)
	case pluginLoadingMsg:
		m.showPluginSearch(msg)
	case pluginCompletionsMsg:
		m.addPluginCompletions(msg)
	case pluginThemeMsg:
		return m.showPluginTheme(msg)
	default:
		return m.handlePluginDialogMsg(msg)
	}
	return nil
}

func (m *UI) handlePluginRequest(msg pluginRequestMsg) tea.Cmd {
	switch request := msg.request.(type) {
	case lua.Notify:
		msg.reply(nil, nil)
		return m.showPluginNotice(request)
	case lua.SetClipboard:
		msg.reply(nil, nil)
		return tea.SetClipboard(request.Text)
	case *lua.Program:
		return m.openPluginProgram(msg, request)
	case lua.Quit:
		msg.reply(nil, nil)
		return m.handleDialogAction(dialog.ActionQuit{})
	case lua.Confirm, lua.Choose, lua.Input, lua.Write, lua.Form, lua.Pager, lua.Spin:
		return m.openPluginDialog(msg)
	case lua.EditorRead, lua.EditorSet, lua.EditorInsert, lua.EditorMove, lua.EditorSubmit, lua.EditorAttach, lua.EditorFocus:
		return m.handleEditorRequest(msg)
	case lua.ThemeUse, lua.ThemeList:
		return m.handleThemeRequest(msg)
	case lua.OpenSession:
		return m.openSessionFor(msg, request.ID)
	case sessionShown:
		msg.reply(nil, nil)
	case lua.SendPrompt:
		// The agent has it already. This shows it, as for one of the user's.
		msg.reply(nil, nil)
		return util.CmdHandler(agentRunSubmittedMsg{sessionID: request.Session})
	case lua.SetMode, lua.UseModel:
		msg.reply(nil, nil)
		return agentModelChangedCmd
	default:
		msg.reply(nil, fmt.Errorf("the UI can't handle a %T", request))
	}
	return nil
}

func (m *UI) showPluginNotice(n lua.Notify) tea.Cmd {
	info := util.InfoMsg{Type: util.InfoTypeInfo, Msg: n.Text, TTL: n.TTL}
	switch n.Level {
	case lua.LevelSuccess:
		info.Type = util.InfoTypeSuccess
	case lua.LevelWarn:
		info.Type = util.InfoTypeWarn
	case lua.LevelError:
		info.Type = util.InfoTypeError
	}
	cmds := []tea.Cmd{m.status.Show(info)}
	if n.Desktop {
		cmds = append(cmds, m.sendNotification(notification.Notification{Title: "Crush", Message: n.Text}))
	}
	return tea.Batch(cmds...)
}
