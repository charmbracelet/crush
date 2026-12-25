package message

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sync"
	"time"
	"unsafe"

	"github.com/charmbracelet/crush/internal/db"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/google/uuid"
)

// defaultUpdateDebounce is the default debounce window for [Service.Update].
// Streaming deltas that arrive within the window are coalesced into a
// single SQL write and a single pubsub event. Terminal updates
// (finish/error/cancel/tool-call structural changes) bypass the
// debounce and flush synchronously. A delta that arrives a full window
// after the last write, such as a message's first, is written at once, so
// the first token on screen does not wait out the window.
const defaultUpdateDebounce = 33 * time.Millisecond

type CreateMessageParams struct {
	Role             MessageRole
	Parts            []ContentPart
	Model            string
	ModelName        string
	Provider         string
	IsSummaryMessage bool
}

// Service is the public interface to the message store.
//
// [Service.Update] is eventually consistent: it accepts new state into
// an in-memory buffer and writes it to SQLite plus publishes a
// [pubsub.UpdatedEvent] on the next debounce tick (default
// [defaultUpdateDebounce]) or on the next terminal-state update,
// whichever comes first. Terminal-state updates — those that finish
// the message, add or finish a tool call, or end a reasoning section —
// flush synchronously before [Service.Update] returns.
//
// Callers that need stronger ordering (e.g. tests, shutdown,
// session-switch reads) must use [Service.Flush] or [Service.FlushAll]
// before reading via [Service.Get] / [Service.List]. Without an
// explicit flush, a read can race the debounce timer and miss the
// most recent in-memory state.
type Service interface {
	pubsub.Subscriber[Message]
	Create(ctx context.Context, sessionID string, params CreateMessageParams) (Message, error)
	Update(ctx context.Context, message Message) error
	Get(ctx context.Context, id string) (Message, error)
	List(ctx context.Context, sessionID string) ([]Message, error)
	// ListFromSummary returns the messages at or after summaryMessageID,
	// which is all a compacted session still sends.
	ListFromSummary(ctx context.Context, sessionID, summaryMessageID string) ([]Message, error)
	ListUserMessages(ctx context.Context, sessionID string) ([]Message, error)
	ListAllUserMessages(ctx context.Context) ([]Message, error)
	GetLastAssistantMessage(ctx context.Context, sessionID string) (Message, error)
	Delete(ctx context.Context, id string) error
	DeleteSessionMessages(ctx context.Context, sessionID string) error

	// Flush synchronously drains any pending debounced state for the
	// given message ID, performs the SQL write, and publishes the
	// resulting [pubsub.UpdatedEvent]. Idempotent; cheap no-op if no
	// updates are pending. Use this before any read that must observe
	// the latest [Service.Update].
	Flush(ctx context.Context, id string) error

	// FlushAll synchronously drains pending debounced state for every
	// message known to the service. Intended for shutdown and
	// session-switch paths.
	FlushAll(ctx context.Context) error
}

// pendingState holds the in-memory coalescing buffer for a single
// message ID. All fields except where noted are guarded by
// service.mu. flushDone serializes concurrent flushers for the same
// ID so SQL writes and their publications never reorder.
type pendingState struct {
	// latest is the most recent [Message] passed to [Service.Update]
	// that has not yet been flushed.
	latest Message

	// dirty is true when latest contains state that has not been
	// written to SQL and published since the last successful flush.
	dirty bool

	// flushDone is non-nil while a goroutine writes and publishes this
	// ID, and is closed when it finishes. New updates are still
	// accepted (and re-mark dirty) but other flushers must wait for it
	// or back off.
	flushDone chan struct{}

	// deleters counts the Delete calls in progress for this message.
	deleters int

	// deleted is true once a Delete has removed the row.
	deleted bool

	// timer is the active debounce timer, or nil if no flush is
	// scheduled. Stopped and reset when a terminal update preempts
	// the debounce window.
	timer *time.Timer

	// baseline is the projection of the snapshot most recently
	// written to SQL that terminal-state detection needs. Used as the
	// baseline for [shouldFlushNow].
	baseline flushBaseline

	// hasFlushed is false until the first successful write for this
	// ID; until then baseline is the zero value and must not be
	// treated as a real prior state.
	hasFlushed bool

	// lastWriteAt is when the last write for this ID started, whether or
	// not it succeeded, or zero before the first.
	lastWriteAt time.Time
}

// deleteState is how far [Service.Delete] has got with a message.
// Updates that arrive once it has begun are never written or
// published.
type deleteState uint8

const (
	// notDeleted is a live message.
	notDeleted deleteState = iota
	// deleting holds updates in latest while any Delete runs, so a
	// failed delete can still write and publish them.
	deleting
	// deleted drops updates. The entry stays as a tombstone: an update
	// that arrived after Delete returned would otherwise create a fresh
	// entry and publish a message that no longer exists.
	deleted
)

// deletion is how far Delete has got with this message.
func (p *pendingState) deletion() deleteState {
	switch {
	case p.deleted:
		return deleted
	case p.deleters > 0:
		return deleting
	default:
		return notDeleted
	}
}

// endFlush marks the flush in progress as finished and wakes the
// callers waiting for it.
func (p *pendingState) endFlush() {
	close(p.flushDone)
	p.flushDone = nil
}

// flushBaseline is the compact projection of a flushed [Message] that
// [shouldFlushNow] compares against. Pending state is only dropped
// once its message finishes, so an abandoned stream keeps it for as
// long as the process lives. It retains this instead of the whole
// Message so such a stream does not pin its parts — reasoning text,
// tool inputs, tool results — on the heap forever.
type flushBaseline struct {
	toolCallsFinished   []bool
	reasoningFinishedAt int64
}

// newFlushBaseline projects the fields [shouldFlushNow] reads out of a
// flushed message.
func newFlushBaseline(m *Message) flushBaseline {
	calls := m.ToolCalls()
	finished := make([]bool, len(calls))
	for i, c := range calls {
		finished[i] = c.Finished
	}
	return flushBaseline{
		toolCallsFinished:   finished,
		reasoningFinishedAt: m.ReasoningContent().FinishedAt,
	}
}

type service struct {
	*pubsub.Broker[Message]
	q        db.Querier
	debounce time.Duration
	now      func() time.Time

	mu      sync.Mutex
	pending map[string]*pendingState
}

// ServiceOption configures a [Service] at construction.
type ServiceOption func(*service)

// WithDebounce overrides the debounce window for [Service.Update]. A
// zero or negative value disables debouncing entirely (every update
// flushes synchronously). Intended primarily for tests.
func WithDebounce(d time.Duration) ServiceOption {
	return func(s *service) {
		s.debounce = d
	}
}

// CoalesceKey lets a newer UpdatedEvent snapshot replace an undelivered
// older one for the same message, bounding what a slow subscriber holds.
func CoalesceKey(ev pubsub.Event[Message]) string {
	if ev.Type != pubsub.UpdatedEvent {
		return ""
	}
	return ev.Payload.ID
}

func NewService(q db.Querier, opts ...ServiceOption) Service {
	s := &service{
		Broker:   pubsub.NewCoalescingBroker(CoalesceKey),
		q:        q,
		debounce: defaultUpdateDebounce,
		now:      time.Now,
		pending:  make(map[string]*pendingState),
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

func (s *service) Delete(ctx context.Context, id string) error {
	message, err := s.Get(ctx, id)
	if err != nil {
		return err
	}

	// Mark the message even when nothing is pending yet, so an update
	// that starts now is held instead of written.
	s.mu.Lock()
	p := s.pendingFor(id)
	// Another Delete already removed the row after this one read it.
	if p.deleted {
		s.mu.Unlock()
		return nil
	}
	p.deleters++
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
	// Marking stops new flushes from starting, so waiting for the one
	// in progress is enough.
	done := p.flushDone
	s.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			s.resumePendingAfterFailedDelete(id)
			return ctx.Err()
		}
	}

	if err := s.q.DeleteMessage(ctx, message.ID); err != nil {
		s.resumePendingAfterFailedDelete(id)
		return err
	}

	s.mu.Lock()
	p.deleters--
	p.deleted = true
	p.latest = Message{}
	p.dirty = false
	s.mu.Unlock()
	// Clone the message before publishing to avoid race conditions with
	// concurrent modifications to the Parts slice.
	s.Publish(pubsub.DeletedEvent, message.Clone())
	return nil
}

func (s *service) resumePendingAfterFailedDelete(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.pending[id]
	p.deleters--
	// Another Delete still running or already done keeps holding
	// updates.
	if p.deletion() != notDeleted {
		return
	}
	// Flush as a sync caller: no later update may come along to pick up
	// the held state.
	if p.dirty {
		p.timer = time.AfterFunc(s.debounce, func() {
			_ = s.flushOne(context.Background(), id, true)
		})
	}
}

// pendingFor returns id's pending state, creating it on first use.
// flushOne drops a finished message's entry, but a deleted message's
// entry stays so a late update can't bring it back. The caller holds
// s.mu.
func (s *service) pendingFor(id string) *pendingState {
	p, ok := s.pending[id]
	if !ok {
		p = &pendingState{}
		s.pending[id] = p
	}
	return p
}

func (s *service) Create(ctx context.Context, sessionID string, params CreateMessageParams) (Message, error) {
	if params.Role != Assistant {
		params.Parts = append(params.Parts, Finish{
			Reason: "stop",
		})
	}
	partsJSON, err := marshalParts(params.Parts)
	if err != nil {
		return Message{}, err
	}
	isSummary := int64(0)
	if params.IsSummaryMessage {
		isSummary = 1
	}
	dbMessage, err := s.q.CreateMessage(ctx, db.CreateMessageParams{
		ID:               uuid.New().String(),
		SessionID:        sessionID,
		Role:             string(params.Role),
		Parts:            string(partsJSON),
		Model:            sql.NullString{String: string(params.Model), Valid: true},
		ModelName:        sql.NullString{String: params.ModelName, Valid: params.ModelName != ""},
		Provider:         sql.NullString{String: params.Provider, Valid: params.Provider != ""},
		IsSummaryMessage: isSummary,
	})
	if err != nil {
		return Message{}, err
	}
	message, err := s.fromDBItem(dbMessage)
	if err != nil {
		return Message{}, err
	}
	// Clone the message before publishing to avoid race conditions with
	// concurrent modifications to the Parts slice.
	s.Publish(pubsub.CreatedEvent, message.Clone())
	return message, nil
}

func (s *service) DeleteSessionMessages(ctx context.Context, sessionID string) error {
	messages, err := s.List(ctx, sessionID)
	if err != nil {
		return err
	}
	for _, message := range messages {
		if message.SessionID == sessionID {
			err = s.Delete(ctx, message.ID)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// Update accepts a new state for a message and either flushes
// synchronously (terminal updates, debounce <= 0) or buffers it until
// the next debounce tick. See [Service] for the contract.
func (s *service) Update(ctx context.Context, msg Message) error {
	cloned := msg.Clone()

	s.mu.Lock()
	p := s.pendingFor(msg.ID)
	if p.deleted {
		s.mu.Unlock()
		return nil
	}
	p.latest = cloned
	p.dirty = true
	// While Delete runs, hold the update so a failed delete can still
	// write it.
	if p.deletion() == deleting {
		s.mu.Unlock()
		return nil
	}

	// Zero or negative debounce: flush every update synchronously. This
	// preserves the pre-coalescing behaviour for tests and any caller
	// that explicitly opted out via [WithDebounce].
	if s.debounce <= 0 {
		s.mu.Unlock()
		return s.flushOne(ctx, msg.ID, true)
	}

	var prev *flushBaseline
	if p.hasFlushed {
		prev = &p.baseline
	}
	terminal := shouldFlushNow(prev, &cloned)

	if terminal {
		if p.timer != nil {
			p.timer.Stop()
			p.timer = nil
		}
		s.mu.Unlock()
		return s.flushOne(ctx, msg.ID, true)
	}

	// Debounce: schedule a single flush per pending state. If a flush
	// is already running we let it finish; it writes or schedules the
	// trailing dirty bit, unless its write fails.
	if p.timer == nil && p.flushDone == nil {
		s.scheduleFlush(p, msg.ID)
	}
	s.mu.Unlock()
	return nil
}

// flushDelay returns what is left of the debounce window when sinceLast
// has passed since the last write.
func (s *service) flushDelay(sinceLast time.Duration) time.Duration {
	return min(s.debounce, max(0, s.debounce-sinceLast))
}

// scheduleFlush arms p's debounce timer to fire a window after the last
// write, which is right away when that is long past. The caller holds s.mu
// and has checked that p.timer is nil, or the old timer would leak.
func (s *service) scheduleFlush(p *pendingState, id string) {
	p.timer = time.AfterFunc(s.flushDelay(s.now().Sub(p.lastWriteAt)), func() {
		// Detached from caller ctx so a cancelled stream context
		// does not strand the buffered write.
		_ = s.flushOne(context.Background(), id, false)
	})
}

// Flush implements [Service.Flush].
func (s *service) Flush(ctx context.Context, id string) error {
	return s.flushOne(ctx, id, true)
}

// FlushAll implements [Service.FlushAll]. It snapshots every ID with
// outstanding work — either dirty buffered state or a flush already in
// flight — then drains each one. Picking up in-flight IDs ensures
// FlushAll cannot return while a timer-fired write is still mid-SQL,
// which is what shutdown and session-switch callers rely on.
func (s *service) FlushAll(ctx context.Context) error {
	s.mu.Lock()
	ids := make([]string, 0, len(s.pending))
	for id, p := range s.pending {
		if p.dirty || p.flushDone != nil {
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()
	var firstErr error
	for _, id := range ids {
		if err := s.flushOne(ctx, id, true); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// flushOne drains a single message ID. When syncCaller is true the
// caller is willing to wait through a concurrent in-flight flush so
// that, on return, the flushed state equals latest at the moment of
// return.
// When false (timer-fired path) we bail if another flusher is already
// running; that flusher will pick up the trailing dirty bit.
//
// Order matters: a sync caller must wait for any in-flight flush to
// drain even when the buffer is currently clean — that in-flight
// write has not yet updated the SQL row, so returning early would
// violate the contract that on success the flushed state reflects the
// most recent state.
func (s *service) flushOne(ctx context.Context, id string, syncCaller bool) error {
	for {
		s.mu.Lock()
		p, ok := s.pending[id]
		if !ok {
			s.mu.Unlock()
			return nil
		}
		// Wait for a write in progress before anything else, so a sync
		// caller never returns while one is still running, even for a
		// message being deleted.
		if done := p.flushDone; done != nil {
			s.mu.Unlock()
			if !syncCaller {
				return nil
			}
			select {
			case <-done:
			case <-ctx.Done():
				return ctx.Err()
			}
			continue
		}
		if p.deletion() != notDeleted {
			s.mu.Unlock()
			return nil
		}
		if !p.dirty {
			s.mu.Unlock()
			return nil
		}

		if p.timer != nil {
			p.timer.Stop()
			p.timer = nil
		}
		snap := p.latest
		// Decide whether this snapshot represents a terminal event
		// against the prior baseline. We must do this before resetting
		// dirty and start the flush because shouldFlushNow looks at p.baseline
		// (which is what was on disk before this write).
		var prev *flushBaseline
		if p.hasFlushed {
			prev = &p.baseline
		}
		isTerminal := shouldFlushNow(prev, &snap)
		p.flushDone = make(chan struct{})
		p.lastWriteAt = s.now()
		p.dirty = false
		s.mu.Unlock()

		err := s.write(ctx, snap)

		s.mu.Lock()
		if p.deletion() != notDeleted {
			// Delete suppresses this write's publication. Preserve it so a
			// failed delete can publish the latest state during rollback.
			p.dirty = true
			p.endFlush()
			s.mu.Unlock()
			return err
		}
		if err == nil {
			p.baseline = newFlushBaseline(&snap)
			p.hasFlushed = true
		} else {
			// Restore dirty so the next caller retries.
			p.dirty = true
			p.endFlush()
			s.mu.Unlock()
			return err
		}
		s.mu.Unlock()

		// Keep this message's flush serialized through publication, not just
		// through its SQL write. Otherwise a newer flush can publish before
		// this snapshot and subscribers can regress to stale state.
		if isTerminal {
			s.PublishMustDeliver(ctx, pubsub.UpdatedEvent, snap)
		} else {
			s.Publish(pubsub.UpdatedEvent, snap)
		}

		s.mu.Lock()
		p.endFlush()
		// If a delta arrived during the SQL write or publication and we are a
		// sync caller, the user expects that delta to land too.
		wasDirty := p.dirty
		if !wasDirty {
			// Nothing left to write, so drop the snapshot. An entry
			// for an unfinished message can outlive its stream;
			// holding latest here would pin that message's parts
			// until the entry is removed.
			p.latest = Message{}

			// A finished message needs no baseline: any later update
			// for it is terminal and flushes synchronously against a
			// fresh entry. Drop the entry so the map does not grow
			// with every message ever streamed. Keep it while a
			// Delete runs, because the Delete marks this entry and
			// rolls back through it.
			if p.timer == nil && snap.IsFinished() && p.deletion() == notDeleted {
				delete(s.pending, id)
			}
		}
		// A delta that arrived during the SQL write or publication could
		// not arm its own timer, so schedule one for it here. A sync
		// caller writes it itself below, and a running Delete holds it.
		if wasDirty && !syncCaller && p.timer == nil && p.deletion() == notDeleted {
			s.scheduleFlush(p, id)
		}
		s.mu.Unlock()

		if wasDirty && syncCaller {
			continue
		}
		return nil
	}
}

// write performs the unguarded SQL write + UpdatedAt stamp. Caller
// owns publishing.
func (s *service) write(ctx context.Context, msg Message) error {
	parts, err := marshalParts(msg.Parts)
	if err != nil {
		return err
	}
	finishedAt := sql.NullInt64{}
	if f := msg.FinishPart(); f != nil {
		finishedAt.Int64 = f.Time
		finishedAt.Valid = true
	}
	if err := s.q.UpdateMessage(ctx, db.UpdateMessageParams{
		ID:                      msg.ID,
		Parts:                   string(parts),
		ModelName:               sql.NullString{String: msg.ModelName, Valid: msg.ModelName != ""},
		PrismModelID:            sql.NullString{String: msg.PrismModelID, Valid: msg.PrismModelID != ""},
		PrismModelName:          sql.NullString{String: msg.PrismModelName, Valid: msg.PrismModelName != ""},
		PrismModelEffortID:      sql.NullString{String: msg.PrismModelEffortID, Valid: msg.PrismModelEffortID != ""},
		PrismModelEffortName:    sql.NullString{String: msg.PrismModelEffortName, Valid: msg.PrismModelEffortName != ""},
		PrismHypercreditSavings: nullableFloat(msg.PrismHypercreditSavings),
		PrismDollarSavings:      nullableFloat(msg.PrismDollarSavings),
		RouterName:              sql.NullString{String: msg.RouterName, Valid: msg.RouterName != ""},
		RouteName:               sql.NullString{String: msg.RouteName, Valid: msg.RouteName != ""},
		FinishedAt:              finishedAt,
	}); err != nil {
		return err
	}
	return nil
}

func nullableFloat(v *float64) sql.NullFloat64 {
	if v == nil {
		return sql.NullFloat64{}
	}
	return sql.NullFloat64{Float64: *v, Valid: true}
}

func floatPtr(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	value := v.Float64
	return &value
}

// shouldFlushNow returns true when next represents a structural
// change that must not be silently coalesced: the message just
// finished, the tool-call set grew, a tool call transitioned to
// finished, or reasoning just finished. prev is the last-flushed
// snapshot (or nil if no write has landed yet).
func shouldFlushNow(prev *flushBaseline, next *Message) bool {
	if next.IsFinished() {
		return true
	}

	var prevCalls []bool
	var prevReasoningFinishedAt int64
	if prev != nil {
		prevCalls = prev.toolCallsFinished
		prevReasoningFinishedAt = prev.reasoningFinishedAt
	}
	nextCalls := next.ToolCalls()
	if len(nextCalls) != len(prevCalls) {
		return true
	}
	for i := range nextCalls {
		// Bounds-safe: lengths are equal here.
		if nextCalls[i].Finished != prevCalls[i] {
			return true
		}
		// A tool call's input only matters once it has landed (Finished
		// flips true). Earlier deltas to Input are debounced with the
		// rest of the streaming state.
	}
	if next.ReasoningContent().FinishedAt > 0 && prevReasoningFinishedAt == 0 {
		return true
	}
	return false
}

func (s *service) Get(ctx context.Context, id string) (Message, error) {
	dbMessage, err := s.q.GetMessage(ctx, id)
	if err != nil {
		return Message{}, err
	}
	return s.fromDBItem(dbMessage)
}

func (s *service) List(ctx context.Context, sessionID string) ([]Message, error) {
	dbMessages, err := s.q.ListMessagesBySession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	messages := make([]Message, len(dbMessages))
	for i, dbMessage := range dbMessages {
		messages[i], err = s.fromDBItem(dbMessage)
		if err != nil {
			return nil, err
		}
	}
	return messages, nil
}

func (s *service) ListFromSummary(ctx context.Context, sessionID, summaryMessageID string) ([]Message, error) {
	if summaryMessageID == "" {
		return s.List(ctx, sessionID)
	}
	dbMessages, err := s.q.ListMessagesBySessionFromSummary(ctx, db.ListMessagesBySessionFromSummaryParams{
		SessionID: sessionID,
		ID:        summaryMessageID,
	})
	if err != nil {
		return nil, err
	}
	// No rows means the summary message is gone; fall back to the whole
	// session rather than sending nothing.
	if len(dbMessages) == 0 {
		return s.List(ctx, sessionID)
	}
	messages := make([]Message, len(dbMessages))
	for i, dbMessage := range dbMessages {
		messages[i], err = s.fromDBItem(dbMessage)
		if err != nil {
			return nil, err
		}
	}
	return messages, nil
}

func (s *service) ListUserMessages(ctx context.Context, sessionID string) ([]Message, error) {
	dbMessages, err := s.q.ListUserMessagesBySession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	messages := make([]Message, len(dbMessages))
	for i, dbMessage := range dbMessages {
		messages[i], err = s.fromDBItem(dbMessage)
		if err != nil {
			return nil, err
		}
	}
	return messages, nil
}

func (s *service) ListAllUserMessages(ctx context.Context) ([]Message, error) {
	dbMessages, err := s.q.ListAllUserMessages(ctx)
	if err != nil {
		return nil, err
	}
	messages := make([]Message, len(dbMessages))
	for i, dbMessage := range dbMessages {
		messages[i], err = s.fromDBItem(dbMessage)
		if err != nil {
			return nil, err
		}
	}
	return messages, nil
}

func (s *service) GetLastAssistantMessage(ctx context.Context, sessionID string) (Message, error) {
	dbMessage, err := s.q.GetLastAssistantMessageBySession(ctx, sessionID)
	if err != nil {
		return Message{}, err
	}
	return s.fromDBItem(dbMessage)
}

// stringBytes aliases s; safe only because nothing writes through it.
func stringBytes(s string) []byte {
	return unsafe.Slice(unsafe.StringData(s), len(s))
}

func (s *service) fromDBItem(item db.Message) (Message, error) {
	parts, err := unmarshalParts(stringBytes(item.Parts))
	if err != nil {
		return Message{}, err
	}
	return Message{
		ID:                      item.ID,
		SessionID:               item.SessionID,
		Role:                    MessageRole(item.Role),
		Parts:                   parts,
		Model:                   item.Model.String,
		ModelName:               item.ModelName.String,
		Provider:                item.Provider.String,
		CreatedAt:               item.CreatedAt,
		UpdatedAt:               item.UpdatedAt,
		IsSummaryMessage:        item.IsSummaryMessage != 0,
		PrismModelID:            item.PrismModelID.String,
		PrismModelName:          item.PrismModelName.String,
		PrismModelEffortID:      item.PrismModelEffortID.String,
		PrismModelEffortName:    item.PrismModelEffortName.String,
		PrismHypercreditSavings: floatPtr(item.PrismHypercreditSavings),
		PrismDollarSavings:      floatPtr(item.PrismDollarSavings),
		RouterName:              item.RouterName.String,
		RouteName:               item.RouteName.String,
	}, nil
}

type partType string

const (
	reasoningType      partType = "reasoning"
	textType           partType = "text"
	imageURLType       partType = "image_url"
	binaryType         partType = "binary"
	toolCallType       partType = "tool_call"
	toolResultType     partType = "tool_result"
	finishType         partType = "finish"
	shellCommandType   partType = "shell_command"
	subAgentReportType partType = "sub_agent_report"
	cardType           partType = "card"
)

type partWrapper struct {
	Type partType    `json:"type"`
	Data ContentPart `json:"data"`
}

func marshalParts(parts []ContentPart) ([]byte, error) {
	wrappedParts := make([]partWrapper, len(parts))

	for i, part := range parts {
		var typ partType

		switch part.(type) {
		case ReasoningContent:
			typ = reasoningType
		case TextContent:
			typ = textType
		case ImageURLContent:
			typ = imageURLType
		case BinaryContent:
			typ = binaryType
		case ToolCall:
			typ = toolCallType
		case ToolResult:
			typ = toolResultType
		case Finish:
			typ = finishType
		case ShellCommand:
			typ = shellCommandType
		case SubAgentReport:
			typ = subAgentReportType
		case Card:
			typ = cardType
		default:
			return nil, fmt.Errorf("unknown part type: %T", part)
		}

		wrappedParts[i] = partWrapper{
			Type: typ,
			Data: part,
		}
	}
	return json.Marshal(wrappedParts)
}

// rawPartWrapper is [partWrapper] for decoding: the payload stays encoded
// until the type tag says what to decode it into.
type rawPartWrapper struct {
	Type partType `json:"type"`
	Data rawPart  `json:"data"`
}

// rawPart aliases the decoder input; safe only because nothing writes
// through it.
type rawPart []byte

func (r *rawPart) UnmarshalJSON(data []byte) error {
	*r = data
	return nil
}

func unmarshalParts(data []byte) ([]ContentPart, error) {
	// One pass gets every type tag and its still-encoded payload. Splitting
	// into []json.RawMessage first would walk the same bytes twice.
	var wrapped []rawPartWrapper
	if err := json.Unmarshal(data, &wrapped); err != nil {
		return nil, err
	}

	parts := make([]ContentPart, 0, len(wrapped))
	for _, w := range wrapped {
		part, err := unmarshalPart(w.Type, w.Data)
		if err != nil {
			return nil, err
		}
		parts = append(parts, part)
	}

	return parts, nil
}

// unmarshalPart decodes a single part's payload according to its type tag.
func unmarshalPart(typ partType, data rawPart) (ContentPart, error) {
	switch typ {
	case reasoningType:
		return decodePart[ReasoningContent](data)
	case textType:
		return decodePart[TextContent](data)
	case imageURLType:
		return decodePart[ImageURLContent](data)
	case binaryType:
		return decodePart[BinaryContent](data)
	case toolCallType:
		return decodePart[ToolCall](data)
	case toolResultType:
		return decodePart[ToolResult](data)
	case finishType:
		return decodePart[Finish](data)
	case shellCommandType:
		return decodePart[ShellCommand](data)
	case subAgentReportType:
		return decodePart[SubAgentReport](data)
	case cardType:
		return decodePart[Card](data)
	default:
		return nil, fmt.Errorf("unknown part type: %s", typ)
	}
}

func decodePart[T ContentPart](data rawPart) (ContentPart, error) {
	var part T
	if err := json.Unmarshal(data, &part); err != nil {
		return nil, err
	}
	return part, nil
}
