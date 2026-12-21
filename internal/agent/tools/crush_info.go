package tools

import (
	"cmp"
	"context"
	_ "embed"
	"fmt"
	"slices"
	"strings"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/skills"
)

const CrushInfoToolName = "crush_info"

//go:embed crush_info.md
var crushInfoDescription string

type CrushInfoParams struct {
	Models bool `json:"models,omitempty" description:"Also list every model agent_dispatch can run a subagent on, by provider, with reasoning levels"`
	Logs   int  `json:"logs,omitempty" description:"Also return this many recent log entries (max 100), to diagnose provider, tool, LSP, or MCP errors"`
}

// CrushInfoSources is where crush_info reads the state it reports.
type CrushInfoSources struct {
	// MCP backs the MCP server states; nil reports none.
	MCP          *mcp.Manager
	LSP          *lsp.Manager
	Skills       *skills.Manager
	SkillTracker *skills.Tracker
	// LogFile backs the logs parameter.
	LogFile string
	// ModelCatalog backs the models parameter; nil when subagents are off.
	ModelCatalog func() string
}

func NewCrushInfoTool(cfg *config.ConfigStore, src CrushInfoSources) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		CrushInfoToolName,
		crushInfoDescription,
		func(ctx context.Context, params CrushInfoParams, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			var mcpStates map[string]mcp.ClientInfo
			if src.MCP != nil {
				mcpStates = src.MCP.GetStates()
			}
			info := buildCrushInfo(ctx, cfg, mcpStates, src.LSP, src.Skills.AllSkills(), src.Skills.ActiveSkills(), src.SkillTracker)
			if params.Models {
				catalog := "subagents are not available in this session"
				if src.ModelCatalog != nil {
					catalog = cmp.Or(src.ModelCatalog(), "no usable providers")
				}
				info += "\n[available models]\n" + catalog + "\n"
			}
			if params.Logs > 0 {
				info += "\n[logs]\n" + runCrushLogs(src.LogFile, params.Logs)
			}
			return fantasy.NewTextResponse(info), nil
		},
	)
}

func buildCrushInfo(ctx context.Context, cfg *config.ConfigStore, mcpStates map[string]mcp.ClientInfo, lspManager *lsp.Manager, allSkills []*skills.Skill, activeSkills []*skills.Skill, skillTracker *skills.Tracker) string {
	var b strings.Builder

	writeConfigFiles(&b, cfg)
	writeConfigStaleness(&b, cfg)
	writeModels(&b, cfg, GetRunModelFromContext(ctx))
	writeProviders(&b, cfg)
	writeLSP(&b, lspManager, cfg)
	writeMCP(&b, mcpStates, cfg)
	writeSkills(&b, allSkills, activeSkills, skillTracker, cfg)
	writeHooks(&b, cfg)
	writePermissions(&b, cfg)
	writeDisabledTools(&b, cfg)
	writeOptions(&b, cfg)
	writeAttribution(&b, cfg)

	return b.String()
}

func writeConfigFiles(b *strings.Builder, cfg *config.ConfigStore) {
	b.WriteString("[config_files]\n")
	paths := cfg.LoadedPaths()
	for _, p := range paths {
		b.WriteString(p + "\n")
	}
	b.WriteString("\n")
}

func writeConfigStaleness(b *strings.Builder, cfg *config.ConfigStore) {
	staleness := cfg.ConfigStaleness()

	b.WriteString("[config]\n")
	fmt.Fprintf(b, "dirty = %v\n", staleness.Dirty)

	if len(staleness.Changed) > 0 {
		sorted := slices.Clone(staleness.Changed)
		slices.Sort(sorted)
		fmt.Fprintf(b, "changed_paths = %s\n", strings.Join(sorted, ", "))
	}

	if len(staleness.Missing) > 0 {
		sorted := slices.Clone(staleness.Missing)
		slices.Sort(sorted)
		fmt.Fprintf(b, "missing_paths = %s\n", strings.Join(sorted, ", "))
	}

	if len(staleness.Errors) > 0 {
		var paths []string
		for path := range staleness.Errors {
			paths = append(paths, path)
		}
		slices.Sort(paths)
		fmt.Fprintf(b, "errors = %s\n", strings.Join(paths, ", "))
	}

	b.WriteString("\n")
}

// writeModels reports the model selections, with run, the model the
// current call runs on, overriding the configured large selection.
func writeModels(b *strings.Builder, cfg *config.ConfigStore, run config.SelectedModel) {
	c := cfg.Config()
	large, hasLarge := c.Models[config.SelectedModelTypeLarge]
	if run.Model != "" {
		large, hasLarge = run, true
	}
	small, hasSmall := c.Models[config.SelectedModelTypeSmall]
	if !hasLarge && !hasSmall && (c.AutoMode == nil || c.AutoMode.Classifier == nil) {
		return
	}
	b.WriteString("[model]\n")
	if hasLarge {
		fmt.Fprintf(b, "%s = %s (%s)\n", config.SelectedModelTypeLarge, large.Model, large.Provider)
	}
	if hasSmall {
		fmt.Fprintf(b, "%s = %s (%s)\n", config.SelectedModelTypeSmall, small.Model, small.Provider)
	}
	// The classifier is a slot like the other two, but it is stored under
	// auto_mode.classifier rather than the models map.
	if c.AutoMode != nil && c.AutoMode.Classifier != nil && c.AutoMode.Classifier.Model != "" {
		fmt.Fprintf(b, "%s = %s (%s)\n", config.SelectedModelTypeAutoMode,
			c.AutoMode.Classifier.Model, c.AutoMode.Classifier.Provider)
	}
	b.WriteString("\n")
}

func writeProviders(b *strings.Builder, cfg *config.ConfigStore) {
	c := cfg.Config()
	type pv struct {
		name  string
		count int
	}
	var providers []pv
	for name, pc := range c.Providers.Seq2() {
		if pc.Disable {
			continue
		}
		providers = append(providers, pv{name: name, count: len(pc.Models)})
	}
	if len(providers) == 0 {
		return
	}
	slices.SortFunc(providers, func(a, b pv) int { return strings.Compare(a.name, b.name) })
	b.WriteString("[providers]\n")
	for _, p := range providers {
		fmt.Fprintf(b, "%s = enabled (%d models)\n", p.name, p.count)
	}
	b.WriteString("\n")
}

func writeLSP(b *strings.Builder, lspManager *lsp.Manager, cfg *config.ConfigStore) {
	// Write runtime LSP clients
	if lspManager != nil && lspManager.Clients().Len() > 0 {
		type entry struct {
			name      string
			state     lsp.ServerState
			fileTypes []string
		}
		var entries []entry
		for name, client := range lspManager.Clients().Seq2() {
			entries = append(entries, entry{
				name:      name,
				state:     client.GetServerState(),
				fileTypes: client.FileTypes(),
			})
		}
		if len(entries) > 0 {
			slices.SortFunc(entries, func(a, b entry) int { return strings.Compare(a.name, b.name) })
			b.WriteString("[lsp]\n")
			for _, e := range entries {
				stateStr := lspStateString(e.state)
				if len(e.fileTypes) > 0 {
					sorted := slices.Clone(e.fileTypes)
					slices.Sort(sorted)
					fmt.Fprintf(b, "%s = %s (%s)\n", e.name, stateStr, strings.Join(sorted, ", "))
				} else {
					fmt.Fprintf(b, "%s = %s\n", e.name, stateStr)
				}
			}
			b.WriteString("\n")
		}
	}

	// Write configured but not running LSP servers
	c := cfg.Config()
	if len(c.LSP) > 0 {
		runtimeNames := make(map[string]bool)
		if lspManager != nil {
			for name := range lspManager.Clients().Seq2() {
				runtimeNames[name] = true
			}
		}

		type configuredEntry struct {
			name   string
			status string
		}
		var entries []configuredEntry
		for name, lspCfg := range c.LSP {
			// Skip if already in runtime
			if runtimeNames[name] {
				continue
			}
			status := "not_started"
			if lspCfg.Disabled {
				status = "disabled"
			}
			entries = append(entries, configuredEntry{name: name, status: status})
		}

		if len(entries) > 0 {
			slices.SortFunc(entries, func(a, b configuredEntry) int { return strings.Compare(a.name, b.name) })
			b.WriteString("[lsp_configured]\n")
			for _, e := range entries {
				fmt.Fprintf(b, "%s = %s\n", e.name, e.status)
			}
			b.WriteString("\n")
		}
	}
}

func writeMCP(b *strings.Builder, states map[string]mcp.ClientInfo, cfg *config.ConfigStore) {
	// Write runtime MCP states
	if len(states) > 0 {
		type entry struct {
			name        string
			state       mcp.State
			err         error
			tools       int
			resources   int
			connectedAt string
		}
		var entries []entry
		for name, info := range states {
			e := entry{
				name:  name,
				state: info.State,
				err:   info.Error,
			}
			if info.State == mcp.StateConnected {
				e.tools = info.Counts.Tools
				e.resources = info.Counts.Resources
				if !info.ConnectedAt.IsZero() {
					e.connectedAt = info.ConnectedAt.Format("15:04:05")
				}
			}
			entries = append(entries, e)
		}
		slices.SortFunc(entries, func(a, b entry) int { return strings.Compare(a.name, b.name) })
		b.WriteString("[mcp]\n")
		for _, e := range entries {
			switch e.state {
			case mcp.StateConnected:
				if e.connectedAt != "" {
					fmt.Fprintf(b, "%s = connected (%d tools, %d resources) since %s\n", e.name, e.tools, e.resources, e.connectedAt)
				} else {
					fmt.Fprintf(b, "%s = connected (%d tools, %d resources)\n", e.name, e.tools, e.resources)
				}
			case mcp.StateError:
				if e.err != nil {
					fmt.Fprintf(b, "%s = error: %s\n", e.name, e.err.Error())
				} else {
					fmt.Fprintf(b, "%s = error\n", e.name)
				}
			default:
				fmt.Fprintf(b, "%s = %s\n", e.name, e.state)
			}
		}
		b.WriteString("\n")
	}

	// Write configured but not running MCP servers
	c := cfg.Config()
	if len(c.MCP) > 0 {
		runtimeNames := make(map[string]bool)
		for name := range states {
			runtimeNames[name] = true
		}

		type configuredEntry struct {
			name   string
			status string
		}
		var entries []configuredEntry
		for name, mcpCfg := range c.MCP {
			// Skip if already in runtime
			if runtimeNames[name] {
				continue
			}
			status := "not_started"
			if mcpCfg.Disabled {
				status = "disabled"
			}
			entries = append(entries, configuredEntry{name: name, status: status})
		}

		if len(entries) > 0 {
			slices.SortFunc(entries, func(a, b configuredEntry) int { return strings.Compare(a.name, b.name) })
			b.WriteString("[mcp_configured]\n")
			for _, e := range entries {
				fmt.Fprintf(b, "%s = %s\n", e.name, e.status)
			}
			b.WriteString("\n")
		}
	}
}

func writeSkills(b *strings.Builder, allSkills []*skills.Skill, activeSkills []*skills.Skill, tracker *skills.Tracker, cfg *config.ConfigStore) {
	var disabled []string
	if cfg.Config().Options != nil {
		disabled = cfg.Config().Options.DisabledSkills
	}
	if len(activeSkills) == 0 && len(disabled) == 0 {
		return
	}

	// Build origin map from the pre-filter list.
	originMap := make(map[string]string, len(allSkills))
	for _, s := range allSkills {
		if s.Builtin {
			originMap[s.Name] = "builtin"
		} else {
			originMap[s.Name] = "user"
		}
	}

	type entry struct {
		name   string
		origin string
		state  string
	}
	var entries []entry

	// Active skills: loaded or unloaded.
	activeNames := make(map[string]bool, len(activeSkills))
	for _, s := range activeSkills {
		activeNames[s.Name] = true
		state := "unloaded"
		if tracker.IsLoaded(s.Name) {
			state = "loaded"
		}
		origin := originMap[s.Name]
		entries = append(entries, entry{name: s.Name, origin: origin, state: state})
	}

	// Disabled skills, minus any the repository enabled back: those are
	// active above and must not be listed twice with a conflicting state.
	for _, name := range disabled {
		if activeNames[name] {
			continue
		}
		origin := originMap[name]
		if origin == "" {
			origin = "user"
		}
		entries = append(entries, entry{name: name, origin: origin, state: "disabled"})
	}

	slices.SortFunc(entries, func(a, b entry) int { return strings.Compare(a.name, b.name) })
	b.WriteString("[skills]\n")
	fmt.Fprintf(b, "loaded_this_session = %d/%d\n", tracker.LoadedCount(), len(activeSkills))
	for _, e := range entries {
		fmt.Fprintf(b, "%s = %s, %s\n", e.name, e.origin, e.state)
	}
	b.WriteString("\n")
}

func writePermissions(b *strings.Builder, cfg *config.ConfigStore) {
	c := cfg.Config()
	overrides := cfg.Overrides()

	hasAllowedTools := c.Permissions != nil && len(c.Permissions.AllowedTools) > 0
	isNonNormalMode := overrides.PermissionMode == permission.PermissionModeYolo ||
		overrides.PermissionMode == permission.PermissionModeSysadmin

	if !isNonNormalMode && !hasAllowedTools {
		return
	}

	b.WriteString("[permissions]\n")
	switch overrides.PermissionMode {
	case permission.PermissionModeSysadmin:
		b.WriteString("mode = sysadmin\n")
	case permission.PermissionModeYolo:
		b.WriteString("mode = yolo\n")
	default:
		b.WriteString("mode = normal\n")
	}
	if hasAllowedTools {
		sorted := slices.Clone(c.Permissions.AllowedTools)
		slices.Sort(sorted)
		fmt.Fprintf(b, "allowed_tools = %s\n", strings.Join(sorted, ", "))
	}
	b.WriteString("\n")
}

func writeDisabledTools(b *strings.Builder, cfg *config.ConfigStore) {
	c := cfg.Config()
	if c.Options == nil || len(c.Options.DisabledTools) == 0 {
		return
	}
	sorted := slices.Clone(c.Options.DisabledTools)
	slices.Sort(sorted)
	b.WriteString("[tools]\n")
	fmt.Fprintf(b, "disabled = %s\n", strings.Join(sorted, ", "))
	b.WriteString("\n")
}

func writeOptions(b *strings.Builder, cfg *config.ConfigStore) {
	c := cfg.Config()
	if c.Options == nil {
		return
	}
	type kv struct {
		key   string
		value string
	}
	var opts []kv

	opts = append(opts, kv{"data_directory", c.Options.DataDirectory})
	opts = append(opts, kv{"debug", fmt.Sprintf("%v", c.Options.Debug)})
	autoLSP := c.Options.AutoLSP == nil || *c.Options.AutoLSP
	opts = append(opts, kv{"auto_lsp", fmt.Sprintf("%v", autoLSP)})
	autoSummarize := !c.Options.DisableAutoSummarize
	opts = append(opts, kv{"auto_summarize", fmt.Sprintf("%v", autoSummarize)})
	if p := c.Options.GetAutoSummarizeThreshold(); p > 0 {
		opts = append(opts, kv{"auto_summarize_threshold", fmt.Sprintf("%d%%", p)})
	}

	// A compaction sizes its retained tail from the model's context window, so
	// report the override when there is one rather than a number that would be
	// wrong for most models.
	tail := "15% of the context window"
	pruneToolResults := true
	observeMemory := false
	if co := c.Options.Compaction; co != nil {
		if co.TailTokens > 0 {
			tail = fmt.Sprintf("%d tokens", co.TailTokens)
		}
		if co.PruneToolResults != nil {
			pruneToolResults = *co.PruneToolResults
		}
		if co.ObserveMemory != nil {
			observeMemory = *co.ObserveMemory
		}
	}
	opts = append(opts, kv{"compaction_tail", tail})
	opts = append(opts, kv{"compaction_prune_tool_results", fmt.Sprintf("%v", pruneToolResults)})
	opts = append(opts, kv{"observe_memory", fmt.Sprintf("%v", observeMemory)})

	if c.Options.TUI != nil {
		opts = append(opts, kv{"compact_mode", fmt.Sprintf("%v", c.Options.TUI.CompactMode)})
		// An empty DiffMode means "follow the terminal width"; report that
		// rather than an empty value.
		opts = append(opts, kv{"diff_mode", cmp.Or(c.Options.TUI.DiffMode, "auto")})
		opts = append(opts, kv{"scrollbar", c.Options.TUI.Scrollbar})
		opts = append(opts, kv{"exit_banner", string(c.Options.TUI.ExitBanner)})
		opts = append(opts, kv{"verbosity", string(c.Options.TUI.Verbosity)})
		opts = append(opts, kv{"transparent", fmt.Sprintf("%v", c.Options.TUI.IsTransparent())})
		// Report the completion limits only once the user has pinned them;
		// see Completions.Limits for what zero means.
		if depth, items := c.Options.TUI.Completions.Limits(); depth != 0 || items != 0 {
			opts = append(opts, kv{"completions_max_depth", fmt.Sprintf("%d", depth)})
			opts = append(opts, kv{"completions_max_items", fmt.Sprintf("%d", items)})
		}
	}

	slices.SortFunc(opts, func(a, b kv) int { return strings.Compare(a.key, b.key) })
	b.WriteString("[options]\n")
	for _, o := range opts {
		fmt.Fprintf(b, "%s = %s\n", o.key, o.value)
	}
	b.WriteString("\n")
}

func writeAttribution(b *strings.Builder, cfg *config.ConfigStore) {
	c := cfg.Config()
	if c.Options == nil || c.Options.Attribution == nil {
		return
	}
	b.WriteString("[attribution]\n")
	trailerStyle := c.Options.Attribution.TrailerStyle
	if trailerStyle == "" {
		trailerStyle = config.TrailerStyleCoAuthoredBy
	}
	fmt.Fprintf(b, "trailer_style = %s\n", trailerStyle)
	fmt.Fprintf(b, "generated_with = %v\n", c.Options.Attribution.GeneratedWith)
	b.WriteString("\n")
}

func writeHooks(b *strings.Builder, cfg *config.ConfigStore) {
	c := cfg.Config()
	if len(c.Hooks) == 0 {
		return
	}

	type entry struct {
		event   string
		matcher string
		command string
		timeout int
	}
	var entries []entry
	for event, hookList := range c.Hooks {
		for _, h := range hookList {
			entries = append(entries, entry{
				event:   event,
				matcher: h.Matcher,
				command: h.Command,
				timeout: h.Timeout,
			})
		}
	}
	slices.SortFunc(entries, func(a, b entry) int {
		if a.event != b.event {
			return strings.Compare(a.event, b.event)
		}
		return strings.Compare(a.command, b.command)
	})

	b.WriteString("[hooks]\n")
	for _, e := range entries {
		line := fmt.Sprintf("%s = %s", e.event, e.command)
		if e.matcher != "" {
			line = fmt.Sprintf("%s (matcher: %s) = %s", e.event, e.matcher, e.command)
		}
		if e.timeout > 0 && e.timeout != 30 {
			line += fmt.Sprintf(" (timeout: %ds)", e.timeout)
		}
		b.WriteString(line + "\n")
	}

	b.WriteString("\n")
}

func lspStateString(state lsp.ServerState) string {
	switch state {
	case lsp.StateUnstarted:
		return "unstarted"
	case lsp.StateStarting:
		return "starting"
	case lsp.StateReady:
		return "ready"
	case lsp.StateError:
		return "error"
	case lsp.StateStopped:
		return "stopped"
	case lsp.StateDisabled:
		return "disabled"
	default:
		return "unknown"
	}
}
