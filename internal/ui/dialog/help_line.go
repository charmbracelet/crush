package dialog

import (
	"charm.land/bubbles/v2/help"
	"github.com/charmbracelet/crush/internal/ui/keyhint"
	"github.com/charmbracelet/crush/internal/ui/styles"
)

// renderDialogHelp renders km's short help as one padded line that fits contentWidth, the dialog's inner width.
func renderDialogHelp(t *styles.Styles, h *help.Model, km help.KeyMap, contentWidth int) string {
	textWidth := max(0, contentWidth-t.Dialog.HelpView.GetHorizontalFrameSize())
	return t.Dialog.HelpView.Render(keyhint.ShortHelpLine(h, km.ShortHelp(), textWidth))
}
