package dialog

import (
	"fmt"
	"image"
	"math"
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/nodes"
	uv "github.com/charmbracelet/ultraviolet"
)

const (
	// programWidth is how wide a program is that does not say.
	programWidth = 60
	// programRoom is how many rows a program needs for blank lines around it
	// to be affordable.
	programRoom = 12
	// programPatience is how long a program may take to draw for the first
	// time before its empty frame shows.
	programPatience = 200 * time.Millisecond
)

// PluginProgram shows an interactive program of a Lua plugin: as a dialog,
// over the whole screen, or in place of the editor. It turns what the user
// does into messages for the program and never waits for it. Closing the
// program is up to it too; the UI takes it off the screen once it is over.
type PluginProgram struct {
	com     *common.Common
	id      string
	program *lua.Program
	opened  time.Time
	screen  func() (height int)
	block   *nodes.Block
	help    help.Model

	content  image.Rectangle // where the program was last drawn
	size     image.Point     // what the program was last told
	keyboard bool            // likewise
	dragging bool            // a mouse button went down in content

	// natural is how many of so many rows the last node needs at the last
	// width.
	natural                   int
	naturalNode               *lua.Node
	naturalWidth, naturalRows int
}

var (
	_ Dialog         = (*PluginProgram)(nil)
	_ HoverDialog    = (*PluginProgram)(nil)
	_ InlineEditor   = (*PluginProgram)(nil)
	_ StyleRefresher = (*PluginProgram)(nil)
	_ help.KeyMap    = (*PluginProgram)(nil)
)

// NewPluginProgram returns a view of program. screen returns the height of
// the terminal.
func NewPluginProgram(com *common.Common, program *lua.Program, screen func() (height int)) *PluginProgram {
	p := &PluginProgram{
		com:      com,
		id:       fmt.Sprintf("plugin-program-%p", program),
		program:  program,
		opened:   time.Now(),
		screen:   screen,
		block:    nodes.NewBlock(program.View(), false),
		help:     help.New(),
		keyboard: true,
	}
	p.RefreshStyles()
	return p
}

// ID implements [Dialog].
func (p *PluginProgram) ID() string { return p.id }

// Program returns what is shown.
func (p *PluginProgram) Program() *lua.Program { return p.program }

func (p *PluginProgram) pluginName() string { return p.program.Plugin() }

// RefreshStyles implements [StyleRefresher].
func (p *PluginProgram) RefreshStyles() { p.help.Styles = p.com.Styles.DialogHelpStyles() }

// Hover implements [HoverDialog]. What the program makes of it is drawn once
// it says so.
func (p *PluginProgram) Hover(x, y int) bool {
	p.sendMouse(tea.Mouse{X: x, Y: y}, "move")
	return false
}

// SetKeyboard tells the program whether it gets the user's keys.
func (p *PluginProgram) SetKeyboard(keyboard bool) {
	if keyboard != p.keyboard {
		p.keyboard = keyboard
		p.dragging = false // Whatever took over hears of the button.
		p.program.Send(lua.Event{"type": "focus", "focused": keyboard})
	}
}

// HandleMsg implements [Dialog]. It has no actions for the UI.
func (p *PluginProgram) HandleMsg(msg tea.Msg) Action {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" || key.Matches(msg, CloseKey) && !p.program.Options().Escape {
			p.program.Close()
			break
		}
		action := "press"
		if msg.IsRepeat {
			action = "repeat"
		}
		p.sendKey(msg.Key(), action)
	case tea.KeyReleaseMsg:
		if p.program.Options().Releases {
			p.sendKey(msg.Key(), "release")
		}
	case tea.PasteMsg:
		p.program.Send(lua.Event{"type": "paste", "text": msg.Content})
	case tea.MouseClickMsg:
		p.dragging = p.contains(msg.X, msg.Y)
		p.sendMouse(msg.Mouse(), "press")
	case tea.MouseReleaseMsg:
		p.sendMouse(msg.Mouse(), "release")
		p.dragging = false
	case tea.MouseMotionMsg:
		if msg.Button == tea.MouseNone {
			p.sendMouse(msg.Mouse(), "move")
		} else {
			p.sendMouse(msg.Mouse(), "drag")
		}
	case common.CoalescedWheelMsg:
		p.sendWheel(msg.Mouse, msg.DeltaY, "wheel_up", "wheel_down")
		p.sendWheel(msg.Mouse, msg.DeltaX, "wheel_left", "wheel_right")
	}
	return nil
}

func (p *PluginProgram) sendKey(k tea.Key, action string) {
	msg := lua.Event{"type": "key", "key": k.String(), "action": action}
	if k.Text != "" && action != "release" {
		msg["text"] = k.Text
	}
	addModifiers(msg, k.Mod)
	p.program.Send(msg)
}

// sendWheel sends one message for each step of the wheel.
func (p *PluginProgram) sendWheel(m tea.Mouse, delta float64, back, forth string) {
	action := forth
	if delta < 0 {
		action = back
	}
	m.Button = tea.MouseNone
	for range int(math.Abs(delta)) {
		p.sendMouse(m, action)
	}
}

// sendMouse sends what happened at a place of the screen, if it happened in
// the program. One that the mouse is dragged out of still hears of it until
// the button is up, as if it happened at its edge.
func (p *PluginProgram) sendMouse(m tea.Mouse, action string) {
	if p.content.Empty() || !p.TakesMouse(m.X, m.Y) {
		return
	}
	msg := lua.Event{
		"type":   "mouse",
		"action": action,
		"x":      min(max(m.X, p.content.Min.X), p.content.Max.X-1) - p.content.Min.X + 1,
		"y":      min(max(m.Y, p.content.Min.Y), p.content.Max.Y-1) - p.content.Min.Y + 1,
	}
	if m.Button != tea.MouseNone {
		msg["button"] = m.Button.String()
	}
	addModifiers(msg, m.Mod)
	p.program.Send(msg)
}

func (p *PluginProgram) contains(x, y int) bool { return image.Pt(x, y).In(p.content) }

// TakesMouse reports whether what the mouse does at a place of the screen is
// for the program.
func (p *PluginProgram) TakesMouse(x, y int) bool { return p.dragging || p.contains(x, y) }

func addModifiers(msg lua.Event, mod tea.KeyMod) {
	for name, m := range map[string]tea.KeyMod{
		"ctrl":  tea.ModCtrl,
		"alt":   tea.ModAlt,
		"shift": tea.ModShift,
		"meta":  tea.ModMeta,
		"super": tea.ModSuper,
	} {
		if mod.Contains(m) {
			msg[name] = true
		}
	}
}

// resize tells the program how much room it has.
func (p *PluginProgram) resize(width, height int) {
	if size := image.Pt(width, height); size != p.size {
		p.size = size
		p.program.Send(lua.Event{"type": "resize", "width": width, "height": height})
	}
}

// Draw implements [Dialog] and [InlineEditor]. The cursor is part of what
// programs draw.
func (p *PluginProgram) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	p.content = image.Rectangle{}
	if area.Empty() {
		return nil
	}
	if p.program.Options().Where == lua.ProgramEditor {
		p.drawInline(scr, area)
	} else {
		p.drawDialog(scr, area)
	}
	return nil
}

func (p *PluginProgram) drawDialog(scr uv.Screen, area uv.Rectangle) {
	t := p.com.Styles
	o := p.program.Options()
	full := o.Where == lua.ProgramFull

	rc := NewRenderContext(t, 0)
	rc.Title = o.Title
	inset := 1 // blank columns between the frame and the program
	if !o.Border {
		rc.ViewStyle = lipgloss.NewStyle()
		inset = 0
	}
	if len(p.ShortHelp()) > 0 {
		rc.Help = " "
	}
	rc.Gap = 1
	if area.Dy()-rc.ChromeHeight() < programRoom {
		rc.Gap = 0
	}

	frame := rc.ViewStyle.GetHorizontalFrameSize() + 2*inset
	width, rows := max(1, area.Dx()-frame), max(1, area.Dy()-rc.ChromeHeight())
	if !full {
		width, rows = o.Width.Of(width, programWidth), o.Height.Of(rows, rows)
	}
	p.resize(width, rows)
	body := p.block.Render(t, width, rows)
	if !p.program.Drawn() && time.Since(p.opened) < programPatience {
		return
	}
	if !full && o.Height == (lua.ProgramSize{}) {
		rows = p.naturalHeight(width, rows)
	}

	rc.Width = width + frame
	if rc.Help != "" {
		rc.Help = renderDialogHelp(t, &p.help, p, width+2*inset)
	}
	rc.AddPart(strings.Repeat(" \n", rows-1) + " ")
	view := rc.Render()
	w, h := lipgloss.Size(view)
	box := anchorRect(area, min(w, area.Dx()), min(h, area.Dy()), o.Anchor)
	uv.NewStyledString(view).Draw(scr, box)

	x := box.Min.X + rc.ViewStyle.GetBorderLeftSize() + inset
	y := box.Min.Y + rc.ViewStyle.GetBorderTopSize()
	if rc.Title != "" {
		y += titleContentHeight + rc.Gap
	}
	p.drawContent(scr, image.Rect(x, y, x+width, y+rows).Intersect(box), body)
}

func (p *PluginProgram) drawInline(scr uv.Screen, area uv.Rectangle) {
	// The last row stays blank to set the program apart from the help.
	rows := max(1, area.Dy()-1)
	place := image.Rect(area.Min.X, area.Min.Y, area.Max.X, area.Min.Y+rows)
	if o := p.program.Options(); o.Height == (lua.ProgramSize{}) {
		rows = p.inlineRows(o)
	}
	p.resize(area.Dx(), rows)
	p.drawContent(scr, place, p.block.Render(p.com.Styles, area.Dx(), rows))
}

// drawContent draws what the program shows, which is its own business: it is
// cut off at the edges of its place.
func (p *PluginProgram) drawContent(scr uv.Screen, place image.Rectangle, body string) {
	p.content = place
	uv.NewStyledString(body).Draw(scr, place)
}

// naturalHeight is how many rows the program needs for what it shows when it
// has been told to use up to rows. It does not count any beyond those.
func (p *PluginProgram) naturalHeight(width, rows int) int {
	node := p.program.View().Node(width, rows)
	if node != p.naturalNode || width != p.naturalWidth || rows != p.naturalRows {
		p.naturalNode, p.naturalWidth, p.naturalRows = node, width, rows
		p.natural = max(nodes.Height(p.com.Styles, node, width, rows), 1)
	}
	return p.natural
}

// inlineRows is the most rows the program may take in place of the editor.
func (p *PluginProgram) inlineRows(o lua.ProgramOptions) int {
	screen := p.screen()
	return o.Height.Of(screen, screen/2)
}

// Height implements [InlineEditor]. The width that the layout asks for is not
// always the one it then draws with, and a program that heard of both would
// draw itself again and again, so the last one drawn counts.
func (p *PluginProgram) Height(int) int {
	o := p.program.Options()
	rows := p.inlineRows(o)
	switch {
	case o.Height != (lua.ProgramSize{}):
	case p.program.Drawn():
		rows = p.naturalHeight(p.size.X, rows)
	default:
		rows = min(rows, inlineEditorRows)
	}
	return rows + 1 // for the blank row below
}

// inlineEditorRows is about how tall the editor is, so that little moves
// when a program that has not drawn yet takes its place.
const inlineEditorRows = 4

// HandleKey implements [InlineEditor].
func (p *PluginProgram) HandleKey(msg tea.KeyPressMsg) (done bool, cmd tea.Cmd) {
	p.HandleMsg(msg)
	return false, nil
}

// HeightChanged implements [InlineEditor]. The layout is calculated for every
// frame, and a program changes its height in between.
func (*PluginProgram) HeightChanged() bool { return false }

// SetFocused implements [InlineEditor]. Only the UI knows whether something
// covers the program and says so with SetKeyboard.
func (*PluginProgram) SetFocused(bool) {}

// ShortHelp implements [help.KeyMap] and [InlineEditor].
func (p *PluginProgram) ShortHelp() []key.Binding {
	o := p.program.Options()
	var bindings []key.Binding
	escape := o.Escape
	for _, k := range o.Help {
		bindings = append(bindings, key.NewBinding(key.WithKeys(k.Key), key.WithHelp(k.Key, k.Does)))
		escape = escape || k.Key == "esc"
	}
	if !escape {
		bindings = append(bindings, CloseKey)
	}
	return bindings
}

// FullHelp implements [help.KeyMap].
func (p *PluginProgram) FullHelp() [][]key.Binding { return [][]key.Binding{p.ShortHelp()} }

// anchorRect places something of the given size at an edge or corner of area,
// such as "right" or "top_left", or in the center.
func anchorRect(area uv.Rectangle, width, height int, anchor string) uv.Rectangle {
	rect := common.CenterRect(area, width, height)
	var move image.Point
	switch {
	case strings.HasPrefix(anchor, "top"):
		move.Y = area.Min.Y - rect.Min.Y
	case strings.HasPrefix(anchor, "bottom"):
		move.Y = area.Max.Y - rect.Max.Y
	}
	switch {
	case strings.HasSuffix(anchor, "left"):
		move.X = area.Min.X - rect.Min.X
	case strings.HasSuffix(anchor, "right"):
		move.X = area.Max.X - rect.Max.X
	}
	return rect.Add(move)
}
