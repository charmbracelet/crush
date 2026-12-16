package model

import (
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/list"
)

// resizeSettleDuration is how long after the last resize event the chat
// waits before it starts warming the message cache it skipped mid-drag.
const resizeSettleDuration = 120 * time.Millisecond

// warmBudget is how long one warming step renders before yielding.
const warmBudget = 4 * time.Millisecond

// chatWarmMsg drives one incremental cache-warming step. After a resize the
// first one is delayed until the resize settles; the rest fire immediately,
// one per batch, so warming spreads across frames instead of blocking.
type chatWarmMsg struct {
	seq int // the warm it belongs to; a later resize or load supersedes it
}

// chatWarmCmd schedules the next warming step after delay (zero fires as
// soon as the runtime delivers it).
func chatWarmCmd(seq int, delay time.Duration) tea.Cmd {
	if delay <= 0 {
		return func() tea.Msg { return chatWarmMsg{seq: seq} }
	}
	return tea.Tick(delay, func(_ time.Time) tea.Msg {
		return chatWarmMsg{seq: seq}
	})
}

// heightWarmer renders a list's items into its height cache a step at a
// time after a resize or a session load. Until it is done the chat skips
// the O(N) total-height scan, and with it the scrollbar, so a drag only
// reflows the visible items and a fresh transcript never renders whole on
// one frame.
type heightWarmer struct {
	list *list.List
	// warming is set from the start of a warm until every height is cached.
	warming bool
	// warmSeq identifies the current warm, so steps of a superseded one
	// are dropped.
	warmSeq int
	// warmNext is the next item to warm.
	warmNext int
	// now times warming steps against warmBudget.
	now func() time.Time
}

// beginWarm starts a warm from the first item and returns the command
// that takes its first step after delay.
func (w *heightWarmer) beginWarm(delay time.Duration) tea.Cmd {
	w.warming = true
	w.warmSeq++
	w.warmNext = 0
	return chatWarmCmd(w.warmSeq, delay)
}

// step renders items into the height cache for up to warmBudget and
// returns a command to continue warming plus whether warming finished. On
// completion the suppression is cleared so the next draw recomputes the
// (now instant) total height and scrollbar. A step of a superseded warm is
// a no-op returning (nil, false).
func (w *heightWarmer) step(seq int) (cmd tea.Cmd, done bool) {
	if seq != w.warmSeq {
		return nil, false
	}
	start := w.now()
	w.warmNext = w.list.Prewarm(w.warmNext, func() bool {
		return w.now().Sub(start) >= warmBudget
	})
	if w.warmNext >= w.list.Len() {
		w.warming = false
		return nil, true
	}
	return chatWarmCmd(seq, 0), false
}
