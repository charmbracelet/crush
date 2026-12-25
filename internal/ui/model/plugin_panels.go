package model

import (
	"cmp"
	"image"
	"math/rand"
	"reflect"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/ui/anim"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/nodes"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

const (
	// panelShare bounds the panels above and below everything and around the
	// input: all of them together get at most one row in this many.
	panelShare = 3
	// panelMinChat and panelMinLanding are the rows that panels always leave
	// the chat and what Crush itself has on the start screen.
	panelMinChat    = 6
	panelMinLanding = 4
	// panelGap is the space between segments of the status line.
	panelGap = 2
	// panelMinColumn is how narrow the columns of the details in compact mode
	// get before the panels among them start another row.
	panelMinColumn = 18
	// panelMaxRows bounds what a panel can show, however much the plugin
	// comes up with, because the layout goes over it for every frame.
	panelMaxRows = 1000
)

// pluginScreen is what the Lua plugins did to the main screen, as of the last
// pluginsChangedMsg. The zero value leaves it as it is.
type pluginScreen struct {
	panels       []*pluginPanel // in the order they show up
	hidden       lua.HiddenParts
	placeholders lua.Placeholders
	// topRows is how many rows panels take above everything else, and
	// chatTopRows is the same as of when the chat was last sized.
	topRows, chatTopRows int
}

// pluginPanel is a panel of a Lua plugin and where the last layout put it.
type pluginPanel struct {
	*lua.Panel
	block *nodes.Block

	// viewWidth and viewHeight are what the view was last asked to fill. The
	// height is 0 when the view decides on it.
	viewWidth, viewHeight int
	// content is what the view shows, and want how many rows the panel would
	// like to have for it.
	content string
	want    int
	// rows is how many it got, 0 while it doesn't show, and text is what is
	// in them. A frame draws just that: by then the plugin may have something
	// new, which the layout didn't make room for.
	rows int
	text string
	// area is where the panel is, counted from origin on the screen, and
	// visible the part of the screen where the user sees it.
	area    image.Rectangle
	origin  image.Point
	visible image.Rectangle
}

// syncPluginScreen takes over what the Lua plugins registered. The caller
// updates the layout.
func (m *UI) syncPluginScreen() {
	plugins := m.com.Workspace.Plugins()
	if plugins.Reloading() {
		// Panels must not go away that come back at once.
		return
	}
	s := &m.pluginScreen
	old := s.panels
	s.panels = nil
	for _, panel := range plugins.Panels() {
		i := slices.IndexFunc(old, func(p *pluginPanel) bool { return p.Panel == panel })
		if i < 0 {
			// These are as wide as what they show.
			snug := panel.Region == lua.RegionStatus || panel.Region == lua.RegionOverlay && panel.Width == 0
			s.panels = append(s.panels, &pluginPanel{Panel: panel, block: nodes.NewBlock(panel.View, snug)})
			continue
		}
		s.panels = append(s.panels, old[i])
	}
	s.hidden = plugins.Hidden()
	m.setEditorPrompt(m.permModeCached())
	m.setWorkingLook(plugins.Working())
	if texts := plugins.Placeholders(); !reflect.DeepEqual(texts, s.placeholders) {
		s.placeholders = texts
		m.randomizePlaceholders()
	}
}

// hides reports whether a Lua plugin hid a part of the main screen, which has
// one of the names of crush.ui.hide. Setting up Crush always looks the same.
func (m *UI) hides(part string) bool {
	return (m.state == uiLanding || m.state == uiChat) && m.pluginScreen.hidden.Has(part)
}

// hasPanels reports whether plugins have panels in a region that the terminal
// is large enough for.
func (m *UI) hasPanels(region lua.Region) bool {
	return slices.ContainsFunc(m.pluginScreen.panels, func(p *pluginPanel) bool {
		return p.Region == region && p.fits(m.width, m.height)
	})
}

// hidesHelpRow reports whether nothing is left of the row with the help, so
// that others can have it. Messages then go to the margin below.
func (m *UI) hidesHelpRow() bool {
	return m.hides("help.keys") && m.hides("help.mode") && !m.hasPanels(lua.RegionStatus)
}

// hidesSidebar reports whether nothing is left of the sidebar. When plugins
// hide it and put panels there, those are what it shows.
func (m *UI) hidesSidebar() bool {
	return m.hides("sidebar") && !m.hasPanels(lua.RegionSidebar)
}

// pickText returns one of the texts at random.
func pickText(texts, fallback []string) string {
	if len(texts) == 0 {
		texts = fallback
	}
	return texts[rand.Intn(len(texts))]
}

// setWorkingLook has the spinners show what a Lua plugin wants while the
// model works.
func (m *UI) setWorkingLook(w lua.Working) {
	if w.Frames == nil && !w.HasText() {
		anim.SetLook(nil)
		return
	}
	look := &anim.Look{}
	if w.Frames != nil {
		// Each picture stays for a whole number of ticks, so that all of
		// them stay equally long.
		ticks := max(1, int64((w.Interval+anim.FrameInterval()/2)/anim.FrameInterval()))
		var frames []string
		var tokens *styles.Tokens
		look.Frame = func() string {
			if t := m.com.Styles; frames == nil || tokens != t.Tokens {
				frames, tokens = workingFrames(t, w.Frames), t.Tokens
			}
			if len(frames) == 0 {
				return ""
			}
			tick := m.animClock.clock().UnixNano() / int64(anim.FrameInterval())
			return frames[tick/ticks%int64(len(frames))]
		}
	}
	if w.HasText() {
		look.Text = func() string {
			text := w.Text(int(common.TurnTime(m.currentSessionID()).Seconds()))
			return nodes.RenderSnug(m.com.Styles, text, max(m.layout.main.Dx(), 1), 1)
		}
	}
	anim.SetLook(look)
}

// workingFrames draws the pictures of an animation, all as wide as the widest,
// so that the text next to them stands still.
func workingFrames(t *styles.Styles, list []*lua.Node) []string {
	const maxWidth = 40
	frames := make([]string, len(list))
	width := 0
	for i, node := range list {
		frames[i] = nodes.RenderSnug(t, node, maxWidth, 1)
		width = max(width, lipgloss.Width(frames[i]))
	}
	for i, frame := range frames {
		frames[i] = frame + strings.Repeat(" ", width-lipgloss.Width(frame))
	}
	return frames
}

// fits reports whether the terminal is large enough for the panel.
func (p *pluginPanel) fits(width, height int) bool {
	return width >= p.MinWidth && height >= p.MinHeight
}

// frameSize is how many columns and rows of the panel its border and title
// take.
func (p *pluginPanel) frameSize() (cols, rows int) {
	switch {
	case p.Border:
		return 4, 2
	case p.Title == "":
		return 0, 0
	case p.Region == lua.RegionSidebar:
		// There, a blank line follows the title.
		return 0, 2
	}
	return 0, 1
}

// minRows is how many rows the panel needs to show anything.
func (p *pluginPanel) minRows() int {
	_, rows := p.frameSize()
	return rows + 1
}

// visibleRows is how many rows of a view that decides on its height anyone can
// see on a screen with so many. Only the sidebar scrolls.
func (p *pluginPanel) visibleRows(screen int) int {
	switch {
	case p.Region == lua.RegionOverlay && p.Width == 0:
		return panelMaxRows // It is as wide as the widest of these.
	case p.Region == lua.RegionSidebar:
		screen = panelMaxRows
	}
	if p.MaxHeight > 0 {
		_, rows := p.frameSize()
		screen = min(screen, p.MaxHeight-rows)
	}
	return min(max(screen, 1), panelMaxRows)
}

// viewArea is the part of the panel's area that the view fills.
func (p *pluginPanel) viewArea() image.Rectangle {
	cols, rows := p.frameSize()
	area := p.area
	if p.Border {
		return image.Rect(area.Min.X+cols/2, area.Min.Y+1, area.Max.X-cols/2, area.Max.Y-1)
	}
	area.Min.Y += rows
	return area
}

// measure draws what the view shows and works out how many rows the panel
// wants when it is width cells wide, which is none if there is nothing to
// show.
func (p *pluginPanel) measure(t *styles.Styles, width int) {
	cols, rows := p.frameSize()
	p.content, p.want = "", 0
	if p.viewWidth = width - cols; p.viewWidth <= 0 {
		return
	}
	if p.Height > 0 && p.viewHeight == 0 {
		p.viewHeight = max(p.Height-rows, 1)
	}
	// This keeps asking for the height the panel last got. Going back and
	// forth between that and the one it wants would redraw it every time.
	p.content = firstRows(p.block.Render(t, p.viewWidth, p.viewHeight), panelMaxRows)
	if p.content == "" {
		return
	}
	p.want = p.Height
	if p.want == 0 {
		p.want = rows + lipgloss.Height(p.content)
		if p.MaxHeight > 0 {
			p.want = min(p.want, p.MaxHeight)
		}
	}
	p.want = max(p.want, p.minRows())
}

// firstRows returns up to n lines of text.
func firstRows(text string, n int) string {
	end := -1
	for range n {
		next := strings.IndexByte(text[end+1:], '\n')
		if next < 0 {
			return text
		}
		end += next + 1
	}
	return text[:max(end, 0)]
}

// fill draws the panel into width by rows cells. heading draws its title if
// it has one but no border.
func (p *pluginPanel) fill(t *styles.Styles, width, rows int, heading func(t *styles.Styles, title string, width int) string) {
	_, frameRows := p.frameSize()
	height := rows - frameRows
	if p.Height > 0 && p.viewHeight != height {
		p.viewHeight = height
		p.content = p.block.Render(t, p.viewWidth, height)
	}
	lines := strings.Split(firstRows(p.content, height), "\n")
	for len(lines) < height {
		lines = append(lines, "")
	}
	switch {
	case p.Border:
		lines = p.frame(t, lines, width)
	case p.Title != "":
		title := make([]string, frameRows)
		title[0] = heading(t, p.Title, width)
		lines = append(title, lines...)
	}
	p.rows, p.text = rows, strings.Join(lines, "\n")
}

// panelHeading draws the title of a panel like the headings of Crush's own
// sections, and panelSection adds the line that follows them in the sidebar.
func panelHeading(t *styles.Styles, title string, width int) string {
	return t.Resource.Heading.Render(ansi.Truncate(title, max(width, 0), "…"))
}

func panelSection(t *styles.Styles, title string, width int) string {
	return common.Section(t, panelHeading(t, title, width), width)
}

// frame draws the border around lines, with the title set into its top.
func (p *pluginPanel) frame(t *styles.Styles, lines []string, width int) []string {
	border := lipgloss.RoundedBorder()
	style := lipgloss.NewStyle().Foreground(t.Tokens.Color("separator"))
	inner := width - 2
	top := style.Render(border.TopLeft + strings.Repeat(border.Top, inner) + border.TopRight)
	if room := inner - 4; p.Title != "" && room > 0 {
		title := " " + panelHeading(t, p.Title, room) + " "
		top = style.Render(border.TopLeft+border.Top) + title +
			style.Render(strings.Repeat(border.Top, inner-1-lipgloss.Width(title))+border.TopRight)
	}
	out := make([]string, 0, len(lines)+2)
	out = append(out, top)
	for _, line := range lines {
		line = ansi.Truncate(line, inner-2, "")
		pad := strings.Repeat(" ", inner-2-lipgloss.Width(line))
		out = append(out, style.Render(border.Left)+" "+line+pad+" "+style.Render(border.Right))
	}
	return append(out, style.Render(border.BottomLeft+strings.Repeat(border.Bottom, inner)+border.BottomRight))
}

// sharePanelRows gives the panels rows, first the fewest that each of them
// can do with, and then one by one until they have what they want. So a long
// list gives way before a single line does, and when there is not even room
// for all of them, the last ones are left out.
func sharePanelRows(panels []*pluginPanel, rows int) {
	for _, p := range panels {
		if least := p.minRows(); least <= rows {
			p.rows = least
			rows -= least
		}
	}
	for growing := true; growing; {
		growing = false
		for _, p := range panels {
			if rows > 0 && p.rows > 0 && p.rows < p.want {
				p.rows++
				rows--
				growing = true
			}
		}
	}
}

// layoutPanels makes room for the panels of the Lua plugins. They take rows
// from the main area only, so the editor keeps its size.
func (m *UI) layoutPanels(l *uiLayout) {
	s := &m.pluginScreen
	s.topRows = 0
	for _, p := range s.panels {
		p.rows, p.origin, p.visible = 0, image.Point{}, image.Rectangle{}
		p.block.Visible = p.visibleRows(l.area.Dy())
	}
	if len(s.panels) == 0 || m.state != uiLanding && m.state != uiChat {
		return
	}

	keep := panelMinChat
	if m.state == uiLanding {
		keep = panelMinLanding
	}
	screen, editor := l.area.Dx(), l.editor.Dx()
	rows := m.sizePanels(l, min(l.area.Dy()/panelShare, l.main.Dy()-keep), map[lua.Region]int{
		lua.RegionTop: screen, lua.RegionBottom: screen,
		lua.RegionAboveEditor: editor, lua.RegionBelowEditor: editor,
	})
	top, bottom := rows[lua.RegionTop], rows[lua.RegionBottom]
	above, below := rows[lua.RegionAboveEditor], rows[lua.RegionBelowEditor]
	s.topRows = top

	l.header = l.header.Add(image.Pt(0, top))
	l.main.Min.Y += top
	l.main.Max.Y -= bottom + below + above
	l.terminal = l.terminal.Sub(image.Pt(0, bottom+below+above))
	l.pills = l.pills.Sub(image.Pt(0, bottom+below+above))
	l.editor = l.editor.Sub(image.Pt(0, bottom+below))
	l.status = l.status.Sub(image.Pt(0, bottom))
	l.sidebar.Min.Y += top
	l.sidebar.Max.Y -= bottom
	l.sessionDetails = l.sessionDetails.Add(image.Pt(0, top))
	l.sessionDetails.Max.Y = max(l.sessionDetails.Min.Y, min(l.sessionDetails.Max.Y, l.status.Min.Y))
	if m.hasPanels(lua.RegionSidebar) && !l.sessionDetails.Empty() {
		// With more to show, the details can go on down to the input.
		l.sessionDetails.Max.Y = max(l.sessionDetails.Max.Y, l.editor.Min.Y-above)
	}

	m.stackPanels(lua.RegionTop, l.area.Min, screen)
	m.stackPanels(lua.RegionAboveEditor, l.editor.Min.Sub(image.Pt(0, above)), editor)
	m.stackPanels(lua.RegionBelowEditor, image.Pt(l.editor.Min.X, l.editor.Max.Y), editor)
	m.stackPanels(lua.RegionBottom, image.Pt(l.area.Min.X, l.area.Max.Y-bottom), screen)
	if m.state == uiLanding {
		m.layoutLandingPanels(l)
	}
	m.layoutStatusPanels(l)
	m.layoutOverlays(l)
}

// layoutLandingPanels puts panels under the logo of the start screen. There
// is no chat to leave room for, just what Crush shows there itself, unless a
// plugin hid that.
func (m *UI) layoutLandingPanels(l *uiLayout) {
	keep := panelMinLanding
	if m.hides("landing") {
		keep = 0
	}
	const margin = 1 // Below the logo, or the edge of the screen without it.
	rows := m.sizePanels(l, l.main.Dy()-margin-keep, map[lua.Region]int{lua.RegionLanding: l.main.Dx()})
	if taken := rows[lua.RegionLanding]; taken > 0 {
		m.stackPanels(lua.RegionLanding, l.main.Min.Add(image.Pt(0, margin)), l.main.Dx())
		l.main.Min.Y += margin + taken
	}
}

// sizePanels shares rows among the panels of the regions in widths, draws
// them that large, and returns how many rows each region took.
func (m *UI) sizePanels(l *uiLayout, rows int, widths map[lua.Region]int) map[lua.Region]int {
	var panels []*pluginPanel
	for _, p := range m.pluginScreen.panels {
		if widths[p.Region] > 0 && p.fits(l.area.Dx(), l.area.Dy()) {
			if p.measure(m.com.Styles, widths[p.Region]); p.want > 0 {
				panels = append(panels, p)
			}
		}
	}
	sharePanelRows(panels, rows)
	taken := make(map[lua.Region]int)
	for _, p := range panels {
		if p.rows > 0 {
			p.fill(m.com.Styles, widths[p.Region], p.rows, panelSection)
			taken[p.Region] += p.rows
		}
	}
	return taken
}

// stackPanels places the panels of a region below each other, from at down.
func (m *UI) stackPanels(region lua.Region, at image.Point, width int) {
	for _, p := range m.pluginScreen.panels {
		if p.Region == region && p.rows > 0 {
			p.place(image.Rect(at.X, at.Y, at.X+width, at.Y+p.rows))
			at.Y += p.rows
		}
	}
}

// place puts the panel into an area of the screen.
func (p *pluginPanel) place(area image.Rectangle) { p.area, p.visible = area, area }

// layoutStatusPanels puts segments at the ends of the status line. The help
// and the messages get the rest, which is at least half of it.
func (m *UI) layoutStatusPanels(l *uiLayout) {
	line := image.Rect(l.status.Min.X+1, l.status.Min.Y, l.status.Max.X-1, l.status.Min.Y+1)
	if !line.In(l.area) {
		return // The full help starts above a short terminal.
	}
	free := line.Dx() / 2
	var right []*pluginPanel
	for _, p := range m.pluginScreen.panels {
		if p.Region != lua.RegionStatus || free <= 0 || !p.fits(l.area.Dx(), l.area.Dy()) {
			continue
		}
		text, _, _ := strings.Cut(p.block.Render(m.com.Styles, free, 1), "\n")
		text = ansi.Truncate(strings.TrimRight(text, " "), free, "…")
		width := lipgloss.Width(text)
		if width == 0 {
			continue
		}
		free -= width + panelGap
		p.rows, p.text = 1, text
		p.place(image.Rect(line.Min.X, line.Min.Y, line.Min.X+width, line.Max.Y))
		if p.Right {
			right = append(right, p)
			continue
		}
		line.Min.X += width + panelGap
		l.status.Min.X = line.Min.X - badgeLeftInset
	}
	for _, p := range slices.Backward(right) {
		x := line.Max.X - p.area.Dx()
		p.place(image.Rect(x, line.Min.Y, line.Max.X, line.Max.Y))
		line.Max.X = x - panelGap
		l.status.Max.X = line.Max.X
	}
}

// layoutOverlays places the panels that float over the chat.
func (m *UI) layoutOverlays(l *uiLayout) {
	chat := l.main
	if m.state == uiChat {
		chat.Max.X -= m.chat.scrollbarCols()
	}
	for _, p := range m.pluginScreen.panels {
		if p.Region != lua.RegionOverlay || !p.fits(l.area.Dx(), l.area.Dy()) {
			continue
		}
		width := min(cmp.Or(p.Width, chat.Dx()/2), chat.Dx())
		p.measure(m.com.Styles, width)
		if p.Width == 0 {
			cols, _ := p.frameSize()
			content := max(lipgloss.Width(p.content), lipgloss.Width(p.Title)+2)
			width = min(width, content+cols)
		}
		// Some of the chat always stays readable next to a panel, or above
		// and below it.
		limit := chat.Dy()
		if width > chat.Dx()/2 {
			limit /= 2
		}
		rows := min(p.want, limit)
		if p.want == 0 || rows < p.minRows() {
			continue
		}
		p.fill(m.com.Styles, width, rows, panelSection)
		at := image.Rect(0, 0, width, rows).Add(image.Pt(
			anchored(p.Anchor, "left", "right", chat.Min.X, chat.Max.X-width, p.X),
			anchored(p.Anchor, "top", "bottom", chat.Min.Y, chat.Max.Y-rows, p.Y),
		))
		p.place(at)
	}
}

// anchored returns where along one axis an overlay starts, between first and
// last. The anchor names one of the two ends of the axis, or else the middle,
// and offset moves it on from there.
func anchored(anchor, start, end string, first, last, offset int) int {
	at := (first + last) / 2
	switch {
	case strings.Contains(anchor, start):
		at = first
	case strings.Contains(anchor, end):
		at = last
	}
	return max(first, min(at+offset, last))
}

// drawPanels draws the panels of the Lua plugins where the layout put them.
// Those in the sidebar are part of its content.
func (m *UI) drawPanels(scr uv.Screen) {
	for _, p := range m.pluginScreen.panels {
		if p.rows > 0 && p.Region != lua.RegionSidebar {
			uv.NewStyledString(cutLines(scr, p.text, p.area.Dx())).Draw(scr, p.area)
		}
	}
}

// cutLines cuts lines to width the way the terminal measures them. Drawing to
// an area does not stop a wide character on its edge from sticking out.
func cutLines(scr uv.Screen, text string, width int) string {
	method, ok := scr.WidthMethod().(ansi.Method)
	if !ok {
		return text
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = method.Truncate(line, width, "")
	}
	return strings.Join(lines, "\n")
}

// sidebarSlot is a section of the sidebar: one of Crush's own by name, or the
// panel of a plugin.
type sidebarSlot struct {
	name  string
	panel *pluginPanel
}

// sidebarSlots returns the sections of the sidebar in the order they show up,
// without those that plugins hid.
func (m *UI) sidebarSlots() []sidebarSlot {
	var slots []sidebarSlot
	addPanels := func(match func(p *pluginPanel) bool) {
		for _, p := range m.pluginScreen.panels {
			if p.Region == lua.RegionSidebar && match(p) && p.fits(m.width, m.height) {
				slots = append(slots, sidebarSlot{panel: p})
			}
		}
	}
	for _, name := range lua.SidebarSections {
		addPanels(func(p *pluginPanel) bool { return p.Before == name })
		if !m.hides("sidebar." + name) {
			slots = append(slots, sidebarSlot{name: name})
		}
		addPanels(func(p *pluginPanel) bool { return p.After == name })
	}
	return slots
}

// sidebarSections returns the sections of the sidebar with blank lines between
// them. own has Crush's, of which the empty ones are left out.
func (m *UI) sidebarSections(own map[string]string, width int) []string {
	var sections []string
	y := 0
	for _, slot := range m.sidebarSlots() {
		text := own[slot.name]
		if p := slot.panel; p != nil {
			p.measure(m.com.Styles, width)
			if p.want == 0 {
				continue
			}
			p.fill(m.com.Styles, width, p.want, panelSection)
			text = p.text
		}
		if text == "" {
			continue
		}
		if len(sections) > 0 {
			sections = append(sections, "")
			y++
		}
		rows := lipgloss.Height(text)
		if slot.panel != nil {
			slot.panel.area = image.Rect(0, y, width, y+rows)
		}
		sections = append(sections, text)
		y += rows
	}
	return sections
}

// showSidebarPanels records where on screen the panels in the sidebar are:
// its content starts at origin, and clip is what the user sees of it.
func (m *UI) showSidebarPanels(origin image.Point, clip image.Rectangle) {
	for _, p := range m.pluginScreen.panels {
		if p.Region == lua.RegionSidebar && p.rows > 0 {
			p.origin = origin
			p.visible = p.area.Add(origin).Intersect(clip)
		}
	}
}

// detailsSections lays out the sections of the sidebar in columns, for the
// details in compact mode. own draws Crush's, given a width and a number of
// items, and chrome is how many rows each of them needs besides its items.
func (m *UI) detailsSections(own map[string]func(width, maxItems int) string, width, height, chrome int) string {
	t := m.com.Styles
	arrange := func(cells []sidebarSlot) (columns, column int) {
		const maxColumn = 50
		mine := 0
		for _, cell := range cells {
			if cell.panel == nil {
				mine++
			}
		}
		columns = max(1, mine, min(len(cells), (width+1)/(panelMinColumn+1)))
		return columns, max(1, min(maxColumn, (width-(columns-1))/columns))
	}
	cells := slices.DeleteFunc(m.sidebarSlots(), func(s sidebarSlot) bool { return s.panel == nil && own[s.name] == nil })
	// Panels without anything to show get no column, which makes the others
	// wider. But all views get the width they would have if each of them
	// showed something. Otherwise, one that shows nothing in a narrow column
	// would be asked for both widths by turns, without end.
	_, viewColumn := arrange(cells)
	for _, cell := range cells {
		if cell.panel != nil {
			cell.panel.measure(t, viewColumn)
		}
	}
	cells = slices.DeleteFunc(cells, func(s sidebarSlot) bool { return s.panel != nil && s.panel.want == 0 })
	columns, column := arrange(cells)

	var rows []string
	y := 0
	for chunk := range slices.Chunk(cells, columns) {
		// The rows still to come share what is left, with a blank line in
		// between.
		left := (len(cells) - len(rows)*columns + columns - 1) / columns
		room := (height - y - (left - 1)) / left
		if room-chrome < 1 {
			break
		}
		var row []string
		for i, cell := range chunk {
			if i > 0 {
				row = append(row, " ")
			}
			if cell.panel == nil {
				row = append(row, own[cell.name](column, room-chrome))
				continue
			}
			p := cell.panel
			p.fill(t, viewColumn, max(min(p.want, room), p.minRows()), panelHeading)
			p.area = image.Rect(0, 0, viewColumn, p.rows).Add(image.Pt(i*(column+1), y))
			row = append(row, lipgloss.NewStyle().Width(column).Render(p.text))
		}
		text := lipgloss.NewStyle().MaxWidth(width).MaxHeight(room).Render(lipgloss.JoinHorizontal(lipgloss.Top, row...))
		rows = append(rows, text)
		y += lipgloss.Height(text) + 1
	}
	return strings.Join(rows, "\n\n")
}

// clickPanel gives a click to the panel of a Lua plugin under the pointer. It
// reports whether that takes the click, so that nothing behind it does.
//
// Positions count from 1 where the view starts. Its title and border are 0 on
// that side, and one more than the last cell on the other.
func (m *UI) clickPanel(msg tea.MouseClickMsg) bool {
	if len(m.pluginScreen.panels) == 0 || m.dialog.HasDialogs() {
		return false
	}
	at := image.Pt(msg.X, msg.Y)
	if m.activeTerminal != nil && (m.layout.terminal.Empty() || at.In(m.layout.terminal)) {
		return false
	}
	if popup, ok := m.completionsRect(); ok && at.In(popup) {
		return false
	}
	underDetails := m.state == uiChat && m.isCompact && m.detailsOpen && at.In(m.layout.sessionDetails)
	for _, p := range slices.Backward(m.pluginScreen.panels) {
		if !at.In(p.visible) || underDetails && p.Region != lua.RegionSidebar {
			continue
		}
		view := p.viewArea().Add(p.origin)
		x := max(0, min(at.X-view.Min.X+1, view.Dx()+1))
		y := max(0, min(at.Y-view.Min.Y+1, view.Dy()+1))
		taken := p.Click(x, y, msg.Button.String())
		if !taken && p.Region == lua.RegionSidebar {
			// The sidebar takes the focus as it does everywhere else.
			return false
		}
		if m.completionsOpen {
			m.closeCompletions()
		}
		m.lastActivation = activatedBy(msg)
		return true
	}
	return false
}

// keepChatRows holds the rows of a chat that is scrolled up in place while
// the panels above it grow or shrink.
func (m *UI) keepChatRows() {
	s := &m.pluginScreen
	moved := s.topRows - s.chatTopRows
	s.chatTopRows = s.topRows
	item, line := m.chat.ScrollPosition()
	if moved == 0 || m.chat.Follow() || item == 0 && line == 0 {
		return
	}
	list := m.chat.list
	list.ScrollBy(moved)
	if moved < 0 {
		return
	}
	// Scrolling down goes one row too far when it would end at the gap
	// between two messages. Scrolling up doesn't, so going back tells.
	list.ScrollBy(-moved)
	backItem, backLine := list.ScrollPosition()
	list.ScrollBy(moved)
	if backItem != item || backLine != line {
		list.ScrollBy(-1)
	}
}
