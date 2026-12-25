package model

import (
	"slices"
	"strings"
	"testing"
	"unicode"

	tea "charm.land/bubbletea/v2"
	joyeditor "charm.land/superjoy/editor"
	"github.com/charmbracelet/crush/internal/permission"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// press sends one key to the UI, as the runtime would.
func press(m *UI, code rune) tea.Cmd {
	msg := tea.KeyPressMsg{Code: code}
	if unicode.IsPrint(code) {
		msg.Text = string(code)
	}
	_, cmd := m.Update(msg)
	return cmd
}

// modalUI is a busy-capable UI whose prompt is in mode.
func modalUI(t *testing.T, mode string, busy bool) (*UI, *countingWorkspace) {
	t.Helper()
	pinTTLs(t)
	ws := &countingWorkspace{ready: true, agentBusy: busy}
	m := newBusyUI(ws)
	m.promptHistory.index = -1 // as New makes it: not browsing the history
	warmCaches(m, busy)
	m.prompt.SetMode(mode)
	m.prompt.SetWidth(80)
	return m, ws
}

// In vim and Helix modes Enter breaks the line while inserting and sends
// the message only in normal mode.
func TestModalEnterSendsOnlyInNormalMode(t *testing.T) {
	for _, mode := range []string{"vim", "helix"} {
		t.Run(mode, func(t *testing.T) {
			m, _ := modalUI(t, mode, false)
			press(m, 'i')
			press(m, 'a')
			press(m, tea.KeyEnter)
			press(m, 'b')
			require.Equal(t, "a\nb", m.prompt.Value(), "enter in insert mode is a newline")
			require.False(t, m.isAgentBusy(), "enter in insert mode sends nothing")

			press(m, tea.KeyEscape)
			require.Equal(t, "NORMAL", m.prompt.ModeName())
			press(m, tea.KeyEnter)
			require.True(t, m.isAgentBusy(), "enter in normal mode sends")
			require.Empty(t, m.prompt.Value())
		})
	}
}

// A key waiting for its character takes Enter too: it never sends.
func TestModalEnterAfterPendingKeyDoesNotSend(t *testing.T) {
	for _, mode := range []string{"vim", "helix"} {
		t.Run(mode, func(t *testing.T) {
			m, _ := modalUI(t, mode, false)
			m.prompt.SetValue("abc")
			press(m, 'f')
			press(m, tea.KeyEnter)
			require.False(t, m.isAgentBusy())
			require.Equal(t, "abc", m.prompt.Value())
		})
	}
}

// In vim and Helix modes Esc leaves insert mode first; only Esc in normal
// mode arms and then cancels the running request.
func TestModalEscCancelsOnlyInNormalMode(t *testing.T) {
	for _, mode := range []string{"vim", "helix"} {
		t.Run(mode, func(t *testing.T) {
			m, ws := modalUI(t, mode, true)
			press(m, 'i')
			require.Equal(t, "INSERT", m.prompt.ModeName())

			press(m, tea.KeyEscape)
			require.Equal(t, "NORMAL", m.prompt.ModeName(), "esc leaves insert mode")
			require.False(t, m.isCanceling, "esc in insert mode does not arm the cancel")

			press(m, tea.KeyEscape)
			require.True(t, m.isCanceling, "esc in normal mode arms the cancel")
			runSequence(m, press(m, tea.KeyEscape))
			require.Equal(t, 1, ws.cancelCalls, "the second esc cancels")
		})
	}
}

// Emacs mode keeps Esc as the cancel key.
func TestEmacsEscCancels(t *testing.T) {
	m, ws := modalUI(t, "emacs", true)
	press(m, tea.KeyEscape)
	require.True(t, m.isCanceling)
	runSequence(m, press(m, tea.KeyEscape))
	require.Equal(t, 1, ws.cancelCalls)
}

// The status shows the prompt's mode before the plan or permission badge.
func TestStatusShowsEditorMode(t *testing.T) {
	m, _ := modalUI(t, "vim", false)
	st := m.status

	st.SetEditorMode("")
	require.Empty(t, st.modeBadge())

	st.SetEditorMode("NORMAL")
	require.Equal(t, "NORMAL", strings.TrimSpace(ansi.Strip(st.modeBadge())))

	st.SetMode(uiInputModePlan, permission.PermissionModeNormal)
	st.SetEditorMode("INSERT")
	badge := ansi.Strip(st.modeBadge())
	require.Less(t, strings.Index(badge, "INSERT"), strings.Index(badge, "PLAN"))
}

// The which-key popup of pending keys is drawn at the screen's far right,
// above the help. Where not all of them fit, it scrolls on ctrl+d.
func TestPromptKeyHintsDrawnAtFarRight(t *testing.T) {
	m, _ := modalUI(t, "vim", false)
	m.updateLayoutAndSize()
	press(m, 'd')

	// draw returns the lines of the screen from the popup on.
	draw := func() []string {
		scr := uv.NewScreenBuffer(m.width, m.height)
		m.drawPromptKeyHints(scr, m.layout.status)
		lines := strings.Split(ansi.Strip(scr.Render()), "\n")
		top := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "╭") })
		if top < 0 {
			return nil
		}
		require.Less(t, top, m.layout.status.Min.Y, "popup above the help")
		require.Equal(t, m.width, ansi.StringWidth(strings.TrimRight(lines[top], " ")), "popup flush with the right edge")
		return lines[top:]
	}
	popup := draw()
	require.NotEmpty(t, popup)
	left, _, _ := strings.Cut(popup[0], "╭")
	require.Greater(t, ansi.StringWidth(left), m.width/2, "popup in the right half")
	require.Contains(t, popup[1], "paragraph", "the d operator's hints")

	m.header = newHeader(m.com) // for compact mode
	m.width, m.height = 50, 14
	m.updateLayoutAndSize()
	small := draw()
	require.Contains(t, small[0], " 1–")
	require.True(t, m.scrollPromptKeyHints(tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl}))
	require.Equal(t, "O-PENDING", m.prompt.ModeName(), "scrolling keeps d pending")
	require.NotEqual(t, small, draw())

	press(m, tea.KeyEscape)
	require.Empty(t, draw(), "popup gone after esc")
}

// With the chat focused, i in a vim or Helix prompt moves the focus back
// to the prompt and enters insert mode, as after clicking a reply or
// switching sessions from the chat.
func TestModalInsertKeyFromChatFocusesPrompt(t *testing.T) {
	for _, mode := range []string{"vim", "helix"} {
		t.Run(mode, func(t *testing.T) {
			m, _ := modalUI(t, mode, false)
			m.focus = uiFocusMain
			m.prompt.Blur()
			m.chat.Focus()
			require.False(t, m.promptActive())

			press(m, 'i')
			require.Equal(t, uiFocusEditor, m.focus)
			require.True(t, m.prompt.Focused())
			require.Equal(t, "INSERT", m.prompt.ModeName())
			press(m, 'x')
			require.Equal(t, "x", m.prompt.Value(), "the i itself is not typed")
		})
	}
}

// Emacs mode keeps i in the chat for the chat.
func TestEmacsInsertKeyStaysInChat(t *testing.T) {
	m, _ := modalUI(t, "emacs", false)
	m.focus = uiFocusMain
	m.prompt.Blur()
	press(m, 'i')
	require.Equal(t, uiFocusMain, m.focus)
	require.Empty(t, m.prompt.Value())
}

// Keys reaching the prompt focus it even when a path set the UI's focus
// to the editor without focusing the prompt: blurred, it ignores keys.
func TestPromptFocusedWhenKeysReachIt(t *testing.T) {
	m, _ := modalUI(t, "vim", false)
	m.prompt.Blur()
	press(m, 'i')
	press(m, 'x')
	require.Equal(t, "x", m.prompt.Value())
}

// The mode badge, which Draw shows only for an active prompt, is hidden
// while the chat has the keys.
func TestEditorModeBadgeOnlyWhenPromptFocused(t *testing.T) {
	m, _ := modalUI(t, "vim", false)
	require.True(t, m.promptActive())
	m.focus = uiFocusMain
	m.prompt.Blur()
	require.False(t, m.promptActive())
}

// Commands that cannot work in a prompt are unbound, and their keys do
// not open joy's own prompts, which the prompt does not draw.
func TestPromptCommandsDisabled(t *testing.T) {
	require.NoError(t, joyeditor.Rebind(promptKeybinds()), "every name is joy's")

	off := promptKeybinds()
	for _, name := range []string{
		"vim.command", "helix.command-mode", "command-palette", "vim.search-forward",
		"helix.search", "helix.select-regex", "helix.shell-pipe", "helix.file-picker",
		"helix.file-explorer", "vim.git-graph", "vim.goto-definition", "find", "replace",
		"emacs.execute-extended-command", "emacs.find-file", "line-numbers", "status-bar",
	} {
		require.Contains(t, off, name)
	}
	for _, name := range []string{
		"vim.replace-char", "helix.replace", "helix.replay-macro", "emacs.digit-argument",
		"emacs.recenter-top-bottom", "helix.goto-line-start", "helix.goto-file-start",
		"emacs.kill-ring-save", "vim.search-next", "vim.open-below", "undo",
	} {
		require.NotContains(t, off, name, "%s edits or moves in the text", name)
	}

	for _, mode := range []string{"vim", "helix"} {
		for _, opener := range []rune{':', '/'} {
			p := newPromptEditor()
			p.SetMode(mode)
			p.SetValue("hello")
			pressKey(&p, opener)
			require.False(t, p.OverlayOpen(), "%s %c opens no prompt", mode, opener)
			pressKey(&p, 'i')
			require.Equal(t, "INSERT", p.ModeName(), "%s: i after %c", mode, opener)
		}
	}
}

// In vim and Helix modes Esc after recalling a prompt from the history
// leaves insert mode and keeps the recalled prompt to edit.
func TestModalEscWhileBrowsingHistory(t *testing.T) {
	for _, mode := range []string{"vim", "helix"} {
		t.Run(mode, func(t *testing.T) {
			m, _ := modalUI(t, mode, false)
			m.promptHistory.messages = []string{"recalled"}
			press(m, 'i')
			press(m, tea.KeyUp)
			require.Equal(t, "recalled", m.prompt.Value())
			require.GreaterOrEqual(t, m.promptHistory.index, 0)

			press(m, tea.KeyEscape)
			require.Equal(t, "NORMAL", m.prompt.ModeName(), "esc leaves insert mode")
			require.Equal(t, "recalled", m.prompt.Value(), "the recalled prompt stays")
			require.Equal(t, -1, m.promptHistory.index)
		})
	}
}
