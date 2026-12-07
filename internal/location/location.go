// Package location manages per-directory runtimes. A workspace can host
// sessions in several Git worktrees at once; each distinct directory gets
// its own cwd-bound services (agent coordinator and LSP manager) so those
// sessions run independently.
package location

import (
	"context"
	"path/filepath"
	"sync"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/skills"
)

// Runtime is the set of services bound to one working directory.
type Runtime struct {
	Dir         string
	Coordinator agent.Coordinator
	LSP         *lsp.Manager
	Skills      *skills.Manager
}

// Registry builds and caches one Runtime per canonical directory.
type Registry struct {
	mu       sync.Mutex
	runtimes map[string]*Runtime
	build    func(ctx context.Context, dir string) (*Runtime, error)
	closeAll func()
	closed   bool
}

// NewRegistry creates a registry that builds runtimes with build. closeAll,
// when non-nil, is invoked once on Close after every runtime has been
// released.
func NewRegistry(build func(ctx context.Context, dir string) (*Runtime, error), closeAll func()) *Registry {
	return &Registry{
		runtimes: make(map[string]*Runtime),
		build:    build,
		closeAll: closeAll,
	}
}

// canonical returns a stable key for dir.
func canonical(dir string) string {
	if dir == "" {
		return ""
	}
	if abs, err := filepath.Abs(dir); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(dir)
}

// Get returns the runtime for dir, building it on first use.
func (r *Registry) Get(ctx context.Context, dir string) (*Runtime, error) {
	key := canonical(dir)

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, context.Canceled
	}
	if rt, ok := r.runtimes[key]; ok {
		return rt, nil
	}
	rt, err := r.build(ctx, key)
	if err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, context.Canceled
	}
	rt.Dir = key
	r.runtimes[key] = rt
	return rt, nil
}

// All returns a snapshot of every live runtime.
func (r *Registry) All() []*Runtime {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*Runtime, 0, len(r.runtimes))
	for _, rt := range r.runtimes {
		out = append(out, rt)
	}
	return out
}

// Close releases every runtime and prevents new ones from being built.
func (r *Registry) Close() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	runtimes := r.runtimes
	r.runtimes = nil
	r.mu.Unlock()

	for _, rt := range runtimes {
		if rt.LSP != nil {
			rt.LSP.KillAll(context.Background())
		}
	}
	if r.closeAll != nil {
		r.closeAll()
	}
}
