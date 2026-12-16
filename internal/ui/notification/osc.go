package notification

import (
	"log/slog"

	tea "charm.land/bubbletea/v2"
)

// OSCBackend sends desktop notifications through the terminal with
// [tea.SendNotification], which picks OSC 99, OSC 777, or OSC 9 based on what
// the terminal supports and does nothing where none is supported. The icon is
// only shown by Kitty-style (OSC 99) terminals.
type OSCBackend struct {
	icon []byte
}

// NewOSCBackend creates a new OSC notification backend.
func NewOSCBackend(icon []byte) *OSCBackend {
	return &OSCBackend{icon: icon}
}

// Send returns a [tea.Cmd] that shows the notification through the terminal.
func (b *OSCBackend) Send(n Notification) tea.Cmd {
	slog.Debug("Sending OSC notification", "title", n.Title, "message", n.Message)

	return tea.SendNotification(tea.Notification{Title: n.Title, Body: n.Message, Icon: b.icon})
}
