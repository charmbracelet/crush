package config_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// luaProject is a project with Lua plugins, away from the user's own config.
// One of the plugins, "probe", runs the code that a test hands it.
type luaProject struct {
	t                *testing.T
	workDir, dataDir string
	ui               luatest.Fake
}

func newLuaProject(t *testing.T) *luaProject {
	workDir, dataDir := isolateReloadEnv(t)
	t.Setenv("CRUSH_DISABLE_PROVIDER_AUTO_UPDATE", "1")
	p := &luaProject{t: t, workDir: workDir, dataDir: dataDir}
	p.plugin("probe", `crush.on("probe.run", function(ev) ev.results = { pcall(loadstring(ev.code)) } end)`)
	return p
}

// write puts a file into the project, or elsewhere if name is absolute.
func (p *luaProject) write(name, content string) {
	p.t.Helper()
	if !filepath.IsAbs(name) {
		name = filepath.Join(p.workDir, name)
	}
	require.NoError(p.t, os.MkdirAll(filepath.Dir(name), 0o755))
	require.NoError(p.t, os.WriteFile(name, []byte(content), 0o644))
}

func (p *luaProject) plugin(name, source string) {
	p.t.Helper()
	p.write(filepath.Join(".crush", "plugins", name+".lua"), source)
}

// load loads the config, and the plugins with it, and starts those. Their
// messages to the user are in p.ui.
func (p *luaProject) load(flags ...config.PluginFlags) *config.ConfigStore {
	p.t.Helper()
	store, err := p.tryLoad(flags...)
	require.NoError(p.t, err)
	store.Plugins().Start()
	return store
}

func (p *luaProject) tryLoad(flags ...config.PluginFlags) (*config.ConfigStore, error) {
	ctx := lua.WithInteractive(p.t.Context())
	for _, f := range flags {
		ctx = config.WithPluginFlags(ctx, f)
	}
	store, err := config.Load(ctx, p.workDir, p.dataDir, false)
	if err != nil {
		return nil, err
	}
	p.t.Cleanup(store.Plugins().Close)
	store.Plugins().AttachUI(&p.ui)
	return store, nil
}

// remove deletes a plugin.
func (p *luaProject) remove(name string) {
	p.t.Helper()
	require.NoError(p.t, os.Remove(filepath.Join(p.workDir, ".crush", "plugins", name+".lua")))
}

// told waits until the user got a message for each of want, which it has to
// contain, and no others.
func (p *luaProject) told(want ...string) {
	p.t.Helper()
	require.EventuallyWithT(p.t, func(c *assert.CollectT) {
		messages := p.ui.Messages()
		if assert.Len(c, messages, len(want), "%q", messages) {
			for i, message := range messages {
				assert.Contains(c, message, want[i])
			}
		}
	}, 30*time.Second, time.Millisecond)
}

// saved returns what the user's config file has at a path.
func (p *luaProject) saved(path string) gjson.Result {
	p.t.Helper()
	data, err := os.ReadFile(config.GlobalConfigData())
	if os.IsNotExist(err) {
		return gjson.Result{}
	}
	require.NoError(p.t, err)
	return gjson.GetBytes(data, path)
}

// run runs Lua code in the probe and returns its first result, or the error
// it raised. What it changed in the config is in effect by then.
func run(t *testing.T, store *config.ConfigStore, code string) any {
	t.Helper()
	ev := store.Plugins().Emit(t.Context(), "probe.run", "", lua.Event{"code": code})
	results, _ := ev["results"].([]any)
	require.NotEmpty(t, results, "the probe did not run")
	if len(results) == 1 {
		return nil
	}
	return results[1]
}

// info returns what the plugin list says about a plugin.
func info(t *testing.T, store *config.ConfigStore, name string) lua.Info {
	t.Helper()
	all := store.Plugins().Plugins()
	i := slices.IndexFunc(all, func(p lua.Info) bool { return p.Name == name })
	require.GreaterOrEqual(t, i, 0, "there is no plugin %s", name)
	return all[i]
}

// brokenProvider is one that Crush can't set up.
const brokenProvider = `{
	type = "anthropic", base_url = "http://127.0.0.1:1", api_key = "k", models = { { id = "m" } },
	gateway = { request = "][", response = "." },
}`

const hereProvider = `{
	type = "openai-compat", base_url = "http://127.0.0.1:1/v1", api_key = "$HERE_KEY",
	models = { { id = "m", name = "M", context_window = 1000, default_max_tokens = 100 } },
}`

// What a plugin's file assigns is there before Crush uses any of it.
func TestPluginConfigAtLoad(t *testing.T) {
	p := newLuaProject(t)
	p.write("crush.json", `{
		"options": {"tui": {"compact_mode": true, "diff_mode": "unified"}},
		"permissions": {"allowed_tools": ["view"]},
		"mcp": {"mine": {"type": "stdio", "command": "true", "disabled": true}}
	}`)
	p.plugin("setup", `
		local config = crush.config
		config.env = { HERE_KEY = "secret" }
		config.providers.here = `+hereProvider+`
		config.models.large = { provider = "here", model = "m" }
		config.mcp.docs = { type = "http", url = "http://127.0.0.1:1", disabled = true }
		config.lsp.gopls = { args = { "-v" } }
		config.hooks.pre_tool_use = { { matcher = "^bash$", command = "true" } }
		local allowed = config.permissions.allowed_tools
		table.insert(allowed, "bash")
		config.permissions.allowed_tools = allowed
		config.options.tui.diff_mode = "split"
		config.options.disabled_tools = { "sourcegraph" }
	`)
	store := p.load()
	require.NoError(t, info(t, store, "setup").Err)

	check := func(t *testing.T) {
		cfg := store.Config()
		require.Equal(t, "split", cfg.Options.TUI.DiffMode)
		require.True(t, cfg.Options.TUI.CompactMode, "what the plugin left alone stays")
		require.Equal(t, []string{"view", "bash"}, cfg.Permissions.AllowedTools)
		require.Contains(t, cfg.MCP, "mine")
		require.Equal(t, "http://127.0.0.1:1", cfg.MCP["docs"].URL)
		require.Equal(t, []string{"-v"}, cfg.LSP["gopls"].Args)
		require.Equal(t, "gopls", cfg.LSP["gopls"].Command, "defaults apply to it as to the user's")
		require.Len(t, cfg.Hooks["PreToolUse"], 1, "other spellings of an event work too")
		require.NotNil(t, cfg.GetModel("here", "m"), "the provider is set up")
		require.Equal(t, "m", cfg.Models[config.SelectedModelTypeLarge].Model)
		require.NotContains(t, cfg.Agents[config.AgentCoder].AllowedTools, "sourcegraph")
		require.Contains(t, store.Env(), "HERE_KEY=secret")
		key, err := store.Resolve(mustGet(t, cfg, "here").APIKey)
		require.NoError(t, err)
		require.Equal(t, "secret", key)
	}
	check(t)
	require.Empty(t, p.ui.Messages())

	t.Run("a reload of the files keeps it", func(t *testing.T) {
		p.write("crush.json", `{"options": {"tui": {"compact_mode": true, "scrollbar": "never"}}, "permissions": {"allowed_tools": ["edit"]},
			"mcp": {"mine": {"type": "stdio", "command": "true", "disabled": true}}}`)
		require.NoError(t, store.ReloadFromDisk(t.Context()))
		require.Equal(t, "never", store.Config().Options.TUI.Scrollbar)
		check(t)
	})
	t.Run("it goes when the plugin does", func(t *testing.T) {
		require.NoError(t, os.Remove(filepath.Join(p.workDir, ".crush", "plugins", "setup.lua")))
		store.Plugins().Reload(t.Context())
		cfg := store.Config()
		require.Empty(t, cfg.Options.TUI.DiffMode)
		require.Equal(t, []string{"edit"}, cfg.Permissions.AllowedTools)
		require.NotContains(t, cfg.MCP, "docs")
		require.NotContains(t, cfg.LSP, "gopls")
		require.Empty(t, cfg.Hooks)
		require.Nil(t, cfg.GetModel("here", "m"))
		require.NotContains(t, store.Env(), "HERE_KEY=secret")
	})
}

func mustGet(t *testing.T, cfg *config.Config, provider string) config.ProviderConfig {
	t.Helper()
	pc, ok := cfg.Providers.Get(provider)
	require.True(t, ok, "there is no provider %s", provider)
	return pc
}

// Handlers read what they assigned at once, and all of it takes effect
// together when they are done.
func TestPluginConfigInHandler(t *testing.T) {
	p := newLuaProject(t)
	store := p.load()
	var changes []*config.Config
	store.OnPluginChange(func(before *config.Config) { changes = append(changes, before) })
	before := store.Config()

	require.Equal(t, "split true 5", run(t, store, `
		local tui = crush.config.options.tui
		tui.diff_mode, tui.compact_mode = "split", true
		crush.config.options.request_timeout = 5
		return tui.diff_mode .. " " .. tostring(tui.compact_mode) .. " " .. crush.config.options.request_timeout
	`))
	after := store.Config()
	require.Equal(t, []*config.Config{before}, changes, "one change for three assignments")
	require.Equal(t, "split", after.Options.TUI.DiffMode)
	require.True(t, after.Options.TUI.CompactMode)
	require.Equal(t, 5*time.Second, after.Options.GetRequestTimeout())

	run(t, store, `crush.config.options.tui.diff_mode = "split"; return crush.config.options.debug`)
	require.Same(t, after, store.Config(), "nothing changed, so nothing reloads")
	require.Len(t, changes, 1)

	require.Equal(t, true, run(t, store, `
		crush.config.options.tui.transparent = true
		crush.sleep(0.01)
		return crush.config.options.tui.transparent
	`))
	require.Len(t, changes, 2, "what comes before a wait does not wait for the rest")
	require.True(t, store.Config().Options.TUI.IsTransparent())
	require.Equal(t, "split", store.Config().Options.TUI.DiffMode)
}

func TestReadPluginConfig(t *testing.T) {
	p := newLuaProject(t)
	p.write("crush.json", `{
		"options": {"debug": true, "request_timeout": 7, "tui": {"compact_mode": true}},
		"mcp": {"a.b": {"type": "http", "url": "http://x", "disabled": true, "headers": {"X": "1"}}, "c": {"type": "http", "url": "http://y", "disabled": true}},
		"permissions": {"allowed_tools": ["view", "ls"]}
	}`)
	store := p.load()
	for code, want := range map[string]any{
		`return crush.config.options.debug`:                                                    true,
		`return crush.config.options.debug_lsp`:                                                false,
		`return crush.config.options.request_timeout`:                                          7.0,
		`return crush.config.options.max_background_jobs`:                                      nil,
		`return crush.config.options.tui().compact_mode`:                                       true,
		`return crush.config.mcp["a.b"].headers.X`:                                             "1",
		`return crush.config.mcp.nope.url`:                                                     nil,
		`return crush.config.lsp()`:                                                            map[string]any{},
		`return crush.config.permissions.allowed_tools`:                                        []any{"view", "ls"},
		`return crush.config.optoins.debug`:                                                    nil,
		`return crush.config.nothing.like`:                                                     nil,
		`local n = {}; for name in pairs(crush.config.mcp()) do n[#n+1] = name end; return #n`: 2.0,
		`local l = crush.config.permissions.allowed_tools; l[1] = "x"; l[3] = "y"; return #l`:  3.0,
		`local c = crush.config.mcp(); c.c.url = "http://z"; return crush.config.mcp.c.url`:    "http://y",
		`return crush.config.mcp.c == nil`:                                                     false,
		`return (pcall(pairs, crush.config.mcp))`:                                              false,
	} {
		require.Equal(t, want, run(t, store, code), code)
	}
	require.Equal(t, "http://y", run(t, store, `crush.config.mcp.d = crush.config.mcp.c; return crush.config.mcp.d.url`), "one section can be copied to another")
	require.Equal(t, "http://y", store.Config().MCP["d"].URL)
}

// A mistake is an error in the plugin's code that says what is wrong, and
// changes nothing.
func TestWrongPluginConfig(t *testing.T) {
	p := newLuaProject(t)
	p.write("crush.json", `{"options": {"debug": true}}`)
	store := p.load()
	before := store.Config()
	for code, want := range map[string]string{
		`crush.config.optoins.debug = true`:                        `there is no "optoins" in crush.config (did you mean "options"?)`,
		`crush.config.optoins.tui.compact_mode = true`:             `there is no "optoins" in crush.config (did you mean "options"?)`,
		`crush.config.nothing.like = true`:                         `there is no "nothing" in crush.config; the names are `,
		`crush.config.options.tui.compact = true`:                  `there is no "compact" in crush.config.options.tui; the names are active_theme, compact_mode, `,
		`crush.config.options.tui.compact_mod = true`:              `(did you mean "compact_mode"?)`,
		`crush.config.options.tui = { compact_mod = true }`:        `there is no "compact_mod" in crush.config.options.tui (did you mean "compact_mode"?)`,
		`crush.config.options.tui.compact_mode = "yes"`:            `crush.config.options.tui.compact_mode must be true or false, not a string`,
		`crush.config.options.tui.diff_mode = "side"`:              `crush.config.options.tui.diff_mode can't be "side", only unified, split`,
		`crush.config.options.request_timeout = 1.5`:               `crush.config.options.request_timeout must be a whole number, not 1.5`,
		`crush.config.options.request_timeout = 1e300`:             `must be a whole number, not 1e+300`,
		`crush.config.options.request_timeout = 0/0`:               `must be a whole number`,
		`crush.config.options.tui.scroll_speed = 1/0`:              `crush.config.options.tui.scroll_speed`,
		`crush.config.options.tui = { "a" }`:                       `crush.config.options.tui must be a table with names, not a list`,
		`crush.config.options.tui = true`:                          `crush.config.options.tui must be a table with names, not true`,
		`crush.config.permissions.allowed_tools = { "a", 5 }`:      `crush.config.permissions.allowed_tools[2] must be a string, not 5`,
		`crush.config.permissions.allowed_tools = "a"`:             `crush.config.permissions.allowed_tools must be a list, not a string`,
		`crush.config.mcp.a = { type = "htp" }`:                    `crush.config.mcp.a.type can't be "htp", only stdio, sse, http`,
		`crush.config.mcp.a = { typ = "http" }`:                    `there is no "typ" in crush.config.mcp.a (did you mean "type"?)`,
		`crush.config.providers.x = { models = { { idd = "" } } }`: `there is no "idd" in crush.config.providers.x.models[1]`,
		`crush.config.options.debug = print`:                       `crush.config.options.debug: `,
		`crush.config.options.debug.x = true`:                      `attempt to index`,
		`crush.config.options.default_mode = "yes"`:                `can't be "yes", only normal, auto, yolo, sysadmin, plan`,
		`crush.config.options.auto_summarize_threshold = 200`:      `auto_summarize_threshold`,
		`crush.config.hooks.Nope = { { command = "x" } }`:          `hook Nope: unknown event`,
		`crush.config.hooks.PreToolUse = { { matcher = "x" } }`:    `command is required`,
		`crush.config.models.big = { model = "x" }`:                `there is no "big" in crush.config.models; the names are large and small`,
		`crush.config.options = { data_directory = "/x" }`:         `set it in crush.json or with --data-dir`,
		`crush.config.mpc()`:                                       `there is no "mpc" in crush.config (did you mean "mcp"?)`,
		`crush.save_config("options.tui.compact", true)`:           `there is no "compact" in crush.config.options.tui`,
		`crush.save_config("options.debug.x", true)`:               `crush.config.options.debug is a value, it has no "x"`,
		`crush.save_config("", true)`:                              `there is no "" in crush.config`,
	} {
		require.Contains(t, run(t, store, code), want, code)
	}
	require.Same(t, before, store.Config())
	require.Empty(t, p.saved("@this").Raw)
}

func TestTakeBackPluginConfig(t *testing.T) {
	p := newLuaProject(t)
	p.write("crush.json", `{"mcp": {"mine": {"type": "http", "url": "http://mine", "disabled": true}}, "options": {"tui": {"diff_mode": "unified"}}}`)
	p.plugin("other", `
		crush.config.options.tui = { diff_mode = "split", scrollbar = "never" }
		crush.config.mcp = { theirs = { type = "http", url = "http://theirs", disabled = true }, mine = { url = "http://other" } }
	`)
	store := p.load()
	require.Equal(t, "http://other", store.Config().MCP["mine"].URL)

	require.Equal(t, "http://mine", run(t, store, `
		crush.config.options.tui.diff_mode = nil
		crush.config.mcp.mine = nil
		return crush.config.mcp.mine.url
	`))
	cfg := store.Config()
	require.Equal(t, "unified", cfg.Options.TUI.DiffMode, "back to what the user set")
	require.Equal(t, "never", cfg.Options.TUI.Scrollbar, "what is next to it stays")
	require.Equal(t, "http://mine", cfg.MCP["mine"].URL)
	require.Contains(t, cfg.MCP, "theirs")

	run(t, store, `crush.config.mcp = nil; crush.config.options = nil`)
	cfg = store.Config()
	require.NotContains(t, cfg.MCP, "theirs")
	require.Contains(t, cfg.MCP, "mine", "a plugin can't take back what the user set")
	require.Equal(t, config.ScrollbarDefault, cfg.Options.TUI.Scrollbar)
}

// A change that Crush can't work with is undone as a whole, and the next one
// works.
func TestPluginConfigThatDoesNotWork(t *testing.T) {
	t.Run("in a handler", func(t *testing.T) {
		p := newLuaProject(t)
		store := p.load()
		before := store.Config()
		run(t, store, `crush.config.providers.here = `+brokenProvider+` crush.config.options.debug = true`)
		require.Same(t, before, store.Config())
		require.Equal(t, false, run(t, store, `return crush.config.options.debug`))
		p.told("probe: what it set in crush.config is not in effect: invalid gateway adapter for provider here")

		run(t, store, `crush.config.options.debug = true`)
		require.True(t, store.Config().Options.Debug)
	})
	t.Run("in a file", func(t *testing.T) {
		p := newLuaProject(t)
		p.plugin("broken", `crush.config.providers.here = `+brokenProvider)
		p.plugin("halfway", `crush.config.options.debug = true; error("oops")`)
		store := p.load()
		require.False(t, store.Config().Options.Debug, "a plugin that does not load changes nothing")
		_, ok := store.Config().Providers.Get("here")
		require.False(t, ok, "Crush starts without it")
		p.told("broken: what it set in crush.config is not in effect: ", "Plugin halfway did not load, see Plugins in the palette: ")

		run(t, store, `crush.config.options.debug = true`)
		require.True(t, store.Config().Options.Debug)
	})
	t.Run("after something that did", func(t *testing.T) {
		p := newLuaProject(t)
		p.write("crush.json", `{"permissions": {"allowed_tools": ["view"]}}`)
		p.plugin("other", `crush.config.options.tui.scrollbar = "never"`)
		store := p.load()
		run(t, store, `crush.config.permissions = { allowed_tools = { "bash" }, safe_commands = { "true" } }; crush.config.options.tui.diff_mode = "split"`)
		require.Equal(t, []string{"bash"}, store.Config().Permissions.AllowedTools)

		run(t, store, `
			crush.config.permissions.allowed_tools = nil
			crush.config.options.tui.diff_mode = "unified"
			crush.config.options.tui.scrollbar = nil
			crush.config.options.debug = true
			crush.config.providers.here = `+brokenProvider)
		cfg := store.Config()
		require.Equal(t, "split", cfg.Options.TUI.DiffMode, "what worked before is back")
		require.False(t, cfg.Options.Debug)
		require.Equal(t, []string{"view"}, cfg.Permissions.AllowedTools, "what was taken back is not")
		require.Equal(t, []string{"true"}, cfg.Permissions.SafeCommands)
		require.Equal(t, config.ScrollbarDefault, cfg.Options.TUI.Scrollbar, "nor is that of another plugin")
		p.told("probe: its last change to crush.config is not in effect: ")
	})
}

// One plugin's mistake costs only that plugin what it set.
func TestOnePluginsMistakeLeavesTheOthersAlone(t *testing.T) {
	const guard = `
		crush.config.options.disabled_tools = { "bash" }
		crush.config.hooks.pre_tool_use = { { matcher = "^edit$", command = "exit 2" } }
		crush.config.options.tui.diff_mode = "split"`
	p := newLuaProject(t)
	// The file counts how often the providers are set up.
	p.write("crush.json", `{"providers": {"mine": {"type": "openai-compat", "base_url": "http://127.0.0.1:1/v1", "api_key": "k",
		"extra_headers": {"X-Count": "$(echo x >> count; echo x)"}, "models": [{"id": "m"}]}}}`)
	setups := func() int {
		data, err := os.ReadFile(filepath.Join(p.workDir, "count"))
		require.NoError(t, err)
		return len(data) / 2
	}
	guarded := func(store *config.ConfigStore) {
		t.Helper()
		cfg := store.Config()
		require.Equal(t, []string{"bash"}, cfg.Options.DisabledTools)
		require.Len(t, cfg.Hooks["PreToolUse"], 1)
		require.NotContains(t, cfg.Agents[config.AgentCoder].AllowedTools, "bash")
	}
	p.plugin("a_guard", guard)
	p.plugin("late", `crush.config.options.tui.diff_mode = "unified"`)
	_, err := p.tryLoad()
	require.NoError(t, err)
	require.Equal(t, 1, setups(), "a start without mistakes takes no longer")

	p.plugin("broken", `crush.config.providers.here = `+brokenProvider+` crush.config.options.debug = true`)
	p.plugin("broken2", `crush.config.providers.there = `+brokenProvider)
	store, err := p.tryLoad()
	require.NoError(t, err)
	guarded(store)
	require.Equal(t, "unified", store.Config().Options.TUI.DiffMode, "the last one still wins")
	require.False(t, store.Config().Options.Debug)
	require.ErrorContains(t, info(t, store, "broken").ConfigErr, "provider here")
	require.NoError(t, info(t, store, "a_guard").ConfigErr)

	// Nobody tries that again before something changes.
	before := setups()
	store.Plugins().Start()
	run(t, store, `return 1`)
	require.Equal(t, before, setups())
	notInEffect := []string{"broken: what it set in crush.config is not in effect: ", "broken2: what it set in crush.config is not in effect: "}
	p.told(notInEffect...)
	run(t, store, `crush.config.options.request_timeout = 5`)
	require.Equal(t, before+1, setups())
	guarded(store)

	t.Run("a handler", func(t *testing.T) {
		before := setups()
		run(t, store, `crush.config.providers.here = `+brokenProvider)
		run(t, store, `return 1`)
		require.LessOrEqual(t, setups(), before+2)
		guarded(store)
		p.told(append(notInEffect, "probe: its last change to crush.config is not in effect: ")...)
	})
	t.Run("a reload", func(t *testing.T) {
		p.ui.Forget()
		p.plugin("a_guard", guard+` crush.config.options.debug = true`)
		store.Plugins().Reload(t.Context())
		guarded(store)
		require.True(t, store.Config().Options.Debug)
		p.told(notInEffect...)

		p.remove("broken")
		p.remove("broken2")
		store.Plugins().Reload(t.Context())
		guarded(store)
		p.told(notInEffect...)
	})
}

// What a plugin set ends with it, whatever else is wrong at the time.
func TestPluginConfigEndsWithThePlugin(t *testing.T) {
	const crushJSON = `{"permissions": {"allowed_tools": ["view"]}, "options": {"disable_default_providers": true}, "providers": {
		"mine": {"type": "openai-compat", "base_url": "http://127.0.0.1:1/v1", "api_key": "k", "extra_headers": {"X-Key": "$(cat key)"}, "models": [{"id": "m"}]},
		"other": {"type": "openai-compat", "base_url": "http://127.0.0.1:1/v1", "api_key": "k", "models": [{"id": "o"}]}
	}}`
	start := func(t *testing.T) (*luaProject, *config.ConfigStore) {
		p := newLuaProject(t)
		p.write("key", "secret")
		p.write("crush.json", crushJSON)
		p.plugin("setup", `crush.config.permissions.allowed_tools = { "bash" }`)
		store := p.load()
		require.Equal(t, []string{"bash"}, store.Config().Permissions.AllowedTools)
		return p, store
	}
	// turnOff is what the list of plugins does.
	turnOff := func(t *testing.T, store *config.ConfigStore) {
		t.Helper()
		require.NoError(t, store.SetConfigField(config.ScopeGlobal, "plugins.setup.disabled", true))
		store.Plugins().SetEnabled(t.Context(), "setup", false)
		require.True(t, info(t, store, "setup").Disabled)
		require.Equal(t, []string{"view"}, store.Config().Permissions.AllowedTools)
	}
	t.Run("crush.json has a typo", func(t *testing.T) {
		p, store := start(t)
		require.NoError(t, store.SetCompactMode(config.ScopeGlobal, true))
		p.write("crush.json", `{"permissions": {`)
		turnOff(t, store)
		require.True(t, store.Config().Options.TUI.CompactMode, "what the user did since the file was read stays")
		p.told("The configuration did not reload: failed to reload config: invalid JSON in config file")

		// Plugins go on, and nobody hears of the typo each time.
		run(t, store, `crush.config.options.request_timeout = 5`)
		require.Equal(t, 5*time.Second, store.Config().Options.GetRequestTimeout())
		p.told("The configuration did not reload: ")

		store.Plugins().Reload(t.Context())
		require.True(t, info(t, store, "setup").Disabled, "the user turned it off")
		require.Equal(t, []string{"view"}, store.Config().Permissions.AllowedTools)
		p.told("The configuration did not reload: ", "The configuration did not reload: ")

		p.write("crush.json", crushJSON)
		store.Plugins().Reload(t.Context())
		require.True(t, info(t, store, "setup").Disabled)
		require.Equal(t, []string{"view"}, store.Config().Permissions.AllowedTools)
	})
	t.Run("a provider can't be set up anymore", func(t *testing.T) {
		p, store := start(t)
		p.plugin("setup", `
			crush.config.permissions.allowed_tools = { "bash" }
			crush.config.env = { HERE_KEY = "k" }
			crush.config.providers = { here = `+hereProvider+`, other = { base_url = "http://theirs/v1" } }
			crush.config.models.large = { provider = "here", model = "m" }`)
		store.Plugins().Reload(t.Context())
		require.Equal(t, "here", store.Config().Models[config.SelectedModelTypeLarge].Provider)

		require.NoError(t, os.Remove(filepath.Join(p.workDir, "key")))
		turnOff(t, store)
		cfg := store.Config()
		require.Equal(t, "secret", mustGet(t, cfg, "mine").ExtraHeaders["X-Key"], "it stays as it was")
		require.Equal(t, "mine", cfg.Models[config.SelectedModelTypeLarge].Provider)
		require.Equal(t, 1, cfg.Providers.Len(), "nothing goes to where the plugin said")
		p.told(`The configuration did not reload: resolving provider mine header "X-Key"`)
		run(t, store, `return 1`)
		require.Same(t, cfg, store.Config(), "nobody tries that again before something changes")

		p.write("key", "secret")
		require.NoError(t, store.ReloadFromDisk(t.Context()))
		require.Equal(t, "http://127.0.0.1:1/v1", mustGet(t, store.Config(), "other").BaseURL)
	})
	t.Run("its new version does not work", func(t *testing.T) {
		p, store := start(t)
		p.plugin("setup", `crush.config.providers.here = `+brokenProvider)
		store.Plugins().Reload(t.Context())
		require.Equal(t, []string{"view"}, store.Config().Permissions.AllowedTools)
		p.told("setup: what it set in crush.config is not in effect: ")
	})
	t.Run("it had the only provider", func(t *testing.T) {
		p := newLuaProject(t)
		p.write("crush.json", `{"options": {"disable_default_providers": true}, "permissions": {"allowed_tools": ["view"]}}`)
		p.plugin("setup", `
			crush.config.providers.here = `+hereProvider+`
			crush.config.env = { HERE_KEY = "k" }
			crush.config.permissions.allowed_tools = { "bash" }`)
		store := p.load()
		require.True(t, store.Config().HasUsableSelection())
		turnOff(t, store)
		require.False(t, store.Config().IsConfigured())
		require.Empty(t, store.Config().Env)
		require.Empty(t, p.ui.Messages())

		store.Plugins().SetEnabled(t.Context(), "setup", true)
		require.True(t, store.Config().HasUsableSelection())
		require.NotEmpty(t, store.Config().Agents)

		// Nor does it need another plugin for that.
		p.remove("setup")
		p.remove("probe")
		store.Plugins().Reload(t.Context())
		require.False(t, store.Config().IsConfigured())
		require.Equal(t, []string{"view"}, store.Config().Permissions.AllowedTools)
	})
}

// Without a provider Crush only starts if a plugin may have been meant to add
// it, for only then does it have something to say about that.
func TestPluginWithTheOnlyProviderFails(t *testing.T) {
	p := newLuaProject(t)
	p.write("crush.json", `{"options": {"disable_default_providers": true}}`)
	p.plugin("local", `crush.config.providers.here = `+hereProvider+` crush.confg.env = { HERE_KEY = "k" }`)
	store := p.load()
	require.False(t, store.Config().IsConfigured())
	require.ErrorContains(t, info(t, store, "local").Err, `there is no crush.confg (did you mean "config"?)`)

	p.plugin("local", `crush.config.providers.here = `+hereProvider+` crush.config.env = { HERE_KEY = "k" }`)
	store.Plugins().Reload(t.Context())
	require.True(t, store.Config().HasUsableSelection())

	p.remove("local")
	p.remove("probe")
	_, err := p.tryLoad()
	require.ErrorContains(t, err, "default providers are disabled")
}

// While plugins are loaded again, whoever reloads the configuration for a
// reason of their own finds in it what plugins had.
func TestConfigReloadsWhilePluginsLoad(t *testing.T) {
	p := newLuaProject(t)
	p.write("crush.json", `{`+demoProvider+`, "models": {"large": {"provider": "echo", "model": "echo-1"}, "small": {"provider": "here", "model": "m"}}}`)
	const setup = `
		crush.config.providers.here = ` + hereProvider + `
		crush.config.env = { HERE_KEY = "k" }
		crush.config.options.disabled_tools = { TOOL }`
	p.plugin("setup", `TOOL = "bash"`+setup+echoPlugin)
	p.plugin("slow", `crush.on("stop", function() crush.sleep(0.05) end)`)
	store := p.load()
	check := func(disabled string) {
		t.Helper()
		cfg := store.Config()
		require.Equal(t, "echo-1", cfg.Models[config.SelectedModelTypeLarge].Model)
		require.Equal(t, "m", cfg.Models[config.SelectedModelTypeSmall].Model)
		require.Equal(t, []string{disabled}, cfg.Options.DisabledTools)
	}
	check("bash")

	p.plugin("setup", `
		TOOL = "fetch"
		crush.notify("loading")
		while not crush.fs.exists("go") do crush.sleep(0.005) end`+setup+echoPlugin)
	done := make(chan struct{})
	go func() {
		defer close(done)
		store.Plugins().Reload(context.Background())
	}()
	p.told("loading")
	require.NoError(t, store.SetConfigField(config.ScopeGlobal, "options.notifications", "bell"))
	require.True(t, store.Plugins().Reloading())
	require.Equal(t, "bell", store.Config().Options.Notifications)
	check("bash")
	p.write("go", "")
	<-done
	check("fetch")
	require.Equal(t, "bell", store.Config().Options.Notifications)
}

func TestSaveConfig(t *testing.T) {
	p := newLuaProject(t)
	p.write(config.GlobalConfigData(), `{"mcp": {"old": {"type": "http", "url": "http://old", "disabled": true}}, "options": {"debug": true}}`)
	store := p.load()
	changes := 0
	store.OnPluginChange(func(*config.Config) { changes++ })

	require.Equal(t, true, run(t, store, `return crush.save_config("options.tui.compact_mode", true)`))
	require.True(t, store.Config().Options.TUI.CompactMode)
	require.True(t, p.saved("options.tui.compact_mode").Bool())
	require.True(t, p.saved("options.debug").Bool(), "the rest of the file stays")
	require.False(t, store.ConfigStaleness().Dirty, "Crush knows of its own change")

	require.Equal(t, true, run(t, store, `return crush.save_config("mcp", { ["a.b"] = { type = "http", url = "http://new", disabled = true } })`))
	require.Equal(t, "http://new", store.Config().MCP["a.b"].URL)
	require.Equal(t, "http://old", store.Config().MCP["old"].URL)
	require.Equal(t, "http://old", p.saved("mcp.old.url").String(), "a table is laid over what the file has")
	require.Equal(t, "http://new", p.saved(`mcp.a\.b.url`).String())
	require.Equal(t, 2, changes)

	// What is saved outlives the plugin.
	require.NoError(t, os.Remove(filepath.Join(p.workDir, ".crush", "plugins", "probe.lua")))
	store.Plugins().Reload(t.Context())
	require.True(t, store.Config().Options.TUI.CompactMode)

	p.plugin("probe", `crush.on("probe.run", function(ev) ev.results = { pcall(loadstring(ev.code)) } end)`)
	store.Plugins().Reload(t.Context())
	changes = 0
	require.Equal(t, true, run(t, store, `return crush.save_config("options.tui.compact_mode", nil)`))
	require.False(t, store.Config().Options.TUI.CompactMode)
	require.False(t, p.saved("options.tui.compact_mode").Exists())
	require.Equal(t, 1, changes)
}

func TestSaveConfigThatFails(t *testing.T) {
	p := newLuaProject(t)
	store := p.load()
	// Nothing can be written where a folder is in the way.
	require.NoError(t, os.MkdirAll(config.GlobalConfigData(), 0o755))
	require.Equal(t, true, run(t, store, `
		local ok, message = crush.save_config("options.debug", true)
		return ok == nil and #message > 0 and crush.config.options.debug
	`), "it is set for this run all the same")
}

// What the user does in Crush later wins over what a plugin did before.
func TestUserChangesWhatPluginSet(t *testing.T) {
	p := newLuaProject(t)
	p.plugin("setup", `
		crush.config.providers.here = `+hereProvider+`
		crush.config.providers.here.models = { { id = "m", context_window = 1000 }, { id = "n", context_window = 1000 } }
		crush.config.env = { HERE_KEY = "k" }
		crush.config.models.large = { provider = "here", model = "m" }
		crush.config.options.tui = { compact_mode = true, transparent = true, scrollbar = "never" }
	`)
	store := p.load()
	require.Equal(t, "m", store.Config().Models[config.SelectedModelTypeLarge].Model)
	require.True(t, store.Config().Options.TUI.CompactMode)

	require.NoError(t, store.SetCompactMode(config.ScopeGlobal, false))
	require.NoError(t, store.SetConfigField(config.ScopeGlobal, "options.tui.transparent", false))
	require.NoError(t, store.UpdatePreferredModel(config.ScopeGlobal, config.SelectedModelTypeLarge, config.SelectedModel{Provider: "here", Model: "n"}))
	check := func() {
		t.Helper()
		cfg := store.Config()
		require.False(t, cfg.Options.TUI.CompactMode)
		require.False(t, cfg.Options.TUI.IsTransparent())
		require.Equal(t, "never", cfg.Options.TUI.Scrollbar, "the plugin's other settings stay")
		require.Equal(t, "n", cfg.Models[config.SelectedModelTypeLarge].Model)
	}
	check()
	require.Equal(t, false, run(t, store, `return crush.config.options.tui.compact_mode`))
	require.NoError(t, store.ReloadFromDisk(t.Context()))
	check()

	// Another Crush picks its model for the next start, not for this one, not
	// even when a plugin changes something about ours.
	saved, err := sjson.SetBytes([]byte(p.saved("@this").Raw), "models.large.model", "m")
	require.NoError(t, err)
	p.write(config.GlobalConfigData(), string(saved))
	run(t, store, `crush.config.models.large.max_tokens = 5`)
	require.NoError(t, store.ReloadFromDisk(t.Context()))
	large := store.Config().Models[config.SelectedModelTypeLarge]
	require.Equal(t, "n", large.Model)
	require.EqualValues(t, 5, large.MaxTokens)

	// But a plugin can pick another one again.
	run(t, store, `crush.config.models.large = { provider = "here", model = "m" }; crush.config.options.tui.compact_mode = true`)
	require.Equal(t, "m", store.Config().Models[config.SelectedModelTypeLarge].Model)
	require.True(t, store.Config().Options.TUI.CompactMode)

	// And the user has the last word with crush run --model.
	store.OverridePreferredModel(config.SelectedModelTypeLarge, config.SelectedModel{Provider: "here", Model: "n"})
	require.NoError(t, store.ReloadFromDisk(t.Context()))
	require.Equal(t, "n", store.Config().Models[config.SelectedModelTypeLarge].Model)
}

// A router that a plugin turned on makes way for a model the user picks.
func TestUserChoosesInsteadOfAPluginsRouter(t *testing.T) {
	p := newLuaProject(t)
	p.plugin("setup", `
		local model = { provider = "here", model = "m" }
		crush.config.providers.here = `+hereProvider+`
		crush.config.env = { HERE_KEY = "k" }
		crush.config.models.large = model
		crush.config.routers.pick = { classifier = model, routes = { { name = "all", description = "All", model = model } } }
		crush.config.active_router = "pick"
	`)
	store := p.load()
	require.Equal(t, "pick", store.Config().ActiveRouter)

	store.OverridePreferredModel(config.SelectedModelTypeLarge, config.SelectedModel{Provider: "here", Model: "m"})
	require.Empty(t, store.Config().ActiveRouter)
	store.Plugins().Reload(t.Context())
	require.Empty(t, store.Config().ActiveRouter)
	require.NoError(t, store.SetActiveRouter(config.ScopeGlobal, "pick"))
	require.NoError(t, store.ReloadFromDisk(t.Context()))
	require.Equal(t, "pick", store.Config().ActiveRouter)

	run(t, store, `crush.config.routers.pick.default = "other"`)
	p.told(`router "pick": default route "other" does not exist`)
	require.Empty(t, store.Config().Routers["pick"].Default)
}

// The plugins' files run again on a reload, but that is no news, unlike what
// the user has chosen meanwhile.
func TestUserChoiceSurvivesAReload(t *testing.T) {
	p := newLuaProject(t)
	p.plugin("setup", `
		crush.config.providers.here = `+hereProvider+`
		crush.config.providers.here.models = { { id = "m", context_window = 1000 }, { id = "n", context_window = 1000 } }
		crush.config.env = { HERE_KEY = "k" }
		crush.config.models = { large = { provider = "here", model = "m" }, small = { provider = "here", model = "n" } }
		crush.config.options.tui = { compact_mode = true, scrollbar = "never" }
		crush.on("setup.compact", function() crush.config.options.tui.compact_mode = true end)
		crush.on("setup.forget", function() crush.save_config("options.tui.compact_mode", nil) end)`)
	store := p.load()
	check := func(store *config.ConfigStore, large string, compact bool) {
		t.Helper()
		cfg := store.Config()
		require.Equal(t, large, cfg.Models[config.SelectedModelTypeLarge].Model)
		require.Equal(t, "n", cfg.Models[config.SelectedModelTypeSmall].Model)
		require.Equal(t, compact, cfg.Options.TUI.CompactMode)
		require.Equal(t, "never", cfg.Options.TUI.Scrollbar, "the plugin's other settings stay")
	}
	check(store, "m", true)
	require.NoError(t, store.SetCompactMode(config.ScopeGlobal, false))
	require.NoError(t, store.UpdatePreferredModel(config.ScopeGlobal, config.SelectedModelTypeLarge, config.SelectedModel{Provider: "here", Model: "n"}))
	for range 2 {
		store.Plugins().Reload(t.Context())
		check(store, "n", false)
	}
	store.Plugins().SetEnabled(t.Context(), "setup", true)
	check(store, "n", false)

	// A handler can still change it, and the plugin has it back then.
	store.Plugins().Emit(t.Context(), "setup.compact", "", lua.Event{})
	check(store, "n", true)
	store.Plugins().Reload(t.Context())
	check(store, "n", true)

	// That the plugin itself removes a setting is no choice of the user.
	require.NoError(t, store.SetCompactMode(config.ScopeGlobal, false))
	store.Plugins().Emit(t.Context(), "setup.forget", "", lua.Event{})
	store.Plugins().Reload(t.Context())
	check(store, "n", true)

	require.NoError(t, store.SetCompactMode(config.ScopeGlobal, false))
	check(p.load(), "m", true)
}

// The lists that keep something from happening hold what the user has in them
// and what every plugin adds.
func TestPluginsAddToProtectiveLists(t *testing.T) {
	const crushJSON = `{
		"options": {"disabled_tools": ["fetch"], "disabled_skills": ["mine"]},
		"permissions": {"blocked_commands": ["terraform"], "allowed_tools": ["view"]},
		"mcp": {"docs": {"type": "http", "url": "http://docs", "disabled": true, "disabled_tools": ["drop"]}},
		"hooks": {"pre_tool_use": [{"matcher": "^bash$", "command": "./guard.sh", "timeout": 5}]}
	}`
	p := newLuaProject(t)
	p.write("crush.json", crushJSON)
	p.plugin("a", `
		crush.config.options = { disabled_tools = { "bash", "fetch" }, disabled_skills = { "theirs" } }
		crush.config.permissions.blocked_commands = { "kubectl" }
		crush.config.permissions.allowed_tools = { "ls" }
		crush.config.mcp.docs.disabled_tools = { "delete" }
		crush.config.hooks.PreToolUse = { { command = "./a.sh" } }`)
	p.plugin("b", `
		local tools = crush.config.options.disabled_tools
		table.insert(tools, "edit")
		crush.config.options.disabled_tools = tools
		local hooks = crush.config.hooks.pre_tool_use
		table.insert(hooks, { command = "./b.sh" })
		crush.config.hooks = { pre_tool_use = hooks }`)
	store := p.load()
	hooks := func() (commands []string) {
		for _, hook := range store.Config().Hooks["PreToolUse"] {
			commands = append(commands, hook.Command)
		}
		return commands
	}
	check := func(t *testing.T) {
		t.Helper()
		cfg := store.Config()
		require.Equal(t, []string{"fetch", "bash", "edit"}, cfg.Options.DisabledTools)
		require.Equal(t, []string{"terraform", "kubectl"}, cfg.Permissions.BlockedCommands)
		require.Equal(t, []string{"drop", "delete"}, cfg.MCP["docs"].DisabledTools)
		require.Equal(t, []string{"./guard.sh", "./a.sh", "./b.sh"}, hooks())
		require.Equal(t, []string{"theirs"}, cfg.Options.DisabledSkills, "other lists are replaced")
		require.Equal(t, []string{"ls"}, cfg.Permissions.AllowedTools)
	}
	check(t)
	require.NoError(t, store.ReloadFromDisk(t.Context()))
	check(t)
	require.Equal(t, []any{"fetch", "bash", "edit"}, run(t, store, `return crush.config.options.disabled_tools`))
	require.Equal(t, 3.0, run(t, store, `return #crush.config.hooks.pre_tool_use`))

	t.Run("the user's own can't be dropped", func(t *testing.T) {
		require.Equal(t, []any{"fetch", "bash", "edit"}, run(t, store, `
			crush.config.options.disabled_tools = {}
			return crush.config.options.disabled_tools`))
		check(t)
		require.Equal(t, []any{"fetch"}, run(t, store, `
			crush.config.options.disabled_tools = nil
			crush.config.hooks = nil
			return crush.config.options.disabled_tools`))
		require.Equal(t, []string{"fetch"}, store.Config().Options.DisabledTools)
		require.Equal(t, []string{"./guard.sh"}, hooks())
	})
	t.Run("the user's file changes later", func(t *testing.T) {
		store.Plugins().Reload(t.Context())
		check(t)
		p.write("crush.json", `{"options": {"disabled_tools": ["write", "bash"]}}`)
		require.NoError(t, store.ReloadFromDisk(t.Context()))
		require.Equal(t, []string{"write", "bash", "fetch", "edit"}, store.Config().Options.DisabledTools)
		require.Equal(t, []string{"./a.sh", "./guard.sh", "./b.sh"}, hooks())

		// What Crush itself writes there does not count against a plugin.
		require.NoError(t, store.SetConfigField(config.ScopeGlobal, "options.disabled_tools", []string{"view"}))
		require.Subset(t, store.Config().Options.DisabledTools, []string{"write", "view", "bash", "fetch", "edit"})
	})
	t.Run("the user makes a mistake", func(t *testing.T) {
		// A reload puts up with some. No plugin must fail because of those.
		p.write("crush.json", `{"options": {"disabled_tools": ["write"], "default_mode": "nope"}}`)
		store.Plugins().Reload(t.Context())
		require.NoError(t, info(t, store, "a").Err)
		require.Subset(t, store.Config().Options.DisabledTools, []string{"write", "bash", "fetch", "edit"})
		require.Contains(t, run(t, store, `crush.config.options.auto_summarize_threshold = 200`), "auto_summarize_threshold 200 is out of range")
	})
	t.Run("saving", func(t *testing.T) {
		run(t, store, `crush.save_config("options.disabled_tools", { "glob" })`)
		require.Equal(t, `["view","glob"]`, p.saved("options.disabled_tools").Raw)
	})
}

// A selected model that is not there leaves its slot to another one. With
// plugins around, Crush keeps in mind that this is not what the user chose.
func TestMissingModel(t *testing.T) {
	p := newLuaProject(t)
	p.write("crush.json", `{"options": {"disable_default_providers": true}, `+demoProvider+`, "models": {"large": {"provider": "late", "model": "late-1"}}}`)
	store := p.load()
	used := func(store *config.ConfigStore) string {
		return store.Config().Models[config.SelectedModelTypeLarge].Model
	}
	missing := func(store *config.ConfigStore) string {
		model, ok := store.Config().MissingModel(config.SelectedModelTypeLarge)
		require.Equal(t, ok, model.Model != "")
		return model.Model
	}
	require.Equal(t, "demo", used(store))
	require.Equal(t, "late-1", missing(store))
	_, ok := store.Config().MissingModel(config.SelectedModelTypeSmall)
	require.False(t, ok, "nobody selected one")
	require.NoError(t, store.SetCompactMode(config.ScopeGlobal, true))
	require.Equal(t, "late-1", missing(store))

	run(t, store, `late = crush.provider("late", { models = { { id = "late-1" } }, run = print })`)
	require.NoError(t, store.ReloadFromDisk(t.Context()))
	require.Equal(t, "late-1", used(store))
	require.Empty(t, missing(store))
	run(t, store, `late.remove()`)
	require.NoError(t, store.ReloadFromDisk(t.Context()))
	require.Equal(t, "late-1", missing(store))

	require.NoError(t, store.UpdatePreferredModel(config.ScopeGlobal, config.SelectedModelTypeLarge, config.SelectedModel{Provider: "demo", Model: "demo"}))
	require.Empty(t, missing(store), "now the user has chosen it")
	require.NoError(t, store.ReloadFromDisk(t.Context()))
	require.Empty(t, missing(store))

	// Without plugins there is nothing to wait for.
	require.NoError(t, os.Remove(config.GlobalConfigData()))
	p.remove("probe")
	store = p.load()
	require.Equal(t, "demo", used(store))
	require.Empty(t, missing(store))
}

// What a plugin sets for the process ends with it as well.
func TestEnvironmentAfterThePlugin(t *testing.T) {
	t.Setenv("CRUSH_TEST_HAD", "mine")
	p := newLuaProject(t)
	p.write("crush.json", `{"env": {"CRUSH_TEST_USER": "user"}}`)
	p.plugin("aws", `crush.config.env = { CRUSH_TEST_HAD = "$CRUSH_TEST_HAD, theirs", CRUSH_TEST_NEW = "1" }`)
	store := p.load()
	store.ExportEnvToProcess()
	exported := func() []string {
		return []string{os.Getenv("CRUSH_TEST_HAD"), os.Getenv("CRUSH_TEST_NEW"), os.Getenv("CRUSH_TEST_USER")}
	}
	require.Equal(t, []string{"mine, theirs", "1", "user"}, exported())
	store.Plugins().SetEnabled(t.Context(), "aws", false)
	require.Equal(t, []string{"mine", "", "user"}, exported())
	_, set := os.LookupEnv("CRUSH_TEST_NEW")
	require.False(t, set)
	require.Contains(t, store.Env(), "CRUSH_TEST_HAD=mine")
	store.Plugins().SetEnabled(t.Context(), "aws", true)
	require.Equal(t, []string{"mine, theirs", "1", "user"}, exported())

	p.write("crush.json", `{}`)
	p.remove("aws")
	store.Plugins().Reload(t.Context())
	require.Equal(t, []string{"mine", "", ""}, exported())
}

// A login that another Crush renewed stays when a plugin changes something.
func TestAdoptedTokenSurvivesAPluginChange(t *testing.T) {
	p := newLuaProject(t)
	login := func(name string) string {
		token, err := json.Marshal(oauth.Token{AccessToken: name, RefreshToken: "refresh " + name, ExpiresIn: 3600, ExpiresAt: time.Now().Add(time.Hour).Unix()})
		require.NoError(t, err)
		return `{"providers": {"mine": {"type": "openai-compat", "base_url": "http://127.0.0.1:1/v1", "api_key": "` + name + `", "oauth": ` + string(token) + `,
			"auth": {"token_url": "http://127.0.0.1:1/token", "authorize_url": "http://127.0.0.1:1/auth", "client_id": "x"}, "models": [{"id": "m"}]}}}`
	}
	p.write(config.GlobalConfigData(), login("old"))
	store := p.load()
	p.write(config.GlobalConfigData(), login("new"))
	adopted, err := store.AdoptNewerDiskToken(config.ScopeGlobal, "mine")
	require.NoError(t, err)
	require.True(t, adopted)
	run(t, store, `crush.config.options.debug = true`)
	require.True(t, store.Config().Options.Debug)
	require.Equal(t, "new", mustGet(t, store.Config(), "mine").OAuthToken.AccessToken)
}

func TestPluginSettings(t *testing.T) {
	const greeter = `
		local s = crush.settings { greeting = "Hi", times = 1, loud = false, names = {}, style = { fg = "red", bold = false }, code = "0" }
		local all = crush.settings()
		crush.on("greeter.ask", function(ev)
			ev.settings, ev.all = s, all
		end)`
	defaults := func(change map[string]any) map[string]any {
		all := map[string]any{
			"greeting": "Hi", "times": 1.0, "loud": false, "names": map[string]any{}, "code": "0",
			"style": map[string]any{"fg": "red", "bold": false},
		}
		for name, value := range change {
			all[name] = value
		}
		return all
	}
	for name, tt := range map[string]struct {
		files map[string]string
		set   []string
		want  map[string]any
		all   map[string]any
		err   string
	}{
		"none": {want: defaults(nil), all: map[string]any{}},
		"json": {
			files: map[string]string{"crush.json": `{"plugins": {"greeter": {"settings": {"greeting": "Yo", "times": 3, "names": ["a"], "style": {"bold": true}, "other": 1}}}}`},
			want:  defaults(map[string]any{"greeting": "Yo", "times": 3.0, "names": []any{"a"}, "style": map[string]any{"fg": "red", "bold": true}, "other": 1.0}),
			all:   map[string]any{"greeting": "Yo", "times": 3.0, "names": []any{"a"}, "style": map[string]any{"bold": true}, "other": 1.0},
		},
		"crushrc": {
			files: map[string]string{"crushrc": "plugin set greeter greeting 5\nplugin set greeter times 2\nplugin set greeter loud\nplugin set greeter names a,b\nplugin set greeter code 007\n"},
			want:  defaults(map[string]any{"greeting": "5", "times": 2.0, "loud": true, "names": []any{"a", "b"}, "code": "007"}),
			all:   map[string]any{"greeting": 5.0, "times": 2.0, "loud": true, "names": "a,b", "code": "007"},
		},
		"json over crushrc": {
			files: map[string]string{
				filepath.Join(".crush", "crush.json"): `{"plugins": {"greeter": {"settings": {"greeting": "from json"}}}}`,
				"crushrc":                             "plugin set greeter greeting 5\nplugin set greeter times 2\n",
			},
			want: defaults(map[string]any{"greeting": "from json", "times": 2.0}),
			all:  map[string]any{"greeting": "from json", "times": 2.0},
		},
		"flags": {
			files: map[string]string{"crushrc": "plugin set greeter greeting Yo\nplugin set greeter times 2\n"},
			set:   []string{"greeter.greeting=a=b", "greeter.loud=1", `greeter.names=["x"]`},
			want:  defaults(map[string]any{"greeting": "a=b", "times": 2.0, "loud": true, "names": []any{"x"}}),
			all:   map[string]any{"greeting": "a=b", "times": 2.0, "loud": 1.0, "names": []any{"x"}},
		},
		"wrong type in json": {
			files: map[string]string{"crush.json": `{"plugins": {"greeter": {"settings": {"times": "often"}}}}`},
			err:   "the setting greeter.times must be a number, not a string",
		},
		"wrong type below": {
			files: map[string]string{"crush.json": `{"plugins": {"greeter": {"settings": {"style": {"bold": "yes"}}}}}`},
			err:   "the setting greeter.style.bold must be a boolean, not a string",
		},
		"a list for names": {
			files: map[string]string{"crush.json": `{"plugins": {"greeter": {"settings": {"style": ["red"]}}}}`},
			err:   "the setting greeter.style must be a table with names, not a list",
		},
		"wrong type in a flag": {
			set: []string{"greeter.times=often"},
			err: "the setting greeter.times must be a number, not a string",
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := newLuaProject(t)
			p.plugin("greeter", greeter)
			for file, content := range tt.files {
				if file == filepath.Join(".crush", "crush.json") {
					file = filepath.Join(p.dataDir, "crush.json")
				}
				p.write(file, content)
			}
			store := p.load(config.PluginFlags{Settings: tt.set})
			if tt.err != "" {
				require.ErrorContains(t, info(t, store, "greeter").Err, tt.err)
				return
			}
			require.NoError(t, info(t, store, "greeter").Err)
			ev := store.Plugins().Emit(t.Context(), "greeter.ask", "", lua.Event{})
			require.Equal(t, tt.want, ev["settings"])
			require.Equal(t, tt.all, ev["all"])
		})
	}
}

func TestDisabledPlugin(t *testing.T) {
	p := newLuaProject(t)
	p.plugin("noisy", `error("it ran")`)
	p.write("crushrc", "plugin disable noisy\n")
	store := p.load()
	require.Equal(t, lua.Info{Name: "noisy", File: filepath.Join(p.workDir, ".crush", "plugins", "noisy.lua"), Disabled: true, Added: map[string]int{}}, info(t, store, "noisy"))

	p.write("crushrc", "plugin enable noisy\n")
	store.Plugins().Reload(t.Context())
	require.False(t, info(t, store, "noisy").Disabled)
	require.ErrorContains(t, info(t, store, "noisy").Err, "it ran")

	p.write("crushrc", "")
	p.write("crush.json", `{"plugins": {"noisy": {"disabled": true}}}`)
	store.Plugins().Reload(t.Context())
	require.True(t, info(t, store, "noisy").Disabled)

	// The command line says more about this run than the files do.
	file := filepath.Join(p.workDir, ".crush", "plugins", "noisy.lua")
	store = p.load(config.PluginFlags{Paths: []string{file}})
	require.False(t, info(t, store, "noisy").Disabled)
}

// Whoever loads the configuration for something that plugins have no part in
// can leave them out, whatever their files would do.
func TestLoadWithoutPlugins(t *testing.T) {
	p := newLuaProject(t)
	p.plugin("eager", `
		crush.config.options.tui.compact_mode = true
		local file = assert(io.open(crush.cwd .. "/ran", "w"))
		file:close()`)
	ran := filepath.Join(p.workDir, "ran")
	unless := config.WithPluginsIf(t.Context(), func(cfg *config.Config) bool { return !cfg.Options.Debug })

	// For all that is known then, a plugin has the providers.
	p.write("crush.json", `{"options": {"debug": true, "disable_default_providers": true}}`)
	for _, ctx := range []context.Context{config.WithoutPlugins(t.Context()), unless} {
		store, err := config.Load(ctx, p.workDir, p.dataDir, false)
		require.NoError(t, err)
		require.NoError(t, store.ReloadFromDisk(t.Context()))
		require.Empty(t, store.Plugins().Plugins())
		require.False(t, store.Config().Options.TUI.CompactMode)
		require.NoFileExists(t, ran)
		// Deleting a session needs no plugin to clean up after them.
		store.Plugins().ForgetSession("gone")
	}

	p.write("crush.json", `{}`)
	store, err := config.Load(unless, p.workDir, p.dataDir, false)
	require.NoError(t, err)
	t.Cleanup(store.Plugins().Close)
	require.True(t, store.Config().Options.TUI.CompactMode)
	require.FileExists(t, ran)
}

func TestPluginFlags(t *testing.T) {
	p := newLuaProject(t)
	extra := t.TempDir()
	hello := filepath.Join(extra, "hello.lua")
	p.write(hello, `local s = crush.settings { n = 1 }; crush.config.options.request_timeout = s.n`)
	p.write(filepath.Join(extra, "my.plugin", "init.lua"), `local s = crush.settings { n = 1 }; crush.config.options.max_background_jobs = s.n`)
	p.write(filepath.Join(extra, "empty", "readme.md"), "")

	t.Run("a file and a folder", func(t *testing.T) {
		store := p.load(config.PluginFlags{
			Paths:    []string{hello, filepath.Join(extra, "my.plugin")},
			Settings: []string{"hello.n=9", "my.plugin.n=8"},
		})
		require.Equal(t, 9*time.Second, store.Config().Options.GetRequestTimeout())
		require.Equal(t, 8, store.Config().Options.GetMaxBackgroundJobs())
		info(t, store, "probe")

		require.NoError(t, store.ReloadFromDisk(t.Context()))
		store.Plugins().Reload(t.Context())
		require.Equal(t, 9*time.Second, store.Config().Options.GetRequestTimeout(), "it holds for the whole run")

		// Even for the rest when a plugin is gone.
		require.NoError(t, os.RemoveAll(filepath.Join(extra, "my.plugin")))
		require.NoError(t, store.ReloadFromDisk(t.Context()))
		store.Plugins().Reload(t.Context())
		require.Equal(t, 9*time.Second, store.Config().Options.GetRequestTimeout())
		require.Equal(t, config.DefaultMaxBackgroundJobs, store.Config().Options.GetMaxBackgroundJobs())
	})
	t.Run("everything that is wrong", func(t *testing.T) {
		_, err := p.tryLoad(config.PluginFlags{Paths: []string{hello, "/nope.lua"}, Settings: []string{"hello", "helo.n=1", "hello.n=2"}})
		require.EqualError(t, err, "invalid --plugin /nope.lua: there is no such file or folder\n"+
			"invalid --set hello: expected NAME.KEY=VALUE, such as hello.greeting=Hi\n"+
			"invalid --set helo.n=1: there is no plugin \"helo\" (did you mean \"hello\"?)")
	})
	t.Run("clean", func(t *testing.T) {
		t.Setenv("CRUSH_CLEAN", "true")
		store := p.load(config.PluginFlags{Paths: []string{hello}, Settings: []string{"hello.n=9"}})
		require.Len(t, store.Plugins().Plugins(), 1, "only the one that was asked for")
		require.Equal(t, 9*time.Second, store.Config().Options.GetRequestTimeout())
		require.Nil(t, p.load().Plugins())
	})
	for name, tt := range map[string]struct {
		flags config.PluginFlags
		want  string
	}{
		"missing file":    {config.PluginFlags{Paths: []string{filepath.Join(extra, "helo.lua")}}, "helo.lua: there is no such file or folder"},
		"not Lua":         {config.PluginFlags{Paths: []string{filepath.Join(extra, "empty", "readme.md")}}, "readme.md: not a Lua plugin, whose name ends in .lua"},
		"empty folder":    {config.PluginFlags{Paths: []string{filepath.Join(extra, "empty")}}, "empty: there is no Lua file in this folder"},
		"unknown plugin":  {config.PluginFlags{Paths: []string{hello}, Settings: []string{"helo.n=1"}}, `invalid --set helo.n=1: there is no plugin "helo" (did you mean "hello"?)`},
		"another unknown": {config.PluginFlags{Paths: []string{hello}, Settings: []string{"x.n=1"}}, `there is no plugin "x"; the names are hello and probe`},
		"no value":        {config.PluginFlags{Settings: []string{"probe.n"}}, "invalid --set probe.n: expected NAME.KEY=VALUE, such as hello.greeting=Hi"},
		"no key":          {config.PluginFlags{Settings: []string{"probe=1"}}, "expected NAME.KEY=VALUE"},
		"empty key":       {config.PluginFlags{Settings: []string{"probe.=1"}}, "expected NAME.KEY=VALUE"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := p.tryLoad(tt.flags)
			require.ErrorContains(t, err, tt.want)
		})
	}
}

// Every change starts from what the files say, so nothing piles up.
func TestPluginChangesDoNotPileUp(t *testing.T) {
	p := newLuaProject(t)
	store := p.load()
	want := *store.Config().Options
	for i := range 5 {
		run(t, store, `crush.config.options.debug = not crush.config.options.debug; crush.config.options.tui.compact_mode = not crush.config.options.tui.compact_mode`)
		require.Equal(t, i%2 == 0, store.Config().Options.Debug)
	}
	run(t, store, `crush.config.options = nil`)
	require.Equal(t, want, *store.Config().Options)
}

// Plugins, the user and everyone who reads the config get along.
func TestPluginConfigAtTheSameTime(t *testing.T) {
	p := newLuaProject(t)
	for _, name := range []string{"a", "b"} {
		p.plugin(name, `
			crush.every(0.01, function()
				local tui = crush.config.options.tui
				tui.compact_mode = not tui.compact_mode
				crush.config.mcp.`+name+` = { type = "http", url = "http://" .. os.time(), disabled = true }
				crush.config.options.debug = tui.compact_mode
				crush.config.mcp()
			end)`)
	}
	store := p.load()
	var changes atomic.Int32
	store.OnPluginChange(func(*config.Config) { changes.Add(1) })

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	each := func(fn func()) {
		wg.Go(func() {
			for ctx.Err() == nil {
				fn()
				time.Sleep(time.Millisecond)
			}
		})
	}
	each(func() { _ = store.Env() })
	each(func() { _ = store.Config().Options.TUI.CompactMode })
	each(func() { _ = store.Plugins().Plugins() })
	each(func() { require.NoError(t, store.ReloadFromDisk(context.Background())) })
	each(func() { require.NoError(t, store.SetConfigField(config.ScopeGlobal, "options.notifications", "bell")) })
	require.Eventually(t, func() bool { return changes.Load() > 10 }, 30*time.Second, time.Millisecond)
	cancel()
	wg.Wait()
	store.Plugins().Close()
	require.Empty(t, p.ui.Messages())
	require.Equal(t, "bell", store.Config().Options.Notifications)
}
