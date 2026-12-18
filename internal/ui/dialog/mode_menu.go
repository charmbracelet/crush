package dialog

import (
	"image"
	"image/color"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	k "github.com/charmbracelet/crush/internal/keybinds"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/util"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// ModeMenuID is the identifier for the mode menu.
const ModeMenuID = "mode_menu"

// Mode is a way of working the mode menu switches between.
type Mode int

// The modes in menu order: the Shift+Tab cycle, then sysadmin, which is only
// ever picked on purpose. A mode's number key is its position.
const (
	ModeNormal Mode = iota
	ModePlan
	ModeYolo
	ModeSysadmin
)

// modeOptions names each mode and says what it does, indexed by [Mode].
var modeOptions = [...]struct{ name, desc string }{
	ModeNormal:   {"Normal", "Prompts before making edits and running commands."},
	ModePlan:     {"Plan", "Plans work with you before writing code."},
	ModeYolo:     {"YOLO", "Never asks for permission, but blocks dangerous commands."},
	ModeSysadmin: {"Sysadmin", "Never asks for permission. Blocks nothing. Use carefully."},
}

// String returns the mode's name.
func (m Mode) String() string {
	return modeOptions[m].name
}

// title returns the mode's name as the menu lists it, as in "YOLO MODE".
func (m Mode) title() string {
	return strings.ToUpper(modeOptions[m].name) + " MODE"
}

const (
	modeMenuTitle = "Mode"
	// modeMenuDefaultTitle replaces the title after the default key, while
	// the next pick sets the default instead.
	modeMenuDefaultTitle = "Set default"
	// modeMenuGutter is the focus bar and the space after it.
	modeMenuGutter = 2
	// modeMenuCheckWidth is the check mark after the name of the mode in
	// use and the space before it.
	modeMenuCheckWidth = 2
	// modeMenuKeyWidth is the number key and the space after it at the end
	// of a mode's name row.
	modeMenuKeyWidth = 2
	// modeMenuChrome is the border and padding on both sides.
	modeMenuChrome = 4
	// modeMenuPadY is the blank rows between the frame and the modes.
	modeMenuPadY = 1
)

// ModeMenu is the popover the mode badge in the status bar opens. It lists
// the modes and what each does. A mode is picked with a click, its number
// key, or the arrows and enter; the menu shows the mode under the pointer in
// the color of its badge. A right-click, or picking with shift held, makes
// the mode the one Crush starts in instead, which the menu tags as the
// default.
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
	// confirmSysadmin is set after a first request to make Sysadmin the
	// default, which only goes through when the next request repeats it.
	confirmSysadmin bool
	// noKeyPositions is set where the terminal cannot say where a key sits,
	// as in tmux, which sends shift and a digit as the symbol it types.
	noKeyPositions bool
	// settingDefault is set by the default key: the next pick, by number,
	// enter or click, makes the mode the default instead of switching. It
	// works where shift cannot, as in tmux on layouts that need shift for
	// digits.
	settingDefault bool

	// Where the last Draw put the menu and each mode, for hit testing.
	frame image.Rectangle
	rows  [len(modeOptions)]image.Rectangle

	keyMap struct {
		Prev, Next, Select, SetDefault, DefaultKey, Pick, Close key.Binding
	}
}

var (
	_ Dialog      = (*ModeMenu)(nil)
	_ HoverDialog = (*ModeMenu)(nil)
)

var (
	modeMenuCycleUpKey     = k.Keybind("mode_menu.cycle_up", "up", "k", "ctrl+p")
	modeMenuCycleDownKey   = k.Keybind("mode_menu.cycle_down", "down", "j", "ctrl+n")
	modeMenuPressKey       = k.Keybind("mode_menu.press", "enter", " ", "space")
	modeMenuSetDefaultKey  = k.Keybind("mode_menu.set_default", "shift+enter")
	modeMenuDefaultModeKey = k.Keybind("mode_menu.default_mode", "d")
	modeMenuCloseKey       = k.Keybind("mode_menu.close", "esc", "alt+esc")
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
	d.keyMap.Prev = modeMenuCycleUpKey.Binding("")
	d.keyMap.Next = modeMenuCycleDownKey.Binding("")
	d.keyMap.Select = modeMenuPressKey.Binding("switch")
	d.keyMap.SetDefault = modeMenuSetDefaultKey.Binding("set default")
	d.keyMap.DefaultKey = modeMenuDefaultModeKey.Binding("set default")
	// Number keys are read by where they sit on the keyboard, see
	// numberKey, so they are not a keybind and only show in the help.
	d.keyMap.Pick = key.NewBinding(
		key.WithKeys("1", "2", "3", "4"),
		key.WithHelp("1-4", "pick"),
	)
	d.keyMap.Close = modeMenuCloseKey.Binding("close")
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
// SetKeyPositions sets whether the terminal can say where a key sits on
// the keyboard. Without that, shift and a number arrives as the symbol it
// types, which the menu can only read on a US layout.
func (d *ModeMenu) SetKeyPositions(ok bool) {
	d.noKeyPositions = !ok
}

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
	if d.settingDefault {
		return dialogHelp(
			key.NewBinding(key.WithKeys("1"), key.WithHelp("1-4/"+modeMenuPressKey.Help(), "set default")),
			modeMenuCloseKey.Binding("cancel"),
		)
	}
	// Where the terminal reports shift with every key, shift and a number
	// sets the default, so the default key only shows where it cannot.
	setDefault := d.keyMap.SetDefault
	if d.noKeyPositions {
		setDefault = d.keyMap.DefaultKey
	}
	return dialogHelp(d.keyMap.Select, setDefault, d.keyMap.Close, k.Join("choose", modeMenuCycleUpKey, modeMenuCycleDownKey), d.keyMap.Pick)
}

// FullHelp returns the menu's key hints as a single column.
func (d *ModeMenu) FullHelp() [][]key.Binding {
	return [][]key.Binding{d.ShortHelp()}
}

// HandleMsg implements [Dialog].
func (d *ModeMenu) HandleMsg(msg tea.Msg) Action {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		// A modifier pressed on its own is the start of a shortcut, not a
		// choice, so it leaves a pending confirmation alone.
		if msg.Code >= tea.KeyLeftShift && msg.Code <= tea.KeyIsoLevel5Shift {
			return nil
		}
		// The default key leads into a choice, so it leaves a pending
		// confirmation alone too.
		if !d.settingDefault && msg.Mod == 0 && key.Matches(msg, d.keyMap.DefaultKey) {
			d.settingDefault = true
			return nil
		}
		setting := d.settingDefault
		d.settingDefault = false
		if setting && key.Matches(msg, d.keyMap.Close) {
			return nil
		}
		a := d.handleKey(msg)
		if setting {
			if sel, ok := a.(ActionSelectMode); ok {
				a = ActionSetDefaultMode(sel)
			}
		}
		return d.confirm(a)
	case tea.MouseMotionMsg:
		if m, ok := d.modeAt(msg.X, msg.Y); ok {
			d.selected = m
		}
	case tea.MouseClickMsg:
		setting := d.settingDefault
		d.settingDefault = false
		a := d.handleClick(msg)
		if sel, ok := a.(ActionSelectMode); ok && setting {
			a = ActionSetDefaultMode(sel)
		}
		return d.confirm(a)
	case tea.MouseReleaseMsg:
		pressed := d.pressed
		d.pressed = false
		if m, ok := d.modeAt(msg.X, msg.Y); ok && pressed {
			return d.confirm(pick(m, msg.Mod.Contains(tea.ModShift)))
		}
	}
	return nil
}

// confirm holds back making Sysadmin the default, which starts every
// session with nothing blocked, until it is asked for twice in a row. Any
// other choice in between cancels it.
func (d *ModeMenu) confirm(a Action) Action {
	armed := d.confirmSysadmin
	d.confirmSysadmin = false
	set, ok := a.(ActionSetDefaultMode)
	if !ok || set.Mode != ModeSysadmin || d.def == ModeSysadmin || armed {
		return a
	}
	d.confirmSysadmin = true
	return ActionCmd{Cmd: util.ReportWarn("Sysadmin never asks and blocks nothing. Do that again to start every session in it.")}
}

// pick switches to m, or makes it the default when shift is held.
func pick(m Mode, shift bool) Action {
	if shift {
		return ActionSetDefaultMode{Mode: m}
	}
	return ActionSelectMode{Mode: m}
}

// numberKey returns the mode a number key picks, and whether it makes that
// mode the default instead. Keys are read by where they sit, as on a US
// keyboard, when the terminal says so: the menu asks for that while it is
// open. So shift and the key in the "1" position sets the first mode as the
// default on any layout, including those where that key types a symbol.
// Typing the digit itself always switches, however a layout reaches it.
// Where the terminal cannot tell where a key sits, shift and a number only
// arrives as the symbol it types, read as on a US keyboard.
func numberKey(msg tea.KeyPressMsg, noPositions bool) (mode Mode, setDefault, ok bool) {
	if msg.Mod&^(tea.ModShift|tea.ModCapsLock|tea.ModNumLock) != 0 {
		return 0, false, false
	}
	inRange := func(r rune) bool { return r >= '1' && r < '1'+rune(len(modeOptions)) }
	shift := msg.Mod.Contains(tea.ModShift)
	position := msg.BaseCode
	switch {
	case position != 0:
	case shift && len(msg.Text) == 1 && inRange(rune(msg.Text[0])) && msg.Code != rune(msg.Text[0]):
		// Shift typed a digit on a key whose own character is something
		// else. Ghostty leaves out the key's position exactly when it is
		// the typed text, so the key sits where that digit does on a US
		// keyboard, as on Programmer Dvorak layouts that shift the key in
		// the "1" spot to type 1.
		position = rune(msg.Text[0])
	default:
		position = msg.Code
	}
	switch {
	case inRange(position) && shift:
		return Mode(position - '1'), true, true
	case inRange(position):
		return Mode(position - '1'), false, true
	case len(msg.Text) == 1 && inRange(rune(msg.Text[0])):
		return Mode(msg.Text[0] - '1'), false, true
	case noPositions && len(msg.Text) == 1:
		if i := strings.Index("!@#$"[:len(modeOptions)], msg.Text); i >= 0 {
			return Mode(i), true, true
		}
	}
	return 0, false, false
}

func (d *ModeMenu) handleKey(msg tea.KeyPressMsg) Action {
	if m, setDefault, ok := numberKey(msg, d.noKeyPositions); ok {
		return pick(m, setDefault)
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
	}
	return nil
}

// handleClick picks the mode clicked, or makes it the default on a
// right-click or with shift held. Most terminals keep shift+click for their
// own text selection, so the right-click is the one that reliably arrives.
// A left press elsewhere inside the menu
// waits for a drag onto a mode, and any click outside it closes the menu,
// including one on the badge that opened it.
func (d *ModeMenu) handleClick(msg tea.MouseClickMsg) Action {
	if !image.Pt(msg.X, msg.Y).In(d.frame) {
		return ActionClose{}
	}
	m, onMode := d.modeAt(msg.X, msg.Y)
	switch msg.Button {
	case tea.MouseRight:
		if onMode {
			return ActionSetDefaultMode{Mode: m}
		}
		return nil
	case tea.MouseLeft:
	default:
		return nil
	}
	if onMode {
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
	case ModeYolo:
		return t.YoloAccent
	case ModeSysadmin:
		return t.SysadminAccent
	default:
		return t.NormalAccent
	}
}

// Draw implements [Dialog]. The menu opens up from the badge with its left
// edge over the badge's, and only moves left or over the badge when the
// screen has no room for it there.
func (d *ModeMenu) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	// Leave room for the check and the default tag on every mode, so the
	// menu keeps its width when either moves.
	tag := d.tagWidth()
	natural := 0
	for m, o := range modeOptions {
		natural = max(natural,
			lipgloss.Width(Mode(m).title())+modeMenuCheckWidth+1+tag+modeMenuKeyWidth,
			lipgloss.Width(o.desc)+1)
	}
	w := max(modeMenuGutter+modeMenuKeyWidth+1, min(modeMenuGutter+natural, area.Dx()-modeMenuChrome))

	rows, spans := d.optionRows(w, true)
	if len(rows)+2+2*modeMenuPadY > d.anchor.Y-area.Min.Y {
		// No room above the badge to say what each mode does: list just
		// the names.
		rows, spans = d.optionRows(w, false)
	}
	lines := d.frameLines(rows, w)
	fw, fh := w+modeMenuChrome, len(lines)

	x := max(area.Min.X, min(d.anchor.X, area.Max.X-fw))
	y := max(area.Min.Y, d.anchor.Y-fh)
	d.frame = image.Rect(x, y, x+fw, y+fh)
	top := y + 1 + modeMenuPadY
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
// mark and number key, then what it does, wrapped. The focused mode has a
// bar down its side and its name in its accent.
func (d *ModeMenu) optionLines(m Mode, w int, withDesc bool) []string {
	t := d.com.Styles.Dialog.ModeMenu
	focused := m == d.selected
	space := func(n int) string { return strings.Repeat(" ", max(0, n)) }

	name := t.Name
	gutter := space(modeMenuGutter)
	if focused {
		name = name.Foreground(d.accent(m))
		gutter = lipgloss.NewStyle().Foreground(d.accent(m)).Render("▌") + space(1)
	}
	check, checkW := "", 0
	if m == d.current {
		check, checkW = space(1)+t.Check.String(), modeMenuCheckWidth
	}
	// A quiet note follows the default mode's name, but only where the
	// whole name still fits beside it. Normal goes without: its name
	// already says it is the default.
	// While making Sysadmin the default waits to be confirmed, its row
	// says so in its accent instead.
	note := t.DefaultTag
	show := m == d.def && m != ModeNormal
	if m == ModeSysadmin && d.confirmSysadmin {
		note = note.UnsetString().Foreground(d.accent(m)).SetString("(again to confirm)")
		show = true
	}
	title := m.title()
	tag, tagW := "", 0
	if noteW := lipgloss.Width(note.String()) + 1; show && w-modeMenuGutter-modeMenuKeyWidth-checkW-noteW > lipgloss.Width(title) {
		tag, tagW = space(1)+note.String(), noteW
	}

	label := ansi.Truncate(title, max(0, w-modeMenuGutter-modeMenuKeyWidth-checkW-tagW-1), "…")
	lines := []string{gutter + name.Render(label) + check + tag +
		space(w-modeMenuGutter-lipgloss.Width(label)-checkW-tagW-modeMenuKeyWidth) +
		t.Key.Render(strconv.Itoa(int(m)+1)) + space(1)}
	if !withDesc {
		return lines
	}
	for l := range strings.SplitSeq(ansi.Wrap(modeOptions[m].desc, max(1, w-modeMenuGutter-1), ""), "\n") {
		lines = append(lines, gutter+t.Desc.Render(l)+space(w-modeMenuGutter-lipgloss.Width(l)))
	}
	return lines
}

// tagWidth is the width of the default note and the space before it.
func (d *ModeMenu) tagWidth() int {
	return lipgloss.Width(d.com.Styles.Dialog.ModeMenu.DefaultTag.String()) + 1
}

// frameLines wraps rows w cells wide in a rounded frame with the title set
// into its top border, padded with blank rows above and below.
func (d *ModeMenu) frameLines(rows []string, w int) []string {
	b := lipgloss.RoundedBorder()
	border := d.com.Styles.Dialog.ModeMenu.Border
	title := " " + modeMenuTitle + " "
	if d.settingDefault {
		title = " " + modeMenuDefaultTitle + " "
	}

	top := border.Render(b.TopLeft + strings.Repeat(b.Top, w+2) + b.TopRight)
	if fill := w + 1 - lipgloss.Width(title); fill >= 0 {
		top = border.Render(b.TopLeft+b.Top) +
			d.com.Styles.Dialog.ModeMenu.Title.Render(title) +
			border.Render(strings.Repeat(b.Top, fill)+b.TopRight)
	}

	blank := strings.Repeat(" ", w)
	pad := make([]string, modeMenuPadY)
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
