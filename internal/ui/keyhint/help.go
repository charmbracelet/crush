package keyhint

import (
	"cmp"
	"slices"
	"strings"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/lipgloss/v2"
)

// HelpView renders km's short or full help within width, or nothing when no
// hint fits.
func HelpView(h *help.Model, km help.KeyMap, width int) string {
	if !h.ShowAll {
		return ShortHelpLine(h, km.ShortHelp(), width)
	}
	// Width 0 is unlimited: columns are dropped here, as bubbles overflows
	// when its ellipsis does not fit.
	full := *h
	full.SetWidth(0)
	groups := Wrap(km).FullHelp()
	tail := ""
	for n := len(groups); n > 0; n-- {
		view := full.FullHelpView(groups[:n])
		if view == "" {
			break
		}
		view = lipgloss.JoinHorizontal(lipgloss.Top, view, tail)
		if lipgloss.Width(view) <= width {
			return view
		}
		tail = " " + h.Styles.Ellipsis.Inline(true).Render(cmp.Or(h.Ellipsis, "…"))
	}
	return ""
}

// ShortHelpLine packs enabled bindings into width, ending in an ellipsis
// when some are dropped. It is empty when no hint fits.
func ShortHelpLine(h *help.Model, bindings []key.Binding, width int) string {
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
		seg += h.Styles.ShortKey.Inline(true).Render(Label(kb.Help().Key)) + " " +
			h.Styles.ShortDesc.Inline(true).Render(kb.Help().Desc)
		w := lipgloss.Width(seg)
		if total+w > width {
			// End with an ellipsis, dropping earlier hints until it fits, but
			// never drop esc for it: the way out matters more than the marker.
			tail := " " + ellipsis
			for len(segs) > 0 {
				if total+lipgloss.Width(tail) <= width {
					segs = append(segs, tail)
					break
				}
				if keys[len(keys)-1] == "esc" {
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
