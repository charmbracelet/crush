package chat

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
)

// SummaryID returns the id of the summary that folds away the run of items
// starting with the item firstID.
func SummaryID(firstID string) string {
	return "summary:" + firstID
}

// Summary counts what a folded run of items did.
type Summary struct {
	Thinking bool
	Tools    int
	Files    int
	Failed   int
	Running  int
}

// String renders the counts as a short sentence, e.g.
// "Thinking, 4 tools used, 1 file edited".
func (s Summary) String() string {
	var parts []string
	if s.Thinking {
		parts = append(parts, "Thinking")
	}
	if s.Tools > 0 {
		parts = append(parts, plural(s.Tools, "tool used", "tools used"))
	}
	if s.Files > 0 {
		parts = append(parts, plural(s.Files, "file edited", "files edited"))
	}
	if s.Failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", s.Failed))
	}
	if s.Running > 0 {
		parts = append(parts, fmt.Sprintf("%d running", s.Running))
	}
	if len(parts) == 0 {
		return "Working"
	}
	return strings.Join(parts, ", ")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// EditedFile returns the file a tool call writes to, for the tools that
// change files.
func EditedFile(tc message.ToolCall) (string, bool) {
	switch tc.Name {
	case tools.EditToolName, tools.MultiEditToolName, tools.WriteToolName:
	default:
		return "", false
	}
	var params struct {
		FilePath string `json:"file_path"`
	}
	if err := json.Unmarshal([]byte(tc.Input), &params); err != nil || params.FilePath == "" {
		return "", false
	}
	return params.FilePath, true
}

// EffectiveStatus returns the status a tool item shows, which takes its
// result into account.
func EffectiveStatus(t ToolMessageItem) ToolStatus {
	if s, ok := t.(interface{ computeStatus() ToolStatus }); ok {
		return s.computeStatus()
	}
	return t.Status()
}

// SummaryItem stands in for a run of items folded away by the verbosity
// setting: one line saying what they did, which expands to show them.
type SummaryItem struct {
	*list.Versioned
	*focusableMessageItem

	id       string
	sty      *styles.Styles
	summary  Summary
	expanded bool
}

var (
	_ MessageItem         = (*SummaryItem)(nil)
	_ Expandable          = (*SummaryItem)(nil)
	_ list.Focusable      = (*SummaryItem)(nil)
	_ list.MouseClickable = (*SummaryItem)(nil)
)

// NewSummaryItem creates a collapsed summary with the given id.
func NewSummaryItem(sty *styles.Styles, id string) *SummaryItem {
	v := list.NewVersioned()
	return &SummaryItem{
		Versioned:            v,
		focusableMessageItem: newFocusableMessageItem(v),
		id:                   id,
		sty:                  sty,
	}
}

// ID implements [MessageItem].
func (s *SummaryItem) ID() string {
	return s.id
}

// SetSummary updates the counts shown.
func (s *SummaryItem) SetSummary(summary Summary) {
	if s.summary == summary {
		return
	}
	s.summary = summary
	s.Bump()
}

// Summary returns the counts shown.
func (s *SummaryItem) Summary() Summary {
	return s.summary
}

// Expanded reports whether the folded items are shown.
func (s *SummaryItem) Expanded() bool {
	return s.expanded
}

// ToggleExpanded implements [Expandable].
func (s *SummaryItem) ToggleExpanded() bool {
	s.expanded = !s.expanded
	s.Bump()
	return s.expanded
}

// HandleMouseClick implements [list.MouseClickable]: a click anywhere on
// the line toggles it.
func (s *SummaryItem) HandleMouseClick(btn ansi.MouseButton, _, _ int) bool {
	return btn == ansi.MouseLeft
}

// RawRender implements [MessageItem].
func (s *SummaryItem) RawRender(width int) string {
	arrow := "▸"
	if s.expanded {
		arrow = "▾"
	}
	line := s.sty.Messages.AssistantInfoIcon.Render(arrow) + " " +
		s.sty.Messages.AssistantInfoModel.Render(s.summary.String())
	return ansi.Truncate(line, max(0, width-MessageLeftPaddingTotal), "…")
}

// Render implements [MessageItem].
func (s *SummaryItem) Render(width int) string {
	prefix := s.sty.Messages.ToolCallBlurred.Render()
	if s.focused {
		prefix = s.sty.Messages.ToolCallFocused.Render()
	}
	return prefix + s.RawRender(width)
}
