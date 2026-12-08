package model

import (
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/anim"
)

// animTickMsg is one frame of the shared animation clock. gen is the clock
// generation the tick was armed for.
type animTickMsg struct{ gen uint64 }

// animClockLostAfter is how long an armed clock may go without its tick
// arriving before ensure assumes the command was lost and arms a new one.
// Generous enough that a slow frame never trips it.
const animClockLostAfter = 2 * time.Second

// animClock drives every spinner in the UI, in the transcript or the chrome.
// There is at most one tick outstanding: a tick carrying an older generation
// belongs to a superseded clock and is ignored, so a delayed tick can never
// run alongside its replacement. The zero value is a stopped, unfrozen clock.
type animClock struct {
	// frozen keeps ghost spinners still: a reloaded session whose agent is
	// idle may hold an assistant message that never got a Finish part.
	frozen bool

	// reduceMotion is the user's preference: it outranks every unfreeze
	// below, so no spinner or transition ever arms a tick once set.
	reduceMotion bool

	running bool
	gen     uint64
	// frames counts accepted ticks. Renderers that do not advance on
	// their own read it so every spinner shows the same frame.
	frames  uint64
	armedAt time.Time
	// now is an injectable clock for tests (nil == real time).
	now func() time.Time
}

// ensure arms the clock if no tick is outstanding and wanted reports
// something to animate. wanted is only consulted when a tick could be armed,
// so the per-update cost of an already running clock stays constant. It is
// the only place a tick is armed.
func (c *animClock) ensure(wanted func() bool) tea.Cmd {
	if c.frozen || c.reduceMotion {
		c.running = false
		return nil
	}
	if c.running && c.clock().Sub(c.armedAt) < animClockLostAfter {
		return nil
	}
	if !wanted() {
		c.running = false
		return nil
	}
	c.running = true
	c.armedAt = c.clock()
	c.gen++
	gen := c.gen
	return tea.Tick(anim.FrameInterval(), func(time.Time) tea.Msg {
		return animTickMsg{gen: gen}
	})
}

// accept consumes a tick, reporting whether it belongs to the live clock.
// Either way the tick is spent, so the clock stays stopped until ensure.
func (c *animClock) accept(msg animTickMsg) bool {
	if msg.gen != c.gen {
		return false
	}
	c.running = false
	c.frames++
	return true
}

// frame returns the shared animation frame. It advances once per accepted
// tick, so a renderer that reads it moves in lockstep with every Anim the
// clock drives instead of following the wall clock.
func (c *animClock) frame() int {
	return int(c.frames)
}

func (c *animClock) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}
