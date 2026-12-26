package model

import (
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/stretchr/testify/require"
)

// A server says with the end of the run that a plugin held the prompt back.
func TestPluginOnAServerDeniesAPrompt(t *testing.T) {
	t.Parallel()
	m := newBusyUI(&countingWorkspace{ready: true})
	deny := func(reason string) (notices []util.InfoMsg) {
		m.pending.sessionID = "s1"
		_, cmd := m.Update(pubsub.Event[notify.RunComplete]{Payload: notify.RunComplete{
			SessionID: "s1", Error: reason, Denied: &notify.DeniedPrompt{Prompt: "my secret"},
		}})
		require.Empty(t, m.pending.sessionID, "the turn is over")
		for _, msg := range runCmdSync(cmd) {
			if notice, ok := msg.(util.InfoMsg); ok {
				notices = append(notices, notice)
			}
			m.Update(msg)
		}
		return notices
	}
	require.Empty(t, deny(""))
	require.Empty(t, m.textarea.Value(), "the plugin has seen to the prompt")
	require.Equal(t, []util.InfoMsg{util.NewWarnMsg("There is a key in it.")}, deny("There is a key in it."))
	require.Equal(t, "my secret", m.textarea.Value())
}

// The messages of plugins on a server look like those of plugins here.
func TestPluginOnAServerTellsTheUser(t *testing.T) {
	t.Parallel()
	m := newBusyUI(&countingWorkspace{ready: true})
	m.Update(pubsub.Event[lua.Notify]{Payload: lua.Notify{Plugin: "ci", Text: "Deployed.", Level: lua.LevelSuccess, TTL: time.Minute}})
	require.Equal(t, util.InfoMsg{Type: util.InfoTypeSuccess, Msg: "Deployed.", TTL: time.Minute}, m.status.msg)
}
