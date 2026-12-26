package lua

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	glua "github.com/yuin/gopher-lua"
)

const (
	// reloadPause is the shortest time between two reloads that plugins ask
	// for, so one that reloads whenever it starts does not keep Crush busy.
	reloadPause = time.Second

	// hangPause is the time in which a plugin that hangs twice is turned
	// off. What hangs keeps a processor busy until Crush exits.
	hangPause = time.Minute

	// startBudget is how long [Manager.AwaitStart] waits, as a start handler
	// may go on for as long as Crush does.
	startBudget = 5 * time.Second

	// failureTTL is how long Crush says that a plugin did not load. It is
	// longer than for other messages because it shows up while Crush starts.
	failureTTL = 20 * time.Second
)

// swap lets a [Manager] exchange plugins while the rest of Crush uses them.
// Meanwhile events wait for the new plugins: a reload in the middle of a turn
// must not let a tool call slip past a plugin that would have stopped it.
// What the agent already waits for finishes in the old plugin instead, see
// [Plugin.hold].
type swap struct {
	busy sync.Mutex // held during a swap
	// steady is held for reading in [Manager.Steady], and for a moment for
	// writing when a swap begins.
	steady sync.RWMutex

	mu    sync.Mutex
	done  chan struct{} // closed at the end of the swap, nil without one
	later []func()      // run then
	ended time.Time     // when the last swap was over
	asked bool          // a plugin asked for a reload that has not begun

	// reload is [Manager.reloadSoon], and renew is [Manager.renew]. If
	// plugins called those directly, the list of modules would depend on
	// itself.
	reload func()
	renew  func(stuck *Plugin)
}

// begin starts a swap once no other is running. The returned function ends
// it.
func (s *swap) begin() (end func()) {
	s.busy.Lock()
	done := make(chan struct{})
	s.steady.Lock()
	s.mu.Lock()
	s.done = done
	s.mu.Unlock()
	s.steady.Unlock()
	return func() {
		s.mu.Lock()
		// What comes in meanwhile waits for the lock, so it can't overtake
		// these.
		for _, task := range s.later {
			task()
		}
		s.done, s.later, s.ended = nil, nil, time.Now()
		s.mu.Unlock()
		close(done)
		s.busy.Unlock()
	}
}

func (s *swap) running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.done != nil
}

// postpone has task run at the end of the swap. It reports whether one is
// running. task must neither wait for anything nor use the swap.
func (s *swap) postpone(task func()) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done == nil {
		return false
	}
	s.later = append(s.later, task)
	return true
}

// listeners returns the handlers of an event and keeps their plugins from
// going away until done is called. During a swap it waits for the new
// plugins, unless the caller is code of a plugin that the swap waits for.
func (m *Manager) listeners(ctx context.Context, event, name string) (handlers []*handler, done func()) {
	for {
		m.swap.mu.Lock()
		swapped := m.swap.done
		if swapped == nil || partOfSwap(ctx) {
			for _, h := range m.handlers.all() {
				if h.wants(event, name) && h.p.hold() {
					handlers = append(handlers, h)
				}
			}
			m.swap.mu.Unlock()
			return handlers, func() {
				for _, h := range handlers {
					h.p.letGo()
				}
			}
		}
		m.swap.mu.Unlock()
		select {
		case <-swapped:
		case <-ctx.Done():
			return nil, func() {}
		}
	}
}

// partOfSwap reports whether ctx belongs to code that a swap waits for, which
// must not wait for the swap in turn.
func partOfSwap(ctx context.Context) bool {
	return ctx.Value(loadingKey{}) != nil || ctx.Value(stoppingKey{}) != nil
}

// Reload loads the plugins again from their files. It may be called at any
// time, but not on the UI's goroutine, since it waits for the plugins. It
// reports whether that went well. If not, the user has been told.
func (m *Manager) Reload(ctx context.Context) bool {
	if m == nil {
		return true
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// A crushrc can run for a while, and Close waits for this to end.
	defer context.AfterFunc(m.open, cancel)()
	end := m.swap.begin()
	// Without the providers of the plugins, the configuration would fall back
	// to other models, so it is read while they are still there.
	ok := m.reloadConfig(ctx)
	m.unload()
	m.load(ctx)
	end()
	m.notifyChanged()
	return ok && !slices.ContainsFunc(m.Plugins(), func(info Info) bool { return info.Err != nil || info.ConfigErr != nil })
}

// Reloading reports whether plugins are being loaded or unloaded, so that
// what they add may be missing for the moment. Whoever listens with
// [Manager.OnChange] hears when that is over.
func (m *Manager) Reloading() bool { return m != nil && m.swap.running() }

// Steady runs read, which looks at what plugins add, unless they are being
// loaded or unloaded: some of it would be missing. Until read returns, that
// can't begin either, so read must not wait for a plugin. Whoever listens with
// [Manager.OnChange] hears when there is something to read again.
func (m *Manager) Steady(read func()) {
	if m != nil {
		m.swap.steady.RLock()
		defer m.swap.steady.RUnlock()
		if m.swap.running() {
			return
		}
	}
	read()
}

// Settle waits until plugins are neither being loaded nor unloaded, for those
// who can't do with less than everything they add. It must not be called on
// the UI's goroutine, nor with a lock that [Config.Apply] waits for.
func (m *Manager) Settle(ctx context.Context) {
	if m == nil || partOfSwap(ctx) {
		return
	}
	for {
		m.swap.mu.Lock()
		done := m.swap.done
		m.swap.mu.Unlock()
		if done == nil {
			return
		}
		select {
		case <-done:
		case <-ctx.Done():
			return
		}
	}
}

// AwaitStart waits a few seconds for the start handlers of the plugins to be
// done, for those who miss something that one of them may be about to add.
func (m *Manager) AwaitStart(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, startBudget)
	defer cancel()
	for _, p := range m.all() {
		p.mu.Lock()
		starting := p.starting
		p.mu.Unlock()
		for _, done := range starting {
			select {
			case <-done:
			case <-p.ctx.Done():
			case <-ctx.Done():
				return
			}
		}
	}
}

// SetEnabled turns a plugin off, or on again, whatever the configuration says,
// until that is next read. Like [Manager.Reload] it waits for the plugin.
func (m *Manager) SetEnabled(ctx context.Context, name string, on bool) {
	if m == nil {
		return
	}
	end := m.swap.begin()
	m.mu.Lock()
	if m.disabled == nil {
		m.disabled = make(map[string]bool)
	}
	m.disabled[name] = !on
	m.mu.Unlock()
	m.loadAgain(ctx, func(p *Plugin) bool { return p.name == name })
	end()
	m.notifyChanged()
}

// loadAgain puts a new instance in the place of the plugin that matches, if
// there is one. It is part of a swap.
func (m *Manager) loadAgain(ctx context.Context, matches func(*Plugin) bool) {
	plugins := m.all()
	i := slices.IndexFunc(plugins, matches)
	if i < 0 {
		return
	}
	plugins[i].retire()
	plugins[i] = m.loadFile(ctx, plugins[i].file)
	m.mu.Lock()
	m.plugins = plugins
	started := m.started
	m.mu.Unlock()
	if started {
		m.followConfig()
		m.startPlugins(plugins[i:i+1], true)
	}
}

// renew puts a new instance in the place of a plugin that was given up, which
// may be one that has a say in what the agent does. If that keeps hanging, it
// stays off.
func (m *Manager) renew(stuck *Plugin) {
	m.mu.Lock()
	again := time.Since(m.hung[stuck.name]) < hangPause
	m.hung[stuck.name] = time.Now()
	m.mu.Unlock()
	text := "Plugin %s hung, so Crush loaded it again"
	if again {
		text = "Plugin %s hung again, so Crush turned it off. Load it again in Plugins"
	}
	slog.Error("Gave up on a plugin that can't be stopped", "plugin", stuck.name, "again", again)
	m.notify(Notify{Plugin: stuck.name, Text: fmt.Sprintf(text, stuck.name), Level: LevelError, TTL: failureTTL})
	end := m.swap.begin()
	if again {
		stuck.close()
	} else {
		m.loadAgain(m.open, func(p *Plugin) bool { return p == stuck })
	}
	end()
	m.notifyChanged()
}

// isDisabled reports whether the user turned a plugin off, in the
// configuration or with [Manager.SetEnabled].
func (m *Manager) isDisabled(name string) bool {
	m.mu.RLock()
	disabled, chosen := m.disabled[name]
	m.mu.RUnlock()
	if chosen || m.opts.Config == nil {
		return disabled
	}
	disabled, _ = m.opts.Config.Get([]string{"plugins", name, "disabled"}).(bool)
	return disabled
}

// reloadSoon reloads the plugins without holding up the one that asks.
func (m *Manager) reloadSoon() {
	m.swap.mu.Lock()
	defer m.swap.mu.Unlock()
	if m.swap.asked {
		return
	}
	m.swap.asked = true
	reload := func() {
		m.swap.mu.Lock()
		m.swap.asked = false
		m.swap.mu.Unlock()
		if m.Reload(context.Background()) {
			m.notify(Notify{Text: "Plugins reloaded", Level: LevelInfo})
		}
	}
	if m.swap.done != nil {
		// Start handlers can be faster than the end of the reload that they
		// are part of.
		m.swap.later = append(m.swap.later, func() { time.AfterFunc(reloadPause, reload) })
		return
	}
	time.AfterFunc(time.Until(m.swap.ended.Add(reloadPause)), reload)
}

// reload implements crush.reload(). It ends the call it is made from, since
// that runs in a plugin which is about to be unloaded.
func (p *Plugin) reload(L *glua.LState) int {
	ctx := L.Context()
	switch {
	case ctx.Value(loadingKey{}) != nil:
		L.RaiseError("%s", errLoading.Error())
	case isDrawing(ctx):
		L.RaiseError("%s", errDrawing.Error())
	}
	p.m.swap.reload()
	if end, ok := ctx.Value(endKey{}).(context.CancelCauseFunc); ok {
		end(errClosed)
	}
	L.RaiseError("canceled")
	return 0
}

// retire unloads a plugin that may be running, telling it first. Its stop
// handlers run after what is still queued for it.
func (p *Plugin) retire() {
	p.mu.Lock()
	listens := p.started && !p.stuck
	p.mu.Unlock()
	handlers := slices.DeleteFunc(p.m.handlers.all(), func(h *handler) bool { return h.p != p || h.event != EventStop })
	if listens && len(handlers) > 0 {
		done := make(chan struct{})
		p.post("", func(ctx context.Context) {
			defer close(done)
			for _, h := range handlers {
				_, err := h.run(context.WithValue(ctx, stoppingKey{}, true), Event{})
				p.report("the stop handler", err)
			}
		})
		select {
		case <-done:
		case <-time.After(stopTimeout):
		}
	}
	p.close()
}

// Failure is what to tell the user about plugins that did not load, if there
// are any.
func (m *Manager) Failure() (n Notify, failed bool) { return m.failure(m.all()) }

func (m *Manager) failure(plugins []*Plugin) (n Notify, failed bool) {
	var names []string
	var err error
	for _, p := range plugins {
		if failure := p.failure(); failure != nil {
			names, err = append(names, p.name), failure
		}
	}
	if len(names) == 0 {
		return Notify{}, false
	}
	hint := "see Plugins in the palette"
	if !m.opts.Interactive {
		// The clients of a server have no such list.
		hint = "see crush plugin check"
	}
	n = Notify{Level: LevelError, TTL: failureTTL}
	if len(names) == 1 {
		n.Plugin, n.Text = names[0], fmt.Sprintf("Plugin %s did not load, %s: %v", names[0], hint, err)
	} else {
		n.Text = fmt.Sprintf("Plugins %s did not load, %s", joinWords(names), hint)
	}
	return n, true
}

// addedKind is what the user is told that a plugin adds with a registration, ""
// for what is too small to mention, such as the shape of the cursor.
func addedKind(value any) string {
	switch value.(type) {
	case *command:
		return "command"
	case *shortcut:
		return "key"
	case *binding:
		return "changed key"
	case *Tool:
		return "tool"
	case *Provider:
		return "provider"
	case *Panel:
		return "panel"
	case *Drawer:
		return "chat view"
	case *Completer:
		return "completion"
	case *Theme:
		return "theme"
	}
	return ""
}

// count remembers that the plugin registered n more things like value, for
// [Info.Added].
func (p *Plugin) count(value any, n int) {
	kind := addedKind(value)
	if kind == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.added == nil {
		p.added = make(map[string]int)
	}
	p.added[kind] += n
}

// counts returns what the plugin has registered by kind, event handlers
// included.
func (p *Plugin) counts() map[string]int {
	counts := make(map[string]int)
	for _, h := range p.m.handlers.all() {
		if h.p == p {
			counts["event handler"]++
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for kind, n := range p.added {
		if n > 0 {
			counts[kind] = n
		}
	}
	return counts
}
