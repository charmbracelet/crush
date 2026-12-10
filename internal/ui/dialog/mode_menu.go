package dialog

import (
	"image"
	"image/color"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// ModeMenuID is the identifier for the mode menu.
const ModeMenuID = "mode_menu"

// Mode is a way of working the mode menu switches between.
type Mode int

// The modes in menu order: the Shift+Tab cycle, then the permission modes
// from the most to the least careful. A mode's number key is its position.
const (
	ModeCode Mode = iota
	ModePlan
	ModeAuto
	ModeYolo
	ModeSysadmin
)

// modeOptions names each mode and says what it does, indexed by [Mode].
var modeOptions = [...]struct{ name, desc string }{
	ModeCode:     {"Code", "Asks before edits and commands"},
	ModePlan:     {"Plan", "Plans with you before writing code"},
	ModeAuto:     {"Auto", "Asks only when a classifier is unsure"},
	ModeYolo:     {"YOLO", "Never asks, blocks dangerous commands"},
	ModeSysadmin: {"Sysadmin", "Never asks, blocks nothing"},
}

// String returns the mode's name as the menu shows it.
func (m Mode) String() string {
	return modeOptions[m].name
}

const (
	modeMenuTitle = "Mode"
	// modeMenuGutter is the focus bar and the space after it.
	modeMenuGutter = 2
	// modeMenuKeyWidth is the check mark, the number key and the spaces
	// after each at the end of a mode's name row.
	modeMenuKeyWidth = 4
	// modeMenuChrome is the border and padding on both sides.
	modeMenuChrome = 4
	// modeMenuPadY is the blank rows between the frame and the modes.
	modeMenuPadY = 1
)

// ModeMenu is the popover the mode badge in the status bar opens. It lists
// the modes and what each does. A mode is picked with a click, its number
// key, or the arrows and enter; the menu shows the mode under the pointer in
// the color of its badge. Picking with shift held makes the mode the one
// Crush starts in instead, which the menu tags as the default.
type ModeMenu struct {
	com      *common.Common
	current  Mode
	def      Mode
	selected Mode
	// anchor is the top-left cell of the badge the menu opens up from.
	anchor image.Point
	// pressed is set while the mouse button pressed on the badge or the
	// menu is held, so releasing it over a mode picks that mode, as in a
	// native menu.
	pressed bool

	// Where the last Draw put the menu and each mode, for hit testing.
	frame image.Rectangle
	rows  [len(modeOptions)]image.Rectangle

	keyMap struct {
		Prev, Next, Select, SetDefault, Pick, Close key.Binding
	}
}

var (
	_ Dialog      = (*ModeMenu)(nil)
	_ HoverDialog = (*ModeMenu)(nil)
)

// NewModeMenu returns a mode menu that opens up from the badge at anchor,
// with current checked and focused and def tagged as the default. pressed
// reports whether the mouse button that opened it is still down.
func NewModeMenu(com *common.Common, current, def Mode, anchor image.Point, pressed bool) *ModeMenu {
	d := &ModeMenu{
		com:      com,
		current:  current,
		def:      def,
		selected: current,
		anchor:   anchor,
		pressed:  pressed,
	}
	d.keyMap.Prev = key.NewBinding(key.WithKeys("up", "k", "ctrl+p"))
	d.keyMap.Next = key.NewBinding(key.WithKeys("down", "j", "ctrl+n"))
	d.keyMap.Select = key.NewBinding(
		key.WithKeys("enter", "space", " "),
		key.WithHelp("enter", "switch"),
	)
	d.keyMap.SetDefault = key.NewBinding(
		key.WithKeys("shift+enter"),
		key.WithHelp("shift+enter", "set default"),
	)
	d.keyMap.Pick = key.NewBinding(
		key.WithKeys("1", "2", "3", "4", "5"),
		key.WithHelp("1-5", "pick"),
	)
	d.keyMap.Close = escKey("close")
	return d
}

// ID implements [Dialog].
func (*ModeMenu) ID() string {
	return ModeMenuID
}

// HandlesHover implements [HoverDialog]: the mode under the pointer is
// focused.
func (*ModeMenu) HandlesHover() bool {
	return true
}

// SetDefaultMode tags m as the mode Crush starts in.
func (d *ModeMenu) SetDefaultMode(m Mode) {
	d.def = m
}

// SetAnchor moves the menu to open from the badge at p, as after a resize.
func (d *ModeMenu) SetAnchor(p image.Point) {
	d.anchor = p
}

// ShortHelp returns the menu's key hints, which the status bar shows while
// the menu is open.
func (d *ModeMenu) ShortHelp() []key.Binding {
	return dialogHelp(d.keyMap.Select, d.keyMap.SetDefault, d.keyMap.Close, upDownKey("choose"), d.keyMap.Pick)
}

// FullHelp returns the menu's key hints as a single column.
func (d *ModeMenu) FullHelp() [][]key.Binding {
	return [][]key.Binding{d.ShortHelp()}
}

// HandleMsg implements [Dialog].
func (d *ModeMenu) HandleMsg(msg tea.Msg) Action {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		return d.handleKey(msg)
	case tea.MouseMotionMsg:
		if m, ok := d.modeAt(msg.X, msg.Y); ok {
			d.selected = m
		}
	case tea.MouseClickMsg:
		return d.handleClick(msg)
	case tea.MouseReleaseMsg:
		pressed := d.pressed
		d.pressed = false
		if m, ok := d.modeAt(msg.X, msg.Y); ok && pressed {
			return pick(m, msg.Mod.Contains(tea.ModShift))
		}
	}
	return nil
}

// pick switches to m, or makes it the default when shift is held.
func pick(m Mode, shift bool) Action {
	if shift {
		return ActionSetDefaultMode{Mode: m}
	}
	return ActionSelectMode{Mode: m}
}

// shiftedNumber returns the mode whose number key was pressed with shift.
// Terminals that report modifiers send the digit with shift; the rest send
// the symbol above it, which is read on a US layout.
func shiftedNumber(msg tea.KeyPressMsg) (Mode, bool) {
	last := '0' + rune(len(modeOptions))
	if msg.Mod.Contains(tea.ModShift) {
		for _, c := range []rune{msg.Code, msg.BaseCode} {
			if c >= '1' && c <= last {
				return Mode(c - '1'), true
			}
		}
	}
	if len(msg.Text) == 1 {
		if i := strings.Index("!@#$%"[:len(modeOptions)], msg.Text); i >= 0 {
			return Mode(i), true
		}
	}
	return 0, false
}

func (d *ModeMenu) handleKey(msg tea.KeyPressMsg) Action {
	// Shift comes first: some terminals send a shifted key with the text of
	// the plain one, which would otherwise match the plain binding.
	if m, ok := shiftedNumber(msg); ok {
		return ActionSetDefaultMode{Mode: m}
	}
	if key.Matches(msg, d.keyMap.SetDefault) || (msg.Code == tea.KeyEnter && msg.Mod.Contains(tea.ModShift)) {
		return ActionSetDefaultMode{Mode: d.selected}
	}
	n := Mode(len(modeOptions))
	switch {
	case key.Matches(msg, d.keyMap.Close):
		return ActionClose{}
	case key.Matches(msg, d.keyMap.Prev):
		d.selected = (d.selected + n - 1) % n
	case key.Matches(msg, d.keyMap.Next):
		d.selected = (d.selected + 1) % n
	case key.Matches(msg, d.keyMap.Select):
		return ActionSelectMode{Mode: d.selected}
	case key.Matches(msg, d.keyMap.Pick):
		if i, err := strconv.Atoi(msg.String()); err == nil && i >= 1 && i <= int(n) {
			return ActionSelectMode{Mode: Mode(i - 1)}
		}
	}
	return nil
}

// handleClick picks the mode clicked, or makes it the default when shift is
// held. A press elsewhere inside the menu
// waits for a drag onto a mode, and any click outside it closes the menu,
// including one on the badge that opened it.
func (d *ModeMenu) handleClick(msg tea.MouseClickMsg) Action {
	if !image.Pt(msg.X, msg.Y).In(d.frame) {
		return ActionClose{}
	}
	if msg.Button != tea.MouseLeft {
		return nil
	}
	if m, ok := d.modeAt(msg.X, msg.Y); ok {
		return pick(m, msg.Mod.Contains(tea.ModShift))
	}
	d.pressed = true
	return nil
}

// modeAt returns the mode drawn at x, y.
func (d *ModeMenu) modeAt(x, y int) (Mode, bool) {
	p := image.Pt(x, y)
	for i, r := range d.rows {
		if p.In(r) {
			return Mode(i), true
		}
	}
	return 0, false
}

// accent is the color of m's badge.
func (d *ModeMenu) accent(m Mode) color.Color {
	t := d.com.Styles.Dialog.ModeMenu
	switch m {
	case ModePlan:
		return t.PlanAccent
	case ModeAuto:
		return t.AutoAccent
	case ModeYolo:
		return t.YoloAccent
	case ModeSysadmin:
		return t.SysadminAccent
	default:
		return t.CodeAccent
	}
}

// Draw implements [Dialog]. The menu opens up from the badge with its left
// edge over the badge's, and only moves left or over the badge when the
// screen has no room for it there.
func (d *ModeMenu) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	// Leave room for the default tag on every mode, so the menu keeps its
	// width when the default moves.
	tag := d.tagWidth()
	natural := 0
	for _, o := range modeOptions {
		natural = max(natural,
			lipgloss.Width(o.name)+1+tag+modeMenuKeyWidth,
			lipgloss.Width(o.desc)+1)
	}
	w := max(modeMenuGutter+modeMenuKeyWidth+1, min(modeMenuGutter+natural, area.Dx()-modeMenuChrome))

	rows, spans := d.optionRows(w, true)
	if len(rows)+2+2*modeMenuPadY > d.anchor.Y-area.Min.Y {
		// No room above the badge to say what each mode does: list just
		// the names.
		rows, spans = d.optionRows(w, false)
	}
	padY := modeMenuPadY
	if len(rows)+2+2*padY > area.Dy() {
		// Too short even for the names with padding: drop the padding.
		padY = 0
	}
	lines := d.frameLines(rows, w, padY)
	fw, fh := w+modeMenuChrome, len(lines)

	x := max(area.Min.X, min(d.anchor.X, area.Max.X-fw))
	y := max(area.Min.Y, d.anchor.Y-fh)
	d.frame = image.Rect(x, y, x+fw, y+fh)
	top := y + 1 + padY
	for i, s := range spans {
		// A mode spans the whole inside of the frame, so the padding
		// beside it counts as a hit too.
		d.rows[i] = image.Rect(x+1, top+s[0], x+fw-1, top+s[1])
	}
	uv.NewStyledString(strings.Join(lines, "\n")).Draw(scr, d.frame.Intersect(area))
	return nil
}

// optionRows renders every mode as rows w cells wide and returns the rows
// each mode spans.
func (d *ModeMenu) optionRows(w int, withDesc bool) ([]string, [len(modeOptions)][2]int) {
	var (
		rows  []string
		spans [len(modeOptions)][2]int
	)
	for m := range modeOptions {
		start := len(rows)
		rows = append(rows, d.optionLines(Mode(m), w, withDesc)...)
		spans[m] = [2]int{start, len(rows)}
	}
	return rows, spans
}

// optionLines renders mode m as rows w cells wide: its name with the check
// mark and number key, then what it does, wrapped. The focused mode sits on
// a raised background behind a bar in its accent.
func (d *ModeMenu) optionLines(m Mode, w int, withDesc bool) []string {
	t := d.com.Styles.Dialog.ModeMenu
	o := modeOptions[m]
	focused := m == d.selected

	name, desc, num := t.Name, t.Desc, t.Key
	accent := lipgloss.NewStyle().Foreground(d.accent(m))
	fill := lipgloss.NewStyle()
	if focused {
		name, desc, num = t.NameFocused, t.DescFocused, t.KeyFocused
		name, desc, num = name.Background(t.FocusedBg), desc.Background(t.FocusedBg), num.Background(t.FocusedBg)
		accent, fill = accent.Background(t.FocusedBg), fill.Background(t.FocusedBg)
	}
	space := func(n int) string { return fill.Render(strings.Repeat(" ", max(0, n))) }

	gutter := space(modeMenuGutter)
	if focused {
		gutter = accent.Render("▌") + space(1)
	}
	check := " "
	if m == d.current {
		check = styles.CheckIcon
	}
	// The tag goes on the default mode, but only where it leaves the name
	// a cell.
	tag, tagW := "", 0
	if m == d.def && w-modeMenuGutter-modeMenuKeyWidth-d.tagWidth() > 1 {
		tag, tagW = t.DefaultTag.String()+space(1), d.tagWidth()
	}

	label := ansi.Truncate(o.name, max(0, w-modeMenuGutter-modeMenuKeyWidth-tagW-1), "…")
	lines := []string{gutter + name.Render(label) +
		space(w-modeMenuGutter-lipgloss.Width(label)-tagW-modeMenuKeyWidth) +
		tag + accent.Render(check) + space(1) + num.Render(strconv.Itoa(int(m)+1)) + space(1)}
	if !withDesc {
		return lines
	}
	for l := range strings.SplitSeq(ansi.Wrap(o.desc, max(1, w-modeMenuGutter-1), ""), "\n") {
		lines = append(lines, gutter+desc.Render(l)+space(w-modeMenuGutter-lipgloss.Width(l)))
	}
	return lines
}

// tagWidth is the width of the default tag and the space after it.
func (d *ModeMenu) tagWidth() int {
	return lipgloss.Width(d.com.Styles.Dialog.ModeMenu.DefaultTag.String()) + 1
}

// frameLines wraps rows w cells wide in a rounded frame with the title set
// into its top border, all in the accent of the focused mode, padded with
// padY blank rows above and below.
func (d *ModeMenu) frameLines(rows []string, w, padY int) []string {
	b := lipgloss.RoundedBorder()
	border := lipgloss.NewStyle().Foreground(d.accent(d.selected))
	title := " " + modeMenuTitle + " "

	top := border.Render(b.TopLeft + strings.Repeat(b.Top, w+2) + b.TopRight)
	if fill := w + 1 - lipgloss.Width(title); fill >= 0 {
		top = border.Render(b.TopLeft+b.Top) +
			d.com.Styles.Dialog.ModeMenu.Title.Render(title) +
			border.Render(strings.Repeat(b.Top, fill)+b.TopRight)
	}

	blank := strings.Repeat(" ", w)
	pad := make([]string, padY)
	for i := range pad {
		pad[i] = blank
	}
	rows = append(append(pad, rows...), pad...)

	lines := make([]string, 0, len(rows)+2)
	lines = append(lines, top)
	for _, r := range rows {
		lines = append(lines, border.Render(b.Left)+" "+r+" "+border.Render(b.Right))
	}
	return append(lines, border.Render(b.BottomLeft+strings.Repeat(b.Bottom, w+2)+b.BottomRight))
}
