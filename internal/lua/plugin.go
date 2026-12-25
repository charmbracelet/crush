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

	// closeTimeout bounds how long unloading a plugin waits for its code and
	// the commands it runs to end.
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

	lock    gate
	state   *glua.LState          // guarded by lock, as are the next two
	resumed map[*glua.LState]bool // the coroutines that are running
	closed  bool

	ctx    context.Context
	cancel context.CancelFunc
	queue  *taskQueue

	mu       sync.Mutex
	removers map[int]func() // undo what the plugin registered
	nextID   int
	views    map[*View]struct{} // redrawn whenever the plugin's code ran
	reported map[string]time.Time
	started  bool
	onStart  []func()
	err      error
}

func newPlugin(m *Manager, file string) *Plugin {
	ctx, cancel := context.WithCancel(context.Background())
	return &Plugin{
		name:     pluginName(file),
		file:     file,
		dir:      filepath.Dir(file),
		m:        m,
		ctx:      ctx,
		cancel:   cancel,
		lock:     make(gate, 1),
		resumed:  make(map[*glua.LState]bool),
		queue:    newTaskQueue(),
		removers: make(map[int]func()),
		views:    make(map[*View]struct{}),
		reported: make(map[string]time.Time),
	}
}

// pluginName is what a plugin is called: its file's name, or its folder's
// for an init.lua.
func pluginName(file string) string {
	name := strings.TrimSuffix(filepath.Base(file), ".lua")
	if name == "init" {
		return filepath.Base(filepath.Dir(file))
	}
	return name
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
	// The call ends with whoever asked for it and with the plugin.
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	defer context.AfterFunc(p.ctx, func() { cancel(errClosed) })()

	done := make(chan error, 1)
	go func() { done <- p.run(ctx, cancel, fn, args, ret) }()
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
	if p.closed {
		return errClosed
	}
	ctx, leave, err := nested(ctx)
	if err != nil {
		return err
	}
	defer leave()
	busy := time.AfterFunc(p.m.busyLimit, func() { cancel(errBusy) })
	defer busy.Stop()
	if isDrawing(ctx) {
		// The time that other code held the lock is not the view's.
		defer time.AfterFunc(drawTimeout, func() { cancel(context.DeadlineExceeded) }).Stop()
	}
	ctx = context.WithValue(ctx, busyKey{}, busy)

	thread, stop := p.state.NewThread()
	if stop != nil {
		defer stop()
	}
	thread.SetContext(ctx)
	// The interpreter keeps the running thread in state all threads share.
	previous := p.state.G.CurrentThread
	p.state.G.CurrentThread = thread
	defer func() { p.state.G.CurrentThread = previous }()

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

// close unloads the plugin: whatever it runs is canceled and whatever it
// registered goes away.
func (p *Plugin) close() {
	p.mu.Lock()
	// What ends by itself on this has to wait for the lock before it takes itself
	// off the list, so nothing that still runs is missing from it.
	p.cancel()
	removers := slices.Collect(maps.Values(p.removers))
	clear(p.removers)
	clear(p.views)
	p.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		var wg sync.WaitGroup
		for _, remove := range removers {
			wg.Go(remove)
		}
		wg.Wait()
		p.lock.close()
		defer p.lock.open()
		if !p.closed && p.state != nil {
			p.state.Close()
		}
		p.closed = true
	}()
	select {
	case <-done:
	case <-time.After(closeTimeout):
		slog.Warn("Leaving behind a plugin that does not stop", "plugin", p.name)
	}
}

// keep remembers how to undo something the plugin registered, for when it
// unloads. The function it returns undoes it now, at most once.
func (p *Plugin) keep(remove func()) func() {
	p.mu.Lock()
	defer p.mu.Unlock()
	remove = sync.OnceFunc(remove)
	if p.ctx.Err() != nil {
		// The plugin has been unloaded while its code was at it.
		go remove()
		return remove
	}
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
	message := fmt.Sprintf("%s: %s failed: %v", p.name, what, err)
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
	slog.Error("Plugin failed", "plugin", p.name, "in", what, "error", err)
	p.m.notify(Notify{Plugin: p.name, Text: message, Level: LevelError})
}

// refresh redraws the plugin's views, whose state its code may have changed.
func (p *Plugin) refresh() {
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
	turnKey    struct{} // *turn
	busyKey    struct{} // *time.Timer that ends the call at busyLimit
	drawingKey struct{} // set for a view
	loadingKey struct{} // set while the plugin's file runs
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
