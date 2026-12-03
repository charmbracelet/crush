package model

import (
	"fmt"
	"image"
	"strings"
	"time"

	"charm.land/bubbles/v2/spinner"
	"charm.land/lipgloss/v2"

	"github.com/charmbracelet/crush/internal/home"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/charmbracelet/x/ansi"
)

// The home screen is one component rendered in two states: uiOnboarding
// before a model is connected and uiLanding afterwards. Both share the same
// axis, prompt surface, chip and bottom-anchored footer. Geometry lives here
// so Draw and the frame cache agree on it.
const (
	firstScreenMaxColumn = 76
	firstScreenMinColumn = 36
	// The prompt function reserves two columns. Chrome hangs there, so all
	// text begins two columns to the right of the surface edge.
	firstScreenAxisIndent = 2
	// Prompt row, padding row above, chip row and one row of breathing room.
	firstScreenEditorMargin = 4
	firstScreenNarrowWidth  = 60
)

// Ensō family: an open ring means incomplete, a turning arc means working,
// and a filled ring means ready.
const (
	ensoOpen = "○"
	ensoHalf = "◐"
	ensoFull = "●"
	homeBar  = "▎"
)

// homeDockFrames is how many animation frames the prompt takes to step
// from the home column down to the chat chrome. Three steps read as a
// settle without becoming a slide.
const homeDockFrames = 3

// ensoArc is the working animation: a quarter turn per frame, so the arc
// draws a full circle every four ticks. A frozen clock leaves the index
// where it is, so the glyph sits still instead of spinning.
var ensoArc = []string{"◜", "◝", "◞", "◟"}

// ensoSpinner is the same arc packaged for the components that ride an
// independent spinner tick (todos) rather than the shared clock.
var ensoSpinner = spinner.Spinner{Frames: ensoArc, FPS: time.Second / 12}

// homeDockState captures the editor rectangle the home prompt occupied
// when the first send docked, so the dock can interpolate from it.
type homeDockState struct {
	frame  int
	editor image.Rectangle
}

// startHomeDock arms the dock unless the user asked for reduced motion.
// The editor rectangle is read from the layout computed for the home
// state, which is still current at this point.
func (m *UI) startHomeDock() {
	if m.reduceMotion {
		return
	}
	m.homeDock = &homeDockState{editor: m.layout.editor}
}

// applyHomeDock slides the editor between its home and chat positions
// while the first send docks, growing the transcript above it. The prompt
// keeps rendering as the home surface for the duration of the dock, so
// the step reads as one surface settling rather than two screens.
func (m *UI) applyHomeDock(l *uiLayout) {
	d := m.homeDock
	if d == nil || m.state != uiChat {
		// Only the chat layout interpolates; a dock outliving its state
		// change (back to the home screen) leaves the layout alone.
		return
	}
	t := float64(d.frame) / float64(homeDockFrames)
	from, to := d.editor, l.editor
	top := from.Min.Y + int(float64(to.Min.Y-from.Min.Y)*t)
	bottom := from.Max.Y + int(float64(to.Max.Y-from.Max.Y)*t)
	l.editor = image.Rect(to.Min.X, top, to.Max.X, bottom)
	// The pills ride along directly above the prompt, as they do at rest.
	mainBottom := top - 1
	if h := l.pills.Dy(); h > 0 {
		l.pills.Max.Y = top
		l.pills.Min.Y = top - h
		mainBottom = l.pills.Min.Y - 1
	}
	if l.main.Dy() > 0 {
		l.main.Max.Y = max(l.main.Min.Y+1, mainBottom)
	}
}

// firstScreenMetrics returns the left edge and width of the quiet column.
// The column is centred, but clamped to the terminal on very narrow screens.
func firstScreenMetrics(width int) (offset, column int) {
	if width <= 0 {
		return 0, 0
	}
	column = min(firstScreenMaxColumn, max(firstScreenMinColumn, width))
	column = min(column, width)
	offset = max(0, (width-column)/2)
	return offset, column
}

// firstScreenInputWidth is the width the textarea should be given for the
// home prompt. The reserved prompt columns live inside this width.
func firstScreenInputWidth(editorWidth int) int {
	_, column := firstScreenMetrics(editorWidth)
	return max(1, column-firstScreenAxisIndent)
}

// firstScreenFill clamps the composed lines to the available height, then
// pads them so Ultraviolet can draw the block without leaking rows.
func firstScreenFill(lines []string, width, height int) string {
	if len(lines) > height {
		lines = lines[:height]
	}
	return lipgloss.NewStyle().Width(width).Height(height).Render(strings.Join(lines, "\n"))
}

// firstScreenPathParts splits a working directory into an elided parent and
// an emphasised leaf. The leaf and the git fact are never truncated; the
// parent is elided from the left so the useful end of the path survives.
func firstScreenPathParts(dir string) (parent, leaf string) {
	p := home.Short(dir)
	if !strings.HasPrefix(p, "~") {
		trimmed := strings.TrimRight(p, "/")
		parts := strings.Split(trimmed, "/")
		if len(parts) > 2 {
			return "…/" + parts[len(parts)-2] + "/", parts[len(parts)-1]
		}
	}
	i := strings.LastIndex(p, "/")
	if i < 0 {
		return "", p
	}
	parent, leaf = p[:i+1], p[i+1:]
	const maxParentWidth = 28
	if ansi.StringWidth(parent) > maxParentWidth {
		parts := strings.Split(strings.TrimRight(parent, "/"), "/")
		for len(parts) > 1 {
			candidate := "…/" + strings.Join(parts[1:], "/") + "/"
			if ansi.StringWidth(candidate) <= maxParentWidth {
				parent = candidate
				break
			}
			parts = parts[1:]
		}
	}
	return parent, leaf
}

// firstScreenContext renders the shared context grammar: where, then an
// optional git fact. Defaults are silent, so a clean tree adds no segment.
func (m *UI) firstScreenContext() string {
	s := m.com.Styles.FirstScreen
	parent, leaf := firstScreenPathParts(m.com.Workspace.WorkingDir())

	var segments []string
	if m.firstScreenProbe.Scratchpad {
		segments = append(segments, s.ContextParent.Render("scratchpad"))
	}
	if parent != "" || leaf != "" {
		segments = append(segments, s.ContextParent.Render(parent)+s.ContextLeaf.Render(leaf))
	}
	if m.firstScreenProbe.Scratchpad {
		segments = append(segments, s.ContextParent.Render("no git checkpoints"))
	} else if branch := m.gitBranchLabel(); branch != "" {
		if status := m.firstScreenProbe.GitStatus; status != "" && status != "clean" {
			branch += "*"
		}
		segments = append(segments, s.ContextParent.Render(branch))
	}
	return strings.Join(segments, " "+s.ContextParent.Render("·")+" ")
}

// firstScreenModelName returns the display name of a connected model.
func firstScreenModelName(model *workspace.AgentModel) string {
	if name := model.CatwalkCfg.Name; name != "" {
		return name
	}
	return model.ModelCfg.Model
}

// firstScreenView renders the static part of the home screen: the wordmark,
// the context line and any deviation-only hints. The prompt itself is
// rendered with the textarea in the editor rectangle.
func (m *UI) firstScreenView(width, height int) string {
	if height <= 0 || width <= 0 {
		return ""
	}
	s := m.com.Styles.FirstScreen
	offset, _ := firstScreenMetrics(width)
	pad := strings.Repeat(" ", offset+firstScreenAxisIndent)

	lines := []string{"", pad + s.Wordmark.Render("crush"), "", pad + m.firstScreenContext()}
	if width >= firstScreenNarrowWidth {
		// Quick starts are deviation-only, and they wear the same
		// two-tone grammar as every other key on screen: a lighter key
		// and a dimmer verb.
		if quick := m.firstScreenQuickStarts(); len(quick) > 0 {
			var rows []string
			for _, action := range quick {
				key, verb, _ := strings.Cut(action, " ")
				rows = append(rows, s.HintKey.Render(key)+" "+s.HintText.Render(verb))
			}
			lines = append(lines, "", pad+strings.Join(rows, "  ·  "))
		}
		if title := m.firstScreenProbe.LastSessionTitle; title != "" {
			age := m.firstScreenProbe.LastSessionAge
			resume := `resume "` + title + `"`
			if age != "" {
				resume += " · " + age
			}
			resume += " · ctrl+s"
			lines = append(lines, "", pad+s.ContextParent.Render(resume))
		}
	}
	return firstScreenFill(lines, width, height)
}

// firstScreenChip renders the connected-state chip. The key sits at the
// right edge of the measure and appears only once, next to its object.
// The glyph carries the state: an open ring means no model yet, a turning
// arc means connecting, a half ring is the three-frame fill as the ring
// closes, and a filled ring names the model.
func (m *UI) firstScreenChip(column int) string {
	s := m.com.Styles.FirstScreen
	narrow := column < firstScreenNarrowWidth

	glyph, state, verb := s.Dot.Render(ensoOpen), "no model yet", "set up"
	model := m.selectedLargeModel()
	switch {
	case m.homeConnecting:
		glyph, state, verb = s.Dot.Render(m.ensoArcFrame()), "connecting", ""
	case model != nil:
		glyph, state, verb = s.Dot.Render(ensoFull), firstScreenModelName(model), "switch"
	}
	if m.homeConnectFrames > 0 {
		glyph = s.Dot.Render(ensoHalf)
	}
	if narrow {
		verb = ""
	}

	left := glyph + "  " + s.Status.Render(state)
	if mode := m.permModeCached(); mode != permission.PermissionModeNormal {
		left = s.Warn.Render("! ") + left
	}
	right := s.HintKey.Render("ctrl+l")
	if verb != "" {
		right += " " + s.HintText.Render(verb)
	}
	gap := max(1, column-firstScreenAxisIndent-ansi.StringWidth(left)-ansi.StringWidth(right))
	return left + strings.Repeat(" ", gap) + right
}

// firstScreenBusy renders the ensō arc and the elapsed time while the
// agent works under the home prompt. It is the one thing that moves; the
// elapsed counter is the only live number on the screen.
func (m *UI) firstScreenBusy() string {
	if !m.isAgentBusy() {
		return ""
	}
	s := m.com.Styles.FirstScreen
	elapsed := ""
	if !m.homeBusySince.IsZero() {
		elapsed = "  " + s.HintText.Render(homeElapsed(time.Since(m.homeBusySince)))
	}
	return s.Dot.Render(m.ensoArcFrame()) + "  " + s.Status.Render("working") + elapsed
}

// homeElapsed formats a duration for the busy line: seconds under a
// minute, then whole minutes.
func homeElapsed(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	return fmt.Sprintf("%dm %02ds", int(d.Minutes()), int(d.Seconds())%60)
}

// ensoArcFrame returns the current working glyph.
func (m *UI) ensoArcFrame() string {
	return ensoArc[m.homeFrame%len(ensoArc)]
}

// homeAnimating reports whether the home screen has anything moving. It
// is consulted only when a tick could be armed, so the per-update cost of
// a still screen stays constant.
func (m *UI) homeAnimating() bool {
	return m.homeConnectFrames > 0 || m.homeConnecting || m.isAgentBusy()
}

// firstScreenEditorView renders the filled prompt surface and the chip. When
// background colours are disabled the surface degrades to rules above and
// below the input.
func (m *UI) firstScreenEditorView(width int) string {
	if width <= 0 {
		return ""
	}
	s := m.com.Styles.FirstScreen
	offset, column := firstScreenMetrics(width)
	// The surface hangs two columns left of the axis; the chrome under
	// it (chip, busy line, notice) is text and starts on the axis.
	pad := strings.Repeat(" ", offset)
	textPad := pad + strings.Repeat(" ", firstScreenAxisIndent)
	narrow := column < firstScreenNarrowWidth
	surface := s.Surface.Width(column)

	var lines []string
	if m.isTransparent {
		rule := s.Hairline.Render(strings.Repeat(styles.SectionSeparator, column))
		if !narrow {
			lines = append(lines, pad+rule)
		}
		for _, line := range strings.Split(m.textarea.View(), "\n") {
			lines = append(lines, pad+line)
		}
		if !narrow {
			lines = append(lines, pad+rule)
		}
	} else {
		surfaceBg := s.Surface.GetBackground()
		surfaceLine := func(line string) string {
			return common.PaintBackground(surface.Render(line), surfaceBg)
		}
		if !narrow {
			lines = append(lines, pad+surfaceLine(""))
		}
		for _, line := range strings.Split(m.textarea.View(), "\n") {
			lines = append(lines, pad+surfaceLine(line))
		}
		if !narrow {
			lines = append(lines, pad+surfaceLine(""))
		}
	}
	lines = append(lines, textPad+m.firstScreenChip(column))
	if busy := m.firstScreenBusy(); busy != "" {
		lines = append(lines, textPad+busy)
	}
	if m.firstScreenNotice != "" {
		lines = append(lines, textPad+s.Notice.Render(m.firstScreenNotice))
	}
	return strings.Join(lines, "\n")
}

// homeFooter renders the state-aware, bottom-anchored key bar. Global keys
// live here; local keys stay on the object they act on.
func (m *UI) homeFooter(width int) string {
	if width <= 0 {
		return ""
	}
	s := m.com.Styles.FirstScreen
	key := func(k, verb string) string {
		out := s.HintKey.Render(k)
		if verb != "" {
			out += " " + s.HintText.Render(verb)
		}
		return out
	}
	// The footer is the home chrome's last line: its text starts on the
	// same axis as the column above it.
	offset, _ := firstScreenMetrics(width)
	pad := strings.Repeat(" ", offset+firstScreenAxisIndent)
	if width < firstScreenNarrowWidth {
		return pad + key("ctrl+p", "")
	}
	// Two pairs only: the home screen keeps its global keys to the ones
	// that act on it. ctrl+l lives on the chip; the full help is a chat
	// surface, so it is not advertised where it does nothing.
	sep := "  " + s.HintText.Render("·") + "  "
	return pad + key("ctrl+p", "commands") + sep + key("ctrl+c", "quit")
}
