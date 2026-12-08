package dialog

import (
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/update"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// UpdateID is the identifier for the update dialog.
const UpdateID = "update"

const (
	updatePromptWidth = 68
	// updateBarWidth is the width of the download progress bar.
	updateBarWidth = 20
	// updateErrorLines is how many lines of an error the dialog shows.
	updateErrorLines = 3
)

// UpdateStage is how far an update of Crush has come.
type UpdateStage int

const (
	// UpdateOffered is an update that has not started.
	UpdateOffered UpdateStage = iota
	// UpdateRunning is an update being installed.
	UpdateRunning
	// UpdateInstalled is an installed update that runs once Crush
	// restarts.
	UpdateInstalled
	// UpdateFailed is an update that could not be installed.
	UpdateFailed
)

// UpdateState is where an update of Crush stands. The UI owns it and keeps
// it current; the update dialog shows it.
type UpdateState struct {
	// Current is the running version and Latest the new one, without a
	// leading "v".
	Current, Latest string
	// Notes is the release notes of Latest, in Markdown, and URL its page
	// on GitHub.
	Notes, URL string
	// Method is how this Crush updates.
	Method   update.Method
	Stage    UpdateStage
	Progress update.Progress
	// Err is why the update failed.
	Err error
}

// ActionStartUpdate asks to install the offered update.
type ActionStartUpdate struct{}

// ActionSkipUpdate asks not to offer Version again.
type ActionSkipUpdate struct{ Version string }

// ActionRestart asks to restart Crush so the installed update runs.
type ActionRestart struct{}

// updateChoice is a button of the prompt.
type updateChoice int

const (
	updateChoiceUpdate updateChoice = iota
	updateChoiceNotes
	updateChoiceLater
	updateChoiceSkip
)

func (c updateChoice) label() string {
	switch c {
	case updateChoiceUpdate:
		return "Update"
	case updateChoiceNotes:
		return "Release notes"
	case updateChoiceLater:
		return "Later"
	default:
		return "Skip this version"
	}
}

// Update offers a new version of Crush, shows its release notes, and
// follows the update while it installs.
type Update struct {
	com   *common.Common
	state *UpdateState
	notes notesView

	// showNotes is true once the user asked for the release notes before
	// updating. Once the update has started they are always shown.
	showNotes  bool
	selected   int
	hoverX     int
	hoverY     int
	compositor *lipgloss.Compositor

	help   help.Model
	keyMap struct {
		Choose, Next, Prev, Select, Update, Retry, Notes, Later, Skip, Restart, Scroll, Open, Close key.Binding
	}
}

var (
	_ Dialog      = (*Update)(nil)
	_ HoverDialog = (*Update)(nil)
)

// NewUpdate creates the update dialog for state, which the caller keeps
// current while the dialog is open.
func NewUpdate(com *common.Common, state *UpdateState) *Update {
	u := &Update{
		com:   com,
		state: state,
		notes: newNotesView(com, state.Notes),
	}
	u.help = help.New()
	u.help.Styles = com.Styles.DialogHelpStyles()

	u.keyMap.Choose = key.NewBinding(key.WithKeys("left", "right"), key.WithHelp("←/→", "choose"))
	u.keyMap.Next = key.NewBinding(key.WithKeys("right", "tab"))
	u.keyMap.Prev = key.NewBinding(key.WithKeys("left", "shift+tab"))
	u.keyMap.Select = key.NewBinding(key.WithKeys("enter", "space"), key.WithHelp("enter", "select"))
	u.keyMap.Update = key.NewBinding(key.WithKeys("u", "U"), key.WithHelp("u", "update"))
	u.keyMap.Retry = key.NewBinding(key.WithKeys("u", "U"), key.WithHelp("u", "try again"))
	u.keyMap.Notes = key.NewBinding(key.WithKeys("r", "R"), key.WithHelp("r", "release notes"))
	u.keyMap.Later = key.NewBinding(key.WithKeys("l", "L"), key.WithHelp("l", "later"))
	u.keyMap.Skip = key.NewBinding(key.WithKeys("s", "S"), key.WithHelp("s", "skip this version"))
	u.keyMap.Restart = key.NewBinding(key.WithKeys("r", "R"), key.WithHelp("r", "restart"))
	u.keyMap.Scroll = upDownKey("scroll")
	u.keyMap.Open = key.NewBinding(key.WithKeys("o", "O"), key.WithHelp("o", "open on GitHub"))
	u.keyMap.Close = escKey("close")
	return u
}

// ID implements [Dialog].
func (*Update) ID() string {
	return UpdateID
}

// HandlesHover implements [HoverDialog].
func (u *Update) HandlesHover() bool {
	return !u.notesShown() || u.footerButton() != ""
}

// notesShown reports whether the release notes are on screen rather than
// the prompt.
func (u *Update) notesShown() bool {
	return u.showNotes || u.state.Stage != UpdateOffered
}

// canStart reports whether the update can be started, or tried again.
func (u *Update) canStart() bool {
	st := u.state
	return st.Method.Automatic() && (st.Stage == UpdateOffered || st.Stage == UpdateFailed)
}

func (u *Update) choices() []updateChoice {
	if u.state.Method.Automatic() {
		return []updateChoice{updateChoiceUpdate, updateChoiceNotes, updateChoiceLater, updateChoiceSkip}
	}
	return []updateChoice{updateChoiceNotes, updateChoiceLater, updateChoiceSkip}
}

// HandleMsg implements [Dialog].
func (u *Update) HandleMsg(msg tea.Msg) Action {
	switch msg := msg.(type) {
	case tea.MouseMotionMsg:
		u.hoverX, u.hoverY = msg.X, msg.Y
	case tea.MouseClickMsg:
		if msg.Button != tea.MouseLeft {
			return nil
		}
		idx := common.HitButtonIndex(u.compositor, msg.X, msg.Y)
		switch {
		case idx < 0:
			return nil
		case u.notesShown():
			return u.footerAction()
		default:
			return u.choose(u.choices()[idx])
		}
	case common.CoalescedWheelMsg:
		if u.notesShown() {
			u.notes.update(tea.MouseWheelMsg(msg.Mouse))
		}
	case tea.KeyPressMsg:
		if u.notesShown() {
			return u.handleNotesKey(msg)
		}
		return u.handlePromptKey(msg)
	}
	return nil
}

func (u *Update) handlePromptKey(msg tea.KeyPressMsg) Action {
	choices := u.choices()
	switch {
	case key.Matches(msg, u.keyMap.Close):
		return ActionClose{}
	case key.Matches(msg, u.keyMap.Next):
		u.selected = (u.selected + 1) % len(choices)
	case key.Matches(msg, u.keyMap.Prev):
		u.selected = (u.selected + len(choices) - 1) % len(choices)
	case key.Matches(msg, u.keyMap.Select):
		return u.choose(choices[min(u.selected, len(choices)-1)])
	case key.Matches(msg, u.keyMap.Update) && u.canStart():
		return u.choose(updateChoiceUpdate)
	case key.Matches(msg, u.keyMap.Notes):
		return u.choose(updateChoiceNotes)
	case key.Matches(msg, u.keyMap.Later):
		return u.choose(updateChoiceLater)
	case key.Matches(msg, u.keyMap.Skip):
		return u.choose(updateChoiceSkip)
	}
	return nil
}

func (u *Update) handleNotesKey(msg tea.KeyPressMsg) Action {
	switch {
	case key.Matches(msg, u.keyMap.Close):
		if u.state.Stage == UpdateOffered {
			// Back to the prompt, which still offers the update.
			u.showNotes = false
			u.compositor = nil
			return nil
		}
		return ActionClose{}
	case key.Matches(msg, u.keyMap.Open):
		return ActionCmd{openURL(u.state.URL)}
	case key.Matches(msg, u.keyMap.Update) && u.canStart():
		return ActionStartUpdate{}
	case key.Matches(msg, u.keyMap.Restart) && u.state.Stage == UpdateInstalled:
		return ActionRestart{}
	}
	u.notes.update(msg)
	return nil
}

func (u *Update) choose(c updateChoice) Action {
	switch c {
	case updateChoiceUpdate:
		return ActionStartUpdate{}
	case updateChoiceNotes:
		u.showNotes = true
		u.compositor = nil
		return nil
	case updateChoiceSkip:
		return ActionSkipUpdate{Version: u.state.Latest}
	default:
		return ActionClose{}
	}
}

// footerButton is the label of the button under the release notes, if
// there is one.
func (u *Update) footerButton() string {
	switch u.state.Stage {
	case UpdateOffered:
		if u.canStart() {
			return "Update"
		}
	case UpdateInstalled:
		return "Restart"
	case UpdateFailed:
		if u.canStart() {
			return "Try again"
		}
	}
	return ""
}

func (u *Update) footerAction() Action {
	if u.state.Stage == UpdateInstalled {
		return ActionRestart{}
	}
	if u.canStart() {
		return ActionStartUpdate{}
	}
	return nil
}

// Draw implements [Dialog].
func (u *Update) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	if u.notesShown() {
		u.drawNotes(scr, area)
	} else {
		u.drawPrompt(scr, area)
	}
	return nil
}

func (u *Update) drawPrompt(scr uv.Screen, area uv.Rectangle) {
	t := u.com.Styles
	rs := t.Dialog.ReleaseNotes
	st := u.state
	width := max(0, min(updatePromptWidth, area.Dx()))
	innerWidth := max(0, width-t.Dialog.View.GetHorizontalFrameSize())
	text := lipgloss.NewStyle().Width(innerWidth).Padding(0, 1)

	headline := rs.Headline.Render("Crush ") + rs.Version.Render("v"+st.Latest) + rs.Headline.Render(" is available!")
	body := rs.Body.Render(fmt.Sprintf("You have v%s. %s", st.Current, u.how()))

	choices := u.choices()
	opts := make([]common.ButtonOpts, len(choices))
	for i, c := range choices {
		opts[i] = common.ButtonOpts{Text: c.label(), Selected: i == u.selected}
	}
	if hovered := common.HitButtonIndex(u.compositor, u.hoverX, u.hoverY); hovered >= 0 && hovered < len(opts) {
		opts[hovered].Hovered = true
	}
	spacing := "  "
	if lipgloss.Width(common.ButtonGroup(t, opts, spacing)) > innerWidth-2 {
		spacing = "\n"
	}

	rc := NewRenderContext(t, width)
	rc.Title = "Update Available"
	rc.Gap = 1
	rc.AddPart(text.Render(headline + "\n" + body))
	rc.AddPart(text.Render(common.ButtonGroup(t, opts, spacing)))
	rc.Help = renderDialogHelp(t, &u.help, u, innerWidth)
	view := rc.Render()

	DrawCenter(scr, area, view)
	w, h := lipgloss.Size(view)
	center := common.CenterRect(area, min(w, area.Dx()), min(h, area.Dy()))
	u.compositor = buttonHitLayers(t, view, opts, center.Min.X, center.Min.Y)
}

// how says how the update installs.
func (u *Update) how() string {
	m := u.state.Method
	switch {
	case !m.Automatic():
		return m.Manual
	case m.Interactive:
		return fmt.Sprintf("Crush hands the terminal to %s to install it.", m.Name)
	case m.Root:
		return fmt.Sprintf("Installing it %s needs administrator rights, so sudo may ask for your password.", m.Via())
	case len(m.Steps) == 0:
		return "Crush downloads it from GitHub while you keep working."
	default:
		return fmt.Sprintf("Crush installs it %s while you keep working.", m.Via())
	}
}

func (u *Update) drawNotes(scr uv.Screen, area uv.Rectangle) {
	t := u.com.Styles
	width := max(0, min(releaseNotesMaxWidth, area.Dx()))
	innerWidth := max(0, width-t.Dialog.View.GetHorizontalFrameSize())

	rc := NewRenderContext(t, width)
	rc.Title = "Crush v" + u.state.Latest
	rc.Gap = 1
	rc.Help = renderDialogHelp(t, &u.help, u, innerWidth)
	footer, opts := u.footer(innerWidth)
	// Size the notes for what is left once the footer is in place, with a
	// row above and below so long notes do not touch the screen edges.
	rc.AddPart(footer)
	chrome := rc.ChromeHeight()
	rc.Parts = nil
	rc.AddPart(u.notes.view(innerWidth, area.Dy()-chrome-2))
	rc.AddPart(footer)
	view := rc.Render()

	DrawCenter(scr, area, view)
	w, h := lipgloss.Size(view)
	center := common.CenterRect(area, min(w, area.Dx()), min(h, area.Dy()))
	u.compositor = buttonHitLayers(t, view, opts, center.Min.X, center.Min.Y)
}

// footer renders what goes under the release notes: what the update is
// doing and the button for what comes next. It returns the button for hit
// testing.
func (u *Update) footer(width int) (string, []common.ButtonOpts) {
	t := u.com.Styles
	us := t.Dialog.Update
	st := u.state
	// Inset from the border like the notes.
	width = max(1, width-2)

	var opts []common.ButtonOpts
	var button string
	if label := u.footerButton(); label != "" {
		o := common.ButtonOpts{Text: label, Selected: st.Stage == UpdateOffered}
		if common.HitButtonIndex(u.compositor, u.hoverX, u.hoverY) == 0 {
			o.Hovered = true
		}
		opts = append(opts, o)
		button = common.Button(t, o)
	}
	textWidth := width
	if button != "" {
		textWidth = max(1, width-lipgloss.Width(button)-2)
	}

	var left, right string
	switch st.Stage {
	case UpdateOffered:
		if st.Method.Automatic() {
			left = t.Dialog.ReleaseNotes.Body.Render(fmt.Sprintf("You have v%s.", st.Current))
		} else {
			left = t.Dialog.ReleaseNotes.Body.Width(textWidth).Render(st.Method.Manual)
		}
	case UpdateRunning:
		if st.Progress.Fraction >= 0 {
			right = progressBar(t, st.Progress.Fraction)
		}
		status := st.Progress.Status
		if status == "" {
			status = "Starting the update"
		}
		frames := spinner.MiniDot.Frames
		frame := frames[int(time.Now().UnixNano()/int64(spinner.MiniDot.FPS))%len(frames)]
		statusWidth := max(1, width-lipgloss.Width(right)-4)
		left = us.Spinner.Render(frame) + " " + us.Status.Render(ansi.Truncate(status, statusWidth, "…"))
	case UpdateInstalled:
		left = us.Success.Render(styles.CheckIcon + " Crush v" + st.Latest + " is installed. Restart Crush to use it.")
	case UpdateFailed:
		msg := "Could not update Crush"
		if st.Err != nil {
			msg += ": " + st.Err.Error()
		}
		left = clampLines(us.Error.Width(textWidth).Render(styles.ToolError+" "+msg), updateErrorLines)
		if st.Method.Automatic() {
			left += "\n" + t.Dialog.ReleaseNotes.Body.Width(textWidth).Render("Or update it yourself with: "+st.Method.Command())
		}
	}

	if button != "" {
		right = button
	}
	row := left
	if right != "" {
		gap := max(2, width-lipgloss.Width(left)-lipgloss.Width(right))
		if strings.Contains(left, "\n") {
			gap = 2
		}
		row = lipgloss.JoinHorizontal(lipgloss.Top, left, strings.Repeat(" ", gap), right)
	}
	return lipgloss.NewStyle().Padding(0, 1).Render(row), opts
}

// progressBar draws how much of the download is done.
func progressBar(t *styles.Styles, fraction float64) string {
	us := t.Dialog.Update
	filled := int(fraction * updateBarWidth)
	return us.BarFilled.Render(strings.Repeat("━", filled)) +
		us.BarEmpty.Render(strings.Repeat("━", updateBarWidth-filled)) +
		us.Status.Render(fmt.Sprintf(" %3.0f%%", fraction*100))
}

// clampLines keeps the first n lines of s, marking the cut with an
// ellipsis.
func clampLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) <= n {
		return s
	}
	lines = lines[:n]
	lines[n-1] = ansi.Truncate(lines[n-1], max(1, ansi.StringWidth(lines[n-1])-1), "") + "…"
	return strings.Join(lines, "\n")
}

// ShortHelp implements [help.KeyMap].
func (u *Update) ShortHelp() []key.Binding {
	if !u.notesShown() {
		return dialogHelp(u.keyMap.Select, escKey("later"), u.keyMap.Choose)
	}
	var bindings []key.Binding
	switch st := u.state; st.Stage {
	case UpdateOffered:
		if u.canStart() {
			bindings = dialogHelp(u.keyMap.Update, backKey, u.keyMap.Scroll)
		} else {
			bindings = dialogHelp(u.keyMap.Scroll, backKey)
		}
	case UpdateRunning:
		bindings = dialogHelp(u.keyMap.Scroll, escKey("hide"))
	case UpdateInstalled:
		bindings = dialogHelp(u.keyMap.Restart, u.keyMap.Close, u.keyMap.Scroll)
	case UpdateFailed:
		if u.canStart() {
			bindings = dialogHelp(u.keyMap.Retry, u.keyMap.Close, u.keyMap.Scroll)
		} else {
			bindings = dialogHelp(u.keyMap.Scroll, u.keyMap.Close)
		}
	}
	if u.state.URL != "" {
		bindings = append(bindings, u.keyMap.Open)
	}
	return bindings
}

// FullHelp implements [help.KeyMap].
func (u *Update) FullHelp() [][]key.Binding {
	return [][]key.Binding{u.ShortHelp()}
}
