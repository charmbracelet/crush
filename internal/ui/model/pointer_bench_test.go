package model

import (
	"testing"

	tea "charm.land/bubbletea/v2"
)

// BenchmarkPointerMotion is the pointer moving over the chat with no
// button down, over nothing that reacts to it: what every motion report
// costs once the terminal reports all motion.
func BenchmarkPointerMotion(b *testing.B) {
	u := newFrameTestUI(b)
	u.View()
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		u.Update(tea.MouseMotionMsg{X: 5 + i%20, Y: 3 + i%10})
		u.View()
	}
}
