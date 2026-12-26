package dialog

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func newTestProviderInline() *ProviderInline {
	return NewProviderInline(common.DefaultCommon(nil), "Pick a provider to send this", []ProviderChoice{
		{ID: "hyper", Name: "Hyper", Detail: "Subscription", Popular: true},
		{ID: "anthropic", Name: "Anthropic", Detail: "API key", NeedsKey: true, Popular: true},
		{ID: "cerebras", Name: "Cerebras", Detail: "API key", NeedsKey: true},
		{ID: "groq", Name: "Groq", Detail: "API key", NeedsKey: true},
	})
}

// newLongProviderInline lists seven popular providers and twenty more, like
// the real catalog.
func newLongProviderInline() *ProviderInline {
	var choices []ProviderChoice
	for i := range 7 {
		id := fmt.Sprintf("popular-%d", i+1)
		choices = append(choices, ProviderChoice{ID: id, Name: id, Detail: "API key", NeedsKey: true, Popular: true})
	}
	for i := range 20 {
		id := fmt.Sprintf("other-%02d", i+1)
		choices = append(choices, ProviderChoice{ID: id, Name: id, Detail: "API key", NeedsKey: true})
	}
	return NewProviderInline(common.DefaultCommon(nil), "Pick a provider", choices)
}

func press(c *ProviderInline, code rune) (bool, tea.Cmd) {
	return c.HandleKey(tea.KeyPressMsg{Code: code})
}

func typeText(c *ProviderInline, text string) {
	for _, r := range text {
		c.HandleKey(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

func selectedID(t *testing.T, c *ProviderInline) string {
	t.Helper()
	choice, ok := c.Selected()
	require.True(t, ok, "a provider is highlighted")
	return choice.ID
}

func TestProviderInlineEnterSelectsHighlightedRow(t *testing.T) {
	t.Parallel()

	c := newTestProviderInline()
	var got ProviderChoice
	c.OnSelect = func(ch ProviderChoice) tea.Cmd { got = ch; return nil }

	done, _ := press(c, tea.KeyEnter)

	require.False(t, done, "the card stays while the sign-in runs")
	require.Equal(t, "hyper", got.ID)
}

func TestProviderInlineStopsAtTheTop(t *testing.T) {
	t.Parallel()

	c := newTestProviderInline()
	press(c, tea.KeyUp)
	require.Equal(t, "hyper", selectedID(t, c), "up from the first row stays put")
}

func TestProviderInlineListsPopularProvidersFirst(t *testing.T) {
	t.Parallel()

	view := ansi.Strip(newTestProviderInline().render(72))
	require.Contains(t, view, "Hyper")
	require.Contains(t, view, "Anthropic")
	require.Contains(t, view, "Anthropic  API key\n  Show all 2 providers…", "the call to action follows the providers")
	require.NotContains(t, view, "Cerebras", "the rest waits until the list is unlocked")
}

func TestProviderInlineGoingDownUnlocksTheRest(t *testing.T) {
	t.Parallel()

	c := newTestProviderInline()
	press(c, tea.KeyDown)
	press(c, tea.KeyDown)
	_, ok := c.Selected()
	require.False(t, ok, "the unlock row is not a provider")

	press(c, tea.KeyDown)
	require.Equal(t, "cerebras", selectedID(t, c), "the first of the rest is highlighted")
	view := ansi.Strip(c.render(72))
	require.Contains(t, view, "More providers, A–Z")
	require.Contains(t, view, "Groq")
	require.NotContains(t, view, "Show all")

	// Up skips the divider and returns to the popular providers.
	press(c, tea.KeyUp)
	require.Equal(t, "anthropic", selectedID(t, c))
	press(c, tea.KeyDown)
	require.Equal(t, "cerebras", selectedID(t, c), "the list stays unlocked")
}

func TestProviderInlineEnterUnlocksTheRest(t *testing.T) {
	t.Parallel()

	c := newTestProviderInline()
	selected := false
	c.OnSelect = func(ProviderChoice) tea.Cmd { selected = true; return nil }
	press(c, tea.KeyDown)
	press(c, tea.KeyDown)
	done, _ := press(c, tea.KeyEnter)

	require.False(t, done)
	require.False(t, selected, "unlocking chooses nothing")
	require.Equal(t, "cerebras", selectedID(t, c))
}

func TestProviderInlineWithoutPopularProvidersListsEverything(t *testing.T) {
	t.Parallel()

	c := NewProviderInline(common.DefaultCommon(nil), "Pick a provider", []ProviderChoice{
		{ID: "a", Name: "Alpha"},
		{ID: "b", Name: "Beta"},
	})
	view := ansi.Strip(c.render(72))
	require.Contains(t, view, "Beta")
	require.NotContains(t, view, "Show all")
	require.NotContains(t, view, "More providers, A–Z")
}

func TestProviderInlineFiltersEveryProvider(t *testing.T) {
	t.Parallel()

	c := newTestProviderInline()
	typeText(c, "gro")

	require.Equal(t, "groq", selectedID(t, c), "the filter reaches past the popular providers")
	view := ansi.Strip(c.render(72))
	require.Contains(t, view, "> gro")
	require.NotContains(t, view, "Hyper")
	require.NotContains(t, view, "Show all")

	// The provider ID matches too.
	c.setFilter("")
	typeText(c, "CEREB")
	require.Equal(t, "cerebras", selectedID(t, c))
}

func TestProviderInlineSaysWhenNothingMatches(t *testing.T) {
	t.Parallel()

	c := newTestProviderInline()
	selected := false
	c.OnSelect = func(ProviderChoice) tea.Cmd { selected = true; return nil }
	typeText(c, "ollama")

	view := ansi.Strip(c.render(72))
	require.Contains(t, view, `No providers match "ollama".`)
	require.Contains(t, view, "Custom providers go in crushrc.")
	require.Equal(t, c.Height(72), strings.Count(view, "\n")+1, "the card keeps its height")
	press(c, tea.KeyEnter)
	require.False(t, selected)
	require.False(t, c.AskingForKey())
}

func TestProviderInlineEscapeClearsTheFilterFirst(t *testing.T) {
	t.Parallel()

	c := newTestProviderInline()
	cancelled := false
	c.OnCancel = func() tea.Cmd { cancelled = true; return nil }
	typeText(c, "gro")

	done, _ := press(c, tea.KeyEscape)
	require.False(t, done)
	require.False(t, cancelled)
	require.Empty(t, c.filter.Value())
	require.Equal(t, "hyper", selectedID(t, c))

	done, _ = press(c, tea.KeyEscape)
	require.True(t, done)
	require.True(t, cancelled)
}

func TestProviderInlinePasteFilters(t *testing.T) {
	t.Parallel()

	c := newTestProviderInline()
	c.HandlePaste(tea.PasteMsg{Content: "groq"})
	require.Equal(t, "groq", selectedID(t, c))
}

func TestProviderInlineFilteredListSaysHowManyMore(t *testing.T) {
	t.Parallel()

	c := newLongProviderInline()
	typeText(c, "other")
	view := ansi.Strip(c.render(72))
	require.Contains(t, view, "13 more", "seven rows and the count fill the eight lines")
	require.NotContains(t, view, "type to filter", "the user is already filtering")
}

func TestProviderInlineEscapeCancels(t *testing.T) {
	t.Parallel()

	c := newTestProviderInline()
	cancelled := false
	c.OnCancel = func() tea.Cmd { cancelled = true; return nil }

	done, _ := press(c, tea.KeyEscape)

	require.True(t, done)
	require.True(t, cancelled)
}

func TestProviderInlineAsksForAKeyInPlace(t *testing.T) {
	t.Parallel()

	c := newTestProviderInline()
	selected := false
	c.OnSelect = func(ProviderChoice) tea.Cmd { selected = true; return nil }
	var submitted ProviderChoice
	var submittedKey string
	c.OnSubmitKey = func(ch ProviderChoice, key string) tea.Cmd {
		submitted, submittedKey = ch, key
		return nil
	}

	press(c, tea.KeyDown)
	press(c, tea.KeyEnter)
	require.True(t, c.AskingForKey())
	require.False(t, selected, "key-only providers do not open a sign-in dialog")

	c.HandleKey(tea.KeyPressMsg{Code: 's', Text: "s"})
	c.HandleKey(tea.KeyPressMsg{Code: 'k', Text: "k"})
	press(c, tea.KeyEnter)

	require.Equal(t, "anthropic", submitted.ID)
	require.Equal(t, "sk", submittedKey)
}

func TestProviderInlineEmptyKeyIsNotSubmitted(t *testing.T) {
	t.Parallel()

	c := newTestProviderInline()
	called := false
	c.OnSubmitKey = func(ProviderChoice, string) tea.Cmd { called = true; return nil }

	press(c, tea.KeyDown)
	press(c, tea.KeyEnter)
	press(c, tea.KeyEnter)

	require.False(t, called)
}

func TestProviderInlineEscapeFromKeyReturnsToList(t *testing.T) {
	t.Parallel()

	c := newTestProviderInline()
	cancelled := false
	c.OnCancel = func() tea.Cmd { cancelled = true; return nil }

	press(c, tea.KeyDown)
	press(c, tea.KeyEnter)
	done, _ := press(c, tea.KeyEscape)

	require.False(t, done)
	require.False(t, cancelled, "esc steps back before it gives up")
	require.False(t, c.AskingForKey())
}

func TestProviderInlineKeyStepKeepsTheFilter(t *testing.T) {
	t.Parallel()

	c := newTestProviderInline()
	c.SetFocused(true)
	typeText(c, "gro")
	press(c, tea.KeyEnter)
	require.True(t, c.AskingForKey())

	typeText(c, "sk")
	require.Equal(t, "gro", c.filter.Value(), "the key does not go to the filter")

	press(c, tea.KeyEscape)
	require.Equal(t, "gro", c.filter.Value(), "back to the list as it was left")
	require.Equal(t, "groq", selectedID(t, c))
	typeText(c, "x")
	require.Equal(t, "grox", c.filter.Value(), "the filter takes typing again")
}

func TestProviderInlineRejectedKeyCanBeRetried(t *testing.T) {
	t.Parallel()

	c := newTestProviderInline()
	calls := 0
	c.OnSubmitKey = func(ProviderChoice, string) tea.Cmd { calls++; return nil }

	press(c, tea.KeyDown)
	press(c, tea.KeyEnter)
	c.HandleKey(tea.KeyPressMsg{Code: 'a', Text: "a"})
	press(c, tea.KeyEnter)
	require.Equal(t, 1, calls)

	// While the key is being checked, further input is ignored.
	press(c, tea.KeyEnter)
	require.Equal(t, 1, calls)

	c.KeyResult(false)
	require.True(t, c.AskingForKey())
	require.Contains(t, ansi.Strip(c.render(60)), "That key didn't work")

	c.HandleKey(tea.KeyPressMsg{Code: 'b', Text: "b"})
	press(c, tea.KeyEnter)
	require.Equal(t, 2, calls)
}

func TestProviderInlineKeepsItsHeightWhileFilteringAndOnTheKeyStep(t *testing.T) {
	t.Parallel()

	c := newLongProviderInline()
	height := c.Height(80)
	require.Equal(t, 13, height, "question, blank, filter, above, seven providers, the unlock row, below")
	lines := func() int { return len(strings.Split(c.render(60), "\n")) }
	require.Equal(t, height, lines())

	typeText(c, "popular-3")
	require.Equal(t, height, lines(), "filtered down to one row")
	require.False(t, c.HeightChanged())

	press(c, tea.KeyEnter)
	require.True(t, c.AskingForKey())
	require.Equal(t, height, lines(), "key step")
	require.False(t, c.HeightChanged())
}

func TestProviderInlineGrowsAsYouScrollDown(t *testing.T) {
	t.Parallel()

	c := newLongProviderInline()
	base := c.Height(80)
	for range 7 {
		press(c, tea.KeyDown)
	}
	require.Equal(t, base, c.Height(80), "the popular providers fit as they are")

	press(c, tea.KeyDown) // Unlocks the rest.
	require.Equal(t, base+3, c.Height(80), "room for the first of the rest, the one after it and the count")
	require.True(t, c.HeightChanged())

	press(c, tea.KeyDown)
	require.Equal(t, base+4, c.Height(80), "one more row per step down")
	view := ansi.Strip(c.render(72))
	require.Contains(t, view, "popular-1", "growing keeps the popular providers in view")
	require.NotContains(t, view, "more above")

	for range 40 {
		press(c, tea.KeyDown)
	}
	full := c.Height(80)
	require.Equal(t, 5+28, full, "it stops growing at the end of the list: 7 + divider + 20")
	require.Equal(t, full, len(strings.Split(c.render(72), "\n")))

	for range 40 {
		press(c, tea.KeyUp)
	}
	require.Equal(t, full, c.Height(80), "going back up does not shrink it")
}

func TestProviderInlineScrollsOnceItFillsItsArea(t *testing.T) {
	t.Parallel()

	c := newLongProviderInline()
	scr := uv.NewScreenBuffer(100, 40)
	area := uv.Rect(0, 0, 80, 15) // Room for ten list rows.
	draw := func() string {
		c.Draw(scr, area)
		return ansi.Strip(c.render(72))
	}

	for range 8 {
		press(c, tea.KeyDown)
		draw()
	}
	require.Equal(t, "other-01", selectedID(t, c))
	view := draw()
	require.NotContains(t, view, "more above")
	require.Contains(t, view, "19 more, type to filter", "nine rows and the count: seven popular, the divider and the first of the rest")
	lines := strings.Split(view, "\n")
	require.Contains(t, lines[13], "19 more")
	require.Empty(t, strings.TrimSpace(lines[14]), "the last line of the area stays blank, keeping the count off whatever is below")

	for range 30 {
		press(c, tea.KeyDown)
		draw()
	}
	require.Equal(t, "other-20", selectedID(t, c), "down stops at the end")
	view = draw()
	require.Contains(t, view, "17 more above", "seven popular and ten of the rest; the divider is not a provider")
	require.Contains(t, view, "other-20")
	require.NotContains(t, view, "type to filter")

	for range 40 {
		press(c, tea.KeyUp)
		draw()
	}
	require.Equal(t, "popular-1", selectedID(t, c))
	require.NotContains(t, draw(), "more above")
}

func TestProviderInlineShortListStillFitsTheKeyStep(t *testing.T) {
	t.Parallel()

	c := NewProviderInline(common.DefaultCommon(nil), "Pick a provider", []ProviderChoice{
		{ID: "anthropic", Name: "Anthropic", NeedsKey: true},
	})

	require.Equal(t, keyStepHeight, c.Height(80), "never shorter than the key step itself")
}

func TestProviderInlineHeightFitsAShortList(t *testing.T) {
	t.Parallel()

	c := newTestProviderInline()
	require.Equal(t, 8, c.Height(80), "the two popular providers and the unlock row")
	require.False(t, c.HeightChanged())
}

func TestProviderInlineKeyStepSaysWhereToGetAKey(t *testing.T) {
	t.Parallel()

	c := NewProviderInline(common.DefaultCommon(nil), "Pick a provider", []ProviderChoice{
		{ID: "anthropic", Name: "Anthropic", NeedsKey: true, KeyURL: "console.anthropic.com/settings/keys"},
	})
	c.SavePath = "~/.local/share/crush/crush.json"
	press(c, tea.KeyEnter)
	require.True(t, c.AskingForKey())

	view := ansi.Strip(c.render(72))
	require.Contains(t, view, "Get one at console.anthropic.com/settings/keys")
	require.Contains(t, view, "Saved to ~/.local/share/crush/crush.json")
	require.Equal(t, c.Height(80), len(strings.Split(c.render(72), "\n")), "rendered rows match the height")
}

func TestProviderInlineReadyRowSkipsTheKeyStep(t *testing.T) {
	t.Parallel()

	var selected string
	c := NewProviderInline(common.DefaultCommon(nil), "Pick a provider", []ProviderChoice{
		{ID: "anthropic", Name: "Anthropic", Detail: "ANTHROPIC_API_KEY found", Ready: true},
	})
	c.OnSelect = func(ch ProviderChoice) tea.Cmd { selected = ch.ID; return nil }
	press(c, tea.KeyEnter)

	require.False(t, c.AskingForKey())
	require.Equal(t, "anthropic", selected)
}

func TestProviderInputHasOnlyAPrompt(t *testing.T) {
	t.Parallel()

	c := newTestProviderInline()
	press(c, tea.KeyDown)
	press(c, tea.KeyEnter)
	c.HandleKey(tea.KeyPressMsg{Code: 'a', Text: "a"})

	lines := strings.Split(ansi.Strip(c.render(60)), "\n")
	input := lines[2]
	require.True(t, strings.HasPrefix(input, "> "), "the input starts with a plain prompt: %q", input)
	require.NotContains(t, input, "┃", "no bar in front of the prompt")
	require.NotContains(t, input, "›")
}

func TestProviderInlineMasksTheKey(t *testing.T) {
	t.Parallel()

	c := newTestProviderInline()
	press(c, tea.KeyDown)
	press(c, tea.KeyEnter)
	c.HandleKey(tea.KeyPressMsg{Code: 's', Text: "s"})
	c.HandleKey(tea.KeyPressMsg{Code: 'e', Text: "e"})
	c.HandleKey(tea.KeyPressMsg{Code: 'c', Text: "c"})

	view := ansi.Strip(c.render(60))
	require.NotContains(t, view, "sec", "the key must not be echoed")
	require.Contains(t, view, "Anthropic")
	require.Contains(t, view, "API key")
}

func TestProviderInlineRendersTitleAndRows(t *testing.T) {
	t.Parallel()

	view := ansi.Strip(newTestProviderInline().render(100))

	require.Contains(t, view, "Pick a provider to send this")
	require.Contains(t, view, "Subscription")
	require.Contains(t, view, "Find a provider…")
	require.Contains(t, view, "Show all 2 providers…")
}

func TestProviderInlineHelpFollowsTheStep(t *testing.T) {
	t.Parallel()

	helps := func(c *ProviderInline) string {
		var parts []string
		for _, b := range c.ShortHelp() {
			parts = append(parts, b.Help().Desc)
		}
		return strings.Join(parts, ",")
	}

	c := newTestProviderInline()
	require.Equal(t, "choose,continue,keep editing", helps(c))

	typeText(c, "a")
	require.Equal(t, "choose,continue,clear", helps(c))
	press(c, tea.KeyEscape)

	press(c, tea.KeyDown)
	press(c, tea.KeyEnter)
	require.Equal(t, "save and send,back", helps(c))
}

func TestProviderInlineFitsNarrowTerminals(t *testing.T) {
	t.Parallel()

	c := newLongProviderInline()
	c.choices[0].Name = "A provider with a very long name indeed"
	c.choices[0].Detail = "with a long detail as well"
	for range 9 {
		for _, l := range strings.Split(ansi.Strip(c.render(30)), "\n") {
			require.LessOrEqual(t, ansi.StringWidth(l), 30, "line %q overflows", l)
		}
		press(c, tea.KeyDown)
	}
}

func TestProviderInlineCursorIsRelativeToTheEditorArea(t *testing.T) {
	t.Parallel()

	c := newTestProviderInline()
	c.SetFocused(true)
	press(c, tea.KeyDown)
	press(c, tea.KeyEnter)
	c.HandleKey(tea.KeyPressMsg{Code: 'a', Text: "a"})
	c.HandleKey(tea.KeyPressMsg{Code: 'b', Text: "b"})

	// The area sits well away from the screen's origin; the cursor must not
	// include that offset, because the UI adds it.
	scr := uv.NewScreenBuffer(100, 40)
	cur := c.Draw(scr, uv.Rect(20, 30, 70, 4))

	require.NotNil(t, cur)
	require.Equal(t, 2, cur.Y, "the input is the third row of the card")
	require.Less(t, cur.X, 20, "no screen-space X offset")
	require.Greater(t, cur.X, ProviderInlineIndent, "after the prompt and typed characters")
}

func TestProviderInlineCursorSitsInTheFilter(t *testing.T) {
	t.Parallel()

	c := newTestProviderInline()
	c.SetFocused(true)
	cur := c.Draw(uv.NewScreenBuffer(100, 40), uv.Rect(0, 30, 80, 5))
	require.NotNil(t, cur)
	require.Equal(t, 2, cur.Y, "the filter is the third row of the card")

	c.SetFocused(false)
	require.Nil(t, c.Draw(uv.NewScreenBuffer(100, 40), uv.Rect(0, 30, 80, 5)), "no cursor without focus")
}

func TestProviderInlineOnChooseSeesEveryRow(t *testing.T) {
	t.Parallel()

	c := newTestProviderInline()
	var chosen []string
	c.OnChoose = func(ch ProviderChoice) { chosen = append(chosen, ch.ID) }
	c.OnSelect = func(ProviderChoice) tea.Cmd { return nil }

	press(c, tea.KeyEnter)
	press(c, tea.KeyDown)
	press(c, tea.KeyEnter)

	require.Equal(t, []string{"hyper", "anthropic"}, chosen)
	require.True(t, c.AskingForKey(), "a key-only row still asks for its key")
}

func TestProviderInlineGrowingKeepsTheTopInView(t *testing.T) {
	t.Parallel()

	// The UI draws the card at the height it asked for, frame by frame.
	c := newLongProviderInline()
	scr := uv.NewScreenBuffer(100, 60)
	draw := func() string {
		c.Draw(scr, uv.Rect(0, 0, 80, c.Height(80)))
		return ansi.Strip(c.render(72))
	}
	draw()
	for range 8 {
		press(c, tea.KeyDown)
		draw()
	}
	require.Equal(t, "other-01", selectedID(t, c))
	view := draw()
	require.Contains(t, view, "popular-1", "the card grew, so nothing had to scroll away")
	require.NotContains(t, view, "more above")
}

func TestProviderInlineReportsExpandingOnce(t *testing.T) {
	t.Parallel()

	c := newTestProviderInline()
	expanded := 0
	c.OnExpand = func() { expanded++ }

	require.False(t, c.Expanded())
	press(c, tea.KeyDown)
	press(c, tea.KeyDown)
	require.Zero(t, expanded, "the unlock row is only highlighted")
	press(c, tea.KeyDown)
	require.Equal(t, 1, expanded)
	require.True(t, c.Expanded())

	press(c, tea.KeyUp)
	press(c, tea.KeyUp)
	press(c, tea.KeyDown)
	press(c, tea.KeyDown)
	require.Equal(t, 1, expanded, "the list stays open, so it is reported once")
}

func TestProviderInlineReportsEachSearchThatStopsMatching(t *testing.T) {
	t.Parallel()

	c := newTestProviderInline()
	var lengths []int
	c.OnNoMatch = func(n int) { lengths = append(lengths, n) }

	require.False(t, c.Searched())
	typeText(c, "gr")
	require.Empty(t, lengths, "Groq matches")
	require.True(t, c.Searched())
	require.True(t, c.Filtering())

	typeText(c, "zz")
	require.Equal(t, []int{3}, lengths, "reported when it stops matching, not on every key")

	press(c, tea.KeyBackspace)
	press(c, tea.KeyBackspace)
	typeText(c, "x")
	require.Equal(t, []int{3, 3}, lengths, "matching again starts a new search")

	press(c, tea.KeyEscape)
	require.False(t, c.Filtering())
	require.True(t, c.Searched(), "it remembers that the user searched")
}

func TestProviderInlinePasteThatMatchesNothingIsReported(t *testing.T) {
	t.Parallel()

	c := newTestProviderInline()
	var lengths []int
	c.OnNoMatch = func(n int) { lengths = append(lengths, n) }

	c.HandlePaste(tea.PasteMsg{Content: "sk-ant-0123456789"})
	require.Equal(t, []int{17}, lengths, "only the length goes out, never the text")
}

func TestProviderInlinePositionCountsProvidersOnly(t *testing.T) {
	t.Parallel()

	c := newTestProviderInline()
	require.Equal(t, 1, c.SelectedPosition())
	press(c, tea.KeyDown)
	require.Equal(t, 2, c.SelectedPosition())
	press(c, tea.KeyDown)
	require.Zero(t, c.SelectedPosition(), "the unlock row is not a provider")
	press(c, tea.KeyDown)
	require.Equal(t, "cerebras", selectedID(t, c))
	require.Equal(t, 3, c.SelectedPosition(), "the divider is not counted")

	press(c, tea.KeyEscape)
	typeText(c, "groq")
	require.Equal(t, 1, c.SelectedPosition(), "the first search result")
}

func TestProviderInlineReportsLeavingTheKeyStep(t *testing.T) {
	t.Parallel()

	c := newTestProviderInline()
	var left []string
	c.OnKeyBack = func(ch ProviderChoice) { left = append(left, ch.ID) }

	press(c, tea.KeyDown)
	press(c, tea.KeyEnter)
	require.True(t, c.AskingForKey())
	press(c, tea.KeyEscape)
	require.False(t, c.AskingForKey())
	require.Equal(t, []string{"anthropic"}, left)
}

func TestProviderInlineShowsEveryPopularProviderBeforeUnlocking(t *testing.T) {
	t.Parallel()

	var choices []ProviderChoice
	for i := range 14 {
		choices = append(choices, ProviderChoice{ID: fmt.Sprintf("popular-%02d", i+1), Name: fmt.Sprintf("popular-%02d", i+1), Popular: true})
	}
	choices = append(choices, ProviderChoice{ID: "other", Name: "other"})
	c := NewProviderInline(common.DefaultCommon(nil), "Pick a provider", choices)

	require.Equal(t, providerListChrome+15, c.Height(80), "curated providers and found keys all fit, with the unlock row")
	view := ansi.Strip(c.render(72))
	require.Contains(t, view, "popular-14")
	require.Contains(t, view, "Show all 1 providers…")
	require.NotContains(t, view, "more,")
}
