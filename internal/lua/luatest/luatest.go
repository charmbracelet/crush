// Package luatest runs Lua plugins in tests.
package luatest

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Load runs source as a plugin called "test" and starts it. The test fails
// if the plugin does not load. fake may be nil, for a process that has
// neither a UI nor a host.
func Load(t testing.TB, source string, fake *Fake) *lua.Manager {
	t.Helper()
	m := LoadFiles(t, map[string]string{"test.lua": source}, lua.Options{}, fake)
	for _, p := range m.Plugins() {
		require.NoError(t, p.Err, "plugin %s", p.Name)
	}
	return m
}

// Node returns what a view draws in width by height cells, given as the body
// of the view's function, in which ui is crush.ui.
func Node(t testing.TB, width, height int, body string) *lua.Node {
	t.Helper()
	fake := &Fake{}
	m := Load(t, "ui = crush.ui\nfunction view(w, h) "+body+"\nend", fake)
	view, err := m.NewTestView("test", "view")
	require.NoError(t, err)
	var node *lua.Node
	require.Eventually(t, func() bool {
		node = view.Node(width, height)
		return node != nil || len(fake.Messages()) > 0
	}, 30*time.Second, time.Millisecond)
	require.NotNil(t, node, "%s", fake.Messages())
	return node
}

// LoadFiles writes files, given by path, to a directory, loads those directly
// in it as plugins and starts them. Failures are in [lua.Manager.Plugins].
func LoadFiles(t testing.TB, files map[string]string, opts lua.Options, fake *Fake) *lua.Manager {
	t.Helper()
	dir := t.TempDir()
	var entries []string
	for name, source := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(source), 0o644))
		if filepath.Dir(path) == dir {
			entries = append(entries, path)
		}
	}
	slices.Sort(entries)
	opts.Files = func() []string { return entries }
	if opts.WorkingDir == "" {
		opts.WorkingDir = dir
	}
	if opts.DataDir == "" {
		opts.DataDir = t.TempDir()
	}
	if opts.GlobalDataDir == "" {
		opts.GlobalDataDir = t.TempDir()
	}
	return Start(t, opts, fake)
}

// Start loads the plugins that opts names and starts them.
func Start(t testing.TB, opts lua.Options, fake *Fake) *lua.Manager {
	t.Helper()
	opts.Interactive = fake != nil && !fake.NoUI
	m := lua.NewManager(opts)
	if opts.Interactive {
		m.AttachUI(fake)
	}
	if fake != nil {
		m.AttachHost(fake)
	}
	m.Load(t.Context())
	t.Cleanup(m.Close)
	m.Start()
	return m
}

// Fake stands in for the rest of Crush, both as [lua.UI] and as [lua.Host].
// It records what plugins ask for and answers with Answer.
type Fake struct {
	// Answer returns the result of a request. Nil answers nothing.
	Answer func(request any) (any, error)
	// NoUI leaves out the UI, as in crush run.
	NoUI bool

	mu       sync.Mutex
	requests []any
	redraws  int
}

// Do implements [lua.UI] and [lua.Host].
func (f *Fake) Do(_ context.Context, request any) (any, error) {
	f.mu.Lock()
	f.requests = append(f.requests, request)
	f.mu.Unlock()
	if f.Answer == nil {
		return nil, nil
	}
	return f.Answer(request)
}

// Redraw implements [lua.UI].
func (f *Fake) Redraw() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.redraws++
}

// Redraws is how often a new frame was asked for.
func (f *Fake) Redraws() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.redraws
}

// Requests returns what was asked so far.
func (f *Fake) Requests() []any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.requests)
}

// Forget drops the requests so far. A new Fake in the same place would race
// with a request that is about to end.
func (f *Fake) Forget() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = nil
}

// Messages returns the texts of the [lua.Notify] requests so far. Plugins in
// tests use crush.notify to say what happened.
func (f *Fake) Messages() []string {
	var texts []string
	for _, r := range f.Requests() {
		if n, ok := r.(lua.Notify); ok {
			texts = append(texts, n.Text)
		}
	}
	return texts
}

// WaitMessages waits until the plugins have shown exactly the given
// messages, in this order.
func (f *Fake) WaitMessages(t testing.TB, want ...string) {
	t.Helper()
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		require.Equal(c, want, f.Messages())
	}, 30*time.Second, 5*time.Millisecond)
}
