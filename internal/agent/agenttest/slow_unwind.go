package agenttest

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/db"
	"github.com/charmbracelet/crush/internal/hooks"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/stretchr/testify/require"
)

// SlowUnwind is a coordinator over a real session agent whose runs work until
// they are canceled and then take a while to write how they ended. It has
// only the methods below; the embedded interface is nil.
type SlowUnwind struct {
	agent.Coordinator
	// SessionID is a session to run prompts in.
	SessionID string
	agent     agent.SessionAgent
}

// NewSlowUnwind returns a SlowUnwind whose final writes take the given time.
func NewSlowUnwind(t *testing.T, runner *hooks.Runner, write time.Duration) *SlowUnwind {
	t.Helper()
	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })
	q := db.New(conn)
	sessions := session.NewService(q, conn)
	sess, err := sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	model := agent.Model{
		Model:      untilCanceled{},
		CatwalkCfg: catwalk.Model{ContextWindow: 200000, DefaultMaxTokens: 10000},
	}
	return &SlowUnwind{
		SessionID: sess.ID,
		agent: agent.NewSessionAgent(agent.SessionAgentOptions{
			Models:   func() agent.ModelSet { return agent.ModelSet{Large: model, Small: model} },
			Sessions: sessions,
			Messages: slowMessages{message.NewService(q), write},
			Cfg: config.NewTestStore(&config.Config{
				Options:   &config.Options{},
				Providers: csync.NewMap[string, config.ProviderConfig](),
			}),
			Hooks: runner,
		}),
	}
}

func (c *SlowUnwind) BeginAccepted(sessionID string) *agent.AcceptedRun {
	return c.agent.BeginAccepted(sessionID)
}

func (c *SlowUnwind) RunAccepted(ctx context.Context, accept *agent.AcceptedRun, sessionID, prompt string, _ ...message.Attachment) (*fantasy.AgentResult, error) {
	return c.agent.Run(ctx, agent.SessionAgentCall{SessionID: sessionID, Prompt: prompt, Accepted: accept})
}

func (c *SlowUnwind) CancelAll() { c.agent.CancelAll() }

// LogHooks returns a runner that logs each of the events to the file at path.
func LogHooks(t *testing.T, path string, events ...string) *hooks.Runner {
	t.Helper()
	cfg := make(map[string][]config.HookConfig, len(events))
	for _, event := range events {
		cfg[event] = []config.HookConfig{{Command: `jq -r .hook_event_name >> "` + filepath.ToSlash(path) + `"`}}
	}
	dir := filepath.Dir(path)
	return hooks.NewRunner(hooks.Static(cfg), dir, dir)
}

// slowMessages takes a while to update a message, whatever the context says,
// like a database that another process has locked.
type slowMessages struct {
	message.Service
	write time.Duration
}

func (s slowMessages) Update(ctx context.Context, msg message.Message) error {
	time.Sleep(s.write)
	return s.Service.Update(ctx, msg)
}

// untilCanceled is a model that answers nothing until it is canceled.
type untilCanceled struct{}

func (untilCanceled) Provider() string { return "fake" }
func (untilCanceled) Model() string    { return "fake-model" }

func (untilCanceled) Generate(ctx context.Context, _ fantasy.Call) (*fantasy.Response, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (untilCanceled) Stream(ctx context.Context, _ fantasy.Call) (fantasy.StreamResponse, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (untilCanceled) GenerateObject(ctx context.Context, _ fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (untilCanceled) StreamObject(ctx context.Context, _ fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}
