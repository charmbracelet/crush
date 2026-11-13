package dialog

import (
	"fmt"
	"image"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

func newTestAuthMethod() *AuthMethod {
	s := styles.CharmtonePantera()
	return NewAuthMethod(
		&common.Common{Styles: &s},
		false,
		catwalk.Provider{ID: catwalk.InferenceProviderOpenAI, Name: "OpenAI"},
		config.SelectedModel{Provider: "openai", Model: "gpt-5.1"},
		config.SelectedModelTypeLarge,
	)
}

func TestAuthMethodDefaultsToOAuth(t *testing.T) {
	t.Parallel()

	m := newTestAuthMethod()
	require.Equal(t, AuthMethodID, m.ID())

	action := m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	selected, ok := action.(ActionSelectAuthMethod)
	require.True(t, ok)
	require.True(t, selected.UseOAuth)
	require.Equal(t, "openai", string(selected.Provider.ID))
	require.Equal(t, "gpt-5.1", selected.Model.Model)
	require.Equal(t, config.SelectedModelTypeLarge, selected.ModelType)
}

func TestAuthMethodTogglesToAPIKey(t *testing.T) {
	t.Parallel()

	m := newTestAuthMethod()
	m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})

	action := m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	selected, ok := action.(ActionSelectAuthMethod)
	require.True(t, ok)
	require.False(t, selected.UseOAuth)

	// Up toggles back to OAuth.
	m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyUp})
	action = m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	selected, ok = action.(ActionSelectAuthMethod)
	require.True(t, ok)
	require.True(t, selected.UseOAuth)

	// Left/right toggle as well, since the cards sit side by side.
	m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyRight})
	action = m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	selected, ok = action.(ActionSelectAuthMethod)
	require.True(t, ok)
	require.False(t, selected.UseOAuth)

	m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyLeft})
	action = m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	selected, ok = action.(ActionSelectAuthMethod)
	require.True(t, ok)
	require.True(t, selected.UseOAuth)
}

func TestAuthMethodClose(t *testing.T) {
	t.Parallel()

	m := newTestAuthMethod()
	action := m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEscape})
	_, ok := action.(ActionClose)
	require.True(t, ok)
}

func TestAuthMethodVimKeysToggle(t *testing.T) {
	t.Parallel()

	m := newTestAuthMethod()
	m.HandleMsg(tea.KeyPressMsg{Code: 'l', Text: "l"})
	action := m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	selected, ok := action.(ActionSelectAuthMethod)
	require.True(t, ok)
	require.False(t, selected.UseOAuth)

	m = newTestAuthMethod()
	m.HandleMsg(tea.KeyPressMsg{Code: 'h', Text: "h"})
	action = m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	selected, ok = action.(ActionSelectAuthMethod)
	require.True(t, ok)
	require.False(t, selected.UseOAuth)
}

func TestAuthMethodMouseClickConfirmsCard(t *testing.T) {
	t.Parallel()
	for _, onboarding := range []bool{false, true} {
		// The narrow layout stacks the cards.
		for _, width := range []int{36, 100} {
			t.Run(fmt.Sprintf("onboarding=%t/width=%d", onboarding, width), func(t *testing.T) {
				t.Parallel()
				s := styles.CharmtonePantera()
				m := NewAuthMethod(
					&common.Common{Styles: &s},
					onboarding,
					catwalk.Provider{ID: catwalk.InferenceProviderOpenAI, Name: "OpenAI"},
					config.SelectedModel{Provider: "openai", Model: "gpt-5.1"},
					config.SelectedModelTypeLarge,
				)
				scr := drawScreen(m, image.Rect(2, 3, width-2, 58))
				// border walks from a label to the card's painted top or
				// bottom border in the label's column.
				border := func(from image.Point, step int) int {
					for y := from.Y; y >= 0 && y < scr.Height(); y += step {
						if scr.CellAt(from.X, y).Content == "─" {
							return y
						}
					}
					t.Fatalf("No card border above or below %v in:\n%s", from, scr.Render())
					return 0
				}
				// Each card is clickable from border to border and no
				// further, so a hit area shifted by one row fails. Stacked
				// cards touch, so the row past one card may be the other.
				for _, card := range []struct {
					label string
					oauth bool
				}{{"API Key", false}, {"with Subscription", true}} {
					label := paintedTextPoint(t, scr, card.label)
					top, bottom := border(label, -1), border(label, 1)
					for _, y := range []int{top, bottom} {
						selected, ok := m.HandleMsg(clickAt(image.Pt(label.X, y))).(ActionSelectAuthMethod)
						require.True(t, ok, "one click on row %d confirms the %q card", y, card.label)
						require.Equal(t, card.oauth, selected.UseOAuth)
					}
					for _, y := range []int{top - 1, bottom + 1} {
						selected, ok := m.HandleMsg(clickAt(image.Pt(label.X, y))).(ActionSelectAuthMethod)
						require.False(t, ok && selected.UseOAuth == card.oauth, "row %d is outside the %q card", y, card.label)
					}
				}
			})
		}
	}
}

// TestAuthMethodStackedCardsFitShortScreen verifies that stacked cards
// shrink to fit the screen and that the mouse hit areas line up with the
// drawn cards. Previously each stacked card kept its full 13 rows, pushing
// the API Key card off-screen at 40x24, and the hit areas assumed a
// one-line prompt although it wraps to two lines at 40 columns.
func TestAuthMethodStackedCardsFitShortScreen(t *testing.T) {
	t.Parallel()

	for _, sz := range [][2]int{{40, 24}, {40, 18}, {100, 30}} {
		m := newTestAuthMethod()
		drawFits(t, m, sz[0], sz[1])
		for _, onboarding := range []bool{false, true} {
			requireAuthCardAreasMatch(t, onboarding, sz[0], sz[1])
		}
	}
}

// requireAuthCardAreasMatch asserts both card hit areas sit exactly on the
// drawn cards' corners.
func requireAuthCardAreasMatch(t *testing.T, onboarding bool, w, h int) {
	t.Helper()
	m := newTestAuthMethod()
	m.isOnboarding = onboarding
	scr := uv.NewScreenBuffer(w, h)
	m.Draw(scr, image.Rect(0, 0, w, h))
	for name, r := range map[string]image.Rectangle{"oauth": m.oauthCardArea, "api key": m.apiKeyCardArea} {
		require.False(t, r.Empty(), "%s card area at %dx%d", name, w, h)
		require.LessOrEqual(t, r.Max.Y, h, "%s card off-screen at %dx%d", name, w, h)
		require.Equal(t, "╭", scr.CellAt(r.Min.X, r.Min.Y).Content, "%s hit area top-left at %dx%d (onboarding=%v)", name, w, h, onboarding)
		require.Equal(t, "╯", scr.CellAt(r.Max.X-1, r.Max.Y-1).Content, "%s hit area bottom-right at %dx%d (onboarding=%v)", name, w, h, onboarding)
	}
}

// TestAuthMethodCardsCenteredWithMargin verifies the cards keep the same
// margin from the dialog frame on both sides, side by side and stacked,
// and that the mouse hit areas still match the drawn cards.
func TestAuthMethodCardsCenteredWithMargin(t *testing.T) {
	t.Parallel()

	for _, w := range []int{100, 99, 40} {
		m := newTestAuthMethod()
		scr := uv.NewScreenBuffer(w, 30)
		m.Draw(scr, scr.Bounds())
		lines := strings.Split(scr.String(), "\n")
		r := m.oauthCardArea
		line := lines[r.Min.Y]
		left := strings.Index(line, "│")
		right := strings.LastIndex(line, "│")
		require.NotEqual(t, -1, left)
		inner := line[left+len("│") : right]
		leftMargin := len(inner) - len(strings.TrimLeft(inner, " "))
		rightMargin := len(inner) - len(strings.TrimRight(inner, " "))
		require.Equal(t, authMethodCardMargin, leftMargin, "left margin at width %d: %q", w, line)
		require.Equal(t, leftMargin, rightMargin, "cards off-center at width %d: %q", w, line)
		requireAuthCardAreasMatch(t, false, w, 30)
	}
}

// TestAuthMethodTitle verifies the dialog names the provider in the
// shared sign-in title phrasing.
func TestAuthMethodTitle(t *testing.T) {
	t.Parallel()

	out := strings.Join(drawFits(t, newTestAuthMethod(), 100, 30), "\n")
	require.Contains(t, out, "Authenticate with OpenAI")
}

// TestAuthMethodShedsGapsOnShortScreen verifies that once the cards are
// at their smallest, the blank rows around the prompt and above the help
// give way so the border stays whole, and the hit areas still match the
// cards. Previously 60x11 cut the border with three blank rows left.
func TestAuthMethodShedsGapsOnShortScreen(t *testing.T) {
	t.Parallel()

	for _, sz := range [][2]int{{60, 11}, {60, 9}, {100, 9}, {40, 16}, {40, 14}, {30, 16}} {
		m := newTestAuthMethod()
		text := strings.Join(drawFits(t, m, sz[0], sz[1]), "\n")
		require.Contains(t, text, "choose", "%dx%d", sz[0], sz[1])
		for _, onboarding := range []bool{false, true} {
			requireAuthCardAreasMatch(t, onboarding, sz[0], sz[1])
		}
	}
}

func TestAuthMethodRejectsClicksOutsideShortArea(t *testing.T) {
	t.Parallel()
	for _, onboarding := range []bool{false, true} {
		m := newTestAuthMethod()
		m.isOnboarding = onboarding
		area := image.Rect(0, 0, 40, 10)
		scr := uv.NewScreenBuffer(40, 20)
		m.Draw(scr, area)
		require.True(t, m.oauthCardArea.In(area), "oauth card hit area must stay inside drawn area")
		require.True(t, m.apiKeyCardArea.In(area), "api key card hit area must stay inside drawn area")
		for y := area.Max.Y; y < 16; y++ {
			require.Nil(t, m.HandleMsg(clickAt(image.Pt(10, y))), "clicks below the dialog at y=%d must not confirm", y)
		}
	}
}

func TestAuthMethodMouseBlurRequiresFocusedDraw(t *testing.T) {
	t.Parallel()
	m := newTestAuthMethod()
	area := image.Rect(0, 0, 100, 30)
	click := clickAt(paintedTextPoint(t, drawScreen(m, area), "API Key"))
	m.HandleMsg(tea.BlurMsg{})
	drawScreen(m, area)
	require.Nil(t, m.HandleMsg(click), "covered or unfocused draws must not rearm cards")
	m.HandleMsg(tea.FocusMsg{})
	require.Nil(t, m.HandleMsg(click), "focus requires a fresh visible draw")
	drawScreen(m, area)
	selected, ok := m.HandleMsg(click).(ActionSelectAuthMethod)
	require.True(t, ok)
	require.False(t, selected.UseOAuth)
}
