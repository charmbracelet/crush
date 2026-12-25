package lua

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/crush/internal/plugins"
	glua "github.com/yuin/gopher-lua"
	"github.com/yuin/gopher-lua/parse"
)

const (
	// loadTimeout bounds how long a plugin's file may take to run, as for a
	// crushrc: Crush waits for it on startup.
	loadTimeout = 30 * time.Second

	// busyLimit is how long a plugin's code may run without waiting for
	// anything. Nothing else of the plugin runs meanwhile, so code that
	// takes longer is taken for an endless loop.
	busyLimit = 10 * time.Second

	// stuckGrace is how long a canceled call gets to end by itself. Lua code
	// does at its next step. But functions of Lua's library can't be
	// interrupted, and some take forever, such as a search for an unlucky
	// pattern. Those are left behind, so that nobody has to wait for them.
	stuckGrace = 250 * time.Millisecond

	// closeTimeout bounds how long Crush waits, when it exits, for the code
	// of plugins and the commands they run to end.
	closeTimeout = 5 * time.Second

	// drawTimeout bounds one call of a view. A view only turns state into
	// nodes, so one that takes longer is stuck.
	drawTimeout = 2 * time.Second

	// reportInterval is how long the same error of a plugin stays quiet
	// after it was shown, so a broken view does not flood the UI.
	reportInterval = 10 * time.Second
)

var (
	errClosed = errors.New("the plugin was unloaded")

	errBusy = errors.New("it ran for too long without a pause and was stopped")

	errStuck = errors.New("it hung in a function that can't be stopped, so it was turned off")

	// errLoading is raised when a plugin's file asks for something that is
	// not there yet.
	errLoading = errors.New("Crush is still starting while a plugin's file runs; do this in crush.on(\"start\", function() ... end)") //nolint:staticcheck // Starts with a name.

	// errDrawing is raised when a view calls something that waits.
	errDrawing = errors.New("this call waits for a result, which a view can't do; make it in an event handler or crush.every, keep the result in a variable, and draw that")
)

// Plugin is one Lua plugin: its interpreter and what it registered.
//
// Its code never runs in parallel with itself. Whoever runs it holds lock,
// and a function that waits, such as crush.sh, gives the lock up meanwhile
// (see [Plugin.release]). So a slow command in one handler does not hold up
// the plugin's other handlers, and plugins are written as plain blocking
// code. Between two such calls a handler has the state to itself.
type Plugin struct {
	name string
	file string
	dir  string
	m    *Manager

	lock     gate
	state    *glua.LState          // guarded by lock, as are the next two
	resumed  map[*glua.LState]bool // the coroutines that are running
	returned *glua.LTable          // what a function of ours returned last

	ctx    context.Context // ends when the plugin is unloaded
	cancel context.CancelFunc
	gone   context.Context // ends when it must not run at all anymore
	kill   context.CancelFunc
	over   chan struct{} // closed once nothing of it runs anymore
	queue  *taskQueue
	stores stores

	mu       sync.Mutex
	removers map[int]func() // undo what the plugin registered
	nextID   int
	views    map[*View]struct{} // redrawn whenever the plugin's code ran
	lost     []string           // see Manager.LostTools
	reported map[string]time.Time
	added    map[string]int // see Info.Added
	rejected error          // see Info.ConfigErr
	started  bool
	unloaded bool
	held     int // see hold; being loaded is one
	onStart  []func()
	starting []chan struct{} // closed as its start handlers end
	err      error           // see Info.Err
	stuck    bool            // see giveUp

	disabled bool // by the user, so its file did not run
}

func newPlugin(m *Manager, file string) *Plugin {
	gone, kill := context.WithCancel(context.Background())
	ctx, cancel := context.WithCancel(gone)
	return &Plugin{
		name:     plugins.LuaName(file),
		file:     file,
		dir:      filepath.Dir(file),
		m:        m,
		ctx:      ctx,
		cancel:   cancel,
		gone:     gone,
		kill:     kill,
		over:     make(chan struct{}),
		held:     1,
		lock:     make(gate, 1),
		resumed:  make(map[*glua.LState]bool),
		queue:    newTaskQueue(),
		removers: make(map[int]func()),
		views:    make(map[*View]struct{}),
		reported: make(map[string]time.Time),
	}
}

// Name returns the plugin's name.
func (p *Plugin) Name() string { return p.name }

// failure is why the plugin does not run, nil if it does.
func (p *Plugin) failure() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

// load runs the plugin's file, which registers what it adds to Crush.
func (p *Plugin) load(ctx context.Context) error {
	src, err := os.ReadFile(p.file)
	if err != nil {
		return err
	}
	p.lock.close()
	p.state = newState(p)
	chunk, err := p.state.Load(strings.NewReader(string(src)), filepath.Base(p.file))
	p.lock.open()
	if err != nil {
		return syntaxError(filepath.Base(p.file), err)
	}
	ctx, cancel := context.WithTimeout(context.WithValue(ctx, loadingKey{}, true), loadTimeout)
	defer cancel()
	return p.call(ctx, chunk, nil, nil)
}

// call runs fn on its own Lua thread and waits for it to finish. args builds
// its arguments, and ret reads its results; both run with the lock held, and
// either may be nil. Once ctx is done it returns, whatever fn does. It must
// not be called with the lock held, nor on the UI's goroutine, which fn may be
// waiting for.
func (p *Plugin) call(ctx context.Context, fn *glua.LFunction, args func(L *glua.LState) []glua.LValue, ret func(L *glua.LState, results []glua.LValue) error) error {
	defer p.refresh()
	return p.exec(ctx, fn, args, ret)
}

// exec is call for code that leaves the plugin's state as it is.
func (p *Plugin) exec(ctx context.Context, fn *glua.LFunction, args func(L *glua.LState) []glua.LValue, ret func(L *glua.LState, results []glua.LValue) error) error {
	if !p.hold() {
		return errClosed
	}
	// The call ends with whoever asked for it and with the plugin.
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	defer context.AfterFunc(p.gone, func() { cancel(errClosed) })()

	done := make(chan error, 1)
	go func() {
		// Even one that is left behind needs the interpreter.
		defer p.letGo()
		done <- p.run(ctx, cancel, fn, args, ret)
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	select {
	case err := <-done:
		return err
	case <-time.After(stuckGrace):
		slog.Warn("Leaving behind a call of a plugin that can't be stopped", "plugin", p.name)
		return context.Cause(ctx)
	}
}

func (p *Plugin) run(ctx context.Context, cancel context.CancelCauseFunc, fn *glua.LFunction, args func(L *glua.LState) []glua.LValue, ret func(L *glua.LState, results []glua.LValue) error) (err error) {
	// A panic on this goroutine would end Crush.
	defer func() {
		if failure := recover(); failure != nil {
			err = cleanError(caught(failure))
		}
	}()
	if err := p.lock.closeOr(ctx); err != nil {
		return err
	}
	defer p.lock.open()
	ctx, leave, err := nested(ctx)
	if err != nil {
		return err
	}
	defer leave()
	returned := make(chan struct{})
	defer close(returned)
	busy := time.AfterFunc(p.m.busyLimit, func() {
		cancel(errBusy)
		select {
		case <-returned:
		case <-time.After(2 * stuckGrace):
			p.giveUp()
		}
	})
	defer busy.Stop()
	if isDrawing(ctx) {
		// The time that other code held the lock is not the view's.
		defer time.AfterFunc(drawTimeout, func() { cancel(context.DeadlineExceeded) }).Stop()
	}
	ctx = context.WithValue(ctx, busyKey{}, busy)
	ctx = context.WithValue(ctx, endKey{}, cancel)
	// Of its own, as the code can go to another session, see [goTo].
	ctx = context.WithValue(ctx, sessionKey{}, new(sessionIn(ctx)))

	thread, stop := p.state.NewThread()
	if stop != nil {
		defer stop()
	}
	thread.SetContext(ctx)
	// The interpreter keeps the running thread in state all threads share.
	previous := p.state.G.CurrentThread
	p.state.G.CurrentThread = thread
	defer func() { p.state.G.CurrentThread, p.returned = previous, nil }()

	var in []glua.LValue
	if args != nil {
		in = args(thread)
	}
	thread.SetTop(0)
	thread.Push(fn)
	for _, arg := range in {
		thread.Push(arg)
	}
	if err := protected(thread, len(in), nil); err != nil {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		return cleanError(err)
	}
	if ctx.Err() != nil {
		// Whoever asked may be gone, and ret with them.
		return context.Cause(ctx)
	}
	if ret == nil {
		return nil
	}
	results := make([]glua.LValue, thread.GetTop())
	for i := range results {
		results[i] = thread.Get(i + 1)
	}
	return ret(thread, results)
}

// release gives up the plugin's lock while wait runs, so the plugin's other
// handlers and views carry on. Every function that may block goes through
// it. It raises a Lua error when the call was canceled meanwhile.
func (p *Plugin) release(L *glua.LState, wait func(ctx context.Context)) {
	ctx := L.Context()
	if ctx == nil {
		ctx = p.ctx
	}
	if isDrawing(ctx) {
		L.RaiseError("%s", errDrawing.Error())
	}
	busy, _ := ctx.Value(busyKey{}).(*time.Timer)
	if busy != nil {
		busy.Stop()
	}
	thread := p.state.G.CurrentThread
	p.lock.open()
	turnOf(ctx).yield()
	p.refresh()
	func() {
		defer func() {
			p.lock.close()
			p.state.G.CurrentThread = thread
			if busy != nil {
				busy.Reset(p.m.busyLimit)
			}
		}()
		wait(ctx)
	}()
	if ctx.Err() != nil {
		L.RaiseError("canceled")
	}
}

// askUI sends the UI a request for a Lua function and waits for the answer.
// Without a UI the error is [ErrNoUI].
func (p *Plugin) askUI(L *glua.LState, request any) (any, error) {
	defer pauseTimeLimit(L.Context())()
	return p.ask(L, p.m.do, request)
}

// askHost sends the [Host] a request for a Lua function and waits for the
// answer.
func (p *Plugin) askHost(L *glua.LState, request any) (any, error) {
	return p.ask(L, p.m.doHost, request)
}

func (p *Plugin) ask(L *glua.LState, do func(context.Context, any) (any, error), request any) (answer any, err error) {
	if ctx := L.Context(); ctx != nil && ctx.Value(loadingKey{}) != nil {
		L.RaiseError("%s", errLoading.Error())
	}
	p.release(L, func(ctx context.Context) { answer, err = do(ctx, request) })
	return answer, err
}

// post runs task after the tasks posted before it have finished or started
// waiting, which keeps events in order without one slow handler holding up
// the rest. A key replaces an earlier task with the same one that has not
// started yet. Tasks wait until the plugin starts.
func (p *Plugin) post(key string, task func(ctx context.Context)) {
	p.queue.push(key, task)
}

// start begins running the plugin's tasks and timers.
func (p *Plugin) start() {
	p.mu.Lock()
	if p.started {
		p.mu.Unlock()
		return
	}
	p.started = true
	waiting := p.onStart
	p.onStart = nil
	p.mu.Unlock()
	go p.loop()
	for _, fn := range waiting {
		fn()
	}
}

// whenStarted calls fn once the plugin has started, or now if it has.
func (p *Plugin) whenStarted(fn func()) {
	p.mu.Lock()
	if !p.started {
		p.onStart = append(p.onStart, fn)
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	fn()
}

func (p *Plugin) loop() {
	for {
		select {
		case <-p.ctx.Done():
			return
		case <-p.queue.ready:
		}
		for {
			task, ok := p.queue.pop()
			if !ok {
				break
			}
			t := &turn{done: make(chan struct{})}
			go func() {
				defer t.yield()
				task(context.WithValue(p.ctx, turnKey{}, t))
			}()
			select {
			case <-t.done:
			case <-p.ctx.Done():
				return
			}
		}
	}
}

// close unloads the plugin: whatever it registered goes away, and its timers
// and what else runs in its queue are canceled. Calls that someone outside
// waits for, such as those of a running tool, still finish.
func (p *Plugin) close() {
	p.cancel()
	p.mu.Lock()
	if p.unloaded {
		p.mu.Unlock()
		return
	}
	p.unloaded = true
	stuck := p.stuck
	removers := slices.Collect(maps.Values(p.removers))
	clear(p.removers)
	clear(p.views)
	p.mu.Unlock()
	if !p.disabled {
		// If the file no longer loads, its next plugin has lost them.
		replaced := p.replacedTools()
		p.m.mu.Lock()
		p.m.replaced[p.file] = replaced
		p.m.mu.Unlock()
	}
	for _, remove := range removers {
		remove()
	}
	// When this is a reload, the plugin reads them again in a moment. One that
	// hangs has them locked away.
	if !stuck {
		p.saveStores()
	}
	p.letGo()
}

// giveUp unloads a plugin whose code hangs with the interpreter, which happens
// in functions of Lua's library: a search with a bad pattern can take longer
// than anyone lives. The plugin can't do anything anymore, and whoever needs
// it would wait forever.
func (p *Plugin) giveUp() {
	p.mu.Lock()
	p.stuck = true
	unloaded := p.unloaded
	if !unloaded {
		p.err = errStuck
	}
	p.mu.Unlock()
	p.kill()
	if !unloaded {
		p.m.swap.renew(p)
	}
}

// hold keeps the plugin's interpreter alive until letGo is called, even if
// the plugin is unloaded meanwhile. It fails if that has already happened.
func (p *Plugin) hold() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.held == 0 {
		return false
	}
	p.held++
	return true
}

func (p *Plugin) letGo() {
	p.mu.Lock()
	p.held--
	last := p.held == 0
	p.mu.Unlock()
	if last {
		p.shut()
	}
}

// shut ends the interpreter, which nothing uses anymore.
func (p *Plugin) shut() {
	defer close(p.over)
	p.kill()
	p.saveStores()
	p.lock.close()
	defer p.lock.open()
	if p.state != nil {
		p.state.Close()
	}
}

// whileLoaded runs fn, unless the plugin has been unloaded. A call that
// outlived it must not change what its successor does under the same name.
func (p *Plugin) whileLoaded(fn func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.unloaded {
		fn()
	}
}

// keep remembers how to undo something the plugin registered, for when it
// unloads. The function it returns undoes it now, at most once. remove must
// not wait for the plugin's lock, which the caller may hold.
func (p *Plugin) keep(remove func()) func() {
	remove = sync.OnceFunc(remove)
	p.mu.Lock()
	if p.unloaded {
		p.mu.Unlock()
		// A call that outlived the plugin must not leave anything behind.
		remove()
		return remove
	}
	defer p.mu.Unlock()
	id := p.nextID
	p.nextID++
	p.removers[id] = remove
	return func() {
		p.mu.Lock()
		delete(p.removers, id)
		p.mu.Unlock()
		remove()
	}
}

// newHandle returns what Lua gets for something it registered: an object
// whose remove() takes it back, plus methods. remove comes from [Plugin.keep].
func (p *Plugin) newHandle(L *glua.LState, remove func(), methods map[string]glua.LGFunction) *glua.LTable {
	handle := L.NewTable()
	handle.RawSetString("remove", L.NewFunction(func(*glua.LState) int {
		remove()
		return 0
	}))
	for name, method := range methods {
		handle.RawSetString(name, L.NewFunction(method))
	}
	return handle
}

// report shows a failure of the plugin to the user and logs it. what names
// the part that failed, such as `the "deploy" command`.
func (p *Plugin) report(what string, err error) {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, errClosed) {
		return
	}
	if errors.Is(err, context.DeadlineExceeded) {
		err = errors.New("it took too long and was stopped")
	}
	p.complain(what, "failed", err, 0)
}

// complain is report for a part of the plugin that has something else wrong
// with it than that it failed. ttl is that of the message, see [Notify].
func (p *Plugin) complain(what, how string, err error, ttl time.Duration) {
	message := fmt.Sprintf("%s: %s %s: %v", p.name, what, how, err)
	p.mu.Lock()
	maps.DeleteFunc(p.reported, func(_ string, at time.Time) bool { return time.Since(at) > reportInterval })
	_, repeated := p.reported[message]
	if !repeated {
		p.reported[message] = time.Now()
	}
	p.mu.Unlock()
	if repeated {
		return
	}
	p.m.log(slog.LevelError, "Plugin failed", "plugin", p.name, "in", what, "error", err)
	p.m.notify(Notify{Plugin: p.name, Text: message, Level: LevelError, TTL: ttl})
}

// refresh follows up on what the plugin's code may have changed: it saves the
// plugin's stores, applies the configuration and redraws the plugin's views.
func (p *Plugin) refresh() {
	p.saveSoon()
	p.applyConfig()
	p.redrawViews()
}

// redrawViews has all of the plugin's views drawn again. Unlike refresh it
// never waits, so the UI can call it.
func (p *Plugin) redrawViews() {
	p.mu.Lock()
	views := slices.Collect(maps.Keys(p.views))
	p.mu.Unlock()
	for _, v := range views {
		v.Invalidate()
	}
}

// syntaxError says why a file is not Lua, in the form that other errors have.
func syntaxError(file string, err error) error {
	api, _ := errors.AsType[*glua.ApiError](err)
	if api == nil {
		return err
	}
	bad, ok := errors.AsType[*parse.Error](api.Cause)
	switch {
	case !ok:
		return cleanError(err)
	case bad.Pos.Line == parse.EOF:
		return fmt.Errorf("%s ends too early: an end or a closing bracket is missing", file)
	}
	return fmt.Errorf("%s:%d: %s near %q", file, bad.Pos.Line, strings.ToLower(bad.Message), bad.Token)
}

// cleanError reduces an error of the interpreter to its message, which
// already starts with the file and line. The stack goes to the log.
func cleanError(err error) error {
	var api *glua.ApiError
	if !errors.As(err, &api) {
		return err
	}
	slog.Debug("Lua error", "error", api.Error())
	if api.Object == nil || api.Object == glua.LNil {
		if api.Cause != nil {
			return errors.New(strings.TrimSpace(api.Cause.Error()))
		}
		return errors.New("unknown error")
	}
	if t, ok := api.Object.(*glua.LTable); ok {
		// error({...}) carries a value rather than a message.
		if text := t.RawGetString("message"); text != glua.LNil {
			return errors.New(text.String())
		}
	}
	return errors.New(strings.TrimSpace(api.Object.String()))
}

// Keys of what the context of a running call carries.
type (
	turnKey     struct{} // *turn
	busyKey     struct{} // *time.Timer that ends the call at busyLimit
	endKey      struct{} // context.CancelCauseFunc that ends the call
	drawingKey  struct{} // set for a view
	loadingKey  struct{} // set while the plugin's file runs
	stoppingKey struct{} // set for a stop handler
	handledKey  struct{} // *handled, set for the handler of an event
)

// gate is a lock that a waiting goroutine can give up on. Whoever closed it
// is alone inside until they open it again.
type gate chan struct{}

func (g gate) close() { g <- struct{}{} }
func (g gate) open()  { <-g }

// closeOr closes the gate unless ctx ends first.
func (g gate) closeOr(ctx context.Context) error {
	select {
	case g <- struct{}{}:
		if ctx.Err() == nil {
			return nil
		}
		g.open()
	case <-ctx.Done():
	}
	return context.Cause(ctx)
}

// turn is a task's place in its plugin's queue. It ends when the task
// finishes or first waits, and then the next task starts.
type turn struct {
	once sync.Once
	done chan struct{}
}

func (t *turn) yield() {
	if t != nil {
		t.once.Do(func() { close(t.done) })
	}
}

func turnOf(ctx context.Context) *turn {
	t, _ := ctx.Value(turnKey{}).(*turn)
	return t
}

func isDrawing(ctx context.Context) bool {
	drawing, _ := ctx.Value(drawingKey{}).(bool)
	return drawing
}

// taskQueue holds a plugin's posted tasks in order.
type taskQueue struct {
	ready chan struct{}
	mu    sync.Mutex
	tasks []queuedTask
}

type queuedTask struct {
	key string
	run func(ctx context.Context)
}

func newTaskQueue() *taskQueue {
	return &taskQueue{ready: make(chan struct{}, 1)}
}

func (q *taskQueue) push(key string, run func(ctx context.Context)) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if key != "" {
		if i := slices.IndexFunc(q.tasks, func(t queuedTask) bool { return t.key == key }); i >= 0 {
			q.tasks[i].run = run
			return
		}
	}
	q.tasks = append(q.tasks, queuedTask{key: key, run: run})
	select {
	case q.ready <- struct{}{}:
	default:
	}
}

func (q *taskQueue) pop() (func(ctx context.Context), bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.tasks) == 0 {
		return nil, false
	}
	task := q.tasks[0]
	q.tasks[0] = queuedTask{}
	q.tasks = q.tasks[1:]
	return task.run, true
}
