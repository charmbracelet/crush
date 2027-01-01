package agent

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/crush/internal/session"
)

// titleTimeout bounds one title generation so a stalled request ends.
const titleTimeout = 60 * time.Second

// inFlight counts background goroutines so shutdown can wait for them. The
// zero value is ready to use.
type inFlight struct {
	mu   sync.Mutex
	n    int
	idle chan struct{} // Closed when n drops back to zero.
}

// add registers one goroutine; done ends it.
func (f *inFlight) add() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.n == 0 {
		f.idle = make(chan struct{})
	}
	f.n++
}

func (f *inFlight) done() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n--
	if f.n == 0 {
		close(f.idle)
	}
}

// wait blocks until nothing is in flight or timeout passes, and reports
// whether everything finished.
func (f *inFlight) wait(timeout time.Duration) bool {
	f.mu.Lock()
	n, idle := f.n, f.idle
	f.mu.Unlock()
	if n == 0 {
		return true
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-idle:
		return true
	case <-timer.C:
		return false
	}
}

// titleTracker tracks in-flight title generations so shutdown can stop them
// and wait for their last database write, and the titles they wrote. The zero
// value is ready to use.
type titleTracker struct {
	once     sync.Once
	stopCtx  context.Context
	stopFunc context.CancelFunc

	// generated holds the last title generated for each session ID.
	generated sync.Map

	inFlight
}

// placeholderTitles are the lowercased names a session has until it gets a
// real one, given by Crush or by a client that had nothing better.
var placeholderTitles = []string{"", "new session", "non-interactive", "untitled", strings.ToLower(DefaultSessionName)}

// mayReplace reports whether Crush may retitle a session: its title is a
// placeholder or a generated one, not one the user chose.
func (t *titleTracker) mayReplace(sess session.Session) bool {
	if slices.Contains(placeholderTitles, strings.ToLower(strings.TrimSpace(sess.Title))) {
		return true
	}
	generated, ok := t.generated.Load(sess.ID)
	return ok && generated == sess.Title
}

func (t *titleTracker) init() {
	t.once.Do(func() { t.stopCtx, t.stopFunc = context.WithCancel(context.Background()) })
}

// begin registers a title generation, returning a context detached from
// parent's cancellation but cancelled by stop, and the func that ends it.
func (t *titleTracker) begin(parent context.Context) (context.Context, func()) {
	t.init()
	ctx, cancel := context.WithCancel(context.WithoutCancel(parent))
	unhook := context.AfterFunc(t.stopCtx, cancel)

	t.add()
	return ctx, func() {
		unhook()
		cancel()
		t.done()
	}
}

// shutdown cancels every title in flight and every one begun later, for an
// agent being discarded. A stopped title still saves the fallback name.
func (t *titleTracker) shutdown() {
	t.init()
	t.stopFunc()
}
