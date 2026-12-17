package dialog

import (
	"os"
	"strings"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/config"
	k "github.com/charmbracelet/crush/internal/keybinds"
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
	hasQueue   bool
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

	help  help.Model
	input textinput.Model
	list  *list.FilterableList

	windowWidth int

	customCommands []commands.CustomCommand
	mcpPrompts     []commands.MCPPrompt

	dockerMCPAvailable     *bool
	dockerMCPCheckInFlight bool
}

var _ Dialog = (*Commands)(nil)

// NewCommands creates a new commands dialog. transparent is whether the
// background color is currently off on screen.
func NewCommands(com *common.Common, sessionID string, hasSession, hasTodos, hasQueue, transparent bool, customCommands []commands.CustomCommand, mcpPrompts []commands.MCPPrompt) (*Commands, error) {
	c := &Commands{
		com:            com,
		selected:       SystemCommands,
		sessionID:      sessionID,
		hasSession:     hasSession,
		hasTodos:       hasTodos,
		hasQueue:       hasQueue,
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

	c.keyMap.Select = commandsAcceptKey.Binding("confirm")
	c.keyMap.UpDown = k.Join("choose", commandsPreviousKey, commandsNextKey)
	c.keyMap.Next = commandsNextKey.Binding("next item")
	c.keyMap.Previous = commandsPreviousKey.Binding("previous item")
	c.keyMap.Tab = commandsNextTabKey.Binding("switch selection")
	c.keyMap.ShiftTab = commandsPrevTabKey.Binding("switch selection prev")
	c.keyMap.Close = commandsCloseKey.Binding("exit")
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
					return item.Action()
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
				c.list.SetFilter(value)
				c.list.ScrollToTop()
				c.list.SetSelected(0)
			}
			return ActionCmd{cmd}
		}
	}
	return nil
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

// commandsRadioView generates the command type selector radio buttons.
func commandsRadioView(sty *styles.Styles, selected CommandType, hasUserCmds bool, hasMCPPrompts bool) string {
	if !hasUserCmds && !hasMCPPrompts {
		return ""
	}

	selectedFn := func(t CommandType) string {
		if t == selected {
			return sty.Radio.On.Padding(0, 1).Render() + sty.Radio.Label.Render(t.String())
		}
		return sty.Radio.Off.Padding(0, 1).Render() + sty.Radio.Label.Render(t.String())
	}

	parts := []string{
		selectedFn(SystemCommands),
	}

	if hasUserCmds {
		parts = append(parts, selectedFn(UserCommands))
	}
	if hasMCPPrompts {
		parts = append(parts, selectedFn(MCPPrompts))
	}

	return strings.Join(parts, " ")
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
	f.TitleInfo = commandsRadioView(t, c.selected, len(c.customCommands) > 0, len(c.mcpPrompts) > 0)
	if c.loading {
		f.Help = t.Dialog.HelpView.Width(f.innerWidth).Render(c.spinner.View() + " Generating Prompt...")
	}
	f.addInput()
	f.addList(c.list, len(c.list.FilteredItems()) == 0, emptyNoMatches, func(listWidth int) {
		applyInfoColumnVisibility(c.list.FilteredItems(), listWidth, commandInfoMaxPercent)
	})
	view := f.Render()

	cur := c.Cursor()
	DrawCenterCursor(scr, area, view, cur)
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
		for _, cmd := range c.defaultCommands() {
			commandItems = append(commandItems, cmd)
		}
	case UserCommands:
		for _, cmd := range c.customCommands {
			var action Action
			if cmd.Skill != nil {
				action = ActionAttachSkill{ID: cmd.Skill.SkillFilePath, Name: cmd.Skill.Name}
			} else {
				action = ActionRunCustomCommand{
					Content:   cmd.Content,
					Arguments: cmd.Arguments,
					Skill:     cmd.Skill,
				}
			}
			item := NewCommandItem(c.com.Styles, "custom_"+cmd.ID, cmd.Name, "", action)
			if cmd.Skill != nil {
				item = item.WithDescription(cmd.Skill.Description)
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
		c.list.SetFilter(filter)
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

var (
	commandsAcceptKey   = k.Keybind("commands.accept", "enter", "ctrl+y")
	commandsNextKey     = k.Keybind("commands.next", "down", "ctrl+n")
	commandsPreviousKey = k.Keybind("commands.previous", "up", "ctrl+p")
	commandsNextTabKey  = k.Keybind("commands.next_option", "tab")
	commandsPrevTabKey  = k.Keybind("commands.prev_option", "shift+tab")
	commandsCloseKey    = k.Keybind("commands.close", "esc", "alt+esc")
)

// Keybinds the main model matches, declared here because the command list
// shows them next to the commands they share an action with.
var (
	NewSessionKey    = k.Keybind("chat.new_session", "ctrl+n")
	SessionsKey      = k.Keybind("global.sessions", "ctrl+s")
	ModelsKey        = k.Keybind("global.models", "ctrl+l", "ctrl+m")
	ToggleSidebarKey = k.Keybind("chat.toggle_sidebar", "ctrl+b")
	AddAttachmentKey = k.Keybind("editor.add_attachment", "ctrl+f")
	OpenEditorKey    = k.Keybind("editor.open_editor", "ctrl+o")
	TogglePillsKey   = k.Keybind("chat.toggle_tasks", "ctrl+t", "ctrl+space")
	ModeMenuKey      = k.Keybind("global.mode_menu", "alt+m")
	ToggleYoloKey    = k.Keybind("global.toggle_yolo", "ctrl+y")
	HelpKey          = k.Keybind("global.help", "ctrl+g")
	QuitKey          = k.Keybind("global.quit", "ctrl+c")
)

// defaultCommands returns the list of default system commands.
func (c *Commands) defaultCommands() []*CommandItem {
	commands := []*CommandItem{
		NewCommandItem(c.com.Styles, "new_session", "New Session", NewSessionKey.Help(), ActionNewSession{}).WithAliases("clear"),
		NewCommandItem(c.com.Styles, "switch_session", "Sessions", SessionsKey.Help(), ActionOpenDialog{SessionsID}),
		NewCommandItem(c.com.Styles, "switch_model", "Switch Model", ModelsKey.Help(), ActionOpenDialog{ModelsID}),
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
		commands = append(commands, NewCommandItem(c.com.Styles, "toggle_sidebar", "Toggle Sidebar", ToggleSidebarKey.Help(), ActionToggleCompactMode{}))
	}
	if c.hasSession {
		cfgPrime := c.com.Config()
		agentCfg := cfgPrime.Agents[config.AgentCoder]
		model := cfgPrime.GetModelByType(agentCfg.Model)
		if model != nil && model.Capabilities.Vision {
			commands = append(commands, NewCommandItem(c.com.Styles, "file_picker", "Open File Picker", AddAttachmentKey.Help(), ActionOpenDialog{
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
		commands = append(commands, NewCommandItem(c.com.Styles, "open_external_editor", "Open External Editor", OpenEditorKey.Help(), ActionExternalEditor{}))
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

	if c.hasTodos || c.hasQueue {
		var label string
		switch {
		case c.hasTodos && c.hasQueue:
			label = "Toggle To-Dos/Queue"
		case c.hasQueue:
			label = "Toggle Queue"
		default:
			label = "Toggle To-Dos"
		}
		commands = append(commands, NewCommandItem(c.com.Styles, "toggle_pills", label, TogglePillsKey.Help(), ActionTogglePills{}))
	}

	commands = append(commands, NewCommandItem(c.com.Styles, "terminals", "Terminals", "", ActionOpenDialog{DialogID: TerminalsID}))

	// Add a command for selecting notification style via picker dialog.
	notificationLabel := "Notification Style"
	commands = append(commands, NewCommandItem(c.com.Styles, "select_notifications", notificationLabel, "", ActionOpenDialog{DialogID: NotificationsID}))

	commands = append(
		commands,
		NewCommandItem(c.com.Styles, "switch_mode", "Switch Mode", ModeMenuKey.Help(), ActionOpenDialog{DialogID: ModeMenuID}),
		NewCommandItem(c.com.Styles, "toggle_yolo", "Toggle Yolo Mode", ToggleYoloKey.Help(), ActionToggleYoloMode{}),
		NewCommandItem(c.com.Styles, "toggle_sysadmin", "Toggle Sysadmin Mode", "", ActionToggleSysadminMode{}),
		NewCommandItem(c.com.Styles, "toggle_help", "Toggle Help", HelpKey.Help(), ActionToggleHelp{}),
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

	commands = append(
		commands,
		NewCommandItem(c.com.Styles, "quit", "Quit", QuitKey.Help(), tea.QuitMsg{}).WithAliases("exit"),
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
