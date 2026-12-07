package dialog

import (
	"cmp"
	"os"
	"strings"

	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
)

// Slash is a command's typed-slash identity. Aliases are lower-case and
// filter-only: they resolve on lookup but never render as their own row.
type Slash struct {
	Name    string
	Aliases []string
	// Arguments is true when the command takes a trailing argument string.
	Arguments bool
}

// Command is one catalog entry. It carries the display, palette, and slash
// data for an action and owns no layout, styling, or list state, so the
// palette and the slash completion share one source.
type Command struct {
	ID          string
	Title       string
	Shortcut    string
	Description string
	Group       string
	// Source doubles as the palette tab the command belongs to.
	Source CommandType
	// Slash is nil for palette-only commands.
	Slash   *Slash
	Action  Action
	Aliases []string // Palette filter aliases, kept separate from Slash.
	Value   string
	// ValueWarn renders Value in the warning color, for the permissive modes.
	ValueWarn bool
	Drill     bool
}

// SystemCommandParams carries the dynamic inputs the command palette reads
// from its own state, so the slash completion builds the identical command
// list.
type SystemCommandParams struct {
	SessionID          string
	HasSession         bool
	HasQueue           bool
	Transparent        bool
	PermMode           permission.PermissionMode
	WindowWidth        int
	Config             *config.Config
	DockerMCPAvailable *bool
}

// NewSystemCommandParams fills the config and Docker MCP availability from the
// shared common state, so callers do not repeat those lookups.
func NewSystemCommandParams(
	com *common.Common,
	sessionID string,
	hasSession, hasQueue, transparent bool,
	permMode permission.PermissionMode,
	windowWidth int,
) SystemCommandParams {
	params := SystemCommandParams{
		SessionID:   sessionID,
		HasSession:  hasSession,
		HasQueue:    hasQueue,
		Transparent: transparent,
		PermMode:    permMode,
		WindowWidth: windowWidth,
	}
	if com != nil {
		params.Config = com.Config()
	}
	if available, known := config.DockerMCPAvailabilityCached(); known {
		params.DockerMCPAvailable = &available
	}
	return params
}

// BuildCatalog returns the enabled system, custom, and MCP commands in
// deterministic order: system group order, then custom commands, then MCP
// prompts. A disabled command is absent from the catalog entirely, so the
// palette and slash completion can never disagree about enablement.
func BuildCatalog(
	params SystemCommandParams,
	custom []commands.CustomCommand,
	mcp []commands.MCPPrompt,
) []Command {
	out := make([]Command, 0, len(custom)+len(mcp)+24)
	out = append(out, systemCommands(params)...)
	out = append(out, userCommands(custom)...)
	out = append(out, mcpPromptCommands(mcp)...)
	return out
}

// systemCommands returns the enabled system commands in palette group order:
// Session, View, Agent, Project.
func systemCommands(params SystemCommandParams) []Command {
	var out []Command
	appendSystem := func(group string, cmds ...Command) {
		for _, cmd := range cmds {
			cmd.Group = group
			cmd.Source = SystemCommands
			out = append(out, cmd)
		}
	}
	session := commandGroupSession
	view := commandGroupView
	agent := commandGroupAgent
	project := commandGroupProject

	// Session.
	appendSystem(session,
		Command{
			ID:       "new_session",
			Title:    "New session",
			Shortcut: "ctrl+n",
			Action:   ActionNewSession{},
			Aliases:  []string{"clear"},
			Slash:    &Slash{Name: "new", Aliases: []string{"clear"}},
		},
		Command{
			ID:       "switch_session",
			Title:    "Sessions",
			Shortcut: "ctrl+s",
			Action:   ActionOpenDialog{SessionsID},
			Slash:    &Slash{Name: "sessions", Aliases: []string{"resume", "continue"}},
		},
	)
	if params.HasSession {
		appendSystem(session, Command{
			ID:      "summarize",
			Title:   "Compact session",
			Action:  ActionSummarize{SessionID: params.SessionID},
			Aliases: []string{"compact", "summarize"},
			Slash:   &Slash{Name: "compact", Aliases: []string{"summarize"}},
		})
	}
	appendSystem(session, Command{
		ID:       "quit",
		Title:    "Quit",
		Shortcut: "ctrl+c",
		Action:   ActionQuit{},
		Aliases:  []string{"exit"},
		Slash:    &Slash{Name: "exit", Aliases: []string{"quit", "q"}},
	})

	// View.
	appendSystem(view, Command{
		ID:       "toggle_help",
		Title:    "Help",
		Shortcut: "ctrl+g",
		Action:   ActionToggleHelp{},
		Slash:    &Slash{Name: "help"},
	})
	if params.WindowWidth >= sidebarCompactModeBreakpoint && params.HasSession {
		appendSystem(view, Command{
			ID:       "toggle_sidebar",
			Title:    "Sidebar",
			Shortcut: "ctrl+b",
			Action:   ActionToggleCompactMode{},
			Slash:    &Slash{Name: "sidebar"},
		})
	}
	appendSystem(view,
		Command{
			ID:     "switch_theme",
			Title:  "Themes",
			Action: ActionOpenDialog{ThemeID},
			Drill:  true,
			Slash:  &Slash{Name: "themes"},
		},
		Command{
			ID:     "select_notifications",
			Title:  "Notifications",
			Action: ActionOpenDialog{DialogID: NotificationsID},
			Drill:  true,
			Slash:  &Slash{Name: "notifications"},
		},
	)
	{
		transparentValue := "on"
		if params.Transparent {
			transparentValue = "off"
		}
		appendSystem(view, Command{
			ID:     "toggle_transparent",
			Title:  "Background color",
			Action: ActionToggleTransparentBackground{},
			Value:  transparentValue,
			Slash:  &Slash{Name: "background"},
		})
	}
	{
		mouseOn := params.Config == nil || params.Config.Options == nil ||
			params.Config.Options.TUI.Mouse == nil || *params.Config.Options.TUI.Mouse
		mouseValue := "off"
		if mouseOn {
			mouseValue = "on"
		}
		appendSystem(view, Command{
			ID:     "toggle_mouse",
			Title:  "Mouse",
			Action: ActionToggleMouseSupport{},
			Value:  mouseValue,
			Slash:  &Slash{Name: "mouse"},
		})
	}

	// Agent.
	appendSystem(agent, Command{
		ID:       "switch_model",
		Title:    "Switch model",
		Shortcut: "ctrl+l",
		Action:   ActionOpenDialog{ModelsID},
		Slash:    &Slash{Name: "models"},
	})
	if params.HasSession && params.Config != nil {
		agentCfg := params.Config.Agents[config.AgentCoder]
		model := params.Config.GetModelByType(agentCfg.Model)
		if model != nil && model.Capabilities.Vision {
			appendSystem(agent, Command{
				ID:       "file_picker",
				Title:    "File picker",
				Shortcut: "ctrl+f",
				Action:   ActionOpenDialog{DialogID: FilePickerID},
				Slash:    &Slash{Name: "files"},
			})
		}
	}
	if os.Getenv("EDITOR") != "" {
		appendSystem(agent, Command{
			ID:       "open_external_editor",
			Title:    "External editor",
			Shortcut: "ctrl+o",
			Action:   ActionExternalEditor{},
			Slash:    &Slash{Name: "editor"},
		})
	}
	if params.HasSession && params.Config != nil {
		agentCfg := params.Config.Agents[config.AgentCoder]
		providerCfg := params.Config.GetProviderForModel(agentCfg.Model)
		model := params.Config.GetModelByType(agentCfg.Model)
		if providerCfg != nil && model != nil && model.CanReason() {
			selectedModel := params.Config.Models[agentCfg.Model]
			effortLevels := model.ReasoningEffortLevels()
			switch {
			case len(effortLevels) == 0:
				thinkValue := "off"
				if selectedModel.Think {
					thinkValue = "on"
				}
				appendSystem(agent, Command{
					ID:     "toggle_thinking",
					Title:  "Thinking mode",
					Action: ActionToggleThinking{},
					Value:  thinkValue,
				})
			case len(effortLevels) > 0:
				effort := cmp.Or(selectedModel.ReasoningEffort, model.Reasoning.DefaultEffortLevel)
				appendSystem(agent, Command{
					ID:      "select_reasoning_effort",
					Title:   "Reasoning effort",
					Action:  ActionOpenDialog{DialogID: ReasoningID},
					Aliases: []string{"efforts", "effort"},
					Value:   common.FormatReasoningEffort(effort),
					Drill:   true,
				})
			}
		}
	}
	{
		yoloValue, sysadminValue := "off", "off"
		if params.PermMode == permission.PermissionModeYolo {
			yoloValue = "on"
		}
		if params.PermMode == permission.PermissionModeSysadmin {
			sysadminValue = "on"
		}
		appendSystem(agent,
			Command{
				ID:        "toggle_yolo",
				Title:     "Yolo mode",
				Action:    ActionToggleYoloMode{},
				Value:     yoloValue,
				ValueWarn: yoloValue == "on",
				Slash:     &Slash{Name: "yolo"},
			},
			Command{
				ID:        "toggle_sysadmin",
				Title:     "Sysadmin mode",
				Action:    ActionToggleSysadminMode{},
				Value:     sysadminValue,
				ValueWarn: sysadminValue == "on",
				Slash:     &Slash{Name: "sysadmin"},
			},
		)
	}
	if params.HasQueue {
		appendSystem(agent, Command{
			ID:       "toggle_pills",
			Title:    "Queue",
			Shortcut: "ctrl+t",
			Action:   ActionTogglePills{},
			Slash:    &Slash{Name: "queue"},
		})
	}

	// Project.
	appendSystem(project, Command{
		ID:     "init",
		Title:  "Initialize project",
		Action: ActionInitializeProject{},
		Slash:  &Slash{Name: "init"},
	})
	appendSystem(project, Command{
		ID:      "worktrees",
		Title:   "Worktrees",
		Action:  ActionOpenDialog{WorktreesID},
		Aliases: []string{"worktree"},
		Drill:   true,
		Slash:   &Slash{Name: "worktrees", Aliases: []string{"worktree"}},
	})
	if params.Config != nil {
		if len(params.Config.MCP) > 0 {
			appendSystem(project, Command{
				ID:     "toggle_mcps",
				Title:  "MCPs",
				Action: ActionOpenDialog{DialogID: MCPTogglesID},
				Drill:  true,
				Slash:  &Slash{Name: "mcps"},
			})
		}
		if params.Config.Options != nil && len(params.Config.Options.SkillsPaths) > 0 {
			appendSystem(project, Command{
				ID:     "toggle_skills",
				Title:  "Skills",
				Action: ActionOpenDialog{DialogID: SkillsTogglesID},
				Drill:  true,
				Slash:  &Slash{Name: "skills"},
			})
		}
		appendSystem(project, Command{
			ID:     "channels",
			Title:  "Channels",
			Action: ActionOpenDialog{DialogID: ChannelsID},
			Drill:  true,
			Slash:  &Slash{Name: "channels"},
		})
		switch {
		case params.Config.IsDockerMCPEnabled():
			appendSystem(project, Command{
				ID:     "disable_docker_mcp",
				Title:  "Docker MCP catalog",
				Action: ActionDisableDockerMCP{},
				Value:  "on",
				Slash:  &Slash{Name: "docker-mcp"},
			})
		case params.DockerMCPAvailable != nil && *params.DockerMCPAvailable:
			appendSystem(project, Command{
				ID:     "enable_docker_mcp",
				Title:  "Docker MCP catalog",
				Action: ActionEnableDockerMCP{},
				Value:  "off",
				Slash:  &Slash{Name: "docker-mcp"},
			})
		}
	}

	return out
}

// userCommands maps custom markdown commands to catalog entries. They keep the
// palette's current IDs and actions; slash identities arrive in Phase 2.
func userCommands(custom []commands.CustomCommand) []Command {
	out := make([]Command, 0, len(custom))
	for _, cmd := range custom {
		entry := Command{
			ID:      "custom_" + cmd.ID,
			Title:   cmd.Name,
			Source:  UserCommands,
			Aliases: []string{},
		}
		if cmd.Skill != nil {
			entry.Description = cmd.Skill.Description
			entry.Action = ActionAttachSkill{ID: cmd.Skill.SkillFilePath, Name: cmd.Skill.Name}
		} else {
			entry.Action = ActionRunCustomCommand{
				Content:   cmd.Content,
				Arguments: cmd.Arguments,
				Skill:     cmd.Skill,
			}
		}
		out = append(out, entry)
	}
	return out
}

// mcpPromptCommands maps MCP prompts to catalog entries. Like custom commands,
// slash identities arrive in Phase 2.
func mcpPromptCommands(prompts []commands.MCPPrompt) []Command {
	out := make([]Command, 0, len(prompts))
	for _, cmd := range prompts {
		out = append(out, Command{
			ID:     "mcp_" + cmd.ID,
			Title:  cmd.PromptID,
			Source: MCPPrompts,
			Action: ActionRunMCPPrompt{
				Title:       cmd.Title,
				Description: cmd.Description,
				PromptID:    cmd.PromptID,
				ClientID:    cmd.ClientID,
				Arguments:   cmd.Arguments,
			},
		})
	}
	return out
}

// LookupSlash resolves a slash name or alias case-insensitively. The first
// match in catalog order wins, which is the collision precedence.
func LookupSlash(cmdList []Command, name string) (Command, bool) {
	if name == "" {
		return Command{}, false
	}
	for _, cmd := range cmdList {
		if cmd.Slash == nil {
			continue
		}
		if strings.EqualFold(cmd.Slash.Name, name) {
			return cmd, true
		}
		for _, alias := range cmd.Slash.Aliases {
			if strings.EqualFold(alias, name) {
				return cmd, true
			}
		}
	}
	return Command{}, false
}

// CommandByID returns the enabled command with the given stable ID.
func CommandByID(cmdList []Command, id string) (Command, bool) {
	for _, cmd := range cmdList {
		if cmd.ID == id {
			return cmd, true
		}
	}
	return Command{}, false
}

// item maps a catalog entry to the palette row it renders today. The builder
// mirrors what the inline palette construction used, so the palette output is
// unchanged by the catalog refactor.
func (c Command) item(t *styles.Styles) *CommandItem {
	item := NewCommandItem(t, c.ID, c.Title, c.Shortcut, c.Action)
	if len(c.Aliases) > 0 {
		item = item.WithAliases(c.Aliases...)
	}
	if c.Description != "" {
		item = item.WithDescription(c.Description)
	}
	if c.Drill {
		item = item.WithDrill()
	}
	if c.Value != "" || c.ValueWarn {
		item = item.WithValue(c.Value, c.ValueWarn)
	}
	return item
}
