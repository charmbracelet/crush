package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"charm.land/fantasy"
)

// maxRetryDelay is OpenCode's RETRY_MAX_DELAY: the largest delay JavaScript
// timers accept, the maximum signed 32-bit millisecond value. Header-supplied
// waits are clamped to it so an absurd Retry-After cannot overflow a timer.
const maxRetryDelay = time.Duration(math.MaxInt32) * time.Millisecond

// noInnerRetries disables fantasy's retry loop, leaving retryModel as the one
// owner of the policy.
var noInnerRetries = 0

// retryPolicy is the Crush-owned backoff policy. It mirrors OpenCode v2:
// the first retry waits initialDelay, each later one doubles it, and a wait
// with no Retry-After header is capped at maxDelay. A Retry-After header is
// honored verbatim, clamped only at maxRetryDelay.
type retryPolicy struct {
	// maxAttempts counts every attempt including the first. Zero or less
	// retries until the error stops being retryable or the caller cancels.
	maxAttempts  int
	initialDelay time.Duration
	maxDelay     time.Duration
}

// newRetryPolicy normalizes the configured values, falling back to the
// OpenCode defaults for anything unset or nonsensical.
func newRetryPolicy(maxAttempts int, initialDelay, maxDelay time.Duration) retryPolicy {
	if maxAttempts < 0 {
		maxAttempts = 0
	}
	if initialDelay <= 0 {
		initialDelay = 2 * time.Second
	}
	if maxDelay <= 0 {
		maxDelay = 30 * time.Second
	}
	return retryPolicy{
		maxAttempts:  maxAttempts,
		initialDelay: initialDelay,
		maxDelay:     maxDelay,
	}
}

// exhausted reports whether attempt, the attempt that just failed, was the
// last one allowed.
func (p retryPolicy) exhausted(attempt int) bool {
	return p.maxAttempts > 0 && attempt >= p.maxAttempts
}

// delay returns how long to wait before the attempt after failed attempt n.
func (p retryPolicy) delay(attempt int, err error) time.Duration {
	if pe, ok := errors.AsType[*fantasy.ProviderError](err); ok && pe.ResponseHeaders != nil {
		if d, ok := retryHeaderDelay(pe.ResponseHeaders); ok {
			return capRetryDelay(d)
		}
		// A provider that sent headers but no usable hint gets an
		// uncapped exponential wait, matching OpenCode's header-present
		// branch.
		return capRetryDelay(p.exponential(attempt))
	}
	return min(capRetryDelay(p.exponential(attempt)), p.maxDelay)
}

// exponential returns initialDelay doubled attempt-1 times, clamped before
// any multiplication can overflow.
func (p retryPolicy) exponential(attempt int) time.Duration {
	d := p.initialDelay
	for i := 1; i < attempt; i++ {
		if d >= maxRetryDelay/2 {
			return maxRetryDelay
		}
		d *= 2
	}
	return d
}

// retryHeaderDelay reads retry-after-ms, then retry-after in seconds or as an
// HTTP date. The first usable value wins; the bool reports whether one was
// found.
func retryHeaderDelay(headers map[string]string) (time.Duration, bool) {
	if raw, ok := headerValue(headers, "retry-after-ms"); ok {
		if d, ok := parseMillis(raw); ok {
			return d, true
		}
	}
	if raw, ok := headerValue(headers, "retry-after"); ok {
		if d, ok := parseRetryAfter(raw); ok {
			return d, true
		}
	}
	return 0, false
}

// headerValue looks a header up case-insensitively, since providers normalize
// header names differently.
func headerValue(headers map[string]string, name string) (string, bool) {
	for key, value := range headers {
		if strings.EqualFold(key, name) {
			return value, true
		}
	}
	return "", false
}

// parseMillis reads a millisecond hint. Non-positive values mean "retry
// immediately" rather than a negative sleep.
func parseMillis(raw string) (time.Duration, bool) {
	ms, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(ms) {
		return 0, false
	}
	if ms <= 0 {
		return 0, true
	}
	if math.IsInf(ms, 1) || ms >= float64(math.MaxInt32) {
		return maxRetryDelay, true
	}
	return time.Duration(ms) * time.Millisecond, true
}

// parseRetryAfter reads seconds first, then an HTTP date. A date in the past
// is ignored so the caller falls back to exponential backoff.
func parseRetryAfter(raw string) (time.Duration, bool) {
	raw = strings.TrimSpace(raw)
	if seconds, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(seconds) {
		if seconds <= 0 {
			return 0, true
		}
		ms := math.Ceil(seconds * 1000)
		if math.IsInf(ms, 1) || ms >= float64(math.MaxInt32) {
			return maxRetryDelay, true
		}
		return time.Duration(ms) * time.Millisecond, true
	}
	when, err := http.ParseTime(raw)
	if err != nil {
		return 0, false
	}
	d := time.Until(when)
	if d <= 0 {
		return 0, false
	}
	return capRetryDelay(d), true
}

func capRetryDelay(d time.Duration) time.Duration {
	if d < 0 {
		return 0
	}
	return min(d, maxRetryDelay)
}

// retryStatus is the state surfaced while a retry waits. Attempt is the
// attempt that just failed; Next is when the next one starts. A zero Attempt
// clears the status.
type retryStatus struct {
	Attempt int
	Message string
	Next    time.Time
}

type retryObserverKey struct{}

// withRetryObserver attaches a per-turn observer for retry status updates.
func withRetryObserver(ctx context.Context, observer func(retryStatus)) context.Context {
	if observer == nil {
		return ctx
	}
	return context.WithValue(ctx, retryObserverKey{}, observer)
}

func reportRetry(ctx context.Context, status retryStatus) {
	if observer, ok := ctx.Value(retryObserverKey{}).(func(retryStatus)); ok {
		observer(status)
	}
}

// retryModel owns the retry loop for both Stream and Generate. fantasy's own
// retry is disabled so this one policy applies to every path, including the
// request guard's timeouts and the refusal retry model's refusals.
type retryModel struct {
	fantasy.LanguageModel
	policy retryPolicy
}

// newRetryModel wraps m with policy. A nil model is returned unchanged.
func newRetryModel(m fantasy.LanguageModel, policy retryPolicy) fantasy.LanguageModel {
	if m == nil {
		return nil
	}
	return retryModel{LanguageModel: m, policy: policy}
}

// Generate implements [fantasy.LanguageModel].
func (m retryModel) Generate(ctx context.Context, call fantasy.Call) (*fantasy.Response, error) {
	for attempt := 1; ; attempt++ {
		if attempt > 1 {
			reportRetry(ctx, retryStatus{})
		}
		resp, err := m.LanguageModel.Generate(ctx, call)
		if err == nil {
			return resp, nil
		}
		if !m.retry(ctx, attempt, err) {
			return nil, err
		}
	}
}

// Stream implements [fantasy.LanguageModel]. Errors can arrive either from
// the call itself or as an error part, so both are retried through the same
// budget and delay policy.
func (m retryModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	return func(yield func(fantasy.StreamPart) bool) {
		for attempt := 1; ; attempt++ {
			if attempt > 1 {
				reportRetry(ctx, retryStatus{})
			}
			stream, err := m.LanguageModel.Stream(ctx, call)
			if err != nil {
				if !m.retry(ctx, attempt, err) {
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: err})
					return
				}
				continue
			}

			var streamErr error
			stopped := false
			stream(func(part fantasy.StreamPart) bool {
				if part.Type == fantasy.StreamPartTypeError {
					streamErr = part.Error
					return false
				}
				if !yield(part) {
					stopped = true
					return false
				}
				return true
			})
			if stopped || streamErr == nil {
				return
			}
			if !m.retry(ctx, attempt, streamErr) {
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: streamErr})
				return
			}
		}
	}, nil
}

// retry schedules another attempt when err is retryable, reporting the status
// and waiting out the delay. It reports false when the attempt must end, with
// ctx cancellation taking precedence over the error.
func (m retryModel) retry(ctx context.Context, attempt int, err error) bool {
	retryable, reason := retryReason(err)
	if !retryable || m.policy.exhausted(attempt) {
		return false
	}
	if ctx.Err() != nil {
		return false
	}
	delay := m.policy.delay(attempt, err)
	slog.Warn("Provider request failed, retrying",
		"attempt", attempt,
		"delay", delay,
		"reason", reason,
		"error", err,
	)
	reportRetry(ctx, retryStatus{
		Attempt: attempt,
		Message: reason,
		Next:    time.Now().Add(delay),
	})
	if delay <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// retryReason decides whether err is worth another attempt and returns a
// human-readable reason for the status line.
func retryReason(err error) (bool, string) {
	if err == nil || isContextErr(err) {
		return false, ""
	}

	providerErr, hasProviderErr := errors.AsType[*fantasy.ProviderError](err)
	if hasProviderErr {
		// Authentication failures belong to fantasy's OnAuthRefresh pass;
		// retrying here would double-handle them.
		if providerErr.AuthError || providerErr.StatusCode == http.StatusUnauthorized {
			return false, ""
		}
		if contextOverflow(providerErr) {
			return false, ""
		}
	} else if contextOverflowText(err.Error()) {
		return false, ""
	}

	if primaryRetryable(err) {
		return true, retryReasonText(providerErr, err)
	}
	if reason, ok := classifyRetryMessage(providerErr, err); ok {
		return true, reason
	}
	return false, ""
}

type retryableError interface {
	error
	IsRetryable() bool
}

// primaryRetryable reproduces fantasy's own retry signal so transport errors,
// transient provider failures, and Crush's request timeouts keep retrying.
func primaryRetryable(err error) bool {
	if retryable, ok := errors.AsType[retryableError](err); ok {
		return retryable.IsRetryable()
	}
	if _, ok := errors.AsType[net.Error](err); ok {
		return true
	}
	return fantasy.IsTransportError(err)
}

// retryReasonText prefers the provider's own message, but names an overloaded
// provider the way OpenCode does.
func retryReasonText(providerErr *fantasy.ProviderError, err error) string {
	if providerErr != nil {
		if strings.Contains(strings.ToLower(providerErr.Message), "overloaded") {
			return "Provider is overloaded"
		}
		if providerErr.Message != "" {
			return providerErr.Message
		}
	}
	return err.Error()
}

// classifyRetryMessage applies OpenCode's text and JSON heuristics, which
// catch providers that report a rate limit without a retryable status code.
func classifyRetryMessage(providerErr *fantasy.ProviderError, err error) (string, bool) {
	msg := err.Error()
	if providerErr != nil && providerErr.Message != "" {
		msg = providerErr.Message
	}

	lower := strings.ToLower(msg)
	if strings.Contains(lower, "rate increased too quickly") ||
		strings.Contains(lower, "rate limit") ||
		strings.Contains(lower, "too many requests") {
		return msg, true
	}

	var payload map[string]any
	if jsonErr := json.Unmarshal([]byte(msg), &payload); jsonErr != nil {
		return "", false
	}

	errorObject, _ := payload["error"].(map[string]any)
	if payload["type"] == "error" {
		if kind, _ := errorObject["type"].(string); kind == "too_many_requests" {
			return "Too Many Requests", true
		}
		if code, _ := errorObject["code"].(string); strings.Contains(code, "rate_limit") {
			return "Rate Limited", true
		}
	}

	code, _ := payload["code"].(string)
	if strings.Contains(code, "exhausted") || strings.Contains(code, "unavailable") {
		return "Provider is overloaded", true
	}
	return "", false
}

// contextOverflow reports errors compaction has to handle, never retries.
func contextOverflow(err *fantasy.ProviderError) bool {
	if err == nil {
		return false
	}
	if err.IsContextTooLarge() {
		return true
	}
	if (err.StatusCode == http.StatusBadRequest || err.StatusCode == http.StatusRequestEntityTooLarge) &&
		len(err.ResponseBody) == 0 {
		return true
	}
	return contextOverflowText(err.Message) || contextOverflowText(string(err.ResponseBody))
}

func contextOverflowText(text string) bool {
	lower := strings.ToLower(text)
	return strings.Contains(lower, "context_length_exceeded") ||
		strings.Contains(lower, "prompt too long") ||
		strings.Contains(lower, "maximum context length") ||
		strings.Contains(lower, "exceeds context window")
}
