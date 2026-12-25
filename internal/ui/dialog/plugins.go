package dialog

import (
	"cmp"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/plugins"
	"github.com/charmbracelet/crush/internal/stringext"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// PluginsID is the identifier for the list of Lua plugins.
const PluginsID = "plugins"

const (
	pluginsMaxWidth = 88
	// maxReasonRows is how much of why a plugin did not load is shown, which
	// is all of it for any but the oddest.
	maxReasonRows = 8
)

type (
	// ActionRunLuaCommand runs a command of a Lua plugin.
	ActionRunLuaCommand struct {
		Command lua.Command
		// Text is what was typed after the command's name.
		Text string
		// Typed means that it was typed as a whole rather than picked.
		Typed bool
		// Args are the values of its arguments, nil until they are known.
		Args map[string]string
	}

	// ActionEditPlugin opens a plugin's file in the user's editor.
	ActionEditPlugin struct {
		File string
		Line int // 0 for no line in particular
	}
	// ActionTogglePlugin turns a plugin off, or on again.
	ActionTogglePlugin struct {
		Name string
		On   bool
	}
	// ActionReloadPlugins loads all plugins again.
	ActionReloadPlugins struct{}
)

// Plugins lists the Lua plugins: which run, which failed and why, and what
// they add. They can be turned off, edited and reloaded from here.
type Plugins struct {
	toggleWindow
	com     *common.Common
	plugins []lua.Info
	// loading is set while plugins are loaded, which ends with SetLoaded.
	loading bool
	pointer pickerPointer
	rows    rowWindow
	help    help.Model
	keyMap  struct {
		UpDown,
		Up,
		Down,
		Toggle,
		Reload,
		Edit,
		Close key.Binding
	}
}

var (
	_ Dialog      = (*Plugins)(nil)
	_ HoverDialog = (*Plugins)(nil)
)

// NewPlugins creates the list of plugins. The first one that failed is
// selected, if any.
func NewPlugins(com *common.Common, infos []lua.Info) *Plugins {
	d := &Plugins{com: com, toggleWindow: toggleWindow{maxRows: maxVisibleToggleRows}}
	d.rows = rowWindow{top: &d.offset, selected: &d.cursor}
	d.help = help.New()
	d.help.Styles = com.Styles.DialogHelpStyles()
	d.keyMap.UpDown = upDownKey("choose")
	d.keyMap.Up = key.NewBinding(key.WithKeys("up", "k", "ctrl+p"))
	d.keyMap.Down = key.NewBinding(key.WithKeys("down", "j", "ctrl+n"))
	d.keyMap.Toggle = key.NewBinding(key.WithKeys("enter", "space"))
	d.keyMap.Reload = key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "reload all"))
	d.keyMap.Edit = key.NewBinding(key.WithKeys("e"), key.WithHelp("e", "edit"))
	d.keyMap.Close = CloseKey
	d.SetPlugins(infos)
	d.cursor = max(0, slices.IndexFunc(infos, func(info lua.Info) bool { return info.Err != nil }))
	d.offset = toggleVisibleOffset(d.cursor, 0, len(infos), d.maxRows)
	return d
}

// ID implements Dialog.
func (d *Plugins) ID() string { return PluginsID }

// RefreshStyles implements [StyleRefresher].
func (d *Plugins) RefreshStyles() { d.help.Styles = d.com.Styles.DialogHelpStyles() }

// SetPlugins replaces what is listed.
func (d *Plugins) SetPlugins(infos []lua.Info) {
	d.plugins = infos
	d.cursor = max(0, min(d.cursor, len(infos)-1))
	d.syncKeys()
}

// SetLoaded says that what the user asked for is done.
func (d *Plugins) SetLoaded(infos []lua.Info) {
	d.loading = false
	d.SetPlugins(infos)
}

func (d *Plugins) selected() (lua.Info, bool) {
	if d.cursor < 0 || d.cursor >= len(d.plugins) {
		return lua.Info{}, false
	}
	return d.plugins[d.cursor], true
}

func (d *Plugins) syncKeys() {
	info, ok := d.selected()
	label := "turn off"
	if info.Disabled {
		label = "turn on"
	}
	d.keyMap.Toggle.SetHelp("enter", label)
	for _, b := range []*key.Binding{&d.keyMap.UpDown, &d.keyMap.Toggle, &d.keyMap.Edit} {
		b.SetEnabled(ok)
	}
}

// HandleMsg implements Dialog.
func (d *Plugins) HandleMsg(msg tea.Msg) Action {
	switch msg := msg.(type) {
	case tea.MouseClickMsg, tea.MouseMotionMsg, tea.MouseReleaseMsg, common.CoalescedWheelMsg:
		press, ok := d.pointer.update(d.rows, msg)
		d.syncKeys()
		if ok {
			return d.HandleMsg(press)
		}
		return nil
	}
	press, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil
	}
	info, _ := d.selected()
	switch {
	case key.Matches(press, d.keyMap.Close):
		return ActionClose{}
	case key.Matches(press, d.keyMap.Up):
		d.cursorUp(len(d.plugins))
	case key.Matches(press, d.keyMap.Down):
		d.cursorDown(len(d.plugins))
	case key.Matches(press, d.keyMap.Edit):
		return ActionEditPlugin{File: info.File, Line: errorLine(info)}
	case d.loading:
	case key.Matches(press, d.keyMap.Toggle):
		d.loading = true
		return ActionTogglePlugin{Name: info.Name, On: info.Disabled}
	case key.Matches(press, d.keyMap.Reload):
		d.loading = true
		return ActionReloadPlugins{}
	}
	d.syncKeys()
	return nil
}

// Hover implements [HoverDialog].
func (d *Plugins) Hover(x, y int) bool { return d.pointer.hover(d.rows, x, y) }

// errorPosition finds the line in what an error says after the name of a file.
var errorPosition = regexp.MustCompile(`^:(\d+)`)

// errorLine returns the line of the plugin's file that its error is about, or
// 0.
func errorLine(info lua.Info) int {
	if info.Err == nil {
		return 0
	}
	rest, ok := strings.CutPrefix(info.Err.Error(), filepath.Base(info.File))
	position := errorPosition.FindStringSubmatch(rest)
	if !ok || position == nil {
		return 0
	}
	line, err := strconv.Atoi(position[1])
	if err != nil {
		return 0
	}
	return line
}

// Draw implements Dialog.
func (d *Plugins) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := d.com.Styles
	width := max(0, min(pluginsMaxWidth, area.Dx()-t.Dialog.View.GetHorizontalBorderSize()))
	reasonRows := maxReasonRows
	render := func() string {
		innerWidth := width - t.Dialog.View.GetHorizontalFrameSize()
		rc := NewRenderContext(t, width)
		rc.Title = "Plugins"
		if d.loading {
			rc.TitleInfo = t.Dialog.SecondaryText.Render("Loading…")
		}
		if len(d.plugins) == 0 {
			d.rows.count, d.rows.width, d.rows.height = 0, 0, 0
			rc.AddPart(d.emptyView(innerWidth))
		} else {
			rc.AddPart(d.listView(innerWidth))
			rc.AddPart(d.detailView(innerWidth, reasonRows))
		}
		rc.Help = renderDialogHelp(t, &d.help, d, innerWidth)
		return rc.Render()
	}
	view := d.fit(len(d.plugins), area.Dy(), !d.pointer.scrolled, render)
	for reasonRows > 1 && lipgloss.Height(view) > area.Dy() {
		reasonRows--
		view = render()
	}
	DrawCenter(scr, area, view)
	d.pointer.placeToggles(t, d.rows, area, view)
	d.pointer.paint(scr, t, d.rows)
	return nil
}

func (d *Plugins) emptyView(width int) string {
	style := d.com.Styles.Dialog.SecondaryText
	text := "There are none yet. A plugin is a Lua file in " +
		fsext.PrettyPath(plugins.GlobalRoot(config.GlobalConfig())) + ", or in .crush/plugins for this project."
	return "\n" + style.Render(ansi.Wrap(text, max(1, width-style.GetHorizontalFrameSize()), "")) + "\n"
}

// listView renders a row for each plugin in view: its name, and how it is
// doing.
func (d *Plugins) listView(width int) string {
	t := d.com.Styles
	first, visible := d.span(len(d.plugins))
	rowWidth := max(0, width-2)
	d.rows.count, d.rows.width, d.rows.height = len(d.plugins), rowWidth+2, visible
	if len(d.plugins) > visible {
		rowWidth = max(0, rowWidth-scrollbarColumnWidth)
		// The space before the bar counts with the row.
		d.rows.width = rowWidth + 3
	}
	rows := make([]string, 0, visible)
	for i, info := range d.plugins[first : first+visible] {
		mark, status, style := t.Resource.OnlineIcon, cmp.Or(info.Summary(), "on"), t.Dialog.SecondaryText.UnsetPadding()
		switch {
		case info.Err != nil:
			mark, status, style = t.Resource.ErrorIcon, "did not load", t.Resource.ErrorIcon.UnsetString()
		case info.Disabled:
			mark, status = t.Resource.DisabledIcon, "off"
		}
		name, status := fitToggleRow(info.Name, status, rowWidth)
		gap := strings.Repeat(" ", max(1, rowWidth-2-lipgloss.Width(name)-lipgloss.Width(status)))
		if first+i == d.cursor {
			// Styled parts would end the background of the selection.
			rows = append(rows, t.Dialog.SelectedItem.Render(mark.Value()+" "+name+gap+status))
			continue
		}
		row := mark.Render() + " " + t.Dialog.NormalItem.UnsetPadding().Render(name) + gap + style.Render(status)
		rows = append(rows, lipgloss.NewStyle().Padding(0, 1).Render(row))
	}
	return joinToggleRows(t, &d.pointer.bar, rows, len(d.plugins), visible, first)
}

// detailView says where the selected plugin comes from, and why it did not
// load if so, the latter in at most reasonRows.
func (d *Plugins) detailView(width, reasonRows int) string {
	t := d.com.Styles
	info, _ := d.selected()
	dim, plain := t.Dialog.SecondaryText, t.Dialog.NormalItem
	textWidth := max(1, width-dim.GetHorizontalFrameSize())
	origin, path := pluginOrigin(info.File, d.com.Workspace.WorkingDir())
	if origin != "" {
		origin += " · "
	}
	if over := ansi.StringWidth(origin+path) - textWidth; over > 0 {
		// The end of a path says more than its beginning.
		path = ansi.TruncateLeft(path, over+1, "…")
	}
	parts := []string{dim.Render(ansi.Truncate(origin+path, textWidth, "…"))}
	if info.Err != nil {
		reason := ansi.Wrap(stringext.Printable(ansi.Strip(info.Err.Error())), textWidth, "")
		parts = append(parts, plain.Render(clampDialogLines(reason, reasonRows)))
	}
	return strings.Join(parts, "\n") + "\n"
}

// pluginOrigin says where a plugin was put, and its path in short.
func pluginOrigin(file, workingDir string) (origin, path string) {
	path = fsext.PrettyPathIn(file, workingDir)
	root := plugins.GlobalRoot(config.GlobalConfig())
	if rel, err := filepath.Rel(root, file); err == nil && filepath.IsLocal(rel) {
		origin = "global"
		path = fsext.PrettyPath(file)
	} else if i := strings.LastIndex(filepath.ToSlash(file), "/"+plugins.ProjectConfigDirName+"/"+plugins.PluginDirName+"/"); i >= 0 {
		origin = "project"
		root = file[:i+len(plugins.ProjectConfigDirName+plugins.PluginDirName)+2]
	}
	// Plugins from GitHub are in a folder named after the repository.
	if rel, err := filepath.Rel(root, file); err == nil && origin != "" {
		dir, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
		if author, repo, ok := strings.Cut(dir, plugins.DirSeparator); ok {
			origin += ", from github.com/" + author + "/" + repo
		}
	}
	return origin, path
}

// ShortHelp implements [help.KeyMap].
func (d *Plugins) ShortHelp() []key.Binding {
	return dialogHelp(d.keyMap.Toggle, d.keyMap.Close, d.keyMap.UpDown, d.keyMap.Edit, d.keyMap.Reload)
}

// FullHelp implements [help.KeyMap].
func (d *Plugins) FullHelp() [][]key.Binding { return [][]key.Binding{d.ShortHelp()} }

// pluginEntries are what the Lua plugins add to the command palette.
type pluginEntries struct {
	known    bool // there is a list of plugins to open
	failed   int
	commands []lua.Command
	keys     map[string]string // see Commands.SetPlugins
}

// SetPlugins adds the commands of the Lua plugins and a way to the list of
// plugins. keys has the key of each action, by its name in [lua.KeyActions],
// that no longer has its default ones.
func (c *Commands) SetPlugins(commands []lua.Command, infos []lua.Info, keys map[string]string) {
	c.plugins = pluginEntries{known: true, commands: commands, keys: keys}
	for _, info := range infos {
		if info.Err != nil {
			c.plugins.failed++
		}
	}
	if c.selected == SystemCommands {
		c.rebuildCommandItems()
	}
}

// shortcut returns the key of an action, which is key unless plugins changed
// it.
func (c *Commands) shortcut(action, key string) string {
	if changed, ok := c.plugins.keys[action]; ok {
		return changed
	}
	return key
}

// listItem is the entry that opens the list of plugins.
func (e pluginEntries) listItem(t *styles.Styles) *CommandItem {
	item := NewCommandItem(t, PluginsID, "Plugins", "", ActionOpenDialog{DialogID: PluginsID}).WithAliases("lua", "reload")
	if e.failed > 0 {
		item.plugin = fmt.Sprintf("%d failed", e.failed)
	}
	return item
}

func (e pluginEntries) items(t *styles.Styles) []*CommandItem {
	var items []*CommandItem
	for _, command := range e.commands {
		item := NewCommandItem(t, "plugin_"+command.Name, command.Name, command.Key, ActionRunLuaCommand{Command: command})
		item.note, item.plugin = command.Description, command.Plugin
		items = append(items, item)
	}
	return items
}

// filterFor returns what to look for when the user typed value. After the name
// of a plugin's command come its arguments. The slash that also opens the
// palette may be in front.
func (c *Commands) filterFor(value string) string {
	if c.selected != SystemCommands {
		return value
	}
	name, _ := lua.CutCommand(value)
	if slices.ContainsFunc(c.plugins.commands, func(c lua.Command) bool { return c.Name == name }) {
		return name
	}
	return strings.TrimPrefix(value, "/")
}

// bestMatch returns the index of the item to select when the user typed value:
// a plugin's command that is called exactly that, or else the first.
func (c *Commands) bestMatch(value string) int {
	name, _ := lua.CutCommand(value)
	return max(0, slices.IndexFunc(c.list.FilteredItems(), func(item list.Item) bool {
		command, ok := item.(*CommandItem)
		return ok && command.id == "plugin_"+name
	}))
}

// withTypedArgs gives the command of a plugin what was typed after its name.
func withTypedArgs(action Action, value string) Action {
	if run, ok := action.(ActionRunLuaCommand); ok {
		if name, rest := lua.CutCommand(value); name == run.Command.Name {
			run.Text = rest
			return run
		}
	}
	return action
}

// renderPlugin renders the row of something plugins add: the title, a note in
// a dimmer color, and the shortcut or else where it comes from.
func (c *CommandItem) renderPlugin(shortcut string, width int) string {
	st := defaultListItemStyles(c.t)
	title := c.title
	if c.note != "" {
		color := st.InfoTextBlurred.GetForeground()
		if c.focused {
			color = st.InfoTextFocused.GetForeground()
		}
		// Changing nothing but the foreground keeps the row's background.
		title += "  " + ansi.NewStyle().ForegroundColor(color).String() + c.note + ansi.NewStyle().ForegroundColor(nil).String()
	}
	// The matches within the note are not marked.
	match := c.m
	match.MatchedIndexes = slices.DeleteFunc(slices.Clone(match.MatchedIndexes), func(i int) bool { return i >= len(c.title) })
	info := cmp.Or(shortcut, ansi.Truncate(c.plugin, max(0, width*commandInfoMaxPercent/100-2), "…"))
	return renderItem(st, title, info, c.focused, width, &c.cache, &match)
}
