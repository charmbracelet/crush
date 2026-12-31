package chat

import (
	"image/color"
	"regexp"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/anim"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

// sgr is the escape sequence parameters a color renders as.
func sgr(t *testing.T, c color.Color) string {
	t.Helper()
	m := regexp.MustCompile(`\x1b\[([0-9;]*)m`).FindStringSubmatch(lipgloss.NewStyle().Foreground(c).Render("x"))
	require.NotNil(t, m)
	return m[1]
}

// styleBefore is the style on text's first character in out; text's
// characters are styled one by one.
func styleBefore(t *testing.T, out, text string) string {
	t.Helper()
	m := regexp.MustCompile(`\x1b\[([0-9;]*)m` + regexp.QuoteMeta(text[:1]) + `\x1b\[m\x1b\[[0-9;]*m` + regexp.QuoteMeta(text[1:2])).FindStringSubmatch(out)
	require.NotNil(t, m, "%q in %q", text, out)
	return m[1]
}

// faded renders a spinner once its label has faded in.
func faded(a *anim.Anim) string {
	a.Render()
	for range 100 {
		a.Advance()
	}
	return a.Render()
}

// Every working spinner draws its label in the one working label color.
func TestSpinnerLabelsShareOneColor(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	want := sgr(t, sty.WorkingLabelColor)
	require.Equal(t, sgr(t, sty.WorkingTimerColor), want, "labels are as dim as the timer")

	assistant := func(msg *message.Message) *anim.Anim {
		return NewAssistantMessageItem(&sty, msg).(*AssistantMessageItem).anim
	}
	summarizing := assistant(&message.Message{ID: "s", Role: message.Assistant, IsSummaryMessage: true})
	summarizing.SetLabel("Summarizing")
	thinking := assistant(&message.Message{ID: "t", Role: message.Assistant})
	thinking.SetLabel("Thinking")

	for label, a := range map[string]*anim.Anim{
		"Summarizing": summarizing,
		"Thinking":    thinking,
		"Running":     NewPendingShellItem(&sty, "sleep 1").anim,
	} {
		require.Equal(t, want, styleBefore(t, faded(a), label), label)
	}
}
