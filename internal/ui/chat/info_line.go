package chat

import (
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
)

// infoLineItem is a line of metadata below a message. It never changes.
type infoLineItem struct {
	*list.Versioned
	*cachedMessageItem

	id      string
	sty     *styles.Styles
	content func(width int) string
}

func newInfoLineItem(sty *styles.Styles, id string, content func(width int) string) *infoLineItem {
	return &infoLineItem{
		Versioned:         list.NewVersioned(),
		cachedMessageItem: &cachedMessageItem{},
		id:                id,
		sty:               sty,
		content:           content,
	}
}

// ID implements [MessageItem].
func (l *infoLineItem) ID() string { return l.id }

// Finished implements [list.Item].
func (l *infoLineItem) Finished() bool { return true }

// RawRender implements [list.RawRenderable].
func (l *infoLineItem) RawRender(width int) string {
	innerWidth := max(0, width-MessageLeftPaddingTotal)
	content, _, ok := l.getCachedRender(innerWidth)
	if !ok {
		content = l.content(innerWidth)
		l.setCachedRender(content, innerWidth, lipgloss.Height(content))
	}
	return content
}

// Render implements [list.Item].
func (l *infoLineItem) Render(width int) string {
	if cached, ok := l.getCachedPrefixedRender(width, 0); ok {
		return cached
	}
	out := prefixLines(l.RawRender(width), l.sty.Messages.SectionHeader.Render())
	l.setCachedPrefixedRender(out, width, 0)
	return out
}
