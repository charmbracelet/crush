package notification_test

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/notification"
	"github.com/stretchr/testify/require"
)

func TestNoopBackend_Send(t *testing.T) {
	t.Parallel()

	backend := notification.NoopBackend{}
	cmd := backend.Send(notification.Notification{
		Title:   "Test Title",
		Message: "Test Message",
	})
	require.Nil(t, cmd)
}

func TestNativeBackend_Send(t *testing.T) {
	t.Parallel()

	backend := notification.NewNativeBackend(nil)

	var capturedTitle, capturedMessage string
	var capturedIcon any
	backend.SetNotifyFunc(func(title, message string, icon any) error {
		capturedTitle = title
		capturedMessage = message
		capturedIcon = icon
		return nil
	})

	cmd := backend.Send(notification.Notification{
		Title:   "Hello",
		Message: "World",
	})
	require.NotNil(t, cmd)
	msg := cmd()
	require.Nil(t, msg)
	require.Equal(t, "Hello", capturedTitle)
	require.Equal(t, "World", capturedMessage)
	require.Nil(t, capturedIcon)
}

func extractRawString(t *testing.T, cmd tea.Cmd) string {
	t.Helper()
	require.NotNil(t, cmd)

	msg := cmd()
	raw, ok := msg.(tea.RawMsg)
	require.True(t, ok)

	s, ok := raw.Msg.(string)
	require.True(t, ok)
	return s
}

func TestOSCBackend_Send(t *testing.T) {
	t.Parallel()

	icon := []byte("png")
	backend := notification.NewOSCBackend(icon)
	msg := backend.Send(notification.Notification{
		Title:   "Crush is waiting...",
		Message: "Agent's turn completed",
	})()

	want := tea.SendNotification(tea.Notification{
		Title: "Crush is waiting...",
		Body:  "Agent's turn completed",
		Icon:  icon,
	})()
	require.Equal(t, want, msg)
}

func TestBellBackend_Send(t *testing.T) {
	t.Parallel()

	backend := notification.NewBellBackend()
	s := extractRawString(t, backend.Send(notification.Notification{
		Title:   "Test",
		Message: "Ignored by bell",
	}))

	// Bell backend only sends the bell character.
	require.Equal(t, "\x07", s)
	require.NotContains(t, s, "Test")
	require.NotContains(t, s, "Ignored")
}
