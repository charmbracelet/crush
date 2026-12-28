package agent

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"charm.land/fantasy/v2/api/chatcompletions"
	"charm.land/fantasy/v2/api/messages"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/discover"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Not parallel: it replaces the default transport, which the clients use.
func TestProvidersAllowSlowResponseHeaders(t *testing.T) {
	const url = "http://local-model.test/v1"
	for name, cfg := range map[string]config.ProviderConfig{
		"openai-compat": {ID: "ollama", Type: catwalk.TypeCompletions},
		"openai":        {ID: string(catwalk.InferenceProviderOpenAI), Type: catwalk.TypeResponses},
		"anthropic":     {ID: "local", Type: catwalk.TypeMessages},
		"azure":         {ID: string(catwalk.InferenceProviderAzure), Type: catwalk.TypeCompletions},
		"openrouter":    {ID: string(catwalk.InferenceProviderOpenRouter), Type: catwalk.TypeCompletions},
		"vercel":        {ID: string(catwalk.InferenceProviderVercel), Type: catwalk.TypeCompletions},
	} {
		cfg.BaseURL, cfg.APIKey = url, "key"
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				original := http.DefaultTransport
				t.Cleanup(func() { http.DefaultTransport = original })
				transport := original.(*http.Transport).Clone()
				transport.Proxy = nil
				transport.DialContext = dialSlowServer(t, 11*time.Minute)
				transport.DialTLSContext = transport.DialContext
				http.DefaultTransport = transport

				c := &coordinator{cfg: config.NewTestStore(&config.Config{Options: &config.Options{}})}
				model, err := c.buildProvider(t.Context(), cfg, config.SelectedModel{Model: "model"}, false, cfg.Type)
				require.NoError(t, err)
				for _, streamErr := range model.Stream(t.Context(), &fantasy.Request{
					Model: "model", MaxTokens: 100, Messages: []fantasy.Message{fantasy.User("hi")},
				}) {
					err = cmp.Or(err, streamErr)
				}
				var answered *fantasy.Error
				require.ErrorAs(t, err, &answered)
				require.Equal(t, http.StatusTeapot, answered.Status, "the server's answer must arrive: %v", err)
			})
		})
	}
}

// dialSlowServer dials an in-memory server, which a fake clock can wait on,
// that answers each request with a 418 after delay.
func dialSlowServer(t *testing.T, delay time.Duration) func(context.Context, string, string) (net.Conn, error) {
	return func(context.Context, string, string) (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			req, err := http.ReadRequest(bufio.NewReader(server))
			if err != nil {
				return
			}
			_, _ = io.Copy(io.Discard, req.Body)
			select {
			case <-time.After(delay):
				_, _ = io.WriteString(server, "HTTP/1.1 418 I'm a teapot\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
			case <-t.Context().Done():
			}
		}()
		return client, nil
	}
}

// mockSessionAgent is a minimal mock for the SessionAgent interface.
type mockSessionAgent struct {
	model     Model
	runFunc   func(ctx context.Context, call SessionAgentCall) (*RunResult, error)
	cancelled []string
}

func (m *mockSessionAgent) Run(ctx context.Context, call SessionAgentCall) (*RunResult, error) {
	return m.runFunc(ctx, call)
}

func (m *mockSessionAgent) BeginAccepted(sessionID string) *AcceptedRun {
	return &AcceptedRun{sessionID: sessionID}
}

func (m *mockSessionAgent) Model() Model                        { return m.model }
func (m *mockSessionAgent) SetTools(tools []fantasyagent.Tool)  {}
func (m *mockSessionAgent) SetSystemPrompt(systemPrompt string) {}

func (m *mockSessionAgent) CancelClient(string, string) {}

func (m *mockSessionAgent) Cancel(sessionID string) {
	m.cancelled = append(m.cancelled, sessionID)
}
func (m *mockSessionAgent) CancelAll()                          {}
func (m *mockSessionAgent) HasActiveTurn(sessionID string) bool { return false }

func (m *mockSessionAgent) HasPendingWork(sessionID string) bool { return false }

func (m *mockSessionAgent) IsBusy() bool                                              { return false }
func (m *mockSessionAgent) QueuedPrompts(sessionID string) int                        { return 0 }
func (m *mockSessionAgent) QueuedPromptsList(sessionID string) []message.QueuedPrompt { return nil }
func (m *mockSessionAgent) ClearQueue(sessionID string)                               {}
func (m *mockSessionAgent) AddNote(sessionID, text string)                            {}
func (m *mockSessionAgent) RestoreSummarize(context.Context, string) error            { return nil }
func (m *mockSessionAgent) SummarizePreview(context.Context, string, Model, string, ProviderOptions, func(context.Context, *fantasy.Error) error) (compaction.Preview, error) {
	return compaction.Preview{}, nil
}

func (m *mockSessionAgent) ConfirmSummarize(context.Context, string, compaction.Preview) error {
	return nil
}
func (m *mockSessionAgent) DiscardSummarize(context.Context, string, string) error { return nil }
func (m *mockSessionAgent) Summarize(context.Context, string, Model, string, ProviderOptions, func(context.Context, *fantasy.Error) error) error {
	return nil
}

func (m *mockSessionAgent) GenerateTitle(context.Context, string, string) {}

// newTestCoordinator creates a minimal coordinator for unit testing runSubAgent.
func newTestCoordinator(t *testing.T, env fakeEnv, providerID string, providerCfg config.ProviderConfig) *coordinator {
	cfg, err := config.Init(t.Context(), env.workingDir, "", false)
	require.NoError(t, err)
	cfg.Config().Providers.Set(providerID, providerCfg)
	return &coordinator{
		mcp:         mcp.NewManager(cfg),
		cfg:         cfg,
		sessions:    env.sessions,
		messages:    env.messages,
		permissions: env.permissions,
	}
}

// newMockAgent creates a mockSessionAgent with the given provider and run function.
func newMockAgent(providerID string, maxTokens int64, runFunc func(context.Context, SessionAgentCall) (*RunResult, error)) *mockSessionAgent {
	return &mockSessionAgent{
		model: Model{
			CatwalkCfg: catwalk.Model{
				DefaultMaxTokens: maxTokens,
			},
			ModelCfg: config.SelectedModel{
				Provider: providerID,
			},
		},
		runFunc: runFunc,
	}
}

// agentResultWithText creates a minimal RunResult whose final step says text.
func agentResultWithText(text string) *RunResult {
	step := StepResult{Response: fantasy.Response{
		Message: fantasy.Assistant(text),
		Finish:  fantasy.FinishStop,
	}}
	return &RunResult{Response: step.Response, Steps: []StepResult{step}}
}

// optionFor returns the typed request option of type T carried by opts.
func optionFor[T fantasy.Option](opts ProviderOptions) (T, bool) {
	req := &fantasy.Request{}
	opts.apply(req)
	return fantasy.OptionFor[T](req)
}

// extraInt reads an integer extra body field carried by opts.
func extraInt(t *testing.T, opts ProviderOptions, key string) int64 {
	t.Helper()
	raw, ok := opts.Extra[key]
	require.True(t, ok, "expected extra body field %q", key)
	var n int64
	require.NoError(t, json.Unmarshal(raw, &n))
	return n
}

func TestRunSubAgent(t *testing.T) {
	const providerID = "test-provider"
	providerCfg := config.ProviderConfig{ID: providerID}

	t.Run("happy path", func(t *testing.T) {
		env := testEnv(t)
		coord := newTestCoordinator(t, env, providerID, providerCfg)

		parentSession, err := env.sessions.Create(t.Context(), "Parent")
		require.NoError(t, err)

		agent := newMockAgent(providerID, 4096, func(_ context.Context, call SessionAgentCall) (*RunResult, error) {
			assert.Equal(t, "do something", call.Prompt)
			assert.Equal(t, int64(4096), call.MaxOutputTokens)
			return agentResultWithText("done"), nil
		})

		resp, err := coord.runSubAgent(t.Context(), subAgentParams{
			Agent:          agent,
			SessionID:      parentSession.ID,
			AgentMessageID: "msg-1",
			ToolCallID:     "call-1",
			Prompt:         "do something",
			SessionTitle:   "Test Session",
		})
		require.NoError(t, err)
		assert.Equal(t, "done", resultText(resp))
	})

	t.Run("cost update failure preserves output", func(t *testing.T) {
		env := testEnv(t)
		coord := newTestCoordinator(t, env, providerID, providerCfg)

		agent := newMockAgent(providerID, 4096, func(_ context.Context, _ SessionAgentCall) (*RunResult, error) {
			return agentResultWithText("output before cost failure"), nil
		})

		resp, err := coord.runSubAgent(t.Context(), subAgentParams{
			Agent:          agent,
			SessionID:      "missing-parent-session",
			AgentMessageID: "msg-1",
			ToolCallID:     "call-1",
			Prompt:         "test",
			SessionTitle:   "Test",
		})
		require.NoError(t, err)
		assert.Equal(t, "output before cost failure", resultText(resp))
	})

	t.Run("response with text returns it", func(t *testing.T) {
		env := testEnv(t)
		coord := newTestCoordinator(t, env, providerID, providerCfg)

		parentSession, err := env.sessions.Create(t.Context(), "Parent")
		require.NoError(t, err)

		agent := newMockAgent(providerID, 4096, func(_ context.Context, _ SessionAgentCall) (*RunResult, error) {
			return agentResultWithText("the answer"), nil
		})

		resp, err := coord.runSubAgent(t.Context(), subAgentParams{
			Agent:          agent,
			SessionID:      parentSession.ID,
			AgentMessageID: "msg-1",
			ToolCallID:     "call-1",
			Prompt:         "test",
			SessionTitle:   "Test",
		})
		require.NoError(t, err)
		assert.Equal(t, "the answer", resultText(resp))
	})

	t.Run("nil result returns error response", func(t *testing.T) {
		env := testEnv(t)
		coord := newTestCoordinator(t, env, providerID, providerCfg)

		parentSession, err := env.sessions.Create(t.Context(), "Parent")
		require.NoError(t, err)

		agent := newMockAgent(providerID, 4096, func(_ context.Context, _ SessionAgentCall) (*RunResult, error) {
			return nil, nil
		})

		resp, err := coord.runSubAgent(t.Context(), subAgentParams{
			Agent:          agent,
			SessionID:      parentSession.ID,
			AgentMessageID: "msg-1",
			ToolCallID:     "call-1",
			Prompt:         "test",
			SessionTitle:   "Test",
		})
		require.Error(t, err)
		assert.Equal(t, "Subagent completed but produced no text output.", resultText(resp))
	})

	t.Run("refused or truncated run says why it stopped", func(t *testing.T) {
		narration := fantasy.Assistant("Now processes, network, and systemd state.")
		for _, tc := range []struct {
			reason fantasy.FinishReason
			want   string
		}{
			{fantasy.FinishContentFilter, subAgentRefused},
			{fantasy.FinishLength, subAgentTruncated},
		} {
			resp, err := subAgentResponse(subAgentTurn{result: &RunResult{
				Steps: []StepResult{
					{Response: fantasy.Response{Message: narration, Finish: fantasy.FinishToolCalls}},
					{Response: fantasy.Response{Finish: tc.reason}},
				},
				Response: fantasy.Response{Message: narration},
			}})
			assert.Error(t, err, tc.reason)
			assert.Equal(t, tc.want, resultText(resp), "earlier narration must not pass for a report")
		}

		resp, _ := subAgentResponse(subAgentTurn{result: &RunResult{
			Steps: []StepResult{{Response: fantasy.Response{Message: narration, Finish: fantasy.FinishContentFilter}}},
		}})
		assert.Equal(t, subAgentRefused+"\n\nIts last output before stopping:\n\n"+narration.Text(), resultText(resp))
	})

	t.Run("tool-call finish says whether a tool halted the turn", func(t *testing.T) {
		toolStep := func(stopTurn bool) StepResult {
			return StepResult{
				Response: fantasy.Response{Finish: fantasy.FinishToolCalls},
				Halt:     stopTurn,
			}
		}
		for _, tc := range []struct {
			name        string
			stopTurn    bool
			stepLimited bool
			want        string
		}{
			{"step limit the run reported", false, true, subAgentStepLimit},
			{"cut short without a step limit", false, false, subAgentStoppedMessage(subAgentStopCutShort, "")},
			{"denied or halted", true, false, subAgentHalted},
		} {
			resp, err := subAgentResponse(subAgentTurn{
				result:      &RunResult{Steps: []StepResult{toolStep(tc.stopTurn)}},
				stepLimited: tc.stepLimited,
			})
			assert.Error(t, err, tc.name)
			assert.Equal(t, tc.want, resultText(resp), tc.name)
		}

		steps := make([]StepResult, loopDetectionWindowSize)
		for i := range steps {
			steps[i] = makeToolStep("bash", `{"command":"ls"}`, "same")
			steps[i].Response.Finish = fantasy.FinishToolCalls
		}
		resp, err := subAgentResponse(subAgentTurn{result: &RunResult{Steps: steps}, stepLimited: true})
		assert.Error(t, err)
		assert.Equal(t, subAgentStoppedMessage(subAgentStopLoop, ""), resultText(resp), "a loop is a loop even on the last step")
	})

	t.Run("empty result returns error response", func(t *testing.T) {
		env := testEnv(t)
		coord := newTestCoordinator(t, env, providerID, providerCfg)

		parentSession, err := env.sessions.Create(t.Context(), "Parent")
		require.NoError(t, err)

		agent := newMockAgent(providerID, 4096, func(_ context.Context, _ SessionAgentCall) (*RunResult, error) {
			return &RunResult{}, nil
		})

		resp, err := coord.runSubAgent(t.Context(), subAgentParams{
			Agent:          agent,
			SessionID:      parentSession.ID,
			AgentMessageID: "msg-1",
			ToolCallID:     "call-1",
			Prompt:         "test",
			SessionTitle:   "Test",
		})
		require.Error(t, err)
		assert.Equal(t, "Subagent completed but produced no text output.", resultText(resp))
	})

	t.Run("ModelCfg.MaxTokens overrides default", func(t *testing.T) {
		env := testEnv(t)
		coord := newTestCoordinator(t, env, providerID, providerCfg)

		parentSession, err := env.sessions.Create(t.Context(), "Parent")
		require.NoError(t, err)

		agent := &mockSessionAgent{
			model: Model{
				CatwalkCfg: catwalk.Model{
					DefaultMaxTokens: 4096,
				},
				ModelCfg: config.SelectedModel{
					Provider:  providerID,
					MaxTokens: 8192,
				},
			},
			runFunc: func(_ context.Context, call SessionAgentCall) (*RunResult, error) {
				assert.Equal(t, int64(8192), call.MaxOutputTokens)
				return agentResultWithText("ok"), nil
			},
		}

		resp, err := coord.runSubAgent(t.Context(), subAgentParams{
			Agent:          agent,
			SessionID:      parentSession.ID,
			AgentMessageID: "msg-1",
			ToolCallID:     "call-1",
			Prompt:         "test",
			SessionTitle:   "Test",
		})
		require.NoError(t, err)
		assert.Equal(t, "ok", resultText(resp))
	})

	t.Run("session creation failure with canceled context", func(t *testing.T) {
		env := testEnv(t)
		coord := newTestCoordinator(t, env, providerID, providerCfg)

		parentSession, err := env.sessions.Create(t.Context(), "Parent")
		require.NoError(t, err)

		agent := newMockAgent(providerID, 4096, nil)

		// Use a canceled context to trigger CreateTaskSession failure.
		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		_, err = coord.runSubAgent(ctx, subAgentParams{
			Agent:          agent,
			SessionID:      parentSession.ID,
			AgentMessageID: "msg-1",
			ToolCallID:     "call-1",
			Prompt:         "test",
			SessionTitle:   "Test",
		})
		require.Error(t, err)
	})

	t.Run("provider not configured", func(t *testing.T) {
		env := testEnv(t)
		coord := newTestCoordinator(t, env, providerID, providerCfg)

		parentSession, err := env.sessions.Create(t.Context(), "Parent")
		require.NoError(t, err)

		// Agent references a provider that doesn't exist in config.
		agent := newMockAgent("unknown-provider", 4096, nil)

		_, err = coord.runSubAgent(t.Context(), subAgentParams{
			Agent:          agent,
			SessionID:      parentSession.ID,
			AgentMessageID: "msg-1",
			ToolCallID:     "call-1",
			Prompt:         "test",
			SessionTitle:   "Test",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "model provider not configured")
	})

	t.Run("agent run error returns error response", func(t *testing.T) {
		env := testEnv(t)
		coord := newTestCoordinator(t, env, providerID, providerCfg)

		parentSession, err := env.sessions.Create(t.Context(), "Parent")
		require.NoError(t, err)

		agent := newMockAgent(providerID, 4096, func(_ context.Context, _ SessionAgentCall) (*RunResult, error) {
			return nil, errors.New("provider request failed")
		})

		resp, err := coord.runSubAgent(t.Context(), subAgentParams{
			Agent:          agent,
			SessionID:      parentSession.ID,
			AgentMessageID: "msg-1",
			ToolCallID:     "call-1",
			Prompt:         "test",
			SessionTitle:   "Test",
		})
		// The failure is reported to the model as an error tool result.
		require.Error(t, err)
		assert.Equal(t, "Failed to generate response: provider request failed", resultText(resp))
	})

	t.Run("cost propagation to parent session", func(t *testing.T) {
		env := testEnv(t)
		coord := newTestCoordinator(t, env, providerID, providerCfg)

		parentSession, err := env.sessions.Create(t.Context(), "Parent")
		require.NoError(t, err)

		agent := newMockAgent(providerID, 4096, func(ctx context.Context, call SessionAgentCall) (*RunResult, error) {
			// Simulate the agent incurring cost by updating the child session.
			childSession, err := env.sessions.Get(ctx, call.SessionID)
			if err != nil {
				return nil, err
			}
			childSession.Cost = 0.05
			_, err = env.sessions.Save(ctx, childSession)
			if err != nil {
				return nil, err
			}
			return agentResultWithText("ok"), nil
		})

		_, err = coord.runSubAgent(t.Context(), subAgentParams{
			Agent:          agent,
			SessionID:      parentSession.ID,
			AgentMessageID: "msg-1",
			ToolCallID:     "call-1",
			Prompt:         "test",
			SessionTitle:   "Test",
		})
		require.NoError(t, err)

		updated, err := env.sessions.Get(t.Context(), parentSession.ID)
		require.NoError(t, err)
		assert.InDelta(t, 0.05, updated.Cost, 1e-9)
	})
}

func TestUpdateParentSessionCost(t *testing.T) {
	t.Run("accumulates cost correctly", func(t *testing.T) {
		env := testEnv(t)
		cfg, err := config.Init(t.Context(), env.workingDir, "", false)
		require.NoError(t, err)
		coord := &coordinator{cfg: cfg, sessions: env.sessions}

		parent, err := env.sessions.Create(t.Context(), "Parent")
		require.NoError(t, err)

		child, err := env.sessions.CreateTaskSession(t.Context(), "tool-1", parent.ID, "Child")
		require.NoError(t, err)

		// Set child cost.
		child.Cost = 0.10
		_, err = env.sessions.Save(t.Context(), child)
		require.NoError(t, err)

		err = coord.updateParentSessionCost(t.Context(), child.ID, parent.ID)
		require.NoError(t, err)

		updated, err := env.sessions.Get(t.Context(), parent.ID)
		require.NoError(t, err)
		assert.InDelta(t, 0.10, updated.Cost, 1e-9)
	})

	t.Run("accumulates multiple child costs", func(t *testing.T) {
		env := testEnv(t)
		cfg, err := config.Init(t.Context(), env.workingDir, "", false)
		require.NoError(t, err)
		coord := &coordinator{cfg: cfg, sessions: env.sessions}

		parent, err := env.sessions.Create(t.Context(), "Parent")
		require.NoError(t, err)

		child1, err := env.sessions.CreateTaskSession(t.Context(), "tool-1", parent.ID, "Child1")
		require.NoError(t, err)
		child1.Cost = 0.05
		_, err = env.sessions.Save(t.Context(), child1)
		require.NoError(t, err)

		child2, err := env.sessions.CreateTaskSession(t.Context(), "tool-2", parent.ID, "Child2")
		require.NoError(t, err)
		child2.Cost = 0.03
		_, err = env.sessions.Save(t.Context(), child2)
		require.NoError(t, err)

		err = coord.updateParentSessionCost(t.Context(), child1.ID, parent.ID)
		require.NoError(t, err)
		err = coord.updateParentSessionCost(t.Context(), child2.ID, parent.ID)
		require.NoError(t, err)

		updated, err := env.sessions.Get(t.Context(), parent.ID)
		require.NoError(t, err)
		assert.InDelta(t, 0.08, updated.Cost, 1e-9)
	})

	t.Run("child session not found", func(t *testing.T) {
		env := testEnv(t)
		cfg, err := config.Init(t.Context(), env.workingDir, "", false)
		require.NoError(t, err)
		coord := &coordinator{cfg: cfg, sessions: env.sessions}

		parent, err := env.sessions.Create(t.Context(), "Parent")
		require.NoError(t, err)

		err = coord.updateParentSessionCost(t.Context(), "non-existent", parent.ID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "get child session")
	})

	t.Run("parent session not found", func(t *testing.T) {
		env := testEnv(t)
		cfg, err := config.Init(t.Context(), env.workingDir, "", false)
		require.NoError(t, err)
		coord := &coordinator{cfg: cfg, sessions: env.sessions}

		parent, err := env.sessions.Create(t.Context(), "Parent")
		require.NoError(t, err)
		child, err := env.sessions.CreateTaskSession(t.Context(), "tool-1", parent.ID, "Child")
		require.NoError(t, err)

		err = coord.updateParentSessionCost(t.Context(), child.ID, "non-existent")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "add cost to parent session")
	})

	t.Run("zero cost handled correctly", func(t *testing.T) {
		env := testEnv(t)
		cfg, err := config.Init(t.Context(), env.workingDir, "", false)
		require.NoError(t, err)
		coord := &coordinator{cfg: cfg, sessions: env.sessions}

		parent, err := env.sessions.Create(t.Context(), "Parent")
		require.NoError(t, err)
		child, err := env.sessions.CreateTaskSession(t.Context(), "tool-1", parent.ID, "Child")
		require.NoError(t, err)

		err = coord.updateParentSessionCost(t.Context(), child.ID, parent.ID)
		require.NoError(t, err)

		updated, err := env.sessions.Get(t.Context(), parent.ID)
		require.NoError(t, err)
		assert.InDelta(t, 0.0, updated.Cost, 1e-9)
	})
}

func TestGetProviderOptionsReasoningEffort(t *testing.T) {
	// Bedrock is Fantasy's Messages API under a different provider name; the
	// reasoning option must land on the messages API options for both.
	tests := []struct {
		name         string
		providerID   string
		providerType catwalk.Type
	}{
		{"anthropic honors reasoning_effort", string(catwalk.InferenceProviderAnthropic), catwalk.TypeMessages},
		{"bedrock honors reasoning_effort", string(catwalk.InferenceProviderBedrock), catwalk.TypeMessages},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			model := Model{
				CatwalkCfg: catwalk.Model{
					ID: "claude-opus-4-7",
					Reasoning: catwalk.Reasoning{
						Thinking:     catwalk.ThinkingToggleable,
						EffortLevels: catwalk.NewEffortLevels("max"),
					},
				},
				ModelCfg: config.SelectedModel{
					Provider:        "test",
					ReasoningEffort: "max",
				},
			}
			providerCfg := config.ProviderConfig{ID: tc.providerID, Type: tc.providerType}

			opts := getProviderOptions(model, providerCfg)

			require.NotNil(t, opts.Reasoning, "options should carry the reasoning config for %q", tc.name)
			assert.Equal(t, fantasy.EffortMax, opts.Reasoning.Effort)
			parsed, ok := optionFor[*messages.Options](opts)
			require.True(t, ok, "options should carry messages API options for type %q", tc.providerType)
			assert.True(t, parsed.AdaptiveThinking)
		})
	}
}

func TestIsUnauthorized(t *testing.T) {
	t.Run("nil error", func(t *testing.T) {
		assert.False(t, isUnauthorized(nil))
	})

	t.Run("non-provider error", func(t *testing.T) {
		assert.False(t, isUnauthorized(errors.New("something broke")))
	})

	t.Run("provider error with 401", func(t *testing.T) {
		err := &fantasy.Error{Status: http.StatusUnauthorized, Message: "unauthorized"}
		assert.True(t, isUnauthorized(err))
	})

	t.Run("provider error with non-401", func(t *testing.T) {
		err := &fantasy.Error{Status: http.StatusForbidden, Message: "forbidden"}
		assert.False(t, isUnauthorized(err))
	})

	t.Run("wrapped provider error with 401", func(t *testing.T) {
		inner := &fantasy.Error{Status: http.StatusUnauthorized, Message: "expired"}
		err := fmt.Errorf("request failed: %w", inner)
		assert.True(t, isUnauthorized(err))
	})
}

func TestGetProviderOptionsReasoningEffortCustomProvider(t *testing.T) {
	// Custom local providers (lmstudio, ollama, omlx, litellm, llamacpp)
	// go through the OpenAI-compat request options and must receive the
	// selected reasoning effort like any other OpenAI-compatible provider.
	for _, providerType := range discover.RegisteredProviderTypes() {
		t.Run(providerType, func(t *testing.T) {
			model := Model{
				CatwalkCfg: catwalk.Model{
					ID: "qwen/qwen3-8b",
					Reasoning: catwalk.Reasoning{
						Thinking:     catwalk.ThinkingToggleable,
						EffortLevels: catwalk.NewEffortLevels("low", "medium", "high"),
					},
				},
				ModelCfg: config.SelectedModel{
					Provider:        "local",
					Model:           "qwen/qwen3-8b",
					ReasoningEffort: "high",
				},
			}
			providerCfg := config.ProviderConfig{ID: "local", Type: catwalk.Type(providerType)}

			opts := getProviderOptions(model, providerCfg)

			require.NotNil(t, opts.Reasoning, "options should carry the reasoning config for type %q", providerType)
			assert.Equal(t, fantasy.EffortHigh, opts.Reasoning.Effort)
			_, ok := optionFor[*chatcompletions.Options](opts)
			require.True(t, ok, "options should carry chat completions options for type %q", providerType)
		})
	}
}

func TestGetProviderOptionsReasoningEffortFallback(t *testing.T) {
	model := Model{
		CatwalkCfg: catwalk.Model{
			ID: "glm-5.2",
			Reasoning: catwalk.Reasoning{
				Thinking:     catwalk.ThinkingToggleable,
				EffortLevels: catwalk.NewEffortLevels("high", "max"),
			},
		},
		ModelCfg: config.SelectedModel{
			Provider: "zai",
		},
	}
	providerCfg := config.ProviderConfig{
		ID:   string(catwalk.InferenceProviderZAI),
		Type: catwalk.TypeCompletions,
	}

	opts := getProviderOptions(model, providerCfg)

	require.NotNil(t, opts.Reasoning)
	assert.Equal(t, fantasy.EffortHigh, opts.Reasoning.Effort)

	var thinking map[string]any
	raw, ok := opts.Extra["thinking"]
	require.True(t, ok, "zai should enable thinking in the extra body")
	require.NoError(t, json.Unmarshal(raw, &thinking))
	assert.Equal(t, "enabled", thinking["type"])
}

func TestGetProviderOptionsTopKExtraBody(t *testing.T) {
	// "ollama" has a registered discover.Enricher, so it is treated as a
	// known custom provider speaking openai-compat.
	knownCustomProviderCfg := config.ProviderConfig{ID: "ollama", Type: "ollama"}

	t.Run("model top_k is injected into extra_body for known custom providers", func(t *testing.T) {
		model := Model{
			CatwalkCfg: catwalk.Model{ID: "llama3"},
			ModelCfg:   config.SelectedModel{Provider: "ollama", TopK: ptr(int64(40))},
		}

		opts := getProviderOptions(model, knownCustomProviderCfg)

		_, ok := optionFor[*chatcompletions.Options](opts)
		require.True(t, ok)
		assert.Equal(t, int64(40), extraInt(t, opts, "top_k"))
	})

	t.Run("falls back to catwalk top_k when the model config has none", func(t *testing.T) {
		model := Model{
			CatwalkCfg: catwalk.Model{
				ID:      "llama3",
				Options: catwalk.ModelOptions{TopK: ptr(int64(64))},
			},
			ModelCfg: config.SelectedModel{Provider: "ollama"},
		}

		opts := getProviderOptions(model, knownCustomProviderCfg)

		_, ok := optionFor[*chatcompletions.Options](opts)
		require.True(t, ok)
		assert.Equal(t, int64(64), extraInt(t, opts, "top_k"))
	})

	t.Run("does not set extra_body when no top_k is configured anywhere", func(t *testing.T) {
		model := Model{
			CatwalkCfg: catwalk.Model{ID: "llama3"},
			ModelCfg:   config.SelectedModel{Provider: "ollama"},
		}

		opts := getProviderOptions(model, knownCustomProviderCfg)

		_, ok := optionFor[*chatcompletions.Options](opts)
		require.True(t, ok)
		_, hasTopK := opts.Extra["top_k"]
		assert.False(t, hasTopK)
	})

	t.Run("does not overwrite an explicitly configured extra_body.top_k", func(t *testing.T) {
		model := Model{
			CatwalkCfg: catwalk.Model{ID: "llama3"},
			ModelCfg: config.SelectedModel{
				Provider: "ollama",
				TopK:     ptr(int64(40)),
				ProviderOptions: map[string]any{
					"extra_body": map[string]any{"top_k": 7},
				},
			},
		}

		opts := getProviderOptions(model, knownCustomProviderCfg)

		_, ok := optionFor[*chatcompletions.Options](opts)
		require.True(t, ok)
		assert.Equal(t, int64(7), extraInt(t, opts, "top_k"))
	})

	t.Run("is not injected for providers outside the known-custom-provider default branch", func(t *testing.T) {
		model := Model{
			CatwalkCfg: catwalk.Model{ID: "glm-5.2"},
			ModelCfg:   config.SelectedModel{Provider: "zai", TopK: ptr(int64(40))},
		}
		providerCfg := config.ProviderConfig{ID: string(catwalk.InferenceProviderZAI), Type: catwalk.TypeCompletions}

		opts := getProviderOptions(model, providerCfg)

		_, ok := optionFor[*chatcompletions.Options](opts)
		require.True(t, ok)
		_, hasTopK := opts.Extra["top_k"]
		assert.False(t, hasTopK)
	})
}

func TestGetProviderOptionsMalformedFallback(t *testing.T) {
	model := Model{
		CatwalkCfg: catwalk.Model{ID: "llama3"},
		ModelCfg: config.SelectedModel{
			Provider:        "ollama",
			TopK:            ptr(int64(40)),
			ProviderOptions: map[string]any{"user": 5.0},
		},
	}
	providerCfg := config.ProviderConfig{ID: "test", Type: "ollama"}

	opts := getProviderOptions(model, providerCfg)

	parsed, ok := optionFor[*chatcompletions.Options](opts)
	require.True(t, ok, "malformed provider_options should still fall back to top_k")

	// The malformed fields are dropped; only the injected top_k survives.
	assert.Empty(t, parsed.User)
	assert.Nil(t, opts.Reasoning)
	require.Len(t, opts.Extra, 1)
	assert.Equal(t, int64(40), extraInt(t, opts, "top_k"))
}

func TestCallTopK(t *testing.T) {
	knownCustomProviderCfg := config.ProviderConfig{ID: "ollama", Type: "ollama"}

	tests := []struct {
		name        string
		providerCfg config.ProviderConfig
		want        *int64
	}{
		{
			name:        "suppressed for known custom providers",
			providerCfg: knownCustomProviderCfg,
			want:        nil,
		},
		{
			name:        "passed through for openai-compat hosted providers",
			providerCfg: config.ProviderConfig{ID: "zai", Type: catwalk.TypeCompletions},
			want:        ptr(int64(40)),
		},
		{
			name:        "passed through for anthropic",
			providerCfg: config.ProviderConfig{ID: "anthropic", Type: catwalk.TypeMessages},
			want:        ptr(int64(40)),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := callTopK(tc.providerCfg, ptr(int64(40)))
			if tc.want == nil {
				assert.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			assert.Equal(t, *tc.want, *got)
		})
	}

	t.Run("nil input stays nil regardless of provider", func(t *testing.T) {
		assert.Nil(t, callTopK(knownCustomProviderCfg, nil))
		assert.Nil(t, callTopK(config.ProviderConfig{Type: catwalk.TypeCompletions}, nil))
	})
}

func ptr[T any](v T) *T { return &v }

func TestCoordinatorSetMainAgent(t *testing.T) {
	t.Run("switches current agent", func(t *testing.T) {
		coder := &mockSessionAgent{}
		plan := &mockSessionAgent{}
		coord := &coordinator{
			mainAgent:     coder,
			mainAgentName: config.AgentCoder,
			agents: map[string]SessionAgent{
				config.AgentCoder: coder,
				config.AgentPlan:  plan,
			},
		}

		assert.Equal(t, config.AgentCoder, coord.MainAgent())
		err := coord.SetMainAgent(config.AgentPlan)
		require.NoError(t, err)
		assert.Equal(t, config.AgentPlan, coord.MainAgent())
		assert.Same(t, plan, coord.mainAgent)
	})

	t.Run("returns error for unknown agent", func(t *testing.T) {
		coord := &coordinator{
			agents: map[string]SessionAgent{
				config.AgentCoder: &mockSessionAgent{},
			},
		}

		err := coord.SetMainAgent("unknown")
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrMainAgentNotFound)
	})
}

// A model that reports, calls a last tool and then says nothing still
// reported.
func TestSubAgentResponseBlankLastStep(t *testing.T) {
	t.Parallel()
	report := fantasy.Response{Finish: fantasy.FinishToolCalls, Message: fantasy.Message{
		Role:  fantasy.RoleAssistant,
		Parts: []fantasy.Part{fantasy.TextPart("the full report"), toolCallPart("todos", "{}")},
	}}
	for _, blank := range []string{"", " \n"} {
		steps := []StepResult{{Response: report}, {Response: fantasy.Response{Finish: fantasy.FinishStop, Message: fantasy.Message{
			Role:  fantasy.RoleAssistant,
			Parts: []fantasy.Part{fantasy.TextPart(blank)},
		}}}}
		resp, err := subAgentResponse(subAgentTurn{result: &RunResult{Steps: steps, Response: finalResponse(steps)}})
		require.NoError(t, err)
		require.Equal(t, "the full report", resultText(resp), "%q", blank)

		resp, err = subAgentResponse(subAgentTurn{result: &RunResult{Steps: steps[1:], Response: finalResponse(steps[1:])}})
		require.Error(t, err)
		require.Equal(t, subAgentNoOutput, resultText(resp), "%q", blank)
	}
}
