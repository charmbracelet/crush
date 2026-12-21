package model

import (
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
)

// inputFilterInterval targets roughly one filtered sample per 60 Hz frame.
// This keeps continuous mouse input responsive while bounding how many
// terminal escape samples can queue ahead of later key presses.
const inputFilterInterval = 16 * time.Millisecond

// Filter coalesces high-frequency terminal mouse input before it reaches the
// Bubble Tea update loop. It is safe for use with tea.WithFilter.
type Filter struct {
	now  func() time.Time
	send func(tea.Msg)

	lastMotion time.Time
	lastWheel  time.Time
	wheelDX    float64
	wheelDY    float64

	// The latest samples the throttle held back, which a flush delivers
	// once the interval is over so that the pointer's last position and
	// the last turns of the wheel are never lost.
	motion                  tea.MouseMotionMsg
	wheel                   tea.Mouse
	motionHeld              bool
	motionFlush, wheelFlush bool
}

// flushMsg asks the filter for the samples it held back from a stream.
type flushMsg struct{ wheel bool }

// heldMotionMsg carries a press or release together with the motion the
// filter held back just before it. Update handles the motion first, so a
// gesture starts and ends where the pointer was and no stale motion
// trails behind it.
type heldMotionMsg struct {
	motion tea.MouseMotionMsg
	then   tea.Msg
}

// SetSend gives the filter the way to deliver the samples it held back,
// normally the running program's Send. Without it, held-back wheel turns
// wait for the next sample and held-back motion is dropped.
func (f *Filter) SetSend(send func(tea.Msg)) {
	f.send = send
}

// NewFilter returns a Bubble Tea input filter that coalesces high-frequency
// terminal mouse input before it reaches the update queue.
func NewFilter() *Filter {
	return &Filter{now: time.Now}
}

// Filter is passed to tea.WithFilter and runs before Bubble Tea dispatches a
// message to the model. Returning nil drops noisy samples at the input
// boundary, which is early enough to keep later key presses from waiting
// behind a mouse flood in the update queue.
func (f *Filter) Filter(_ tea.Model, msg tea.Msg) tea.Msg {
	switch typed := msg.(type) {
	case tea.MouseWheelMsg:
		mouse := typed.Mouse()
		dx, dy := wheelDeltas(mouse)
		if oppositeSign(f.wheelDX, dx) {
			f.wheelDX = 0
		}
		if oppositeSign(f.wheelDY, dy) {
			f.wheelDY = 0
		}
		f.wheelDX += dx
		f.wheelDY += dy
		if !f.allow(&f.lastWheel) {
			f.wheel = mouse
			f.flushLater(&f.wheelFlush, f.lastWheel, flushMsg{wheel: true})
			return nil
		}
		return f.takeWheel(mouse)

	case tea.MouseMotionMsg:
		if !f.allow(&f.lastMotion) {
			f.motion, f.motionHeld = typed, true
			f.flushLater(&f.motionFlush, f.lastMotion, flushMsg{})
			return nil
		}
		f.motionHeld = false
		return msg

	case tea.MouseClickMsg, tea.MouseReleaseMsg:
		if !f.motionHeld {
			return msg
		}
		f.motionHeld = false
		f.lastMotion = f.clock()
		return heldMotionMsg{motion: f.motion, then: msg}

	case flushMsg:
		if typed.wheel {
			f.wheelFlush = false
			if f.wheelDX == 0 && f.wheelDY == 0 {
				return nil
			}
			f.lastWheel = f.clock()
			return f.takeWheel(f.wheel)
		}
		f.motionFlush = false
		if !f.motionHeld {
			return nil
		}
		f.motionHeld = false
		f.lastMotion = f.clock()
		return f.motion
	}

	return msg
}

// takeWheel returns the wheel turns gathered so far as one message.
func (f *Filter) takeWheel(mouse tea.Mouse) tea.Msg {
	aggregated := common.CoalescedWheelMsg{
		Mouse:  mouse,
		DeltaX: f.wheelDX,
		DeltaY: f.wheelDY,
	}
	f.wheelDX = 0
	f.wheelDY = 0
	return aggregated
}

// flushLater sends msg back through the filter when the interval that
// began at last is over, unless a flush of the stream is already on its
// way.
func (f *Filter) flushLater(pending *bool, last time.Time, msg flushMsg) {
	if f.send == nil || *pending {
		return
	}
	*pending = true
	send := f.send
	time.AfterFunc(inputFilterInterval-f.clock().Sub(last), func() { send(msg) })
}

func (f *Filter) clock() time.Time {
	if f.now == nil {
		return time.Now()
	}
	return f.now()
}

// allow reports whether enough time has elapsed for the next sample in one
// coalescing stream. Each stream owns a separate last timestamp so wheel and
// motion events can be throttled independently.
func (f *Filter) allow(last *time.Time) bool {
	at := f.clock()
	if !last.IsZero() && at.Sub(*last) < inputFilterInterval {
		return false
	}
	*last = at
	return true
}

// wheelDeltas converts Bubble Tea's wheel button direction into signed scroll
// deltas. Bubble Tea represents wheel movement as button presses, so we
// synthesize a unit delta for each sample and let Filter aggregate the units
// when events are coalesced.
func wheelDeltas(mouse tea.Mouse) (float64, float64) {
	switch mouse.Button {
	case tea.MouseWheelUp:
		return 0, -1
	case tea.MouseWheelDown:
		return 0, 1
	case tea.MouseWheelLeft:
		return -1, 0
	case tea.MouseWheelRight:
		return 1, 0
	default:
		return 0, 0
	}
}

func oppositeSign(a, b float64) bool {
	return (a < 0 && b > 0) || (a > 0 && b < 0)
}
