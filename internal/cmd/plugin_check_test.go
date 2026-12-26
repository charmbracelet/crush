package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPluginCheck(t *testing.T) {
	globalRoot, _ := pluginEnv(t)
	out, err := runPlugin(t, pluginCheckCmd)
	require.NoError(t, err)
	require.Equal(t, "No Lua plugins are installed here.\n", out)

	write := func(path, source string) {
		t.Helper()
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(source), 0o644))
	}
	write(filepath.Join(globalRoot, "good.lua"), `
		crush.command("go", function() error("a check runs no handlers") end)
		crush.on("start", function() error("not even this one") end)`)
	write("bad.lua", `crush.notfy("x")`)
	write("more/one.lua", ``)
	write("more/two.lua", `if crush.interactive then crush.command("a", print) crush.command("b", print) end`)

	out, err = runPlugin(t, pluginCheckCmd)
	require.NoError(t, err)
	require.Contains(t, out, "✓ good: 1 command, 1 event handler\n")

	out, err = runPlugin(t, pluginCheckCmd, "bad.lua")
	require.EqualError(t, err, "1 of 1 plugins failed the check")
	require.Contains(t, out, `× bad: bad.lua:1: there is no crush.notfy (did you mean "notify"?)`)
	require.NotContains(t, out, "good", "only the given ones")

	// What the agent would turn down, and what it goes without.
	const run = `run = function() end`
	write("tools/a.lua", `crush.tool("deploy", { replace = true, permission = "ask", `+run+` })
		crush.tool("bash", { replace = true, permission = "ask", agents = { "coder", "plan", "task" }, `+run+` })
		crush.tool("edit", { replace = true, permission = "ask", agents = { "task" }, `+run+` })`)
	write("tools/b.lua", `crush.tool("deploy", { description = "d", `+run+` })`)
	write("tools/c.lua", `crush.tool("viwe", { replace = true, permission = "ask", `+run+` }) crush.tool("grep", { description = "d", `+run+` })`)
	write("tools/d.lua", `crush.tool("bash", { replace = true, permission = "ask", `+run+` }) crush.typo()`)
	out, err = runPlugin(t, pluginCheckCmd, "tools")
	require.EqualError(t, err, "2 of 4 plugins failed the check")
	require.Contains(t, out, "✓ a: 3 tools\n")
	require.Contains(t, out, "\n  Plan mode has no bash to replace, so it gets none.\n✓ b: 1 tool\n")
	require.Contains(t, out, `× c: the "grep" tool: the name is taken; set replace = true to take its place; the "viwe" tool: there is no tool "viwe" (did you mean "view"?)`)
	require.Contains(t, out, `× d: d.lua:1: there is no crush.typo`)
	require.Contains(t, out, "until that is fixed the agent has no bash, which the plugin replaces\n")

	out, err = runPlugin(t, pluginCheckCmd, "more")
	require.NoError(t, err)
	require.Contains(t, out, "✓ one: loads\n")
	require.Contains(t, out, "✓ two: 2 commands\n")

	require.NoError(t, os.WriteFile("crush.json", []byte(`{"plugins":{"good":{"disabled":true}}}`), 0o644))
	out, err = runPlugin(t, pluginCheckCmd)
	require.NoError(t, err)
	require.Contains(t, out, "- good: off, see plugins.good.disabled in the configuration\n")

	for _, missing := range []string{"nope.lua", t.TempDir()} {
		_, err = runPlugin(t, pluginCheckCmd, missing)
		require.Error(t, err, missing)
	}
}

// A plugin that fails may be the one that was to add the only provider. That
// is no reason to say nothing about it.
func TestCommandsNameThePluginThatFailed(t *testing.T) {
	_, projectRoot := pluginEnv(t)
	require.NoError(t, os.WriteFile("crush.json", []byte(`{"options": {"disable_default_providers": true}}`), 0o644))
	require.NoError(t, os.MkdirAll(projectRoot, 0o755))
	for _, tt := range []struct{ source, checked, failed, warning string }{
		{
			`crush.confg.options = {}`,
			`× local: local.lua:1: there is no crush.confg`, "1 of 1 plugins failed the check",
			"warn: the plugin local did not load: local.lua:1: there is no crush.confg",
		},
		{
			`crush.config.providers.here = { type = "anthropic", base_url = "http://127.0.0.1:1", api_key = "k",
				models = { { id = "m" } }, gateway = { request = "][", response = "." } }`,
			"× local: what it sets in crush.config does not work: invalid gateway adapter for provider here", "1 of 1 plugins failed the check",
			"warn: what the plugin local set in crush.config is not in effect: invalid gateway adapter for provider here",
		},
	} {
		require.NoError(t, os.WriteFile(filepath.Join(projectRoot, "local.lua"), []byte(tt.source), 0o644))
		out, err := runPlugin(t, pluginCheckCmd)
		require.EqualError(t, err, tt.failed)
		require.Contains(t, out, tt.checked)
		out, err = runPlugin(t, modelsCmd, "local-model")
		require.EqualError(t, err, `no providers found matching "local-model"`)
		require.Contains(t, out, tt.warning)
	}
}
