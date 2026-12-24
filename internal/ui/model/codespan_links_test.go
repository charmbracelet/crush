package model

import (
	"testing"

	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// Terminals that open paths on a click read the text on screen, so the
// invisible padding around inline code must not reach them.
func TestView_InlineCodeIsPaddedWithPlainSpaces(t *testing.T) {
	u := newFrameTestUI(t)
	rendered, err := common.MarkdownRenderer(u.com.Styles, 40).Render("open `dir/example.js` now")
	require.NoError(t, err)
	require.Contains(t, rendered, styles.CodespanPadding)
	setChatMessages(t, u.chat, testMessageItem{id: "code", text: rendered})
	u.updateLayoutAndSize()

	content := ansi.Strip(u.View().Content)
	require.Contains(t, content, "open  dir/example.js  now")
	require.NotContains(t, content, styles.CodespanPadding)
}
