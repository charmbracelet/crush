package dialog

import (
	"errors"
	"image"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// TestAuthLinkClicks verifies a sign-in link lights under the pointer and
// a click on it opens it once released over it, but only while enter would
// open it too.
func TestAuthLinkClicks(t *testing.T) {
	t.Parallel()

	type authDialog interface {
		Draw(uv.Screen, uv.Rectangle) *tea.Cursor
		HandleMsg(tea.Msg) Action
		Hover(x, y int) bool
	}
	for name, tc := range map[string]struct {
		new  func() authDialog
		live bool
	}{
		"oauth": {func() authDialog {
			m := newTestOAuth(false)
			m.HandleMsg(ActionInitiateOAuth{VerificationURL: testOAuthURL})
			return m
		}, true},
		"aws sso": {func() authDialog {
			m := newTestAWSSSO()
			m.SetURL(testSSOURL)
			return m
		}, true},
		"mcp": {func() authDialog {
			m := newTestMCPAuth("linear")
			m.authURLFn = func(string) string { return "https://auth.example.com/authorize" }
			m.state = MCPAuthStateAuthenticating
			return m
		}, true},
		// The prompt links the server's own address, which is no page to
		// visit.
		"mcp prompt": {func() authDialog { return newTestMCPAuth("linear") }, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			d := tc.new()
			area := image.Rect(0, 0, 100, 30)
			link := image.Pt(-1, -1)
			scr := drawScreen(d, area)
			for y := 0; y < area.Dy() && link.X < 0; y++ {
				for x := 0; x < area.Dx(); x++ {
					if scr.CellAt(x, y).Link.URL != "" {
						link = image.Pt(x, y)
						break
					}
				}
			}
			require.GreaterOrEqual(t, link.X, 0, "no link drawn")

			sty := styles.CharmtonePantera()
			common.PaintHover(&scr, &sty, image.Rect(link.X, link.Y, link.X+1, link.Y+1))
			hovered := *scr.CellAt(link.X, link.Y)
			lit := func() bool {
				return drawScreen(d, area).CellAt(link.X, link.Y).Equal(&hovered)
			}
			require.Equal(t, tc.live, d.Hover(link.X, link.Y), "pointing at the link")
			require.Equal(t, tc.live, lit(), "lit")

			require.Nil(t, d.HandleMsg(click(link.X, link.Y, tea.MouseLeft)), "a press opens nothing yet")
			_, opens := d.HandleMsg(release(0, 0)).(ActionCmd)
			require.False(t, opens, "letting go off the link opens nothing")
			d.HandleMsg(click(link.X, link.Y, tea.MouseLeft))
			_, opens = d.HandleMsg(release(link.X, link.Y)).(ActionCmd)
			require.Equal(t, tc.live, opens, "click opens")
			d.HandleMsg(click(0, 0, tea.MouseLeft))
			_, opens = d.HandleMsg(release(0, 0)).(ActionCmd)
			require.False(t, opens, "a click elsewhere opens nothing")

			require.Equal(t, tc.live, d.Hover(0, 0), "leaving the link")
			require.False(t, lit(), "put out")
		})
	}
}

// TestWrappedLinkBreaksAtFixedWidths verifies a URL is broken at fixed
// widths rather than at its hyphens, so every line but the last fills
// the width, the lines rejoin into the exact URL, and each line links to
// the whole URL.
func TestWrappedLinkBreaksAtFixedWidths(t *testing.T) {
	t.Parallel()

	const url = "https://accounts.x.ai/oauth2/authorize?client-id=abc-def-ghi&redirect-uri=http%3A%2F%2F127.0.0.1&state=xyz-123"
	for _, w := range []int{56, 34, 7} {
		out := wrappedLink(lipgloss.NewStyle(), url, "id=test", w)
		lines := strings.Split(out, "\n")
		require.Greater(t, len(lines), 1, "width %d", w)
		var plain []string
		for i, l := range lines {
			require.Contains(t, l, "id=test;"+url, "line %d links the whole URL at width %d", i, w)
			text := ansi.Strip(l)
			if i < len(lines)-1 {
				require.Len(t, text, w, "line %d broke early at width %d", i, w)
			}
			plain = append(plain, text)
		}
		require.Equal(t, url, strings.Join(plain, ""), "width %d", w)
	}
}

// TestAuthEscKey verifies esc cancels while a sign-in runs and exits once
// it is done, and that finishing takes enter and both esc keys.
func TestAuthEscKey(t *testing.T) {
	t.Parallel()

	require.Equal(t, cancelKey.Help(), authEscKey(false).Help())
	require.Equal(t, CloseKey.Help(), authEscKey(true).Help())
	finish := finishKey("finish")
	require.Equal(t, "finish", finish.Help().Desc)
	require.ElementsMatch(t, append([]string{"enter", "ctrl+y"}, CloseKey.Keys()...), finish.Keys())
}

// TestAuthErrorBlockFlattensReason verifies a multi-line reason is shown
// on one wrapped line under the header, and that a missing error shows
// the header alone.
func TestAuthErrorBlockFlattensReason(t *testing.T) {
	t.Parallel()

	s := styles.CharmtonePantera()
	out := ansi.Strip(authErrorBlock(&s, 60, errText(errors.New("listen tcp:\n  bind:   address in use"))))
	require.Contains(t, out, "Authentication failed.")
	require.Contains(t, out, "listen tcp: bind: address in use")

	require.Empty(t, errText(nil))
	out = ansi.Strip(authErrorBlock(&s, 60, errText(nil)))
	require.Equal(t, 3, lipgloss.Height(out), "blank, header, blank")
}

// requireLinkDrawn asserts every line of url, broken as the sign-in
// dialogs break it inside a screen w cells wide, was drawn.
func requireLinkDrawn(t *testing.T, lines []string, url string, w int) {
	t.Helper()
	s := styles.CharmtonePantera()
	_, inner := authWidths(&s, uvRect(w, 1), authDialogMaxWidth)
	screen := strings.Join(lines, "\n")
	for _, l := range strings.Split(ansi.Strip(authLinkBlock(&s, inner, url, "test", "")), "\n") {
		require.Contains(t, screen, l, "width %d", w)
	}
}

// TestFitAuthPartsShedsInOrder verifies a sign-in body gives way in
// order: the box shrinks first, then spacers, then clippable text, and
// the cursor is dropped once its row is cut.
func TestFitAuthPartsShedsInOrder(t *testing.T) {
	t.Parallel()

	box := authPart{kind: authBox, height: 5, render: func(h int) string {
		return strings.TrimSuffix(strings.Repeat("b\n", h), "\n")
	}}
	input := authTextPart("input")
	input.cur = &tea.Cursor{}
	parts := []authPart{authGapPart(), input, authGapPart(), box, authGapPart(), authClipPart("u1\nu2\nu3"), authGapPart()}

	fit := func(rows int) (string, *tea.Cursor) {
		out, cur := fitAuthParts(parts, rows)
		lines := strings.Split(out, "\n")
		for i, l := range lines {
			lines[i] = strings.TrimRight(l, " ")
		}
		return strings.Join(lines, "\n"), cur
	}
	full, cur := fit(-1)
	require.Equal(t, 13, lipgloss.Height(full))
	require.Equal(t, 1, cur.Y)

	// Two rows short: the box gives up two rows, nothing else changes.
	out, _ := fit(11)
	require.Equal(t, "\ninput\n\nb\nb\nb\n\nu1\nu2\nu3\n", out)

	// Then spacers between content go, bottom first, before the ones
	// at the top and bottom of the body.
	out, _ = fit(10)
	require.Equal(t, "\ninput\n\nb\nb\nb\nu1\nu2\nu3\n", out)
	out, _ = fit(9)
	require.Equal(t, "\ninput\nb\nb\nb\nu1\nu2\nu3\n", out)

	// Then the clippable text is cut with an ellipsis, which takes the
	// last cell of a full-width line.
	out, cur = fit(5)
	require.Equal(t, "input\nb\nb\nb\nu…", out)
	require.Equal(t, 0, cur.Y)

	// With no room for the input row the cursor is gone.
	_, cur = fitAuthParts([]authPart{authTextPart("a\nb"), input}, 2)
	require.Nil(t, cur)
}
