package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy/v2"
	"charm.land/fantasy/v2/api/messages"

	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/hooks"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
)

// summarizeBuffer returns how many free tokens left in a context window of
// contextWindow tokens trigger auto-summarization when the user configured
// percent as how much of the window may fill first.
func summarizeBuffer(contextWindow int64, percent int) int64 {
	return contextWindow * int64(100-percent) / 100
}

// Summarize compacts the session on the user's request with model, which
// must be the model opts were built for, and adopts the checkpoint it writes.
// It returns ErrCompactionBlocked when a PreCompact hook blocks it, and nil
// when the user cancels it.
func (a *sessionAgent) Summarize(ctx context.Context, sessionID string, model Model, instructions string, opts ProviderOptions, onAuthRefresh func(context.Context, *fantasy.Error) error) error {
	_, err := a.summarizeManually(ctx, model, sessionID, instructions, opts, onAuthRefresh, true)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

// SummarizePreview writes a checkpoint without adopting it. The session keeps
// its full history until ConfirmSummarize, so a preview the user rejects or
// abandons costs the request that wrote it and nothing else. It returns an
// error whenever there is no checkpoint to show, also when it was canceled.
func (a *sessionAgent) SummarizePreview(ctx context.Context, sessionID string, model Model, instructions string, opts ProviderOptions, onAuthRefresh func(context.Context, *fantasy.Error) error) (compaction.Preview, error) {
	preview, err := a.summarizeManually(ctx, model, sessionID, instructions, opts, onAuthRefresh, false)
	if preview.CheckpointID == "" {
		if errors.Is(err, context.Canceled) {
			err = ErrPreviewCanceled
		}
		return compaction.Preview{}, cmp.Or(err, ErrNothingToCompact)
	}
	// A turn queued meanwhile has run by now, and a new turn drops the preview.
	if staged, _ := a.pendingPreviews.Get(sessionID); staged != preview.CheckpointID {
		return compaction.Preview{}, ErrPreviewDropped
	}
	return preview, nil
}

// summarizeManually compacts an idle session.
func (a *sessionAgent) summarizeManually(ctx context.Context, model Model, sessionID, instructions string, opts ProviderOptions, onAuthRefresh func(context.Context, *fantasy.Error) error, commit bool) (preview compaction.Preview, err error) {
	err = a.whileIdle(ctx, sessionID, func(ctx context.Context) error {
		preview, err = a.runSummarize(ctx, model, sessionID, compactTriggerManual, instructions, opts, onAuthRefresh, commit)
		return err
	})
	return preview, err
}

// withoutAnthropicThinking returns opts with thinking off when the Messages
// API serves the request; other APIs keep their reasoning settings.
// With its signed thinking stripped, a region cut inside a tool loop would end
// on an assistant turn that thinking requires to open with a thinking block.
func withoutAnthropicThinking(opts ProviderOptions) ProviderOptions {
	if opts.API == messages.API {
		opts.Reasoning = nil
	}
	return opts
}

// isSignedThinking reports whether r is reasoning bound to the request it was
// written under: Messages or Gemini reasoning, or Claude's as returned by a
// gateway, whose producers are "<gateway>/anthropic-<version>:<model>".
func isSignedThinking(r *fantasy.Reasoning) bool {
	api, _, _ := strings.Cut(r.Producer, ":")
	return r.From("messages", "") || r.From("generatecontent", "") ||
		strings.Contains(api, "/anthropic-")
}

// isFailedFinish reports whether a stop reason fantasy has no category for
// says the response broke off, as opposed to a provider's own name for a
// normal stop. A stream that broke off before finishing is reported
// separately, so an unnamed stop is not a failure.
func isFailedFinish(raw string) bool {
	raw = strings.ToLower(raw)
	switch raw {
	case "insufficient_system_resource", "incomplete", "language", "other", "cancelled":
		return true
	}
	return slices.ContainsFunc([]string{"error", "fail", "malformed", "abort"}, func(s string) bool {
		return strings.Contains(raw, s)
	})
}

// runSummarize compacts the session with largeModel, which must be the model
// opts were built for. Unless commit is set, the checkpoint is written but the
// session does not adopt it. The caller holds the session's lease; canceling
// ctx leaves no checkpoint behind and returns context.Canceled.
func (a *sessionAgent) runSummarize(ctx context.Context, largeModel Model, sessionID, trigger, instructions string, opts ProviderOptions, onAuthRefresh func(context.Context, *fantasy.Error) error, commit bool) (_ compaction.Preview, retErr error) {
	systemPromptPrefix := largeModel.SystemPromptPrefix

	a.discardPendingPreview(ctx, sessionID)

	currentSession, err := a.sessions.Get(ctx, sessionID)
	if err != nil {
		return compaction.Preview{}, fmt.Errorf("failed to get session: %w", err)
	}
	msgs, err := a.getSessionMessages(ctx, currentSession)
	if err != nil {
		return compaction.Preview{}, err
	}
	if len(msgs) == 0 {
		// Nothing to summarize.
		return compaction.Preview{}, nil
	}

	pre := a.hooks.Run(ctx, hooks.Event{Name: hooks.EventPreCompact, SessionID: sessionID, Trigger: trigger})
	if err := ctx.Err(); err != nil {
		return compaction.Preview{}, err
	}
	if pre.Blocked() {
		return compaction.Preview{}, fmt.Errorf("%w: %s", ErrCompactionBlocked, pre.Reason)
	}

	// Merge the checkpoint already in context instead of summarizing it a
	// second time, and measure the cut against the live transcript ahead of
	// it.
	previousCheckpoint, body := splitCheckpoint(msgs)

	// Plan against what the model actually sees. Pruning has already trimmed
	// stale tool output from every request, so sizing a tail from the unpruned
	// transcript would budget for a session nobody receives. Indices are
	// unaffected: pruning rewrites messages, it never removes them. The whole
	// session is pruned, checkpoint included, as a turn prunes it, so both
	// agree on whether the window is full enough to prune at all.
	contextWindow := int64(largeModel.CatwalkCfg.ContextWindow)
	sessionView, _ := compaction.Prune(msgs, a.prunePolicy(contextWindow))
	view := sessionView[len(msgs)-len(body):]

	// The system prompt and tool definitions occupy the window without
	// appearing in any message, so a tail sized against the raw window is
	// sized against space that is not there.
	overhead := compaction.Overhead(
		currentSession.PromptTokens,
		compaction.Tokens(previousCheckpoint)+compaction.EstimateAll(view),
		contextWindow,
	)
	usable := compaction.UsableWindow(contextWindow, overhead)
	if usable != contextWindow {
		slog.Debug("Sizing the checkpoint from the usable window",
			"session_id", sessionID,
			"context_window", contextWindow,
			"estimated_overhead", overhead,
			"usable_window", usable,
		)
	}
	cut := compaction.Plan(view, a.compactionPolicy(usable))
	region := body
	if cut.Found {
		// Keep the recent turns verbatim. The next model sees them as written
		// instead of as somebody else's description of them, and this request
		// stops re-sending a tail it is about to discard anyway.
		region = body[:cut.Index]
	}
	if len(region) == 0 {
		return compaction.Preview{}, nil
	}
	// The transcript keeps every word the region had, whatever the model is
	// shown below: the checkpoint sends the model there for what pruning hid.
	fullRegion := region
	// A checkpoint wants the full text, because this is the last moment it is
	// in hand. But a region larger than the request can carry is truncated by
	// some servers rather than rejected, which would write a checkpoint that
	// never saw most of what it replaced; when it cannot fit, summarize what
	// the model was actually shown.
	if limit := compaction.RegionLimit(usable); limit > 0 &&
		compaction.EstimateAll(region) > limit {
		slog.Debug("Summarizing the pruned view because the full region will not fit",
			"session_id", sessionID,
			"region_tokens", compaction.EstimateAll(region),
			"limit", limit,
		)
		region = view[:len(region)]
	}

	aiMsgs, _ := a.preparePrompt(region, largeModel.CatwalkCfg.Capabilities.Vision, largeModel.CatwalkCfg.Capabilities.Audio)
	// Anthropic binds signed thinking to the system prompt and tools it was
	// written under, and this request has its own prompt and no tools, so it
	// rejects the blocks. Only signed thinking goes: providers such as Kimi
	// require plain reasoning on tool-call turns.
	for i := range aiMsgs {
		aiMsgs[i].Parts = slices.DeleteFunc(aiMsgs[i].Parts, func(part fantasy.Part) bool {
			return part.Kind == fantasy.PartReasoning && part.Reasoning != nil &&
				isSignedThinking(part.Reasoning)
		})
	}
	aiMsgs = slices.DeleteFunc(aiMsgs, func(msg fantasy.Message) bool { return len(msg.Parts) == 0 })

	// Compaction is a visible pause, and a failed one is worse than a silent
	// one, so observers are always told how it ended.
	a.publishSummarizing(sessionID, currentSession.Title, false, fmt.Sprintf("Compacting \u00b7 %d Messages", len(region)))
	// Success needs no words, as the summary shows in the transcript.
	outcome := "Compaction failed"
	var summaryMessage message.Message
	defer func() {
		writeCtx, cancel := finalWrites(ctx)
		defer cancel()
		if errors.Is(retErr, context.Canceled) {
			outcome = "Compaction canceled"
			a.deleteCheckpoint(writeCtx, sessionID, summaryMessage.ID)
		}
		if err := a.messages.FlushAll(writeCtx); err != nil {
			slog.Error("Failed to flush pending message updates after summarize", "error", err)
		}
		a.publishSummarizing(sessionID, currentSession.Title, true, outcome)
	}()

	summaryMessage, err = a.messages.Create(ctx, sessionID, message.CreateMessageParams{
		Role:             message.Assistant,
		Model:            largeModel.ModelCfg.Model,
		ModelName:        a.modelDisplayName(largeModel.ModelCfg),
		Provider:         largeModel.ModelCfg.Provider,
		IsSummaryMessage: true,
	})
	if err != nil {
		return compaction.Preview{}, err
	}

	// Move the text this checkpoint is about to replace out of the context
	// window rather than away from it. Best-effort: when it fails the
	// checkpoint simply carries no pointer.
	transcriptPath := ""
	if path, err := compaction.WriteTranscript(
		a.compactionTranscriptDir(), sessionID, summaryMessage.ID, fullRegion,
	); err != nil {
		slog.Warn("Failed to preserve the pre-checkpoint transcript",
			"session_id", sessionID, "error", err)
	} else {
		transcriptPath = path
	}

	// Memory renders before the prompt is built so it can guide the summary. It
	// is appended after the reply, so the model's output limit does not apply.
	// Its share is a percentage of the usable window, so it cannot crowd out
	// the verbatim tail in a small one.
	appendixBudget := compaction.RenderBudget(compaction.MemoryBudget(usable, compaction.MaxCheckpointTokens))
	appendixText, appendixCount := a.renderedCheckpoint(ctx, sessionID, appendixBudget)

	// The division of labour is fixed: the model narrates the state of the
	// work and compresses what was never observed, memory carries the decisions
	// that must not drift. Neither can do the other's job - a summary cannot
	// recover a rationale that was never recorded, and a render cannot compress
	// what it never saw - so there is no mode to choose between.
	summaryPromptText := buildSummaryPrompt(currentSession.Todos, instructions, previousCheckpoint, transcriptPath, appendixText)

	// The checkpoint request has to fit the window it is summarizing into.
	// Left unset, the provider applies its own default, and a nearly-full
	// session then fails as too long: the one failure compaction exists to
	// prevent. The estimate omits tool definitions, so it runs a little
	// optimistic rather than a little pessimistic.
	requestTokens, checkpointTokens, tight := compaction.CheckpointOutputBudget(
		int64(largeModel.CatwalkCfg.ContextWindow),
		compaction.EstimateAll(region)+
			compaction.Tokens(promptOrBuiltin(a.prompts, "summary"))+
			compaction.Tokens(systemPromptPrefix)+
			compaction.Tokens(summaryPromptText)+
			compaction.Tokens(checkpointLengthNote(compaction.MaxCheckpointTokens)),
		// A low max_tokens is meant for replies, and must not cut summaries.
		max(largeModel.ModelCfg.MaxTokens, largeModel.CatwalkCfg.DefaultMaxTokens),
		largeModel.CatwalkCfg.Reasoning.Thinking != catwalk.ThinkingNever,
	)
	if tight {
		slog.Warn("Very little room left for a session checkpoint",
			"session_id", sessionID,
			"context_window", largeModel.CatwalkCfg.ContextWindow,
			"max_output_tokens", requestTokens,
		)
	}

	progress := &compactionProgress{
		replaced: len(region),
		goal:     checkpointTokens,
		last:     time.Now().Add(-progressInterval), // the first delta always reports
	}

	summaryReq := &fantasy.Request{
		Model:     largeModel.modelID(),
		MaxTokens: int(requestTokens),
		Header:    headerMap(sessionHeaders(sessionID, largeModel.SessionAffinityHeader)),
	}
	summaryOpts := withoutAnthropicThinking(opts)
	summaryOpts.apply(summaryReq)
	setSystem(summaryReq, systemPromptPrefix, promptOrBuiltin(a.prompts, "summary"))
	summaryReq.Messages = append(slices.Clone(aiMsgs), fantasy.User(summaryPromptText+checkpointLengthNote(checkpointTokens)))

	onRetry := func(err error, delay time.Duration) {
		logRetryWarning(err, delay)
		// The retried checkpoint starts over, so what the failed attempt
		// wrote must not lead it.
		summaryMessage.ResetStreamedContent()
		progress.written = 0
		if updateErr := a.messages.Update(ctx, summaryMessage); updateErr != nil {
			slog.Error("Failed to reset the checkpoint on retry", "error", updateErr)
		}
	}
	summaryModel := withRetryModel(ctx, largeModel, withRetryNotice(onRetry), withAuthRefresh(onAuthRefresh))
	var acc fantasy.Accumulator
	var streamErr error
	for ev, evErr := range summaryModel.Stream(ctx, summaryReq) {
		if evErr != nil {
			streamErr = evErr
			break
		}
		acc.Add(ev)
		switch ev.Kind {
		case fantasy.EventTextDelta:
			summaryMessage.FinishThinking()
			summaryMessage.AppendContent(ev.Delta)
			if note := progress.advance(len(ev.Delta)); note != "" {
				a.publishSummarizing(sessionID, currentSession.Title, false, note)
			}
			streamErr = a.messages.Update(ctx, summaryMessage)
		case fantasy.EventReasoningDelta:
			summaryMessage.AppendReasoningContent(ev.Delta)
			if note := progress.advance(0); note != "" {
				a.publishSummarizing(sessionID, currentSession.Title, false, note)
			}
			streamErr = a.messages.Update(ctx, summaryMessage)
		}
		if streamErr != nil {
			break
		}
	}
	response := acc.Response()
	for _, part := range response.Message.Parts {
		if part.Kind != fantasy.PartReasoning || part.Reasoning == nil {
			continue
		}
		// Handle anthropic signature.
		reasoning := *part.Reasoning
		if len(reasoning.Signature) > 0 {
			summaryMessage.AppendReasoningSignature(string(reasoning.Signature))
		}
		if reasoning.Producer != "" {
			summaryMessage.SetReasoningProducer(reasoning.Producer)
		}
		summaryMessage.FinishThinking()
		if updateErr := a.messages.Update(ctx, summaryMessage); updateErr != nil {
			streamErr = updateErr
		}
	}
	var resp *RunResult
	if streamErr == nil {
		if !acc.Finished() {
			streamErr = fantasy.ErrNoFinish
		} else {
			resp = &RunResult{
				Steps:      []StepResult{{Response: *response}},
				Response:   *response,
				TotalUsage: response.Usage,
			}
		}
	}
	err = streamErr
	if errors.Is(err, context.Canceled) {
		return compaction.Preview{}, err
	}
	if err != nil {
		// Mark the summary message as finished with an error so the UI
		// stops spinning.
		summaryMessage.AddFinish(message.FinishReasonError, "Summarization Error", err.Error())
		if updateErr := a.messages.Update(ctx, summaryMessage); updateErr != nil {
			return compaction.Preview{}, updateErr
		}
		return compaction.Preview{}, err
	}

	for _, step := range resp.Steps {
		setPrismFromInfo(&summaryMessage, step.Response.Info)
	}
	overrideCost := a.stepsCost(largeModel, resp.Steps)
	// The request is paid for from here on, whatever becomes of its checkpoint.
	cost := a.billUsage(largeModel, sessionID, resp.TotalUsage, overrideCost, false)
	if _, err := a.sessions.AddCost(context.WithoutCancel(ctx), sessionID, cost); err != nil {
		slog.Error("Failed to record the cost of compacting", "session_id", sessionID, "cost", cost, "error", err)
	}

	// A compaction summary that stopped short is the record the session
	// goes on reading from, so record and log why it is incomplete
	// rather than filing it under a clean end_turn. A provider's own name for
	// a stop is a normal end when it came with a summary.
	finishReason, finishMessage, finishDetails := turnFinish(largeModel, sessionID, resp.Response)
	// A summary cut off by the output limit is still adopted when it has text:
	// refusing it would fail every later turn of a full session the same way.
	empty := strings.TrimSpace(summaryMessage.Content().Text) == ""
	ownStop := resp.Response.Finish == fantasy.FinishUnknown &&
		!empty && !isFailedFinish(resp.Response.Info.FinishRaw)
	if ownStop || finishReason == message.FinishReasonUnknown {
		finishReason, finishMessage, finishDetails = message.FinishReasonEndTurn, "", ""
	}
	failed := finishReason == message.FinishReasonError || finishReason == message.FinishReasonContentFilter
	if empty || failed {
		if !failed {
			finishDetails = fmt.Sprintf("The model wrote no summary (finish_reason=%s). The original conversation is unchanged.", finishReason)
			finishReason, finishMessage = message.FinishReasonError, "Summarization Error"
		}
		summaryMessage.AddFinish(finishReason, finishMessage, finishDetails)
		if err := a.messages.Update(ctx, summaryMessage); err != nil {
			return compaction.Preview{}, err
		}
		return compaction.Preview{}, fmt.Errorf("%w (finish_reason=%s)", ErrSummaryFailed,
			cmp.Or(resp.Response.Info.FinishRaw, resp.Response.Finish.String()))
	}

	// In the default mode the appendix follows the summary: it is appended
	// after the model finishes so deterministic text can never interleave with
	// streaming deltas, and it rides inside the checkpoint row, which is what
	// makes recorded memory survive every later compaction.
	if appendixText != "" {
		summaryMessage.AppendContent("\n\n" + appendixText)
	}

	// Say what this checkpoint stands in for and where the displaced text
	// went. The footer is generated rather than model-written so the numbers
	// and the path can be trusted.
	summaryMessage.AppendContent("\n\n" + compaction.Info{
		ReplacedMessages: len(region),
		ReplacedTokens:   compaction.EstimateAll(region),
		KeptMessages:     cut.Kept,
		KeptTokens:       cut.KeptTokens,
		TranscriptPath:   transcriptPath,
		Observed:         appendixCount,
		CutShort:         finishReason == message.FinishReasonMaxTokens,
	}.Render())

	summaryMessage.AddFinish(finishReason, finishMessage, finishDetails)
	if err := a.messages.Update(ctx, summaryMessage); err != nil {
		return compaction.Preview{}, err
	}

	preview := compaction.Preview{
		CheckpointID: summaryMessage.ID,
		Text:         summaryMessage.Content().Text,
		Replaced:     len(region),
		Kept:         cut.Kept,
	}
	if a.ledger != nil && appendixText != "" {
		preview.DecayBudget = appendixBudget
	}
	if cut.Found {
		preview.CutID = cut.MessageID
		// The next request sends this checkpoint plus the turns the cut kept,
		// so count both. Zeroing the prompt counter used to advertise an empty
		// context, which let a session be compacted again before it had done
		// any work.
		preview.PromptTokens = compaction.Tokens(summaryMessage.Content().Text) +
			cut.KeptTokens + overhead
	}

	// A preview stops here. The row is staged for display and tracked so it
	// is removed if the user abandons the preview; hooks, memory decay, and
	// telemetry wait for acceptance.
	if !commit {
		a.pendingPreviews.Set(sessionID, summaryMessage.ID)
		outcome = ""
		return preview, nil
	}

	if err := a.adoptCheckpoint(ctx, sessionID, trigger, preview); err != nil {
		return compaction.Preview{}, err
	}
	outcome = ""
	return preview, nil
}

// adoptCheckpoint makes preview's checkpoint what the session sends in place
// of its older turns.
func (a *sessionAgent) adoptCheckpoint(ctx context.Context, sessionID, trigger string, preview compaction.Preview) error {
	current, err := a.sessions.Get(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("failed to get session: %w", err)
	}
	applyCheckpointCounters(&current, preview)
	// A cancel from here on is too late: it must not half-apply this.
	if _, err := a.sessions.SaveCheckpoint(context.WithoutCancel(ctx), current); err != nil {
		return fmt.Errorf("failed to save session: %w", err)
	}

	a.hooks.Run(ctx, hooks.Event{Name: hooks.EventPostCompact, SessionID: sessionID, Trigger: trigger})
	a.eventSessionCompacted(sessionID, preview.Replaced, preview.Kept)
	// Memory decays when a checkpoint lands rather than on every turn: this is
	// the moment that knows the window, and previewing must never mutate what
	// a later checkpoint would be built from.
	a.decayMemory(ctx, sessionID, preview.CheckpointID, preview.DecayBudget)
	return nil
}

// applyCheckpointCounters writes the session counters a checkpoint implies.
// Both commit paths go through it so the adopted figure cannot disagree with
// the one the preview showed.
//
// The prompt counter is the size of the request the session is about to make:
// the checkpoint, the turns the cut kept, and the measured overhead. The
// completion counter is then zero by necessity rather than neglect — the
// checkpoint is the session's last message and already sits inside that prompt.
// The summarizer's own output used to be recorded here as well, and because
// every readout (the header percentage, the sidebar context line, `crush
// session`) adds the two counters together, a compaction that freed most of the
// window appeared to free almost none of it until the next provider report
// overwrote the pair.
//
// Usage is flagged estimated because the figure describes a request that has not
// been made, whatever the summarizer's provider reported about its own call.
// The undo path already re-estimates the same way and marks it.
func applyCheckpointCounters(current *session.Session, preview compaction.Preview) {
	if current.SummaryMessageID != preview.CheckpointID {
		current.PrevSummaryMessageID = current.SummaryMessageID
		current.PrevSummaryCutMessageID = current.SummaryCutMessageID
	}
	current.SummaryMessageID = preview.CheckpointID
	current.SummaryCutMessageID = preview.CutID
	current.PromptTokens = preview.PromptTokens
	current.CompletionTokens = 0
	current.EstimatedUsage = true
}

func (a *sessionAgent) decayMemory(ctx context.Context, sessionID, checkpointID string, budget compaction.RenderBudget) {
	if a.ledger == nil || budget <= 0 {
		return
	}
	if retired, err := a.ledger.Decay(ctx, sessionID, checkpointID, budget); err != nil {
		slog.Warn("Memory decay failed", "session_id", sessionID, "error", err)
	} else if retired > 0 {
		slog.Debug("Memory decayed", "session_id", sessionID, "entries", retired)
	}
}

func (a *sessionAgent) clearPendingPreview(sessionID, checkpointID string) {
	if a.pendingPreviews == nil {
		return
	}
	if cur, ok := a.pendingPreviews.Get(sessionID); ok && cur == checkpointID {
		a.pendingPreviews.Del(sessionID)
	}
}

func (a *sessionAgent) discardPendingPreview(ctx context.Context, sessionID string) {
	if a.pendingPreviews == nil {
		return
	}
	checkpointID, _ := a.pendingPreviews.Take(sessionID)
	a.deleteCheckpoint(ctx, sessionID, checkpointID)
}

// deleteCheckpoint removes a checkpoint no session adopted, if there is one.
func (a *sessionAgent) deleteCheckpoint(ctx context.Context, sessionID, checkpointID string) {
	if checkpointID == "" {
		return
	}
	if err := a.messages.Delete(ctx, checkpointID); err != nil {
		slog.Debug("Failed to delete an abandoned checkpoint", "session_id", sessionID, "checkpoint_id", checkpointID, "error", err)
	}
}

// ConfirmSummarize adopts a previewed checkpoint, which is the moment the
// session's older turns stop being sent. The preview was billed when it was
// written, so accepting it costs nothing.
func (a *sessionAgent) ConfirmSummarize(ctx context.Context, sessionID string, preview compaction.Preview) error {
	if preview.CheckpointID == "" {
		return errors.New("nothing to accept")
	}
	return a.whileIdle(ctx, sessionID, func(ctx context.Context) error {
		if err := a.checkOwnsCheckpoint(ctx, sessionID, preview.CheckpointID); err != nil {
			return err
		}
		if err := a.adoptCheckpoint(ctx, sessionID, compactTriggerManual, preview); err != nil {
			return err
		}
		a.clearPendingPreview(sessionID, preview.CheckpointID)
		slog.Info("Adopted a previewed checkpoint", "session_id", sessionID,
			"replaced", preview.Replaced, "kept", preview.Kept)
		return nil
	})
}

// checkOwnsCheckpoint returns an error unless checkpointID, which a client
// supplied, is a checkpoint of the session.
func (a *sessionAgent) checkOwnsCheckpoint(ctx context.Context, sessionID, checkpointID string) error {
	msg, err := a.messages.Get(ctx, checkpointID)
	if err != nil {
		return fmt.Errorf("the previewed checkpoint is gone: %w", err)
	}
	if msg.SessionID != sessionID || !msg.IsSummaryMessage {
		return errors.New("the checkpoint does not belong to this session")
	}
	return nil
}

// DiscardSummarize throws away a previewed checkpoint. It refuses a checkpoint
// the session already points at, since deleting that would silently send the
// whole raw history again.
func (a *sessionAgent) DiscardSummarize(ctx context.Context, sessionID, checkpointID string) error {
	if checkpointID == "" {
		return errors.New("nothing to discard")
	}
	currentSession, err := a.sessions.Get(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("failed to get session: %w", err)
	}
	if checkpointID == currentSession.SummaryMessageID || checkpointID == currentSession.PrevSummaryMessageID {
		return errors.New("the checkpoint is already in use and cannot be discarded")
	}
	if err := a.checkOwnsCheckpoint(ctx, sessionID, checkpointID); err != nil {
		return err
	}
	a.clearPendingPreview(sessionID, checkpointID)
	if err := a.messages.Delete(ctx, checkpointID); err != nil {
		return fmt.Errorf("failed to discard the previewed checkpoint: %w", err)
	}
	return nil
}

func (a *sessionAgent) getSessionMessages(ctx context.Context, session session.Session) ([]message.Message, error) {
	// Read only the tail a compacted session actually sends. The full
	// transcript can be tens of megabytes on the single shared connection.
	//
	// A checkpoint that kept turns verbatim sits after them in creation order
	// but must be sent before them, so the boundary read is the cut and the
	// checkpoint is moved back to the front afterwards.
	boundaryID := session.SummaryMessageID
	if session.SummaryCutMessageID != "" {
		boundaryID = session.SummaryCutMessageID
	}
	msgs, err := a.messages.ListFromSummary(ctx, session.ID, boundaryID)
	if err != nil {
		return nil, fmt.Errorf("failed to list messages: %w", err)
	}
	if boundaryID == "" {
		return filterInactiveSummaries(msgs, ""), nil
	}

	summaryIndex, cutIndex := -1, -1
	for i, msg := range msgs {
		switch msg.ID {
		case session.SummaryMessageID:
			summaryIndex = i
		case session.SummaryCutMessageID:
			cutIndex = i
		}
	}

	if session.SummaryCutMessageID == "" {
		if summaryIndex != -1 {
			msgs = filterInactiveSummaries(msgs[summaryIndex:], session.SummaryMessageID)
			msgs[0].Role = message.User
			return msgs, nil
		}
		return filterInactiveSummaries(msgs, ""), nil
	}

	if summaryIndex == -1 || cutIndex == -1 {
		// A dangling checkpoint or cut must not silently erase history.
		all, err := a.messages.List(ctx, session.ID)
		if err != nil {
			return nil, err
		}
		return filterInactiveSummaries(all, session.SummaryMessageID), nil
	}

	// The checkpoint is presented as the user turn carrying it, which is how
	// every earlier summary was shown to the model.
	checkpoint := msgs[summaryIndex]
	checkpoint.Role = message.User
	view := make([]message.Message, 0, len(msgs))
	view = append(view, checkpoint)
	for i, msg := range msgs {
		if i < cutIndex || i == summaryIndex || msg.IsSummaryMessage {
			continue
		}
		view = append(view, msg)
	}
	return view, nil
}

// filterInactiveSummaries drops summary rows that are not the session's active
// checkpoint (such as abandoned previews or superseded checkpoints) so they
// are never sent to the model.
func filterInactiveSummaries(msgs []message.Message, activeSummaryID string) []message.Message {
	out := make([]message.Message, 0, len(msgs))
	for _, msg := range msgs {
		if msg.IsSummaryMessage && msg.ID != activeSummaryID {
			continue
		}
		out = append(out, msg)
	}
	return out
}

// RestoreSummarize undoes the session's most recent compaction.
//
// A checkpoint never deletes the text it replaced, so undo is a pointer write
// rather than a recovery: when a previous checkpoint exists it is restored,
// otherwise the full transcript comes back. The undone checkpoint row goes
// away and the prompt counter is re-estimated from the restored view.
func (a *sessionAgent) RestoreSummarize(ctx context.Context, sessionID string) error {
	return a.whileIdle(ctx, sessionID, func(ctx context.Context) error {
		return a.restoreSummarize(ctx, sessionID)
	})
}

func (a *sessionAgent) restoreSummarize(ctx context.Context, sessionID string) error {
	currentSession, err := a.sessions.Get(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("failed to get session: %w", err)
	}
	checkpointID := currentSession.SummaryMessageID
	if checkpointID == "" {
		return ErrNoCompaction
	}

	if err := a.messages.Delete(ctx, checkpointID); err != nil {
		return fmt.Errorf("failed to remove the checkpoint: %w", err)
	}
	if a.ledger != nil {
		if _, err := a.ledger.UndoDecay(ctx, sessionID, checkpointID); err != nil {
			return fmt.Errorf("failed to restore decayed memory: %w", err)
		}
	}

	prevID := currentSession.PrevSummaryMessageID
	prevCutID := currentSession.PrevSummaryCutMessageID
	if prevID != "" {
		if _, err := a.messages.Get(ctx, prevID); err != nil {
			prevID = ""
			prevCutID = ""
		}
	}

	currentSession.SummaryMessageID = prevID
	currentSession.SummaryCutMessageID = prevCutID
	currentSession.PrevSummaryMessageID = ""
	currentSession.PrevSummaryCutMessageID = ""

	msgs, err := a.getSessionMessages(ctx, currentSession)
	if err != nil {
		return fmt.Errorf("failed to list messages: %w", err)
	}

	currentSession.PromptTokens = compaction.EstimateAll(msgs)
	currentSession.CompletionTokens = 0
	currentSession.EstimatedUsage = true
	if _, err := a.sessions.SaveCheckpoint(ctx, currentSession); err != nil {
		return fmt.Errorf("failed to save session: %w", err)
	}

	slog.Info("Restored a session from its checkpoint",
		"session_id", sessionID, "messages", len(msgs))
	return nil
}

// splitCheckpoint separates a checkpoint already in the session view from the
// live transcript ahead of it.
func splitCheckpoint(msgs []message.Message) (previous string, body []message.Message) {
	if len(msgs) > 0 && msgs[0].IsSummaryMessage {
		return compaction.Body(msgs[0].Content().Text), msgs[1:]
	}
	return "", msgs
}

// progressInterval is how often a streaming compaction is allowed to say
// something. Checkpoint deltas arrive many times a second, and a status line
// that fast reads as noise and costs a wire event each.
const progressInterval = 750 * time.Millisecond

// compactionProgress reports how much of a checkpoint has arrived, in the
// units the budget was set in. Reasoning models spend a long moment thinking
// before the first token of the checkpoint exists, so the report names that
// phase rather than claiming zero progress on a job that is clearly running.
type compactionProgress struct {
	replaced int
	goal     int64
	written  int64
	last     time.Time
}

func (p *compactionProgress) advance(n int) string {
	p.written += int64(n)
	if time.Since(p.last) < progressInterval {
		return ""
	}
	p.last = time.Now()
	if p.written == 0 {
		return fmt.Sprintf("Compacting \u00b7 %d Messages \u00b7 Thinking\u2026", p.replaced)
	}
	return fmt.Sprintf(
		"Compacting \u00b7 %d Messages \u00b7 Checkpoint %s/%s Tokens",
		p.replaced,
		humanTokens(compaction.TokensForChars(p.written)),
		humanTokens(p.goal),
	)
}

func humanTokens(n int64) string {
	if n < 1000 {
		return strconv.FormatInt(n, 10)
	}
	// Upper case, to match the context meter: the same number should never
	// appear two ways on one screen.
	return strings.Replace(fmt.Sprintf("%.1fK", float64(n)/1000), ".0K", "K", 1)
}

// publishSummarizing tells observers that a session is being compacted, and
// again when it is not. Without the closing event a compaction that fails or
// is canceled leaves observers showing "summarizing" indefinitely.
func (a *sessionAgent) publishSummarizing(sessionID, title string, done bool, progress string) {
	if a.notify == nil {
		return
	}
	a.notify.Publish(pubsub.CreatedEvent, notify.Notification{
		SessionID:    sessionID,
		SessionTitle: title,
		Type:         notify.TypeSummarizing,
		Done:         done,
		Progress:     progress,
	})
}

// compactionOptions returns the configured compaction options, or nil when
// the agent has no config store.
func (a *sessionAgent) compactionOptions() *config.CompactionOptions {
	if a.cfg == nil {
		return nil
	}
	cfg := a.cfg.Config()
	if cfg == nil || cfg.Options == nil {
		return nil
	}
	return cfg.Options.Compaction
}

// compactionPolicy is the checkpoint policy in force for a model with the
// given context window. The window is a caller argument rather than agent
// state because an agent's model can change underneath it.
func (a *sessionAgent) compactionPolicy(contextWindow int64) compaction.Policy {
	var configured int64
	if opts := a.compactionOptions(); opts != nil {
		configured = int64(opts.TailTokens)
	}
	p := compaction.DefaultPolicy
	p.KeepRecentTokens = compaction.TailBudget(contextWindow, configured)
	return p
}

// prunePolicy is the tool-output pruning policy in force for a model with the
// given context window. Pruning is enabled unless the config says otherwise,
// matching other tri-state options.
func (a *sessionAgent) prunePolicy(contextWindow int64) compaction.PrunePolicy {
	var configuredTail int64
	if opts := a.compactionOptions(); opts != nil {
		configuredTail = int64(opts.TailTokens)
	}

	p := compaction.PrunePolicyForWindow(contextWindow, configuredTail)
	if opts := a.compactionOptions(); opts != nil && opts.PruneToolResults != nil {
		p.Disabled = !*opts.PruneToolResults
	}
	return p
}

// compactionTranscriptDir is where displaced transcript regions are kept, or
// "" when the session has no data directory to keep them in.
func (a *sessionAgent) compactionTranscriptDir() string {
	if a.cfg == nil {
		return ""
	}
	cfg := a.cfg.Config()
	if cfg == nil || cfg.Options == nil {
		return ""
	}
	return compaction.TranscriptDir(cfg.Options.DataDirectory)
}

// checkpointLengthNote gives the model its room in words, which it can judge.
// It asks for well under the limit, as dense text takes more tokens per word.
func checkpointLengthNote(tokens int64) string {
	const tokensPerWord = 5
	return fmt.Sprintf("\n\nIf you reason first, keep it brief. Write at most %d words. Anything past the limit is cut off, so if the session is long, shorten every section rather than dropping the last ones.", tokens/tokensPerWord)
}

// buildSummaryPrompt constructs the prompt text for session summarization.
func buildSummaryPrompt(todos []session.Todo, instructions, previousCheckpoint, transcriptPath, durableMemory string) string {
	var sb strings.Builder
	sb.WriteString("Write the checkpoint for the conversation above.")

	if durableMemory != "" {
		sb.WriteString("\n\n<recorded_memory>\n")
		sb.WriteString(durableMemory)
		sb.WriteString("\n</recorded_memory>\n\n")
		sb.WriteString("The entries above were recorded as the session happened and are attached to this checkpoint verbatim, so do not restate them. ")
		sb.WriteString("Use them as the ground truth for decisions and constraints: narrate the current state of the work, the order it happened in, and what the conversation did that the recorded memory does not already carry. ")
		sb.WriteString("If the conversation above contradicts a recorded entry, say so explicitly rather than quietly following either. ")
	}

	if instructions != "" {
		sb.WriteString("\n\n<instructions>\n")
		sb.WriteString(instructions)
		sb.WriteString("\n</instructions>\n\n")
		sb.WriteString("The user asked that this checkpoint emphasize the above. ")
		sb.WriteString("It changes what to foreground, not what to preserve: every constraint the user stated and every rejected approach still have to survive. ")
	}

	if previousCheckpoint != "" {
		sb.WriteString("\n\n<previous_checkpoint>\n")
		sb.WriteString(previousCheckpoint)
		sb.WriteString("\n</previous_checkpoint>\n\n")
		sb.WriteString("A model earlier in this session wrote the checkpoint above, and the messages it replaced are gone. ")
		sb.WriteString("Keep what still matters, above all the user's constraints and rejected approaches. Correct what the conversation above contradicts, drop what is settled, and shorten the rest.")
	}

	if len(todos) > 0 {
		sb.WriteString("\n\n## Current Todo List\n\n")
		for i, t := range todos {
			fmt.Fprintf(&sb, "%d. [%s] %s\n", i+1, t.Status, t.Content)
		}
		sb.WriteString("\nInclude these tasks with their numbers and statuses in your summary. ")
		sb.WriteString("Instruct the resuming assistant to use the `todos` tool to continue tracking progress on these tasks.")
	}

	if transcriptPath != "" {
		sb.WriteString("\n\nThe full text of the conversation being replaced is saved at:\n\n")
		sb.WriteString(transcriptPath)
		sb.WriteString("\n\nDo not copy that transcript into the checkpoint. Record its path so the next model can look something up verbatim, and prefer keeping exact identifiers, error strings, and file paths over paraphrasing them.")
	}

	return sb.String()
}
