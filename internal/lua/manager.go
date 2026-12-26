// Package lua runs plugins written in Lua.
//
// A plugin is a Lua file that calls functions of the global crush table to
// add to Crush or to change it. The package has three parts:
//
//   - [Manager] loads a project's plugins and keeps what they registered, in
//     one registry per kind of thing. The rest of Crush reads those: the
//     agent asks for tools, the UI for commands and panels.
//   - [Plugin] is one plugin's interpreter, with the rules for running its
//     code: one thread of it at a time, and never on the UI's goroutine.
//   - Each remaining file adds one part of the crush table.
//
// What plugins act on is behind interfaces: [UI] is the terminal UI and
// [Host] the rest of Crush, such as sessions and the agent. The package
// imports neither, and a process without a UI still runs the rest of a
// plugin.
//
// A nil [Manager] is valid and has no plugins.
package lua

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/crush/internal/plugins"
	"github.com/charmbracelet/crush/internal/shell"
)

// stopTimeout bounds the stop handlers, so a plugin cannot keep Crush from
// exiting or reloading.
const stopTimeout = 2 * time.Second

// ErrNoUI is returned for requests to the UI in a process without one, such
// as crush run.
var ErrNoUI = errors.New("there is no UI")

// Options says which plugins a [Manager] loads and what they run with.
type Options struct {
	// Files returns the plugins' entry files in load order. It is asked
	// again on every reload.
	Files func() []string
	// WorkingDir is the project directory.
	WorkingDir string
	// Interactive means a terminal UI is going to attach. Requests to it
	// wait for that; without it they fail with [ErrNoUI].
	Interactive bool
	// Env returns the environment plugins see and their commands start
	// with. Nil means the process's.
	Env func() []string
	// ShellEnv returns what goes over the environment of commands so that
	// their ssh and gpg prompts reach the app, see [shell.WithEnv].
	ShellEnv func() []string
	// Coreutils says how commands run core utilities. Nil means the
	// shell's default.
	Coreutils func() shell.CoreutilsMode
	// DataDir and GlobalDataDir are where crush.store keeps the tables of
	// the project and those of the user. Without them, the tables last as
	// long as the process.
	DataDir, GlobalDataDir string
	// Config is what plugins read and change as crush.config. Without it
	// they have none, and no settings.
	Config Config
}

type interactiveKey struct{}

// WithInteractive marks ctx as belonging to a process that is going to show a
// terminal UI, for whoever creates the [Manager].
func WithInteractive(ctx context.Context) context.Context {
	return context.WithValue(ctx, interactiveKey{}, true)
}

// IsInteractive reports whether [WithInteractive] marked ctx.
func IsInteractive(ctx context.Context) bool {
	interactive, _ := ctx.Value(interactiveKey{}).(bool)
	return interactive
}

// UI is the terminal UI as plugins use it. Requests are the structs of this
// package that say so, such as [Notify].
type UI interface {
	// Do carries out one request and returns its result once there is
	// one, which for a dialog is when the user has answered. It is never
	// called on the UI's goroutine.
	Do(ctx context.Context, request any) (any, error)
	// Redraw asks for a new frame because a view changed. It must not
	// block.
	Redraw()
}

// Host is Crush without its UI as plugins use it: sessions, the agent, the
// config. Requests are structs of this package, as for [UI].
type Host interface {
	// Do carries out one request and returns its result.
	Do(ctx context.Context, request any) (any, error)
}

// Manager holds the plugins of one project.
type Manager struct {
	opts      Options
	busyLimit time.Duration

	mu       sync.RWMutex
	plugins  []*Plugin
	disabled map[string]bool     // plugins the user turned off, by name
	replaced map[string][]string // tools that plugins last replaced, by file
	started  bool
	hung     map[string]time.Time // when plugins last hung, by name
	changed  []func()
	early    []func() // what waits for the start, see log and notify

	swap    swap            // see reload.go
	open    context.Context // ends when Close begins
	closing context.CancelFunc

	ui      atomic.Pointer[UI]
	uiReady chan struct{} // closed once a UI attached
	host    atomic.Pointer[Host]
	session atomic.Pointer[string]
	moving  sync.Mutex // held while the session changes
	notices line
	notes   noteList
	states  lastStates

	handlers     registry[*handler]
	providers    registry[*Provider]
	tools        registry[*Tool]
	toolSwitches registry[*ToolSwitch]
	commandSet
	screen screen
	editor editorParts
	themes themeParts

	// What plugins make of the chat, see chat.go.
	drawers    registry[*Drawer] // of tool calls
	cards      registry[*Drawer]
	rewriters  registry[*Drawer]
	expansions registry[*bool]
}

// NewManager returns a manager without plugins. Load loads them.
func NewManager(opts Options) *Manager {
	if opts.Env == nil {
		opts.Env = os.Environ
	}
	m := &Manager{
		opts: opts, busyLimit: busyLimit, uiReady: make(chan struct{}),
		hung: make(map[string]time.Time), replaced: make(map[string][]string),
	}
	m.keysKnown = make(chan struct{})
	m.open, m.closing = context.WithCancel(context.Background())
	m.swap.reload, m.swap.renew = m.reloadSoon, m.renew
	return m
}

// Load runs every plugin's file. A plugin that fails is left out and keeps
// its error, see [Manager.Plugins]; the others load regardless, so one bad
// plugin never keeps Crush from starting.
func (m *Manager) Load(ctx context.Context) {
	if m == nil {
		return
	}
	end := m.swap.begin()
	m.load(ctx)
	end()
	m.notifyChanged()
}

func (m *Manager) load(ctx context.Context) {
	var files []string
	if m.opts.Files != nil && m.open.Err() == nil {
		files = m.opts.Files()
	}
	var loaded []*Plugin
	for i, file := range files {
		// The more specific of two plugins with one name wins, as for
		// everything else in Crush. Those come later.
		name, rest := plugins.LuaName(file), files[i+1:]
		if later := slices.IndexFunc(rest, func(other string) bool { return plugins.LuaName(other) == name }); later >= 0 {
			m.log(slog.LevelInfo, "Plugin replaced by one with the same name", "plugin", name, "old", file, "new", rest[later])
			continue
		}
		loaded = append(loaded, m.loadFile(ctx, file))
	}
	m.mu.Lock()
	m.plugins = loaded
	started := m.started
	m.mu.Unlock()
	if started {
		m.followConfig()
		m.startPlugins(loaded, true)
	}
}

// loadFile runs a plugin's file, unless the user turned the plugin off.
func (m *Manager) loadFile(ctx context.Context, file string) *Plugin {
	p := newPlugin(m, file)
	if m.isDisabled(p.name) {
		p.disabled = true
		p.close()
		return p
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(m.open, cancel)()
	if err := p.load(ctx); err != nil {
		m.log(slog.LevelError, "Failed to load plugin", "plugin", p.name, "file", p.file, "error", err)
		m.mu.RLock()
		before := m.replaced[file]
		m.mu.RUnlock()
		for _, name := range append(p.replacedTools(), before...) {
			p.setLost(name, true)
		}
		p.close()
		if lost := p.lostTools(); len(lost) > 0 {
			err = fmt.Errorf("%w; until that is fixed the agent has no %s, which the plugin replaces", err, joinWords(lost))
		}
		p.mu.Lock()
		p.err = err
		p.mu.Unlock()
	}
	return p
}

// maxEarly bounds the log records and messages from before the start.
const maxEarly = 1000

// log is [slog.Log] for what can happen while the plugins load. Crush opens
// its log after that, so until Start the records are kept.
func (m *Manager) log(level slog.Level, msg string, args ...any) {
	m.onceStarted(func() { slog.Log(context.Background(), level, msg, args...) })
}

// onceStarted calls fn now or, if the plugins have yet to start, then.
func (m *Manager) onceStarted(fn func()) {
	m.mu.Lock()
	started := m.started
	if !started && len(m.early) < maxEarly {
		m.early = append(m.early, fn)
	}
	m.mu.Unlock()
	if started {
		fn()
	}
}

// Start lets the plugins run: their timers begin, and events reach them.
func (m *Manager) Start() {
	if m == nil {
		return
	}
	m.mu.Lock()
	if m.started {
		m.mu.Unlock()
		return
	}
	m.started = true
	plugins, early := m.plugins, m.early
	m.early = nil
	m.mu.Unlock()
	for _, fn := range early {
		fn()
	}
	m.followConfig()
	m.startPlugins(plugins, false)
}

// Started reports whether the plugins run. In a command that only needs what
// their files add to the configuration, they never do.
func (m *Manager) Started() bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.started
}

func (m *Manager) startPlugins(plugins []*Plugin, reload bool) {
	for _, p := range plugins {
		if p.failure() == nil && !p.disabled {
			p.start()
		}
	}
	for _, h := range m.handlers.all() {
		if h.event == EventStart && slices.Contains(plugins, h.p) {
			done := make(chan struct{})
			h.p.mu.Lock()
			h.p.starting = append(h.p.starting, done)
			h.p.mu.Unlock()
			h.p.post("", func(ctx context.Context) {
				defer close(done)
				h.handle(ctx, Event{"reload": reload})
			})
		}
	}
	// On a server, each client hears of it when it connects.
	if n, failed := m.failure(plugins); failed && (m.opts.Interactive || reload) {
		m.notify(n)
	}
}

// Close unloads the plugins, telling them first.
func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.changed = nil // Nobody has to act on what goes away for good.
	m.mu.Unlock()
	m.closing()
	defer m.swap.begin()()
	plugins := m.unload()
	for _, p := range plugins {
		p.kill()
	}
	// Crush may exit right after this, and nobody would be left to end what
	// plugins have running.
	timeout := time.After(closeTimeout)
	for _, p := range plugins {
		p.mu.Lock()
		stuck := p.stuck
		p.mu.Unlock()
		if stuck {
			continue
		}
		select {
		case <-p.over:
		case <-timeout:
			slog.Warn("Leaving behind a plugin that does not stop", "plugin", p.name)
			return
		}
	}
}

func (m *Manager) unload() []*Plugin {
	m.mu.Lock()
	plugins := m.plugins
	m.plugins = nil
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, p := range plugins {
		wg.Go(p.retire)
	}
	wg.Wait()
	return plugins
}

// Info describes a plugin to the user.
type Info struct {
	Name string
	File string
	// Err is why the plugin did not load or had to be stopped, nil if it is
	// fine.
	Err error
	// ConfigErr is why something that the plugin set in the configuration is
	// not in effect, nil if nothing like that happened.
	ConfigErr error
	// Disabled means that the user turned the plugin off, so it did not run.
	Disabled bool
	// Added counts what the plugin added, by kind in words for the user, such
	// as "command".
	Added map[string]int
}

// Summary says what the plugin added, "" if that is nothing.
func (i Info) Summary() string {
	parts := make([]string, 0, len(i.Added))
	for _, kind := range slices.Sorted(maps.Keys(i.Added)) {
		n := i.Added[kind]
		if n > 1 {
			kind += "s"
		}
		parts = append(parts, fmt.Sprintf("%d %s", n, kind))
	}
	return strings.Join(parts, ", ")
}

// Plugins describes every plugin in load order, including those that failed
// or are turned off.
func (m *Manager) Plugins() []Info {
	var infos []Info
	for _, p := range m.all() {
		p.mu.Lock()
		failure, rejected := p.err, p.rejected
		p.mu.Unlock()
		infos = append(infos, Info{Name: p.name, File: p.file, Err: failure, ConfigErr: rejected, Disabled: p.disabled, Added: p.counts()})
	}
	return infos
}

func (m *Manager) all() []*Plugin {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return slices.Clone(m.plugins)
}

// OnChange calls fn whenever plugins register or remove something, and after
// a reload. fn runs on any goroutine and must not block.
func (m *Manager) OnChange(fn func()) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.changed = append(m.changed, fn)
}

func (m *Manager) notifyChanged() {
	if m.swap.running() {
		// Once is enough, when it is over.
		return
	}
	m.mu.RLock()
	listeners := slices.Clone(m.changed)
	m.mu.RUnlock()
	for _, fn := range listeners {
		fn()
	}
}

// AttachUI connects the terminal UI. Requests made before wait for it.
func (m *Manager) AttachUI(ui UI) {
	if m == nil {
		return
	}
	if m.ui.Swap(&ui) == nil {
		close(m.uiReady)
	}
}

// AttachHost connects the rest of Crush. It comes before [Manager.Start].
func (m *Manager) AttachHost(host Host) {
	if m != nil {
		m.host.Store(&host)
	}
}

// doHost asks the host for something and waits for the result.
func (m *Manager) doHost(ctx context.Context, request any) (any, error) {
	host := m.host.Load()
	if host == nil {
		return nil, errLoading
	}
	return (*host).Do(ctx, request)
}

// SetSession says which session the user is in, "" for none yet. Plugins
// hear of a change as [EventSessionChange].
func (m *Manager) SetSession(id string) {
	if m == nil {
		return
	}
	// Two users of a server may go to other sessions at the same time. The
	// last event has to be about the one that stays.
	m.moving.Lock()
	defer m.moving.Unlock()
	var previous string
	if old := m.session.Swap(&id); old != nil {
		previous = *old
	}
	if previous != id {
		m.changeSession(id)
		m.Post(EventSessionChange, "", Event{"session": id, "previous": previous})
	}
}

// Session returns the session the user is in, "" for none.
func (m *Manager) Session() string {
	if m == nil {
		return ""
	}
	if id := m.session.Load(); id != nil {
		return *id
	}
	return ""
}

// do asks the UI for something and waits for the result.
func (m *Manager) do(ctx context.Context, request any) (any, error) {
	if m.ui.Load() == nil {
		if !m.opts.Interactive {
			if n, ok := request.(Notify); ok {
				// The clients of a server have a UI.
				return m.doHost(ctx, n)
			}
			return nil, ErrNoUI
		}
		select {
		case <-m.uiReady:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return (*m.ui.Load()).Do(ctx, request)
}

// notify shows a message without waiting for the UI. Messages keep their
// order, so the last one is what stays on screen.
func (m *Manager) notify(n Notify) {
	m.onceStarted(func() {
		m.notices.add(func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			if _, err := m.do(ctx, n); err != nil {
				slog.Info("Plugin message not shown", "plugin", n.Plugin, "message", n.Text, "error", err)
			}
		})
	})
}

func (m *Manager) redraw() {
	if ui := m.ui.Load(); ui != nil {
		(*ui).Redraw()
	}
}

// Level says how a [Notify] message is meant.
type Level string

// Values of [Level].
const (
	LevelInfo    Level = "info"
	LevelSuccess Level = "success"
	LevelWarn    Level = "warn"
	LevelError   Level = "error"
)

// Notify asks the UI to show a short message. Without one the [Host] gets it.
type Notify struct {
	Plugin string
	Text   string
	Level  Level
	// TTL is how long to show it. Zero means the UI's default.
	TTL time.Duration
	// Desktop also sends it as a desktop notification, which the user
	// only sees while Crush is not focused.
	Desktop bool
}

// maxWaiting is how many functions wait in a [line]. If there are more, they
// are messages from a loop, which would go on for a long time after it.
const maxWaiting = 100

// line runs functions one after another on a goroutine of its own. Of those
// that wait only the last maxWaiting count.
type line struct {
	mu      sync.Mutex
	tasks   []func()
	running bool
}

func (l *line) add(task func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.tasks = append(l.tasks, task)
	l.tasks = l.tasks[max(0, len(l.tasks)-maxWaiting):]
	if !l.running {
		l.running = true
		go l.run()
	}
}

func (l *line) run() {
	for {
		l.mu.Lock()
		if len(l.tasks) == 0 {
			l.running = false
			l.mu.Unlock()
			return
		}
		task := l.tasks[0]
		l.tasks = l.tasks[1:]
		l.mu.Unlock()
		task()
	}
}

// registry keeps what plugins registered of one kind, oldest first.
type registry[T any] struct {
	mu      sync.RWMutex
	nextID  int
	entries []entry[T]
}

type entry[T any] struct {
	id    int
	value T
}

// add registers value and returns how to take it back.
func (r *registry[T]) add(value T) (remove func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id := r.nextID
	r.nextID++
	// Readers keep the slice they got, so never change it in place.
	r.entries = append(slices.Clip(r.entries), entry[T]{id: id, value: value})
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		i, found := slices.BinarySearchFunc(r.entries, id, func(e entry[T], id int) int { return cmp.Compare(e.id, id) })
		if found {
			r.entries = slices.Concat(r.entries[:i], r.entries[i+1:])
		}
	}
}

// all returns what is registered, oldest first.
func (r *registry[T]) all() []T {
	r.mu.RLock()
	entries := r.entries
	r.mu.RUnlock()
	values := make([]T, len(entries))
	for i, e := range entries {
		values[i] = e.value
	}
	return values
}

// register adds value to r for the plugin and returns how to take it back,
// telling the rest of Crush both times.
func register[T any](p *Plugin, r *registry[T], value T) (remove func()) {
	undo := r.add(value)
	p.count(value, 1)
	p.m.notifyChanged()
	return func() {
		undo()
		p.count(value, -1)
		p.m.notifyChanged()
	}
}
