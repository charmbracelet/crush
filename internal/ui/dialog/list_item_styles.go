package dialog

import "github.com/charmbracelet/crush/internal/ui/styles"

// modalItemStyles keeps row content and hints on the same contrast pair.
// Active identity is independent of the list's shared navigation cursor.
func modalItemStyles(t *styles.Styles, active, hasActive bool) ListItemStyles {
	blurred := t.DialogItemStyle(false, active, hasActive)
	focused := t.DialogItemStyle(true, active, hasActive)
	infoBlurred := t.Dialog.ListItem.InfoBlurred
	if active {
		infoBlurred = infoBlurred.Foreground(blurred.GetForeground())
	}
	return ListItemStyles{
		ItemBlurred:     blurred,
		ItemFocused:     focused,
		InfoTextBlurred: infoBlurred,
		InfoTextFocused: t.Dialog.ListItem.InfoFocused.Foreground(focused.GetForeground()),
	}
}
