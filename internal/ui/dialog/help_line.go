package dialog

import (
	"cmp"
	"slices"
	"strings"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/keyhint"
	"github.com/charmbracelet/crush/internal/ui/styles"
)

// renderDialogHelp renders km's help padded to fit contentWidth, the dialog's
// inner width: its short help as one line, or with h.ShowAll each group of its
// full help as a line of its own.
func renderDialogHelp(t *styles.Styles, h *help.Model, km help.KeyMap, contentWidth int) string {
	textWidth := max(0, contentWidth-t.Dialog.HelpView.GetHorizontalFrameSize())
	if !h.ShowAll {
		return t.Dialog.HelpView.Render(shortHelpLine(h, km.ShortHelp(), textWidth))
	}
	var lines []string
	for _, group := range km.FullHelp() {
		if line := shortHelpLine(h, group, textWidth); line != "" {
			lines = append(lines, line)
		}
	}
	return t.Dialog.HelpView.Render(strings.Join(lines, "\n"))
}

// shortHelpLine packs enabled bindings into width, ending in an ellipsis rather than overflowing or on a separator.
func shortHelpLine(h *help.Model, bindings []key.Binding, width int) string {
	line, keptEsc := packHelpLine(h, bindings, width)
	if keptEsc {
		return line
	}
	// When esc does not fit after the other hints, it goes first: the way
	// out matters more than the hints before it.
	for i, kb := range bindings {
		if kb.Enabled() && kb.Help().Key == "esc" {
			reordered := append([]key.Binding{kb}, slices.Delete(slices.Clone(bindings), i, i+1)...)
			line, _ = packHelpLine(h, reordered, width)
			break
		}
	}
	return line
}

// packHelpLine packs bindings in order into width and reports whether an
// esc binding is in the result (true when there is none to keep).
func packHelpLine(h *help.Model, bindings []key.Binding, width int) (string, bool) {
	hasEsc := slices.ContainsFunc(bindings, func(kb key.Binding) bool { return kb.Enabled() && kb.Help().Key == "esc" })
	if width <= 0 {
		return "", !hasEsc
	}
	sep := h.Styles.ShortSeparator.Inline(true).Render(h.ShortSeparator)
	ellipsis := h.Styles.Ellipsis.Inline(true).Render(cmp.Or(h.Ellipsis, "…"))

	var segs []string
	var keys []string
	total := 0
	for _, kb := range bindings {
		if !kb.Enabled() {
			continue
		}
		seg := ""
		if len(segs) > 0 {
			seg = sep
		}
		seg += h.Styles.ShortKey.Inline(true).Render(keyhint.Label(kb.Help().Key)) + " " +
			h.Styles.ShortDesc.Inline(true).Render(kb.Help().Desc)
		w := lipgloss.Width(seg)
		if total+w > width {
			// End with an ellipsis, dropping earlier hints until it fits, but
			// never drop esc for it: the way out matters more than the marker.
			for {
				tail := ellipsis
				if len(segs) > 0 {
					tail = " " + ellipsis
				}
				if total+lipgloss.Width(tail) <= width {
					segs = append(segs, tail)
					break
				}
				if len(segs) == 0 || keys[len(keys)-1] == "esc" {
					break
				}
				total -= lipgloss.Width(segs[len(segs)-1])
				segs, keys = segs[:len(segs)-1], keys[:len(keys)-1]
			}
			break
		}
		total += w
		segs = append(segs, seg)
		keys = append(keys, kb.Help().Key)
	}
	return strings.Join(segs, ""), !hasEsc || slices.Contains(keys, "esc")
}
