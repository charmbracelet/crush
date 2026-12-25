package model

import (
	"cmp"
	"context"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
)

// pluginTheme is the theme that a Lua plugin shows with crush.theme.use, like
// a host theme for this run only. The plugin and the user take turns: a theme
// that the user picks stays until a plugin asks for another one.
type pluginTheme struct {
	// name is the theme's name, "" for none.
	name string
	// plugin ends when the plugin unloads, and so does its theme.
	plugin context.Context
	// added is what themes plugins had when the last one was loaded.
	added []*lua.Theme
	// seq counts the themes that are loaded. Only the last one counts.
	seq uint64
	// choosing is how many themes are loaded because a plugin chose them.
	choosing int
}

// pluginThemeMsg carries a theme that was loaded off the update loop.
type pluginThemeMsg struct {
	seq, hostSeq uint64
	// name is the theme a plugin uses, "" if this is the user's own theme.
	name   string
	plugin context.Context
	styles styles.Styles
	// done answers the plugin that asked for the theme, if one did.
	done func(err error)
	err  error
}

// handleThemeRequest does what plugins ask about themes. Finding themes reads
// files, so that happens in commands.
func (m *UI) handleThemeRequest(msg pluginRequestMsg) tea.Cmd {
	request, ok := msg.request.(lua.ThemeUse)
	if !ok {
		return func() tea.Msg {
			msg.reply(themeNames(), nil)
			return nil
		}
	}
	m.pluginTheme.seq++
	m.pluginTheme.choosing++
	result := pluginThemeMsg{
		seq: m.pluginTheme.seq, hostSeq: m.hostTheme.seq, name: request.Name, plugin: request.Plugin,
		done: func(err error) { msg.reply(nil, err) },
	}
	return func() tea.Msg {
		if names := themeNames(); !styles.IsBuiltinTheme(result.name) && !slices.Contains(names, strings.ToLower(result.name)) {
			result.err = styles.UnknownThemeError(result.name, names)
			return result
		}
		result.styles, result.err = styles.LoadTheme(result.name)
		return result
	}
}

func themeNames() []string {
	var names []string
	for _, theme := range styles.ListAllThemes() {
		names = append(names, theme.Name)
	}
	return names
}

// syncPluginThemes looks again for the theme that belongs on screen when
// plugins added, changed or removed one: that of a plugin, or else the one in
// the configuration, which may just have appeared or be gone.
func (m *UI) syncPluginThemes() tea.Cmd {
	theme := &m.pluginTheme
	if theme.choosing > 0 || m.luaPlugins().Reloading() {
		return nil // Which one belongs there is about to change.
	}
	added := m.luaPlugins().Themes()
	ended := theme.name != "" && theme.plugin.Err() != nil
	if !ended && slices.Equal(added, theme.added) {
		return nil
	}
	theme.added = added
	if ended {
		theme.name = ""
	}
	if m.hostTheme.active {
		return nil
	}
	theme.seq++
	result := pluginThemeMsg{seq: theme.seq, hostSeq: m.hostTheme.seq, name: theme.name, plugin: theme.plugin}
	configured, provider := common.ThemeNameFromConfig(m.com.Config()), m.themeKey
	return func() tea.Msg {
		if result.name != "" {
			if result.styles, result.err = styles.LoadTheme(result.name); result.err == nil {
				return result
			}
			result.name = ""
		}
		if result.styles, result.err = styles.LoadTheme(configured); configured == "" || result.err != nil {
			result.styles, result.err = styles.ThemeForKey(provider), nil
		}
		return result
	}
}

// showPluginTheme puts a theme on screen, unless the user or another plugin
// chose a different one in the meantime.
func (m *UI) showPluginTheme(msg pluginThemeMsg) tea.Cmd {
	if msg.err == nil && msg.seq == m.pluginTheme.seq && msg.hostSeq == m.hostTheme.seq {
		if msg.done != nil {
			m.userAppliedTheme()
		}
		m.pluginTheme.name, m.pluginTheme.plugin = msg.name, msg.plugin
		// While a preview is open, this is what it goes back to.
		shown := cmp.Or(m.preThemeStyles, m.com.Styles)
		switch {
		case msg.styles.Tokens.Equal(shown.Tokens):
		case m.preThemeStyles != nil:
			m.preThemeStyles = &msg.styles
		default:
			m.applyTheme(msg.styles)
		}
	}
	if msg.done == nil {
		return nil
	}
	msg.done(msg.err)
	m.pluginTheme.choosing--
	if msg.err != nil {
		// What was loaded before this was dropped for nothing.
		m.pluginTheme.added = nil
	}
	return m.syncPluginThemes()
}

// tellPluginsTheme lets plugins know the colors on screen.
func (m *UI) tellPluginsTheme() {
	if m.pluginHost != nil {
		tokens := m.com.Styles.Tokens
		m.pluginHost.plugins.SetTheme(cmp.Or(tokens.Name, "charmtone-panther"), tokens.Hex())
	}
}
