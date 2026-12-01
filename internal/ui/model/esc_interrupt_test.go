package model

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/ui/completions"
)

func escKey() tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: tea.KeyEscape}
}

// TestEscInterruptRequiresEditorFocus pins that esc only interrupts while
// the composer has focus. With the chat focused it falls through to its
// other jobs (clear selection) instead of arming an interrupt.
func TestEscInterruptRequiresEditorFocus(t *testing.T) {
	pinTTLs(t)
	ws := &countingWorkspace{ready: true}
	m := newBusyUI(ws)
	warmCaches(m, true)

	m.focus = uiFocusMain
	m.handleKeyPressMsg(escKey())
	require.False(t, m.isCanceling, "unfocused input must not arm an interrupt")
	require.Zero(t, ws.cancelCalls)

	m.focus = uiFocusEditor
	m.handleKeyPressMsg(escKey())
	require.True(t, m.isCanceling, "focused composer arms the interrupt")
}

// TestEscInterruptYieldsToCompletions pins that an open autocomplete popup
// claims esc: the UI keeps the interrupt path from running and lets the
// popup handle the key instead.
func TestEscInterruptYieldsToCompletions(t *testing.T) {
	pinTTLs(t)
	ws := &countingWorkspace{ready: true}
	m := newBusyUI(ws)
	warmCaches(m, true)

	m.completions = completions.New(
		m.com.Styles.Completions.Normal,
		m.com.Styles.Completions.Focused,
		m.com.Styles.Completions.Match,
	)
	m.completionsOpen = true
	m.handleKeyPressMsg(escKey())
	require.False(t, m.isCanceling, "esc with a popup open must not arm an interrupt")
	require.Zero(t, ws.cancelCalls)
}

// TestEscExitsBangModeWithoutInterrupt pins that shell (bang) mode claims
// esc: it leaves shell mode instead of arming an interrupt.
func TestEscExitsBangModeWithoutInterrupt(t *testing.T) {
	pinTTLs(t)
	ws := &countingWorkspace{ready: true}
	m := newBusyUI(ws)
	warmCaches(m, true)

	m.bangMode = true
	m.handleKeyPressMsg(escKey())
	require.False(t, m.bangMode, "esc must leave shell mode")
	require.False(t, m.isCanceling, "leaving shell mode must not arm an interrupt")
	require.Zero(t, ws.cancelCalls)
}

// TestEscInterruptArmWindow pins the documented double-press window.
func TestEscInterruptArmWindow(t *testing.T) {
	require.Equal(t, 5*time.Second, cancelTimerDuration)
}

// TestEscDoublePressAbortsWithQueue pins that queued prompts no longer
// change the meaning of esc: the first press arms without touching the
// queue, and the second press aborts the run.
func TestEscDoublePressAbortsWithQueue(t *testing.T) {
	pinTTLs(t)
	ws := &countingWorkspace{ready: true, queued: []string{"a"}}
	m := newBusyUI(ws)
	warmCaches(m, true)
	m.promptQueue.SetFetched([]string{"a"})

	m.handleKeyPressMsg(escKey())
	require.True(t, m.isCanceling)
	require.Zero(t, ws.cancelCalls)
	require.Zero(t, ws.clearQueueCalls, "the first press must not clear the queue")

	m.handleKeyPressMsg(escKey())
	require.False(t, m.isCanceling)
	require.Equal(t, 1, ws.cancelCalls, "the second press aborts the run")
}
