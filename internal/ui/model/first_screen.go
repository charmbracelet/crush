package model

import (
	"fmt"
	"sort"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/charmbracelet/crush/internal/home"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/charmbracelet/x/ansi"
)

// The first screen is a landing, not a form: one small wordmark, a single
// invitation, an input, and a quiet status line. Everything else is negative
// space. Geometry lives here so Draw and the frame cache agree on it.
const (
	firstScreenMaxColumn    = 64
	firstScreenMinColumn    = 36
	firstScreenEditorMargin = 14 // room for the input box, status and hints
)

// firstScreenMetrics returns the left offset and width of the quiet column.
// The column sits slightly left of centre so the composition stays asymmetric.
func firstScreenMetrics(width int) (offset, column int) {
	column = min(firstScreenMaxColumn, max(firstScreenMinColumn, width))
	offset = max(0, (width-column)/2)
	return offset, column
}

// firstScreenInputWidth is the width the textarea should be given for the
// first screen. The border lives inside this width.
func firstScreenInputWidth(editorWidth int) int {
	_, column := firstScreenMetrics(editorWidth)
	return max(1, column-2)
}

// firstScreenDot returns a slow breathing glyph. The shared animation clock
// advances at 20fps, so each glyph holds for about a second.
var firstScreenDots = []string{"·", "◦", "○", "●"}

func (m *UI) firstScreenDot() string {
	if m.animClock.frozen {
		return firstScreenDots[len(firstScreenDots)-1]
	}
	return firstScreenDots[(m.firstScreenFrame/20)%len(firstScreenDots)]
}

func (m *UI) firstScreenLine(prefix, text string) string {
	return prefix + m.com.Styles.FirstScreen.Hairline.Render(styles.BorderThin) + " " + text
}

func firstScreenModelName(model *workspace.AgentModel) string {
	if name := model.CatwalkCfg.Name; name != "" {
		return name
	}
	return model.ModelCfg.Model
}

// firstScreenFill clamps the composed lines to the available height, then
// pads them so Ultraviolet can draw the block without leaking rows.
func firstScreenFill(lines []string, width, height int) string {
	if len(lines) > height {
		lines = lines[:height]
	}
	return lipgloss.NewStyle().Width(width).Height(height).Render(strings.Join(lines, "\n"))
}

// firstScreenContextDetail renders instruction files, language servers and
// MCP servers from already-memoized state. It never probes on a render path.
func (m *UI) firstScreenContextDetail() string {
	var parts []string
	if files := m.firstScreenProbe.ContextFiles; len(files) > 0 {
		parts = append(parts, strings.Join(files, " · "))
	}
	if names := m.firstScreenLSPNames(); len(names) > 0 {
		sort.Strings(names)
		label := strings.Join(names, ",")
		if errs := m.lspErrorCount(); errs > 0 {
			label += fmt.Sprintf(" (%d)", errs)
		}
		parts = append(parts, label)
	}
	if n := len(m.mcpStates); n > 0 {
		parts = append(parts, fmt.Sprintf("%d mcp", n))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "  ·  ")
}

// firstScreenProviderLabel only speaks up when the environment scan actually
// found a credential. Otherwise the quiet status under the input carries the
// provider state, so the screen does not say the same thing twice.
func (m *UI) firstScreenProviderLabel() string {
	if provider := m.firstScreenProbe.Provider; provider != "" {
		return "provider  " + provider
	}
	return ""
}

// firstScreenView renders the static part of the first screen: the wordmark,
// the intent line, the project context and the invitation above the input.
// Tall terminals get the full situation line; compact terminals get one
// whisper bar instead.
func (m *UI) firstScreenView(width, height int) string {
	if height <= 0 {
		return ""
	}
	s := m.com.Styles.FirstScreen
	offset, _ := firstScreenMetrics(width)
	prefix := strings.Repeat(" ", offset)
	_, column := firstScreenMetrics(width)
	line := func(text string) string {
		return m.firstScreenLine(prefix, ansi.Truncate(text, max(1, column-2), "…"))
	}

	// Keep the path short enough that branch, dirtiness and language still
	// fit inside the calm column on deeply nested directories.
	cwd := ansi.Truncate(home.Short(m.com.Workspace.WorkingDir()), 28, "…")
	branch := m.gitBranchLabel()
	status := m.firstScreenProbe.GitStatus

	// Compact terminals collapse the whole overview into a single whisper bar.
	if m.height > 0 && m.height < 18 {
		parts := []string{cwd}
		if branch != "" {
			parts = append(parts, branch)
		}
		if status != "" && status != "clean" {
			parts[0] += "*"
			parts = append(parts, status)
		}
		if names := m.firstScreenLSPNames(); len(names) > 0 {
			sort.Strings(names)
			parts = append(parts, "lsp:"+names[0])
		}
		if model := m.selectedLargeModel(); model != nil {
			parts = append(parts, firstScreenModelName(model))
		}
		return firstScreenFill([]string{"", line(s.Context.Render(strings.Join(parts, "  ·  "))), ""}, width, height)
	}

	medium := m.height >= 18 && m.height <= 27
	context := cwd
	if branch != "" {
		context += "  ·  " + branch
	}
	if status != "" {
		context += "  ·  " + status
	}
	if lang := m.firstScreenProbe.Language; lang != "" {
		context += "  ·  " + lang
	}
	if m.firstScreenProbe.Scratchpad {
		// Put the notice first so truncation of a long cwd never hides it.
		context = "scratchpad · no git checkpoints  ·  " + context
	}

	lines := []string{
		"",
		line(s.Wordmark.Render("crush")),
		"",
		line(s.Tagline.Render("Less noise. More presence.")),
		"",
		line(s.Context.Render(context)),
	}
	if !medium {
		if detail := m.firstScreenContextDetail(); detail != "" {
			lines = append(lines, "", line(s.Context.Render(detail)))
		}
	}
	if provider := m.firstScreenProviderLabel(); provider != "" {
		lines = append(lines, "", line(s.Status.Render(provider)))
	}
	lines = append(lines, "", line(s.Prompt.Render("What shall we build?")))
	if quick := m.firstScreenQuickStarts(); len(quick) > 0 {
		lines = append(lines, "", line(s.HintText.Render("quick  "+strings.Join(quick, "  ·  "))))
	}
	lines = append(lines, "")
	return firstScreenFill(lines, width, height)
}

// firstScreenEditorView renders the input box and the quiet status/help lines
// below it. Keeping these in the editor block preserves the textarea cursor
// plumbing while letting the rest of the screen stay still.
func (m *UI) firstScreenEditorView(width int) string {
	s := m.com.Styles.FirstScreen
	offset, column := firstScreenMetrics(width)
	prefix := strings.Repeat(" ", offset)

	inputWidth := min(column, width-offset)
	input := s.InputEdge.Copy().
		Border(lipgloss.NormalBorder(), true).
		Width(max(0, inputWidth-2)).
		Render(m.textarea.View())

	boxLines := strings.Split(input, "\n")
	for i := range boxLines {
		boxLines[i] = prefix + boxLines[i]
	}
	lines := append(boxLines, "")
	if model := m.selectedLargeModel(); model != nil {
		lines = append(lines, prefix+s.Status.Render(s.Dot.Render(m.firstScreenDot())+"  "+firstScreenModelName(model)+" · ready"))
	} else {
		lines = append(lines, prefix+s.Status.Render(s.Dot.Render("○")+"  no provider yet"))
	}
	lines = append(lines, "")

	key := func(k, label string) string { return s.HintKey.Render(k) + " " + s.HintText.Render(label) }
	sep := s.HintText.Render("  ·  ")
	hint := key("enter", "begin") + sep + key("ctrl+l", "model") + sep + key("ctrl+p", "commands")
	lines = append(lines, prefix+hint)
	if m.firstScreenNotice != "" {
		lines = append(lines, prefix+s.Notice.Render(m.firstScreenNotice))
	}
	return strings.Join(lines, "\n")
}
