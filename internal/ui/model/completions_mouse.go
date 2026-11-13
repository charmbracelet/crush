package model

import (
	"image"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/completions"
)

// handleCompletionSelection shares insertion and close semantics between
// keyboard and pointer acceptance.
func (m *UI) handleCompletionSelection(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case completions.SelectionMsg[completions.FileCompletionValue]:
		cmd := m.insertFileCompletion(msg.Value.Path)
		if !msg.KeepOpen {
			m.closeCompletions()
		}
		return cmd
	case completions.SelectionMsg[completions.ResourceCompletionValue]:
		cmd := m.insertMCPResourceCompletion(msg.Value)
		if !msg.KeepOpen {
			m.closeCompletions()
		}
		return cmd
	case completions.ClosedMsg:
		m.closeCompletions()
	}
	return nil
}

// handleCompletionMouse uses the popup's painted bounds before underlying
// controls, while retaining an already captured scrollbar gesture.
func (m *UI) handleCompletionMouse(msg tea.Msg) (bool, tea.Cmd) {
	if m.activeInline != nil || !m.completionsOpen || m.completions == nil || m.completionsArea.Empty() ||
		m.chat.scrollbarMouse.Dragging() || m.sidebarScrollbarMouse.Dragging() {
		return false, nil
	}
	switch msg := msg.(type) {
	case tea.MouseClickMsg:
		if !image.Pt(msg.X, msg.Y).In(m.completionsArea) {
			return false, nil
		}
		selected, accepted := m.completions.HandleClick(msg.Button, msg.X-m.completionsArea.Min.X, msg.Y-m.completionsArea.Min.Y)
		if accepted {
			m.lastActivation = activatedBy(msg)
		}
		return true, m.handleCompletionSelection(selected)
	case tea.MouseMotionMsg:
		if msg.Button != tea.MouseNone || m.chat.mouseDown || m.textareaMouseSelecting {
			if m.completions.HideHover() {
				m.invalidateFrames()
			}
			return false, nil
		}
		if m.completions.HandleHover(msg.X-m.completionsArea.Min.X, msg.Y-m.completionsArea.Min.Y) {
			m.invalidateFrames()
		}
		return image.Pt(msg.X, msg.Y).In(m.completionsArea), nil
	case common.CoalescedWheelMsg:
		position := image.Pt(msg.Mouse.X, msg.Mouse.Y)
		if !position.In(m.completionsArea) {
			return false, nil
		}
		m.completions.HandleWheel(int(msg.DeltaY))
		return true, nil
	}
	return false, nil
}
