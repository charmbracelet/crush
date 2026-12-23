package completions

import (
	"io"
	"slices"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/pathrank"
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

// TestMatchOrdersLikeThePopup checks a search outside the popup finds what
// the popup would show, in the same order, and still marks folders.
func TestMatchOrdersLikeThePopup(t *testing.T) {
	t.Parallel()

	paths := []string{
		"cmd/", "cmd/user/", "cmd/user/main.go", "docs/", "docs/user.md", "internal/", "internal/cmd.go",
		"internal/user/", "internal/user/user.go", "main.go",
	}
	for _, q := range []string{"user", "cmd", "cmd/", "main", "u", "UsEr", "nothing"} {
		c := New(lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle())
		c.SetItems(loadFiles(slices.Clone(paths), nil), nil)
		c.Filter(q)

		got := pathrank.Match(q, paths)
		require.Len(t, got, len(c.filtered), "query %q", q)
		for i, item := range c.filtered {
			require.Equal(t, item.Filter(), strings.TrimSuffix(got[i], "/"), "query %q", q)
			require.Contains(t, paths, got[i], "query %q", q)
		}
	}
}

// TestFilterOrderUnchanged verifies ranking matches by a precomputed tier
// gives the same order as ranking them inside the sort comparator.
func TestFilterOrderUnchanged(t *testing.T) {
	t.Parallel()

	paths := []string{
		"internal/ui/chat/user.go", "internal/ui/chat/search.go", "internal/ui/model/chat.go",
		"internal/ui/chat/mcp.go", "internal/ui/model/xychat.go", "Chat/README.md",
		"docs/User/guide.md", "cmd/user/main.go", "USER.md", "internal/user_test.go",
		`win\chat\file.go`, "a/b/c/chatter.go",
	}
	values := make([]FileCompletionValue, len(paths))
	for i, p := range paths {
		values[i] = FileCompletionValue{Path: p}
	}

	for _, q := range []string{"user", "chat", "chat.g", "u", "c", "go", "Chat", "md"} {
		c := New(lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle())
		c.SetItems(values, nil)

		matches := fuzzy.FindFrom(q, list.FilterableItemsSource(c.allItems))
		want := make([]string, len(matches))
		for i, m := range matches {
			want[i] = c.allItems[m.Index].Filter()
		}
		require.NotEmptyf(t, want, "query %q", q)
		queryLower := strings.ToLower(strings.TrimSpace(q))
		slices.SortStableFunc(want, func(a, b string) int {
			return pathrank.Tier(a, queryLower) - pathrank.Tier(b, queryLower)
		})

		c.Filter(q)
		got := make([]string, len(c.filtered))
		for i, item := range c.filtered {
			got[i] = item.Filter()
			require.NotEmptyf(t, item.(*CompletionItem).match.MatchedIndexes, "query %q item %q", q, got[i])
		}
		require.Equalf(t, want, got, "query %q", q)
		require.Equal(t, len(got), c.list.Len())
	}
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
