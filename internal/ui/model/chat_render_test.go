package model

import (
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

// countingMessageItem is a finished three-line message that counts renders.
type countingMessageItem struct {
	*list.Versioned
	id      string
	renders int
}

func newCountingItems(count int) ([]*countingMessageItem, []chat.MessageItem) {
	items := make([]*countingMessageItem, 0, count)
	msgs := make([]chat.MessageItem, 0, count)
	for idx := range count {
		item := &countingMessageItem{Versioned: list.NewVersioned(), id: strconv.Itoa(idx)}
		items = append(items, item)
		msgs = append(msgs, item)
	}
	return items, msgs
}

func (m *countingMessageItem) ID() string { return m.id }

func (m *countingMessageItem) Render(int) string {
	m.renders++
	return strings.Repeat(m.id+"\n", 2) + m.id
}

func (m *countingMessageItem) RawRender(width int) string { return m.Render(width) }

func TestChatSetSize_ReservesScrollbarColumn(t *testing.T) {
	t.Parallel()

	cases := []struct {
		mode  string
		width int
	}{
		{config.ScrollbarDefault, 79},
		{config.ScrollbarAlways, 79},
		{config.ScrollbarNever, 80},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			t.Parallel()
			chatView := NewChat(newTestUI().com, tc.mode)
			chatView.SetSize(80, 10)
			require.Equal(t, tc.width, chatView.list.Width(), "empty chat")

			_, msgs := newCountingItems(20)
			setChatMessages(t, chatView, msgs...)
			chatView.SetSize(80, 10)
			require.Equal(t, tc.width, chatView.list.Width(), "overflowing chat")
		})
	}
}

// TestChat_OverflowKeepsRenders pins that content growing past the viewport
// renders nothing again: the list width does not change at the threshold.
func TestChat_OverflowKeepsRenders(t *testing.T) {
	t.Parallel()

	const width, height = 80, 10
	chatView := NewChat(newTestUI().com, config.ScrollbarAlways)
	chatView.SetSize(width, height)
	scr := uv.NewScreenBuffer(width, height)
	items, msgs := newCountingItems(10)
	for _, msg := range msgs {
		chatView.AppendMessages(msg)
		chatView.ScrollToBottom()
		chatView.Draw(scr, scr.Bounds())
		chatView.SetSize(width, height)
		chatView.Draw(scr, scr.Bounds())
	}
	require.True(t, chatView.list.Overflows(height))
	for _, item := range items {
		require.Equal(t, 1, item.renders, "item %s", item.id)
	}
}

// TestApplyTheme_RendersOnlyVisibleItems pins that a theme swap keeps
// cached heights: the next frame, scrollbar included, renders only the
// items on screen.
func TestApplyTheme_RendersOnlyVisibleItems(t *testing.T) {
	t.Parallel()

	const width, height = 80, 10
	ui := newHostThemeTestUI(t, nil)
	ui.chat.scrollbarMode = config.ScrollbarAlways
	ui.chat.SetSize(width, height)
	items, msgs := newCountingItems(50)
	setChatMessages(t, ui.chat, msgs...)
	scr := uv.NewScreenBuffer(width, height)
	ui.chat.Draw(scr, scr.Bounds())
	ui.chat.list.TotalHeight()
	before := make([]int, len(items))
	for idx, item := range items {
		before[idx] = item.renders
	}

	theme, err := styles.LoadTheme("gruvbox-dark")
	require.NoError(t, err)
	ui.applyTheme(theme)
	ui.chat.Draw(scr, scr.Bounds())

	start, end := ui.chat.list.VisibleItemIndices()
	require.Greater(t, start, 0)
	for idx, item := range items {
		want := before[idx]
		if idx >= start && idx <= end {
			want++
		}
		require.Equal(t, want, item.renders, "item %d", idx)
	}
}

// streamedDoc mixes the block kinds the streaming renderer glues at.
const streamedDoc = "# Plan\n\nFirst we read the config and work out which provider is active, " +
	"then we decide what to change.\n\n- read the config\n- pick a provider\n  - nested step\n\n" +
	"```go\nfunc main() {\n\tfmt.Println(\"hi\")\n}\n```\n\n> A quote that is long enough to wrap " +
	"across more than one line at this width.\n\n1. one\n2. two\n\nDone.\n"

func assistantMessage(text string, finished bool) *message.Message {
	parts := []message.ContentPart{message.TextContent{Text: text}}
	if finished {
		parts = append(parts, message.Finish{Reason: message.FinishReasonEndTurn, Time: 1735689600})
	}
	return &message.Message{ID: "streamed", Role: message.Assistant, Parts: parts}
}

// TestApplyTheme_KeepsStreamedHeights pins the invariant Restyle relies on:
// the height a message reached by streaming matches a fresh render in the
// new theme, so kept heights never put scroll geometry off.
func TestApplyTheme_KeepsStreamedHeights(t *testing.T) {
	t.Parallel()

	const width, height = 60, 10
	ui := newHostThemeTestUI(t, nil)
	ui.chat.SetSize(width, height)
	item := chat.NewAssistantMessageItem(ui.com.Styles, assistantMessage("", false))
	setChatMessages(t, ui.chat, item)
	scr := uv.NewScreenBuffer(width, height)
	updater := item.(interface{ SetMessage(*message.Message) })
	for end := 8; end < len(streamedDoc); end += 8 {
		updater.SetMessage(assistantMessage(streamedDoc[:end], false))
		ui.chat.Draw(scr, scr.Bounds())
	}
	updater.SetMessage(assistantMessage(streamedDoc, true))
	ui.chat.Draw(scr, scr.Bounds())

	theme, err := styles.LoadTheme("gruvbox-dark")
	require.NoError(t, err)
	ui.applyTheme(theme)
	kept := ui.chat.list.TotalHeight()

	fresh := NewChat(ui.com, config.ScrollbarDefault)
	fresh.SetSize(width, height)
	setChatMessages(t, fresh, chat.NewAssistantMessageItem(ui.com.Styles, assistantMessage(streamedDoc, true)))
	require.Equal(t, fresh.list.TotalHeight(), kept)
}

// finishWarm runs the warm-up a chat command started to completion.
func finishWarm(t *testing.T, c *Chat, cmd tea.Cmd) {
	t.Helper()
	for cmd != nil {
		msg, ok := cmd().(chatWarmMsg)
		require.True(t, ok, "expected a warm step")
		var done bool
		cmd, done = c.WarmStep(msg.seq)
		require.True(t, done || cmd != nil, "warm-up stalled")
	}
	require.False(t, c.warmer.warming)
}

// TestChatSetMessages_WarmsInsteadOfRenderingOnDraw pins that opening a
// long session leaves the full-height scan to the warm-up: the first
// frame and the first scroll render only what they show, instead of
// freezing to render every message for the scrollbar thumb.
func TestChatSetMessages_WarmsInsteadOfRenderingOnDraw(t *testing.T) {
	t.Parallel()

	const width, height = 80, 10
	chatView := NewChat(newTestUI().com, config.ScrollbarAlways)
	chatView.SetSize(width, height)
	items, msgs := newCountingItems(200)
	cmd := chatView.SetMessages(msgs...)
	scr := uv.NewScreenBuffer(width, height)
	chatView.Draw(scr, scr.Bounds())
	chatView.ScrollBy(-height)
	chatView.Draw(scr, scr.Bounds())

	rendered := 0
	for _, item := range items {
		if item.renders > 0 {
			rendered++
		}
	}
	require.Less(t, rendered, 20, "drawing before warm-up rendered the whole transcript")

	require.NotNil(t, cmd, "loading a transcript must schedule the warm-up")
	finishWarm(t, chatView, cmd)
	for _, item := range items {
		require.Positive(t, item.renders, "item %s was not warmed", item.id)
	}
	chatView.Draw(scr, scr.Bounds())
	require.NotEqual(t, " ", scr.CellAt(width-1, 0).Content, "the scrollbar is back once warm")
}

// TestChatWarmStep_StopsAtBudget pins that a warming step renders for its
// time budget and then yields, however few messages that covers, so heavy
// messages cannot hold keystrokes behind a long step.
func TestChatWarmStep_StopsAtBudget(t *testing.T) {
	t.Parallel()

	chatView := NewChat(newTestUI().com, config.ScrollbarAlways)
	chatView.SetSize(80, 10)
	// Every reading of the clock is a millisecond after the last, as if
	// each message took a millisecond to render.
	var clock time.Time
	chatView.warmer.now = func() time.Time {
		clock = clock.Add(time.Millisecond)
		return clock
	}
	items, msgs := newCountingItems(100)
	cmd := chatView.SetMessages(msgs...)
	msg, ok := cmd().(chatWarmMsg)
	require.True(t, ok)

	perStep := int(warmBudget / time.Millisecond)
	for step := 1; ; step++ {
		next, done := chatView.WarmStep(msg.seq)
		if done {
			break
		}
		require.Equal(t, step*perStep, chatView.warmer.warmNext, "step %d", step)
		msg = next().(chatWarmMsg)
	}
	for _, item := range items {
		require.Equal(t, 1, item.renders, "item %s", item.id)
	}
}
