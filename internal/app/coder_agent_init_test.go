package app

import (
	"context"
	"testing"

	"github.com/charmbracelet/crush/internal/goal"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/stretchr/testify/require"
)

// initFakeCoordinator is a minimal agent.Coordinator stand-in for
// exercising initCoderAgent's create-only semantics without the full
// coordinator machinery.
type initFakeCoordinator struct {
	interactive bool
	cancelCalls int
}

func (c *initFakeCoordinator) SetMainAgent(string) error { return nil }
func (c *initFakeCoordinator) MainAgent() string         { return "" }
func (c *initFakeCoordinator) SetInteractive()           { c.interactive = true }
func (c *initFakeCoordinator) Run(context.Context, string, string, ...message.Attachment) (*fantasy.AgentResult, error) {
	return nil, nil
}

func (c *initFakeCoordinator) RunAccepted(context.Context, *agent.AcceptedRun, string, string, ...message.Attachment) (*fantasy.AgentResult, error) {
	return nil, nil
}
func (c *initFakeCoordinator) BeginAccepted(string) *agent.AcceptedRun { return nil }
func (c *initFakeCoordinator) CancelClient(string, string)             {}

func (c *initFakeCoordinator) Cancel(string)                                   {}
func (c *initFakeCoordinator) CancelAll()                                      { c.cancelCalls++ }
func (c *initFakeCoordinator) IsSessionBusy(string) bool                       { return false }
func (c *initFakeCoordinator) IsBusy() bool                                    { return false }
func (c *initFakeCoordinator) QueuedPrompts(string) int                        { return 0 }
func (c *initFakeCoordinator) QueuedPromptsList(string) []string               { return nil }
func (c *initFakeCoordinator) ClearQueue(string)                               {}
func (c *initFakeCoordinator) Summarize(context.Context, string, string) error { return nil }
func (c *initFakeCoordinator) RestoreSummarize(context.Context, string) error  { return nil }
func (c *initFakeCoordinator) Model() agent.Model                              { return agent.Model{} }

func (c *initFakeCoordinator) SetSessionModel(context.Context, string, config.SelectedModel) error {
	return nil
}

func (c *initFakeCoordinator) SetSessionSmallModel(context.Context, string, config.SelectedModel) error {
	return nil
}

func (c *initFakeCoordinator) SessionModel(context.Context, string) (agent.Model, error) {
	return agent.Model{}, nil
}
func (c *initFakeCoordinator) UpdateModels(context.Context) error { return nil }
func (c *initFakeCoordinator) SummarizePreview(context.Context, string, string) (compaction.Preview, error) {
	return compaction.Preview{}, nil
}

func (c *initFakeCoordinator) ConfirmSummarize(context.Context, string, compaction.Preview) error {
	return nil
}
func (c *initFakeCoordinator) DiscardSummarize(context.Context, string, string) error { return nil }
func (c *initFakeCoordinator) GenerateTitle(context.Context, string, string) {
}

func (c *initFakeCoordinator) ListSettledMessages(context.Context, string) ([]message.Message, error) {
	return nil, nil
}
func (c *initFakeCoordinator) AddNote(string, string)           {}
func (c *initFakeCoordinator) SetHostContext(proto.HostContext) {}
func (c *initFakeCoordinator) HostContext() proto.HostContext   { return proto.HostContext{} }

func (*initFakeCoordinator) StopSession(context.Context, string) error { return nil }

// TestInitCoderAgentCreateOnly: once a coordinator exists, a second
// initialization never builds another one, so a channel push initializing a
// headless workspace cannot race a client attach into building a second
// coordinator. An interactive one makes the existing coordinator interactive.
func TestInitCoderAgentCreateOnly(t *testing.T) {
	t.Parallel()

	existing := &initFakeCoordinator{}
	a := &App{AgentCoordinator: existing}

	require.NoError(t, a.initCoderAgent(context.Background(), false))
	require.False(t, existing.interactive)
	require.NoError(t, a.initCoderAgent(context.Background(), true))
	require.True(t, existing.interactive)
	require.Same(t, existing, a.AgentCoordinator)
	require.Zero(t, existing.cancelCalls)
}

func (*initFakeCoordinator) GoalRuntime() *goal.Runtime { return nil }
