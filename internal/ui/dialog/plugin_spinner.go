package dialog

import (
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/ui/anim"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
)

// PluginSpinner shows that a Lua plugin is working on something the user waits
// for, and lets them cancel it.
type PluginSpinner struct {
	pluginDialog
	anim    *anim.Anim
	tokens  *styles.Tokens // the theme anim has the colors of
	started time.Time
}

var _ PluginDialog = (*PluginSpinner)(nil)

// spinnerFrameMsg advances the animation.
type spinnerFrameMsg struct{}

func newPluginSpinner(base pluginDialog) (PluginDialog, tea.Cmd) {
	d := &PluginSpinner{pluginDialog: base, started: time.Now()}
	d.anim = anim.New(anim.Settings{
		ID:          d.id,
		Size:        15,
		CycleColors: true,
		Fixed:       true,
		Suffix: func() string {
			if elapsed := common.ElapsedSince(d.started, time.Now()); elapsed > 0 {
				return common.FormatDuration(elapsed)
			}
			return ""
		},
	})
	return d, d.nextFrame()
}

func (d *PluginSpinner) nextFrame() tea.Cmd {
	return d.sendAfter(anim.FrameInterval(), spinnerFrameMsg{})
}

// HandleMsg implements [Dialog].
func (d *PluginSpinner) HandleMsg(msg tea.Msg) Action {
	switch msg := msg.(type) {
	case spinnerFrameMsg:
		d.anim.Advance()
		return ActionCmd{Cmd: d.nextFrame()}
	case tea.KeyPressMsg:
		if key.Matches(msg, cancelKey) {
			return d.finish(nil, lua.ErrDismissed)
		}
	}
	return nil
}

// Draw implements [Dialog].
func (d *PluginSpinner) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := d.com.Styles
	if d.tokens != t.Tokens {
		d.tokens = t.Tokens
		d.anim.SetColors(t.WorkingLabelColor, t.WorkingGradFromColor, t.WorkingGradToColor, t.WorkingTimerColor)
	}
	f := d.newPluginFrame(area, max(50, min(maxPromptWidth, lipgloss.Width(d.title)+2)), "", d)
	f.draw(scr, []string{" " + d.anim.Render()})
	return nil
}

// ShortHelp implements [help.KeyMap].
func (d *PluginSpinner) ShortHelp() []key.Binding { return []key.Binding{cancelKey} }

// FullHelp implements [help.KeyMap].
func (d *PluginSpinner) FullHelp() [][]key.Binding { return [][]key.Binding{d.ShortHelp()} }
