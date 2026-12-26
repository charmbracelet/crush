package lua_test

import (
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The plugins that Crush's own skill shows as examples have to work: they load,
// start, and everything that they draw comes out.
func TestExamples(t *testing.T) {
	t.Parallel()
	const dir = "builtin/crush-plugins/examples"
	entries, err := fs.ReadDir(skills.BuiltinFS(), dir)
	require.NoError(t, err)
	require.NotEmpty(t, entries)
	for _, entry := range entries {
		t.Run(entry.Name(), func(t *testing.T) {
			t.Parallel()
			source, err := fs.ReadFile(skills.BuiltinFS(), dir+"/"+entry.Name())
			require.NoError(t, err)

			programs := make(chan *lua.Program, 1)
			ui := &luatest.Fake{Answer: func(request any) (any, error) {
				if program, ok := request.(*lua.Program); ok {
					programs <- program
					<-program.Done()
				}
				return nil, nil
			}}
			m := luatest.LoadFiles(t, map[string]string{entry.Name(): string(source)}, lua.Options{}, ui)
			info := m.Plugins()[0]
			require.NoError(t, info.Err)
			if entry.Name() != "router.lua" && entry.Name() != "vim.lua" {
				require.NotEmpty(t, info.Summary())
			}

			draws := func(view *lua.View) {
				t.Helper()
				require.Eventuallyf(t, func() bool { return view.Node(80, 24) != nil }, 30*time.Second, time.Millisecond, "it draws nothing: %q", ui.Messages())
			}
			for _, panel := range m.Panels() {
				if panel.Region != lua.RegionStatus {
					draws(panel.View)
				}
			}
			switch command := strings.TrimSuffix(entry.Name(), ".lua"); command {
			case "files", "gallery", "snake":
				m.RunCommand(command, "", nil)
				program := <-programs
				for range 8 {
					draws(program.View())
					program.Send(lua.Event{"type": "key", "key": "tab", "text": "", "action": "press"})
				}
				program.Close()
			}
			require.Empty(t, ui.Messages(), "it failed")
		})
	}
}

// Other plugins start out as copies of the examples, so what they decide has to
// be right too.
func TestWhatExamplesDo(t *testing.T) {
	t.Parallel()
	example := func(name, before string) *lua.Manager {
		source, err := fs.ReadFile(skills.BuiltinFS(), "builtin/crush-plugins/examples/"+name)
		require.NoError(t, err)
		m := luatest.LoadFiles(t, map[string]string{name: before + string(source)}, lua.Options{}, &luatest.Fake{})
		require.NoError(t, m.Plugins()[0].Err)
		return m
	}

	guard := example("guard.lua", "")
	for _, call := range []struct {
		tool   string
		input  map[string]any
		denied bool
	}{
		{"view", map[string]any{"file_path": "/app/.env"}, true},
		{"view", map[string]any{"file_path": "/app/.ENV"}, true}, // The same file on macOS and Windows.
		{"grep", map[string]any{"pattern": "KEY", "include": ".env"}, true},
		{"bash", map[string]any{"command": "cat .env"}, true},
		{"terminal", map[string]any{"text": "cat .env"}, true},
		{"mcp__notes__add", map[string]any{"text": "Copy .env.example"}, false},
		{"terminal", map[string]any{"text": "git push"}, true}, // Nobody says yes.
		{"bash", map[string]any{"command": "git pull"}, false},
	} {
		ev := guard.Emit(t.Context(), lua.EventPreToolUse, call.tool, lua.Event{"tool": call.tool, "input": call.input})
		require.Equal(t, call.denied, ev.Denied(), call)
	}

	issues := example("issues.lua", `rawset(crush, "sh", function() return { ok = true, stdout = "https://x.y" } end) `)
	const rest = ", `#22`, `` ` #33 ``.\n```css\ncolor: #444; /* ` */\n```\n"
	links := draw(issues.Rewriters("assistant")[0], lua.ChatText{Text: "See #1" + rest + "Not #5", Version: 1})
	require.EventuallyWithT(t, func(c *collect) {
		text, _ := links.Rewritten()
		require.Equal(c, "See [#1](https://x.y/issues/1)"+rest+"Not [#5](https://x.y/issues/5)", text)
	}, 30*time.Second, time.Millisecond)

	compact := example("compact.lua", `rawset(crush, "cwd", [[C:\app]]) `).ToolDrawers("bash")[0]
	for input, subject := range map[string]string{
		`{"file_path": "C:\\app\\sub\\a.go"}`:    `sub\a.go`,
		`{"file_path": "C:/app/a.go"}`:           "a.go",
		`{"file_path": "C:\\app2\\a.go"}`:        `C:\app2\a.go`,
		`{"command": "make\nmake test"}`:         "make …",
		`{"command": ["make"], "where": "here"}`: "here",
		`{"count": 1}`:                           "",
	} {
		call := draw(compact, lua.ChatCall{Name: "bash", Status: "done", Input: input})
		require.EventuallyWithT(t, func(c *collect) {
			node, _ := call.Answer(20)
			if assert.NotNil(c, node) {
				require.Equal(c, subject, node.Children[2].Text)
			}
		}, 30*time.Second, time.Millisecond)
	}
}
