package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/shell"
)

var _ lua.Toolbox = (*coordinator)(nil)

// toolset is what an agent has without plugins. A main agent's is kept so that
// what a plugin does to the tools reaches a turn in progress with its next
// step. A pointer to one is the [lua.Caller] of a plugin's tool.
type toolset struct {
	agent SessionAgent // only of a main agent
	cfg   config.Agent
	own   []fantasy.AgentTool
}

// possibleTool is a tool an agent has or could have.
type possibleTool struct {
	fantasy.AgentTool
	name string
	// plugin is the Lua plugin the tool is from, if any.
	plugin string
	// offered means that the model gets the tool.
	offered bool
}

// errDisabledTool says that the user turned a tool off, which plugins can't
// change.
func errDisabledTool(name string) error {
	return fmt.Errorf("%s is one of the disabled_tools in the config", name)
}

// buildTools builds the tools that an agent offers its model, with those of
// Lua plugins. Nothing brings a subagent those that a plugin adds later, so it
// waits for plugins that are being loaded.
func (c *coordinator) buildTools(ctx context.Context, agent config.Agent, isSubAgent bool, model Model) ([]fantasy.AgentTool, error) {
	own, err := c.ownTools(ctx, c.withSpareTools(agent), isSubAgent, model)
	if err != nil {
		return nil, err
	}
	c.plugins.Settle(ctx)
	return c.offeredTools(toolset{cfg: agent, own: own}), nil
}

// setTools gives a main agent its tools, given its own.
func (c *coordinator) setTools(set toolset) {
	c.toolsetsMu.Lock()
	defer c.toolsetsMu.Unlock()
	if c.toolsets == nil {
		c.toolsets = make(map[string]toolset)
	}
	c.toolsets[set.cfg.ID] = set
	c.offerTools(set)
}

// refreshTools applies what plugins changed about the tools since the last
// prompt. It runs with the lock of a plugin held, so it can't wait for one.
func (c *coordinator) refreshTools() {
	c.toolsetsMu.Lock()
	defer c.toolsetsMu.Unlock()
	for _, set := range c.toolsets {
		c.offerTools(set)
	}
}

// offerTools gives a main agent its tools, unless plugins are being loaded or
// unloaded. Then the agent keeps those it has, or it would get tools without
// what guards them by taking their place, until refreshTools follows.
func (c *coordinator) offerTools(set toolset) {
	if !c.plugins.Reloading() {
		set.agent.SetTools(c.offeredTools(set))
	}
}

func (c *coordinator) offeredTools(set toolset) []fantasy.AgentTool {
	var offered []fantasy.AgentTool
	for _, tool := range c.withPlugins(set) {
		if tool.offered {
			offered = append(offered, tool.AgentTool)
		}
	}
	return c.finishTools(&set, offered)
}

// spareTools names the tools the coder only has if a plugin turns them on:
// those that are off by default. What the user turned off stays off.
func (c *coordinator) spareTools(agent config.Agent) []string {
	if c.plugins == nil || agent.ID != config.AgentCoder {
		return nil
	}
	return slices.DeleteFunc(config.OptInToolNames(), func(name string) bool {
		return slices.Contains(agent.AllowedTools, name) || slices.Contains(c.cfg.Config().Options.DisabledTools, name)
	})
}

func (c *coordinator) withSpareTools(agent config.Agent) config.Agent {
	agent.AllowedTools = slices.Concat(agent.AllowedTools, c.spareTools(agent))
	return agent
}

// withPlugins returns the tools an agent could have, given its own. Those of
// Lua plugins join them or take the place of others, and plugins choose what
// the coder is offered.
func (c *coordinator) withPlugins(set toolset) []possibleTool {
	cfg, agent := c.cfg.Config(), set.cfg
	spare := c.spareTools(agent)
	possible := make([]possibleTool, len(set.own))
	for i, tool := range set.own {
		name := tool.Info().Name
		possible[i] = possibleTool{AgentTool: tool, name: name, offered: !slices.Contains(spare, name)}
	}
	find := func(name string) int {
		return slices.IndexFunc(possible, func(t possibleTool) bool { return t.name == name })
	}

	// Not every agent has all of them, but the names are taken.
	names := slices.Concat(cfg.ToolNames(), cfg.Options.DisabledTools)
	for _, t := range c.plugins.Tools() {
		if slices.Contains(cfg.Options.DisabledTools, t.Name) {
			continue
		}
		if err := t.Conflict(names); err != nil {
			t.Reject(err)
			continue
		}
		names = append(names, t.Name)

		i := find(t.Name)
		offered := isFor(t, agent, i >= 0)
		if !offered && (t.Replace || agent.ID != config.AgentCoder) {
			continue
		}
		if i < 0 {
			i = len(possible)
			possible = append(possible, possibleTool{})
		}
		tool := tools.NewLuaTool(t, possible[i].AgentTool, c.permissions, c.toolProgress, c.cfg.WorkingDir(), cfg.Options.DataDirectory)
		possible[i] = possibleTool{AgentTool: tool, name: t.Name, plugin: t.Plugin(), offered: offered}
	}

	lost := c.plugins.LostTools()
	possible = slices.DeleteFunc(possible, func(t possibleTool) bool { return slices.Contains(lost, t.name) })

	if agent.ID != config.AgentCoder {
		return possible
	}
	for _, s := range c.plugins.ToolSwitches() {
		if i := find(s.Name); i >= 0 {
			possible[i].offered = s.On
		} else if s.On && slices.Contains(cfg.Options.DisabledTools, s.Name) {
			s.Reject(errDisabledTool(s.Name))
		} else if !slices.Contains(names, s.Name) && !strings.HasPrefix(s.Name, "mcp_") {
			s.Reject(lua.NoSuchTool(s.Name, names))
		}
	}
	return possible
}

// isFor reports whether a plugin's tool is for an agent. hasOriginal says
// that the agent has the tool it takes the place of.
func isFor(t *lua.Tool, agent config.Agent, hasOriginal bool) bool {
	if t.Replace {
		return hasOriginal && (t.Agents == nil || slices.Contains(t.Agents, agent.ID))
	}
	// The subagents of plan mode keep its promise to change nothing.
	return slices.Contains(t.Agents, agent.ID) && (!agent.ReadOnly || slices.Contains(t.Agents, config.AgentPlan))
}

// replacedForSubagents reports whether subagents get a plugin's tool in place of
// the one with the given name, or none because the plugin failed.
func (c *coordinator) replacedForSubagents(name string) bool {
	task := c.cfg.Config().Agents[config.AgentTask]
	return slices.Contains(c.plugins.LostTools(), name) || slices.ContainsFunc(c.plugins.Tools(), func(t *lua.Tool) bool {
		return t.Name == name && t.Replace && isFor(t, task, true)
	})
}

// promptToolNames names the tools an agent's system prompt can count on.
func (c *coordinator) promptToolNames(agent config.Agent) []string {
	names := c.effectiveToolNames(c.withSpareTools(agent), false)
	for _, t := range c.plugins.Tools() {
		if !t.Replace && slices.Contains(t.Agents, agent.ID) && !slices.Contains(names, t.Name) &&
			!slices.Contains(c.cfg.Config().Options.DisabledTools, t.Name) {
			names = append(names, t.Name)
		}
	}
	off := make(map[string]bool)
	for _, name := range c.spareTools(agent) {
		off[name] = true
	}
	if agent.ID == config.AgentCoder {
		for _, s := range c.plugins.ToolSwitches() {
			off[s.Name] = !s.On
		}
	}
	for _, name := range c.plugins.LostTools() {
		off[name] = true
	}
	return slices.DeleteFunc(names, func(name string) bool { return off[name] })
}

// mainToolset builds what the main agent has by now.
func (c *coordinator) mainToolset(ctx context.Context) (*toolset, error) {
	if err := c.readyWg.Wait(); err != nil {
		return nil, err
	}
	_, name := c.activeAgent()
	agent, ok := c.cfg.Config().Agents[name]
	if !ok {
		return nil, fmt.Errorf("%s agent not configured", name)
	}
	own, err := c.ownTools(ctx, c.withSpareTools(agent), false, c.Model())
	if err != nil {
		return nil, err
	}
	return &toolset{cfg: agent, own: own}, nil
}

// ListTools implements [lua.Toolbox].
func (c *coordinator) ListTools(ctx context.Context) ([]lua.ToolInfo, error) {
	set, inCall := lua.Caller(ctx).(*toolset)
	if !inCall {
		var err error
		if set, err = c.mainToolset(ctx); err != nil {
			return nil, err
		}
	}
	possible := c.withPlugins(*set)
	infos := make([]lua.ToolInfo, len(possible))
	for i, tool := range possible {
		info := tool.Info()
		infos[i] = lua.ToolInfo{
			Name:        info.Name,
			Description: info.Description,
			Schema:      map[string]any{"type": "object", "properties": info.Parameters, "required": info.Required},
			Enabled:     tool.offered,
			Plugin:      tool.plugin,
		}
	}
	slices.SortFunc(infos, func(a, b lua.ToolInfo) int { return strings.Compare(a.Name, b.Name) })
	return infos, nil
}

// CallTool implements [lua.Toolbox]. A call that no tool made happens in the
// session that is the current one for the plugin.
func (c *coordinator) CallTool(ctx context.Context, call lua.CallTool) (lua.ToolOutput, error) {
	if tools.GetSessionFromContext(ctx) == "" {
		sessionID := c.plugins.SessionOf(ctx)
		if sessionID == "" {
			return lua.ToolOutput{}, errors.New("tools need a session, and there is none yet")
		}
		ctx = context.WithValue(ctx, tools.SessionIDContextKey, sessionID)
		if sc, ok := c.cfg.SessionContextOf(sessionID); ok {
			ctx = tools.WithRoots(ctx, sc.Roots)
		}
		ctx = tools.WithHost(ctx, tools.HostOf(sessionID))
		ctx = shell.WithEnv(ctx, c.shellEnv...)
	}
	return tools.CallFromLua(ctx, call, func(ctx context.Context) (fantasy.AgentTool, error) {
		return c.callerTool(ctx, call.Name)
	}, func(original fantasy.AgentTool, plugin string) fantasy.AgentTool {
		return &hookedTool{inner: original, runner: c.hookRunner, plugins: c.plugins, changedBy: plugin}
	})
}

// callerTool returns a tool that an agent has, whether the model is offered it
// or not. While a tool of the plugin runs, that is the agent which called it: a
// plugin must not hand out what a subagent was not given, or what plan mode
// promises not to do. Otherwise it is the main agent.
func (c *coordinator) callerTool(ctx context.Context, name string) (fantasy.AgentTool, error) {
	if slices.Contains(c.cfg.Config().Options.DisabledTools, name) {
		return nil, errDisabledTool(name)
	}
	set, inCall := lua.Caller(ctx).(*toolset)
	if !inCall {
		_, main := c.activeAgent()
		c.toolsetsMu.Lock()
		if last, ok := c.toolsets[main]; ok {
			set = &last
		}
		c.toolsetsMu.Unlock()
	}
	var possible []possibleTool
	find := func() int { return slices.IndexFunc(possible, func(t possibleTool) bool { return t.name == name }) }
	if set != nil {
		possible = c.withPlugins(*set)
	}
	// The main agent may not have run yet, or an MCP server connected since.
	if !inCall && find() < 0 {
		var err error
		if set, err = c.mainToolset(ctx); err != nil {
			return nil, err
		}
		possible = c.withPlugins(*set)
	}
	i := find()
	if i < 0 {
		var names []string
		for _, tool := range possible {
			names = append(names, tool.name)
		}
		err := lua.NoSuchTool(name, names)
		if set.cfg.ID != config.AgentCoder {
			err = fmt.Errorf("for the %s agent %w", set.cfg.ID, err)
		}
		return nil, err
	}
	return c.finishTools(set, []fantasy.AgentTool{possible[i].AgentTool})[0], nil
}
