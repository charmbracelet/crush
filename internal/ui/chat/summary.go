package chat

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/common"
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
// setting: one line saying what they did, which expands into a box that
// shows them in full. The box is at most maxHeight lines tall and scrolls on
// its own, so a long run stays easy to get past.
type SummaryItem struct {
	*list.Versioned
	*focusableMessageItem

	id       string
	sty      *styles.Styles
	summary  Summary
	expanded bool

	children  []list.Item
	maxHeight int
	offset    int
	// follow keeps the box scrolled to the end as the run grows, once the
	// user scrolled there.
	follow bool

	box        []string
	boxWidth   int
	boxVersion uint64
}

var (
	_ MessageItem         = (*SummaryItem)(nil)
	_ Expandable          = (*SummaryItem)(nil)
	_ Animatable          = (*SummaryItem)(nil)
	_ list.Focusable      = (*SummaryItem)(nil)
	_ list.MouseClickable = (*SummaryItem)(nil)
)

// summaryBoxChrome is the width the box adds around the folded items: a
// rule on the left, and a space and the scrollbar on the right.
const summaryBoxChrome = 3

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

// Version implements [list.Item]. An expanded summary shows its folded
// items, so it changes whenever one of them does.
func (s *SummaryItem) Version() uint64 {
	v := s.Versioned.Version()
	if s.expanded {
		v = v*31 + s.childrenVersion()
	}
	return v
}

func (s *SummaryItem) childrenVersion() uint64 {
	v := uint64(len(s.children))
	for _, c := range s.children {
		v = v*31 + c.Version()
	}
	return v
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

// SetChildren sets the folded items the box shows, in order.
func (s *SummaryItem) SetChildren(children []list.Item) {
	if slices.Equal(s.children, children) {
		return
	}
	s.children = children
	s.Bump()
}

// SetMaxHeight sets how many lines of the folded items the box shows at
// once.
func (s *SummaryItem) SetMaxHeight(h int) {
	if s.maxHeight == h {
		return
	}
	s.maxHeight = h
	s.Bump()
}

// Expanded reports whether the folded items are shown.
func (s *SummaryItem) Expanded() bool {
	return s.expanded
}

// ToggleExpanded implements [Expandable].
func (s *SummaryItem) ToggleExpanded() bool {
	s.expanded = !s.expanded
	s.offset, s.follow = 0, false
	s.Bump()
	return s.expanded
}

// ScrollBy scrolls the box by lines and reports whether it moved. It does
// not move at either end, so the caller can scroll the chat instead.
func (s *SummaryItem) ScrollBy(lines int) bool {
	if !s.expanded || lines == 0 {
		return false
	}
	maxOffset := len(s.box) - s.viewHeight(len(s.box))
	offset := min(max(s.offset+lines, 0), maxOffset)
	if offset == s.offset || maxOffset <= 0 {
		return false
	}
	s.offset = offset
	s.follow = offset == maxOffset
	s.Bump()
	return true
}

func (s *SummaryItem) viewHeight(total int) int {
	if s.maxHeight <= 0 {
		return total
	}
	return min(total, s.maxHeight)
}

// Spinning implements [Animatable]: an expanded box animates the running
// tools it shows.
func (s *SummaryItem) Spinning() bool {
	if !s.expanded {
		return false
	}
	for _, c := range s.children {
		if a, ok := c.(Animatable); ok && a.Spinning() {
			return true
		}
	}
	return false
}

// Advance implements [Animatable]. The children bump their own versions,
// which the summary's version folds in.
func (s *SummaryItem) Advance() bool {
	changed := false
	for _, c := range s.children {
		if a, ok := c.(Animatable); ok && a.Spinning() && a.Advance() {
			changed = true
		}
	}
	return changed
}

// HandleMouseClick implements [list.MouseClickable]: a click on the
// summary line toggles it. Clicks inside the box are left alone, so text
// in it can be selected.
func (s *SummaryItem) HandleMouseClick(btn ansi.MouseButton, _, y int) bool {
	return btn == ansi.MouseLeft && y == 0
}

// RawRender implements [MessageItem].
func (s *SummaryItem) RawRender(width int) string {
	arrow := "▸"
	if s.expanded {
		arrow = "▾"
	}
	line := s.sty.Messages.AssistantInfoIcon.Render(arrow) + " " +
		s.sty.Messages.AssistantInfoModel.Render(s.summary.String())
	line = ansi.Truncate(line, max(0, width-MessageLeftPaddingTotal), "…")
	if !s.expanded {
		return line
	}
	inner := max(1, width-MessageLeftPaddingTotal-summaryBoxChrome)
	lines := s.boxLines(inner)
	h := s.viewHeight(len(lines))
	maxOffset := len(lines) - h
	if s.follow {
		s.offset = maxOffset
	}
	s.offset = min(max(s.offset, 0), maxOffset)

	var bar []string
	if sb := common.Scrollbar(s.sty, h, len(lines), h, s.offset); sb != "" {
		bar = strings.Split(sb, "\n")
	}
	rule := s.sty.Dialog.ScrollbarTrack.Render("│")
	var sb strings.Builder
	sb.WriteString(line)
	for i, l := range lines[s.offset : s.offset+h] {
		l = ansi.Truncate(l, inner, "")
		sb.WriteString("\n" + rule + l + strings.Repeat(" ", max(0, inner-ansi.StringWidth(l))))
		if i < len(bar) {
			sb.WriteString(" " + bar[i])
		}
	}
	return sb.String()
}

// boxLines renders the folded items at width, one blank line apart. The
// lines are kept until an item changes, so scrolling only re-slices them.
func (s *SummaryItem) boxLines(width int) []string {
	v := s.childrenVersion()
	if s.box != nil && s.boxWidth == width && s.boxVersion == v {
		return s.box
	}
	parts := make([]string, 0, len(s.children))
	for _, c := range s.children {
		if out := strings.TrimRight(c.Render(width), "\n"); out != "" {
			parts = append(parts, out)
		}
	}
	s.box = strings.Split(strings.Join(parts, "\n\n"), "\n")
	s.boxWidth, s.boxVersion = width, v
	return s.box
}

// Render implements [MessageItem].
func (s *SummaryItem) Render(width int) string {
	prefix := s.sty.Messages.ToolCallBlurred.Render()
	if s.focused {
		prefix = s.sty.Messages.ToolCallFocused.Render()
	}
	return prefixLines(s.RawRender(width), prefix)
}

// thinkingView shows only the thinking of an assistant message whose
// text stays in view.
type thinkingView struct {
	a *AssistantMessageItem
}

// ThinkingView returns an item that renders only the thinking of a, for a
// summary to show what it folded away from a.
func ThinkingView(a *AssistantMessageItem) list.Item {
	return thinkingView{a}
}

func (t thinkingView) Render(width int) string {
	return t.a.RenderThinking(width)
}

func (t thinkingView) Version() uint64 {
	return t.a.Version()
}
