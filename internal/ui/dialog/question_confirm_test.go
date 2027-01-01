package dialog

import (
	"image"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

// TestConfirmSummaryWraps verifies that long answers on the confirm tab
// wrap under their bullet and the reported height fits them all, so
// the user can read every answer before confirming.
func TestConfirmSummaryWraps(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	answers := []*question.Answer{
		{QuestionID: "q1", FillInText: "PostgreSQL with pgvector and nightly backups to s3"},
		{QuestionID: "q2", FillInText: "Yes"},
	}
	c := NewConfirmComponent(&s, lookOf(question.Request{}), "", "", []string{"Database", "Deploy"},
		[]question.Question{{ID: "q1"}, {ID: "q2"}}, answers)
	h := c.Height(40)
	scr := uv.NewScreenBuffer(40, h)
	c.Draw(scr, image.Rect(0, 0, 40, h))
	out := scr.String()
	require.Contains(t, out, "backups to s3", "answer cut off:\n%s", out)
	require.Contains(t, out, "Yup!", "buttons pushed out of view:\n%s", out)
	require.NotContains(t, out, "│", "spurious scrollbar:\n%s", out)
	// Continuation lines hang under the text, not the bullet.
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "backups") && !strings.Contains(l, "•") {
			require.True(t, strings.HasPrefix(l, "  "), "no hanging indent: %q", l)
		}
	}
}

// TestConfirmScrollHintOnlyWhenScrollable verifies the scroll hint is
// shown only when the summary overflows its area.
func TestConfirmScrollHintOnlyWhenScrollable(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	answers := []*question.Answer{{QuestionID: "q1", FillInText: "a"}, {QuestionID: "q2", FillInText: "b"}}
	c := NewConfirmComponent(&s, lookOf(question.Request{}), "", "", []string{"One", "Two"},
		[]question.Question{{ID: "q1"}, {ID: "q2"}}, answers)
	hasScroll := func() bool {
		for _, b := range c.ShortHelp() {
			if b.Help().Desc == "scroll" {
				return true
			}
		}
		return false
	}
	h := c.Height(60)
	c.Draw(uv.NewScreenBuffer(60, h), image.Rect(0, 0, 60, h))
	require.False(t, hasScroll(), "nothing scrolls at full height")
	c.Draw(uv.NewScreenBuffer(60, 3), image.Rect(0, 0, 60, 3))
	require.True(t, hasScroll(), "scroll hint missing when content overflows")
}

// On a short area the confirm tab keeps its buttons and warning at the
// bottom and scrolls only the answer summary.
func TestConfirmShortHeightPinsButtons(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	answers := []*question.Answer{{QuestionID: "q1", FillInText: "a"}, nil, nil}
	c := NewConfirmComponent(&s, lookOf(question.Request{}), "", "", []string{"One", "Two", "Three"},
		[]question.Question{{ID: "q1"}, {ID: "q2"}, {ID: "q3"}}, answers)
	for h := 3; h < c.Height(60); h++ {
		scr := uv.NewScreenBuffer(60, h)
		c.Draw(scr, image.Rect(0, 0, 60, h))
		out := scr.String()
		lines := strings.Split(out, "\n")
		require.Containsf(t, lines[len(lines)-1], "Yup!", "h=%d: buttons not on the last row:\n%s", h, out)
		require.Containsf(t, out, "unanswered", "h=%d: warning lost:\n%s", h, out)
		require.Containsf(t, lines[0], "Ready to go?", "h=%d: title scrolled away:\n%s", h, out)
	}
	c.HandleKey(tea.KeyPressMsg{Code: tea.KeyDown})
	c.HandleKey(tea.KeyPressMsg{Code: tea.KeyDown})
	scr := uv.NewScreenBuffer(60, 4)
	c.Draw(scr, image.Rect(0, 0, 60, 4))
	require.Contains(t, scr.String(), "Three", "summary did not scroll:\n%s", scr.String())
}

// A confirm tab too short for its description shows every answer before
// it spends rows on the description or blank spacers, and the
// description is still a scroll up away.
func TestConfirmShortHeightShowsAnswersFirst(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	yes := true
	answers := []*question.Answer{{QuestionID: "q1", FillInText: "Postgres"}, {QuestionID: "q2", Yes: &yes}, nil}
	c := NewConfirmComponent(&s, lookOf(question.Request{}), "", "Double-check the answers below before the agent continues with the migration.",
		[]string{"Database", "Backups", "Notes"}, []question.Question{{ID: "q1"}, {ID: "q2"}, {ID: "q3"}}, answers)

	// Title, three bullets, warning and buttons.
	const h = 6
	scr := uv.NewScreenBuffer(80, h)
	c.Draw(scr, image.Rect(0, 0, 80, h))
	out := scr.String()
	for _, want := range []string{"Ready to go?", "Database: Postgres", "Backups: Yes", "Notes: (not answered)", "unanswered", "Yup!"} {
		require.Containsf(t, out, want, "missing %q:\n%s", want, out)
	}
	require.NotContains(t, out, "Double-check", "description shown in place of answers:\n%s", out)

	for range 3 {
		c.HandleKey(tea.KeyPressMsg{Code: tea.KeyUp})
	}
	scr = uv.NewScreenBuffer(80, h)
	c.Draw(scr, image.Rect(0, 0, 80, h))
	require.Contains(t, scr.String(), "Double-check", "description not reachable by scrolling:\n%s", scr.String())

	// With room for everything it renders exactly as before: no scroll.
	c = NewConfirmComponent(&s, lookOf(question.Request{}), "", "Short description.", []string{"Database"}, []question.Question{{ID: "q1"}}, answers[:1])
	full := c.Height(80)
	scr = uv.NewScreenBuffer(80, full)
	c.Draw(scr, image.Rect(0, 0, 80, full))
	lines := strings.Split(scr.String(), "\n")
	require.Contains(t, lines[2], "Short description.")
	require.Empty(t, strings.TrimSpace(lines[3]))
	require.Contains(t, lines[4], "Database: Postgres")
	require.False(t, c.scrollable)
}
