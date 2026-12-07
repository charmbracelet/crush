package agent

import (
	"cmp"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"slices"

	"charm.land/fantasy"
	"golang.org/x/sync/errgroup"

	"github.com/charmbracelet/crush/internal/agent/prompt"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
)

//go:embed templates/agent_tool.md
var agentToolDescription string

type AgentParams struct {
	Agent       string `json:"agent,omitempty" description:"Subagent type: \"read\" (default) inspects the codebase, \"write\" can also edit files, or the id of a custom subagent"`
	Description string `json:"description" description:"A short label for this subagent's scope"`
	Prompt      string `json:"prompt" description:"The task for the agent to perform"`
	SessionID   string `json:"sessionID,omitempty" description:"An existing subagent session to continue, when resuming"`
	Background  bool   `json:"background,omitempty" description:"Start this subagent in the background and report its result later"`
	Model       string `json:"model,omitempty" description:"Model override for this subagent as provider/model or provider/model#effort"`
}

const (
	SubagentToolName = "subagent"

	accessRead  = "read"
	accessWrite = "write"
)

// writeAgentConfig derives the read-write variant of the task agent: the same
// agent, given the coder's tools. Subagents never get the delegation tools;
// effectiveToolNames strips them.
func writeAgentConfig(cfg *config.Config) config.Agent {
	task := cfg.Agents[config.AgentTask]
	if coder, ok := cfg.Agents[config.AgentCoder]; ok {
		task.AllowedTools = slices.Clone(coder.AllowedTools)
	}
	return task
}

// accessOrRead defaults an unset access level to read-only.
func accessOrRead(access string) string {
	if access == "" {
		return accessRead
	}
	return access
}

// readOnlyParent reports whether a parent agent may only delegate to
// read-only subagents. Plan mode promises it cannot change files, and that
// promise has to cover the work it hands off as well as the work it does
// itself.
func readOnlyParent(parentAgentID string) bool {
	return parentAgentID == config.AgentPlan
}

// resolveSubAgent picks the subagent variant for a requested access level,
// returning a message for the model when there is no such variant.
func resolveSubAgent(agents map[string]SessionAgent, access string, readOnly bool) (SessionAgent, string) {
	access = accessOrRead(access)
	if agent, ok := agents[access]; ok {
		return agent, ""
	}
	if readOnly && access == accessWrite {
		return nil, `plan mode subagents are read-only; omit access or pass "read"`
	}
	return nil, `access must be "read" or "write"`
}

// taskAgents builds the variants of the task subagent. Both the synchronous
// agent tool and the detached dispatch tool draw from these. A read-only
// parent gets only the read variant, so the write one is never built rather
// than built and withheld.
func (c *coordinator) taskAgents(ctx context.Context, readOnly bool) (map[string]SessionAgent, error) {
	if _, ok := c.cfg.Config().Agents[config.AgentTask]; !ok {
		return nil, errors.New("task agent not configured")
	}
	accesses := []string{accessRead, accessWrite}
	if readOnly {
		accesses = accesses[:1]
	}

	// The variants share a readiness group of their own and are fully set
	// up before this returns. This runs on every turn, concurrently with
	// other runs waiting on the coordinator's group, so joining that group
	// would race its Wait.
	var ready errgroup.Group
	agents := map[string]SessionAgent{}
	for _, access := range accesses {
		agentCfg, canWrite := c.taskAgentConfig(access)
		agent, err := c.buildTaskAgent(ctx, &ready, agentCfg, canWrite, nil)
		if err != nil {
			return nil, err
		}
		agents[access] = agent
	}
	if err := ready.Wait(); err != nil {
		return nil, err
	}
	return agents, nil
}

// taskAgentConfig returns the task agent's config for an access level, and
// whether it may write.
func (c *coordinator) taskAgentConfig(access string) (config.Agent, bool) {
	if access == accessWrite {
		return writeAgentConfig(c.cfg.Config()), true
	}
	return c.cfg.Config().Agents[config.AgentTask], false
}

// buildTaskAgent schedules one variant of the task subagent into ready; the
// caller waits on the group, so several variants can build concurrently.
// modelsFn, when set, replaces the shared subagent model set; a dispatch
// with a model override uses it to run the variant on the overridden model.
func (c *coordinator) buildTaskAgent(ctx context.Context, ready *errgroup.Group, agentCfg config.Agent, canWrite bool, modelsFn func() ModelSet) (SessionAgent, error) {
	var (
		pr  *prompt.Prompt
		err error
	)
	if agentCfg.SourcePath != "" {
		opts := append(c.skillOverrideOptions(), prompt.WithCanWrite(canWrite))
		pr, err = c.newAgentPrompt(agentCfg, opts...)
	} else {
		pr, err = c.newPrompt("task",
			prompt.WithWorkingDir(c.cfg.WorkingDir()),
			prompt.WithCanWrite(canWrite),
		)
	}
	if err != nil {
		return nil, err
	}
	return c.buildAgentWithModels(ctx, ready, pr, agentCfg, true, modelsFn)
}

// customCanWrite reports whether a custom agent may modify files. Only an
// explicit write or edit tool grants write access; an unrestricted tool set is
// not treated as write-capable for access labelling.
func customCanWrite(agentCfg config.Agent) bool {
	return slices.Contains(agentCfg.AllowedTools, "write") || slices.Contains(agentCfg.AllowedTools, "edit")
}

// customReadOnly reports whether a custom agent is safe to run under a
// read-only parent. A nil AllowedTools means every tool, including shell and
// MCP, so it is never considered read-only. Otherwise the effective tools must
// all be in the read-only set; an empty set counts as read-only.
func customReadOnly(agentCfg config.Agent) bool {
	if agentCfg.AllowedTools == nil {
		return false
	}
	readOnly := map[string]bool{"glob": true, "grep": true, "read": true}
	for _, name := range agentCfg.AllowedTools {
		switch name {
		case SubagentToolName, tools.QuestionToolName:
			continue
		}
		if !readOnly[name] {
			return false
		}
	}
	return true
}

// customSubagent reports whether an agent can be invoked by name as a
// subagent.
func customSubagent(agentCfg config.Agent) bool {
	return !agentCfg.Disabled &&
		agentCfg.SourcePath != "" &&
		(agentCfg.Mode == config.AgentModeSubagent || agentCfg.Mode == config.AgentModeAll)
}

// modelOverrideFunc resolves a provider/model#effort reference into a model
// set function for buildAgentWithModels.
func (c *coordinator) modelOverrideFunc(ctx context.Context, ref string) (func() ModelSet, error) {
	provider, model, effort, err := config.ParseModelRef(ref)
	if err != nil {
		return nil, err
	}
	selection := config.SelectedModel{
		Provider:        provider,
		Model:           model,
		ReasoningEffort: effort,
	}
	built, err := c.buildModelFromSelection(ctx, selection, true)
	if err != nil {
		return nil, err
	}
	smallModels := c.subAgentModels
	return func() ModelSet {
		return ModelSet{Large: built, Small: smallModels().Small}
	}, nil
}

func (c *coordinator) agentTool(ctx context.Context, parentAgentID string) (fantasy.AgentTool, error) {
	readOnly := readOnlyParent(parentAgentID)
	agents, err := c.taskAgents(ctx, readOnly)
	if err != nil {
		return nil, err
	}
	return fantasy.NewParallelAgentTool(
		SubagentToolName,
		agentToolDescription,
		func(ctx context.Context, params AgentParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			if params.Prompt == "" {
				return fantasy.NewTextErrorResponse("prompt is required"), nil
			}

			sessionID := tools.GetSessionFromContext(ctx)
			if sessionID == "" {
				return fantasy.ToolResponse{}, errors.New("session id missing from context")
			}

			agentMessageID := tools.GetMessageFromContext(ctx)
			if agentMessageID == "" {
				return fantasy.ToolResponse{}, errors.New("agent message id missing from context")
			}

			var modelsFn func() ModelSet
			if params.Model != "" {
				fn, overrideErr := c.modelOverrideFunc(ctx, params.Model)
				if overrideErr != nil {
					return fantasy.NewTextErrorResponse(overrideErr.Error()), nil
				}
				modelsFn = fn
			}

			requested := params.Agent
			if requested == "" {
				requested = accessRead
			}

			var (
				sessionAgent SessionAgent
				access       string
				title        string
			)

			switch requested {
			case accessRead, accessWrite:
				if readOnly && requested == accessWrite {
					return fantasy.NewTextErrorResponse(`plan mode subagents are read-only; omit access or pass "read"`), nil
				}
				access = requested
				title = cmp.Or(params.Description, "New Agent Session")
				if modelsFn != nil {
					agentCfg, canWrite := c.taskAgentConfig(requested)
					var ready errgroup.Group
					built, buildErr := c.buildTaskAgent(ctx, &ready, agentCfg, canWrite, modelsFn)
					if buildErr != nil {
						return fantasy.ToolResponse{}, buildErr
					}
					if waitErr := ready.Wait(); waitErr != nil {
						return fantasy.ToolResponse{}, waitErr
					}
					sessionAgent = built
				} else {
					resolved, refusal := resolveSubAgent(agents, requested, readOnly)
					if refusal != "" {
						return fantasy.NewTextErrorResponse(refusal), nil
					}
					sessionAgent = resolved
				}
			default:
				agentCfg, ok := c.cfg.Config().Agents[requested]
				if !ok || !customSubagent(agentCfg) {
					return fantasy.NewTextErrorResponse(fmt.Sprintf("unknown subagent %q", requested)), nil
				}
				if readOnly && !customReadOnly(agentCfg) {
					return fantasy.NewTextErrorResponse(fmt.Sprintf("subagent %q is not read-only and cannot run in plan mode", requested)), nil
				}
				canWrite := customCanWrite(agentCfg)
				if canWrite {
					access = accessWrite
				} else {
					access = accessRead
				}
				title = cmp.Or(params.Description, agentCfg.Name, "New Agent Session")
				opts := append(c.skillOverrideOptions(), prompt.WithCanWrite(canWrite))
				pr, promptErr := c.newAgentPrompt(agentCfg, opts...)
				if promptErr != nil {
					return fantasy.ToolResponse{}, promptErr
				}
				var ready errgroup.Group
				built, buildErr := c.buildAgentWithModels(ctx, &ready, pr, agentCfg, true, modelsFn)
				if buildErr != nil {
					return fantasy.ToolResponse{}, buildErr
				}
				if waitErr := ready.Wait(); waitErr != nil {
					return fantasy.ToolResponse{}, waitErr
				}
				sessionAgent = built
			}

			return c.runSubAgentMaybeBackground(ctx, SubagentToolName, access, subAgentParams{
				Agent:          sessionAgent,
				SessionID:      sessionID,
				AgentMessageID: agentMessageID,
				ToolCallID:     call.ID,
				Prompt:         params.Prompt,
				SessionTitle:   title,
				Background:     params.Background,
			})
		},
	), nil
}
