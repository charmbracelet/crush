package styles

import (
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/stretchr/testify/require"
)

func TestDialogItemStyle(t *testing.T) {
	t.Parallel()
	s := Styles{}
	s.Dialog.NormalItem = lipgloss.NewStyle().Foreground(lipgloss.Color("#112233"))
	s.Dialog.SelectedItem = lipgloss.NewStyle().Foreground(lipgloss.Color("#445566"))
	s.Dialog.NeutralItem = lipgloss.NewStyle().Foreground(lipgloss.Color("#778899"))
	for _, test := range []struct {
		name                        string
		selected, active, hasActive bool
		want                        lipgloss.Style
	}{
		{"normal", false, false, false, s.Dialog.NormalItem},
		{"normal with active", false, false, true, s.Dialog.NormalItem},
		{"active", false, true, true, s.Dialog.SelectedItem},
		{"active and selected", true, true, true, s.Dialog.SelectedItem.Bold(true)},
		{"selection with active", true, false, true, s.Dialog.NeutralItem.Bold(true)},
		{"accent selection", true, false, false, s.Dialog.SelectedItem.Bold(true)},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, test.want.Render("Entry"), s.DialogItemStyle(test.selected, test.active, test.hasActive).Render("Entry"))
		})
	}
}
