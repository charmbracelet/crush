package model

import (
	"cmp"
	"image"
	"maps"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/anim"
	"github.com/charmbracelet/crush/internal/ui/styles"
)

// Widgets are text plugins draw in the TUI (see config.WidgetConfig). Their
// frames are picked by the time since the animations started, and their text
// comes from plugin jobs (plugin_jobs.go), so drawing them never runs
// anything.

const (
	// pluginWidgetMaxLines caps the text a widget's command or a `crush
	// widget` call sets, so noisy output cannot take over the screen.
	pluginWidgetMaxLines = 20
	// pluginWidgetMinMainRows is how many rows the pane above a widget slot
	// keeps; a widget that would squeeze it further is left out.
	pluginWidgetMinMainRows = 5
)

// pluginWidget is a widget ready to lay out and draw.
type pluginWidget struct {
	name string
	cfg  config.WidgetConfig
	// text is what the widget shows instead of its frames when hasText is
	// set: its command's latest output, or what a job last set.
	text    string
	hasText bool
	// height is how many rows the widget takes: its text's, or its tallest
	// frame's, so an animation never shifts the layout.
	height int
}

// animated reports whether the widget cycles through frames.
func (w pluginWidget) animated() bool {
	return !w.hasText && len(w.cfg.Frames) > 1
}

// pluginWidgets returns the enabled widgets in slot that have something to
// show, in name order. There are none outside the landing and chat screens,
// nor while an inline editor is open, since it needs the room.
func (m *UI) pluginWidgets(slot config.WidgetSlot) []pluginWidget {
	if m.com == nil || m.com.Workspace == nil || m.activeInline != nil {
		return nil
	}
	if m.state != uiLanding && m.state != uiChat {
		return nil
	}
	cfg := m.com.Config()
	if cfg == nil || len(cfg.Widgets) == 0 {
		return nil
	}
	var widgets []pluginWidget
	for _, name := range slices.Sorted(maps.Keys(cfg.Widgets)) {
		w := pluginWidget{name: name, cfg: cfg.Widgets[name]}
		if w.cfg.Disabled || w.cfg.SlotOrDefault() != slot {
			continue
		}
		if text, ok := m.plugins.text[name]; ok {
			w.text, w.hasText = text, true
			w.height = lineCount(text)
		} else {
			for _, f := range w.cfg.Frames {
				w.height = max(w.height, lineCount(f.Text))
			}
		}
		if w.height > 0 {
			widgets = append(widgets, w)
		}
	}
	return widgets
}

// pluginSlotHeight returns how many rows to give the widgets in slot when
// the pane they are carved from has avail rows: enough for each widget, in
// order, that fits while the pane keeps pluginWidgetMinMainRows.
func (m *UI) pluginSlotHeight(slot config.WidgetSlot, avail int) int {
	budget := avail - pluginWidgetMinMainRows
	height := 0
	for _, w := range m.pluginWidgets(slot) {
		if height+w.height <= budget {
			height += w.height
		}
	}
	return height
}

// carveBottom splits rows off the bottom of r and returns them.
func carveBottom(r *image.Rectangle, rows int) image.Rectangle {
	rows = min(max(rows, 0), r.Dy())
	out := image.Rect(r.Min.X, r.Max.Y-rows, r.Max.X, r.Max.Y)
	r.Max.Y -= rows
	return out
}

// carvePromptWidgets splits the rows for the widgets above the prompt off
// the bottom of the chat pane, leaving room for the pills and the chat's
// bottom margin, and returns them; it is empty when no widget fits.
func (m *UI) carvePromptWidgets(chat *image.Rectangle) image.Rectangle {
	rows := m.pluginSlotHeight(config.WidgetSlotAbovePrompt, chat.Dy()-m.pillsAreaHeight()-1)
	if rows == 0 {
		return image.Rectangle{}
	}
	return carveBottom(chat, rows)
}

// drawPluginWidgets draws the widgets of slot into area, top to bottom.
// pluginSlotHeight sized area for some of them; picking them the same way,
// in the same order, lands on exactly those.
func (m *UI) drawPluginWidgets(scr uv.Screen, area uv.Rectangle, slot config.WidgetSlot) {
	if area.Dx() <= 0 || area.Dy() <= 0 {
		return
	}
	var blocks []string
	used := 0
	for _, w := range m.pluginWidgets(slot) {
		if used+w.height > area.Dy() {
			continue
		}
		used += w.height
		blocks = append(blocks, m.renderPluginWidget(w, area.Dx()))
	}
	uv.NewStyledString(strings.Join(blocks, "\n")).Draw(scr, area)
}

// renderPluginWidget renders a widget's current frame or text at width,
// colored and aligned as a block, so the shape of ASCII art survives
// centering.
func (m *UI) renderPluginWidget(w pluginWidget, width int) string {
	text, color := w.text, w.cfg.Color
	if !w.hasText {
		frame := w.cfg.Frames[min(m.plugins.frames[w.name], len(w.cfg.Frames)-1)]
		text, color = frame.Text, cmp.Or(frame.Color, w.cfg.Color)
	}

	// Every frame fills the widget's height, so a shorter one does not
	// pull the widgets below it up.
	lines := make([]string, w.height)
	blockWidth := 0
	for i, line := range strings.SplitN(text, "\n", w.height) {
		lines[i] = ansi.Truncate(strings.TrimSuffix(line, "\r"), width, "…")
		blockWidth = max(blockWidth, ansi.StringWidth(lines[i]))
	}

	style := lipgloss.NewStyle()
	if c := styles.ColorString(color); c != "" {
		style = style.Foreground(lipgloss.Color(c))
	}
	var indent string
	switch w.cfg.AlignOrDefault() {
	case config.WidgetAlignCenter:
		indent = strings.Repeat(" ", (width-blockWidth)/2)
	case config.WidgetAlignRight:
		indent = strings.Repeat(" ", width-blockWidth)
	}
	for i, line := range lines {
		if line != "" {
			lines[i] = indent + style.Render(line)
		}
	}
	return strings.Join(lines, "\n")
}

// pluginAnimationPaused reports whether widget animations should hold
// still: the terminal reported that its window lost focus.
func (m *UI) pluginAnimationPaused() bool {
	return m.caps.ReportFocusEvents && !m.notifyWindowFocused
}

// animatedPluginWidgets returns the widgets on screen that cycle through
// frames, or none while animations are paused.
func (m *UI) animatedPluginWidgets() []pluginWidget {
	if m.layout.promptWidgets.Dy() <= 0 || m.pluginAnimationPaused() {
		return nil
	}
	var animated []pluginWidget
	for _, w := range m.pluginWidgets(config.WidgetSlotAbovePrompt) {
		if w.animated() {
			animated = append(animated, w)
		}
	}
	return animated
}

// advancePluginFrames moves animated widgets to the frame due at now and
// reports whether any of them changed.
func (m *UI) advancePluginFrames(now time.Time) bool {
	changed := false
	for _, w := range m.animatedPluginWidgets() {
		i, _ := pluginFrameAt(w.cfg.Frames, now.Sub(m.plugins.epoch))
		if m.plugins.frames[w.name] != i {
			if m.plugins.frames == nil {
				m.plugins.frames = make(map[string]int)
			}
			m.plugins.frames[w.name] = i
			changed = true
		}
	}
	return changed
}

// nextPluginFrame returns when the next animated widget changes frame, or
// the zero time when none is animating.
func (m *UI) nextPluginFrame(now time.Time) time.Time {
	var next time.Time
	for _, w := range m.animatedPluginWidgets() {
		_, left := pluginFrameAt(w.cfg.Frames, now.Sub(m.plugins.epoch))
		next = earliest(next, now.Add(left))
	}
	return next
}

// pluginFrameAt returns which of frames shows at elapsed time into an
// animation that loops through them, and for how much longer.
func pluginFrameAt(frames []config.WidgetFrame, elapsed time.Duration) (int, time.Duration) {
	var cycle time.Duration
	for _, f := range frames {
		cycle += pluginFrameDuration(f)
	}
	pos := max(elapsed, 0) % cycle
	for i, f := range frames {
		d := pluginFrameDuration(f)
		if pos < d {
			return i, d - pos
		}
		pos -= d
	}
	return 0, pluginFrameDuration(frames[0])
}

// pluginFrameDuration is how long a frame shows, never shorter than one
// frame of the UI's own animations.
func pluginFrameDuration(f config.WidgetFrame) time.Duration {
	return max(f.DurationValue(), anim.FrameInterval())
}

// lineCount returns how many lines text spans; empty text spans none.
func lineCount(text string) int {
	if text == "" {
		return 0
	}
	return strings.Count(text, "\n") + 1
}

// capLines keeps the first pluginWidgetMaxLines lines of text.
func capLines(text string) string {
	lines := strings.SplitN(text, "\n", pluginWidgetMaxLines+1)
	if len(lines) > pluginWidgetMaxLines {
		lines = lines[:pluginWidgetMaxLines]
	}
	return strings.Join(lines, "\n")
}

// hasWidget reports whether widgets declares name.
func hasWidget(widgets map[string]config.WidgetConfig, name string) bool {
	_, ok := widgets[name]
	return ok
}

// earliest returns the earlier of a and b, ignoring zero times.
func earliest(a, b time.Time) time.Time {
	switch {
	case a.IsZero():
		return b
	case b.IsZero() || a.Before(b):
		return a
	default:
		return b
	}
}
