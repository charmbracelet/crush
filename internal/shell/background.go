package shell

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// MaxFinishedJobs bounds how many finished jobs keep their output
	// readable. The oldest are dropped first.
	MaxFinishedJobs = 250
	// CompletedJobRetention is how long a finished job's output stays
	// readable.
	CompletedJobRetention = 8 * time.Hour
	// MaxFinishedOutputBytes bounds the output kept by all finished jobs
	// together. The oldest are dropped first.
	MaxFinishedOutputBytes = 64 << 20
	// MaxRunningJobs bounds how many shells may run at once across every
	// session, so many busy sessions cannot start processes without limit.
	// A per-session limit set higher than this raises it to match.
	MaxRunningJobs = 500
)

// JobScope identifies who a background job belongs to. Owner is a
// comparable value for whoever started the job, such as an app instance;
// Session is the session the job serves. The agent's job tools never use
// a zero Session; it is only for callers outside any session.
type JobScope struct {
	Owner   any
	Session string
}

// BackgroundShell represents a shell running in the background.
type BackgroundShell struct {
	ID          string
	Command     string
	Description string
	Shell       *Shell
	WorkingDir  string
	StartedAt   time.Time
	seq         uint64 // start order; StartedAt can tie on a coarse clock
	scope       JobScope
	ctx         context.Context
	cancel      context.CancelFunc
	stdout      *cappedBuffer
	stderr      *cappedBuffer
	done        chan struct{}
	exitErr     error
	completedAt atomic.Int64 // UnixNano when the job completed (0 if still running)
	background  atomic.Bool
	killed      atomic.Bool // Kill was called; forget the shell once it exits

	// A finished job reports itself once, unless it was killed or a
	// reader saw it finish first.
	reportMu sync.Mutex
	report   func()
	readers  int  // callers reading the result directly
	claimed  bool // the result was delivered, by a report or a reader

	// The output last returned in full to the reporting session, and when.
	readMu  sync.Mutex
	readSeq uint64
	readAt  time.Time
}

// BackgroundShellManager manages background shell instances.
type BackgroundShellManager struct {
	mu     sync.Mutex
	shells map[string]*BackgroundShell
	// maxFinishedOutput is the byte budget for finished jobs' output.
	maxFinishedOutput int
	// maxTotal is how many shells may run at once across every scope.
	maxTotal int
}

var (
	backgroundManager     *BackgroundShellManager
	backgroundManagerOnce sync.Once
	idCounter             atomic.Uint64
)

// newBackgroundShellManager creates a new BackgroundShellManager instance.
func newBackgroundShellManager() *BackgroundShellManager {
	return &BackgroundShellManager{
		shells:            map[string]*BackgroundShell{},
		maxFinishedOutput: MaxFinishedOutputBytes,
		maxTotal:          MaxRunningJobs,
	}
}

// GetBackgroundShellManager returns the singleton background shell manager.
func GetBackgroundShellManager() *BackgroundShellManager {
	backgroundManagerOnce.Do(func() {
		backgroundManager = newBackgroundShellManager()
	})
	return backgroundManager
}

// Start creates and starts a new background shell with the given command,
// unless maxJobs jobs of the same scope are already running, so one busy
// session cannot use up every other session's slots, or
// [MaxRunningJobs] are running in total. The shell is tagged with scope,
// so lookups can be limited to it and [BackgroundShellManager.KillOwned]
// can stop it with its owner's other shells.
func (m *BackgroundShellManager) Start(ctx context.Context, scope JobScope, opts *Options, command, description string, maxJobs int) (*BackgroundShell, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.prune()
	if m.runningIn(scope) >= maxJobs {
		return nil, fmt.Errorf("maximum number of running background jobs in this session (%d) reached. Please terminate or wait for some jobs to complete", maxJobs)
	}
	if total := max(m.maxTotal, maxJobs); m.runningTotal() >= total {
		return nil, fmt.Errorf("maximum number of running background jobs across all sessions (%d) reached. Please terminate or wait for some jobs to complete", total)
	}

	seq := idCounter.Add(1)
	id := fmt.Sprintf("%03X", seq)

	shell := NewShell(opts)

	shellCtx, cancel := context.WithCancel(ctx)

	bgShell := &BackgroundShell{
		ID:          id,
		Command:     command,
		Description: description,
		WorkingDir:  shell.cwd,
		Shell:       shell,
		StartedAt:   time.Now(),
		seq:         seq,
		scope:       scope,
		ctx:         shellCtx,
		cancel:      cancel,
		stdout:      newCappedBuffer(maxKeptOutput),
		stderr:      newCappedBuffer(maxKeptOutput),
		done:        make(chan struct{}),
	}

	m.shells[id] = bgShell

	go func() {
		defer func() {
			close(bgShell.done)
			bgShell.maybeReport()
			if bgShell.killed.Load() {
				m.forget(bgShell)
			}
		}()

		var err error
		if opts != nil && opts.Run != nil {
			err = opts.Run(shellCtx, bgShell.stdout, bgShell.stderr)
		} else {
			err = shell.ExecStream(shellCtx, command, bgShell.stdout, bgShell.stderr)
		}

		bgShell.exitErr = err
		bgShell.completedAt.Store(time.Now().UnixNano())

		// Reclaim older finished jobs now rather than on the next Start,
		// which may never come.
		m.mu.Lock()
		m.prune()
		m.mu.Unlock()
	}()

	return bgShell, nil
}

// runningIn counts the shells of scope that are still running, foreground
// ones included, since each holds a slot. A killed shell that is still
// exiting gives its slot back, so the count agrees with what
// [BackgroundShellManager.Jobs] shows. Callers must hold m.mu.
func (m *BackgroundShellManager) runningIn(scope JobScope) int {
	running := 0
	for _, shell := range m.shells {
		if shell.scope == scope && shell.completedAt.Load() == 0 && !shell.killed.Load() {
			running++
		}
	}
	return running
}

// runningTotal counts every shell whose process has not exited, killed
// ones included, since each is still a live process. Callers must hold
// m.mu.
func (m *BackgroundShellManager) runningTotal() int {
	running := 0
	for _, shell := range m.shells {
		if shell.completedAt.Load() == 0 {
			running++
		}
	}
	return running
}

// prune drops finished jobs that are past retention, beyond
// MaxFinishedJobs, or beyond the finished output byte budget. Callers must
// hold m.mu.
func (m *BackgroundShellManager) prune() {
	cutoff := time.Now().Add(-CompletedJobRetention).UnixNano()
	var finished []*BackgroundShell
	var kept int
	for id, shell := range m.shells {
		switch at := shell.completedAt.Load(); {
		case at == 0:
		case at < cutoff:
			delete(m.shells, id)
		default:
			finished = append(finished, shell)
			kept += shell.outputSize()
		}
	}

	over := len(finished) - MaxFinishedJobs
	if over <= 0 && kept <= m.maxFinishedOutput {
		return
	}
	slices.SortFunc(finished, func(a, b *BackgroundShell) int {
		return cmp.Compare(a.completedAt.Load(), b.completedAt.Load())
	})
	for _, shell := range finished {
		if over <= 0 && kept <= m.maxFinishedOutput {
			break
		}
		delete(m.shells, shell.ID)
		kept -= shell.outputSize()
		over--
	}
}

// take removes and returns the shell with the given ID.
func (m *BackgroundShellManager) take(id string) (*BackgroundShell, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	shell, ok := m.shells[id]
	if !ok {
		return nil, fmt.Errorf("background shell not found: %s", id)
	}
	delete(m.shells, id)
	return shell, nil
}

// forget stops tracking shell, unless its ID now names a different shell.
func (m *BackgroundShellManager) forget(shell *BackgroundShell) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.shells[shell.ID] == shell {
		delete(m.shells, shell.ID)
	}
}

// Get retrieves a background shell by ID.
func (m *BackgroundShellManager) Get(id string) (*BackgroundShell, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	shell, ok := m.shells[id]
	return shell, ok
}

// Lookup retrieves a background shell by ID, but only if it belongs to
// scope and runs in the background. A shell still running in the
// foreground belongs to the tool call that started it, so it cannot be
// read or killed by ID until it moves to the background.
func (m *BackgroundShellManager) Lookup(scope JobScope, id string) (*BackgroundShell, bool) {
	shell, ok := m.Get(id)
	if !ok || shell.scope != scope || !shell.background.Load() {
		return nil, false
	}
	return shell, true
}

// Jobs returns the background shells that belong to scope, running and
// finished, oldest first. Shells still running in the foreground and
// shells being killed are left out.
func (m *BackgroundShellManager) Jobs(scope JobScope) []*BackgroundShell {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.prune()
	var jobs []*BackgroundShell
	for _, shell := range m.shells {
		if shell.listed(scope) {
			jobs = append(jobs, shell)
		}
	}
	slices.SortFunc(jobs, func(a, b *BackgroundShell) int {
		return cmp.Or(a.StartedAt.Compare(b.StartedAt), cmp.Compare(a.seq, b.seq))
	})
	return jobs
}

// Running reports how many background shells that belong to scope are
// still running.
func (m *BackgroundShellManager) Running(scope JobScope) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	running := 0
	for _, shell := range m.shells {
		if shell.listed(scope) && !shell.IsDone() {
			running++
		}
	}
	return running
}

// Remove stops tracking a background shell without terminating it.
func (m *BackgroundShellManager) Remove(id string) error {
	_, err := m.take(id)
	return err
}

// killWaitTimeout bounds how long Kill waits for a cancelled shell to
// report done before giving up and returning.
const killWaitTimeout = 5 * time.Second

// Kill terminates a background shell by ID. It never blocks indefinitely:
// a stubborn descendant can keep the shell's pipes open past cancellation,
// so it stops waiting once ctx is done or killWaitTimeout elapses. Either
// way the shell stays tracked until it exits, so shutdown can still wait
// for its cleanup, and is forgotten as soon as it does.
func (m *BackgroundShellManager) Kill(ctx context.Context, id string) error {
	shell, ok := m.Get(id)
	if !ok {
		return fmt.Errorf("background shell not found: %s", id)
	}
	shell.killed.Store(true)
	shell.cancel()
	timer := time.NewTimer(killWaitTimeout)
	defer timer.Stop()
	select {
	case <-shell.done:
	case <-ctx.Done():
	case <-timer.C:
	}
	if !shell.IsDone() {
		return errors.New("kill signal sent, process may still be exiting")
	}
	m.forget(shell)
	return nil
}

// BackgroundShellInfo contains information about a background shell.
type BackgroundShellInfo struct {
	ID          string
	Command     string
	Description string
}

// List returns all background shell IDs.
func (m *BackgroundShellManager) List() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Collect(maps.Keys(m.shells))
}

// KillAll terminates all background shells. The provided context bounds how
// long the function waits for each shell to exit.
func (m *BackgroundShellManager) KillAll(ctx context.Context) {
	m.mu.Lock()
	shells := m.shells
	m.shells = map[string]*BackgroundShell{}
	m.mu.Unlock()

	killShells(ctx, shells)
}

// KillOwned terminates the background shells started on behalf of owner,
// leaving every other owner's shells running. The provided context bounds
// how long the function waits for each shell to exit.
func (m *BackgroundShellManager) KillOwned(ctx context.Context, owner any) {
	m.mu.Lock()
	shells := map[string]*BackgroundShell{}
	for id, shell := range m.shells {
		if shell.scope.Owner == owner {
			shells[id] = shell
			delete(m.shells, id)
		}
	}
	m.mu.Unlock()

	killShells(ctx, shells)
}

// killShells cancels the given shells and waits for each to exit, or for
// ctx to be done.
func killShells(ctx context.Context, shells map[string]*BackgroundShell) {
	var wg sync.WaitGroup
	for _, shell := range shells {
		wg.Go(func() {
			shell.killed.Store(true)
			shell.cancel()
			select {
			case <-shell.done:
			case <-ctx.Done():
			}
		})
	}
	wg.Wait()
}

// GetOutput returns the current output of a background shell.
func (bs *BackgroundShell) GetOutput() (stdout string, stderr string, done bool, err error) {
	select {
	case <-bs.done:
		return bs.stdout.String(), bs.stderr.String(), true, bs.exitErr
	default:
		return bs.stdout.String(), bs.stderr.String(), false, nil
	}
}

// outputSize returns how many bytes of output the shell holds.
func (bs *BackgroundShell) outputSize() int {
	return bs.stdout.size() + bs.stderr.size()
}

// MarkOutputRead records that a job_output read returned, in full, the
// output up to seq, the sequence sampled before reading.
func (bs *BackgroundShell) MarkOutputRead(seq uint64) {
	bs.readMu.Lock()
	defer bs.readMu.Unlock()
	// Overlapping reads can finish out of order. Never move backwards.
	if seq != 0 && seq >= bs.readSeq {
		bs.readSeq, bs.readAt = seq, time.Now()
	}
}

// OutputReadAt returns when a read last returned all of the output, or the
// zero time if nothing was read or output arrived since.
func (bs *BackgroundShell) OutputReadAt() time.Time {
	bs.readMu.Lock()
	defer bs.readMu.Unlock()
	if bs.readSeq == 0 || bs.readSeq != bs.OutputSeq() {
		return time.Time{}
	}
	return bs.readAt
}

// OutputSeq returns a counter that increments whenever stdout or stderr
// receives bytes, allowing pollers to skip unchanged output without copying.
func (bs *BackgroundShell) OutputSeq() uint64 {
	return bs.stdout.seq.Load() + bs.stderr.seq.Load()
}

// GetOutputTail returns at most the last maxBytes of stdout and stderr.
func (bs *BackgroundShell) GetOutputTail(maxBytes int) (stdout, stderr string) {
	return bs.stdout.Tail(maxBytes), bs.stderr.Tail(maxBytes)
}

// MarkBackground records that the shell now runs in the background, so it
// shows up in [BackgroundShellManager.Jobs] and
// [BackgroundShellManager.Running].
func (bs *BackgroundShell) MarkBackground() {
	bs.background.Store(true)
}

// listed reports whether the shell is a background job of scope that has
// not been killed.
func (bs *BackgroundShell) listed(scope JobScope) bool {
	return bs.scope == scope && bs.background.Load() && !bs.killed.Load()
}

// CompletedAt returns when the background shell finished, or the zero time
// while it is still running.
func (bs *BackgroundShell) CompletedAt() time.Time {
	if at := bs.completedAt.Load(); at != 0 {
		return time.Unix(0, at)
	}
	return time.Time{}
}

// IsDone checks if the background shell has finished execution.
func (bs *BackgroundShell) IsDone() bool {
	select {
	case <-bs.done:
		return true
	default:
		return false
	}
}

// Done returns a channel that is closed when the background shell exits.
func (bs *BackgroundShell) Done() <-chan struct{} {
	return bs.done
}

// Wait blocks until the background shell completes.
func (bs *BackgroundShell) Wait() {
	<-bs.done
}

// ReportWhenDone arranges for report to run once, on its own goroutine,
// after the shell exits. It does not run if the shell was killed, or if a
// reader holding [BackgroundShell.Read] saw the shell finish, since the
// caller already knows the result either way. Two narrow races can still
// show the caller the result twice, both harmless: a reader that starts
// just after the report fires, and a kill that lands just after the shell
// exited on its own.
func (bs *BackgroundShell) ReportWhenDone(report func()) {
	bs.reportMu.Lock()
	bs.report = report
	bs.reportMu.Unlock()
	if bs.IsDone() {
		bs.maybeReport()
	}
}

// Read marks the caller as reading the shell's result directly, holding
// back the completion report while it does. The returned func ends the
// read; pass true if the caller saw the shell finish, so the report is
// dropped. A shell that finished after the caller looked still reports.
func (bs *BackgroundShell) Read() (done func(sawFinish bool)) {
	bs.reportMu.Lock()
	bs.readers++
	bs.reportMu.Unlock()
	return func(sawFinish bool) {
		bs.reportMu.Lock()
		bs.readers--
		bs.claimed = bs.claimed || sawFinish
		bs.reportMu.Unlock()
		if bs.IsDone() {
			bs.maybeReport()
		}
	}
}

// maybeReport runs the completion report if the shell has one, was not
// killed, nobody is reading the result, and it has not been delivered yet.
// Callers check the shell is done.
func (bs *BackgroundShell) maybeReport() {
	bs.reportMu.Lock()
	defer bs.reportMu.Unlock()
	if bs.report == nil || bs.killed.Load() || bs.readers > 0 || bs.claimed {
		return
	}
	bs.claimed = true
	go bs.report()
}

func (bs *BackgroundShell) WaitContext(ctx context.Context) bool {
	select {
	case <-bs.done:
		return true
	case <-ctx.Done():
		return false
	}
}
