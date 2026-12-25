package dialog

import (
	"os"
	"slices"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
)

// commandInfoMaxPercent is the most of a row shortcuts may take before they are hidden; less than timestamps get.
const commandInfoMaxPercent = 25

// CommandsID is the identifier for the commands dialog.
const CommandsID = "commands"

// CommandType represents the type of commands being displayed.
type CommandType uint

// String returns the string representation of the CommandType.
func (c CommandType) String() string { return []string{"System", "User", "MCP"}[c] }

const (
	sidebarCompactModeBreakpoint = 120
)

const (
	SystemCommands CommandType = iota
	UserCommands
	MCPPrompts
)

// Commands represents a dialog that shows available commands.
type dockerMCPAvailabilityCheckedMsg struct {
	available bool
}

type Commands struct {
	com    *common.Common
	keyMap struct {
		Select,
		UpDown,
		Next,
		Previous,
		Tab,
		ShiftTab,
		Close key.Binding
	}

	sessionID  string
	hasSession bool
	hasTodos   bool
	// transparent is whether the background color is off on screen,
	// which a host theme can make differ from the config.
	transparent bool
	// hasCheckpoint gates the undo entry: a session with no checkpoint has
	// nothing to bring back.
	hasCheckpoint bool
	// pendingPreview is a staged checkpoint awaiting the user's answer.
	pendingPreview *compaction.Preview
	selected       CommandType

	spinner spinner.Model
	loading bool

	help    help.Model
	input   textinput.Model
	list    *list.FilterableList
	pointer pickerPointer
	// radios pick the command type, radioTypes the type of each as last
	// drawn.
	radios     titleRadios
	radioTypes []CommandType

	windowWidth int

	customCommands []commands.CustomCommand
	mcpPrompts     []commands.MCPPrompt
	plugins        pluginEntries

	dockerMCPAvailable     *bool
	dockerMCPCheckInFlight bool
}

var _ Dialog = (*Commands)(nil)

// NewCommands creates a new commands dialog. transparent is whether the
// background color is currently off on screen.
func NewCommands(com *common.Common, sessionID string, hasSession, hasTodos, transparent bool, customCommands []commands.CustomCommand, mcpPrompts []commands.MCPPrompt) (*Commands, error) {
	c := &Commands{
		com:            com,
		selected:       SystemCommands,
		sessionID:      sessionID,
		hasSession:     hasSession,
		hasTodos:       hasTodos,
		transparent:    transparent,
		customCommands: customCommands,
		mcpPrompts:     mcpPrompts,
	}

	help := help.New()
	help.Styles = com.Styles.DialogHelpStyles()

	c.help = help

	c.list = list.NewFilterableList()
	c.list.Focus()
	c.list.SetSelected(0)

	c.input = textinput.New()
	c.input.SetVirtualCursor(false)
	c.input.Placeholder = "Type to filter"
	c.input.SetStyles(com.Styles.TextInput)
	c.input.Focus()

	c.keyMap.Select = key.NewBinding(
		key.WithKeys("enter", "ctrl+y"),
		key.WithHelp("enter", "confirm"),
	)
	c.keyMap.UpDown = upDownKey("choose")
	c.keyMap.Next = key.NewBinding(
		key.WithKeys("down"),
		key.WithHelp("↓", "next item"),
	)
	c.keyMap.Previous = key.NewBinding(
		key.WithKeys("up", "ctrl+p"),
		key.WithHelp("↑", "previous item"),
	)
	c.keyMap.Tab = key.NewBinding(
		key.WithKeys("tab"),
		key.WithHelp("tab", "switch selection"),
	)
	c.keyMap.ShiftTab = key.NewBinding(
		key.WithKeys("shift+tab"),
		key.WithHelp("shift+tab", "switch selection prev"),
	)
	c.keyMap.Close = CloseKey
	c.syncTabKeys()

	if available, known := config.DockerMCPAvailabilityCached(); known {
		c.dockerMCPAvailable = &available
	}

	// Set initial commands
	c.setCommandItems(c.selected)

	s := spinner.New()
	s.Spinner = spinner.Dot
	s.Style = com.Styles.Dialog.Spinner
	c.spinner = s

	return c, nil
}

// ID implements Dialog.
func (c *Commands) ID() string {
	return CommandsID
}

// HandleMsg implements [Dialog].
func (c *Commands) HandleMsg(msg tea.Msg) Action {
	switch msg := msg.(type) {
	case dockerMCPAvailabilityCheckedMsg:
		c.dockerMCPAvailable = &msg.available
		c.dockerMCPCheckInFlight = false
		if c.selected == SystemCommands {
			c.rebuildCommandItems()
		}
		return nil
	case spinner.TickMsg:
		if c.loading {
			var cmd tea.Cmd
			c.spinner, cmd = c.spinner.Update(msg)
			return ActionCmd{Cmd: cmd}
		}
	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, c.keyMap.Close):
			return ActionClose{}
		case key.Matches(msg, c.keyMap.Previous):
			c.list.Focus()
			if c.list.IsSelectedFirst() {
				c.list.SelectLast()
			} else {
				c.list.SelectPrev()
			}
			c.list.ScrollToSelected()
		case key.Matches(msg, c.keyMap.Next):
			c.list.Focus()
			if c.list.IsSelectedLast() {
				c.list.SelectFirst()
			} else {
				c.list.SelectNext()
			}
			c.list.ScrollToSelected()
		case key.Matches(msg, c.keyMap.Select):
			if selectedItem := c.list.SelectedItem(); selectedItem != nil {
				if item, ok := selectedItem.(*CommandItem); ok && item != nil {
					return withTypedArgs(item.Action(), c.input.Value())
				}
			}
		case key.Matches(msg, c.keyMap.Tab):
			c.selected = c.nextCommandType()
			c.setCommandItems(c.selected)
		case key.Matches(msg, c.keyMap.ShiftTab):
			c.selected = c.previousCommandType()
			c.setCommandItems(c.selected)
		default:
			var cmd tea.Cmd
			for _, item := range c.list.FilteredItems() {
				if item, ok := item.(*CommandItem); ok && item != nil {
					if msg.String() == item.Shortcut() {
						return item.Action()
					}
				}
			}
			prevValue := c.input.Value()
			c.input, cmd = c.input.Update(msg)
			value := c.input.Value()
			if value != prevValue {
				c.list.SetFilter(c.filterFor(value))
				c.list.ScrollToTop()
				c.list.SetSelected(c.bestMatch(value))
			}
			return ActionCmd{cmd}
		}
	case tea.MouseClickMsg, tea.MouseMotionMsg, tea.MouseReleaseMsg, common.CoalescedWheelMsg:
		if i := c.radios.clicked(msg); i >= 0 {
			// Picking the type already shown would only clear the filter.
			if c.radioTypes[i] != c.selected {
				c.setCommandItems(c.radioTypes[i])
			}
			return nil
		}
		if k, ok := c.pointer.update(c.list, msg); ok {
			return c.HandleMsg(k)
		}
	}
	return nil
}

// Hover implements [HoverDialog].
func (c *Commands) Hover(x, y int) bool {
	radio := c.radios.hover(x, y, slices.Index(c.radioTypes, c.selected))
	return c.pointer.hover(c.list, x, y) || radio
}

func checkDockerMCPAvailabilityCmd() tea.Cmd {
	return func() tea.Msg {
		return dockerMCPAvailabilityCheckedMsg{available: config.RefreshDockerMCPAvailability()}
	}
}

func (c *Commands) InitialCmd() tea.Cmd {
	if c.dockerMCPAvailable != nil || c.dockerMCPCheckInFlight {
		return nil
	}
	c.dockerMCPCheckInFlight = true
	return checkDockerMCPAvailabilityCmd()
}

// Cursor returns the cursor position relative to the dialog.
func (c *Commands) Cursor() *tea.Cursor {
	return InputCursor(c.com.Styles, c.input.Cursor())
}

// radioView renders the command type radios, or nothing with only system
// commands to choose from.
func (c *Commands) radioView(sty *styles.Styles) string {
	c.radioTypes = append(c.radioTypes[:0], SystemCommands)
	if len(c.customCommands) > 0 {
		c.radioTypes = append(c.radioTypes, UserCommands)
	}
	if len(c.mcpPrompts) > 0 {
		c.radioTypes = append(c.radioTypes, MCPPrompts)
	}
	if len(c.radioTypes) == 1 {
		return ""
	}
	views := make([]string, len(c.radioTypes))
	for i, t := range c.radioTypes {
		bullet := sty.Radio.Off
		if t == c.selected {
			bullet = sty.Radio.On
		}
		views[i] = bullet.Padding(0, 1).Render() + sty.Radio.Label.Render(t.String())
	}
	return c.radios.render(views, " ")
}

// Draw implements [Dialog].
func (c *Commands) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := c.com.Styles
	if area.Dx() != c.windowWidth && c.selected == SystemCommands {
		c.windowWidth = area.Dx()
		// Some items depend on the window width (e.g. toggle sidebar).
		c.rebuildCommandItems()
	}

	f := newPickerFrame(t, area, defaultDialogMaxWidth, defaultDialogHeight, &c.input, &c.help, c)
	f.Title = "Commands"
	f.TitleInfo = c.radioView(t)
	if c.loading {
		f.Help = t.Dialog.HelpView.Width(f.innerWidth).Render(c.spinner.View() + " Generating Prompt...")
	}
	f.addInput()
	f.addList(c.list, &c.pointer, len(c.list.FilteredItems()) == 0, emptyNoMatches, func(listWidth int) {
		applyInfoColumnVisibility(c.list.FilteredItems(), listWidth, commandInfoMaxPercent)
	})
	view := f.Render()
	c.pointer.place(f, area, view)
	c.radios.place(f.RenderContext, c.pointer.box, true)

	cur := c.Cursor()
	DrawCenterCursor(scr, area, view, cur)
	c.pointer.paint(scr, t, c.list)
	c.radios.paint(scr, t, slices.Index(c.radioTypes, c.selected))
	return cur
}

// ShortHelp implements [help.KeyMap].
func (c *Commands) ShortHelp() []key.Binding {
	return dialogHelp(c.keyMap.Select, c.keyMap.Close, c.keyMap.UpDown, c.keyMap.Tab)
}

// hasCommandTypes reports whether there is more than one list of commands
// to switch between.
func (c *Commands) hasCommandTypes() bool {
	return len(c.customCommands) > 0 || len(c.mcpPrompts) > 0
}

// syncTabKeys enables tab switching only when there are user commands or MCP prompts.
func (c *Commands) syncTabKeys() {
	c.keyMap.Tab.SetEnabled(c.hasCommandTypes())
	c.keyMap.ShiftTab.SetEnabled(c.hasCommandTypes())
}

// FullHelp implements [help.KeyMap].
func (c *Commands) FullHelp() [][]key.Binding {
	return [][]key.Binding{
		{c.keyMap.Select, c.keyMap.Next, c.keyMap.Previous, c.keyMap.Tab},
		{c.keyMap.Close},
	}
}

// nextCommandType returns the next command type in the cycle.
func (c *Commands) nextCommandType() CommandType {
	switch c.selected {
	case SystemCommands:
		if len(c.customCommands) > 0 {
			return UserCommands
		}
		if len(c.mcpPrompts) > 0 {
			return MCPPrompts
		}
		fallthrough
	case UserCommands:
		if len(c.mcpPrompts) > 0 {
			return MCPPrompts
		}
		fallthrough
	case MCPPrompts:
		return SystemCommands
	default:
		return SystemCommands
	}
}

// previousCommandType returns the previous command type in the cycle.
func (c *Commands) previousCommandType() CommandType {
	switch c.selected {
	case SystemCommands:
		if len(c.mcpPrompts) > 0 {
			return MCPPrompts
		}
		if len(c.customCommands) > 0 {
			return UserCommands
		}
		return SystemCommands
	case UserCommands:
		return SystemCommands
	case MCPPrompts:
		if len(c.customCommands) > 0 {
			return UserCommands
		}
		return SystemCommands
	default:
		return SystemCommands
	}
}

// setCommandItems sets the command items based on the specified command type.
func (c *Commands) setCommandItems(commandType CommandType) {
	c.selected = commandType

	commandItems := []list.FilterableItem{}
	switch c.selected {
	case SystemCommands:
		for _, cmd := range append(c.defaultCommands(), c.plugins.items(c.com.Styles)...) {
			commandItems = append(commandItems, cmd)
		}
	case UserCommands:
		for _, cmd := range c.customCommands {
			var action Action
			switch {
			case cmd.Plugin != "":
				action = ActionRunPluginCommand{
					Name:        cmd.Plugin,
					Title:       cmd.Name,
					Description: cmd.Description,
					Arguments:   cmd.Arguments,
				}
			case cmd.Skill != nil:
				action = ActionAttachSkill{ID: cmd.Skill.SkillFilePath, Name: cmd.Skill.Name}
			default:
				action = ActionRunCustomCommand{
					Content:   cmd.Content,
					Arguments: cmd.Arguments,
					Skill:     cmd.Skill,
				}
			}
			item := NewCommandItem(c.com.Styles, "custom_"+cmd.ID, cmd.Name, "", action)
			switch {
			case cmd.Skill != nil:
				item = item.WithDescription(cmd.Skill.Description)
			case cmd.Description != "":
				item = item.WithDescription(cmd.Description)
			}
			commandItems = append(commandItems, item)
		}
	case MCPPrompts:
		for _, cmd := range c.mcpPrompts {
			action := ActionRunMCPPrompt{
				Title:       cmd.Title,
				Description: cmd.Description,
				PromptID:    cmd.PromptID,
				ClientID:    cmd.ClientID,
				Arguments:   cmd.Arguments,
			}
			commandItems = append(commandItems, NewCommandItem(c.com.Styles, "mcp_"+cmd.ID, cmd.PromptID, "", action))
		}
	}

	c.list.SetItems(commandItems...)
	c.list.SetFilter("")
	c.list.ScrollToTop()
	c.list.SetSelected(0)
	c.input.SetValue("")
}

// rebuildCommandItems refreshes the current list's items (some depend on
// the window width or on background checks) while keeping the typed filter
// and the selected command, so the rebuild is invisible to the user.
func (c *Commands) rebuildCommandItems() {
	var prevID string
	if item, ok := c.list.SelectedItem().(*CommandItem); ok && item != nil {
		prevID = item.id
	}
	filter := c.input.Value()
	c.setCommandItems(c.selected)
	if filter != "" {
		c.input.SetValue(filter)
		c.list.SetFilter(c.filterFor(filter))
	}
	if prevID != "" {
		for i, it := range c.list.FilteredItems() {
			if ci, ok := it.(*CommandItem); ok && ci != nil && ci.id == prevID {
				c.list.SetSelected(i)
				c.list.ScrollToSelected()
				break
			}
		}
	}
}

// defaultCommands returns the list of default system commands.
func (c *Commands) defaultCommands() []*CommandItem {
	commands := []*CommandItem{
		NewCommandItem(c.com.Styles, "new_session", "New Session", c.shortcut("new_session", "ctrl+n"), ActionNewSession{}).WithAliases("clear"),
		NewCommandItem(c.com.Styles, "switch_session", "Sessions", c.shortcut("sessions", "ctrl+s"), ActionOpenDialog{SessionsID}),
		NewCommandItem(c.com.Styles, "switch_model", "Switch Model", c.shortcut("models", "ctrl+l"), ActionOpenDialog{ModelsID}),
		NewCommandItem(c.com.Styles, "routers", "Routers", "", ActionOpenDialog{RoutersID}).WithAliases("router", "classifier"),
	}

	// Only show compact command if there's an active session
	if c.hasSession {
		commands = append(commands, NewCommandItem(
			c.com.Styles, "compact", "Compact Session", "",
			ActionSummarize{
				SessionID: c.sessionID,
				Arguments: compactArguments(),
			},
		).WithAliases("summarize", "compress"))
	}
	// Preview is offered next to the fast path rather than replacing it:
	// sometimes a checkpoint should just happen.
	if c.hasSession && c.pendingPreview == nil {
		commands = append(commands, NewCommandItem(
			c.com.Styles, "compact-preview", "Compact (Preview First)", "",
			ActionPreviewSummarize{
				SessionID: c.sessionID,
				Arguments: compactArguments(),
			},
		))
	}
	if c.pendingPreview != nil {
		commands = append(commands, NewCommandItem(
			c.com.Styles, "keep-checkpoint", "Keep Checkpoint", "",
			ActionAcceptPreview{
				SessionID: c.sessionID,
				Preview:   *c.pendingPreview,
			},
		))
		commands = append(commands, NewCommandItem(
			c.com.Styles, "discard-checkpoint", "Discard Checkpoint", "",
			ActionDiscardPreview{
				SessionID:    c.sessionID,
				CheckpointID: c.pendingPreview.CheckpointID,
			},
		))
	}
	// Compaction never deletes what it replaced, so the way back is offered
	// whenever a checkpoint exists rather than only just after one.
	if c.hasSession && c.hasCheckpoint {
		commands = append(commands, NewCommandItem(
			c.com.Styles, "restore", "Restore Checkpoint", "",
			ActionRestoreSummarize{
				SessionID: c.sessionID,
			},
		).WithAliases("uncompact", "undo"))
	}

	// Add reasoning toggle for models that support it
	cfg := c.com.Config()
	if agentCfg, ok := cfg.Agents[config.AgentCoder]; ok {
		providerCfg := cfg.GetProviderForModel(agentCfg.Model)
		model := cfg.GetModelByType(agentCfg.Model)
		if providerCfg != nil && model != nil && model.CanReason() {
			selectedModel := cfg.Models[agentCfg.Model]
			effortLevels := model.ReasoningEffortLevels()

			// Anthropic models: thinking toggle
			if len(effortLevels) == 0 {
				status := "Enable"
				if selectedModel.Think {
					status = "Disable"
				}
				commands = append(commands, NewCommandItem(c.com.Styles, "toggle_thinking", status+" Thinking Mode", "", ActionToggleThinking{}))
			}

			// OpenAI models: reasoning effort dialog
			if len(effortLevels) > 0 {
				commands = append(commands, NewCommandItem(c.com.Styles, "select_reasoning_effort", "Select Reasoning Effort", "", ActionOpenDialog{
					DialogID: ReasoningID,
				}))
			}
		}
	}
	// Only show toggle compact mode command if window width is larger than compact breakpoint (120)
	if c.windowWidth >= sidebarCompactModeBreakpoint && c.hasSession {
		commands = append(commands, NewCommandItem(c.com.Styles, "toggle_sidebar", "Toggle Sidebar", c.shortcut("toggle_sidebar", "ctrl+b"), ActionToggleCompactMode{}))
	}
	if c.hasSession {
		cfgPrime := c.com.Config()
		agentCfg := cfgPrime.Agents[config.AgentCoder]
		model := cfgPrime.GetModelByType(agentCfg.Model)
		if model != nil && model.Capabilities.Vision {
			commands = append(commands, NewCommandItem(c.com.Styles, "file_picker", "Open File Picker", c.shortcut("add_image", "ctrl+f"), ActionOpenDialog{
				DialogID: FilePickerID,
			}))
		}
	}

	// Add external editor command if $EDITOR is available.
	//
	// TODO: Use [tea.EnvMsg] to get environment variable instead of os.Getenv;
	// because os.Getenv does IO is breaks the TEA paradigm and is generally an
	// antipattern.
	if os.Getenv("EDITOR") != "" {
		commands = append(commands, NewCommandItem(c.com.Styles, "open_external_editor", "Open External Editor", c.shortcut("open_editor", "ctrl+o"), ActionExternalEditor{}))
	}

	// Add Docker MCP command if available and not already enabled.
	if !cfg.IsDockerMCPEnabled() && c.dockerMCPAvailable != nil && *c.dockerMCPAvailable {
		commands = append(commands, NewCommandItem(c.com.Styles, "enable_docker_mcp", "Enable Docker MCP Catalog", "", ActionEnableDockerMCP{}))
	}

	// Add disable Docker MCP command if it's currently enabled
	if cfg.IsDockerMCPEnabled() {
		commands = append(commands, NewCommandItem(c.com.Styles, "disable_docker_mcp", "Disable Docker MCP Catalog", "", ActionDisableDockerMCP{}))
	}

	// Toggle MCP servers for this repository when any are configured.
	if len(cfg.MCP) > 0 {
		commands = append(commands, NewCommandItem(c.com.Styles, "toggle_mcps", "Toggle MCPs", "", ActionOpenDialog{
			DialogID: MCPTogglesID,
		}))
	}

	// Toggle skills for this repository when any are configured.
	if len(cfg.Options.SkillsPaths) > 0 {
		commands = append(commands, NewCommandItem(c.com.Styles, "toggle_skills", "Toggle Skills", "", ActionOpenDialog{
			DialogID: SkillsTogglesID,
		}))
	}

	if c.hasTodos {
		commands = append(commands, NewCommandItem(c.com.Styles, "toggle_pills", "Toggle To-Dos", c.shortcut("toggle_tasks", "ctrl+t"), ActionTogglePills{}))
	}

	commands = append(commands, NewCommandItem(c.com.Styles, "terminals", "Terminals", "", ActionOpenDialog{DialogID: TerminalsID}))

	// Add a command for selecting notification style via picker dialog.
	notificationLabel := "Notification Style"
	commands = append(commands, NewCommandItem(c.com.Styles, "select_notifications", notificationLabel, "", ActionOpenDialog{DialogID: NotificationsID}))
	commands = append(commands, NewCommandItem(c.com.Styles, "select_verbosity", "Verbosity", "", ActionOpenDialog{DialogID: VerbosityID}))

	commands = append(
		commands,
		NewCommandItem(c.com.Styles, "switch_mode", "Switch Mode", c.shortcut("modes", "alt+m"), ActionOpenDialog{DialogID: ModeMenuID}),
		NewCommandItem(c.com.Styles, "toggle_auto", "Toggle Auto Mode", "", ActionToggleAutoMode{}),
		NewCommandItem(c.com.Styles, "toggle_yolo", "Toggle Yolo Mode", "", ActionToggleYoloMode{}),
		NewCommandItem(c.com.Styles, "toggle_sysadmin", "Toggle Sysadmin Mode", "", ActionToggleSysadminMode{}),
		NewCommandItem(c.com.Styles, "toggle_help", "Toggle Help", c.shortcut("help", "ctrl+g"), ActionToggleHelp{}),
		NewCommandItem(c.com.Styles, "init", "Initialize Project", "", ActionInitializeProject{}),
	)

	// Add transparent background toggle. The label follows what is on
	// screen, which the toggle flips.
	transparentLabel := "Disable Background Color"
	if c.transparent {
		transparentLabel = "Enable Background Color"
	}
	commands = append(commands, NewCommandItem(c.com.Styles, "toggle_transparent", transparentLabel, "", ActionToggleTransparentBackground{}))

	commands = append(commands, NewCommandItem(c.com.Styles, "switch_theme", "Themes", "", ActionOpenDialog{ThemeID}))

	// Add mouse support toggle.
	mouseLabel := "Disable Mouse"
	if cfg != nil && cfg.Options != nil && cfg.Options.TUI.Mouse != nil && !*cfg.Options.TUI.Mouse {
		mouseLabel = "Enable Mouse"
	}
	commands = append(commands, NewCommandItem(c.com.Styles, "toggle_mouse", mouseLabel, "", ActionToggleMouseSupport{}))

	// Add Channels command — opens the channels management dialog.
	commands = append(commands, NewCommandItem(c.com.Styles, "channels", "Channels", "", ActionOpenDialog{DialogID: ChannelsID}))

	if c.plugins.known {
		commands = append(commands, c.plugins.listItem(c.com.Styles))
	}

	commands = append(
		commands,
		NewCommandItem(c.com.Styles, "quit", "Quit", c.shortcut("quit", "ctrl+c"), tea.QuitMsg{}).WithAliases("exit"),
	)

	return commands
}

// SetCustomCommands sets the custom commands and refreshes the view if user commands are currently displayed.
func (c *Commands) SetCustomCommands(customCommands []commands.CustomCommand) {
	c.customCommands = customCommands
	c.syncTabKeys()
	if c.selected == UserCommands {
		c.setCommandItems(c.selected)
	}
}

// SetMCPPrompts sets the MCP prompts and refreshes the view if MCP prompts are currently displayed.
func (c *Commands) SetMCPPrompts(mcpPrompts []commands.MCPPrompt) {
	c.mcpPrompts = mcpPrompts
	c.syncTabKeys()
	if c.selected == MCPPrompts {
		c.setCommandItems(c.selected)
	}
}

// StartLoading implements [LoadingDialog].
func (c *Commands) StartLoading() tea.Cmd {
	if c.loading {
		return nil
	}
	c.loading = true
	return c.spinner.Tick
}

// StopLoading implements [LoadingDialog].
func (c *Commands) StopLoading() {
	c.loading = false
}

// compactArguments describes what the compact dialog collects before it
// compacts. It is a package-level function because defaultCommands shadows the
// commands package with its own local slice of items.
// SetHasCheckpoint records whether the current session has a checkpoint to
// undo. The palette is built before any command runs, so the entry appears only
// when there is something behind it to restore.
// SetPendingPreview shows or hides the accept and discard entries. Passing nil
// means nothing is staged, which is the normal state and the safe default.
func (c *Commands) SetPendingPreview(preview *compaction.Preview) {
	c.pendingPreview = preview
}

func (c *Commands) SetHasCheckpoint(has bool) {
	c.hasCheckpoint = has
}

func compactArguments() []commands.Argument {
	return []commands.Argument{{
		ID:          CompactInstructionsArg,
		Title:       "Instructions",
		Description: `e.g. "focus on the failing tests"`,
	}}
}
