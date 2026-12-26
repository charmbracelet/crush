package lua_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeConfig is a [lua.Config] that writes down what happens to it. The real
// one is tested in internal/config.
type fakeConfig struct {
	values map[string]any
	broken error       // what Save, Apply and Reload return
	hangs  atomic.Bool // whether Apply and Reload go on until they are canceled

	mu    sync.Mutex
	calls []string
}

func (c *fakeConfig) callf(format string, args ...any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, fmt.Sprintf(format, args...))
}

// took returns the calls since the last time.
func (c *fakeConfig) took() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	calls := c.calls
	c.calls = nil
	return calls
}

func (c *fakeConfig) Section(path []string) (bool, error) { return len(path) < 2, nil }
func (c *fakeConfig) Get(path []string) any               { return c.values[strings.Join(path, ".")] }

func (c *fakeConfig) Set(plugin string, path []string, value any, loading bool) error {
	if loading {
		plugin += "'s file"
	}
	c.callf("%s sets %s to %v", plugin, strings.Join(path, "."), value)
	return nil
}
func (c *fakeConfig) Drop(plugin string) { c.callf("%s is gone", plugin) }

func (c *fakeConfig) Save(path []string, value any) error {
	c.callf("save %s as %v", strings.Join(path, "."), value)
	return c.broken
}

func (c *fakeConfig) Apply(ctx context.Context) error {
	c.mu.Lock()
	if ctx.Err() == nil {
		c.calls = append(c.calls, "apply")
	}
	c.mu.Unlock()
	c.hang(ctx)
	return c.broken
}

func (c *fakeConfig) Reload(ctx context.Context) error {
	c.callf("reload")
	c.hang(ctx)
	return c.broken
}

func (c *fakeConfig) hang(ctx context.Context) {
	if c.hangs.Load() {
		select {
		case <-ctx.Done():
		case <-time.After(2 * waitFor):
		}
	}
}

// What plugins change takes effect at once for all of a handler, but not
// later than it waits, and at the start for all plugins.
func TestConfigChangesTakeEffectTogether(t *testing.T) {
	t.Parallel()
	config := &fakeConfig{}
	files := map[string]string{
		"a.lua": `
			crush.config.a.one = 1
			crush.on("a.change", function(ev)
				crush.config.a.two = 2
				crush.config.a.three = { 3 }
				if ev.wait then crush.sleep(0.01) end
				crush.config.a.four = nil
			end)
			crush.on("a.save", function(ev) ev.result = { crush.save_config("a.five", 5) } end)`,
		"b.lua": `crush.config.b.one = 1`,
	}
	m := luatest.LoadFiles(t, files, lua.Options{Config: config}, nil)
	require.Equal(t, []string{"a's file sets a.one to 1", "b's file sets b.one to 1", "apply"}, config.took())

	m.Emit(t.Context(), "a.change", "", lua.Event{})
	require.Equal(t, []string{"a sets a.two to 2", "a sets a.three to [3]", "a sets a.four to <nil>", "apply"}, config.took())
	m.Emit(t.Context(), "a.change", "", lua.Event{"wait": true})
	require.Equal(t, []string{"a sets a.two to 2", "a sets a.three to [3]", "apply", "a sets a.four to <nil>", "apply"}, config.took())

	require.Equal(t, []any{true}, m.Emit(t.Context(), "a.save", "", lua.Event{})["result"])
	require.Equal(t, []string{"a sets a.five to 5", "apply", "save a.five as 5", "apply"}, config.took())

	m.Reload(t.Context())
	require.ElementsMatch(t, []string{
		"a is gone", "b is gone", "reload", "a's file sets a.one to 1", "b's file sets b.one to 1", "apply",
	}, config.took())
}

// While plugins are away, nothing takes effect of what others do, or the
// settings of those that come back in a moment would be gone until then.
func TestConfigStaysDuringAReload(t *testing.T) {
	t.Parallel()
	config := &fakeConfig{}
	m := luatest.LoadFiles(t, map[string]string{"a.lua": "", "b.lua": `
		crush.on("start", function() crush.config.b.start = 1 end)
		crush.on("stop", function() crush.sleep(0.02) crush.config.b.stop = 1 end)
	`}, lua.Options{Config: config}, nil)
	started := func() (calls []string) {
		t.Helper()
		require.Eventually(t, func() bool {
			calls = append(calls, config.took()...)
			i := slices.Index(calls, "b sets b.start to 1")
			return i >= 0 && slices.Contains(calls[i:], "apply")
		}, waitFor, time.Millisecond, "what a start handler changes takes effect")
		return calls
	}
	started()
	m.Reload(t.Context())
	calls := started()
	require.Subset(t, calls[:slices.Index(calls, "apply")], []string{"a is gone", "b sets b.stop to 1", "b is gone"})

	m.Close()
	closing := config.took()
	gone := slices.Index(closing, "a is gone")
	require.NotEqual(t, -1, gone)
	// Before that, what the start handler changed may take effect once more.
	require.NotContains(t, closing[gone:], "apply", "Crush exits")
}

// Code that outlives its plugin must not change what the next one of the same
// name does.
func TestConfigOfAnUnloadedPluginStaysGone(t *testing.T) {
	t.Parallel()
	config := &fakeConfig{}
	ui := &luatest.Fake{}
	m := luatest.LoadFiles(t, map[string]string{"a.lua": `
		crush.on("a.wait", function(ev)
			crush.notify("waiting")
			while not crush.fs.stat(crush.plugin.dir .. "/gone") do crush.sleep(0.001) end
			crush.config.a.late = 1
			ev.done = true
		end)`}, lua.Options{Config: config}, ui)
	done := make(chan lua.Event, 1)
	go func() { done <- m.Emit(context.Background(), "a.wait", "", lua.Event{}) }()
	ui.WaitMessages(t, "waiting")
	m.Reload(t.Context())
	write(t, filepath.Dir(m.Plugins()[0].File)+"/gone", "")
	require.Equal(t, true, (<-done)["done"])
	require.NotContains(t, config.took(), "a sets a.late to 1")
}

// The user hears why their own configuration could not be read, and which
// plugin has something wrong in it.
func TestConfigFailures(t *testing.T) {
	t.Parallel()
	config := &fakeConfig{broken: errors.New("no room")}
	ui := &luatest.Fake{}
	m := luatest.LoadFiles(t, map[string]string{"a.lua": `
		crush.on("a.change", function() crush.config.a.one = 1 end)
		crush.on("a.save", function(ev) ev.result = { crush.save_config("a.one", 1) } end)
	`, "b.lua": ""}, lua.Options{Config: config}, ui)
	want := []string{"The configuration did not reload: no room"}
	ui.WaitMessages(t, want...)
	m.Emit(t.Context(), "a.change", "", lua.Event{})
	want = append(want, "The configuration did not reload: no room")
	ui.WaitMessages(t, want...)
	require.Equal(t, map[string]any{"2": "no room"}, m.Emit(t.Context(), "a.save", "", lua.Event{})["result"])
	want = append(want, "The configuration did not reload: no room", "The configuration did not reload: no room")
	ui.WaitMessages(t, want...)

	failure := errors.New("no such thing")
	for range 2 {
		m.ConfigFailed("b", false, failure)
	}
	want = append(want, "b: what it set in crush.config is not in effect: no such thing")
	ui.WaitMessages(t, want...)
	m.ConfigFailed("b", true, failure)
	ui.WaitMessages(t, append(want, "b: its last change to crush.config is not in effect: no such thing")...)
	m.ConfigFailed("nope", false, failure)
	require.NoError(t, m.Plugins()[0].ConfigErr)
	require.Equal(t, failure, m.Plugins()[1].ConfigErr)
}

// What the user turned off by hand stays off while the configuration that
// would say so can't be read.
func TestTurnedOffPluginStaysOff(t *testing.T) {
	t.Parallel()
	config := &fakeConfig{}
	m := luatest.LoadFiles(t, map[string]string{"a.lua": `crush.command("a", print)`}, lua.Options{Config: config}, nil)
	m.SetEnabled(t.Context(), "a", false)
	config.broken = errors.New("no room")
	m.Reload(t.Context())
	require.True(t, m.Plugins()[0].Disabled)
	require.Empty(t, m.Commands())
	config.broken = nil
	m.Reload(t.Context())
	require.False(t, m.Plugins()[0].Disabled, "the configuration says nothing about it")
}

// A crushrc can take a while. Neither the user who quits waits for it, nor the
// UI, which says on its own goroutine that there is another theme.
func TestNobodyWaitsForASlowConfig(t *testing.T) {
	t.Parallel()
	config := &fakeConfig{}
	m := luatest.LoadFiles(t, map[string]string{"a.lua": ""}, lua.Options{Config: config}, nil)
	config.took()
	config.hangs.Store(true)
	within(t, func() { m.SetTheme("dark", nil) })
	go m.Reload(context.Background())
	require.Eventually(t, func() bool { return slices.Contains(config.took(), "reload") }, waitFor, tick)
	within(t, m.Close)
}

func TestViewCannotChangeConfig(t *testing.T) {
	t.Parallel()
	config := &fakeConfig{}
	ui := &luatest.Fake{}
	m := luatest.LoadFiles(t, map[string]string{"a.lua": ""}, lua.Options{Config: config}, ui)
	view, err := m.NewTestView("a", `function() crush.config.a.one = 1 return "never" end`)
	require.NoError(t, err)
	require.Nil(t, view.Node(1, 1))
	require.EventuallyWithT(t, func(c *collect) {
		messages := ui.Messages()
		if assert.Len(c, messages, 1) {
			assert.Contains(c, messages[0], "a view can't change the configuration")
		}
	}, 30*time.Second, time.Millisecond)
	require.Equal(t, []string{"apply"}, config.took())
}

func TestDisabledPluginDoesNotRun(t *testing.T) {
	t.Parallel()
	config := &fakeConfig{values: map[string]any{"plugins.a.disabled": true}}
	ui := &luatest.Fake{}
	m := luatest.LoadFiles(t, map[string]string{"a.lua": `error("it ran")`}, lua.Options{Config: config}, ui)
	require.Len(t, m.Plugins(), 1)
	require.True(t, m.Plugins()[0].Disabled)
	require.NoError(t, m.Plugins()[0].Err)
	require.False(t, m.HandlesEvent("a.b"))
}

// Without a configuration there is none to read, and settings keep their
// defaults.
func TestPluginWithoutConfig(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `crush.on("a.b", function(ev) ev.got = { crush.settings { n = 1 }, crush.settings(), rawget(crush, "config") == nil } end)`)
	require.Equal(t, []any{map[string]any{"n": 1.0}, map[string]any{}, true}, m.Emit(t.Context(), "a.b", "", lua.Event{})["got"])
}

func TestParseSetting(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]any{
		"":            "",
		"hi there":    "hi there",
		"5":           5.0,
		"-1.5e3":      -1500.0,
		"1e999":       "1e999",
		"NaN":         "NaN",
		"007":         "007",
		"true":        true,
		"Yes":         true,
		"no":          false,
		"null":        "null",
		`"5"`:         `"5"`,
		"a,b":         "a,b",
		`["a", 1]`:    []any{"a", 1.0},
		`{"a": true}`: map[string]any{"a": true},
		"{broken":     "{broken",
		"\xff":        "\xff",
	} {
		require.Equal(t, want, lua.ParseSetting(text), "%q", text)
	}
}
