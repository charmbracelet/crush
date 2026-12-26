package agent

import (
	"context"
	"iter"
	"log/slog"
	"sync"
	"time"

	"charm.land/fantasy/v2"
	"github.com/charmbracelet/crush/internal/agent/hyper"
)

// hyperCreditsModel wraps a Hyper model so that every request also refreshes
// the remaining hypercredit balance from the /v1/credits endpoint. Hyper
// completions no longer carry the balance, so it has to be fetched separately.
// Refreshes run in the background so they never add latency to a turn, and
// only one runs at a time: refreshes requested while one is in flight are
// coalesced into a single follow-up fetch, so the balance still reflects every
// request that finished meanwhile.
type hyperCreditsModel struct {
	next   fantasy.Model
	apiKey func() string
	fetch  func(context.Context, string) (*int, error)

	mu       sync.Mutex
	inflight bool
	pending  bool
}

// newHyperCreditsModel wraps m so every request refreshes the hypercredit
// balance once it finishes. apiKey resolves the Hyper API key at fetch time. A
// nil model or resolver returns m unchanged.
func newHyperCreditsModel(m fantasy.Model, apiKey func() string) fantasy.Model {
	if m == nil || apiKey == nil {
		return m
	}
	return &hyperCreditsModel{
		next:   m,
		apiKey: apiKey,
		fetch:  hyper.FetchCredits,
	}
}

func (m *hyperCreditsModel) Unwrap() fantasy.Model { return m.next }

// Stream implements [fantasy.Model]. The balance changes only once the
// request has been served, so the refresh waits for the iteration to end.
func (m *hyperCreditsModel) Stream(ctx context.Context, req *fantasy.Request) iter.Seq2[fantasy.Event, error] {
	return func(yield func(fantasy.Event, error) bool) {
		defer m.refreshBalance()
		for ev, err := range m.next.Stream(ctx, req) {
			if !yield(ev, err) {
				return
			}
		}
	}
}

// refreshBalance starts a background fetch of the hypercredit balance, or
// marks one pending when a fetch is already running.
func (m *hyperCreditsModel) refreshBalance() {
	m.mu.Lock()
	if m.inflight {
		m.pending = true
		m.mu.Unlock()
		return
	}
	m.inflight = true
	m.mu.Unlock()

	go m.fetchBalance()
}

// fetchBalance fetches the balance on a detached context so a cancelled
// or finished run still lands its final refresh. Fetch failures are
// logged and otherwise ignored: a stale balance beats no balance.
func (m *hyperCreditsModel) fetchBalance() {
	if apiKey := m.apiKey(); apiKey != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if _, err := m.fetch(ctx, apiKey); err != nil {
			slog.Warn("Failed to fetch Hyper credits", "error", err)
		}
		cancel()
	}

	m.mu.Lock()
	m.inflight = false
	pending := m.pending
	m.pending = false
	m.mu.Unlock()

	if pending {
		m.refreshBalance()
	}
}
