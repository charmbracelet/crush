package app

import (
	"context"
	"sync"

	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/terminal"
	"github.com/google/uuid"
)

// NewForTest constructs a minimal [App] suitable for in-process tests
// that need a working event broker and permission service without
// booting a real config, database, LSP, MCP, or agent coordinator.
//
// The returned App has:
//
//   - A live `events` broker that [App.SendEvent] publishes to and
//     [App.Events] subscribes from.
//   - A real [permission.Service] whose request and notification
//     brokers are fanned into the events broker, so subscribers to
//     [App.Events] observe the same permission events the production
//     wiring would deliver to SSE clients.
//   - An [App.agentNotifications] broker.
//   - Its own scoped ssh and gpg prompt services, fanned into the events
//     broker as in production.
//
// The caller owns lifetime: cancel ctx (or call [App.Shutdown]) to
// tear down the fan-in goroutines and the events broker.
func NewForTest(ctx context.Context) *App {
	app := &App{
		Permissions:        permission.NewPermissionService("", nil, nil),
		Questions:          question.NewService(),
		Terminal:           terminal.NewService(),
		globalCtx:          ctx,
		events:             pubsub.NewCoalescingBroker(eventCoalesceKey),
		serviceEventsWG:    &sync.WaitGroup{},
		tuiWG:              &sync.WaitGroup{},
		agentNotifications: pubsub.NewBroker[notify.Notification](),
		runCompletions:     pubsub.NewBroker[notify.RunComplete](),
		toolProgress:       pubsub.NewCoalescingBroker(toolProgressCoalesceKey),
		queueChanges:       pubsub.NewCoalescingBroker(queueCoalesceKey),
		MCPManager:         mcp.NewManager(nil),
	}

	app.scopePrompts(uuid.NewString())

	eventsCtx, cancel := context.WithCancel(ctx)
	app.eventsCtx = eventsCtx
	app.subscribeMustDeliver(eventsCtx, "permissions",
		app.Permissions.Subscribe)
	app.subscribeMustDeliver(eventsCtx, "permissions-notifications",
		app.Permissions.SubscribeNotifications)
	app.subscribeMustDeliver(eventsCtx, "question-batches",
		app.Questions.Subscribe)
	app.subscribeMustDeliver(eventsCtx, "question-notifications",
		app.Questions.SubscribeNotifications)
	app.subscribeMustDeliver(eventsCtx, "terminal-sessions",
		app.Terminal.Subscribe)
	app.subscribeMustDeliver(eventsCtx, "terminal-calls",
		app.Terminal.SubscribeCalls)
	app.subscribeMustDeliver(eventsCtx, "ssh-prompts",
		app.SSHPrompts.Subscribe)
	app.subscribeMustDeliver(eventsCtx, "ssh-notifications",
		app.SSHPrompts.SubscribeNotifications)
	app.subscribeMustDeliver(eventsCtx, "pinentry-prompts",
		app.PinentryPrompts.Subscribe)
	app.subscribeMustDeliver(eventsCtx, "pinentry-notifications",
		app.PinentryPrompts.SubscribeNotifications)
	app.subscribe(eventsCtx, "agent-notifications",
		app.agentNotifications.Subscribe)
	app.subscribe(eventsCtx, "run-completions",
		app.runCompletions.Subscribe)
	app.subscribe(eventsCtx, "tool-progress",
		app.toolProgress.Subscribe)
	app.subscribe(eventsCtx, "prompt-queues",
		app.queueChanges.Subscribe)
	app.cleanupFuncs = append(app.cleanupFuncs, func(context.Context) error {
		cancel()
		app.serviceEventsWG.Wait()
		app.events.Shutdown()
		return nil
	})
	return app
}

// ShutdownForTest tears down the App's event broker and fan-in
// goroutines. It is safe to call multiple times.
//
// Use this in tests instead of [App.Shutdown], which drives a full
// production shutdown path (database release, LSP teardown, MCP
// shutdown) that synthetic test apps cannot satisfy.
func (app *App) ShutdownForTest() {
	for _, cleanup := range app.cleanupFuncs {
		if cleanup != nil {
			_ = cleanup(context.Background())
		}
	}
	app.cleanupFuncs = nil
}
