package completions

import (
	"io"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/sahilm/fuzzy"
	"github.com/stretchr/testify/require"
)

func TestFilterPrefersExactBasenameStem(t *testing.T) {
	t.Parallel()

	c := New(lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle())
	c.SetItems([]FileCompletionValue{
		{Path: "internal/ui/chat/search.go"},
		{Path: "internal/ui/chat/user.go"},
	}, nil)

	c.Filter("user")

	filtered := c.filtered
	require.NotEmpty(t, filtered)
	first, ok := filtered[0].(*CompletionItem)
	require.True(t, ok)
	require.Equal(t, "internal/ui/chat/user.go", first.Text())
	require.NotEmpty(t, first.match.MatchedIndexes)
}

func TestFilterPrefersBasenamePrefix(t *testing.T) {
	t.Parallel()

	c := New(lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle())
	c.SetItems([]FileCompletionValue{
		{Path: "internal/ui/chat/mcp.go"},
		{Path: "internal/ui/model/chat.go"},
	}, nil)

	c.Filter("chat.g")

	filtered := c.filtered
	require.NotEmpty(t, filtered)
	first, ok := filtered[0].(*CompletionItem)
	require.True(t, ok)
	require.Equal(t, "internal/ui/model/chat.go", first.Text())
	require.NotEmpty(t, first.match.MatchedIndexes)
}

func TestNamePriorityTier(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		path     string
		query    string
		wantTier int
	}{
		{
			name:     "exact stem",
			path:     "internal/ui/chat/user.go",
			query:    "user",
			wantTier: tierExactName,
		},
		{
			name:     "basename prefix",
			path:     "internal/ui/model/chat.go",
			query:    "chat.g",
			wantTier: tierPrefixName,
		},
		{
			name:     "path segment exact",
			path:     "internal/ui/chat/mcp.go",
			query:    "chat",
			wantTier: tierPathSegment,
		},
		{
			name:     "fallback",
			path:     "internal/ui/chat/search.go",
			query:    "user",
			wantTier: tierFallback,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := namePriorityTier(tt.path, tt.query)
			require.Equal(t, tt.wantTier, got)
		})
	}
}

func TestSetItemsWithMentionsSelectsAgent(t *testing.T) {
	t.Parallel()

	c := New(lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle())
	c.SetItemsWithMentions(nil, nil, []AgentCompletionValue{
		{ID: "coder", Name: "coder"},
	}, nil)

	msg := c.selectCurrent(false)
	sel, ok := msg.(SelectionMsg[AgentCompletionValue])
	require.True(t, ok)
	require.Equal(t, "coder", sel.Value.ID)
}

func TestSetItemsWithMentionsSelectsSkill(t *testing.T) {
	t.Parallel()

	c := New(lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle())
	c.SetItemsWithMentions(nil, nil, nil, []SkillCompletionValue{
		{ID: "skill-id", Name: "review"},
	})

	msg := c.selectCurrent(false)
	sel, ok := msg.(SelectionMsg[SkillCompletionValue])
	require.True(t, ok)
	require.Equal(t, "skill-id", sel.Value.ID)
}

func TestFilterPrefersPathSegmentExact(t *testing.T) {
	t.Parallel()

	c := New(lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle())
	c.SetItems([]FileCompletionValue{
		{Path: "internal/ui/model/xychat.go"},
		{Path: "internal/ui/chat/mcp.go"},
	}, nil)

	c.Filter("chat")

	filtered := c.filtered
	require.NotEmpty(t, filtered)
	first, ok := filtered[0].(*CompletionItem)
	require.True(t, ok)
	require.Equal(t, "internal/ui/chat/mcp.go", first.Text())
}

// forceTrueColor pins lipgloss's color profile so color assertions are
// deterministic regardless of the test environment. Not parallel: it
// mutates package state.
func forceTrueColor(t *testing.T) {
	t.Helper()
	old := lipgloss.Writer
	lipgloss.Writer = colorprofile.NewWriter(io.Discard, []string{"COLORTERM=truecolor"})
	t.Cleanup(func() { lipgloss.Writer = old })
}

func TestRenderItem_FocusedMatchUsesFocusedForeground(t *testing.T) {
	forceTrueColor(t)

	// Distinct colors for every role so the rendered SGR sequences are
	// unambiguous: focused fg "38;2;51;51;51", match fg "38;2;85;85;85".
	normal := lipgloss.NewStyle().Foreground(lipgloss.Color("#111111")).Background(lipgloss.Color("#222222"))
	focused := lipgloss.NewStyle().Foreground(lipgloss.Color("#333333")).Background(lipgloss.Color("#444444"))
	match := lipgloss.NewStyle().Foreground(lipgloss.Color("#555555")).Underline(true)

	item := NewCompletionItem("pricing_plans.go",
		FileCompletionValue{Path: "pricing_plans.go"}, normal, focused, match)
	item.SetMatch(fuzzy.Match{Str: "pricing_plans.go", MatchedIndexes: []int{0, 1, 2}})

	// On the focused row the match highlight must not keep the match
	// foreground; themes where it equals the focused background (e.g. a
	// monochrome palette) would render matched text invisibly.
	item.SetFocused(true)
	focusedOut := item.Render(30)
	require.Contains(t, focusedOut, "38;2;51;51;51")
	require.NotContains(t, focusedOut, "38;2;85;85;85")

	// On a blurred row the match foreground applies as-is.
	item.SetFocused(false)
	blurredOut := item.Render(30)
	require.Contains(t, blurredOut, "38;2;85;85;85")
}

// commandFixture opens the popup in command mode with a small catalog.
func commandFixture() *Completions {
	c := New(lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle())
	c.OpenCommands([]CommandCompletionValue{
		{ID: "toggle_help", Name: "help", Title: "Help"},
		{ID: "new_session", Name: "new", Title: "New session", Aliases: []string{"clear"}},
		{ID: "summarize", Name: "compact", Title: "Compact session", Aliases: []string{"summarize"}},
	})
	return c
}

// TestCommandModeOpenRows verifies command mode opens with "/name" rows and
// selects the first item.
func TestCommandModeOpenRows(t *testing.T) {
	t.Parallel()

	c := commandFixture()
	require.Equal(t, ModeCommand, c.Mode())
	require.True(t, c.IsOpen())
	require.Empty(t, c.Query())
	require.Len(t, c.filtered, 3)

	first, ok := c.filtered[0].(*CompletionItem)
	require.True(t, ok)
	require.Equal(t, "/help", first.Text())
	require.Contains(t, c.Render(), "/help", "the row text keeps the slash")
}

// TestCommandModeFilterNameTitleAliasDescription verifies each field filters
// and that aliases do not add rows or fuzzy highlights.
func TestCommandModeFilterNameTitleAliasDescription(t *testing.T) {
	t.Parallel()

	cases := []struct {
		query string
		first string
		count int
	}{
		{query: "hel", first: "/help", count: 1},
		{query: "compact", first: "/compact", count: 1},
		{query: "summarize", first: "/compact", count: 1}, // alias resolves
		{query: "clea", first: "/new", count: 1},          // alias prefix
		{query: "session", first: "/new", count: 2},       // matches two titles
		{query: "zzz", first: "", count: 0},
	}

	for _, tc := range cases {
		c := commandFixture()
		c.Filter(tc.query)
		require.Len(t, c.filtered, tc.count, "query %q row count", tc.query)
		if tc.count > 0 {
			first, ok := c.filtered[0].(*CompletionItem)
			require.True(t, ok)
			require.Equal(t, tc.first, first.Text(), "query %q first row", tc.query)
			require.Empty(t, first.match.MatchedIndexes, "command rows must not carry fuzzy indexes")
		}
	}
}

// TestCommandModeEmptySelectFallsThrough verifies Enter with no matches is
// not swallowed, so the text can still be submitted.
func TestCommandModeEmptySelectFallsThrough(t *testing.T) {
	t.Parallel()

	c := commandFixture()
	c.Filter("zzz")
	require.False(t, c.HasItems())

	msg, ok := c.Update(keyPress("enter"))
	require.False(t, ok)
	require.Nil(t, msg)
	require.True(t, c.IsOpen(), "the popup stays open for the next edit")
}

// TestCommandModeIgnoresCtrlP verifies ctrl+p is not eaten by the popup so the
// palette binding can open the palette.
func TestCommandModeIgnoresCtrlP(t *testing.T) {
	t.Parallel()

	c := commandFixture()
	for _, key := range []string{"ctrl+p", "ctrl+n"} {
		msg, ok := c.Update(keyPress(key))
		require.False(t, ok, "%s must not be consumed in command mode", key)
		require.Nil(t, msg)
	}
	require.True(t, c.IsOpen())
}

// TestCommandModeSelectionNoArgs verifies selection returns a command
// selection and closes the popup.
func TestCommandModeSelectionNoArgs(t *testing.T) {
	t.Parallel()

	c := commandFixture()
	c.Filter("hel")
	msg, ok := c.Update(keyPress("enter"))
	require.True(t, ok)
	sel, ok := msg.(CommandSelectionMsg)
	require.True(t, ok)
	require.Equal(t, "toggle_help", sel.ID)
	require.Equal(t, "help", sel.Name)
	require.False(t, sel.AcceptsArguments)
	require.False(t, c.IsOpen(), "selecting closes the popup")
}

// TestCommandModeSelectionAcceptsArguments verifies the flag survives
// selection for the Phase 2 argument path.
func TestCommandModeSelectionAcceptsArguments(t *testing.T) {
	t.Parallel()

	c := New(lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle())
	c.OpenCommands([]CommandCompletionValue{
		{ID: "custom_user:foo", Name: "foo", AcceptsArguments: true},
	})
	msg, _ := c.Update(keyPress("enter"))
	sel, ok := msg.(CommandSelectionMsg)
	require.True(t, ok)
	require.True(t, sel.AcceptsArguments)
}

// TestCommandModeCloseResetsMode verifies mention mode works again after a
// command-mode close, so command rows cannot leak into mentions.
func TestCommandModeCloseResetsMode(t *testing.T) {
	t.Parallel()

	c := commandFixture()
	c.Close()
	require.Equal(t, ModeMention, c.Mode())

	c.SetItemsWithMentions(nil, nil, []AgentCompletionValue{{ID: "coder", Name: "coder"}}, nil)
	require.Equal(t, ModeMention, c.Mode())
	msg := c.selectCurrent(false)
	_, ok := msg.(SelectionMsg[AgentCompletionValue])
	require.True(t, ok, "mention selection still wins after command mode")
}

// TestCommandModeMentionSelectionUnchanged verifies UpInsert keeps its
// insert-without-closing behavior in mention mode.
func TestCommandModeMentionSelectionUnchanged(t *testing.T) {
	t.Parallel()

	c := New(lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle())
	c.SetItemsWithMentions(nil, nil, []AgentCompletionValue{
		{ID: "coder", Name: "coder"},
		{ID: "task", Name: "task"},
	}, nil)
	require.Equal(t, ModeMention, c.Mode())
	c.selectNext()

	msg, ok := c.Update(keyPress("ctrl+p"))
	require.True(t, ok, "mention mode keeps ctrl+p to switch items")
	_, isAgent := msg.(SelectionMsg[AgentCompletionValue])
	require.True(t, isAgent)
}

// keyPress builds a key press message for the popup key tests.
func keyPress(key string) tea.KeyPressMsg {
	switch key {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "ctrl+p":
		return tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl}
	case "ctrl+n":
		return tea.KeyPressMsg{Code: 'n', Mod: tea.ModCtrl}
	}
	return tea.KeyPressMsg{Code: 'x'}
}
