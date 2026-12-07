package app

import (
	"context"
	"fmt"
	"sync"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/location"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/proto"
)

// coordinatorRouter implements agent.Coordinator for a workspace that can
// host sessions in several working directories at once. Session-scoped
// calls are dispatched to the runtime for that session's directory; global
// calls fan out to every runtime.
type coordinatorRouter struct {
	app *App

	mu          sync.Mutex
	mainAgent   string
	hostContext proto.HostContext
	hasHostCtx  bool

	// accepted maps a reservation to the coordinator that issued it so
	// RunAccepted reaches the same runtime even if the session's
	// directory changes in between.
	accepted *csync.Map[*agent.AcceptedRun, agent.Coordinator]
}

func newCoordinatorRouter(app *App) *coordinatorRouter {
	return &coordinatorRouter{
		app:      app,
		accepted: csync.NewMap[*agent.AcceptedRun, agent.Coordinator](),
	}
}

// runtimeForSession resolves the runtime that owns sessionID.
func (r *coordinatorRouter) runtimeForSession(ctx context.Context, sessionID string) (*location.Runtime, error) {
	dir := r.app.SessionDir(sessionID)
	return r.app.locations.Get(ctx, dir)
}

// coordForSession resolves the coordinator that owns sessionID.
func (r *coordinatorRouter) coordForSession(ctx context.Context, sessionID string) (agent.Coordinator, error) {
	rt, err := r.runtimeForSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	return rt.Coordinator, nil
}

// applyDefaults configures a freshly built coordinator with the router's
// workspace-global settings.
func (r *coordinatorRouter) applyDefaults(coord agent.Coordinator) {
	r.mu.Lock()
	name := r.mainAgent
	hc := r.hostContext
	hasHC := r.hasHostCtx
	r.mu.Unlock()

	if name != "" {
		_ = coord.SetMainAgent(name)
	}
	if hasHC {
		coord.SetHostContext(hc)
	}
}

func (r *coordinatorRouter) SetMainAgent(agentName string) error {
	r.mu.Lock()
	r.mainAgent = agentName
	r.mu.Unlock()

	var firstErr error
	for _, rt := range r.app.locations.All() {
		if err := rt.Coordinator.SetMainAgent(agentName); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if firstErr == nil && len(r.app.locations.All()) == 0 {
		// Validate against a base runtime even when nothing has run yet.
		if rt, err := r.app.locations.Get(context.Background(), r.app.baseDir()); err == nil {
			if err := rt.Coordinator.SetMainAgent(agentName); err != nil {
				return err
			}
		} else {
			return err
		}
	}
	return firstErr
}

func (r *coordinatorRouter) MainAgent() string {
	r.mu.Lock()
	name := r.mainAgent
	r.mu.Unlock()
	if name != "" {
		return name
	}
	rt, err := r.app.locations.Get(context.Background(), r.app.baseDir())
	if err != nil {
		return ""
	}
	return rt.Coordinator.MainAgent()
}

func (r *coordinatorRouter) Run(ctx context.Context, sessionID, prompt string, attachments ...message.Attachment) (*fantasy.AgentResult, error) {
	coord, err := r.coordForSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	result, runErr := coord.Run(ctx, sessionID, prompt, attachments...)
	r.app.applyPendingMove(ctx, sessionID)
	return result, runErr
}

func (r *coordinatorRouter) RunAccepted(ctx context.Context, accept *agent.AcceptedRun, sessionID, prompt string, attachments ...message.Attachment) (*fantasy.AgentResult, error) {
	coord, ok := r.accepted.Take(accept)
	if !ok {
		var err error
		coord, err = r.coordForSession(ctx, sessionID)
		if err != nil {
			return nil, err
		}
	}
	result, runErr := coord.RunAccepted(ctx, accept, sessionID, prompt, attachments...)
	r.app.applyPendingMove(ctx, sessionID)
	return result, runErr
}

func (r *coordinatorRouter) BeginAccepted(sessionID string) *agent.AcceptedRun {
	coord, err := r.coordForSession(context.Background(), sessionID)
	if err != nil {
		return nil
	}
	accept := coord.BeginAccepted(sessionID)
	if accept != nil {
		r.accepted.Set(accept, coord)
	}
	return accept
}

func (r *coordinatorRouter) Cancel(sessionID string) {
	coord, err := r.coordForSession(context.Background(), sessionID)
	if err != nil {
		return
	}
	coord.Cancel(sessionID)
}

func (r *coordinatorRouter) CancelAll() {
	for _, rt := range r.app.locations.All() {
		rt.Coordinator.CancelAll()
	}
}

func (r *coordinatorRouter) BackgroundShell(toolCallID string) bool {
	for _, rt := range r.app.locations.All() {
		if rt.Coordinator.BackgroundShell(toolCallID) {
			return true
		}
	}
	return false
}

func (r *coordinatorRouter) IsSessionBusy(sessionID string) bool {
	coord, err := r.coordForSession(context.Background(), sessionID)
	if err != nil {
		return false
	}
	return coord.IsSessionBusy(sessionID)
}

func (r *coordinatorRouter) IsBusy() bool {
	for _, rt := range r.app.locations.All() {
		if rt.Coordinator.IsBusy() {
			return true
		}
	}
	return false
}

func (r *coordinatorRouter) ListSettledMessages(ctx context.Context, sessionID string) ([]message.Message, error) {
	coord, err := r.coordForSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	return coord.ListSettledMessages(ctx, sessionID)
}

func (r *coordinatorRouter) QueuedPrompts(sessionID string) int {
	coord, err := r.coordForSession(context.Background(), sessionID)
	if err != nil {
		return 0
	}
	return coord.QueuedPrompts(sessionID)
}

func (r *coordinatorRouter) QueuedPromptsList(sessionID string) []string {
	coord, err := r.coordForSession(context.Background(), sessionID)
	if err != nil {
		return nil
	}
	return coord.QueuedPromptsList(sessionID)
}

func (r *coordinatorRouter) ClearQueue(sessionID string) {
	coord, err := r.coordForSession(context.Background(), sessionID)
	if err != nil {
		return
	}
	coord.ClearQueue(sessionID)
}

func (r *coordinatorRouter) AddNote(sessionID, text string) {
	coord, err := r.coordForSession(context.Background(), sessionID)
	if err != nil {
		return
	}
	coord.AddNote(sessionID, text)
}

func (r *coordinatorRouter) Summarize(ctx context.Context, sessionID string) error {
	coord, err := r.coordForSession(ctx, sessionID)
	if err != nil {
		return err
	}
	err = coord.Summarize(ctx, sessionID)
	r.app.applyPendingMove(ctx, sessionID)
	return err
}

func (r *coordinatorRouter) Model() agent.Model {
	rt, err := r.app.locations.Get(context.Background(), r.app.baseDir())
	if err != nil {
		return agent.Model{}
	}
	return rt.Coordinator.Model()
}

func (r *coordinatorRouter) UpdateModels(ctx context.Context) error {
	runtimes := r.app.locations.All()
	if len(runtimes) == 0 {
		rt, err := r.app.locations.Get(ctx, r.app.baseDir())
		if err != nil {
			return err
		}
		runtimes = []*location.Runtime{rt}
	}
	var firstErr error
	for _, rt := range runtimes {
		if err := rt.Coordinator.UpdateModels(ctx); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("updating models for %s: %w", rt.Dir, err)
		}
	}
	return firstErr
}

func (r *coordinatorRouter) GenerateTitle(ctx context.Context, sessionID, prompt string) {
	coord, err := r.coordForSession(ctx, sessionID)
	if err != nil {
		return
	}
	coord.GenerateTitle(ctx, sessionID, prompt)
}

func (r *coordinatorRouter) SetHostContext(hc proto.HostContext) {
	r.mu.Lock()
	r.hostContext = hc
	r.hasHostCtx = true
	r.mu.Unlock()
	for _, rt := range r.app.locations.All() {
		rt.Coordinator.SetHostContext(hc)
	}
}

func (r *coordinatorRouter) HostContext() proto.HostContext {
	r.mu.Lock()
	hc := r.hostContext
	has := r.hasHostCtx
	r.mu.Unlock()
	if has {
		return hc
	}
	rt, err := r.app.locations.Get(context.Background(), r.app.baseDir())
	if err != nil {
		return proto.HostContext{}
	}
	return rt.Coordinator.HostContext()
}
