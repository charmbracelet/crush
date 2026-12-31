package model

import (
	"time"

	tea "charm.land/bubbletea/v2"
)

// memReleaseDelay is how long the chat must stay on one session before the
// memory the previous one held is returned, so flicking through sessions
// pays for one release rather than one per switch.
const memReleaseDelay = time.Second

// memReleaseMsg asks for the freed memory to be returned to the OS. seq
// matches the switch that scheduled it, so a later switch supersedes it.
type memReleaseMsg struct{ seq uint64 }

// scheduleMemRelease returns freed memory to the OS once the chat settles
// after its items were replaced. The Go runtime keeps freed heap mapped
// for reuse, so without this a long session left behind stays in RSS.
func (m *UI) scheduleMemRelease() tea.Cmd {
	m.memReleaseSeq++
	seq := m.memReleaseSeq
	return tea.Tick(memReleaseDelay, func(time.Time) tea.Msg {
		return memReleaseMsg{seq: seq}
	})
}

// releaseMemory runs the release off the update loop: it forces a full
// collection, which would hitch the UI if it ran in Update.
func (m *UI) releaseMemory(msg memReleaseMsg) tea.Cmd {
	if msg.seq != m.memReleaseSeq {
		return nil
	}
	release := m.freeOSMemory
	return func() tea.Msg {
		release()
		return nil
	}
}
