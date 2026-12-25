package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/hooks"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/shell"
)

// sessionEndTimeout bounds the SessionEnd hooks, and the plugins' handlers,
// so a slow script cannot hold the process open on exit.
const sessionEndTimeout = 2 * time.Second

// CreateSession creates a new session and fires SessionStart. Every
// session creation path goes through here so the hook is consistent.
func (app *App) CreateSession(ctx context.Context, title string) (session.Session, error) {
	sess, err := app.Sessions.Create(ctx, title)
	if err != nil {
		return session.Session{}, err
	}
	app.sessionStarted(ctx, sess.ID, "startup")
	return sess, nil
}

// ForkSession copies a session's messages up to but without the one with the
// ID before, or all of them if that is "", into a new session.
func (app *App) ForkSession(ctx context.Context, sessionID, before string) (session.Session, error) {
	// What streams in right now may not be stored yet.
	if err := app.Messages.FlushAll(ctx); err != nil {
		return session.Session{}, err
	}
	sess, err := app.Sessions.Fork(ctx, sessionID, before)
	if err != nil {
		return session.Session{}, err
	}
	app.sessionStarted(ctx, sess.ID, "startup")
	return sess, nil
}

// sessionStarted tells the hooks and the plugins about a session that is new
// or goes on.
func (app *App) sessionStarted(ctx context.Context, sessionID, source string) {
	app.hookRunner.Run(ctx, hooks.Event{Name: hooks.EventSessionStart, SessionID: sessionID, Source: source})
	app.Plugins.Post(lua.EventSessionStart, "", lua.Event{"session": sessionID, "source": source})
}

// DeleteSession deletes a session after stopping whatever the agent is doing
// in it, which would otherwise carry on for a session that is gone. If that
// does not stop before ctx ends, the session is left in place. The terminals
// a server hosts for the session and its subagents end too.
func (app *App) DeleteSession(ctx context.Context, sessionID string) error {
	if coord := app.Agent(); coord != nil {
		if err := coord.StopSession(ctx, sessionID); err != nil {
			return fmt.Errorf("failed to stop the session's run: %w", err)
		}
	}
	// A TUI lists its terminals, so the user can end them there. A server's
	// would run on unseen and keep other sessions from opening one.
	if !app.hostsTUI.Load() {
		shell.GetInteractiveSessionManager().KillOwned(func(owner string) bool {
			root, _ := app.SessionRoots.Resolve(ctx, app.Sessions, owner)
			return owner == sessionID || root == sessionID
		})
	}
	if err := app.Sessions.Delete(ctx, sessionID); err != nil {
		return err
	}
	app.Plugins.ForgetSession(sessionID)
	if app.Plugins.Session() == sessionID {
		app.SetCurrentSession("")
	}
	return nil
}

// resolveSession resolves which session to use for a non-interactive
// run: the given session, the most recent top-level one, or a new one.
// Resumed sessions fire SessionStart with source "resume".
func (app *App) resolveSession(ctx context.Context, continueSessionID string, useLast bool) (session.Session, error) {
	var sess session.Session
	var err error
	switch {
	case continueSessionID != "":
		if app.Sessions.IsAgentToolSession(continueSessionID) {
			return session.Session{}, fmt.Errorf("cannot continue an agent tool session: %s", continueSessionID)
		}
		sess, err = app.Sessions.Get(ctx, continueSessionID)
		if err != nil {
			return session.Session{}, fmt.Errorf("session not found: %s", continueSessionID)
		}
		if sess.ParentSessionID != "" {
			return session.Session{}, fmt.Errorf("cannot continue a child session: %s", continueSessionID)
		}
	case useLast:
		sess, err = app.Sessions.GetLast(ctx)
		if err != nil {
			return session.Session{}, fmt.Errorf("no sessions found to continue")
		}
	default:
		return app.CreateSession(ctx, agent.DefaultSessionName)
	}
	app.sessionStarted(ctx, sess.ID, "resume")
	return sess, nil
}

// fireSessionEnd fires SessionEnd for the session the user was working
// in. It runs after agents have stopped so Interrupt precedes it.
func (app *App) fireSessionEnd() {
	ctx, cancel := context.WithTimeout(context.Background(), sessionEndTimeout)
	defer cancel()
	sessionID, _ := app.currentSessionID.Load().(string)
	app.hookRunner.Run(ctx, hooks.Event{
		Name:      hooks.EventSessionEnd,
		SessionID: sessionID,
		Reason:    "exit",
	})
	if !app.Plugins.Started() {
		return
	}
	// A slow script does not take the plugins' time.
	ctx, cancel = context.WithTimeout(context.Background(), sessionEndTimeout)
	defer cancel()
	app.Plugins.Emit(ctx, lua.EventSessionEnd, "", lua.Event{"session": sessionID, "reason": "exit"})
}

// permissionHooks fires PermissionRequest when a prompt is shown and
// PermissionResult when it is granted, denied, or cancelled. Before that, the
// plugins may answer in the user's place.
type permissionHooks struct {
	runner  *hooks.Runner
	plugins *lua.Manager
}

// Decide implements [permission.PromptDecider].
func (p permissionHooks) Decide(ctx context.Context, req permission.PermissionRequest) permission.Outcome {
	if !p.plugins.HandlesEvent(lua.EventPermissionRequest) {
		return ""
	}
	fields := lua.Event{
		"session":     req.SessionID,
		"id":          req.ToolCallID,
		"tool":        req.ToolName,
		"action":      req.Action,
		"path":        req.Path,
		"description": req.Description,
		"input":       json.RawMessage(permissionEvent("", req).Tool.Input),
	}
	if req.Danger != "" {
		fields["danger"] = req.Danger
	}
	ev := p.plugins.Emit(ctx, lua.EventPermissionRequest, req.ToolName, fields)
	switch {
	case ev.Denied():
		agent.ExplainDenial(ctx, ev)
		return permission.OutcomeDenied
	case ev.Allowed():
		return permission.OutcomeGranted
	}
	return ""
}

func (p permissionHooks) PromptShown(ctx context.Context, req permission.PermissionRequest) {
	p.runner.Run(ctx, permissionEvent(hooks.EventPermissionRequest, req))
}

func (p permissionHooks) PromptResolved(ctx context.Context, req permission.PermissionRequest, outcome permission.Outcome) {
	ev := permissionEvent(hooks.EventPermissionResult, req)
	ev.Decision = string(outcome)
	p.runner.Run(ctx, ev)
}

func permissionEvent(name string, req permission.PermissionRequest) hooks.Event {
	input, err := json.Marshal(req.Params)
	if err != nil {
		slog.Warn("Failed to encode permission params for hook", "tool", req.ToolName, "error", err)
		input = []byte("{}")
	}
	return hooks.Event{
		Name:      name,
		SessionID: req.SessionID,
		Tool:      &hooks.ToolCall{ID: req.ToolCallID, Name: req.ToolName, Input: string(input)},
	}
}
