package model

import (
	"image"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
)

type chromeTarget uint8

const (
	chromeNone chromeTarget = iota
	chromeTodos
	chromeQueue
	chromePillsToggle
	chromeDetails
	chromeInitializeYes
	chromeInitializeNo
	chromeTargetCount
)

// chromeMouse keeps painted geometry, not a second rendering for hit tests.
type chromeMouse struct {
	bounds  [chromeTargetCount]uv.Rectangle
	hovered chromeTarget
	// pressed is the Initialize button a held left press began on. Buttons
	// act when released over the button they were pressed on.
	pressed chromeTarget
}

// clearChromeMouseGeometry must run when layout changes, before the next draw.
func (m *UI) clearChromeMouseGeometry() {
	m.chromeMouse = chromeMouse{}
}

func (m *UI) chromeTargetAt(x, y int) chromeTarget {
	first, last := chromeTodos, chromeDetails
	switch {
	case m.state == uiInitialize:
		first, last = chromeInitializeYes, chromeInitializeNo
	case m.state != uiChat || !m.hasSession():
		return chromeNone
	}
	position := image.Pt(x, y)
	for target := first; target <= last; target++ {
		if target != chromeDetails && m.detailsCover(x, y) {
			continue
		}
		if position.In(m.chromeMouse.bounds[target]) {
			return target
		}
	}
	return chromeNone
}

// hoverChromeMouse never changes focus or opens a panel. Its result reports
// transitions only, allowing Update to preserve cached frames on other motion.
func (m *UI) hoverChromeMouse(x, y int) bool {
	state := &m.chromeMouse
	target := m.chromeTargetAt(x, y)
	if state.hovered == target {
		return false
	}
	state.hovered = target
	return true
}

// clickChromeMouse consumes only left clicks on painted controls. Route this
// before chat/editor selection, but after overlay and scrollbar handling.
func (m *UI) clickChromeMouse(msg tea.MouseClickMsg) (bool, tea.Cmd) {
	if msg.Button != tea.MouseLeft {
		return false, nil
	}
	target := m.chromeTargetAt(msg.X, msg.Y)
	switch target {
	case chromeTodos, chromeQueue:
		var cmd tea.Cmd
		if !m.pillsExpanded {
			cmd = m.togglePillsExpanded()
		}
		if target == chromeTodos {
			return true, tea.Batch(cmd, m.switchPillSection(-1))
		}
		return true, tea.Batch(cmd, m.switchPillSection(1))
	case chromePillsToggle:
		return true, m.togglePillsExpanded()
	case chromeDetails:
		if m.isCompact {
			m.detailsOpen = !m.detailsOpen
			m.updateLayoutAndSize()
			return true, nil
		}
	case chromeInitializeYes, chromeInitializeNo:
		m.chromeMouse.pressed = target
		return true, nil
	}
	return false, nil
}

// releaseChromeMouse acts on the Initialize button a press was released
// over, when that is the button the press began on.
func (m *UI) releaseChromeMouse(msg tea.MouseReleaseMsg) (bool, tea.Cmd) {
	pressed := m.chromeMouse.pressed
	m.chromeMouse.pressed = chromeNone
	if pressed == chromeNone || m.chromeTargetAt(msg.X, msg.Y) != pressed {
		return false, nil
	}
	if pressed == chromeInitializeYes {
		return true, m.initializeProject()
	}
	return true, m.skipInitializeProject()
}
