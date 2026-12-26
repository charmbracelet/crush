package lua_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type collect = assert.CollectT

func write(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func TestNodes(t *testing.T) {
	t.Parallel()
	m, _ := load(t, "")
	text := func(s string) *lua.Node { return &lua.Node{Kind: "text", Text: s} }
	for source, want := range map[string]*lua.Node{
		`"plain"`:                              text("plain"),
		`12`:                                   text("12"),
		`nil`:                                  nil,
		`false`:                                nil,
		`crush.ui.text("hi", { bold = true })`: {Kind: "text", Text: "hi", Props: map[string]any{"bold": true}},
		`crush.ui.text { "hi", bold = true }`:  {Kind: "text", Text: "hi", Props: map[string]any{"bold": true}},
		`{ "a", nil, false, "b" }`:             {Kind: "col", Children: []*lua.Node{text("a"), text("b")}},
		`crush.ui.row { "a", crush.ui.text("b"), gap=1 }`: {Kind: "row", Props: map[string]any{"gap": 1.0}, Children: []*lua.Node{text("a"), text("b")}},
		`crush.ui.box(crush.ui.text("in"), { pad = {1, 2} })`: {
			Kind: "box", Text: "in", Props: map[string]any{"pad": [4]int{1, 2, 1, 2}},
		},
	} {
		view, err := m.NewTestView("test", source)
		require.NoError(t, err, source)
		require.Equal(t, want, view.Node(10, 10), source)
	}
	for source, want := range map[string]string{
		`true`:                               "not a boolean",
		`{ io.stdin }`:                       "not userdata",
		`crush.ui.text("x", { fg = print })`: "crush.ui.text: fg must be a color, not a function",
	} {
		_, err := m.NewTestView("test", source)
		require.ErrorContains(t, err, want, source)
	}
}

func TestViewFollowsTheState(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `
		count = 0
		crush.on("count.up", function() count = count + 1 end)
	`)
	view, err := m.NewTestView("test", `function(w, h) return count .. " in " .. w .. "x" .. h end`)
	require.NoError(t, err)
	require.Nil(t, view.Node(10, 2), "the first frame must not wait for Lua")

	shows := func(want string, w, h int) {
		t.Helper()
		require.EventuallyWithT(t, func(c *collect) {
			node := view.Node(w, h)
			if assert.NotNil(c, node) {
				assert.Equal(c, want, node.Text)
			}
		}, 30*time.Second, time.Millisecond)
	}
	shows("0 in 10x2", 10, 2)
	m.Emit(t.Context(), "count.up", "", lua.Event{})
	shows("1 in 10x2", 10, 2)
	shows("1 in 20x2", 20, 2)

	// Each of these asked for a frame. Code that changes nothing on screen
	// must not.
	const frames = 3
	require.Eventually(t, func() bool { return ui.Redraws() == frames }, 30*time.Second, time.Millisecond)
	node := view.Node(20, 2)
	m.Emit(t.Context(), "nothing.here", "", lua.Event{})
	m.Emit(t.Context(), "start.now", "", lua.Event{})
	time.Sleep(20 * time.Millisecond)
	require.Equal(t, frames, ui.Redraws())
	require.Same(t, node, view.Node(20, 2))
}

func TestViewMustNotWait(t *testing.T) {
	t.Parallel()
	m, ui := load(t, "")
	view, err := m.NewTestView("test", `function() crush.sleep(1) return "never" end`)
	require.NoError(t, err)
	require.Nil(t, view.Node(1, 1))
	require.EventuallyWithT(t, func(c *collect) {
		messages := ui.Messages()
		if assert.Len(c, messages, 1) {
			assert.Contains(c, messages[0], "test: the test view failed")
			assert.Contains(c, messages[0], "a view can't do")
		}
	}, 30*time.Second, time.Millisecond)
}

// Drawing must not take long, but other code of the plugin may.
func TestViewWaitsForOtherCode(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `crush.on("work.long", function() crush.notify("working") stuck() end)`)
	done := make(chan struct{})
	m.AddStuck("test", done)
	view, err := m.NewTestView("test", `function() return "fine" end`)
	require.NoError(t, err)
	go m.Emit(context.Background(), "work.long", "", lua.Event{})
	ui.WaitMessages(t, "working")
	require.Nil(t, view.Node(5, 1))
	time.Sleep(2500 * time.Millisecond)
	close(done)
	require.Eventually(t, func() bool { return view.Node(5, 1) != nil }, 30*time.Second, time.Millisecond)
	ui.WaitMessages(t, "working")
}

func TestBrokenViewKeepsItsLastDrawing(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `
		broken = false
		crush.on("break.it", function() broken = true end)
	`)
	view, err := m.NewTestView("test", `function() if broken then error("oops") end return "fine" end`)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return view.Node(5, 1) != nil }, 30*time.Second, time.Millisecond)
	m.Emit(t.Context(), "break.it", "", lua.Event{})
	m.Emit(t.Context(), "break.it", "", lua.Event{})
	require.Eventually(t, func() bool { return len(ui.Messages()) > 0 }, 30*time.Second, time.Millisecond)
	require.Equal(t, "fine", view.Node(5, 1).Text)
	time.Sleep(20 * time.Millisecond)
	require.Len(t, ui.Messages(), 1, "the same error must not be shown over and over")
}
