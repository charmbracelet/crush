package model

// spinnerOwner names a place a working spinner can appear. Several can be on
// screen at once -- the assistant in the transcript, the subagent rows in the
// sidebar, the ensō on the home screen -- but DESIGN.md's one-spinner rule
// says only one of them may move at a time, so they are ranked here.
type spinnerOwner int

const (
	// spinnerNone is the idle rank: nothing is animating.
	spinnerNone spinnerOwner = iota
	// spinnerHome is the ensō arc and busy line on the home screen.
	spinnerHome
	// spinnerSubAgents is the running marker on each sidebar subagent row.
	spinnerSubAgents
	// spinnerTranscript is the assistant and tool spinners in the chat.
	spinnerTranscript
)

// activeSpinner returns the highest-ranked owner that wants to animate right
// now. The transcript wins over the chrome because it is the primary focus;
// the subagent rows win over the home ensō because they carry live work.
func (m *UI) activeSpinner() spinnerOwner {
	switch {
	case m.chat.hasVisibleAnimation():
		return spinnerTranscript
	case m.subAgentsRunning > 0:
		return spinnerSubAgents
	case m.homeAnimating():
		return spinnerHome
	}
	return spinnerNone
}

// spinnerAllowed reports whether owner may animate. Only the highest-ranked
// active owner moves; everything below it holds a static glyph so the screen
// never shows two spinners turning at once. Reduced motion suppresses them
// all.
func (m *UI) spinnerAllowed(owner spinnerOwner) bool {
	if m.reduceMotion {
		return false
	}
	return owner >= m.activeSpinner()
}
