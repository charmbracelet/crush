package model

import (
	"testing"

	tea "charm.land/bubbletea/v2"
)

// BenchmarkPointerMotion is the pointer moving over the chat with no
// button down: what every motion report costs once the terminal reports
// all motion. Along a message it lights nothing new; across messages it
// lights each in turn, drawing a frame for each, as the pointer passing over
// messages stores no frames.
func BenchmarkPointerMotion(b *testing.B) {
	for _, bench := range []struct {
		name string
		rows int
	}{{"along", 1}, {"across", 10}} {
		b.Run(bench.name, func(b *testing.B) {
			u := newFrameTestUI(b)
			u.View()
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				u.Update(tea.MouseMotionMsg{X: 5 + i%20, Y: 3 + i%bench.rows})
				u.View()
			}
		})
	}
}
