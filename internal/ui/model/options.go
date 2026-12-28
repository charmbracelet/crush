package model

import (
	"reflect"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/keyhint"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/ui/util"
)

// readOptions takes over the options that the UI keeps a copy of.
func (m *UI) readOptions() {
	opts := m.com.Config().Options
	m.options = opts
	m.forceCompactMode = opts.TUI.CompactMode
	m.progressBarEnabled = opts.Progress == nil || *opts.Progress
	if !m.hostTheme.transparent {
		m.isTransparent = opts.TUI.IsTransparent()
	}
	m.mouseEnabled = opts.TUI.Mouse == nil || *opts.TUI.Mouse
	m.imagesEnabled = opts.TUI.ImagesEnabled()
	m.chat.showImages = m.imagesEnabled
	m.chat.scrollbarMode = opts.TUI.Scrollbar
}

// followConfig shows what plugins changed in the config. Most of the UI reads
// the config whenever it draws, so this is about the rest.
func (m *UI) followConfig() tea.Cmd {
	cfg, before := m.com.Config(), m.options
	if cfg.Options.TUI.IsTransparent() != before.TUI.IsTransparent() {
		// Like the user's own toggle, this wins over a host theme.
		m.hostTheme.transparent = false
	}
	m.readOptions()
	keyhint.Configure(cfg)

	// The agent may have another model now.
	cmds := []tea.Cmd{agentModelChangedCmd}
	m.updateNotificationBackend()
	if name := common.ThemeNameFromConfig(cfg); name != m.com.Theme {
		cmds = append(cmds, m.followTheme(name))
	}
	was, now := before.TUI, m.options.TUI
	if now.Scrollbar != was.Scrollbar {
		m.chat.resetScrollbar()
	}
	if !reflect.DeepEqual(now.NerdFonts, was.NerdFonts) {
		cmds = append(cmds, detectNerdFonts(now))
	}
	if d, ok := m.dialog.Dialog(dialog.PermissionsID).(*dialog.Permissions); ok && now.DiffMode != was.DiffMode {
		d.SetDiffMode(now.DiffMode)
	}
	if now.Timestamps != was.Timestamps || now.ImagesEnabled() != was.ImagesEnabled() {
		for i := range m.chat.list.Len() {
			switch item := m.chat.list.ItemAt(i).(type) {
			case *chat.AssistantInfoItem:
				item.SetConfig(cfg)
			case chat.ImageShower:
				item.SetShowImages(m.imagesEnabled)
				cmds = append(cmds, item.DecodeImage())
			}
		}
	}
	// This lays the UI out again for all of the above.
	return tea.Batch(append(cmds, m.applyCompactMode())...)
}

// followTheme shows the theme that the config names now, or Crush's own. As
// when the user picks one, it stays until a host sets its own again.
func (m *UI) followTheme(name string) tea.Cmd {
	m.com.Theme, m.userThemeSelected, m.pluginTheme.name = name, name != "", ""
	m.hostTheme.seq++
	build := m.buildOwnThemeStyles(m.hostTheme.seq)
	return func() tea.Msg {
		if _, err := styles.LoadTheme(name); err != nil {
			return util.NewErrorMsg(err)
		}
		return build()
	}
}
