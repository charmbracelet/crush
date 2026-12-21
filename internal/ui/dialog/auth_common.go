package dialog

import (
	"image"
	"math"
	"slices"
	"strings"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// authDialogMaxWidth is the widest a sign-in dialog grows, frame included.
const authDialogMaxWidth = 60

// authBase is the state every sign-in dialog shares: the common UI
// context, the progress spinner and the help bar.
type authBase struct {
	com     *common.Common
	spinner spinner.Model
	help    help.Model
	link    authLink
	buttons dialogActionButtons
}

// Hover implements [HoverDialog]: the link or the button under the pointer
// lights up.
func (b *authBase) Hover(x, y int) bool {
	link := b.link.hover(x, y)
	return b.buttons.hover(x, y) || link
}

// newAuthBase sets up the shared sign-in state with its spinner drawn in
// spinnerStyle.
func newAuthBase(com *common.Common, spinnerStyle lipgloss.Style) authBase {
	h := help.New()
	h.Styles = com.Styles.DialogHelpStyles()
	return authBase{
		com: com,
		spinner: spinner.New(
			spinner.WithSpinner(spinner.Dot),
			spinner.WithStyle(spinnerStyle),
		),
		help: h,
	}
}

// tickSpinner advances the spinner and schedules its next frame.
func (b *authBase) tickSpinner(msg spinner.TickMsg) Action {
	var cmd tea.Cmd
	b.spinner, cmd = b.spinner.Update(msg)
	if cmd == nil {
		return nil
	}
	return ActionCmd{cmd}
}

// authWidths returns a sign-in dialog's total width for area, capped at
// maxWidth, and its inner width: what is left inside the frame.
func authWidths(t *styles.Styles, area uv.Rectangle, maxWidth int) (width, inner int) {
	width = max(0, min(maxWidth, area.Dx()-t.Dialog.View.GetHorizontalBorderSize()))
	return width, width - t.Dialog.View.GetHorizontalFrameSize()
}

// authFrame lays out a sign-in dialog width cells wide and at most
// height rows tall: the title, the body parts and the help line on the
// dialog frame. During onboarding there is no frame, so the title is
// plain text instead of the gradient title bar, and an empty title is
// left out. When the parts are taller than the room left, they are fit
// to it (see fitAuthParts) so the help line and border stay on screen.
// The returned cursor is the one carried by a part, relative to the
// whole view, or nil when that part's row was cut.
func authFrame(t *styles.Styles, width, height int, title string, parts []authPart, help string, onboarding bool) (string, *tea.Cursor) {
	rc := NewRenderContext(t, width)
	rc.IsOnboarding = onboarding
	if !onboarding {
		rc.Title = title
	} else if title != "" {
		rc.AddPart(t.Dialog.PrimaryText.Render(title))
	}
	rc.Help = help
	origin := nextPartOrigin(rc)
	body, cur := fitAuthParts(parts, height-rc.ChromeHeight())
	if cur != nil {
		cur.X += origin.X
		cur.Y += origin.Y
	}
	rc.AddPart(body)
	return rc.Render(), cur
}

// authWholeHeight returns how tall authFrame draws a dialog with a given
// help when nothing has to give way.
func authWholeHeight(t *styles.Styles, width int, title string, parts []authPart, onboarding bool) func(help string) int {
	return func(help string) int {
		view, _ := authFrame(t, width, math.MaxInt32, title, parts, help, onboarding)
		return lipgloss.Height(view)
	}
}

// authPartKind says how a sign-in body part gives way on a short screen.
type authPartKind int

const (
	// authText is kept whole unless nothing else is left to shed.
	authText authPartKind = iota
	// authGap is one blank spacer row, dropped when short.
	authGap
	// authClip is cut down to as little as one row, ending in an
	// ellipsis, such as a long URL broken over several lines.
	authClip
	// authBox is a block drawn at a given height that shrinks toward
	// authBoxMinHeight, such as the device code box.
	authBox
)

// authBoxMinHeight is the shortest an authBox part shrinks to: its
// content with one row of padding above and below.
const authBoxMinHeight = 3

// authPart is one piece of a sign-in dialog body.
type authPart struct {
	kind authPartKind
	text string
	// height and render draw an authBox part at a given height.
	height int
	render func(height int) string
	// cur, relative to text, is the cursor of an input in this part.
	cur *tea.Cursor
}

// authGapPart is one blank spacer row.
func authGapPart() authPart { return authPart{kind: authGap} }

// authTextPart is text kept whole while anything else can give way.
func authTextPart(text string) authPart { return authPart{text: text} }

// authClipPart is text that can be cut to one row with an ellipsis.
func authClipPart(text string) authPart { return authPart{kind: authClip, text: text} }

// joinAuthParts renders parts one below the other, as they are drawn when
// there is room for all of them.
func joinAuthParts(parts []authPart) string {
	s, _ := fitAuthParts(parts, -1)
	return s
}

// authGapOrder lists the indexes of the blank spacers in parts in the
// order they are dropped: those between content from the bottom up,
// then the trailing ones, then the leading ones.
func authGapOrder(parts []authPart) []int {
	isText := func(p authPart) bool { return p.kind != authGap }
	first := slices.IndexFunc(parts, isText)
	if first < 0 {
		first = len(parts)
	}
	last := len(parts) - 1
	for last >= 0 && parts[last].kind == authGap {
		last--
	}
	var order []int
	for i := last; i > first; i-- {
		if parts[i].kind == authGap {
			order = append(order, i)
		}
	}
	for i := len(parts) - 1; i > max(last, first-1); i-- {
		order = append(order, i)
	}
	for i := first - 1; i >= 0; i-- {
		order = append(order, i)
	}
	return order
}

// fitAuthParts renders parts one below the other in at most rows rows
// and returns the cursor of the part that has one, relative to the
// result. rows < 0 means no limit. Parts too tall for rows give way in
// order: boxes shrink toward authBoxMinHeight, blank spacers go one at
// a time (those between content first, then the ones at the bottom,
// then at the top), clippable parts are cut from the last one up, and
// finally the body is cut at the bottom. The cursor is nil once its row
// is cut.
func fitAuthParts(parts []authPart, rows int) (string, *tea.Cursor) {
	parts = slices.Clone(parts)
	for i, p := range parts {
		if p.kind == authBox {
			parts[i].text = p.render(p.height)
		}
	}
	dropped := make([]bool, len(parts))
	over := func() int {
		if rows < 0 {
			return 0
		}
		h := 0
		for i, p := range parts {
			if !dropped[i] {
				h += lipgloss.Height(p.text)
			}
		}
		return h - rows
	}

	for i, p := range parts {
		if cut := min(over(), p.height-authBoxMinHeight); p.kind == authBox && cut > 0 {
			parts[i].height -= cut
			parts[i].text = p.render(parts[i].height)
		}
	}

	for _, i := range authGapOrder(parts) {
		if over() <= 0 {
			break
		}
		dropped[i] = true
	}
	kept := parts[:0]
	for i, p := range parts {
		if !dropped[i] {
			kept = append(kept, p)
		}
	}
	parts, dropped = kept, dropped[:len(kept)]
	clear(dropped)

	for i := len(parts) - 1; i >= 0; i-- {
		o := over()
		if o <= 0 {
			break
		}
		if h := lipgloss.Height(parts[i].text); parts[i].kind == authClip && h > 1 {
			parts[i].text = clampDialogLines(parts[i].text, max(1, h-o))
		}
	}

	var (
		texts []string
		cur   *tea.Cursor
		y     int
	)
	for _, p := range parts {
		if p.cur != nil {
			c := *p.cur
			c.Y += y
			cur = &c
		}
		texts = append(texts, p.text)
		y += lipgloss.Height(p.text)
	}
	body := lipgloss.JoinVertical(lipgloss.Left, texts...)
	if len(texts) == 0 {
		body = ""
	}
	if rows >= 0 && lipgloss.Height(body) > rows {
		body = clampDialogLines(body, rows)
		if cur != nil && cur.Y >= rows {
			cur = nil
		}
	}
	return body, cur
}

// nextPartOrigin is where the next part added to rc lands in its rendered
// view: below the title and the parts so far, inside the frame. It
// assumes no gap between parts, as the sign-in dialogs use.
func nextPartOrigin(rc *RenderContext) image.Point {
	above := *rc
	above.IsOnboarding = true
	above.Help = ""
	origin := tea.NewCursor(0, 0)
	if s := above.Render(); s != "" {
		origin.Y = lipgloss.Height(s)
	}
	if !rc.IsOnboarding {
		origin = offsetByFrame(rc.ViewStyle, origin)
	}
	return image.Pt(origin.X, origin.Y)
}

// offsetByFrame moves cur, relative to the content of a block drawn in
// style, to be relative to the block itself: past its top and left
// margin, border and padding.
func offsetByFrame(style lipgloss.Style, cur *tea.Cursor) *tea.Cursor {
	if cur == nil {
		return nil
	}
	cur.X += style.GetMarginLeft() + style.GetBorderLeftSize() + style.GetPaddingLeft()
	cur.Y += style.GetMarginTop() + style.GetBorderTopSize() + style.GetPaddingTop()
	return cur
}

// authDraw places a rendered sign-in dialog: bottom left during
// onboarding, centered otherwise, and returns where. cur, relative to the
// view, is moved with it.
func authDraw(scr uv.Screen, area uv.Rectangle, view string, cur *tea.Cursor, onboarding bool) uv.Rectangle {
	if onboarding {
		return DrawOnboardingCursor(scr, area, view, cur)
	}
	return DrawCenterCursor(scr, area, view, cur)
}

// authLink is the link a sign-in dialog shows for its browser step. The
// terminal cannot open it on a click while the UI reports the mouse, so
// the dialog does: it finds the link where it was drawn and lights it
// under the pointer.
type authLink struct {
	spans   []image.Rectangle // the linked cells, a run per row
	x, y    int               // where the pointer last was
	pressed common.ButtonPress
}

// draw finds the linked cells in box on scr and lights them as the pointer
// lights anything while it is on them, or while a press held on them is
// still there. A link that would do nothing is left alone: live is false.
func (l *authLink) draw(scr uv.Screen, t *styles.Styles, box image.Rectangle, live bool) {
	l.spans = l.spans[:0]
	if !live {
		return
	}
	for y := box.Min.Y; y < box.Max.Y; y++ {
		for x := box.Min.X; x < box.Max.X; x++ {
			if c := scr.CellAt(x, y); c == nil || c.Link.URL == "" {
				continue
			}
			if n := len(l.spans); n > 0 && l.spans[n-1].Max == image.Pt(x, y+1) {
				l.spans[n-1].Max.X++
			} else {
				l.spans = append(l.spans, image.Rect(x, y, x+1, y+1))
			}
		}
	}
	hovered, pressed := l.on(l.x, l.y), l.pressed.Lit() == 0
	for _, r := range l.spans {
		switch {
		case pressed:
			common.PaintPress(scr, t, r)
		case hovered:
			common.PaintHover(scr, t, r)
		}
	}
}

// on reports whether x, y is on the link.
func (l *authLink) on(x, y int) bool {
	p := image.Pt(x, y)
	for _, r := range l.spans {
		if p.In(r) {
			return true
		}
	}
	return false
}

// hover follows the pointer to x, y and reports whether that lights the
// link or puts it out.
func (l *authLink) hover(x, y int) bool {
	was := l.on(l.x, l.y)
	l.x, l.y = x, y
	return l.on(x, y) != was
}

// clicked follows a press, held motion or release of the pointer, and
// reports whether msg opens the link: a release on it that ends a left
// press on it.
func (l *authLink) clicked(msg tea.Msg) bool {
	switch msg := msg.(type) {
	case tea.MouseClickMsg:
		if msg.Button == tea.MouseLeft {
			l.pressed.Press(l.button(msg.X, msg.Y))
		}
	case tea.MouseMotionMsg:
		l.pressed.Point(l.button(msg.X, msg.Y))
	case tea.MouseReleaseMsg:
		return l.pressed.Release(msg.Button, l.button(msg.X, msg.Y)) >= 0
	}
	return false
}

// button returns 0 when x, y is on the link, which is the only button, or
// -1.
func (l *authLink) button(x, y int) int {
	if l.on(x, y) {
		return 0
	}
	return -1
}

// authEscKey is esc in a sign-in dialog: it cancels while a sign-in is
// still running, and once it is done (signed in, failed, or never
// started) there is nothing left to cancel, so it just exits.
func authEscKey(done bool) key.Binding {
	if done {
		return CloseKey
	}
	return cancelKey
}

// finishKey acknowledges a finished sign-in. Enter and esc both do it,
// since moving on is all that is left.
func finishKey(label string) key.Binding {
	return key.NewBinding(
		key.WithKeys("enter", "ctrl+y", "esc", "alt+esc"),
		key.WithHelp("enter", label),
	)
}

// authSpinnerLine renders a sign-in progress row: the spinner followed by
// msg, sized to width and inset by one cell.
func authSpinnerLine(t *styles.Styles, sp spinner.Model, width int, msg string) string {
	status := t.Dialog.OAuth.StatusText
	return status.
		Width(width).
		Padding(0, 1).
		Render(t.Dialog.OAuth.Success.Render(sp.View()) + status.Render(msg))
}

// authSuccessParts is the sign-in confirmation, sized to width and
// inset by one cell, between blank rows.
func authSuccessParts(t *styles.Styles, width int) []authPart {
	return []authPart{
		authGapPart(),
		authTextPart(t.Dialog.OAuth.Success.Width(width).Padding(0, 1).Render("Authentication successful!")),
		authGapPart(),
	}
}

// authErrorParts is a failed sign-in: an "Authentication failed." header
// and, when there is one, the reason below it, flattened onto one line
// and wrapped to width. Both are inset by one cell and framed by blank
// lines; the reason is cut short with an ellipsis when there is no room.
func authErrorParts(t *styles.Styles, width int, reason string) []authPart {
	header := t.Dialog.OAuth.ErrorText.
		Width(width).
		Padding(0, 1).
		Render("Authentication failed.")
	reason = strings.Join(strings.Fields(reason), " ")
	if reason == "" {
		return []authPart{authGapPart(), authTextPart(header), authGapPart()}
	}
	detail := t.Dialog.OAuth.StatusText.
		Width(width).
		Padding(0, 1).
		Render(reason)
	return []authPart{authGapPart(), authTextPart(header), authGapPart(), authClipPart(detail), authGapPart()}
}

// authErrorBlock renders authErrorParts with room for all of it.
func authErrorBlock(t *styles.Styles, width int, reason string) string {
	return joinAuthParts(authErrorParts(t, width, reason))
}

// authInputParts is a text input drawn in the dialog's input style,
// view being its rendered line and cur its cursor, with the style's
// blank rows above and below as spacers that give way when short.
func authInputParts(t *styles.Styles, view string, cur *tea.Cursor) []authPart {
	style := t.Dialog.InputPrompt.UnsetMarginTop().UnsetMarginBottom()
	part := authTextPart(style.Render(view))
	part.cur = offsetByFrame(style, cur)
	var parts []authPart
	for range t.Dialog.InputPrompt.GetMarginTop() {
		parts = append(parts, authGapPart())
	}
	parts = append(parts, part)
	for range t.Dialog.InputPrompt.GetMarginBottom() {
		parts = append(parts, authGapPart())
	}
	return parts
}

// errText is the message of err, or "" when there is none.
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// authLinkBlock renders url as a hyperlink broken to fit width, inset by
// one cell, with label on the line above when there is one. id names the
// hyperlink so terminals treat its lines as one link. An empty url
// renders nothing.
func authLinkBlock(t *styles.Styles, width int, url, id, label string) string {
	if url == "" {
		return ""
	}
	const inset = 1
	text := wrappedLink(t.Dialog.OAuth.Link, url, "id="+id, width-2*inset)
	style := lipgloss.NewStyle()
	if label != "" {
		text = label + "\n" + text
		style = t.Dialog.OAuth.StatusText
	}
	return style.Width(width).Padding(0, inset).Render(text)
}

// wrappedLink renders url in style as a hyperlink broken at fixed
// character widths of at most width cells, rather than at hyphens, so it
// reads as one unbroken token. Each line carries its own hyperlink to
// the full URL, so clicking any of them opens it. params are the OSC 8
// hyperlink parameters, such as "id=oauth-verify".
func wrappedLink(style lipgloss.Style, url, params string, width int) string {
	link := style.Hyperlink(url, params)
	lines := strings.Split(ansi.Hardwrap(url, max(1, width), false), "\n")
	for i, line := range lines {
		lines[i] = link.Render(line)
	}
	return strings.Join(lines, "\n")
}
