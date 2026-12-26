package model

import (
	"context"
	"fmt"
	"sync/atomic"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/lua"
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

// pluginHost is the UI as Lua plugins see it. It turns their requests into
// messages, so all of the UI's state stays on its own goroutine.
type pluginHost struct {
	send func(tea.Msg)
	// redrawing is set while a pluginRedrawMsg is on its way.
	redrawing atomic.Bool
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
func (h *pluginHost) Redraw() {
	if h.redrawing.CompareAndSwap(false, true) {
		go h.send(pluginRedrawMsg{})
	}
}

// attachPlugins connects the UI to the Lua plugins.
func (m *UI) attachPlugins(send func(tea.Msg)) {
	plugins := m.com.Workspace.Plugins()
	if plugins == nil {
		return
	}
	m.pluginHost = &pluginHost{send: send}
	plugins.OnChange(func() { go send(pluginsChangedMsg{}) })
	plugins.AttachUI(m.pluginHost)
}

// handlePluginMsg handles the messages of the Lua plugins.
func (m *UI) handlePluginMsg(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case pluginRedrawMsg:
		// The next frame reads the views. Anything that changes from here
		// on asks for another one.
		m.pluginHost.redrawing.Store(false)
	case pluginsChangedMsg:
		m.updateLayoutAndSize()
	case pluginRequestMsg:
		return m.handlePluginRequest(msg)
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
