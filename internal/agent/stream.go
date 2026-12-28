package agent

import (
	"context"
	"errors"
	"iter"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"charm.land/fantasy/v2"
)

const (
	// defaultRetryAttempts is how many retries follow a failed first call.
	defaultRetryAttempts = 3
	// defaultRetryInitial is the first backoff, doubled for each later one.
	defaultRetryInitial = 5 * time.Second
	// maxRetryAfter is the first Retry-After too long to wait out.
	maxRetryAfter = time.Minute
)

// retryOptions configures withRetryModel.
type retryOptions struct {
	onAttempt     func()
	onRetry       func(err error, delay time.Duration)
	onAuthRefresh func(context.Context, *fantasy.Error) error
}

// retryOption sets one behavior of withRetryModel.
type retryOption func(*retryOptions)

// withAttemptNotice reports each attempt right before it is sent.
func withAttemptNotice(fn func()) retryOption {
	return func(o *retryOptions) { o.onAttempt = fn }
}

// withRetryNotice reports each retry before it waits.
func withRetryNotice(fn func(err error, delay time.Duration)) retryOption {
	return func(o *retryOptions) { o.onRetry = fn }
}

// withAuthRefresh refreshes a rejected credential once and retries the call
// with a fresh retry budget. A nil return means the refresh succeeded.
func withAuthRefresh(fn func(context.Context, *fantasy.Error) error) retryOption {
	return func(o *retryOptions) { o.onAuthRefresh = fn }
}

// withRetryModel returns model wrapped with Crush's retry policy: transient
// failures back off and retry, also after output, and a rejected credential is
// refreshed once and the call restarted with a fresh budget. The model is
// resolved through DynamicModel on every attempt so a credential refresh
// reaches the retry.
func withRetryModel(ctx context.Context, model Model, opts ...retryOption) fantasy.Model {
	var o retryOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	resolve := func(context.Context) (fantasy.Model, error) {
		if o.onAttempt != nil {
			o.onAttempt()
		}
		m := model.latest()
		if m == nil {
			return nil, errors.New("no model configured")
		}
		return m, nil
	}
	return retryModel{ctx: ctx, resolve: resolve, opts: o}
}

type retryModel struct {
	ctx     context.Context
	resolve func(context.Context) (fantasy.Model, error)
	opts    retryOptions
}

// Stream implements [fantasy.Model]. Failures before and after output share
// one retry budget: a retry restarts the response, which opens with another
// EventStart, and onRetry tells the caller to drop what it streamed so far.
func (m retryModel) Stream(ctx context.Context, req *fantasy.Request) iter.Seq2[fantasy.Event, error] {
	return func(yield func(fantasy.Event, error) bool) {
		if ctx == nil {
			ctx = m.ctx
		}
		model := fantasy.DynamicModel(m.resolve)
		refreshed := false
		for attempt := 1; ; attempt++ {
			finished, streamed := false, false
			var err error
			for ev, evErr := range model.Stream(ctx, req) {
				if evErr != nil {
					err = evErr
					break
				}
				switch ev.Kind {
				case fantasy.EventStart, fantasy.EventUsage, fantasy.EventKeepalive:
				case fantasy.EventFinish:
					finished = true
				default:
					streamed = true
				}
				if !yield(ev, nil) {
					return
				}
			}
			if err == nil {
				if finished {
					return
				}
				err = &fantasy.Error{Kind: fantasy.ErrTransient, Message: "stream ended without finish", Cause: fantasy.ErrNoFinish}
			}
			if ctx.Err() != nil {
				yield(fantasy.Event{}, err)
				return
			}
			if fe, ok := rejectedCredential(err); ok && !refreshed && m.opts.onAuthRefresh != nil {
				refreshed = true
				if m.opts.onAuthRefresh(ctx, fe) == nil {
					if streamed && m.opts.onRetry != nil {
						m.opts.onRetry(err, 0) // drop the partial response
					}
					attempt = 0 // the refreshed call gets a fresh budget
					continue
				}
			}
			if attempt > defaultRetryAttempts || !retryable(ctx, err) {
				if attempt > 1 {
					err = &fantasy.RetryError{Attempts: attempt, Err: err}
				}
				yield(fantasy.Event{}, err)
				return
			}
			delay := retryDelay(err, attempt)
			if m.opts.onRetry != nil {
				m.opts.onRetry(err, delay)
			}
			if !waitRetry(ctx, delay) {
				yield(fantasy.Event{}, ctx.Err())
				return
			}
		}
	}
}

// rejectedCredential returns the provider error of a credential worth
// refreshing: a 401, or a credential that could not be obtained locally, which
// has a cause but no status and is how an expired AWS SSO session surfaces. A
// 403 is a permission the same account still lacks after a refresh.
func rejectedCredential(err error) (*fantasy.Error, bool) {
	fe, ok := errors.AsType[*fantasy.Error](err)
	if !ok {
		return nil, false
	}
	local := fe.Status == 0 && fe.Kind == fantasy.ErrAuth && fe.Cause != nil
	return fe, fe.Status == http.StatusUnauthorized || local
}

// retryDelay returns the wait before the retry that follows attempt. It
// honors the provider's Retry-After while that is short: some ask for hours,
// which would leave the turn hanging, so those get Crush's own backoff.
func retryDelay(err error, attempt int) time.Duration {
	backoff := defaultRetryInitial << (attempt - 1)
	if fe, ok := errors.AsType[*fantasy.Error](err); ok && fe.RetryAfter > 0 && fe.RetryAfter < maxRetryAfter {
		return fe.RetryAfter
	}
	return backoff
}

// generateWithRetry runs a one-shot model call through withRetryModel.
func generateWithRetry(ctx context.Context, model Model, req *fantasy.Request, opts ...retryOption) (*fantasy.Response, error) {
	return fantasy.Generate(ctx, withRetryModel(ctx, model, opts...), req)
}

// retryable reports whether err is worth another attempt. Only ctx says
// whether the caller gave up: a TCP dial timeout also matches
// context.DeadlineExceeded.
func retryable(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil || errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, fantasy.ErrNoFinish) {
		return true
	}
	var r interface{ IsRetryable() bool }
	if errors.As(err, &r) {
		return r.IsRetryable()
	}
	fe, ok := errors.AsType[*fantasy.Error](err)
	return ok && fe.Retryable()
}

func waitRetry(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// setSystem sets the request's system parts: the provider's prefix first,
// then the prompt.
func setSystem(req *fantasy.Request, promptPrefix, system string) {
	if promptPrefix != "" {
		req.System = append(req.System, fantasy.TextPart(promptPrefix))
	}
	if system != "" {
		req.System = append(req.System, fantasy.TextPart(system))
	}
}

// markLastPartCached puts a cache breakpoint on the last part that can hold
// one, as [fantasy.CacheConversation] picks it: encoders drop the mark along
// with reasoning, provider and empty text parts.
func markLastPartCached(parts []fantasy.Part) {
	for i, part := range slices.Backward(parts) {
		switch part.Kind {
		case fantasy.PartText:
			if part.Text == "" {
				continue
			}
		case fantasy.PartFile, fantasy.PartToolCall, fantasy.PartToolResult:
		default:
			continue
		}
		parts[i].Cache = &fantasy.CacheHint{}
		return
	}
}

// logRetryWarning logs a retry with the readable parts of the error.
func logRetryWarning(err error, delay time.Duration) {
	fields := []any{"retry_delay", delay.String()}
	if err != nil {
		fields = append(fields, "error", err)
		if fe, ok := errors.AsType[*fantasy.Error](err); ok {
			fields = append(fields, "kind", fe.Kind.String(), "status_code", fe.Status)
			if fe.Message != "" {
				fields = append(fields, "message", fe.Message)
			}
		}
	}
	slog.Warn("Provider request failed, retrying", fields...)
}
