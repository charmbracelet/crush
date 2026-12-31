package mcp

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// InitWaitBudget bounds how long a message turn waits for MCP
// initialization before proceeding without the servers that have not
// finished. It is generously above a healthy stdio server's startup
// (uv/npx take a few seconds) but far below the per-server handshake
// timeouts (15s-120s), so one wedged server cannot make the app look dead.
const InitWaitBudget = 10 * time.Second

// initGate lets callers wait for Initialize, but only once it has been armed.
type initGate struct {
	once sync.Once
	done chan struct{}

	mu      sync.Mutex
	armed   bool
	armedAt time.Time
}

func newInitGate() *initGate {
	return &initGate{done: make(chan struct{})}
}

// Arm marks initialization as expected and anchors WaitBudget's deadline.
func (g *initGate) Arm() {
	g.mu.Lock()
	g.armed = true
	g.armedAt = time.Now()
	g.mu.Unlock()
}

// Done marks initialization complete; later calls are no-ops.
func (g *initGate) Done() {
	g.once.Do(func() { close(g.done) })
}

func (g *initGate) state() (bool, time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.armed, g.armedAt
}

// Wait blocks until Done, returning nil at once if the gate was never armed.
func (g *initGate) Wait(ctx context.Context) error {
	if armed, _ := g.state(); !armed {
		return nil
	}
	select {
	case <-g.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// WaitBudget is Wait bounded by budget measured from Arm, so sequential
// waiters share one deadline. Running out of budget is not an error; only
// ctx ending is.
func (g *initGate) WaitBudget(ctx context.Context, budget time.Duration) error {
	armed, armedAt := g.state()
	if !armed {
		return nil
	}
	waitCtx, cancel := context.WithDeadline(ctx, armedAt.Add(budget))
	defer cancel()
	if err := g.Wait(waitCtx); err == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	slog.Warn("MCP initialization still pending after wait budget; continuing without unfinished servers", "budget", budget)
	return nil
}

// ArmInit marks MCP initialization as expected so WaitForInit blocks. Call it
// synchronously before launching Initialize in a goroutine.
func (mgr *Manager) ArmInit() { mgr.init.Arm() }

// WaitForInit blocks until Initialize finishes, or returns nil at once if
// initialization was never armed.
func (mgr *Manager) WaitForInit(ctx context.Context) error { return mgr.init.Wait(ctx) }

// WaitForInitBudget is WaitForInit bounded by budget measured from ArmInit.
func (mgr *Manager) WaitForInitBudget(ctx context.Context, budget time.Duration) error {
	return mgr.init.WaitBudget(ctx, budget)
}
