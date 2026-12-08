package model

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// newPeekDispatchItem builds a subagent dispatch item labeled "audit" with
// a message ID, so it is both a dispatch and session-navigable.
func newPeekDispatchItem(u *UI) *chat.AgentToolMessageItem {
	tc := message.ToolCall{
		ID:    "call-1",
		Name:  agent.SubagentToolName,
		Input: `{"label":"audit"}`,
	}
	item := chat.NewAgentToolMessageItem(u.com.Styles, tc, nil, false)
	item.SetMessageID("msg-1")
	return item
}

func TestPeekViewShowsSelectedSubagent(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.session = &session.Session{ID: "s1"}
	u.peekOpen = true
	u.chat.SetMessages(newPeekDispatchItem(u))
	u.chat.SetSelected(0)

	view, ok := u.peekView(80)
	require.True(t, ok)
	plain := ansi.Strip(view)
	require.Contains(t, plain, "peek")
	require.Contains(t, plain, "audit")
	require.Contains(t, plain, "no activity yet")
	require.Contains(t, plain, "esc close")
}

func TestPeekViewClosed(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.session = &session.Session{ID: "s1"}
	u.chat.SetMessages(newPeekDispatchItem(u))
	u.chat.SetSelected(0)

	u.peekOpen = false
	_, ok := u.peekView(80)
	require.False(t, ok)
}

func TestPeekViewRequiresSubagentSelection(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.session = &session.Session{ID: "s1"}
	u.peekOpen = true

	// Nothing is selected, so there is no subagent to peek at.
	_, ok := u.peekView(80)
	require.False(t, ok)
}

func TestPeekEscCloses(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.com.Workspace = &testWorkspace{}
	u.dialog = dialog.NewOverlay()
	u.keyMap = DefaultKeyMap()
	u.session = &session.Session{ID: "s1"}
	u.focus = uiFocusMain
	u.chat.SetMessages(newPeekDispatchItem(u))
	u.chat.SetSelected(0)
	u.peekOpen = true

	u.handleKeyPressMsg(tea.KeyPressMsg{Code: tea.KeyEscape})
	require.False(t, u.peekOpen)
}

func TestPeekToggleKey(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.com.Workspace = &testWorkspace{}
	u.dialog = dialog.NewOverlay()
	u.keyMap = DefaultKeyMap()
	u.session = &session.Session{ID: "s1"}
	u.focus = uiFocusMain
	u.chat.SetMessages(newPeekDispatchItem(u))
	u.chat.SetSelected(0)

	u.handleKeyPressMsg(tea.KeyPressMsg{Code: 'p', Mod: tea.ModAlt})
	require.True(t, u.peekOpen)
}
