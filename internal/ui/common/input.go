package common

import (
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	"github.com/charmbracelet/x/ansi"
)

// TextareaView renders ta with its placeholder ellipsized to one line.
func TextareaView(ta textarea.Model) string {
	ta.Placeholder = ansi.Truncate(ta.Placeholder, ta.Width(), "…")
	return ta.View()
}

// TextInputView renders in, which must be sized, with its placeholder
// ellipsized to its width.
func TextInputView(in textinput.Model) string {
	in.Placeholder = ansi.Truncate(in.Placeholder, in.Width(), "…")
	return in.View()
}
