package completions

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func openEmpty() *Completions {
	c := New(lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle())
	c.OpenEmpty()
	return c
}

func offers(labels ...string) []lua.Completion {
	var all []lua.Completion
	for _, label := range labels {
		name, detail, _ := strings.Cut(label, "|")
		all = append(all, lua.Completion{Label: name, Detail: detail, Insert: "#" + name})
	}
	return all
}

// shown returns the lines of the popup, the closest to the cursor first.
func shown(c *Completions) []string {
	var lines []string
	if c.Visible() {
		for _, line := range strings.Split(ansi.Strip(c.Render()), "\n") {
			lines = append([]string{strings.TrimSpace(line)}, lines...)
		}
	}
	return lines
}

func press(c *Completions, code rune) (tea.Msg, bool) { return c.Update(tea.KeyPressMsg{Code: code}) }

func TestPluginItems(t *testing.T) {
	t.Parallel()
	c := openEmpty()
	require.Empty(t, shown(c))
	c.SetLoading(true)
	require.Equal(t, []string{"Loading…"}, shown(c))
	w, h := c.Size()
	require.Equal(t, []int{10, 1}, []int{w, h})

	c.SetPluginItems(1, offers("30|Parse nested lists"), "", false)
	c.SetPluginItems(0, offers("12|Fix the parser", "\x1b[31m13\n|two\tlines\x07"), "", false)
	require.Equal(t, []string{"12  Fix the parser", "13  two lines", "30  Parse nested lists", "Loading…"}, shown(c), "in the order of the plugins, on one line each")
	_, h = c.Size()
	require.Equal(t, 4, h)
	c.SetLoading(false)

	c.Filter("pars")
	require.ElementsMatch(t, []string{"12  Fix the parser", "30  Parse nested lists"}, shown(c), "details are searched too")
	c.Filter("13")
	msg, taken := press(c, tea.KeyEnter)
	require.True(t, taken)
	require.Equal(t, SelectionMsg[lua.Completion]{Value: offers("\x1b[31m13\n|two\tlines\x07")[0]}, msg)
}

// Files come first, and what was typed while they load counts once they are
// there.
func TestPluginItemsAddToFiles(t *testing.T) {
	t.Parallel()
	c := openEmpty()
	c.SetPluginItems(0, offers("main branch"), "", false)
	c.Filter("ma")
	c.SetItems([]FileCompletionValue{{Path: "main.go"}, {Path: "go.mod"}}, nil)
	require.Equal(t, []string{"main.go", "main branch"}, shown(c))
	c.Filter("")
	require.Equal(t, []string{"main.go", "go.mod", "main branch"}, shown(c))
	for _, item := range c.allItems {
		require.Empty(t, item.(*CompletionItem).match.MatchedIndexes, "nothing is marked without a query")
	}
}

// Items that come in late must not take the place of the one that the user is
// about to pick.
func TestLateItemsKeepTheSelection(t *testing.T) {
	t.Parallel()
	c := openEmpty()
	c.SetPluginItems(1, offers("b1", "b2", "b3"), "", false)
	press(c, tea.KeyUp)
	c.SetPluginItems(0, offers("a1", "a2"), "", false)
	c.SetMaxWidth(20)
	msg, _ := press(c, tea.KeyEnter)
	require.Equal(t, "b2", msg.(SelectionMsg[lua.Completion]).Value.Label)

	c = openEmpty()
	c.SetPluginItems(1, offers("b1", "b2"), "", false)
	press(c, tea.KeyUp)
	c.SetPluginItems(1, offers("c1", "c2"), "", false)
	msg, _ = press(c, tea.KeyEnter)
	require.Equal(t, "c1", msg.(SelectionMsg[lua.Completion]).Value.Label, "it is gone")
}

func TestSourceThatSearchesItself(t *testing.T) {
	t.Parallel()
	c := openEmpty()
	c.Filter("crash")
	c.SetPluginItems(0, offers("7|Segfault on start", "8|A crash"), "crash", true)
	require.Equal(t, []string{"7  Segfault on start", "8  A crash"}, shown(c), "it knows best what matches")
	c.Filter("cras")
	require.Equal(t, []string{"8  A crash"}, shown(c), "until it has looked for the new query")
}

func TestPopupTakesOnlyWhatItCanUse(t *testing.T) {
	t.Parallel()
	c := openEmpty()
	takes := func(code rune) bool { return c.Takes(tea.KeyPressMsg{Code: code}) }
	require.False(t, takes(tea.KeyEscape), "nothing to close")
	require.False(t, takes(tea.KeyEnter))

	c.SetLoading(true)
	require.True(t, takes(tea.KeyEscape))
	require.False(t, takes(tea.KeyEnter), "nothing to pick yet, so enter sends the prompt")

	c.SetPluginItems(0, offers("a"), "", false)
	require.True(t, takes(tea.KeyEnter))
	require.False(t, takes('x'))
	msg, _ := press(c, tea.KeyEscape)
	require.Equal(t, ClosedMsg{}, msg)
	require.False(t, takes(tea.KeyEnter))
}

func TestPopupFitsTheScreen(t *testing.T) {
	t.Parallel()
	c := openEmpty()
	c.SetPluginItems(0, offers("1|"+strings.Repeat("long ", 1000), "2|漢字漢字漢字漢字漢字漢字漢字漢字漢字漢字漢字漢字"), "", false)
	for _, width := range []int{200, 80, 33, 5} {
		c.SetMaxWidth(width)
		got, _ := c.Size()
		require.Equal(t, min(max(width, minWidth), maxWidth), got)
		for _, line := range strings.Split(c.Render(), "\n") {
			require.Equal(t, got, ansi.StringWidth(line))
		}
	}
}
