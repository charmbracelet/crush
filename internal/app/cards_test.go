package app

import (
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/db"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/stretchr/testify/require"
)

// TestPluginCards has two plugins that do as they are told by events, each
// with cards of its own.
func TestPluginCards(t *testing.T) {
	t.Parallel()
	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	q := db.New(conn)
	app := &App{
		Sessions: session.NewService(q, conn),
		Messages: message.NewService(q),
		config:   config.NewTestStore(&config.Config{}),
	}
	sess, err := app.Sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	prompt, err := app.Messages.Create(t.Context(), sess.ID, message.CreateMessageParams{
		Role:  message.User,
		Parts: []message.ContentPart{message.TextContent{Text: "one/deploy"}},
	})
	require.NoError(t, err)

	const source = `
		local name = crush.plugin.name
		crush.chat.card("deploy", function() end)
		crush.on(name .. ".add", function(ev)
			ev.id, ev.err = crush.chat.add("deploy", { step = 1 }, { tell = ev.tell, session = ev.session })
		end)
		crush.on(name .. ".update", function(ev) ev.ok, ev.err = crush.chat.update(ev.id, { step = 2 }) end)
		crush.on(name .. ".remove", function(ev) ev.ok, ev.err = crush.chat.remove(ev.id) end)
	`
	m := luatest.LoadFiles(t, map[string]string{"one.lua": source, "two.lua": source}, lua.Options{}, &luatest.Fake{
		Answer: func(request any) (any, error) { return pluginHost{app}.Do(t.Context(), request) },
	})
	m.SetSession(sess.ID)
	emit := func(event string, fields lua.Event) lua.Event { return m.Emit(t.Context(), event, "", fields) }
	stored := func() []message.Message {
		t.Helper()
		msgs, err := app.Messages.List(t.Context(), sess.ID)
		require.NoError(t, err)
		return msgs
	}
	card := func(msg message.Message) message.Card {
		t.Helper()
		require.Equal(t, message.Plugin, msg.Role)
		card, ok := msg.Card()
		require.True(t, ok)
		return card
	}

	token := "ghp_" + strings.Repeat("aB3d", 9)
	id, _ := emit("one.add", lua.Event{"tell": "deployed with " + token})["id"].(string)
	msgs := stored()
	require.Len(t, msgs, 2)
	require.Equal(t, id, msgs[1].ID)
	added := card(msgs[1])
	require.Equal(t, "one/deploy", added.Kind)
	require.JSONEq(t, `{"step":1}`, string(added.Data))
	require.Contains(t, added.Tell, "deployed with ")
	require.NotContains(t, added.Tell, token, "it goes to the model")

	require.Equal(t, true, emit("one.update", lua.Event{"id": id})["ok"])
	updated := card(stored()[1])
	require.JSONEq(t, `{"step":2}`, string(updated.Data))
	require.Equal(t, added.Kind, updated.Kind)
	require.Equal(t, added.Tell, updated.Tell)

	require.Equal(t, `there is no session "gone"`, emit("one.add", lua.Event{"session": "gone"})["err"])

	// Everything that is not a card of the plugin's own is out of reach.
	before := stored()
	for name, ev := range map[string]lua.Event{
		"two.update": {"id": id},
		"two.remove": {"id": id},
		"one.update": {"id": prompt.ID},
		"one.remove": {"id": prompt.ID},
	} {
		require.Equal(t, "this plugin has no card with that id", emit(name, ev)["err"], name)
	}
	require.Equal(t, before, stored())

	require.Equal(t, true, emit("one.remove", lua.Event{"id": id})["ok"])
	require.Len(t, stored(), 1)
	for _, event := range []string{"one.update", "one.remove"} {
		require.Equal(t, "this plugin has no card with that id", emit(event, lua.Event{"id": id})["err"], event)
	}
}
