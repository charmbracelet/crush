package model

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/home"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/editor"
)

// pluginCommands is what the UI knows about the commands and keys of the Lua
// plugins. It is a copy that only changes when a message says so: while the
// plugins are being reloaded, nothing disappears that comes back at once.
type pluginCommands struct {
	commands  []lua.Command
	shortcuts []lua.Shortcut
	bindings  map[string][]string

	// sequence is the first part of a shortcut of several keys, pressed at
	// sequenceAt.
	sequence   string
	sequenceAt time.Time
}

const (
	// sequenceTimeout is how long the UI waits for the rest of a shortcut.
	sequenceTimeout = 5 * time.Second
	// sequenceHintKey is what the status bar has the hint for it under.
	sequenceHintKey = "plugin-key-sequence"
)

// syncPluginCommands picks up which commands and keys plugins have.
func (m *UI) syncPluginCommands() { m.plugins().Steady(m.readPluginCommands) }

func (m *UI) readPluginCommands() {
	p := &m.pluginCommands
	if m.plugins() == nil {
		return
	}
	commands, shortcuts, bindings := m.plugins().Commands(), m.plugins().Shortcuts(), m.plugins().Bindings()
	commandsChanged := !reflect.DeepEqual(commands, p.commands)
	keysChanged := !reflect.DeepEqual(shortcuts, p.shortcuts) || !reflect.DeepEqual(bindings, p.bindings)
	p.commands, p.shortcuts, p.bindings = commands, shortcuts, bindings
	if keysChanged {
		m.resetKeyMap()
		m.updateLayoutAndSize()
	}
	if palette, ok := m.dialog.Dialog(dialog.CommandsID).(*dialog.Commands); ok && (commandsChanged || keysChanged) {
		m.showPluginCommands(palette)
	}
	if d, ok := m.dialog.Dialog(dialog.PluginsID).(*dialog.Plugins); ok {
		d.SetPlugins(m.plugins().Plugins())
	}
}

// showPluginCommands puts what plugins add into the command palette, and the
// keys they changed.
func (m *UI) showPluginCommands(palette *dialog.Commands) {
	p := &m.pluginCommands
	if m.plugins() == nil {
		return
	}
	palette.SetPlugins(p.commands, m.plugins().Plugins(), m.changedKeys())
}

// resetKeyMap gives the actions their default keys and applies what plugins
// changed about them.
func (m *UI) resetKeyMap() {
	km := DefaultKeyMap()
	allKeys := m.keyenh.SupportsKeyDisambiguation()
	if allKeys {
		km.Models.SetHelp("ctrl+m", "models")
		km.Editor.Newline.SetHelp("shift+enter", "newline")
	}
	km.applyPlugins(m.pluginCommands.bindings, m.pluginCommands.shortcuts, allKeys)
	m.keyMap = km
	m.attachments.SetKeymap(attachmentsKeymap(km))
	m.textarea.KeyMap.SelectAll = km.Editor.SelectAll

	keys := make(map[string][]string)
	for name, b := range m.keyMap.actions() {
		keys[name] = slices.Clone(b.Keys())
	}
	m.plugins().SetKeys(keys)
}

// changedKeys returns the key of each action whose keys plugins changed, ""
// for one that has none left.
func (m *UI) changedKeys() map[string]string {
	defaults := DefaultKeyMap()
	before := defaults.actions()
	changed := make(map[string]string)
	for name, b := range m.keyMap.actions() {
		if keys := b.Keys(); !slices.Equal(keys, before[name].Keys()) {
			changed[name] = strings.Join(keys[:min(1, len(keys))], "")
		}
	}
	return changed
}

// plainKey matches the keys that every terminal reports. The others don't
// arrive, or look like one of these, unless a terminal says that it can do
// more: ctrl+enter arrives as enter, and ctrl+shift+s as ctrl+s.
var plainKey = regexp.MustCompile(`^((alt\+)?(enter|tab|space|backspace|insert|delete|home|end|pgup|pgdown|up|down|left|right|f1?\d|f20|.)|` +
	`ctrl\+(alt\+)?([a-hj-ln-z\\\]^_]|space))$`)

// applyPlugins binds actions as plugins want. A key they bind, or use for
// themselves, is taken from every other action it would trigger in the same
// place. allKeys is whether the terminal reports more than a [plainKey].
func (km *KeyMap) applyPlugins(bindings map[string][]string, shortcuts []lua.Shortcut, allKeys bool) {
	if len(bindings) == 0 && len(shortcuts) == 0 {
		return
	}
	before := *km
	own := make(map[string]bool)
	for _, s := range shortcuts {
		first, _, _ := strings.Cut(s.Key, " ")
		own[first] = true
	}
	if !slices.ContainsFunc(bindings["send"], func(k string) bool { return !own[k] && (allKeys || plainKey.MatchString(k)) }) {
		// Whatever plugins do, prompts can be sent.
		bindings = sendWithEnter(bindings)
	}
	bound := make(map[string]lua.KeyPlaces)
	for action, keys := range bindings {
		for _, k := range keys {
			bound[k] |= lua.KeyActions[action]
		}
	}
	for action, b := range km.actions() {
		keys, isBound := bindings[action]
		if !isBound {
			keys = b.Keys()
		}
		keys = slices.DeleteFunc(slices.Clone(keys), func(k string) bool {
			return own[k] || !isBound && bound[k]&lua.KeyActions[action] != 0
		})
		setKeys(b, keys, isBound)
	}

	// These describe two actions in one.
	describePair(&km.Chat.UpDown, &km.Chat.Up, &km.Chat.Down, before.Chat.Up, before.Chat.Down)
	describePair(&km.Chat.UpDownOneItem, &km.Chat.UpOneItem, &km.Chat.DownOneItem, before.Chat.UpOneItem, before.Chat.DownOneItem)
	describePair(&km.Chat.PillLeft, &km.Chat.PillLeft, &km.Chat.PillRight, before.Chat.PillLeft, before.Chat.PillRight)
	describePair(&km.Editor.AttachmentLeft, &km.Editor.AttachmentLeft, &km.Editor.AttachmentRight, before.Editor.AttachmentLeft, before.Editor.AttachmentRight)
}

// sendWithEnter returns bindings in which enter sends prompts, besides what
// plugins want for that. So it can't start a new line, which has its usual keys
// if a plugin gave it no other.
func sendWithEnter(bindings map[string][]string) map[string][]string {
	changed := make(map[string][]string)
	maps.Copy(changed, bindings)
	changed["send"] = append([]string{"enter"}, bindings["send"]...)
	if newline := bindings["newline"]; slices.Contains(newline, "enter") {
		changed["newline"] = slices.DeleteFunc(slices.Clone(newline), func(k string) bool { return k == "enter" })
		if len(changed["newline"]) == 0 {
			delete(changed, "newline")
		}
	}
	return changed
}

// setKeys changes the keys of a binding. Its help goes on showing the key it
// showed, unless that is gone or there are new ones.
func setKeys(b *key.Binding, keys []string, isNew bool) {
	old, help := b.Keys(), b.Help()
	if len(keys) == 0 {
		b.SetKeys()
		b.SetHelp("", help.Desc)
		return
	}
	b.SetKeys(keys...)
	gone := keys[0] != old[0]
	if slices.Contains(old, help.Key) {
		gone = !slices.Contains(keys, help.Key)
	}
	if gone || isNew {
		b.SetHelp(keyLabel(keys[0]), help.Desc)
	}
}

// describePair has the help of a binding show the first keys of the actions a
// and b, if those are no longer the ones they were before.
func describePair(help, a, b *key.Binding, beforeA, beforeB key.Binding) {
	labels := func(a, b []string) []string {
		var labels []string
		for _, keys := range [][]string{a, b} {
			if len(keys) > 0 {
				labels = append(labels, keyLabel(keys[0]))
			}
		}
		return labels
	}
	now := labels(a.Keys(), b.Keys())
	if !slices.Equal(now, labels(beforeA.Keys(), beforeB.Keys())) {
		help.SetHelp(strings.Join(now, "/"), help.Help().Desc)
	}
	if help != a {
		help.SetKeys(slices.Concat(a.Keys(), b.Keys())...)
	}
}

var arrows = map[string]string{"up": "↑", "down": "↓", "left": "←", "right": "→"}

// keyLabel is how the help shows a key.
func keyLabel(k string) string {
	base := strings.LastIndex(k, "+") + 1
	return k[:base] + cmp.Or(arrows[k[base:]], k[base:])
}

// commandsHelp describes how to open the command palette, for which "/" is
// enough while the editor is empty.
func (m *UI) commandsHelp() key.Binding {
	commands, slash := m.keyMap.Commands, m.keyMap.Editor.Commands
	if m.focus != uiFocusEditor || m.textarea.Value() != "" || !slash.Enabled() {
		return commands
	}
	if !commands.Enabled() {
		return slash
	}
	commands.SetHelp(slash.Help().Key+" or "+commands.Help().Key, commands.Help().Desc)
	return commands
}

// chatItemKey translates a key for the items of the chat, which know their
// keys by the default ones.
func (m *UI) chatItemKey(msg tea.KeyPressMsg) tea.KeyPressMsg {
	if len(m.pluginCommands.bindings) == 0 && len(m.pluginCommands.shortcuts) == 0 {
		return msg
	}
	k := &m.keyMap.Chat
	switch {
	case key.Matches(msg, k.Copy):
		return tea.KeyPressMsg{Code: 'c', Text: "c"}
	case key.Matches(msg, k.ScrollLeft):
		return tea.KeyPressMsg{Code: tea.KeyLeft, Mod: tea.ModShift}
	case key.Matches(msg, k.ScrollRight):
		return tea.KeyPressMsg{Code: tea.KeyRight, Mod: tea.ModShift}
	}
	defaults := DefaultKeyMap().Chat
	if key.Matches(msg, defaults.Copy, defaults.ScrollLeft, defaults.ScrollRight) {
		// It no longer does that.
		return tea.KeyPressMsg{}
	}
	return msg
}

// endKeySequence ends the shortcut of several keys that the user is in the
// middle of, if any, and returns what was pressed of it so far. Every key and
// paste does this first, so that a letter typed after something else does not
// finish the shortcut.
func (m *UI) endKeySequence() string {
	p := &m.pluginCommands
	sequence := p.sequence
	if sequence == "" {
		return ""
	}
	p.sequence = ""
	m.status.Dismiss(sequenceHintKey)
	if time.Since(p.sequenceAt) >= sequenceTimeout {
		return ""
	}
	return sequence
}

// handlePluginKey runs the shortcut of a plugin. It reports whether msg is
// one, or part of one that began with the keys in sequence.
func (m *UI) handlePluginKey(sequence string, msg tea.KeyPressMsg) (tea.Cmd, bool) {
	p := &m.pluginCommands
	if len(p.shortcuts) == 0 || m.state != uiLanding && m.state != uiChat || m.completionsOpen {
		return nil, false
	}
	pressed := msg.String()
	if sequence != "" {
		pressed = sequence + " " + pressed
	}
	var next []string
	for _, s := range slices.Backward(p.shortcuts) {
		if s.Key == pressed && len(next) == 0 {
			if s.Command == "" {
				m.plugins().PressKey(pressed)
				return nil, true
			}
			for _, c := range p.commands {
				if c.Name == s.Command {
					return m.runPluginCommand(dialog.ActionRunPluginCommand{Command: c}), true
				}
			}
		}
		if rest, ok := strings.CutPrefix(s.Key, pressed+" "); ok {
			next = append(next, strings.TrimSpace(rest+" "+s.Description))
		}
	}
	switch {
	case len(next) > 0:
		p.sequence, p.sequenceAt = pressed, time.Now()
		slices.Reverse(next)
		return m.status.ShowKeyed(sequenceHintKey, util.InfoMsg{Type: util.InfoTypeInfo, Msg: pressed + " … " + strings.Join(next, " • "), TTL: sequenceTimeout}), true
	case sequence != "":
		return m.status.Show(util.NewInfoMsg(pressed + " does nothing")), true
	}
	return nil, false
}

// pluginHelp describes the shortcuts of plugins for the full help. They come
// early there, as columns that do not fit are left out from the end.
func (m *UI) pluginHelp() [][]key.Binding {
	// About as much as the actions of Crush take.
	const rows, descWidth = 8, 24
	var binds []key.Binding
	for _, s := range m.pluginCommands.shortcuts {
		desc := ansi.Truncate(cmp.Or(s.Description, s.Command, s.Plugin), descWidth, "…")
		binds = append(binds, key.NewBinding(key.WithKeys(s.Key), key.WithHelp(s.Key, desc)))
	}
	return slices.Collect(slices.Chunk(binds, rows))
}

// runPluginCommand runs a command of a plugin, asking for what it needs to
// know first. Someone who picks it from a list has had no chance to say, so
// that includes what is optional.
func (m *UI) runPluginCommand(action dialog.ActionRunPluginCommand) tea.Cmd {
	c, text, args, manager := action.Command, action.Text, action.Args, m.plugins()
	if args != nil {
		// The user went over what was typed.
		text = ""
	} else {
		var ok bool
		args, ok = c.ParseArgs(text)
		if !ok || text == "" && !action.Typed && len(c.Args) > 0 {
			d, cmd := dialog.NewPluginArguments(m.com, action, args, func(ctx context.Context, arg, typed string) []string {
				return manager.Suggest(ctx, c.Name, arg, typed)
			})
			m.dialog.OpenDialog(d)
			return cmd
		}
	}
	manager.RunCommand(c.Name, text, args)
	return nil
}

// runTypedCommand runs a command of a plugin that was typed into the editor,
// as in "/deploy staging". It reports whether text is one.
func (m *UI) runTypedCommand(text string) (tea.Cmd, bool) {
	if !strings.HasPrefix(text, "/") {
		return nil, false
	}
	name, rest := lua.CutCommand(text)
	for _, c := range m.pluginCommands.commands {
		if c.Name == name {
			return m.runPluginCommand(dialog.ActionRunPluginCommand{Command: c, Text: rest, Typed: true}), true
		}
	}
	if m.plugins().HasCommand(name) {
		return util.ReportWarn("/" + name + " is not available right now"), true
	}
	return nil, false
}

// windowTitle is the title of the terminal window.
func (m *UI) windowTitle() string {
	return cmp.Or(m.plugins().Title(), "crush "+home.Short(m.com.Workspace.WorkingDir()))
}

// openPluginsDialog opens the list of plugins.
func (m *UI) openPluginsDialog() {
	if m.plugins() == nil {
		return
	}
	if m.dialog.ContainsDialog(dialog.PluginsID) {
		m.dialog.BringToFront(dialog.PluginsID)
		return
	}
	m.dialog.OpenDialog(dialog.NewPlugins(m.com, m.plugins().Plugins()))
}

// pluginsLoadedMsg says that what the user picked in the list of plugins is
// done, and why it could not be saved, if so.
type pluginsLoadedMsg struct {
	reloaded bool
	err      error
}

// showLoadedPlugins updates the list of plugins after that.
func (m *UI) showLoadedPlugins(msg pluginsLoadedMsg) tea.Cmd {
	if d, ok := m.dialog.Dialog(dialog.PluginsID).(*dialog.Plugins); ok {
		d.SetLoaded(m.plugins().Plugins())
	}
	switch {
	case msg.err != nil:
		return util.ReportError(fmt.Errorf("the choice is only for now: %w", msg.err))
	case msg.reloaded:
		return util.ReportInfo("Plugins reloaded")
	}
	return nil
}

// handlePluginsAction does what the user picked in the list of plugins.
func (m *UI) handlePluginsAction(action dialog.Action) tea.Cmd {
	manager := m.plugins()
	switch action := action.(type) {
	case dialog.ActionEditPlugin:
		cmd, err := editor.Command("crush", action.File, editor.LineNumber(action.Line))
		if err != nil {
			return util.ReportError(err)
		}
		return tea.ExecProcess(cmd, func(err error) tea.Msg {
			// Exit status 1 is how the user abandons an edit.
			if exit, ok := errors.AsType[*exec.ExitError](err); err == nil || ok && exit.ExitCode() == 1 {
				return nil
			}
			return util.NewErrorMsg(err)
		})
	case dialog.ActionTogglePlugin:
		ws := m.com.Workspace
		return func() tea.Msg {
			err := ws.SetConfigField(config.ScopeGlobal, config.SettingPath("plugins", action.Name, "disabled"), !action.On)
			// The plugin follows for now even if that can't be saved.
			manager.SetEnabled(context.Background(), action.Name, action.On)
			return pluginsLoadedMsg{err: err}
		}
	case dialog.ActionReloadPlugins:
		return func() tea.Msg {
			return pluginsLoadedMsg{reloaded: manager.Reload(context.Background())}
		}
	}
	return nil
}
