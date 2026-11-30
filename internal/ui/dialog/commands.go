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
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/permission"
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

	// commandsDialogMaxHeight lets the grouped palette show several
	// sections at once instead of scrolling past one or two. It still
	// clamps to the terminal, like every other dialog.
	commandsDialogMaxHeight = 30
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
	// permMode is the live permission mode, so the permissive modes can
	// show their current state instead of a verb guessing at it.
	permMode permission.PermissionMode
	selected CommandType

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

	// breadcrumb is the trail of dialogs opened to reach this
	// one, shown ahead of the title. Empty at the bottom of the stack.
	breadcrumb string
}

var _ Dialog = (*Commands)(nil)

// NewCommands creates a new commands dialog. transparent is whether the
// background color is currently off on screen; permMode is the live
// permission mode.
func NewCommands(com *common.Common, sessionID string, permMode permission.PermissionMode, hasSession, hasTodos, hasQueue, transparent bool, customCommands []commands.CustomCommand, mcpPrompts []commands.MCPPrompt) (*Commands, error) {
	c := &Commands{
		com:            com,
		selected:       SystemCommands,
		sessionID:      sessionID,
		permMode:       permMode,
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
			c.skipToCommand(-1)
			c.list.ScrollToSelected()
		case key.Matches(msg, c.keyMap.Next):
			c.list.Focus()
			if c.list.IsSelectedLast() {
				c.list.SelectFirst()
			} else {
				c.list.SelectNext()
			}
			c.skipToCommand(1)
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
				c.skipToCommand(1)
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

// skipToCommand moves the selection off group labels and spacers, which
// are rows the user cannot act on. dir is +1 forward, -1 backward; the
// walk is bounded by the list length so a list with no commands cannot
// spin.
func (c *Commands) skipToCommand(dir int) {
	for range c.list.Len() {
		if _, ok := c.list.SelectedItem().(*CommandItem); ok {
			return
		}
		if dir > 0 && c.list.SelectNext() {
			continue
		}
		if dir < 0 && c.list.SelectPrev() {
			continue
		}
		// Dead end in this direction: turn around before giving up, so
		// navigation never rests on a label or the trailing spacer.
		if dir > 0 && c.list.SelectPrev() {
			continue
		}
		if dir < 0 && c.list.SelectNext() {
			continue
		}
		return
	}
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
// SetBreadcrumb implements [BreadcrumbSink]. The overlay sets the trail
// before each draw; an empty trail means this dialog is the bottom of
// the stack.
func (c *Commands) SetBreadcrumb(trail string) {
	c.breadcrumb = trail
}

// DialogTitle implements [TitledDialog].
func (c *Commands) DialogTitle() string { return "Commands" }

func (c *Commands) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := c.com.Styles
	if area.Dx() != c.windowWidth && c.selected == SystemCommands {
		c.windowWidth = area.Dx()
		// Some items depend on the window width (e.g. toggle sidebar).
		c.rebuildCommandItems()
	}

	f := newPickerFrame(t, area, defaultDialogMaxWidth, commandsDialogMaxHeight, &c.input, &c.help, c)
	f.Breadcrumb = c.breadcrumb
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
		commandItems = flattenCommandGroups(c.systemCommandGroups())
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
	c.skipToCommand(1)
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

// systemCommandGroups returns the system commands as labeled groups, so
// the palette reads as an instrument panel: session actions, view chrome,
// agent behavior, project actions. Every toggle carries its current state
// (on/off) instead of a verb guessing at it; rows that open another
// dialog carry a "›".
func (c *Commands) systemCommandGroups() []commandGroup {
	t := c.com.Styles
	cfg := c.com.Config()

	group := func(title string) commandGroup {
		return commandGroup{title: title, t: t}
	}

	session := group(commandGroupSession)
	session.add(NewCommandItem(t, "new_session", "New session", "ctrl+n", ActionNewSession{}).WithAliases("clear"))
	session.add(NewCommandItem(t, "switch_session", "Sessions", "ctrl+s", ActionOpenDialog{SessionsID}))
	// Only show the compact command if there's an active session. Opening
	// the commands palette and typing /compact selects this item.
	if c.hasSession {
		session.add(NewCommandItem(
			t, "summarize", "Compact session", "", ActionSummarize{SessionID: c.sessionID},
		).WithAliases("compact", "summarize"))
	}
	session.add(NewCommandItem(t, "quit", "Quit", "ctrl+c", tea.QuitMsg{}).WithAliases("exit"))

	view := group(commandGroupView)
	view.add(NewCommandItem(t, "toggle_help", "Help", "ctrl+g", ActionToggleHelp{}))
	// Only show the compact command if window width is larger than compact breakpoint (120)
	if c.windowWidth >= sidebarCompactModeBreakpoint && c.hasSession {
		view.add(NewCommandItem(t, "toggle_sidebar", "Sidebar", "ctrl+b", ActionToggleCompactMode{}))
	}
	view.add(NewCommandItem(t, "switch_theme", "Themes", "", ActionOpenDialog{ThemeID}).WithDrill())
	view.add(NewCommandItem(t, "select_notifications", "Notifications", "", ActionOpenDialog{DialogID: NotificationsID}).WithDrill())
	// The background color toggle follows what is on screen, which the
	// command flips: the value column states the current one.
	if c.transparent {
		view.add(NewCommandItem(t, "toggle_transparent", "Background color", "", ActionToggleTransparentBackground{}).WithValue("off", false))
	} else {
		view.add(NewCommandItem(t, "toggle_transparent", "Background color", "", ActionToggleTransparentBackground{}).WithValue("on", false))
	}
	// Mouse support is on unless the config turned it off.
	mouseOn := cfg == nil || cfg.Options == nil || cfg.Options.TUI.Mouse == nil || *cfg.Options.TUI.Mouse
	mouseValue := "off"
	if mouseOn {
		mouseValue = "on"
	}
	view.add(NewCommandItem(t, "toggle_mouse", "Mouse", "", ActionToggleMouseSupport{}).WithValue(mouseValue, false))

	agent := group(commandGroupAgent)
	agent.add(NewCommandItem(t, "switch_model", "Switch model", "ctrl+l", ActionOpenDialog{ModelsID}))
	if c.hasSession {
		cfgPrime := c.com.Config()
		agentCfg := cfgPrime.Agents[config.AgentCoder]
		model := cfgPrime.GetModelByType(agentCfg.Model)
		if model != nil && model.Capabilities.Vision {
			agent.add(NewCommandItem(t, "file_picker", "File picker", "ctrl+f", ActionOpenDialog{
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
		agent.add(NewCommandItem(t, "open_external_editor", "External editor", "ctrl+o", ActionExternalEditor{}))
	}

	// Reasoning controls depend on the selected model's capabilities.
	if c.hasSession {
		agentCfg := cfg.Agents[config.AgentCoder]
		providerCfg := cfg.GetProviderForModel(agentCfg.Model)
		model := cfg.GetModelByType(agentCfg.Model)
		if providerCfg != nil && model != nil && model.CanReason() {
			selectedModel := cfg.Models[agentCfg.Model]
			effortLevels := model.ReasoningEffortLevels()

			// Anthropic models: thinking toggle, stated as its current value.
			if len(effortLevels) == 0 {
				thinkValue := "off"
				if selectedModel.Think {
					thinkValue = "on"
				}
				agent.add(NewCommandItem(t, "toggle_thinking", "Thinking mode", "", ActionToggleThinking{}).WithValue(thinkValue, false))
			}

			// OpenAI models: reasoning effort dialog.
			if len(effortLevels) > 0 {
				agent.add(NewCommandItem(t, "select_reasoning_effort", "Reasoning effort", "", ActionOpenDialog{
					DialogID: ReasoningID,
				}).WithDrill())
			}
		}
	}

	// The permissive modes lead with their state: "on" reads in the
	// warning color, and the home screen carries the matching marker.
	yoloValue, sysadminValue := "off", "off"
	if c.permMode == permission.PermissionModeYolo {
		yoloValue = "on"
	}
	if c.permMode == permission.PermissionModeSysadmin {
		sysadminValue = "on"
	}
	agent.add(NewCommandItem(t, "toggle_yolo", "Yolo mode", "", ActionToggleYoloMode{}).WithValue(yoloValue, yoloValue == "on"))
	agent.add(NewCommandItem(t, "toggle_sysadmin", "Sysadmin mode", "", ActionToggleSysadminMode{}).WithValue(sysadminValue, sysadminValue == "on"))

	if c.hasTodos || c.hasQueue {
		var label string
		switch {
		case c.hasTodos && c.hasQueue:
			label = "To-dos/queue"
		case c.hasQueue:
			label = "Queue"
		default:
			label = "To-dos"
		}
		agent.add(NewCommandItem(t, "toggle_pills", label, "ctrl+t", ActionTogglePills{}))
	}

	project := group(commandGroupProject)
	project.add(NewCommandItem(t, "init", "Initialize project", "", ActionInitializeProject{}))
	project.add(NewCommandItem(t, "worktrees", "Worktrees", "", ActionOpenDialog{WorktreesID}).WithAliases("worktree").WithDrill())
	if len(cfg.MCP) > 0 {
		project.add(NewCommandItem(t, "toggle_mcps", "MCPs", "", ActionOpenDialog{
			DialogID: MCPTogglesID,
		}).WithDrill())
	}
	if len(cfg.Options.SkillsPaths) > 0 {
		project.add(NewCommandItem(t, "toggle_skills", "Skills", "", ActionOpenDialog{
			DialogID: SkillsTogglesID,
		}).WithDrill())
	}
	project.add(NewCommandItem(t, "channels", "Channels", "", ActionOpenDialog{DialogID: ChannelsID}).WithDrill())
	// Docker MCP catalog is one row whose value states whether it is on;
	// Enter runs the enabling or disabling half.
	if cfg.IsDockerMCPEnabled() {
		project.add(NewCommandItem(t, "disable_docker_mcp", "Docker MCP catalog", "", ActionDisableDockerMCP{}).WithValue("on", false))
	} else if c.dockerMCPAvailable != nil && *c.dockerMCPAvailable {
		project.add(NewCommandItem(t, "enable_docker_mcp", "Docker MCP catalog", "", ActionEnableDockerMCP{}).WithValue("off", false))
	}

	return []commandGroup{session, view, agent, project}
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
