package model

import (
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/common"
)

func (m *Chat) scrollbarAvailable() bool {
	return !m.resizing && (m.scrollbarMode == config.ScrollbarAlways || m.scrollbarMode == config.ScrollbarDefault) &&
		m.list.Overflows(m.list.Height())
}

func (m *Chat) scrollbarShown() bool {
	return (m.scrollbarMode == config.ScrollbarAlways || m.scrollbarVisible) && m.scrollbarAvailable()
}

type scrollbarGeometryKey struct {
	offsetIdx    int
	offsetLine   int
	itemsVersion uint64
	width        int
	height       int
}

func (m *Chat) scrollbarGeometryKeyNow() scrollbarGeometryKey {
	offsetIdx, offsetLine := m.list.ScrollPosition()
	return scrollbarGeometryKey{
		offsetIdx:    offsetIdx,
		offsetLine:   offsetLine,
		itemsVersion: m.list.ItemsVersion(),
		width:        m.list.Width(),
		height:       m.list.Height(),
	}
}

func (m *Chat) scrollbarGeometry() common.ScrollbarGeometry {
	if !m.scrollbarShown() {
		m.scrollbarGeometryCache = common.ScrollbarGeometry{}
		m.scrollbarGeometryKey = scrollbarGeometryKey{}
		return common.ScrollbarGeometry{}
	}
	height := m.list.Height() - 1
	m.scrollbarGeometryCache = common.NewScrollbarGeometry(height, m.list.TotalHeight()-1, height, m.list.Offset())
	m.scrollbarGeometryKey = m.scrollbarGeometryKeyNow()
	return m.scrollbarGeometryCache
}

func (m *Chat) scrollbarHoverGeometry() common.ScrollbarGeometry {
	if !m.scrollbarShown() {
		return common.ScrollbarGeometry{}
	}
	if m.scrollbarGeometryCache.Height == 0 || m.scrollbarGeometryKey != m.scrollbarGeometryKeyNow() {
		return m.scrollbarGeometry()
	}
	return m.scrollbarGeometryCache
}

func (m *Chat) clearScrollbarInteraction() {
	if m.scrollbarMouse.Hovered() != common.ScrollbarNone || m.scrollbarMouse.Dragging() {
		m.scrollbarHideSeq++
	}
	m.scrollbarMouse.Reset()
	m.setScrollbarNearby(false)
}

func (m *Chat) setScrollbarNearby(nearby bool) {
	if m.scrollbarNearby == nearby {
		return
	}
	m.scrollbarNearby = nearby
	m.scrollbarHideSeq++
	if nearby {
		m.showScrollbar()
	}
}

func (m *UI) handleScrollbarMouse(msg tea.MouseMsg) bool {
	mouse := msg.Mouse()
	if m.detailsCover(mouse.X, mouse.Y) && !m.scrollbarDragging() {
		// The details overlay hides the scrollbar beneath it, so the pointer
		// can neither reveal nor grab it there. A drag keeps its capture.
		m.chat.clearScrollbarInteraction()
		return false
	}
	if m.chat.scrollbarMouse.Dragging() {
		m.clearSidebarScrollbarInteraction()
		return m.handleChatScrollbar(msg)
	}
	if m.sidebarScrollbarMouse.Dragging() {
		m.chat.clearScrollbarInteraction()
		return m.handleSidebarScrollbar(msg)
	}
	sidebarHandled := m.handleSidebarScrollbar(msg)
	chatHandled := m.handleChatScrollbar(msg)
	return sidebarHandled || chatHandled
}

// scrollbarDragging reports whether a scrollbar drag holds the pointer.
func (m *UI) scrollbarDragging() bool {
	return m.chat.scrollbarMouse.Dragging() || m.sidebarScrollbarMouse.Dragging() ||
		m.sessions.scrollbar.Dragging()
}

// handleChatScrollbar routes scrollbar gestures before text selection.
// Dragging retains capture outside the conversation until the left release.
func (m *UI) handleChatScrollbar(msg tea.MouseMsg) bool {
	if m.state != uiChat {
		return false
	}
	c := m.chat
	mouse := msg.Mouse()
	switch msg.(type) {
	case tea.MouseMotionMsg, tea.MouseReleaseMsg:
		// Three columns give a hidden scrollbar a discoverable target without
		// letting selection drags reveal it accidentally.
		viewport := m.layout.main
		viewport.Max.Y = viewport.Min.Y + c.Height() - 1
		nearby := !c.mouseDown && !m.textareaMouseSelecting && c.scrollbarAvailable() && c.scrollbarMouse.Nearby(mouse, viewport)
		c.setScrollbarNearby(nearby)
	}
	if (c.mouseDown || m.textareaMouseSelecting) && !c.scrollbarMouse.Dragging() {
		c.scrollbarMouse.Reset()
		return false
	}
	hovered := c.scrollbarMouse.Hovered()
	var geometry common.ScrollbarGeometry
	if c.scrollbarMouse.Reaches(mouse.X, m.layout.main.Max.X-1) {
		if _, motion := msg.(tea.MouseMotionMsg); motion && !c.scrollbarMouse.Dragging() {
			geometry = c.scrollbarHoverGeometry()
		} else {
			geometry = c.scrollbarGeometry()
		}
	}
	offset, scroll, handled := c.scrollbarMouse.HandleMouse(msg, geometry, m.layout.main.Max.X-1, m.layout.main.Min.Y)
	if c.scrollbarMouse.Hovered() != hovered {
		// Leaving hover starts a fresh timeout, not an earlier scroll's timeout.
		c.scrollbarHideSeq++
	}
	if scroll {
		m.applyChatScroll(offset - c.Offset())
	}
	if _, click := msg.(tea.MouseClickMsg); click && handled && mouse.Button == tea.MouseLeft {
		c.pendingClickID++
	}
	if _, release := msg.(tea.MouseReleaseMsg); release && handled {
		c.showScrollbar()
	}
	return handled
}
