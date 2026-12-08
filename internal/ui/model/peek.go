package model

import (
	"strings"

	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/x/ansi"
)

// peekMaxLines caps the peek body so the overlay never covers the
// transcript.
const peekMaxLines = 10

// peekLabel returns the dispatch label of the selected subagent item, or
// the empty string when the item is not a dispatch.
func peekLabel(item chat.MessageItem) string {
	if labeled, ok := item.(interface{ DispatchLabel() string }); ok {
		return labeled.DispatchLabel()
	}
	return ""
}

// peekLines renders the most recent nested tool activity of the selected
// subagent as one line each, oldest first.
func peekLines(item chat.MessageItem, width int) []string {
	container, ok := item.(chat.NestedToolContainer)
	if !ok {
		return nil
	}
	nested := container.NestedTools()
	if len(nested) == 0 {
		return nil
	}
	start := max(0, len(nested)-peekMaxLines)
	lines := make([]string, 0, len(nested)-start)
	for _, n := range nested[start:] {
		line := n.Render(width)
		if i := strings.IndexByte(line, '\n'); i >= 0 {
			line = line[:i]
		}
		line = ansi.Truncate(line, width, "…")
		if strings.TrimSpace(ansi.Strip(line)) == "" {
			continue
		}
		lines = append(lines, line)
	}
	return lines
}

// peekView builds the peek pane for the selected subagent. It reports false
// when the pane is closed or the selection is not a subagent.
func (m *UI) peekView(width int) (string, bool) {
	if !m.peekOpen || width <= 0 {
		return "", false
	}
	item, ok := m.chat.SelectedMessageItem()
	if !ok {
		return "", false
	}
	if _, ok := item.(chat.SessionNavigable); !ok {
		return "", false
	}

	label := peekLabel(item)
	// The frame adds a border and one column of padding on each side, so
	// the body is narrower than the pane.
	bodyWidth := max(1, width-4)
	lines := peekLines(item, bodyWidth)

	t := m.com.Styles
	title := "peek"
	if label != "" {
		title = "peek · " + label
	}

	var b strings.Builder
	b.WriteString(t.Editor.PeekTitle.Render(title))
	b.WriteByte('\n')
	if len(lines) == 0 {
		b.WriteString(t.Editor.PeekHint.Render("no activity yet"))
	} else {
		b.WriteString(strings.Join(lines, "\n"))
	}
	b.WriteByte('\n')
	b.WriteString(t.Editor.PeekHint.Render("esc close · enter open full session"))

	return t.Editor.PeekFrame.Width(bodyWidth).Render(b.String()), true
}
