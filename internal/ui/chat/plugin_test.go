package chat

import (
	"encoding/base64"
	"image"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// syncItem syncs item until it looks as wanted.
func syncItem(t *testing.T, item PluginItem, plugins *lua.Manager, want string) {
	t.Helper()
	require.Eventually(t, func() bool {
		item.SyncPlugins(PluginSync{Plugins: plugins, Generation: 1, Width: 60, Visible: true})
		return ansi.Strip(item.Render(60)) == want
	}, 30*time.Second, time.Millisecond, "it is not %q", want)
}

// The picture of a result is part of what a plugin draws instead.
func TestPluginDrawsOverPictures(t *testing.T) {
	t.Parallel()
	plugins := luatest.Load(t, `crush.ui.draw("view", function(call) return "a picture" end)`, nil)
	sty := styles.CharmtonePantera()
	data := base64.StdEncoding.EncodeToString([]byte("pixels"))
	item := NewToolMessageItem(&sty, "m", message.ToolCall{ID: "1", Name: tools.ViewToolName, Input: `{"file_path":"a.png"}`, Finished: true},
		&message.ToolResult{ToolCallID: "1", Data: data, MIMEType: "image/png"}, false, "")
	shower := item.(ImageShower)
	shower.SetShowImages(true)
	require.NotNil(t, shower.DecodeImage())
	shower.SetImage(data, image.NewRGBA(image.Rect(0, 0, 50, 50)))
	item.Render(60)
	require.Len(t, shower.Images(60), 1)

	syncItem(t, item.(PluginItem), plugins, "  ✓ View a.png\n  \n    a picture")
	require.Empty(t, shower.Images(60))
}

// Plugins see the output of a call as the user does, without what is in it for
// the model.
func TestOutputForPlugins(t *testing.T) {
	t.Parallel()
	plugins := luatest.Load(t, `crush.ui.draw("*", function(call) return "[" .. call.output .. "]" end, { header = false })`, nil)
	sty := styles.CharmtonePantera()
	for _, tc := range []struct{ tool, content, want string }{
		{tools.BashToolName, "out\n\n<cwd>/tmp</cwd>", "  [out]"},
		{tools.BashToolName, tools.BashNoOutput, "  []"},
		{tools.ViewToolName, "<file>\n     1|one\n     2|two\n</file>", "  [one\n  two]"},
		{tools.GrepToolName, "a match", "  [a match]"},
		{"mcp_some_tool", "", "  []"},
	} {
		item := NewToolMessageItem(&sty, "m", message.ToolCall{ID: "1", Name: tc.tool, Input: "{}", Finished: true},
			&message.ToolResult{ToolCallID: "1", Content: tc.content}, false, "")
		syncItem(t, item.(PluginItem), plugins, tc.want)
	}
}

func TestCopyingACard(t *testing.T) {
	t.Parallel()
	plugins := luatest.Load(t, `
		crush.chat.card("deploy", function(data) return crush.ui.box(crush.ui.text(data.name, { bold = true }), { width = 7 }) end)
	`, nil)
	sty := styles.CharmtonePantera()
	item := NewCardItem(&sty, "1", "s", message.Card{Kind: "test/deploy", Data: []byte(`{"name":"web"}`)})
	require.Equal(t, "  deploy card of the test plugin", ansi.Strip(item.Render(60)))
	require.Equal(t, `{"name":"web"}`, item.copyText())
	syncItem(t, item, plugins, "  ╭─────╮\n  │ web │\n  ╰─────╯")
	require.Equal(t, "╭─────╮\n│ web │\n╰─────╯", item.copyText())
}

func TestNoteOfACardFits(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	item := NewCardItem(&sty, "1", "s", message.Card{Kind: "a-plugin-with-a-long-name/deploy"})
	require.Equal(t, "  deploy card…", ansi.Strip(item.Render(14)))
	require.NotPanics(t, func() { item.Render(1) })
	item = NewCardItem(&sty, "1", "s", message.Card{Kind: "test/two\n\x1b[31mlines"})
	require.Equal(t, "  two␊␛[31mlines card of the test plugin", ansi.Strip(item.Render(60)))
	item = NewCardItem(&sty, "1", "s", message.Card{})
	require.NotPanics(t, func() { item.Render(60) })
}
