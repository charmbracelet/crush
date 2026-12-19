package dialog

import (
	"strings"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
)

const (
	// ThemeNewID is the identifier for the new theme dialog.
	ThemeNewID = "theme_new"

	themeNewDialogMaxWidth = 60
)

// ThemeNew prompts for a name and base when creating a new theme.
type ThemeNew struct {
	com     *common.Common
	help    help.Model
	input   textinput.Model
	base    string
	err     string
	buttons dialogActionButtons

	keyMap struct {
		Confirm key.Binding
		Close   key.Binding
	}
}

var _ Dialog = (*ThemeNew)(nil)

// NewThemeNew creates a dialog that asks for the name of a new theme. The
// new theme inherits its palette from base.
func NewThemeNew(com *common.Common, base string) *ThemeNew {
	if base == "" {
		base = "charmtone-panther"
	}
	d := &ThemeNew{com: com, base: base}

	h := help.New()
	h.Styles = com.Styles.DialogHelpStyles()
	d.help = h

	d.input = textinput.New()
	d.input.SetVirtualCursor(false)
	d.input.Placeholder = "my-theme"
	d.input.SetStyles(com.Styles.TextInput)
	d.input.Focus()

	d.keyMap.Confirm = key.NewBinding(
		key.WithKeys("enter", "ctrl+y"),
		key.WithHelp("enter", "create"),
	)
	// Esc abandons creating the theme and the typed name.
	d.keyMap.Close = cancelKey

	return d
}

func (d *ThemeNew) ID() string {
	return ThemeNewID
}

func (d *ThemeNew) HandleMsg(msg tea.Msg) Action {
	if press, handled := d.buttons.handle(msg); handled {
		if press == nil {
			return nil
		}
		msg = *press
	}
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, d.keyMap.Close):
			return ActionClose{}
		case key.Matches(msg, d.keyMap.Confirm):
			name := strings.TrimSpace(d.input.Value())
			if err := styles.ValidateThemeName(name); err != nil {
				d.err = err.Error()
				return nil
			}
			return ActionCreateTheme{Name: name, Base: d.base}
		default:
			var cmd tea.Cmd
			d.input, cmd = d.input.Update(msg)
			d.err = ""
			return ActionCmd{cmd}
		}
	}
	return nil
}

func (d *ThemeNew) Cursor() *tea.Cursor {
	return InputCursor(d.com.Styles, d.input.Cursor())
}

func (d *ThemeNew) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := d.com.Styles
	width := max(0, min(themeNewDialogMaxWidth, area.Dx()-t.Dialog.View.GetHorizontalBorderSize()))
	innerWidth := width - t.Dialog.View.GetHorizontalFrameSize()

	sizeDialogInput(t, &d.input, innerWidth)
	d.help.SetWidth(innerWidth)

	rc := NewRenderContext(t, width)
	rc.Title = "New Theme"
	rc.AddPart(t.Dialog.InputPrompt.Render(d.input.View()))
	// Show the validation error only when there is one, wrapped to fit
	// and followed by a blank line before the help.
	if d.err != "" {
		errStyle := t.Dialog.TitleError.Margin(0, 1).MarginBottom(1)
		rc.AddPart(errStyle.Width(innerWidth).Render(d.err))
	}
	whole := func(help string) int {
		rc.Help = help
		return lipgloss.Height(rc.Render())
	}
	rc.Help = d.buttons.footer(t, max(0, innerWidth), area.Dy(), whole, &d.help, d, submitCancelButtons("Create", true)...)

	view := rc.Render()
	cur := d.Cursor()
	d.buttons.place(t, DrawCenterCursor(scr, area, view, cur), view, false)
	return cur
}

// Hover implements [HoverDialog]: the button under the pointer lights up.
func (d *ThemeNew) Hover(x, y int) bool { return d.buttons.hover(x, y) }

func (d *ThemeNew) ShortHelp() []key.Binding {
	return []key.Binding{d.keyMap.Confirm, d.keyMap.Close}
}

func (d *ThemeNew) FullHelp() [][]key.Binding {
	return [][]key.Binding{{d.keyMap.Confirm, d.keyMap.Close}}
}

var _ help.KeyMap = (*ThemeNew)(nil)
