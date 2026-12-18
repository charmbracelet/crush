package model

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/stretchr/testify/require"
)

func newTestFilter(t *testing.T) (*Filter, *time.Time) {
	t.Helper()
	now := time.Now()
	f := &Filter{now: func() time.Time { return now }}
	return f, &now
}

func wheelUp() tea.MouseWheelMsg {
	return tea.MouseWheelMsg(tea.Mouse{Button: tea.MouseWheelUp})
}

func wheelDown() tea.MouseWheelMsg {
	return tea.MouseWheelMsg(tea.Mouse{Button: tea.MouseWheelDown})
}

func TestFilter_SingleEventPassthrough(t *testing.T) {
	t.Parallel()
	f, _ := newTestFilter(t)

	result := f.Filter(nil, wheelDown())
	msg, ok := result.(common.CoalescedWheelMsg)
	require.True(t, ok, "expected CoalescedWheelMsg")
	require.Equal(t, float64(0), msg.DeltaX)
	require.Equal(t, float64(1), msg.DeltaY)
}

func TestFilter_CoalescesSameDirection(t *testing.T) {
	t.Parallel()
	f, now := newTestFilter(t)

	// First event passes through.
	result := f.Filter(nil, wheelDown())
	require.IsType(t, common.CoalescedWheelMsg{}, result)

	// Second event within window gets dropped.
	*now = now.Add(5 * time.Millisecond)
	result = f.Filter(nil, wheelDown())
	require.Nil(t, result)

	// Third event within window gets dropped.
	*now = now.Add(5 * time.Millisecond)
	result = f.Filter(nil, wheelDown())
	require.Nil(t, result)

	// After window expires, accumulated delta is emitted.
	*now = now.Add(20 * time.Millisecond)
	result = f.Filter(nil, wheelDown())
	msg, ok := result.(common.CoalescedWheelMsg)
	require.True(t, ok, "expected CoalescedWheelMsg after window")
	require.Equal(t, float64(3), msg.DeltaY, "should accumulate 3 down events")
}

func TestFilter_DirectionChangeWithinWindowAccumulatesNewDirection(t *testing.T) {
	t.Parallel()
	f, now := newTestFilter(t)

	// Scroll down (passes through immediately).
	f.Filter(nil, wheelDown())

	// Immediately scroll up (within window). Accumulates but suppressed.
	*now = now.Add(5 * time.Millisecond)
	result := f.Filter(nil, wheelUp())
	require.Nil(t, result, "within time window, should be suppressed")

	// After window, the up delta includes the suppressed event plus this one.
	*now = now.Add(20 * time.Millisecond)
	result = f.Filter(nil, wheelUp())
	msg, ok := result.(common.CoalescedWheelMsg)
	require.True(t, ok)
	require.Equal(t, float64(-2), msg.DeltaY, "should have 2 accumulated up events")
}

func TestFilter_DirectionChangeDropsStaleAccumulator(t *testing.T) {
	t.Parallel()
	f, now := newTestFilter(t)

	// Scroll up
	f.Filter(nil, wheelUp())

	// Scroll up again
	*now = now.Add(5 * time.Millisecond)
	result := f.Filter(nil, wheelUp())
	require.Nil(t, result)

	// Scroll down (accumulation should reset)
	*now = now.Add(5 * time.Millisecond)
	result = f.Filter(nil, wheelDown())
	require.Nil(t, result)

	// And scroll down again
	*now = now.Add(20 * time.Millisecond)
	result = f.Filter(nil, wheelDown())
	msg, ok := result.(common.CoalescedWheelMsg)
	require.True(t, ok)
	require.Equal(t, float64(2), msg.DeltaY, "should drop stale opposite-direction events")
}

func TestFilter_WindowExpiryEmitsAccumulated(t *testing.T) {
	t.Parallel()
	f, now := newTestFilter(t)

	// First event passes through immediately.
	result := f.Filter(nil, wheelUp())
	require.IsType(t, common.CoalescedWheelMsg{}, result)

	// Two more events within window get accumulated.
	*now = now.Add(5 * time.Millisecond)
	f.Filter(nil, wheelUp())
	*now = now.Add(5 * time.Millisecond)
	f.Filter(nil, wheelUp())

	// Wait for window to expire.
	*now = now.Add(20 * time.Millisecond)

	// Next event triggers emission of accumulated delta (2 suppressed + 1 new).
	result = f.Filter(nil, wheelUp())
	msg, ok := result.(common.CoalescedWheelMsg)
	require.True(t, ok)
	require.Equal(t, float64(-3), msg.DeltaY, "should include accumulated events plus triggering event")
}

func TestFilter_MotionThrottledIndependently(t *testing.T) {
	t.Parallel()
	f, now := newTestFilter(t)

	motion := tea.MouseMotionMsg(tea.Mouse{X: 1, Y: 1})

	// First motion passes.
	result := f.Filter(nil, motion)
	require.NotNil(t, result)

	// Motion within window is dropped.
	*now = now.Add(5 * time.Millisecond)
	result = f.Filter(nil, motion)
	require.Nil(t, result)

	// Wheel event is not affected by motion throttle.
	*now = now.Add(5 * time.Millisecond)
	result = f.Filter(nil, wheelDown())
	require.NotNil(t, result, "wheel should not be throttled by motion")
}

func TestFilter_NonMouseMessagesPassThrough(t *testing.T) {
	t.Parallel()
	f, _ := newTestFilter(t)

	type customMsg struct{}
	msg := customMsg{}
	result := f.Filter(nil, msg)
	require.Equal(t, msg, result, "non-mouse messages should pass through unchanged")
}

// flushed waits for the flush the filter sends back to itself.
func flushed(t *testing.T, flushes <-chan tea.Msg) tea.Msg {
	t.Helper()
	select {
	case msg := <-flushes:
		return msg
	case <-time.After(5 * time.Second):
		t.Fatal("the filter never flushed what it held back")
		return nil
	}
}

func TestFilter_DeliversTrailingMotion(t *testing.T) {
	t.Parallel()
	f, now := newTestFilter(t)
	flushes := make(chan tea.Msg, 4)
	f.SetSend(func(msg tea.Msg) { flushes <- msg })

	first := tea.MouseMotionMsg(tea.Mouse{X: 1, Y: 1})
	require.Equal(t, first, f.Filter(nil, first))
	*now = now.Add(5 * time.Millisecond)
	require.Nil(t, f.Filter(nil, tea.MouseMotionMsg(tea.Mouse{X: 2, Y: 1})))
	last := tea.MouseMotionMsg(tea.Mouse{X: 3, Y: 1})
	require.Nil(t, f.Filter(nil, last))

	flush := flushed(t, flushes)
	*now = now.Add(inputFilterInterval)
	require.Equal(t, last, f.Filter(nil, flush), "the pointer's last position arrives")
	require.Nil(t, f.Filter(nil, flush), "a held-back sample arrives once")
	require.Empty(t, flushes, "one flush is sent for a run of held-back samples")
}

func TestFilter_PressAndReleaseBringHeldMotion(t *testing.T) {
	t.Parallel()
	for _, msg := range []tea.Msg{
		tea.MouseClickMsg(tea.Mouse{X: 3, Y: 1, Button: tea.MouseLeft}),
		tea.MouseReleaseMsg(tea.Mouse{X: 3, Y: 1, Button: tea.MouseLeft}),
	} {
		f, now := newTestFilter(t)
		flushes := make(chan tea.Msg, 4)
		f.SetSend(func(msg tea.Msg) { flushes <- msg })

		require.NotNil(t, f.Filter(nil, tea.MouseMotionMsg(tea.Mouse{X: 1, Y: 1, Button: tea.MouseLeft})))
		*now = now.Add(5 * time.Millisecond)
		held := tea.MouseMotionMsg(tea.Mouse{X: 3, Y: 1, Button: tea.MouseLeft})
		require.Nil(t, f.Filter(nil, held))

		require.Equal(t, heldMotionMsg{motion: held, then: msg}, f.Filter(nil, msg),
			"the held motion comes along, ahead of the %T", msg)
		*now = now.Add(inputFilterInterval)
		require.Nil(t, f.Filter(nil, flushed(t, flushes)), "nothing arrives after the %T", msg)
		require.Equal(t, msg, f.Filter(nil, msg), "with nothing held, the %T passes alone", msg)
	}
}

func TestFilter_FlushYieldsToNewerMotion(t *testing.T) {
	t.Parallel()
	f, now := newTestFilter(t)
	flushes := make(chan tea.Msg, 4)
	f.SetSend(func(msg tea.Msg) { flushes <- msg })

	require.NotNil(t, f.Filter(nil, tea.MouseMotionMsg(tea.Mouse{X: 1})))
	*now = now.Add(5 * time.Millisecond)
	require.Nil(t, f.Filter(nil, tea.MouseMotionMsg(tea.Mouse{X: 2})))
	*now = now.Add(inputFilterInterval)
	require.NotNil(t, f.Filter(nil, tea.MouseMotionMsg(tea.Mouse{X: 3})))
	require.Nil(t, f.Filter(nil, flushed(t, flushes)), "a newer sample went through after the held one")
}

func TestFilter_DeliversTrailingWheel(t *testing.T) {
	t.Parallel()
	f, now := newTestFilter(t)
	flushes := make(chan tea.Msg, 4)
	f.SetSend(func(msg tea.Msg) { flushes <- msg })

	require.NotNil(t, f.Filter(nil, wheelDown()))
	*now = now.Add(5 * time.Millisecond)
	require.Nil(t, f.Filter(nil, wheelDown()))
	require.Nil(t, f.Filter(nil, wheelDown()))

	flush := flushed(t, flushes)
	*now = now.Add(inputFilterInterval)
	msg, ok := f.Filter(nil, flush).(common.CoalescedWheelMsg)
	require.True(t, ok, "the held-back turns arrive without another turn of the wheel")
	require.Equal(t, float64(2), msg.DeltaY)
	require.Nil(t, f.Filter(nil, flush), "the turns arrive once")
}
