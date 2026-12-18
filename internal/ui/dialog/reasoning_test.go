package dialog

import (
	"strings"
	"testing"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	k "github.com/charmbracelet/crush/internal/keybinds"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/stretchr/testify/require"
)

// newTestReasoning builds a reasoning dialog with fixed effort levels,
// without reading them from a configured model.
func newTestReasoning() *Reasoning {
	com := newPickerTestCommon()
	r := &Reasoning{com: com}
	r.help = help.New()
	r.help.Styles = com.Styles.DialogHelpStyles()
	r.list = list.NewFilterableList()
	r.list.Focus()
	r.input = textinput.New()
	r.input.SetVirtualCursor(false)
	r.input.Placeholder = "Type to filter"
	r.input.SetStyles(com.Styles.TextInput)
	r.input.Focus()
	r.keyMap.Select = key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "confirm"))
	r.keyMap.UpDown = k.Join("choose", reasoningPreviousKey, reasoningNextKey)
	r.keyMap.Close = reasoningCloseKey.Binding("exit")
	var items []list.FilterableItem
	for _, l := range []string{"Low", "Medium", "High"} {
		items = append(items, &ReasoningItem{pickerRow: newPickerRow(), effort: l, title: l, t: com.Styles})
	}
	r.list.SetItems(items...)
	return r
}

// TestReasoningShortTerminalKeepsBorder verifies the dialog's minimum
// height gives way to a short terminal instead of pushing the help and
// bottom border off-screen. Previously it stayed ten rows tall.
func TestReasoningShortTerminalKeepsBorder(t *testing.T) {
	t.Parallel()
	for h := 10; h >= 7; h-- {
		text := strings.Join(drawFits(t, newTestReasoning(), 60, h), "\n")
		require.Containsf(t, text, "esc", "help cut at 60x%d:\n%s", h, text)
	}
}
