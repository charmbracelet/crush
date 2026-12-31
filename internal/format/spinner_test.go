package format

import (
	"regexp"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

// The CLI spinner's label is the dim working label color too.
func TestGeneratingLabelColor(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	a := generatingAnim(&sty)
	for range 100 {
		a.Advance()
	}
	want := regexp.MustCompile(`\x1b\[[0-9;]*m`).FindString(lipgloss.NewStyle().Foreground(sty.WorkingLabelColor).Render("x"))
	require.Contains(t, a.Render(), want+"G")
}
