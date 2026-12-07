package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/charmbracelet/crush/internal/agent/prompt"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

// newReconcileTestCoordinator returns a coordinator with shared models already
// built and the agent maps initialized for reconcilePrimaries.
func newReconcileTestCoordinator(t *testing.T) *coordinator {
	t.Helper()

	c, _ := newOverrideTestCoordinator(t)
	c.agents = map[string]SessionAgent{}
	c.prompts = map[string]*prompt.Prompt{}
	c.skillKeys = map[string]string{}
	c.lastReconciled = map[string]config.Agent{}

	coder := &mockSessionAgent{}
	c.agents[config.AgentCoder] = coder
	c.mainAgent = coder
	c.mainAgentName = config.AgentCoder
	return c
}

// reconcileTestAgent is a cheap custom primary agent that builds without a
// model override.
func reconcileTestAgent(id string) config.Agent {
	return config.Agent{
		ID:           id,
		Name:         id,
		Description:  id,
		Mode:         config.AgentModeAgent,
		SourcePath:   filepath.Join(os.TempDir(), id+".md"),
		BasePrompt:   config.AgentCoder,
		SystemPrompt: "body",
		AllowedTools: []string{"read"},
		Model:        config.SelectedModelTypeLarge,
	}
}

func setReconcileAgent(c *coordinator, id string, agentCfg config.Agent) {
	agents := c.cfg.Config().Agents
	agents[id] = agentCfg
	c.cfg.Config().Agents = agents
}

func cloneReconcileAgents(agents map[string]config.Agent) map[string]config.Agent {
	out := make(map[string]config.Agent, len(agents))
	for id, agentCfg := range agents {
		out[id] = agentCfg
	}
	return out
}

// An unchanged agent config must not rebuild anything.
func TestReconcilePrimariesSkipsUnchanged(t *testing.T) {
	t.Parallel()

	c := newReconcileTestCoordinator(t)
	setReconcileAgent(c, "planner", reconcileTestAgent("planner"))
	c.lastReconciled = cloneReconcileAgents(c.cfg.Config().Agents)

	sentinel := &mockSessionAgent{}
	c.agents["planner"] = sentinel

	c.reconcilePrimaries(t.Context())

	require.Same(t, sentinel, c.agents["planner"], "unchanged config must not rebuild")
}

// A newly added custom primary is installed; removing it drops every trace.
func TestReconcilePrimariesAddsAndRemoves(t *testing.T) {
	t.Parallel()

	c := newReconcileTestCoordinator(t)
	c.reconcilePrimaries(t.Context())
	require.NotContains(t, c.agents, "planner")

	setReconcileAgent(c, "planner", reconcileTestAgent("planner"))
	c.reconcilePrimaries(t.Context())

	require.Contains(t, c.agents, "planner")
	require.Contains(t, c.prompts, "planner")
	require.Contains(t, c.skillKeys, "planner")
	require.Contains(t, c.lastReconciled, "planner")

	agents := c.cfg.Config().Agents
	delete(agents, "planner")
	c.cfg.Config().Agents = agents
	c.reconcilePrimaries(t.Context())

	require.NotContains(t, c.agents, "planner")
	require.NotContains(t, c.prompts, "planner")
	require.NotContains(t, c.skillKeys, "planner")
}

// Changing the active custom primary rebuilds it and re-points the main agent
// at the new instance.
func TestReconcilePrimariesRebuildsActiveAgent(t *testing.T) {
	t.Parallel()

	c := newReconcileTestCoordinator(t)
	setReconcileAgent(c, "planner", reconcileTestAgent("planner"))
	c.reconcilePrimaries(t.Context())

	old := c.agents["planner"]
	require.NotNil(t, old)
	c.mainAgent = old
	c.mainAgentName = "planner"

	changed := reconcileTestAgent("planner")
	changed.SystemPrompt = "updated body"
	setReconcileAgent(c, "planner", changed)
	c.reconcilePrimaries(t.Context())

	require.NotSame(t, old, c.agents["planner"])
	require.Same(t, c.agents["planner"], c.mainAgent)
	require.Equal(t, "planner", c.mainAgentName)
}

// A failed rebuild keeps the previous instance rather than dropping the agent.
func TestReconcilePrimariesKeepsOldAgentOnBuildFailure(t *testing.T) {
	t.Parallel()

	c := newReconcileTestCoordinator(t)
	setReconcileAgent(c, "planner", reconcileTestAgent("planner"))
	c.reconcilePrimaries(t.Context())

	old := c.agents["planner"]
	require.NotNil(t, old)
	c.mainAgent = old
	c.mainAgentName = "planner"

	broken := reconcileTestAgent("planner")
	broken.SystemPrompt = "broken"
	broken.ModelSelection = &config.SelectedModel{Provider: "missing", Model: "missing"}
	setReconcileAgent(c, "planner", broken)
	c.reconcilePrimaries(t.Context())

	require.Same(t, old, c.agents["planner"], "a failed rebuild must keep the old agent")
	require.Same(t, old, c.mainAgent)
	require.Equal(t, "planner", c.mainAgentName)

	require.NotNil(t, c.lastReconciled["planner"].ModelSelection)
	require.Equal(t, "missing", c.lastReconciled["planner"].ModelSelection.Provider)
}

// Removing the active custom primary falls back to the coder.
func TestReconcilePrimariesFallsBackWhenActiveRemoved(t *testing.T) {
	t.Parallel()

	c := newReconcileTestCoordinator(t)
	setReconcileAgent(c, "planner", reconcileTestAgent("planner"))
	c.reconcilePrimaries(t.Context())

	c.mainAgent = c.agents["planner"]
	c.mainAgentName = "planner"

	agents := c.cfg.Config().Agents
	delete(agents, "planner")
	c.cfg.Config().Agents = agents
	c.reconcilePrimaries(t.Context())

	require.NotContains(t, c.agents, "planner")
	require.Same(t, c.agents[config.AgentCoder], c.mainAgent)
	require.Equal(t, config.AgentCoder, c.mainAgentName)
}

// pendingWorkAgent reports pending work for every session, standing in for a
// run in flight while the agent map is reconciled underneath it.
type pendingWorkAgent struct {
	*mockSessionAgent
}

func (pendingWorkAgent) HasPendingWork(string) bool { return true }

// The busy check must keep answering while reconcile rebuilds the agent map.
// This exercises the lock order under -race on hosts that support it, and
// guards against a deadlock everywhere else.
func TestIsSessionBusyDuringConcurrentReconcile(t *testing.T) {
	t.Parallel()

	c := newReconcileTestCoordinator(t)
	busy := pendingWorkAgent{&mockSessionAgent{}}
	c.agents[config.AgentCoder] = busy
	c.mainAgent = busy

	setReconcileAgent(c, "planner", reconcileTestAgent("planner"))
	c.reconcilePrimaries(t.Context())

	const (
		readers    = 4
		iterations = 50
	)
	var wg sync.WaitGroup
	wg.Go(func() {
		for i := range 5 {
			agentCfg := reconcileTestAgent("planner")
			agentCfg.SystemPrompt = fmt.Sprintf("body-%d", i)
			setReconcileAgent(c, "planner", agentCfg)
			c.reconcilePrimaries(t.Context())
		}
	})
	for range readers {
		wg.Go(func() {
			for range iterations {
				if !c.IsSessionBusy("sid") {
					t.Error("session with pending work reported idle during reconcile")
					return
				}
			}
		})
	}
	wg.Wait()
}
