package dialog

import (
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/pkg/browser"
)

// ReleaseNotesID is the identifier for the release notes dialog.
const ReleaseNotesID = "release_notes"

const (
	releaseNotesPromptWidth = 56
	releaseNotesMaxWidth    = 90
)

// ActionHideReleaseNotes asks to never offer the release notes again.
type ActionHideReleaseNotes struct{}

// Prompt buttons, in display order.
const (
	releaseNotesShow = iota
	releaseNotesDismiss
	releaseNotesHide
)

var releaseNotesButtons = [...]string{"Show me", "Dismiss", "Never show again"}

// ReleaseNotes offers the release notes of the running version and shows
// them, rendered as Markdown, in a scrollable view.
type ReleaseNotes struct {
	com     *common.Common
	version string
	notes   notesView
	url     string

	// showNotes is true once the notes are on screen rather than the
	// prompt offering them.
	showNotes  bool
	selected   int
	hoverX     int
	hoverY     int
	compositor *lipgloss.Compositor

	help   help.Model
	keyMap struct {
		Choose, Next, Prev, Select, Show, Dismiss, Hide, Scroll, Open, Close key.Binding
	}
}

var (
	_ Dialog      = (*ReleaseNotes)(nil)
	_ HoverDialog = (*ReleaseNotes)(nil)
)

// NewReleaseNotes creates the release notes dialog for version, whose notes
// are the Markdown body of its release at url. With showNotes the notes are
// shown right away instead of the prompt offering them.
func NewReleaseNotes(com *common.Common, version, notes, url string, showNotes bool) *ReleaseNotes {
	r := &ReleaseNotes{
		com:       com,
		version:   strings.TrimPrefix(version, "v"),
		notes:     newNotesView(com, notes),
		url:       url,
		showNotes: showNotes,
	}
	r.help = help.New()
	r.help.Styles = com.Styles.DialogHelpStyles()

	r.keyMap.Choose = key.NewBinding(key.WithKeys("left", "right"), key.WithHelp("←/→", "choose"))
	r.keyMap.Next = key.NewBinding(key.WithKeys("right", "tab"))
	r.keyMap.Prev = key.NewBinding(key.WithKeys("left", "shift+tab"))
	r.keyMap.Select = key.NewBinding(key.WithKeys("enter", "space"), key.WithHelp("enter", "select"))
	r.keyMap.Show = key.NewBinding(key.WithKeys("s", "S"), key.WithHelp("s", "show"))
	r.keyMap.Dismiss = key.NewBinding(key.WithKeys("d", "D"), key.WithHelp("d", "dismiss"))
	r.keyMap.Hide = key.NewBinding(key.WithKeys("n", "N"), key.WithHelp("n", "never show again"))
	r.keyMap.Scroll = upDownKey("scroll")
	r.keyMap.Open = key.NewBinding(key.WithKeys("o", "O"), key.WithHelp("o", "open on GitHub"))
	r.keyMap.Close = escKey("close")
	return r
}

// ID implements [Dialog].
func (*ReleaseNotes) ID() string {
	return ReleaseNotesID
}

// HandlesHover implements [HoverDialog].
func (r *ReleaseNotes) HandlesHover() bool {
	return !r.showNotes
}

// HandleMsg implements [Dialog].
func (r *ReleaseNotes) HandleMsg(msg tea.Msg) Action {
	switch msg := msg.(type) {
	case tea.MouseMotionMsg:
		r.hoverX, r.hoverY = msg.X, msg.Y
	case tea.MouseClickMsg:
		if r.showNotes || msg.Button != tea.MouseLeft {
			return nil
		}
		if idx := common.HitButtonIndex(r.compositor, msg.X, msg.Y); idx >= 0 {
			return r.choose(idx)
		}
	case common.CoalescedWheelMsg:
		if r.showNotes {
			r.notes.update(tea.MouseWheelMsg(msg.Mouse))
		}
	case tea.KeyPressMsg:
		if key.Matches(msg, r.keyMap.Close) {
			return ActionClose{}
		}
		if r.showNotes {
			if key.Matches(msg, r.keyMap.Open) {
				return ActionCmd{openURL(r.url)}
			}
			r.notes.update(msg)
			return nil
		}
		switch {
		case key.Matches(msg, r.keyMap.Next):
			r.selected = (r.selected + 1) % len(releaseNotesButtons)
		case key.Matches(msg, r.keyMap.Prev):
			r.selected = (r.selected + len(releaseNotesButtons) - 1) % len(releaseNotesButtons)
		case key.Matches(msg, r.keyMap.Select):
			return r.choose(r.selected)
		case key.Matches(msg, r.keyMap.Show):
			return r.choose(releaseNotesShow)
		case key.Matches(msg, r.keyMap.Dismiss):
			return r.choose(releaseNotesDismiss)
		case key.Matches(msg, r.keyMap.Hide):
			return r.choose(releaseNotesHide)
		}
	}
	return nil
}

func (r *ReleaseNotes) choose(button int) Action {
	switch button {
	case releaseNotesShow:
		r.showNotes = true
		r.compositor = nil
		return nil
	case releaseNotesHide:
		return ActionHideReleaseNotes{}
	default:
		return ActionClose{}
	}
}

// openURL opens url in the browser.
func openURL(url string) tea.Cmd {
	if url == "" {
		return nil
	}
	return func() tea.Msg {
		_ = browser.OpenURL(url)
		return nil
	}
}

// Draw implements [Dialog].
func (r *ReleaseNotes) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	if r.showNotes {
		r.drawNotes(scr, area)
	} else {
		r.drawPrompt(scr, area)
	}
	return nil
}

func (r *ReleaseNotes) drawPrompt(scr uv.Screen, area uv.Rectangle) {
	t := r.com.Styles
	rs := t.Dialog.ReleaseNotes
	width := max(0, min(releaseNotesPromptWidth, area.Dx()))
	innerWidth := max(0, width-t.Dialog.View.GetHorizontalFrameSize())
	text := lipgloss.NewStyle().Width(innerWidth).Padding(0, 1)

	headline := rs.Headline.Render("Crush ") + rs.Version.Render("v"+r.version) + rs.Headline.Render(" is here!")
	body := rs.Body.Render("Take a quick look at what changed in this release.")

	opts := make([]common.ButtonOpts, len(releaseNotesButtons))
	for i, label := range releaseNotesButtons {
		opts[i] = common.ButtonOpts{Text: label, Selected: i == r.selected}
	}
	if hovered := common.HitButtonIndex(r.compositor, r.hoverX, r.hoverY); hovered >= 0 {
		opts[hovered].Hovered = true
	}
	spacing := "  "
	if lipgloss.Width(common.ButtonGroup(t, opts, spacing)) > innerWidth-2 {
		spacing = "\n"
	}

	rc := NewRenderContext(t, width)
	rc.Title = "What's New"
	rc.Gap = 1
	rc.AddPart(text.Render(headline + "\n" + body))
	rc.AddPart(text.Render(common.ButtonGroup(t, opts, spacing)))
	rc.Help = renderDialogHelp(t, &r.help, r, innerWidth)
	view := rc.Render()

	DrawCenter(scr, area, view)
	w, h := lipgloss.Size(view)
	center := common.CenterRect(area, min(w, area.Dx()), min(h, area.Dy()))
	r.compositor = buttonHitLayers(t, view, opts, center.Min.X, center.Min.Y)
}

// buttonHitLayers finds each button in the rendered view and returns a
// compositor with one hit layer per button, offset by the view's origin.
// Buttons cut off by a small screen get no layer. The search starts at the
// bottom, where the buttons are, so text above that happens to read like a
// button is not mistaken for one.
func buttonHitLayers(t *styles.Styles, view string, opts []common.ButtonOpts, x, y int) *lipgloss.Compositor {
	lines := strings.Split(ansi.Strip(view), "\n")
	var layers []*lipgloss.Layer
	for i, o := range opts {
		label := ansi.Strip(common.Button(t, o))
		for row, line := range slices.Backward(lines) {
			if before, _, ok := strings.Cut(line, label); ok {
				w := ansi.StringWidth(label)
				layers = append(layers, lipgloss.NewLayer(strings.Repeat(" ", w)).
					X(x+ansi.StringWidth(before)).Y(y+row).ID(fmt.Sprintf("btn_%d", i)))
				break
			}
		}
	}
	return lipgloss.NewCompositor(layers...)
}

func (r *ReleaseNotes) drawNotes(scr uv.Screen, area uv.Rectangle) {
	t := r.com.Styles
	width := max(0, min(releaseNotesMaxWidth, area.Dx()))
	innerWidth := max(0, width-t.Dialog.View.GetHorizontalFrameSize())

	rc := NewRenderContext(t, width)
	rc.Title = "Crush v" + r.version
	rc.Gap = 1
	rc.Help = renderDialogHelp(t, &r.help, r, innerWidth)
	// Leave a row above and below so long notes do not touch the screen
	// edges.
	rc.AddPart(r.notes.view(innerWidth, area.Dy()-rc.ChromeHeight()-2))
	DrawCenter(scr, area, rc.Render())
}

// notesView shows release notes, rendered as Markdown, in a view that
// scrolls.
type notesView struct {
	com           *common.Common
	notes         string
	viewport      viewport.Model
	renderedWidth int
}

func newNotesView(com *common.Common, notes string) notesView {
	return notesView{
		com:      com,
		notes:    strings.TrimSpace(strings.ReplaceAll(notes, "\r\n", "\n")),
		viewport: viewport.New(),
	}
}

// update scrolls the notes with keys and the mouse wheel.
func (n *notesView) update(msg tea.Msg) {
	n.viewport, _ = n.viewport.Update(msg)
}

// view renders the notes width columns wide, with a scrollbar, and at most
// maxHeight rows tall.
func (n *notesView) view(width, maxHeight int) string {
	// One column for the scrollbar.
	viewWidth := max(1, width-1)
	if n.renderedWidth != viewWidth {
		n.renderedWidth = viewWidth
		n.viewport.SetWidth(viewWidth)
		// Inset the text from the border like the title and help.
		notes := n.render(max(1, viewWidth-2))
		n.viewport.SetContent(lipgloss.NewStyle().PaddingLeft(1).Render(notes))
	}
	height := max(1, min(n.viewport.TotalLineCount(), maxHeight))
	n.viewport.SetHeight(height)
	return joinScrollbar(n.com.Styles, n.viewport.View(), height, n.viewport.TotalLineCount(), height, n.viewport.YOffset())
}

func (n *notesView) render(width int) string {
	if n.notes == "" {
		return n.com.Styles.Dialog.ReleaseNotes.Body.Render("This release has no notes.")
	}
	md := common.MarkdownRenderer(n.com.Styles, width)
	mu := common.LockMarkdownRenderer(md)
	mu.Lock()
	out, err := md.Render(n.notes)
	mu.Unlock()
	if err != nil {
		return n.notes
	}
	return strings.Trim(out, "\n")
}

// ShortHelp implements [help.KeyMap].
func (r *ReleaseNotes) ShortHelp() []key.Binding {
	if r.showNotes {
		bindings := []key.Binding{r.keyMap.Scroll, r.keyMap.Close}
		if r.url != "" {
			bindings = append(bindings, r.keyMap.Open)
		}
		return bindings
	}
	return dialogHelp(r.keyMap.Select, escKey("dismiss"), r.keyMap.Choose)
}

// FullHelp implements [help.KeyMap].
func (r *ReleaseNotes) FullHelp() [][]key.Binding {
	return [][]key.Binding{r.ShortHelp()}
}
