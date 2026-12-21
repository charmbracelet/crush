package model

import (
	"image"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// chatBarX is the column of the chat's scrollbar on screen.
func chatBarX(u *UI) int {
	return u.layout.main.Min.X + u.chat.list.Width()
}

func TestChatScrollbar_HoverLightsThumb(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	require.NotContains(t, u.View().Content, styles.ScrollbarLit)

	u.Update(tea.MouseMotionMsg{X: chatBarX(u), Y: u.layout.main.Min.Y + 1})
	require.Contains(t, u.View().Content, styles.ScrollbarLit, "the pointer on the bar lights the thumb")

	u.Update(tea.MouseMotionMsg{X: chatBarX(u) - 1, Y: u.layout.main.Min.Y + 1})
	require.NotContains(t, u.View().Content, styles.ScrollbarLit, "leaving the bar puts it out")
}

func TestChatScrollbar_BlurPutsOutHover(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	u.Update(tea.MouseMotionMsg{X: chatBarX(u), Y: u.layout.main.Min.Y + 1})
	require.Contains(t, u.View().Content, styles.ScrollbarLit)

	u.Update(tea.BlurMsg{})
	require.NotContains(t, u.View().Content, styles.ScrollbarLit, "the pointer went with the focus")
}

// TestChatScrollbar_ReleaseTakesHeldMotion checks that a drag still ends
// where the pointer was let go when the input filter held back its last
// motion and delivers it with the release.
func TestChatScrollbar_ReleaseTakesHeldMotion(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	u.View()
	bottom := u.chat.list.Offset()
	u.Update(tea.MouseClickMsg{X: chatBarX(u), Y: u.layout.main.Min.Y, Button: tea.MouseLeft})
	require.Zero(t, u.chat.list.Offset())

	end := tea.Mouse{X: chatBarX(u), Y: u.height, Button: tea.MouseLeft}
	u.Update(heldMotionMsg{motion: tea.MouseMotionMsg(end), then: tea.MouseReleaseMsg(end)})
	require.Equal(t, bottom, u.chat.list.Offset())
	require.False(t, u.chat.bar.Dragging())
}

func TestChatScrollbar_DragScrolls(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	u.View()
	bottom := u.chat.list.Offset()
	require.Positive(t, bottom, "the chat starts at the end of its content")

	// A press on the track at the top brings the thumb there.
	top := u.layout.main.Min.Y
	u.Update(tea.MouseClickMsg{X: chatBarX(u), Y: top, Button: tea.MouseLeft})
	require.Zero(t, u.chat.list.Offset())
	require.False(t, u.chat.mouseDown, "a press on the bar selects no text")
	require.True(t, u.chat.bar.Dragging())

	u.Update(tea.MouseMotionMsg{X: chatBarX(u), Y: top + 5, Button: tea.MouseLeft})
	mid := u.chat.list.Offset()
	require.Positive(t, mid)
	require.Less(t, mid, bottom)

	// The drag goes on wherever the pointer goes.
	u.Update(tea.MouseMotionMsg{X: 0, Y: u.height, Button: tea.MouseLeft})
	require.Equal(t, bottom, u.chat.list.Offset(), "the end of the track is the end of the content")

	u.Update(tea.MouseReleaseMsg{X: 0, Y: u.height, Button: tea.MouseLeft})
	require.False(t, u.chat.bar.Dragging())
	require.False(t, u.chat.bar.Hovered(), "let go off the bar, it is no longer lit")
}

// TestScrollbarDragOutlastsRightClick checks that a right click during a
// drag of a scrollbar or a text selection leaves the drag going: only the
// left release ends it.
func TestScrollbarDragOutlastsRightClick(t *testing.T) {
	t.Parallel()
	rightClick := func(u *UI, x, y int) {
		u.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight})
		u.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseRight})
	}
	t.Run("chat selection", func(t *testing.T) {
		t.Parallel()
		u := newFrameTestUI(t)
		frame := u.View().Content
		x := u.layout.main.Min.X + 1
		from, to := rowOf(t, frame, "line 190"), rowOf(t, frame, "line 195")
		u.Update(tea.MouseClickMsg{X: x, Y: from, Button: tea.MouseLeft})
		rightClick(u, x, from)
		u.Update(tea.MouseMotionMsg{X: x + 3, Y: to, Button: tea.MouseLeft})
		require.True(t, u.chat.HasHighlight(), "the drag goes on and selects")
	})
	t.Run("chat", func(t *testing.T) {
		t.Parallel()
		u := newFrameTestUI(t)
		u.View()
		bottom := u.chat.list.Offset()
		x, y := chatBarX(u), u.layout.main.Min.Y
		u.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
		require.Zero(t, u.chat.list.Offset())

		rightClick(u, x, y)
		u.Update(tea.MouseMotionMsg{X: x, Y: u.height, Button: tea.MouseLeft})
		require.Equal(t, bottom, u.chat.list.Offset(), "the drag goes on")

		u.Update(tea.MouseReleaseMsg{X: x, Y: u.height, Button: tea.MouseLeft})
		require.False(t, u.chat.bar.Dragging(), "the left release ends it")
	})
	t.Run("inline question", func(t *testing.T) {
		t.Parallel()
		var choices []question.Choice
		for i := range 30 {
			id := strconv.Itoa(i)
			choices = append(choices, question.Choice{ID: id, Label: "Choice " + id})
		}
		u := newFrameTestUI(t)
		u.activeInline = dialog.NewQuestionForm(u.com.Styles, question.Request{Questions: []question.Question{{
			ID: "pick", Type: question.TypeSingleChoice, Text: "Pick", Choices: choices,
		}}})
		u.focusActiveInline(uiFocusEditor)
		u.updateLayoutAndSize()

		// The bar is the rightmost column of bar glyphs in the editor.
		lines := strings.Split(ansi.Strip(u.View().Content), "\n")
		x, top, end := -1, -1, -1
		for y := u.layout.editor.Min.Y; y < u.layout.editor.Max.Y; y++ {
			for col, r := range []rune(lines[y]) {
				if string(r) != styles.ScrollbarThumb && string(r) != styles.ScrollbarTrack {
					continue
				}
				if col > x {
					x, top = col, y
				}
				if col == x {
					end = y
				}
			}
		}
		require.GreaterOrEqual(t, x, 0, "the question overflows")
		require.NotContains(t, u.View().Content, "Choice 29")

		u.Update(tea.MouseClickMsg{X: x, Y: top, Button: tea.MouseLeft})
		rightClick(u, x, top)
		u.Update(tea.MouseMotionMsg{X: x, Y: end, Button: tea.MouseLeft})
		require.True(t, strings.Contains(u.View().Content, "Choice 29"), "the drag goes on to the end")
	})
}

func TestChatScrollbar_HoverKeepsAutoHiddenBarShown(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	u.chat.scrollbarMode = config.ScrollbarDefault
	u.View()
	require.False(t, u.chat.scrollbarVisible)
	row := u.layout.main.Min.Y + 1

	u.Update(tea.MouseMotionMsg{X: chatBarX(u) - 3, Y: row})
	require.False(t, u.chat.scrollbarVisible, "three columns off the bar is too far to show it")
	u.Update(tea.MouseMotionMsg{X: chatBarX(u) - 2, Y: row})
	require.True(t, u.chat.scrollbarVisible, "the pointer near the bar shows it")
	require.NotContains(t, u.View().Content, styles.ScrollbarLit, "only the pointer on it lights it")
	u.Update(scrollbarHideMsg{seq: u.chat.scrollbarHideSeq})
	require.True(t, u.chat.scrollbarVisible, "the bar stays while the pointer is near it")

	u.Update(tea.MouseMotionMsg{X: chatBarX(u), Y: row})
	u.Update(scrollbarHideMsg{seq: u.chat.scrollbarHideSeq})
	require.True(t, u.chat.scrollbarVisible, "the bar stays while the pointer is on it")

	u.Update(tea.MouseMotionMsg{X: chatBarX(u) - 3, Y: row})
	require.Equal(t, u.chat.scrollbarHideSeq, u.chat.scrollbarHideArmed, "going away arms its timeout")
	u.Update(scrollbarHideMsg{seq: u.chat.scrollbarHideSeq})
	require.False(t, u.chat.scrollbarVisible)

	u.Update(tea.MouseMotionMsg{X: chatBarX(u) - 1, Y: row})
	require.True(t, u.chat.scrollbarVisible, "coming back near shows it again")

	setChatMessages(t, u.chat, frameTestItems("fresh")...)
	require.False(t, u.chat.scrollbarVisible, "a new session starts with the bar hidden")
	u.Update(tea.MouseMotionMsg{X: chatBarX(u) - 2, Y: row})
	require.True(t, u.chat.scrollbarVisible, "the pointer still near shows it once it moves")
}

// TestChatScrollbar_GripTakesTheLitThumb checks that the lit thumb widens
// into a grip on both sides, which a press grabs and which lights no
// message, and that beside a thumb the pointer is not on, a press goes to
// the messages.
func TestChatScrollbar_GripTakesTheLitThumb(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	x := chatBarX(u)
	// A row of the thumb beside a message, which the pointer could light.
	thumb := -1
	rows := strings.Split(u.View().Content, "\n")
	for y := u.layout.main.Min.Y; y < u.layout.main.Max.Y; y++ {
		if ansi.Strip(ansi.Cut(rows[y], x, x+1)) == styles.ScrollbarThumb && strings.Contains(ansi.Strip(rows[y]), "line ") {
			thumb = y
		}
	}
	require.Positive(t, thumb, "the chat overflows")
	bottom := u.chat.list.Offset()

	u.Update(tea.MouseClickMsg{X: x - 1, Y: thumb, Button: tea.MouseLeft})
	require.False(t, u.chat.bar.Dragging(), "an unlit thumb has no grip")
	u.Update(tea.MouseReleaseMsg{X: x - 1, Y: thumb, Button: tea.MouseLeft})

	u.Update(tea.MouseMotionMsg{X: x, Y: thumb})
	u.invalidateFrames()
	onBar := u.View().Content
	require.Equal(t, styles.ScrollbarGripLeft, cellAt(onBar, x-1, thumb))
	require.Equal(t, styles.ScrollbarGripRight, cellAt(onBar, x+1, thumb), "the chat's grip reaches into the blank column right of it")
	u.Update(tea.MouseMotionMsg{X: x - 1, Y: thumb})
	u.invalidateFrames()
	require.Equal(t, onBar, u.View().Content, "the grip keeps the bar lit and lights no message")

	u.Update(tea.MouseClickMsg{X: x + 1, Y: thumb, Button: tea.MouseLeft})
	require.True(t, u.chat.bar.Dragging(), "a press on the grip grabs the thumb")
	require.False(t, u.chat.mouseDown, "and selects no text")
	u.Update(tea.MouseMotionMsg{X: x + 1, Y: u.layout.main.Min.Y, Button: tea.MouseLeft})
	require.Less(t, u.chat.list.Offset(), bottom, "dragging the grip scrolls")
	u.Update(tea.MouseReleaseMsg{X: x + 1, Y: u.layout.main.Min.Y, Button: tea.MouseLeft})
	require.False(t, u.chat.bar.Dragging())
}

// TestPointerMotion_OverNothingServesLastFrame checks that the pointer
// moving over nothing that reacts to it costs no render, so that the
// terminal reporting every motion does not slow the UI down.
func TestPointerMotion_OverNothingServesLastFrame(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	first := u.View()
	hits, misses := u.frames.hits, u.frames.misses

	u.Update(tea.MouseMotionMsg{X: 5, Y: 3})
	require.Equal(t, first.Content, u.View().Content)
	require.Equal(t, hits, u.frames.hits, "the frame cache is not even asked")
	require.Equal(t, misses, u.frames.misses)

	// A change of the screen in between is drawn, not served stale.
	u.Update(tea.MouseMotionMsg{X: chatBarX(u), Y: u.layout.main.Min.Y})
	lit := u.View().Content
	require.NotEqual(t, first.Content, lit)
	u.Update(tea.MouseMotionMsg{X: chatBarX(u), Y: u.layout.main.Min.Y + 1})
	require.Equal(t, lit, u.View().Content)
	require.True(t, strings.Contains(lit, styles.ScrollbarLit))
}

// spotTestItem is a message with a link on columns 4 to 8 of its first row.
type spotTestItem struct{ focusableTestItem }

func (m *spotTestItem) Spot(x, y int) (int, int, bool) { return 4, 8, y == 0 && x >= 4 && x < 8 }

// rowOf is the row of a rendered screen that shows text.
func rowOf(t *testing.T, content, text string) int {
	t.Helper()
	for y, row := range strings.Split(content, "\n") {
		if strings.Contains(ansi.Strip(row), text) {
			return y
		}
	}
	t.Fatalf("%q is not on the screen", text)
	return -1
}

func TestChatHover_LightsTheMessageAndLinkUnderThePointer(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	setChatMessages(t, u.chat,
		&spotTestItem{focusableTestItem{testMessageItem: testMessageItem{id: "a", text: "see link and more"}}},
		&focusableTestItem{testMessageItem: testMessageItem{id: "b", text: "another message"}},
	)
	u.chat.Blur()
	frame := u.View().Content
	x, y := u.layout.main.Min.X, rowOf(t, frame, "see link")
	other := rowOf(t, frame, "another")
	away := tea.MouseMotionMsg{X: x + 5, Y: u.height - 1}
	// bar is the left column of the message on row, a row tall.
	bar := func(row int) image.Rectangle { return image.Rect(x, row, x+1, row+1) }

	// These messages draw text where a bar goes, which lights as rows do.
	plain := drawnScreen(u)
	u.Update(tea.MouseMotionMsg{X: x + 12, Y: y})
	requireHoverPainted(t, u, plain, drawnScreen(u), bar(y), "the message under the pointer lights its left column")
	u.Update(tea.MouseMotionMsg{X: x + 13, Y: y})
	require.True(t, u.pointerStill, "moving within it changes nothing")

	// plain now shows the message lit, as the pointer left it.
	u.Update(tea.MouseMotionMsg{X: x + 5, Y: y})
	requireHoverPainted(t, u, plain, drawnScreen(u), image.Rect(x+4, y, x+8, y+1), "the link under the pointer lights too")

	u.Update(away)
	require.Equal(t, frame, u.View().Content, "leaving the messages puts it all out")
	plain = drawnScreen(u)
	u.Update(tea.MouseMotionMsg{X: x + 5, Y: other})
	requireHoverPainted(t, u, plain, drawnScreen(u), bar(other), "the column follows the pointer")
}

// The bar left of the message under the pointer steps up a weight in its
// own colour, and a message without a bar gets a thin muted one. A message
// shown selected keeps its bar, while one selected in a blurred chat, which
// shows no selection, lights like any other.
func TestChatHover_ThickensTheMessageBar(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	sty := u.com.Styles
	text := func(s string) []message.ContentPart {
		return []message.ContentPart{message.TextContent{Text: s}, message.Finish{Reason: message.FinishReasonEndTurn}}
	}
	setChatMessages(t, u.chat,
		chat.NewUserMessageItem(sty, &message.Message{ID: "q", Role: message.User, Parts: text("a question")}, attachments.NewRenderer(sty.Attachments)),
		chat.NewAssistantMessageItem(sty, &message.Message{ID: "a", Role: message.Assistant, Parts: text("an answer")}),
	)
	u.chat.Blur()
	x, frame := u.layout.main.Min.X, u.View().Content
	rows := []int{rowOf(t, frame, "a question"), rowOf(t, frame, "an answer")}
	heavy := func(c uv.Cell) uv.Cell {
		c.Content, c.Style.Fg = "┃", sty.Messages.ToolCallBlurred.GetForeground()
		return c
	}
	muted := func(c uv.Cell) uv.Cell {
		c.Content, c.Style.Fg = "│", sty.Messages.ToolCallBlurred.GetForeground()
		return c
	}
	kept := func(c uv.Cell) uv.Cell { return c }
	for _, tc := range []struct {
		name     string
		item     int                   // the message under the pointer
		selected int                   // the selected message
		focused  bool                  // whether the chat shows its selection
		bar      string                // the bar without the pointer
		lit      func(uv.Cell) uv.Cell // the bar under the pointer
	}{
		{"user", 0, 1, true, "│", heavy},
		{"assistant", 1, 0, true, " ", muted},
		{"selected user", 0, 0, true, "▌", kept},
		{"selected assistant", 1, 1, true, "▌", kept},
		{"user selected in a blurred chat", 0, 0, false, "│", heavy},
	} {
		u.Update(tea.MouseMotionMsg{X: x + 5, Y: u.height - 1})
		u.chat.SetSelected(tc.selected)
		if tc.focused {
			u.chat.Focus()
		} else {
			u.chat.Blur()
		}
		plain := drawnScreen(u)
		row := rows[tc.item]
		u.Update(tea.MouseMotionMsg{X: x + 5, Y: row})
		lit := drawnScreen(u)
		for y := row; y < row+u.chat.list.ItemHeight(tc.item); y++ {
			c := *plain.CellAt(x, y)
			require.Equal(t, tc.bar, c.Content, "%s: the bar on row %d", tc.name, y)
			c = tc.lit(c)
			plain.SetCell(x, y, &c)
		}
		requireHoverPainted(t, u, plain, lit, image.Rectangle{}, tc.name)
	}
}

// The link under the pointer lights as rows do, and nothing lights over a
// text selection or while a button is down.
func TestChatHover_StaysOutOfTheWay(t *testing.T) {
	t.Parallel()
	// open shows a message with a link, and returns a point on the link
	// and the cells it covers.
	open := func(t *testing.T) (*UI, image.Point, image.Rectangle) {
		u := newFrameTestUI(t)
		setChatMessages(t, u.chat,
			&spotTestItem{focusableTestItem{testMessageItem: testMessageItem{id: "a", text: "see link and more"}}},
			&focusableTestItem{testMessageItem: testMessageItem{id: "b", text: "another message"}},
		)
		u.chat.Blur()
		x, y := u.layout.main.Min.X, rowOf(t, u.View().Content, "see link")
		return u, image.Pt(x+5, y), image.Rect(x+4, y, x+8, y+1)
	}
	// requireSpot asserts that the cells of spot in got are those in want,
	// painted as the pointer lights them when lit.
	requireSpot := func(t *testing.T, u *UI, want, got *uv.ScreenBuffer, spot image.Rectangle, lit bool, msg string) {
		t.Helper()
		if lit {
			common.PaintHover(want, u.com.Styles, spot)
		}
		for x := spot.Min.X; x < spot.Max.X; x++ {
			require.Equal(t, want.CellAt(x, spot.Min.Y), got.CellAt(x, spot.Min.Y), "%s: cell %d", msg, x)
		}
	}

	t.Run("lit as rows are", func(t *testing.T) {
		t.Parallel()
		u, link, spot := open(t)
		plain := drawnScreen(u)
		u.Update(tea.MouseMotionMsg{X: link.X, Y: link.Y})
		requireSpot(t, u, plain, drawnScreen(u), spot, true, "the link lights")
	})

	t.Run("selection", func(t *testing.T) {
		t.Parallel()
		u, link, spot := open(t)
		u.Update(tea.MouseClickMsg{X: spot.Min.X - 2, Y: link.Y, Button: tea.MouseLeft})
		u.Update(tea.MouseMotionMsg{X: spot.Max.X + 2, Y: link.Y, Button: tea.MouseLeft})
		u.Update(tea.MouseReleaseMsg{X: spot.Max.X + 2, Y: link.Y, Button: tea.MouseLeft})
		require.True(t, u.chat.HasHighlight())
		selected := drawnScreen(u)
		u.Update(tea.MouseMotionMsg{X: link.X, Y: link.Y})
		requireHoverPainted(t, u, selected, drawnScreen(u), image.Rectangle{}, "nothing lights over a selection")
	})

	t.Run("held button", func(t *testing.T) {
		t.Parallel()
		u, link, spot := open(t)
		u.Update(tea.MouseMotionMsg{X: link.X, Y: link.Y})
		u.Update(tea.MouseClickMsg{X: link.X, Y: link.Y, Button: tea.MouseLeft})
		held := drawnScreen(u)
		u.Update(tea.MouseReleaseMsg{X: link.X, Y: link.Y, Button: tea.MouseLeft})
		u.Update(tea.MouseMotionMsg{X: link.X, Y: link.Y})
		requireSpot(t, u, held, drawnScreen(u), spot, true, "the link is dark while held and lights again after")
	})
}

func TestChatHover_FollowsScrolling(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	u.chat.Blur()
	frame := u.View().Content
	x, y := u.layout.main.Min.X, rowOf(t, frame, "line 190")
	plain := drawnScreen(u)
	scrollOnlyUpdate(u, -1)
	plainUp := drawnScreen(u)
	scrollOnlyUpdate(u, 1)

	u.Update(tea.MouseMotionMsg{X: x + 3, Y: y})
	lit := drawnScreen(u)
	requireHoverPainted(t, u, plain, lit, image.Rect(x, y, x+1, y+1), "the message under the pointer lights")
	scrollOnlyUpdate(u, -1)
	require.Equal(t, plainUp.Render(), drawnScreen(u).Render(), "scrolled a row, the gap between two messages is under the pointer")
	scrollOnlyUpdate(u, 1)
	require.Equal(t, lit.Render(), drawnScreen(u).Render(), "scrolled back, the message lights again")
}

// A frame served from the cache skips drawing the chat, yet what the chat
// lights still follows the pointer.
func TestChatHover_FollowsCachedFrames(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	u.chat.Blur()
	x := u.layout.main.Min.X + 3
	// Messages are two rows apart, so gap and gap+2 are blank.
	gap := rowOf(t, u.View().Content, "line 190") + 1
	move := func(y int) string {
		u.Update(tea.MouseMotionMsg{X: x, Y: y})
		return u.View().Content
	}

	move(gap)
	scrollOnlyUpdate(u, -1) // Line 190 lights under the pointer.
	scrollOnlyUpdate(u, 1)
	move(gap + 2)
	move(gap)
	hits := u.frames.hits
	scrollOnlyUpdate(u, -1)
	require.Greater(t, u.frames.hits, hits, "line 190 lit comes from the cache")
	got := move(gap + 1)
	u.invalidateFrames()
	require.Equal(t, u.View().Content, got, "the message the pointer left goes dark")
}

// newSidebarTestUI is a UI whose sidebar lists more files than it shows.
func newSidebarTestUI(t *testing.T) *UI {
	t.Helper()
	u := newFrameTestUI(t)
	u.com.Workspace = &testWorkspace{cfg: &config.Config{Options: &config.Options{}}}
	u.focus = uiFocusEditor
	u.session = &session.Session{ID: "sess"}
	paths := make([]string, 80)
	for i := range paths {
		paths[i] = "file" + strconv.Itoa(i) + ".go"
	}
	u.sessionFiles = sidebarTestFiles(paths...)
	u.View()
	require.True(t, u.sidebarScrollable)
	return u
}

// sidebarBar is the column of the sidebar's scrollbar on screen and the row
// it starts on.
func sidebarBar(u *UI) (x, top int) {
	return u.layout.sidebar.Max.X - 1, u.layout.sidebar.Max.Y - u.sidebarContentHeight
}

func TestWheel_ScrollsWhatIsUnderThePointer(t *testing.T) {
	t.Parallel()
	u := newSidebarTestUI(t)
	chatTop := u.chat.list.Offset()

	side := u.layout.sidebar.Min.Add(image.Pt(2, 5))
	u.Update(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: side.X, Y: side.Y}, DeltaY: 3})
	require.Equal(t, 3, u.sidebarOffset, "the wheel over the sidebar scrolls it")
	require.True(t, u.sidebarScrollbarVisible)
	require.Equal(t, chatTop, u.chat.list.Offset())

	u.focus = uiFocusSidebar
	u.Update(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: u.layout.main.Min.X + 2, Y: u.layout.main.Min.Y + 2}, DeltaY: -3})
	require.Equal(t, chatTop-3, u.chat.list.Offset(), "the wheel over the chat scrolls it, whatever has focus")
	require.Equal(t, 3, u.sidebarOffset)
}

func TestSidebarScrollbar_DragScrolls(t *testing.T) {
	t.Parallel()
	u := newSidebarTestUI(t)
	x, top := sidebarBar(u)

	u.Update(tea.MouseClickMsg{X: x, Y: u.layout.sidebar.Max.Y - 1, Button: tea.MouseLeft})
	require.Equal(t, u.sidebarMaxOffsetVal, u.sidebarOffset, "a press at the end of the track shows the end")
	require.True(t, u.sidebarBar.Dragging())
	require.Equal(t, uiFocusSidebar, u.focus)

	u.Update(tea.MouseMotionMsg{X: 0, Y: 0, Button: tea.MouseLeft})
	require.Zero(t, u.sidebarOffset, "the drag goes on wherever the pointer goes")

	u.Update(tea.MouseReleaseMsg{X: 0, Y: 0, Button: tea.MouseLeft})
	require.False(t, u.sidebarBar.Dragging())
	require.False(t, u.sidebarBar.Hovered())

	u.Update(tea.MouseMotionMsg{X: x, Y: top})
	require.Equal(t, styles.ScrollbarGripLeft, cellAt(u.View().Content, x-1, top), "the lit thumb widens into a grip")
	u.Update(tea.MouseClickMsg{X: x - 1, Y: top, Button: tea.MouseLeft})
	require.True(t, u.sidebarBar.Dragging(), "a press on the grip grabs the thumb")
	u.Update(tea.MouseReleaseMsg{X: x - 1, Y: top, Button: tea.MouseLeft})
	require.Zero(t, u.sidebarOffset, "grabbing the thumb does not move it")

	u.Update(tea.MouseClickMsg{X: x, Y: u.layout.sidebar.Max.Y - 1, Button: tea.MouseRight})
	require.Zero(t, u.sidebarOffset, "only the left button takes the bar")
}

func TestSidebarScrollbar_HoverShowsAndLightsIt(t *testing.T) {
	t.Parallel()
	u := newSidebarTestUI(t)
	x, top := sidebarBar(u)
	require.False(t, u.sidebarScrollbarVisible)

	u.Update(tea.MouseMotionMsg{X: x - 3, Y: top})
	require.False(t, u.sidebarScrollbarVisible, "three columns off the bar is too far to show it")
	u.Update(tea.MouseMotionMsg{X: x - 2, Y: top})
	require.True(t, u.sidebarScrollbarVisible, "the pointer near the bar shows it")
	require.Equal(t, styles.ScrollbarThumb, cellAt(u.View().Content, x, top), "only the pointer on it lights it")
	u.Update(sidebarScrollbarHideMsg{seq: u.sidebarScrollbarSeq})
	require.True(t, u.sidebarScrollbarVisible, "the bar stays while the pointer is near it")

	u.Update(tea.MouseMotionMsg{X: x, Y: top})
	require.Equal(t, styles.ScrollbarLit, cellAt(u.View().Content, x, top))

	u.Update(sidebarScrollbarHideMsg{seq: u.sidebarScrollbarSeq})
	require.True(t, u.sidebarScrollbarVisible, "the bar stays while the pointer is on it")

	u.Update(tea.MouseMotionMsg{X: x - 3, Y: top})
	require.Equal(t, styles.ScrollbarThumb, cellAt(u.View().Content, x, top))
	require.Equal(t, u.sidebarScrollbarSeq, u.sidebarScrollbarArmed, "leaving the bar arms its timeout")
	u.Update(sidebarScrollbarHideMsg{seq: u.sidebarScrollbarSeq})
	require.False(t, u.sidebarScrollbarVisible)
}

// cellAt is the text of the cell at x, y of a rendered screen.
func cellAt(content string, x, y int) string {
	return ansi.Strip(ansi.Cut(strings.Split(content, "\n")[y], x, x+1))
}

func TestWheel_ScrollsOverflowingPrompt(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	ta := &u.textarea
	setPrompt := func(text string) {
		ta.SetValue(text)
		*ta, _ = ta.Update(nil)
		u.View()
	}
	setPrompt("first\n" + strings.Repeat("line\n", 40) + "last")
	require.Equal(t, TextareaMaxHeight, ta.Height())
	bottom := ta.ScrollYOffset()
	require.Equal(t, 42-TextareaMaxHeight, bottom)
	chatTop := u.chat.list.Offset()
	wheel := func(dy float64) {
		u.Update(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: u.layout.editor.Min.X + 2, Y: u.layout.editor.Max.Y - 2}, DeltaY: dy})
		u.View()
	}

	wheel(-3)
	require.Equal(t, bottom-3, ta.ScrollYOffset(), "the wheel over the prompt scrolls it")
	require.Equal(t, ta.ScrollYOffset()+ta.Height()-1, ta.Line(), "the cursor stays in view, at the edge nearest its line")
	require.Equal(t, chatTop, u.chat.list.Offset(), "and the chat stays put")

	// The cursor stays on its line while the line is in view.
	for range 5 {
		ta.CursorUp()
	}
	line := ta.Line()
	wheel(-2)
	require.Equal(t, bottom-5, ta.ScrollYOffset())
	require.Equal(t, line, ta.Line())

	wheel(-100)
	require.Zero(t, ta.ScrollYOffset(), "the top is as far as it goes")
	wheel(100)
	require.Equal(t, bottom, ta.ScrollYOffset(), "and so is the end")

	// A prompt that fits, even just, leaves the wheel to the chat.
	for _, text := range []string{"short", strings.Repeat("line\n", TextareaMaxHeight-1) + "last"} {
		setPrompt(text)
		chatTop = u.chat.list.Offset()
		wheel(-3)
		require.Equal(t, chatTop-3, u.chat.list.Offset(), "%d lines", strings.Count(text, "\n")+1)
	}
}

// A dialog that opens under the pointer takes it from the scrollbar it lit,
// which goes out with the first motion over the dialog, button down or not.
func TestDialogMotion_PutsOutTheScrollbarBeneath(t *testing.T) {
	t.Parallel()
	for _, button := range []tea.MouseButton{tea.MouseNone, tea.MouseLeft} {
		u := newFrameTestUI(t)
		u.com.Config().Options = &config.Options{}
		u.Update(tea.MouseMotionMsg{X: chatBarX(u), Y: u.layout.main.Min.Y + 1})
		require.True(t, u.chat.bar.Hovered())
		u.dialog.OpenDialog(dialog.NewQuit(u.com, 0))
		u.View()

		u.Update(tea.MouseMotionMsg{X: u.width / 2, Y: u.height / 2, Button: button})
		require.False(t, u.chat.bar.Hovered())
		require.Equal(t, fullFrame(u), u.View().Content, "button %v", button)
	}
}
