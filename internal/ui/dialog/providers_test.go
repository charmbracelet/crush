package dialog

import (
	"image"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/ui/common"
)

func newTestProviders() *Providers {
	return NewProviders(newPickerTestCommon(), []ProviderChoice{
		{ID: "hyper", Name: "Charm Hyper", Hint: "Built for Crush · Sign In", ShortHint: "Built for Crush"},
		{ID: "openai", Name: "OpenAI", Hint: "ChatGPT subscription or API Key", ShortHint: "ChatGPT or API Key", Aliases: []string{"ChatGPT", "Codex"}},
		{ID: "gemini", Name: "Google Gemini", Hint: "GEMINI_API_KEY Found", ShortHint: "Key Found", Found: true},
	}, []ProviderChoice{
		{ID: "azure", Name: "Azure OpenAI", Hint: "API Key and endpoint"},
		{ID: "ollama", Name: "Ollama", Hint: "Local server", Aliases: []string{"local"}},
	})
}

func TestProvidersLayout(t *testing.T) {
	t.Parallel()
	p := newTestProviders()
	scr := uv.NewScreenBuffer(80, 26)
	cur := p.Draw(scr, image.Rect(1, 0, 80, 25))
	require.True(t, cur.Blink)
	require.Equal(t, image.Pt(4, 9), image.Pt(cur.X, cur.Y))
	require.Equal(t, 12, p.list.Height())
	require.Equal(t, image.Pt(1, 11), p.listArea.Min)
	require.Equal(t, "  To start, let’s choose a provider.", strings.TrimRight(screenRow(scr, 7), " "))
	require.Equal(t, "  > Find a provider…", strings.TrimRight(screenRow(scr, 9), " "))
	require.Equal(t, "  Charm Hyper           Built for Crush · Sign In", strings.TrimRight(screenRow(scr, 11), " "))
	require.NotNil(t, scr.CellAt(1, 11).Style.Bg)
	require.Nil(t, scr.CellAt(0, 11).Style.Bg)
	require.NotEqual(t, scr.CellAt(24, 12).Style.Fg, scr.CellAt(24, 13).Style.Fg)
	require.Empty(t, strings.TrimSpace(screenRow(scr, 14)))
	require.Contains(t, screenRow(scr, 15), "More Providers  ─")
	require.Empty(t, strings.TrimSpace(screenRow(scr, 16)))
	require.Contains(t, screenRow(scr, 17), "Azure OpenAI")
	require.Contains(t, screenRow(scr, 24), "quit")
	require.Empty(t, strings.TrimSpace(screenRow(scr, 25)))
}

func TestProvidersEmptyCatalog(t *testing.T) {
	t.Parallel()
	p := NewProviders(newPickerTestCommon(), nil, nil)
	draw := func() string {
		scr := uv.NewScreenBuffer(80, 26)
		p.Draw(scr, image.Rect(1, 0, 80, 25))
		return scr.String()
	}
	require.Contains(t, draw(), "Loading providers…")
	p.HandleMsg(tea.PasteMsg{Content: "zz"})
	p.SetChoices(nil, nil)
	require.Contains(t, draw(), "No providers available.")

	const problem = "No providers available. Check your Crush configuration."
	p.SetError(problem)
	backspace := tea.KeyPressMsg{Code: tea.KeyBackspace}
	p.HandleMsg(backspace)
	require.Equal(t, "z", p.input.Value())
	empty := draw()
	require.Contains(t, empty, problem)
	require.NotContains(t, empty, "Loading providers…")
	require.NotContains(t, empty, "No matching providers.")

	p.SetChoices([]ProviderChoice{{ID: "hyper", Name: "Charm Hyper"}}, nil)
	filtered := draw()
	require.NotContains(t, filtered, problem)
	require.Contains(t, filtered, "No matching providers.")
	p.HandleMsg(backspace)
	require.Contains(t, draw(), "Charm Hyper")
}

func TestProvidersSearch(t *testing.T) {
	t.Parallel()
	p := newTestProviders()
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	esc := tea.KeyPressMsg{Code: tea.KeyEsc}
	for term, id := range map[string]string{"CODEX": "openai", "chatgpt": "openai", "local": "ollama", "azure": "azure"} {
		p.HandleMsg(tea.PasteMsg{Content: term})
		require.Equal(t, 1, p.list.Len())
		require.Equal(t, ActionChooseProvider{ID: id}, p.HandleMsg(enter))
		require.Equal(t, "clear", escLabel(p.ShortHelp()))
		require.Nil(t, p.HandleMsg(esc))
	}
	p.HandleMsg(tea.KeyPressMsg{Code: 'z', Text: "z"})
	p.HandleMsg(tea.KeyPressMsg{Code: 'z', Text: "z"})
	require.Nil(t, p.HandleMsg(enter))
	require.Nil(t, p.HandleMsg(esc))
	require.Nil(t, p.HandleMsg(esc))
	require.Equal(t, ActionChooseProvider{ID: "hyper"}, p.HandleMsg(enter))

	p.HandleMsg(tea.PasteMsg{Content: "openai"})
	p.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
	p.SetChoices(nil, []ProviderChoice{
		{ID: "openai", Name: "OpenAI"},
		{ID: "azure", Name: "Azure OpenAI"},
		{ID: "other", Name: "Other"},
	})
	require.Equal(t, 2, p.list.Len())
	require.Equal(t, ActionChooseProvider{ID: "azure"}, p.HandleMsg(enter))
}

func TestProvidersNavigation(t *testing.T) {
	t.Parallel()
	p := newTestProviders()
	scr := uv.NewScreenBuffer(48, 18)
	draw := func() { p.Draw(scr, image.Rect(1, 0, 48, 17)) }
	draw()
	require.Contains(t, screenRow(scr, 12), "ChatGPT or API Key")
	require.Equal(t, 4, p.list.Height())
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	for range 3 {
		p.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	draw()
	require.Equal(t, ActionChooseProvider{ID: "azure"}, p.HandleMsg(enter))
	require.Contains(t, screenRow(scr, 14), "Azure OpenAI")
	p.HandleMsg(tea.KeyPressMsg{Code: tea.KeyUp})
	require.Equal(t, ActionChooseProvider{ID: "gemini"}, p.HandleMsg(enter))
	p.HandleMsg(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: 2, Y: 12}, DeltaY: 4})
	draw()
	require.Equal(t, 4, p.list.Offset())
	click := tea.MouseClickMsg{Button: tea.MouseLeft, X: 4, Y: 11}
	require.Nil(t, p.HandleMsg(click))
	require.Equal(t, ActionChooseProvider{ID: "gemini"}, p.HandleMsg(enter))
	click.Y = 14
	require.Nil(t, p.HandleMsg(click))
	require.Equal(t, ActionChooseProvider{ID: "ollama"}, p.HandleMsg(click))
}

func TestProvidersPageUpAfterResize(t *testing.T) {
	t.Parallel()
	p := newTestProviders()
	draw := func(height int) uv.ScreenBuffer {
		scr := uv.NewScreenBuffer(80, height)
		p.Draw(scr, image.Rect(1, 0, 80, height-1))
		return scr
	}
	draw(18)
	for range 2 {
		p.HandleMsg(tea.KeyPressMsg{Code: tea.KeyUp})
		draw(18)
	}

	// Growing the viewport at the bottom puts OpenAI just above the top row.
	draw(20)
	p.HandleMsg(tea.KeyPressMsg{Code: tea.KeyPgUp})
	scr := draw(20)
	require.Contains(t, screenRow(scr, p.listArea.Min.Y), "OpenAI")
	require.Equal(t, ActionChooseProvider{ID: "openai"}, p.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter}))
}

func TestProvidersNarrowRows(t *testing.T) {
	t.Parallel()
	p := newTestProviders()
	for _, width := range []int{12, 22, 25, 32, 44, 70} {
		p.list.SetSize(width, 12)
		for i := range p.list.Len() {
			line := p.list.ItemAt(i).Render(width)
			require.LessOrEqual(t, ansi.StringWidth(line), width, line)
		}
	}
}

func TestProvidersErrorPreservesSelection(t *testing.T) {
	t.Parallel()
	p := newTestProviders()
	p.HandleMsg(tea.PasteMsg{Content: "Codex"})
	p.SetError("Could not connect.\nTry again.")
	scr := uv.NewScreenBuffer(80, 25)
	p.Draw(scr, scr.Bounds())
	require.Contains(t, screenRow(scr, 7), "Could not connect. Try again.")
	require.Contains(t, screenRow(scr, 9), "Codex")
	require.Contains(t, screenRow(scr, 11), "OpenAI")
	require.Equal(t, ActionChooseProvider{ID: "openai"}, p.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter}))
	require.Empty(t, p.errMsg)
}
