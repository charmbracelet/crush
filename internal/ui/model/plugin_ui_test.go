package model

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/ui/completions"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// pluginUI is a UI with Lua plugins that the test itself runs, instead of a
// program: it handles messages while the test waits for something, and stands
// still in between, so the test can look at its state and change it.
type pluginUI struct {
	*UI
	t       testing.TB
	ws      *pluginWorkspace
	plugins *lua.Manager
	msgs    chan tea.Msg
	// frame is what the UI drew last, and shown its text without colors. As
	// with Bubble Tea, there is a new one after every message.
	frame tea.View
	shown string
	// eachFrame is called after every message, if a test sets it.
	eachFrame func()
	// now is the time for dialogs. Those that open by themselves ignore the
	// keyboard until the user has had the time to notice them.
	now time.Time
}

// newPluginUI returns a UI in an empty session, with the input focused and
// with source as a plugin called "test".
func newPluginUI(t testing.TB, source string) *pluginUI {
	t.Helper()
	return newPluginsUI(t, luatest.Load(t, source, &luatest.Fake{}))
}

// newPluginsUI is newPluginUI for any plugins, or none if they are nil.
func newPluginsUI(t testing.TB, plugins *lua.Manager) *pluginUI {
	t.Helper()
	p := &pluginUI{UI: newFrameTestUI(t), t: t, plugins: plugins, msgs: make(chan tea.Msg), now: time.Now()}
	p.ws = &pluginWorkspace{plugins: plugins}
	p.ws.agentReady = true
	p.ws.cfg = &config.Config{
		Options:   &config.Options{TUI: &config.TUIOptions{}},
		Providers: csync.NewMap[string, config.ProviderConfig](),
	}
	p.com.Workspace = p.ws
	p.header = newHeader(p.com)
	p.attachments = attachments.New(attachments.NewRenderer(p.com.Styles.Attachments), attachmentsKeymap(p.keyMap))
	p.completions = completions.New(p.com.Styles.Completions.Normal, p.com.Styles.Completions.Focused, p.com.Styles.Completions.Match)
	p.dialog.SetClock(func() time.Time { return p.now })
	p.session = &session.Session{ID: "s1"}
	p.chat.ClearMessages()
	p.focus = uiFocusEditor
	p.readyPlaceholder = "Ready!"
	p.notifyWindowFocused = true
	p.refresh()
	p.attachPlugins(p.send)
	p.draw()
	return p
}

// refresh has the UI ask for the state of the project, as it does now and
// then.
func (p *pluginUI) refresh() {
	for _, cmd := range []tea.Cmd{p.dispatchBusyRefresh(), p.dispatchPromptQueueRefresh(), p.dispatchLSPRefresh(), p.dispatchMCPRefresh()} {
		p.Update(cmd())
	}
}

// send gets msg to the UI from another goroutine. As [tea.Program.Send] does,
// it blocks until the UI takes it, or until all is over.
func (p *pluginUI) send(msg tea.Msg) {
	select {
	case p.msgs <- msg:
	case <-p.t.Context().Done():
	}
}

// run runs cmd as Bubble Tea does: what is in a batch at the same time, and
// what is in a sequence in order.
func (p *pluginUI) run(cmd tea.Cmd) { go p.runNow(cmd) }

func (p *pluginUI) runNow(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		var running sync.WaitGroup
		for _, cmd := range batch {
			running.Go(func() { p.runNow(cmd) })
		}
		running.Wait()
		return
	}
	// The type of a sequence is not exported.
	if sequence := reflect.ValueOf(msg); sequence.Kind() == reflect.Slice && sequence.Type().Elem() == reflect.TypeFor[tea.Cmd]() {
		for i := range sequence.Len() {
			p.runNow(sequence.Index(i).Interface().(tea.Cmd))
		}
		return
	}
	if msg != nil {
		p.send(msg)
	}
}

// update hands msg to the UI and draws a frame.
func (p *pluginUI) update(msg tea.Msg) {
	_, cmd := p.Update(msg)
	p.draw()
	if p.eachFrame != nil {
		p.eachFrame()
	}
	p.run(cmd)
}

func (p *pluginUI) draw() {
	p.frame = p.View()
	p.shown = ansi.Strip(p.frame.Content)
}

// screen returns how the UI looks now, without colors, for tests that changed
// its state themselves.
func (p *pluginUI) screen() string { return ansi.Strip(p.View().Content) }

// until handles messages until ok returns true. Where that is about the
// screen, ok looks at p.shown or p.frame: if it drew the UI itself, nobody
// would notice that a plugin's change does not lead to a new frame.
func (p *pluginUI) until(what string, ok func() bool) {
	p.t.Helper()
	timeout := time.After(time.Minute)
	for !ok() {
		select {
		case msg := <-p.msgs:
			p.update(msg)
		case <-time.After(time.Millisecond):
			// Not all that tests wait for comes with a message.
		case <-timeout:
			p.t.Fatalf("Timed out: %s. The screen:\n%s", what, p.screen())
		}
	}
}

// await runs f beside the UI, which handles messages until f is done.
func (p *pluginUI) await(what string, f func()) {
	p.t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	p.until(what, func() bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	})
}

// wait handles messages for a while.
func (p *pluginUI) wait(while time.Duration) {
	p.t.Helper()
	start := time.Now()
	p.until("letting time go by", func() bool { return time.Since(start) >= while })
}

// settle handles what is on its way, except for the next frame of a spinner,
// which takes longer.
func (p *pluginUI) settle() {
	p.t.Helper()
	timeout := time.After(time.Minute)
	for {
		select {
		case msg := <-p.msgs:
			p.update(msg)
		case <-time.After(30 * time.Millisecond):
			return
		case <-timeout:
			p.t.Fatalf("The UI never comes to rest. The screen:\n%s", p.screen())
		}
	}
}

// shows waits for a frame with all of these texts, which it returns, and
// until the user has noticed them.
func (p *pluginUI) shows(texts ...string) string {
	p.t.Helper()
	p.until(fmt.Sprintf("showing %q", texts), func() bool {
		return !slices.ContainsFunc(texts, func(text string) bool { return !strings.Contains(p.shown, text) })
	})
	p.now = p.now.Add(2 * time.Second)
	return p.shown
}

// showsNo waits for a frame without text, which it returns.
func (p *pluginUI) showsNo(text string) string {
	p.t.Helper()
	p.until(fmt.Sprintf("hiding %q", text), func() bool { return !strings.Contains(p.shown, text) })
	return p.shown
}

var keyCodes = map[string]rune{
	"enter": tea.KeyEnter, "esc": tea.KeyEscape, "tab": tea.KeyTab, "backspace": tea.KeyBackspace,
	"up": tea.KeyUp, "down": tea.KeyDown,
	"f2": tea.KeyF2, "f5": tea.KeyF5, "f6": tea.KeyF6, "f7": tea.KeyF7,
}

// keyPress returns a key by its name, such as "a", "enter" or "ctrl+p".
func keyPress(name string) tea.KeyPressMsg {
	if code, ok := keyCodes[name]; ok {
		return tea.KeyPressMsg{Code: code}
	}
	letter, ctrl := strings.CutPrefix(name, "ctrl+")
	runes := []rune(letter)
	switch {
	case len(runes) != 1:
		panic("no such key: " + name)
	case ctrl:
		return tea.KeyPressMsg{Code: runes[0], Mod: tea.ModCtrl}
	}
	return tea.KeyPressMsg{Code: runes[0], Text: letter}
}

// press presses keys by their names, one after another.
func (p *pluginUI) press(names ...string) {
	for _, name := range names {
		p.update(keyPress(name))
	}
}

func (p *pluginUI) typeText(text string) {
	for _, r := range text {
		p.press(string(r))
	}
}

func (p *pluginUI) click(x, y int, button tea.MouseButton) {
	p.update(tea.MouseClickMsg{X: x, Y: y, Button: button})
	p.update(tea.MouseReleaseMsg{X: x, Y: y, Button: button})
}

// resize changes the size of the terminal, and lets the chat adapt to it.
func (p *pluginUI) resize(width, height int) {
	p.Update(tea.WindowSizeMsg{Width: width, Height: height})
	finishChatWarm(p.t, p.chat)
	p.updateLayoutAndSize()
	p.draw()
}

// fire hands an event to the plugins. They may ask the user before they are
// done with it, so the test goes on, and gets it back from [pluginUI.result].
func (p *pluginUI) fire(ctx context.Context, event string, fields lua.Event) (done <-chan lua.Event) {
	result := make(chan lua.Event, 1)
	go func() { result <- p.plugins.Emit(ctx, event, "", fields) }()
	return result
}

// result waits until the plugins are done with an event.
func (p *pluginUI) result(done <-chan lua.Event) (ev lua.Event) {
	p.t.Helper()
	p.await("handling an event", func() { ev = <-done })
	return ev
}

// emit fires an event and waits until the plugins are done with it.
func (p *pluginUI) emit(event string, fields lua.Event) lua.Event {
	p.t.Helper()
	return p.result(p.fire(p.t.Context(), event, fields))
}

// evalPlugin is a plugin in which [pluginUI.ask] can run code.
const evalPlugin = `
	crush.on("test.eval", function(ev)
		local code = loadstring("return " .. ev.code) or assert(loadstring(ev.code))
		local ok, value = pcall(code)
		if ok then ev.value = value else ev.failed = value end
	end)
`

// ask runs an expression in the plugin and returns its value.
func (p *pluginUI) ask(expression string) any {
	p.t.Helper()
	ev := p.emit("test.eval", lua.Event{"code": expression})
	require.Nil(p.t, ev["failed"], expression)
	return ev["value"]
}

// pluginWorkspace is a project whose agent takes every prompt. The UI asks it
// from several goroutines.
type pluginWorkspace struct {
	testWorkspace
	plugins *lua.Manager

	busy      atomic.Bool // with another session
	model     workspace.AgentModel
	jobs      int
	lspStates map[string]workspace.LSPClientInfo
	mcpStates map[string]mcp.ClientInfo
	history   []message.Message // the user's prompts, newest first

	mu      sync.Mutex
	prompts []string
	log     []string // what else the UI had it do
}

func (w *pluginWorkspace) logf(format string, args ...any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.log = append(w.log, fmt.Sprintf(format, args...))
}

// done returns what the UI had the project do, other than run prompts.
func (w *pluginWorkspace) done() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.log)
}

// sent returns the prompts that the agent got.
func (w *pluginWorkspace) sent() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.prompts)
}

func (w *pluginWorkspace) AgentRun(_ context.Context, _, prompt string, files ...message.Attachment) error {
	for _, file := range files {
		w.logf("attached %s", file.FileName)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.prompts = append(w.prompts, prompt)
	return nil
}

func (w *pluginWorkspace) Plugins() *lua.Manager                            { return w.plugins }
func (w *pluginWorkspace) AgentIsBusy() bool                                { return w.busy.Load() }
func (w *pluginWorkspace) AgentModel() workspace.AgentModel                 { return w.model }
func (w *pluginWorkspace) AgentQueuedPromptsList(string) []string           { return nil }
func (w *pluginWorkspace) AgentRunningBackgroundJobs(string) int            { return w.jobs }
func (w *pluginWorkspace) LSPGetStates() map[string]workspace.LSPClientInfo { return w.lspStates }
func (w *pluginWorkspace) MCPGetStates() map[string]mcp.ClientInfo          { return w.mcpStates }

func (w *pluginWorkspace) AgentSessionStatus(string) (bool, workspace.AgentModel) {
	return false, w.model
}

func (w *pluginWorkspace) ListUserMessages(context.Context, string) ([]message.Message, error) {
	return w.history, nil
}
