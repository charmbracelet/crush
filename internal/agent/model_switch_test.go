package agent

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy/v2"
	"charm.land/fantasy/v2/fantasytest"
	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/stretchr/testify/require"
)

// TestRun_ModelSwitchMidRunAppliesToNextPrompt switches the model while a
// turn runs with a prompt queued behind it. The running turn and the prompt
// queued before the switch keep the model their options were built for; a
// prompt sent after the switch runs on the new model.
func TestRun_ModelSwitchMidRunAppliesToNextPrompt(t *testing.T) {
	t.Parallel()

	env := testEnv(t)
	broker := pubsub.NewBroker[notify.RunComplete]()
	t.Cleanup(broker.Shutdown)

	gate := make(chan struct{})
	entered := make(chan struct{})
	oldLM := &fantasytest.Fake{}
	oldLM.Reply = func(ctx context.Context, n int, _ *fantasy.Request) fantasytest.Turn {
		if n == 0 {
			close(entered)
			select {
			case <-gate:
			case <-ctx.Done():
			}
		}
		return textTurn("old")
	}
	newLM := textModel("new")
	catwalkCfg := catwalk.Model{ContextWindow: 200000, DefaultMaxTokens: 10000}
	oldModel := Model{Model: oldLM, CatwalkCfg: catwalkCfg, ModelCfg: config.SelectedModel{Provider: "fake", Model: "old"}}
	newModel := Model{Model: newLM, CatwalkCfg: catwalkCfg, ModelCfg: config.SelectedModel{Provider: "fake", Model: "new"}}
	small := Model{Model: textModel("title"), CatwalkCfg: catwalkCfg}

	var current atomic.Pointer[ModelSet]
	current.Store(&ModelSet{Large: oldModel, Small: small})

	sa := NewSessionAgent(SessionAgentOptions{
		MCP:         mcp.NewManager(nil),
		Models:      func() ModelSet { return *current.Load() },
		Sessions:    env.sessions,
		Messages:    env.messages,
		RunComplete: broker,
	}).(*sessionAgent)

	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)

	mainDone := make(chan error, 1)
	go func() {
		_, runErr := sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, RunID: "main", Prompt: "main", Model: oldModel})
		mainDone <- runErr
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("main run never entered Stream")
	}

	_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, RunID: "queued", Prompt: "queued", Model: oldModel})
	require.NoError(t, err)
	require.Equal(t, 1, sa.QueuedPrompts(sess.ID))

	current.Store(&ModelSet{Large: newModel, Small: small})
	close(gate)
	require.NoError(t, <-mainDone)

	require.Len(t, oldLM.Requests(), 2, "the running turn and the prompt queued before the switch stay on the old model")
	require.Empty(t, newLM.Requests())

	_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "next"})
	require.NoError(t, err)
	require.Len(t, newLM.Requests(), 1, "the next prompt runs on the new model")
	require.Len(t, oldLM.Requests(), 2)
}

// TestPersistCanceledTurn_RecordsCallModel cancels a turn after the model
// was switched; the record names the model the turn ran on.
func TestPersistCanceledTurn_RecordsCallModel(t *testing.T) {
	t.Parallel()

	env := testEnv(t)
	catwalkCfg := catwalk.Model{ContextWindow: 200000, DefaultMaxTokens: 10000}
	oldModel := Model{Model: textModel("old"), CatwalkCfg: catwalkCfg, ModelCfg: config.SelectedModel{Provider: "fake", Model: "old"}}
	newModel := Model{Model: textModel("new"), CatwalkCfg: catwalkCfg, ModelCfg: config.SelectedModel{Provider: "fake", Model: "new"}}

	sa := NewSessionAgent(SessionAgentOptions{
		MCP:      mcp.NewManager(nil),
		Models:   func() ModelSet { return ModelSet{Large: newModel, Small: newModel} },
		Sessions: env.sessions,
		Messages: env.messages,
	}).(*sessionAgent)

	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)

	call := SessionAgentCall{SessionID: sess.ID, Prompt: "hi", Model: oldModel}
	require.NoError(t, sa.persistCanceledTurn(t.Context(), call, false))

	msgs, err := env.messages.List(t.Context(), sess.ID)
	require.NoError(t, err)
	require.Len(t, msgs, 2)
	require.Equal(t, "old", msgs[1].Model)
}

// TestSubAgentCall_PinsModel checks a subagent call carries the model its
// options were built for, so a switch while it is queued cannot split them.
func TestSubAgentCall_PinsModel(t *testing.T) {
	t.Parallel()

	c, _ := newOverrideTestCoordinator(t)
	model := c.mainModels().Large
	call, err := c.subAgentCall(&mockSessionAgent{model: model}, "sess", "task")
	require.NoError(t, err)
	require.Equal(t, model.ModelCfg, call.Model.ModelCfg)
}
