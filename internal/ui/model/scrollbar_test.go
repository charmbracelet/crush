package model

import (
	"fmt"
	"image"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// Twelve single-line items with eleven gaps give 23 content rows. The ten-row
// viewport has a nine-row scrollbar, a three-row thumb, and 13 scroll steps.
func newScrollbarTestUI(t *testing.T) *UI {
	t.Helper()
	u := newFrameTestUI(t)
	u.chat.SetMessages(frameTestItems("message")[:12]...)
	u.layout.main = image.Rect(3, 2, 43, 12)
	u.chat.SetSize(40, 10)
	u.chat.ScrollToTop()
	return u
}

// newSidebarScrollTestUI returns a chat whose sidebar lists enough files to
// scroll.
func newSidebarScrollTestUI(t *testing.T) *UI {
	t.Helper()
	u := newFrameTestUI(t)
	u.com.Config().Options = &config.Options{}
	u.session = &session.Session{ID: "session", Title: "Sidebar scrolling"}
	u.sessionFiles = make([]SessionFile, 40)
	for i := range u.sessionFiles {
		u.sessionFiles[i].LatestVersion.Path = fmt.Sprintf("file-%d.go", i)
		u.sessionFiles[i].Additions = 1
	}
	u.height = 30
	u.updateLayoutAndSize()
	return u
}

func TestInlineScrollbarRouting(t *testing.T) {
	t.Parallel()
	u := newScrollbarTestUI(t)
	choices := make([]question.Choice, 40)
	for i := range choices {
		choices[i] = question.Choice{ID: fmt.Sprint(i), Label: fmt.Sprintf("Choice %02d", i)}
	}
	f := dialog.NewQuestionForm(u.com.Styles, question.Request{Questions: []question.Question{{
		ID: "question", Type: question.TypeSingleChoice, Text: "Choose", Choices: choices,
	}}})
	u.activeInline = f
	area := image.Rect(3, 15, 73, 30)
	draw := func() string {
		scr := uv.NewScreenBuffer(80, 35)
		f.Draw(scr, area)
		return scr.Render()
	}
	before := draw()
	barBottom := -1
	for y, line := range strings.Split(ansi.Strip(before), "\n") {
		if strings.ContainsAny(line, styles.ScrollbarTrack+styles.ScrollbarThumb) {
			barBottom = y
		}
	}
	require.NotEqual(t, -1, barBottom, "fixture must paint a scrollbar above its action footer")
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: 72, Y: barBottom}))
	require.NotEqual(t, before, draw(), "ordinary motion reaches the inline scrollbar")
	// Moving from the chat scrollbar onto the inline scrollbar clears chat hover.
	u.chat.scrollbarMode = config.ScrollbarAlways
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: u.layout.main.Max.X - 1, Y: u.layout.main.Min.Y}))
	require.Equal(t, common.ScrollbarThumb, u.chat.scrollbarMouse.Hovered())
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: 72, Y: barBottom}))
	require.Equal(t, common.ScrollbarNone, u.chat.scrollbarMouse.Hovered(), "inline scrollbar hover clears chat scrollbar hover")
	u.Update(tea.MouseClickMsg(tea.Mouse{X: 72, Y: barBottom, Button: tea.MouseLeft}))
	require.Contains(t, ansi.Strip(draw()), "Choice 39")
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: 10, Y: 0, Button: tea.MouseLeft}))
	require.Contains(t, ansi.Strip(draw()), "Choice 00")
	u.Update(tea.MouseReleaseMsg(tea.Mouse{X: 10, Y: 0, Button: tea.MouseLeft}))
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: 72, Y: barBottom, Button: tea.MouseLeft}))
	require.Contains(t, ansi.Strip(draw()), "Choice 00", "release outside ends inline capture")
	require.Zero(t, u.chat.Offset(), "inline gestures must not scroll the conversation")

	// Opening and closing a dialog interrupts an active inline scrollbar drag.
	u.Update(tea.MouseClickMsg(tea.Mouse{X: 72, Y: barBottom, Button: tea.MouseLeft}))
	require.Contains(t, ansi.Strip(draw()), "Choice 39")
	u.dialog.OpenDialog(dialog.NewQuit(u.com, 0))
	u.Update(tea.MouseReleaseMsg(tea.Mouse{X: 10, Y: 10, Button: tea.MouseLeft}))
	qScr := uv.NewScreenBuffer(80, 35)
	u.dialog.Draw(qScr, image.Rect(0, 0, 80, 35))
	nope := findPainted(t, ansi.Strip(qScr.Render()), "Nope")
	u.Update(tea.MouseClickMsg(tea.Mouse{X: nope.X, Y: nope.Y, Button: tea.MouseLeft}))
	u.Update(tea.MouseReleaseMsg(tea.Mouse{X: nope.X, Y: nope.Y, Button: tea.MouseLeft}))
	require.False(t, u.dialog.HasDialogs())
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: 10, Y: 0, Button: tea.MouseLeft}))
	require.Contains(t, ansi.Strip(draw()), "Choice 39", "a dialog opening and closing must end inline capture")

	// The compact details overlay blocks clicks on the inline scrollbar beneath it.
	u.isCompact = true
	u.detailsOpen = true
	u.detailsDrawn = image.Rect(0, 0, 80, 35)
	u.Update(tea.MouseClickMsg(tea.Mouse{X: 72, Y: area.Min.Y + 2, Button: tea.MouseLeft}))
	require.Contains(t, ansi.Strip(draw()), "Choice 39", "clicks under details overlay must not scroll the inline form")
}

func TestScrollbarClickAndDrag(t *testing.T) {
	t.Parallel()
	u := newScrollbarTestUI(t)
	x, top := 42, 2

	// Track click centers the three-row thumb at local row 3.
	u.Update(tea.MouseClickMsg(tea.Mouse{X: x, Y: top + 3, Button: tea.MouseLeft}))
	require.Equal(t, 5, u.chat.Offset())
	require.False(t, u.chat.Follow())
	require.False(t, u.chat.HasHighlight())

	// Release outside the column, then grab the thumb's bottom row.
	u.Update(tea.MouseReleaseMsg(tea.Mouse{X: x - 5, Y: top + 3, Button: tea.MouseLeft}))
	u.Update(tea.MouseClickMsg(tea.Mouse{X: x, Y: top + 4, Button: tea.MouseLeft}))
	require.Equal(t, 5, u.chat.Offset(), "grabbing must not jump")
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: x, Y: top + 4, Button: tea.MouseLeft}))
	require.Equal(t, 5, u.chat.Offset(), "stationary motion must not jump")
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: x - 5, Y: top + 5, Button: tea.MouseLeft}))
	require.Equal(t, 7, u.chat.Offset(), "dragging preserves the grab position outside the column")

	u.Update(tea.MouseMotionMsg(tea.Mouse{X: x - 5, Y: 30, Button: tea.MouseLeft}))
	require.Equal(t, 13, u.chat.Offset())
	require.True(t, u.chat.Follow())
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: x - 5, Y: 0, Button: tea.MouseLeft}))
	require.Zero(t, u.chat.Offset())
	require.False(t, u.chat.Follow())
	u.Update(tea.MouseReleaseMsg(tea.Mouse{X: x - 5, Y: 0, Button: tea.MouseLeft}))
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: x, Y: top + 8}))
	require.Zero(t, u.chat.Offset(), "release outside the column must end capture")
}

// The conversation scrollbar appears as the pointer nears it, and stays past
// its hide timeout while the pointer is near or on it.
func TestScrollbarRevealsNearConversationEdge(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	u.mouseEnabled = true
	u.chat.scrollbarMode = config.ScrollbarDefault
	u.chat.ScrollToTop()
	u.chat.HideScrollbar(u.chat.scrollbarHideSeq)
	hidden := u.View()
	require.Equal(t, tea.MouseModeAllMotion, hidden.MouseMode, "hidden scrollbars still need proximity events")
	x, y := u.layout.main.Max.X-1, u.layout.main.Min.Y
	frame := func() string { return u.View().Content }
	timeout := func() { u.Update(scrollbarHideMsg{seq: u.chat.scrollbarHideSeq}) }

	u.Update(tea.MouseMotionMsg{X: x - 3, Y: y})
	require.Equal(t, hidden.Content, frame(), "outside the nearby zone stays hidden")
	u.Update(tea.MouseMotionMsg{X: x - 2, Y: y})
	revealed := frame()
	require.NotEqual(t, hidden.Content, revealed, "approaching within two cells reveals the bar")
	timeout()
	require.Equal(t, revealed, frame(), "a nearby pointer holds the bar open")
	u.Update(tea.MouseMotionMsg{X: x, Y: y})
	timeout()
	scr := screenOf(u)
	grip := scr.CellAt(x-1, y).Content + scr.CellAt(x, y).Content + scr.CellAt(x+1, y).Content
	require.Equal(t, "▕█▏", grip, "hovering the thumb grips it")
	require.Zero(t, u.chat.Offset(), "hover must not scroll")

	u.Update(tea.MouseMotionMsg{X: x - 3, Y: y})
	timeout()
	require.Equal(t, hidden.Content, frame(), "leaving lets the bar hide")
	u.Update(tea.MouseMotionMsg{X: x, Y: y, Button: tea.MouseLeft})
	require.Equal(t, hidden.Content, frame(), "a selection drag does not reveal the bar")
}

func TestHoverDoesNotEdgeScrollButSelectionDoes(t *testing.T) {
	t.Parallel()
	u := newScrollbarTestUI(t)
	u.chat.ScrollBy(5)
	for _, row := range []int{0, 2, 11, 20} {
		u.Update(tea.MouseMotionMsg(tea.Mouse{X: 5, Y: row}))
		require.Equal(t, 5, u.chat.Offset())
	}
	u.Update(tea.MouseClickMsg(tea.Mouse{X: 5, Y: 5, Button: tea.MouseLeft}))
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: 5, Y: 2, Button: tea.MouseLeft}))
	require.Equal(t, 4, u.chat.Offset(), "selection still edge-scrolls")
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: 42, Y: 2, Button: tea.MouseLeft}))
	require.Equal(t, 3, u.chat.Offset(), "crossing the bar must continue selection edge-scrolling")
	u.Update(tea.MouseReleaseMsg(tea.Mouse{X: 42, Y: 2, Button: tea.MouseLeft}))
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: 42, Y: 9}))
	require.Equal(t, 3, u.chat.Offset())
}

// Scrolling moves the thumb out from under a still pointer, which then
// hovers the track instead.
func TestScrollbarHoverFollowsThumbUnderStillPointer(t *testing.T) {
	t.Parallel()
	open := func() *UI {
		u := newFrameTestUI(t)
		u.chat.ScrollToTop()
		return u
	}
	plain := open()
	x, y := plain.layout.main.Max.X-1, plain.layout.main.Min.Y
	plain.chat.ScrollBy(60)
	idle := screenOf(plain).CellAt(x, y)
	require.Equal(t, styles.ScrollbarTrack, idle.Content)

	u := open()
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: x, Y: y}))
	u.Update(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: x, Y: y}, DeltaY: 60})
	require.Equal(t, 60, u.chat.Offset())
	hovered := screenOf(u).CellAt(x, y)
	require.Equal(t, styles.ScrollbarTrack, hovered.Content)
	require.NotEqual(t, idle.Style, hovered.Style, "the track under the pointer lights up")
}

func TestScrollbarHoverAfterFrameCacheHit(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	u.chat.scrollbarMode = config.ScrollbarAlways
	u.chat.ScrollToTop()
	x, top := u.layout.main.Max.X-1, u.layout.main.Min.Y
	inChat := tea.Mouse{X: u.layout.main.Min.X + 1, Y: u.layout.main.Min.Y + 1}

	u.Update(common.CoalescedWheelMsg{Mouse: inChat, DeltaY: -1})
	u.View()
	u.Update(common.CoalescedWheelMsg{Mouse: inChat, DeltaY: 60})
	u.View()
	// Returning to offset 0 hits frameCache, skipping Chat.Draw.
	u.Update(common.CoalescedWheelMsg{Mouse: inChat, DeltaY: -60})
	u.View()
	require.Zero(t, u.chat.Offset())

	u.Update(tea.MouseMotionMsg{X: x, Y: top})
	require.Equal(t, common.ScrollbarThumb, u.chat.scrollbarMouse.Hovered(), "hovering the thumb after a cached frame must hit the thumb")
}

func TestScrollbarHoverClearsOnLayoutMoveOrDetails(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	// A session shows the right sidebar, which compact mode hides.
	u.com.Config().Options = &config.Options{}
	u.session = &session.Session{ID: "session", Title: "Scrollbar hover"}
	u.height = 30
	u.updateLayoutAndSize()
	u.chat.scrollbarMode = config.ScrollbarAlways
	u.chat.SetMessages(frameTestItems("message")[:20]...)
	u.chat.ScrollToTop()
	u.View()

	col, top := u.layout.main.Max.X-1, u.layout.main.Min.Y
	u.Update(tea.MouseMotionMsg{X: col, Y: top})
	require.Equal(t, common.ScrollbarThumb, u.chat.scrollbarMouse.Hovered())

	// Toggling the sidebar shifts the chat scrollbar horizontally without a WindowSizeMsg.
	before := u.layout.main.Max.X
	u.forceCompactMode = true
	u.updateLayoutAndSize()
	require.NotEqual(t, before, u.layout.main.Max.X, "compact mode must move the chat scrollbar")
	u.Update(struct{}{})
	require.Equal(t, common.ScrollbarNone, u.chat.scrollbarMouse.Hovered(), "moving the chat pane must clear scrollbar hover")

	// Opening the details overlay in compact mode must also clear chat scrollbar hover.
	u.keyMap = DefaultKeyMap()
	col, top = u.layout.main.Max.X-1, u.layout.main.Min.Y
	u.Update(tea.MouseMotionMsg{X: col, Y: top})
	require.Equal(t, common.ScrollbarThumb, u.chat.scrollbarMouse.Hovered())
	u.Update(tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
	require.True(t, u.detailsOpen)
	require.Equal(t, common.ScrollbarNone, u.chat.scrollbarMouse.Hovered(), "opening details must clear scrollbar hover")
}

func TestScrollbarHoverDoesNotVisitConversationHistory(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	u.chat.ScrollToBottom()
	u.View()
	x, y := u.layout.main.Max.X-1, u.layout.main.Min.Y
	u.Update(tea.MouseMotionMsg{X: x, Y: y})
	u.View()
	firstVisible, _ := u.chat.ScrollPosition()
	require.Greater(t, firstVisible, 10)
	visitedHistory := 0
	u.chat.list.RegisterRenderCallback(func(index, _ int, item list.Item) list.Item {
		if index < firstVisible-10 {
			visitedHistory++
		}
		return item
	})
	for i := range 10 {
		u.Update(tea.MouseMotionMsg{X: x, Y: y + i%2})
		u.View()
	}
	require.Zero(t, visitedHistory, "hover-only frames must not walk offscreen conversation history")
}

func TestScrollbarCaptureEndsOnBlurOrSessionChange(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"blur", "session"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			u := newScrollbarTestUI(t)
			u.Update(tea.MouseClickMsg(tea.Mouse{X: 42, Y: 3, Button: tea.MouseLeft}))
			if name == "blur" {
				u.Update(tea.BlurMsg{})
			} else {
				u.chat.SetMessages(frameTestItems("replacement")[:12]...)
			}
			before := u.chat.Offset()
			// A live drag would move the view toward one of these rows.
			for _, y := range []int{9, 2} {
				u.Update(tea.MouseMotionMsg(tea.Mouse{X: 40, Y: y, Button: tea.MouseLeft}))
				require.Equal(t, before, u.chat.Offset(), "an interrupted drag must not move the next view")
			}
		})
	}
}

func TestSidebarScrollbarRevealClickAndDrag(t *testing.T) {
	t.Parallel()
	u := newSidebarScrollTestUI(t)
	u.mouseEnabled = true
	before := u.View().Content
	x := u.layout.sidebar.Max.X - 1
	top := u.layout.sidebar.Max.Y - u.sidebarContentHeight
	bottom := u.layout.sidebar.Max.Y - 1
	timeout := func() { u.Update(sidebarScrollbarHideMsg{seq: u.sidebarScrollbarSeq}) }

	u.Update(tea.MouseMotionMsg(tea.Mouse{X: x - 3, Y: top + 1}))
	require.Equal(t, before, u.View().Content)
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: x - 2, Y: top + 1}))
	revealed := u.View().Content
	require.NotEqual(t, before, revealed)
	timeout()
	require.Equal(t, revealed, u.View().Content, "a stationary nearby pointer holds it open")

	// Hovering the right cell of the widened grip must also hold the bar open.
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: x, Y: top}))
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: x + 1, Y: top}))
	timeout()
	require.True(t, u.sidebarScrollbarVisible, "hovering the right grip edge holds the sidebar bar open")
	require.Equal(t, "█", screenOf(u).CellAt(x, top).Content)

	u.Update(tea.MouseClickMsg(tea.Mouse{X: x, Y: bottom, Button: tea.MouseLeft}))
	require.Equal(t, u.sidebarMaxOffsetVal, u.sidebarOffset, "track click jumps to its position")
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: x - 5, Y: bottom, Button: tea.MouseLeft}))
	require.Equal(t, u.sidebarMaxOffsetVal, u.sidebarOffset, "stationary drag must not jump")
	timeout()
	require.Equal(t, "█", screenOf(u).CellAt(x, bottom).Content, "dragging outside the bar holds its grip open")
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: x - 5, Y: top - 2, Button: tea.MouseLeft}))
	require.Zero(t, u.sidebarOffset)
	u.Update(tea.MouseReleaseMsg(tea.Mouse{X: x - 5, Y: top - 2, Button: tea.MouseLeft}))
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: x, Y: bottom}))
	require.Zero(t, u.sidebarOffset, "release outside ends capture")

	u.Update(tea.MouseMotionMsg(tea.Mouse{X: x - 3, Y: top + 1}))
	timeout()
	require.Equal(t, before, u.View().Content)
}
