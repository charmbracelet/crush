package model

import (
	"image/color"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/chat"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// selectedText returns the cells of a rendered item drawn as selected.
func selectedText(u *UI, rendered string, width int) string {
	lines := strings.Split(rendered, "\n")
	buf := uv.NewScreenBuffer(width, len(lines))
	uv.NewStyledString(rendered).Draw(&buf, buf.Bounds())
	selection := u.com.Styles.TextSelection.GetBackground()
	var sb strings.Builder
	for y := range lines {
		for x := range width {
			if cell := buf.CellAt(x, y); cell != nil && cell.Style.Bg != nil && colorful(cell.Style.Bg) == colorful(selection) {
				sb.WriteString(cell.Content)
			}
		}
	}
	return sb.String()
}

func colorful(c color.Color) [3]uint32 {
	r, g, b, _ := c.RGBA()
	return [3]uint32{r >> 8, g >> 8, b >> 8}
}

// Double-clicking a word selects and copies that word, in every kind of
// message and wherever its lines wrap.
func TestDoubleClickSelectsTheWordUnderThePointer(t *testing.T) {
	t.Parallel()
	const text = "- **Introduced by** `d38ea0f8aa5c` (#148). Its predecessors tested clean.\n" +
		"- **Fixed by** `eb96d541d798` (#162, merged 2026-09-06), \"don't clamp cursor row in relative cursor mode\".\n" +
		"- The #155 reproduction switches at the same commits, lacks it at `d38ea0f` and has it at `eb96d54` and main."
	u := newTestUI()
	sty := u.com.Styles
	shell := message.Message{ID: "m2", Role: message.User, Parts: []message.ContentPart{message.ShellCommand{Command: "git log", Output: text}}}
	user := message.Message{ID: "m1", Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: text}}}
	for name, item := range map[string]chat.MessageItem{
		"subagent report": chat.NewSubAgentReportItem(sty, message.SubAgentReport{Label: "betty-review", Output: text}),
		"job report":      chat.NewJobReportItem(sty, message.SubAgentReport{Label: "go test", Job: "001", Output: text}),
		"shell command":   chat.ExtractMessageItems(sty, &shell, nil, "")[0],
		"user message":    chat.ExtractMessageItems(sty, &user, nil, "")[0],
	} {
		for _, width := range []int{50, 77, 78, 79, 80, 100, 140} {
			c := NewChat(u.com, "")
			c.SetSize(width, 60)
			c.SetMessages(item)
			width := c.list.Width()
			found := false
			for y, line := range strings.Split(ansi.Strip(item.Render(width)), "\n") {
				before, _, ok := strings.Cut(line, "eb96d541d798")
				if !ok {
					continue
				}
				found = true
				x := ansi.StringWidth(before)
				for _, at := range []int{x, x + 5, x + 11} {
					c.ClearMouse()
					c.applyHighlightRange(0, 0, item)
					c.selectWord(0, at, y)
					c.applyHighlightRange(0, 0, item)
					require.Equal(t, "eb96d541d798", c.HighlightContent(), "%s copied, width %d", name, width)
					require.Equal(t, "eb96d541d798", selectedText(u, item.Render(width), width), "%s drawn, width %d", name, width)
				}
			}
			require.True(t, found, "%s, width %d", name, width)
		}
	}
}
