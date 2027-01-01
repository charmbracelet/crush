package common

import (
	"strings"
	"testing"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestInputViewsEllipsizePlaceholder(t *testing.T) {
	t.Parallel()

	ta := textarea.New()
	ta.ShowLineNumbers = false
	ta.Prompt = ""
	ta.Placeholder = "Sysadmin mode!"
	ta.SetHeight(3)

	in := textinput.New()
	in.Prompt = ""
	in.Placeholder = "Sysadmin mode!"

	for width, want := range map[int]string{1: "…", 8: "Sysadmi…", 14: "Sysadmin mode!", 20: "Sysadmin mode!"} {
		ta.SetWidth(width)
		require.Equal(t, want, strings.TrimSpace(ansi.Strip(TextareaView(ta))), "textarea at %d", width)
		in.SetWidth(width)
		require.Equal(t, want, strings.TrimSpace(ansi.Strip(TextInputView(in))), "text input at %d", width)
	}
	in.SetWidth(0)
	require.Empty(t, strings.TrimSpace(ansi.Strip(TextInputView(in))))
	require.Equal(t, "Sysadmin mode!", ta.Placeholder)
	require.Equal(t, "Sysadmin mode!", in.Placeholder)

	ta.SetValue("typed text wraps")
	ta.SetWidth(8)
	require.Contains(t, ansi.Strip(TextareaView(ta)), "wraps")
}
