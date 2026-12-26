package model

import (
	"cmp"
	"context"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/notification"
)

type (
	// pluginGoneMsg says that a plugin no longer waits for what the user does
	// with a dialog: its turn was canceled, or it was unloaded.
	pluginGoneMsg struct{ dialogID string }

	// pluginAnsweredMsg says that a dialog of a plugin is done, which makes
	// room for the next.
	pluginAnsweredMsg struct{}
)

// openPluginDialog shows the dialog a plugin asks for. The dialog answers the
// request, however it closes.
//
// Plugins do not know of each other. While one waits for the user, the others
// queue up, so nobody gets another question while they type the answer to
// this one.
func (m *UI) openPluginDialog(msg pluginRequestMsg) tea.Cmd {
	_, spinner := msg.request.(lua.Spin)
	if !spinner && m.dialog.PluginQuestion() != nil {
		m.pluginQueue = append(m.pluginQueue, msg)
		return nil
	}
	if err := msg.ctx.Err(); err != nil {
		msg.reply(nil, err)
		return nil
	}

	var forget func() bool
	d, cmd := dialog.NewPluginDialog(msg.ctx, m.com, msg.request, func(value any, err error) {
		forget()
		msg.reply(value, err)
		go m.pluginHost.send(pluginAnsweredMsg{})
	})
	forget = context.AfterFunc(msg.ctx, func() { m.pluginHost.send(pluginGoneMsg{d.ID()}) })
	if prompt, ok := d.(*dialog.PluginPrompt); ok {
		prompt.SetKeyDisambiguation(m.keyenh.SupportsKeyDisambiguation())
	}
	m.dialog.OpenPluginDialog(d)
	if spinner {
		return cmd
	}
	return tea.Batch(cmd, m.sendNotification(notification.Notification{
		Title:   "Crush is waiting...",
		Message: cmp.Or(d.Title(), "A plugin needs your input"),
	}))
}

// handlePluginDialogMsg handles the messages about the dialogs of plugins.
func (m *UI) handlePluginDialogMsg(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case pluginGoneMsg:
		m.dialog.CloseDialog(msg.dialogID)
	case pluginAnsweredMsg:
		var cmds []tea.Cmd
		for len(m.pluginQueue) > 0 && m.dialog.PluginQuestion() == nil {
			next := m.pluginQueue[0]
			m.pluginQueue = m.pluginQueue[1:]
			cmds = append(cmds, m.openPluginDialog(next))
		}
		return tea.Batch(cmds...)
	case dialog.PluginDialogMsg:
		// This is a dialog's own business, such as the next frame of an
		// animation, so there is no need to draw what is beneath it again.
		m.dialogMotionOnly = true
		return m.handleDialogAction(m.dialog.UpdatePlugin(msg))
	}
	return nil
}

// editPluginText opens the text of a plugin's dialog in the user's editor.
func (m *UI) editPluginText(edit dialog.ActionEditPluginText) tea.Cmd {
	return editText(edit.Text, edit.Line, edit.Column, func(text string) tea.Msg {
		return dialog.PluginDialogMsg{ID: edit.ID, Msg: dialog.PluginTextMsg(text)}
	})
}
