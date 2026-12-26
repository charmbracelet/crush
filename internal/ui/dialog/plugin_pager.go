package dialog

import (
	"image"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/nodes"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
)

// PluginPager shows something long that a Lua plugin has for the user to read.
type PluginPager struct {
	pluginDialog
	content  *lua.View
	viewport viewport.Model
	bounds   image.Rectangle // where the dialog was last drawn

	// What the viewport was last filled with, and the widest line of that.
	node        *lua.Node
	tokens      *styles.Tokens
	width       int
	contentWide int

	keyMap struct{ Scroll, Top, Bottom, Close key.Binding }
}

var _ PluginDialog = (*PluginPager)(nil)

func newPluginPager(base pluginDialog, content *lua.View) *PluginPager {
	d := &PluginPager{pluginDialog: base, content: content, viewport: viewport.New()}
	d.keyMap.Scroll = key.NewBinding(key.WithKeys("up", "down", "pgup", "pgdown"), key.WithHelp("↑/↓", "scroll"))
	d.keyMap.Top = key.NewBinding(key.WithKeys("home", "g"))
	d.keyMap.Bottom = key.NewBinding(key.WithKeys("end", "G"))
	d.keyMap.Close = key.NewBinding(key.WithKeys("esc", "alt+esc", "q", "enter"), key.WithHelp("esc", "exit"))
	return d
}

// HandleMsg implements [Dialog].
func (d *PluginPager) HandleMsg(msg tea.Msg) Action {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, d.keyMap.Close):
			return d.finish(nil, nil)
		case key.Matches(msg, d.keyMap.Top):
			d.viewport.GotoTop()
		case key.Matches(msg, d.keyMap.Bottom):
			d.viewport.GotoBottom()
		default:
			d.viewport, _ = d.viewport.Update(msg)
		}
	case common.CoalescedWheelMsg:
		if rows := int(msg.DeltaY); rows < 0 {
			d.viewport.ScrollUp(-rows)
		} else {
			d.viewport.ScrollDown(rows)
		}
	case tea.MouseClickMsg:
		if !image.Pt(msg.X, msg.Y).In(d.bounds) {
			return d.finish(nil, nil)
		}
	}
	return nil
}

// Draw implements [Dialog].
func (d *PluginPager) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	// Beside the content are a blank column on each side and the scroll bar.
	const beside = 2*previewGap + 1
	most := max(1, min(maxPreviewCols, area.Dx()*9/10-d.com.Styles.Dialog.View.GetHorizontalFrameSize()-beside))
	d.fill(most)
	width := min(most, max(40, d.contentWide, lipgloss.Width(d.title)))
	f := d.newPluginFrame(area, width+beside, "", d)
	total := d.viewport.TotalLineCount()
	height := max(1, min(total, f.rows-area.Dy()/10))
	d.viewport.SetWidth(max(1, f.inner-beside))
	d.viewport.SetHeight(height)
	// The height may have grown beyond the end of the content.
	d.viewport.SetYOffset(d.viewport.YOffset())
	view := lipgloss.NewStyle().Padding(0, previewGap).Render(d.viewport.View())
	view = joinScrollbar(f.t, view, height, total, height, d.viewport.YOffset())
	f.draw(scr, strings.Split(view, "\n"))
	d.bounds = f.bounds
	return nil
}

// fill lays the content out at the given width, unless it already is.
func (d *PluginPager) fill(width int) {
	t := d.com.Styles
	node := d.content.Node(width, 0)
	if node == d.node && width == d.width && t.Tokens == d.tokens {
		return
	}
	d.node, d.width, d.tokens = node, width, t.Tokens
	var content string
	if node != nil && node.Kind == "text" && len(node.Props) == 0 && len(node.Children) == 0 {
		content = strings.Join(wrapLines(lua.PagerText(node.Text), width), "\n")
	} else {
		content = nodes.Render(t, node, width, 0)
	}
	d.contentWide = lipgloss.Width(content)
	d.viewport.SetContent(content)
}

// ShortHelp implements [help.KeyMap].
func (d *PluginPager) ShortHelp() []key.Binding {
	if d.viewport.TotalLineCount() > d.viewport.Height() {
		return []key.Binding{d.keyMap.Scroll, d.keyMap.Close}
	}
	return []key.Binding{d.keyMap.Close}
}

// FullHelp implements [help.KeyMap].
func (d *PluginPager) FullHelp() [][]key.Binding {
	return [][]key.Binding{d.ShortHelp()}
}
