package chat

import (
	"encoding/json"
	"fmt"
	"image"
	"slices"
	"strings"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/anim"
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
	*highlightableMessageItem

	id       string
	sty      *styles.Styles
	summary  Summary
	expanded bool

	children  []list.Item
	maxHeight int
	// anim is the spinner shown at the bottom while a folded item runs
	// out of view, since its own spinner is folded away with it.
	anim   *anim.Anim
	offset int
	// follow keeps the box scrolled to the end as the run grows, once the
	// user scrolled there.
	follow bool

	// box caches the folded items' rendered lines, and where each item
	// starts in them and how tall it is, for routing clicks.
	box        []string
	boxItems   []list.Item
	boxStarts  []int
	boxHeights []int
	boxWidth   int
	boxVersion uint64
}

var (
	_ MessageItem         = (*SummaryItem)(nil)
	_ Expandable          = (*SummaryItem)(nil)
	_ Animatable          = (*SummaryItem)(nil)
	_ list.Focusable      = (*SummaryItem)(nil)
	_ list.MouseClickable = (*SummaryItem)(nil)
	_ list.Highlightable  = (*SummaryItem)(nil)
	_ animRestyler        = (*SummaryItem)(nil)
)

// summaryBoxRule is the width of the rule on the left of the box, and
// summaryBoxChrome the width the box adds around the folded items in all:
// the rule, and a space and the scrollbar on the right.
const (
	summaryBoxRule   = 1
	summaryBoxChrome = summaryBoxRule + 2
)

// NewSummaryItem creates a collapsed summary with the given id.
func NewSummaryItem(sty *styles.Styles, id string) *SummaryItem {
	v := list.NewVersioned()
	return &SummaryItem{
		Versioned:                v,
		focusableMessageItem:     newFocusableMessageItem(v),
		highlightableMessageItem: defaultHighlighter(sty, v),
		id:                       id,
		sty:                      sty,
		anim: anim.New(anim.Settings{
			ID:          id,
			Size:        15,
			GradColorA:  sty.WorkingGradFromColor,
			GradColorB:  sty.WorkingGradToColor,
			LabelColor:  sty.WorkingLabelColor,
			CycleColors: true,
			Suffix:      common.CurrentElapsed,
			SuffixColor: sty.WorkingTimerColor,
		}),
	}
}

// restyleAnim implements [animRestyler].
func (s *SummaryItem) restyleAnim() {
	s.anim.SetColors(
		s.sty.WorkingLabelColor,
		s.sty.WorkingGradFromColor,
		s.sty.WorkingGradToColor,
		s.sty.WorkingTimerColor,
	)
}

// ID implements [MessageItem].
func (s *SummaryItem) ID() string {
	return s.id
}

// Version implements [list.Item]. An expanded summary shows its folded
// items, so it changes whenever one of them does, and any summary changes
// when its spinner comes or goes.
func (s *SummaryItem) Version() uint64 {
	v := s.Versioned.Version()
	if s.expanded {
		v = v*31 + s.childrenVersion()
	}
	v *= 2
	if s.Spinning() {
		v++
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

// ScrollToEdge scrolls the box to its top, or its bottom, and reports
// whether the box scrolls at all. A box at that end already counts, so a
// repeated key stays in the box.
func (s *SummaryItem) ScrollToEdge(bottom bool) bool {
	maxOffset := len(s.box) - s.viewHeight(len(s.box))
	if !s.expanded || maxOffset <= 0 {
		return false
	}
	offset := 0
	if bottom {
		offset = maxOffset
	}
	if offset != s.offset || s.follow != bottom {
		s.offset, s.follow = offset, bottom
		s.Bump()
	}
	return true
}

func (s *SummaryItem) viewHeight(total int) int {
	if s.maxHeight <= 0 {
		return total
	}
	return min(total, s.maxHeight)
}

// Spinning implements [Animatable]: the summary animates while a folded
// item runs, in its box or with its own spinner.
func (s *SummaryItem) Spinning() bool {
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
	if s.expanded {
		for _, c := range s.children {
			if a, ok := c.(Animatable); ok && a.Spinning() && a.Advance() {
				changed = true
			}
		}
	}
	if s.Spinning() && s.anim.Advance() {
		s.Bump()
		changed = true
	}
	return changed
}

// spinnerInView reports whether a running item shows its own spinner in
// the box lines from offset to offset+h.
func (s *SummaryItem) spinnerInView(offset, h int) bool {
	for i, c := range s.boxItems {
		start, end := s.boxStarts[i], s.boxStarts[i]+s.boxHeights[i]
		if a, ok := c.(Animatable); ok && a.Spinning() && start < offset+h && end > offset {
			return true
		}
	}
	return false
}

// HandleMouseClick implements [list.MouseClickable]: a click on the
// summary line toggles it. A click inside the box goes to the item under
// it, so long thinking and tool output can be expanded there; the summary
// itself stays open.
func (s *SummaryItem) HandleMouseClick(btn ansi.MouseButton, x, y int) bool {
	if btn != ansi.MouseLeft {
		return false
	}
	if y == 0 {
		return true
	}
	if !s.expanded {
		return false
	}
	if y-1 >= s.viewHeight(len(s.box)) {
		return false
	}
	line := s.offset + y - 1
	for i, c := range s.boxItems {
		start, end := s.boxStarts[i], s.boxStarts[i]+s.boxHeights[i]
		if line < start || line >= end {
			continue
		}
		mc, ok := c.(list.MouseClickable)
		if !ok || !mc.HandleMouseClick(btn, x-summaryBoxRule, line-start) {
			return false
		}
		if e, ok := c.(Expandable); ok {
			e.ToggleExpanded()
			// Stay on what was clicked rather than follow the end the
			// expansion pushed down.
			s.follow = false
		}
		return false
	}
	return false
}

// layout returns the summary line and, when expanded, the lines of the
// box in view with the scrollbar beside them. spinner reports whether the
// summary shows its own spinner at the bottom: while a folded item runs
// and its spinner is not in view.
func (s *SummaryItem) layout(width int) (line string, window, bar []string, inner int, spinner bool) {
	arrow := "▸"
	if s.expanded {
		arrow = "▾"
	}
	line = s.sty.Messages.AssistantInfoIcon.Render(arrow) + " " +
		s.sty.Messages.AssistantInfoModel.Render(s.summary.String())
	line = ansi.Truncate(line, max(0, width-MessageLeftPaddingTotal), "…")
	if !s.expanded {
		return line, nil, nil, 0, s.Spinning()
	}
	inner = max(1, width-MessageLeftPaddingTotal-summaryBoxChrome)
	lines := s.boxLines(inner)
	h := s.viewHeight(len(lines))
	maxOffset := len(lines) - h
	if s.follow {
		s.offset = maxOffset
	}
	s.offset = min(max(s.offset, 0), maxOffset)
	if sb := common.Scrollbar(s.sty, h, len(lines), h, s.offset); sb != "" {
		bar = strings.Split(sb, "\n")
	}
	spinner = s.Spinning() && !s.spinnerInView(s.offset, h)
	return line, lines[s.offset : s.offset+h], bar, inner, spinner
}

// RawRender implements [MessageItem].
func (s *SummaryItem) RawRender(width int) string {
	line, window, bar, inner, spinner := s.layout(width)
	rule := s.sty.Dialog.ScrollbarTrack.Render("│")
	var sb strings.Builder
	sb.WriteString(line)
	for i, l := range window {
		l = ansi.Truncate(l, inner, "")
		sb.WriteString("\n" + rule + l + strings.Repeat(" ", max(0, inner-ansi.StringWidth(l))))
		if i < len(bar) {
			sb.WriteString(" " + bar[i])
		}
	}
	height := len(window) + 1
	if spinner {
		sb.WriteString("\n\n" + s.anim.Render())
		height += 2
	}
	return s.renderHighlighted(sb.String(), width, height)
}

// HighlightedText returns the selected text, without the box's rule and
// scrollbar.
func (s *SummaryItem) HighlightedText(width int) string {
	line, window, _, inner, _ := s.layout(width)
	var sb strings.Builder
	sb.WriteString(line)
	for _, l := range window {
		sb.WriteString("\n " + ansi.Truncate(l, inner, ""))
	}
	text := list.HighlightContent(sb.String(), image.Rect(0, 0, width, len(window)+1),
		s.startLine, s.startCol, s.endLine, s.endCol)
	// The box lines start under the rule and the items' own padding.
	indent := strings.Repeat(" ", summaryBoxRule+MessageLeftPaddingTotal)
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimPrefix(l, indent)
	}
	return strings.Join(lines, "\n")
}

// boxLines renders the folded items at width, one blank line apart. The
// lines are kept until an item changes, so scrolling only re-slices them.
func (s *SummaryItem) boxLines(width int) []string {
	v := s.childrenVersion()
	if s.box != nil && s.boxWidth == width && s.boxVersion == v {
		return s.box
	}
	s.box = s.box[:0]
	s.boxItems, s.boxStarts, s.boxHeights = s.boxItems[:0], s.boxStarts[:0], s.boxHeights[:0]
	for _, c := range s.children {
		out := strings.TrimRight(c.Render(width), "\n")
		if out == "" {
			continue
		}
		if len(s.box) > 0 {
			s.box = append(s.box, "")
		}
		lines := strings.Split(out, "\n")
		s.boxItems = append(s.boxItems, c)
		s.boxStarts = append(s.boxStarts, len(s.box))
		s.boxHeights = append(s.boxHeights, len(lines))
		s.box = append(s.box, lines...)
	}
	if s.box == nil {
		s.box = []string{}
	}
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

// HandleMouseClick implements [list.MouseClickable]: the view is all
// thinking box, so any click on it expands or collapses the thinking.
func (t thinkingView) HandleMouseClick(btn ansi.MouseButton, _, _ int) bool {
	return btn == ansi.MouseLeft
}

// ToggleExpanded implements [Expandable].
func (t thinkingView) ToggleExpanded() bool {
	return t.a.ToggleExpanded()
}
