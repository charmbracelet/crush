package styles

import "charm.land/lipgloss/v2"

// DialogItemStyle resolves a row independently of the input device. An active
// entry always has the accent; navigation in its modal stays neutral. The
// keyboard cursor is always bold, so it shows on the active entry too.
func (s *Styles) DialogItemStyle(selected, active, hasActive bool) lipgloss.Style {
	var style lipgloss.Style
	switch {
	case active:
		style = s.Dialog.SelectedItem
	case !selected:
		return s.Dialog.NormalItem
	case hasActive:
		style = s.Dialog.NeutralItem
	default:
		style = s.Dialog.SelectedItem
	}
	return style.Bold(selected)
}
