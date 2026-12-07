package model

import (
	"strconv"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/chat"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// TestChatDrawScroll_MatchesNormalDraw asserts the scroll-only draw path is
// byte-identical to a fresh render of the list output across several scroll
// positions, including a partially visible first item.
func TestChatDrawScroll_MatchesNormalDraw(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.chat.scrollbarMode = config.ScrollbarNever
	messages := make([]chat.MessageItem, 0, 30)
	for i := range 30 {
		messages = append(messages, testMessageItem{
			id:   "msg-" + strconv.Itoa(i),
			text: "message " + string(rune('A'+i%26)),
		})
	}
	u.chat.SetMessages(messages...)
	u.updateLayoutAndSize()

	u.chat.ScrollToTop()
	for i := range 25 {
		before := u.chat.list.Render()
		scr := uv.NewScreenBuffer(40, 8)
		scr.Method = ansi.WcWidth
		u.chat.DrawScroll(scr, uv.Rect(0, 0, 40, 8))
		want := freshStyledRender(before, 40, 8)
		require.Equal(t, want, scr.Render(), "scroll step %d", i)
		u.chat.ScrollBy(1)
	}
}

// TestChatDrawScroll_FallbackForNonAnsiMethod asserts DrawScroll leaves the
// screen to the normal path when the width method is not an ansi.Method.
func TestChatDrawScroll_FallbackForNonAnsiMethod(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.chat.scrollbarMode = config.ScrollbarNever
	u.chat.SetMessages(
		testMessageItem{id: "a", text: "alpha"},
		testMessageItem{id: "b", text: "beta"},
	)
	u.updateLayoutAndSize()

	w, h := 40, 8
	scr := fixedMethodScreen{
		ScreenBuffer: uv.ScreenBuffer{
			RenderBuffer: uv.NewRenderBuffer(w, h),
			Method:       ansi.GraphemeWidth,
		},
		method: customWidth{},
	}
	u.chat.DrawScroll(scr, uv.Rect(0, 0, w, h))
	want := freshStyledRender(u.chat.list.Render(), w, h)
	require.Equal(t, want, scr.Render())
}
