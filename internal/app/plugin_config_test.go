package app

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/stretchr/testify/require"
)

// countingCoordinator counts how often its models and tools are set up.
type countingCoordinator struct {
	initFakeCoordinator
	updates atomic.Int32
}

func (c *countingCoordinator) UpdateModels(context.Context) error {
	c.updates.Add(1)
	return nil
}

// What a plugin changes in the config reaches everything that runs, before
// the UI hears of it.
func TestAppFollowsPluginConfig(t *testing.T) {
	app := newRunTestApp(t, "http://127.0.0.1:1")
	coordinator := &countingCoordinator{}
	app.AgentCoordinator = coordinator
	app.Skills = skills.NewManager([]*skills.Skill{{Name: "one"}, {Name: "two"}}, []*skills.Skill{{Name: "one"}, {Name: "two"}}, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	require.NoError(t, app.Sessions.SetMCPServerDisabled(ctx, "off", true))
	app.StartMCP(ctx)
	require.NoError(t, app.MCPManager.WaitForInit(ctx))

	file := filepath.Join(app.config.WorkingDir(), ".crush", "plugins", "probe.lua")
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
	require.NoError(t, os.WriteFile(file, []byte(`crush.on("probe.run", function(ev) assert(loadstring(ev.code))() end)`), 0o644))
	app.Plugins.Reload(ctx)
	require.NoError(t, app.Plugins.Plugins()[0].Err)

	events := app.Events(ctx)
	run := func(code string) {
		t.Helper()
		app.Plugins.Emit(ctx, "probe.run", "", lua.Event{"code": code})
		for {
			select {
			case ev := <-events:
				if changed, ok := ev.Payload.(pubsub.Event[proto.ConfigChanged]); ok {
					require.True(t, changed.Payload.Plugins)
					return
				}
			case <-ctx.Done():
				t.Fatalf("the app did not follow %s", code)
			}
		}
	}
	allowed := func(tool string) bool {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
		defer cancel()
		granted, _ := app.Permissions.Request(ctx, permission.CreatePermissionRequest{SessionID: "s", ToolName: tool, Action: "run"})
		return granted
	}

	require.False(t, allowed("bash"))
	run(`
		crush.config.permissions.allowed_tools = { "bash" }
		crush.config.mcp.on = { type = "stdio", command = "crush-test-no-such-command" }
		crush.config.mcp.off = { type = "stdio", command = "crush-test-no-such-command" }
		crush.config.lsp.fake = { command = "crush-test-no-such-command", filetypes = { "fake" } }
		crush.config.options.disabled_skills = { "two" }
	`)
	require.True(t, allowed("bash"))
	require.EqualValues(t, 1, coordinator.updates.Load())
	require.Eventually(t, func() bool {
		on, _ := app.MCPManager.GetState("on")
		return on.State == mcp.StateError
	}, 30*time.Second, time.Millisecond)
	_, started := app.MCPManager.GetState("off")
	require.False(t, started, "the user turned it off for this project")
	require.Contains(t, app.LSPManager.States(), "fake")
	require.Len(t, app.Skills.ActiveSkills(), 1)

	run(`crush.config.options.tui.compact_mode = true`)
	require.EqualValues(t, 1, coordinator.updates.Load(), "how the UI looks is not the agent's business")

	run(`crush.config.permissions = nil; crush.config.mcp = nil; crush.config.lsp = nil; crush.config.options = nil`)
	require.False(t, allowed("bash"))
	require.EqualValues(t, 2, coordinator.updates.Load())
	_, exists := app.MCPManager.GetState("on")
	require.False(t, exists)
	require.NotContains(t, app.LSPManager.States(), "fake")
	require.Len(t, app.Skills.ActiveSkills(), 2)
}

// listeningUI is a terminal UI that waits to hear of a changed config.
type listeningUI struct{ heard chan struct{} }

func (listeningUI) Init() tea.Cmd  { return nil }
func (listeningUI) View() tea.View { return tea.View{} }

func (ui listeningUI) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if _, ok := msg.(pubsub.Event[proto.ConfigChanged]); ok {
		close(ui.heard)
		return ui, tea.Quit
	}
	return ui, nil
}

// A UI is told to look at the config again once it listens: plugins start
// before that.
func TestUIHearsOfEarlyConfigChanges(t *testing.T) {
	app := newRunTestApp(t, "http://127.0.0.1:1")
	ui := listeningUI{heard: make(chan struct{})}
	program := tea.NewProgram(ui, tea.WithContext(t.Context()), tea.WithInput(nil), tea.WithOutput(io.Discard))
	go app.Subscribe(program)
	_, err := program.Run()
	require.NoError(t, err)
	<-ui.heard
}

// An open model picker learns of the providers that plugins add.
func TestAppAnnouncesPluginProviders(t *testing.T) {
	app := newRunTestApp(t, "http://127.0.0.1:1")
	before := app.config.Config()
	events := app.Events(t.Context())
	count := func() (refreshed int) {
		for {
			select {
			case ev := <-events:
				switch ev.Payload.(type) {
				case CatalogsRefreshedMsg:
					refreshed++
				case pubsub.Event[proto.ConfigChanged]:
					return refreshed
				}
			case <-time.After(30 * time.Second):
				t.Fatal("the app did not follow")
			}
		}
	}
	require.NoError(t, app.config.ReloadFromDisk(t.Context()))
	app.followConfig(before)
	require.Zero(t, count())

	file := filepath.Join(app.config.WorkingDir(), ".crush", "plugins", "p.lua")
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
	require.NoError(t, os.WriteFile(file, []byte(`crush.config.providers.new = {
		type = "openai-compat", base_url = "http://127.0.0.1:1", api_key = "k", models = { { id = "m" } } }`), 0o644))
	app.Plugins.Reload(t.Context())
	require.Equal(t, 1, count())
}

// A tool that a plugin allowed asks again once the plugin is turned off, even
// while crush.json can't be read.
func TestAllowedToolsEndWithThePlugin(t *testing.T) {
	app := newRunTestApp(t, "http://127.0.0.1:1", `crush.config.permissions.allowed_tools = { "bash" }`)
	allowed := func() bool {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		granted, _ := app.Permissions.Request(ctx, permission.CreatePermissionRequest{SessionID: "s", ToolName: "bash", Action: "run"})
		return granted
	}
	require.True(t, allowed())
	file := filepath.Join(app.config.WorkingDir(), "crush.json")
	good, err := os.ReadFile(file)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(file, append(good, '}'), 0o644))

	// This is what the list of plugins does.
	require.NoError(t, app.config.SetConfigField(config.ScopeGlobal, config.SettingPath("plugins", "plugin1", "disabled"), true))
	app.Plugins.SetEnabled(t.Context(), "plugin1", false)
	require.Eventually(t, func() bool { return !allowed() }, 30*time.Second, time.Millisecond)

	require.NoError(t, os.WriteFile(file, good, 0o644))
	app.Plugins.Reload(t.Context())
	require.True(t, app.Plugins.Plugins()[0].Disabled)
	require.False(t, allowed())
}
