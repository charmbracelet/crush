package keyhint

import (
	"strings"
	"testing"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// TestShortHelpLineAlwaysMarksDroppedHints verifies a truncated help line
// ends with an ellipsis even when that means dropping one more hint, so
// hints are never dropped silently.
func TestShortHelpLineAlwaysMarksDroppedHints(t *testing.T) {
	t.Parallel()
	h := help.New()
	bindings := []key.Binding{
		key.NewBinding(key.WithKeys("a"), key.WithHelp("aa", "one")),
		key.NewBinding(key.WithKeys("b"), key.WithHelp("bb", "two")),
		key.NewBinding(key.WithKeys("c"), key.WithHelp("cc", "three")),
	}
	full := ansi.Strip(ShortHelpLine(&h, bindings, 100))
	require.Equal(t, "aa one • bb two • cc three", full)

	// "aa one • bb two" fills the width exactly; there is no room for
	// " …", so "bb two" must give way to it.
	got := ansi.Strip(ShortHelpLine(&h, bindings, ansi.StringWidth("aa one • bb two")))
	require.Equal(t, "aa one …", got)

	// An ellipsis with no hint before it says nothing.
	require.Empty(t, ShortHelpLine(&h, bindings, 3))
	require.Empty(t, ShortHelpLine(&h, bindings, 0))
}

// TestShortHelpLineKeepsEsc verifies a truncated help line keeps esc
// rather than dropping it to make room for the ellipsis.
func TestShortHelpLineKeepsEsc(t *testing.T) {
	t.Parallel()
	h := help.New()
	bindings := []key.Binding{
		key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "confirm")),
		key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "exit")),
		key.NewBinding(key.WithKeys("up", "down"), key.WithHelp("↑/↓", "choose")),
	}
	exact := "enter confirm • esc exit"
	require.Equal(t, exact, ansi.Strip(ShortHelpLine(&h, bindings, ansi.StringWidth(exact))))
	require.Equal(t, exact+" …", ansi.Strip(ShortHelpLine(&h, bindings, ansi.StringWidth(exact)+2)))

	// One cell too narrow for both: esc goes first rather than being lost.
	got := ansi.Strip(ShortHelpLine(&h, bindings, ansi.StringWidth(exact)-1))
	require.True(t, strings.HasPrefix(got, "esc exit"), "got %q", got)
}

func TestShortHelpLineUsesPlatformLabel(t *testing.T) {
	h := help.New()
	bindings := []key.Binding{
		key.NewBinding(
			key.WithKeys("ctrl+p"),
			key.WithHelp("ctrl+p", "commands"),
		),
	}

	got := ansi.Strip(ShortHelpLine(&h, bindings, 80))
	require.Contains(t, got, Label("ctrl+p"))
}
