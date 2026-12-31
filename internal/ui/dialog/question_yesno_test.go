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

// A short yes/no question gives up its description and spacers
// before its buttons, and keeps a note cursor inside the area.
func TestYesNoShortHeightKeepsButtons(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	for _, note := range []bool{false, true} {
		for _, w := range []int{80, 40} {
			for h := 2; h <= 8; h++ {
				d := NewYesNo(&s, lookOf(question.Request{}), question.Question{
					ID: "q", Type: question.TypeYesNo,
					Text:        "Should we run the migration tonight?",
					Description: "Downtime is about ten minutes.",
				})
				d.SetFocused(true)
				if note {
					d.HandleKey(tea.KeyPressMsg{Code: 'n', Mod: tea.ModAlt})
				}
				scr := uv.NewScreenBuffer(w, h)
				cur := d.Draw(scr, image.Rect(0, 0, w, h))
				out := scr.String()
				require.Containsf(t, out, "Yes", "%dx%d note=%v: buttons clipped:\n%s", w, h, note, out)
				require.Containsf(t, out, "Should we", "%dx%d note=%v: question missing:\n%s", w, h, note, out)
				if h < 5 {
					require.NotContainsf(t, out, "Downtime", "%dx%d: description kept over spacing:\n%s", w, h, out)
				}
				if cur != nil {
					require.Lessf(t, cur.Y, h, "%dx%d: cursor below area", w, h)
					require.Equalf(t, ">", strings.TrimSpace(strings.Split(out, "\n")[cur.Y])[:1], "%dx%d: cursor not on note row:\n%s", w, h, out)
				}
			}
		}
	}
}
