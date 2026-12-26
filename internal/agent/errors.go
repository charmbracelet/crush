package agent

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy/v2"
	"charm.land/lipgloss/v2"
	"charm.land/tone"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/stringext"
)

var (
	ErrRequestCancelled = errors.New("request canceled by user")
	ErrSessionBusy      = errors.New("session is currently processing another request")
	ErrEmptyPrompt      = errors.New("prompt is empty")
	ErrSessionMissing   = errors.New("session id is missing")
	ErrNoCompaction     = errors.New("this session has no compaction to undo")
	ErrNothingToCompact = errors.New("this session has nothing to compact yet")
	ErrPreviewCanceled  = errors.New("the preview was canceled")
	ErrPreviewDropped   = errors.New("the preview was dropped because a queued prompt ran")
	ErrSummaryFailed    = errors.New("summarizing failed, keeping the original conversation")
)

// TurnError is the error [SessionAgent.Run] returns when a turn failed. That
// can be a turn queued behind the one it was called for, so it says whose
// RunID it failed under.
type TurnError struct {
	RunID string
	Err   error
}

func (e *TurnError) Error() string { return e.Err.Error() }

func (e *TurnError) Unwrap() error { return e.Err }

// contextTooSmallError ends a request whose model's context window cannot
// hold Crush's prompt, tools, and context files plus a compacted
// conversation, so compacting again would only refill it.
type contextTooSmallError struct {
	contextWindow int64
}

func (e *contextTooSmallError) Error() string {
	return fmt.Sprintf("context window of %d tokens too small to continue after compacting", e.contextWindow)
}

// advice is the finish banner's explanation.
func (e *contextTooSmallError) advice() string {
	return fmt.Sprintf("Even right after compacting, the conversation fills this model's %d-token context window. Use a model with a larger window, or shrink context files such as AGENTS.md.", e.contextWindow)
}

// defaultFailureTitle heads a failure nothing more specific describes.
const defaultFailureTitle = "Provider Error"

// turnFailure returns a failed turn's finish reason, heading and detail.
func turnFailure(err error, m Model, canceled bool) (message.FinishReason, string, string) {
	if canceled {
		return message.FinishReasonCanceled, "User canceled request", ""
	}
	if tooSmall, ok := errors.AsType[*contextTooSmallError](err); ok {
		return message.FinishReasonError, "Context window too small", tooSmall.advice()
	}
	if errors.Is(err, errRefused) {
		// Every retry was refused; the UI owns the refusal banner's copy.
		return message.FinishReasonContentFilter, "", ""
	}

	attempts, last := retryAttempt(err)
	title, detail := failureText(last, m)

	if attempts > 1 {
		detail = fmt.Sprintf("Failed after %d attempts. %s", attempts, detail)
	}
	return message.FinishReasonError, title, detail
}

// retryAttempt unwraps a retry to the attempt that failed last, so the
// attempt-count prefix does not repeat in the detail, and reports how many
// attempts were made; fantasy never wraps a single attempt.
func retryAttempt(err error) (int, error) {
	retryErr, ok := errors.AsType[*fantasy.RetryError](err)
	if !ok {
		return 0, err
	}
	if retryErr.Err != nil {
		return retryErr.Attempts, retryErr.Err
	}
	return retryErr.Attempts, err
}

// failureText describes a failed turn, preferring the account the reader can
// act on.
func failureText(err error, m Model) (title, detail string) {
	// Before the provider branches, so our own deadline never reads as theirs.
	if timedOut, ok := errors.AsType[*requestTimeoutError](err); ok {
		return "Request timed out", timedOut.userMessage()
	}

	if providerErr, ok := errors.AsType[*fantasy.Error](err); ok {
		// An OAuth token the provider stopped honouring; retrying cannot fix it.
		if m.OAuth && providerErr.Status == http.StatusUnauthorized {
			return reauthFinish(m)
		}
		if m.ModelCfg.Provider == string(catwalk.InferenceProviderCopilot) &&
			providerErr.Message == "The requested model is not supported." {
			return copilotNotEnabledFinish(m)
		}
		return failureTitle(errorTitle(providerErr)), providerErrorDetail(providerErr)
	}

	return defaultFailureTitle, err.Error()
}

// errorTitle names what a provider error describes, from its HTTP status or
// error kind.
func errorTitle(err *fantasy.Error) string {
	// A 2xx status is not a failure title: mid-stream errors are reported
	// with the status of the HTTP response they arrived on.
	if err.Status >= http.StatusBadRequest {
		if t := http.StatusText(err.Status); t != "" {
			return strings.ToLower(t)
		}
	}
	switch err.Kind {
	case fantasy.ErrAuth:
		return "authentication error"
	case fantasy.ErrRateLimit:
		return "rate limit exceeded"
	case fantasy.ErrQuota:
		return "quota exceeded"
	case fantasy.ErrOverloaded:
		return "provider overloaded"
	case fantasy.ErrTransient:
		return "stream transport error"
	case fantasy.ErrContextOverflow:
		return "context too large"
	case fantasy.ErrInvalidRequest:
		return "invalid request"
	case fantasy.ErrNotFound:
		return "not found"
	case fantasy.ErrContentFilter:
		return "content filter"
	case fantasy.ErrReasoningRejected:
		return "reasoning rejected"
	}
	return ""
}

// reauthFinish tells the reader which provider to sign in to again, which the
// provider's own wording ("token has been revoked") leaves out.
func reauthFinish(m Model) (title, detail string) {
	return "Unauthorized", fmt.Sprintf(
		"Please sign in to %s again. You can also run \"crush login %s --force\".",
		providerDisplayName(m), m.ModelCfg.Provider,
	)
}

// providerDisplayName names a model's provider for the reader.
func providerDisplayName(m Model) string {
	return cmp.Or(m.ProviderName, stringext.Capitalize(m.ModelCfg.Provider))
}

// failureTitle capitalizes a provider's title, falling back when it has none.
func failureTitle(title string) string {
	if title == "" {
		return defaultFailureTitle
	}
	return stringext.Capitalize(title)
}

// copilotNotEnabledFinish points at the Copilot setting only the account
// holder can switch on.
func copilotNotEnabledFinish(m Model) (title, detail string) {
	const url = "https://github.com/settings/copilot/features"
	link := lipgloss.NewStyle().Foreground(tone.Guac).Underline(true).
		Hyperlink(url, "id=copilot").Render(url)
	return "Copilot model not enabled", fmt.Sprintf(
		"%q is not enabled in Copilot. Go to the following page to enable it. Then, wait 5 minutes before trying again. %s",
		m.CatwalkCfg.Name, link,
	)
}

// providerErrorDetail cuts a provider error down to its readable sentence
// plus the request ID. A message that does not parse is kept whole.
func providerErrorDetail(providerErr *fantasy.Error) string {
	if providerErr.Message == "" && len(providerErr.Body) == 0 {
		return ""
	}
	summary := cmp.Or(providerErr.Message, providerErr.Error())
	requestID := cmp.Or(
		providerErr.RequestID,
		headerValue(providerErr.Header, "request-id"),
		headerValue(providerErr.Header, "x-request-id"),
	)
	// Anthropic's SDK puts the request line first and the sentence last.
	body, ok := parseProviderErrorBody(summary)
	if ok {
		summary = body.summary()
	} else {
		// A mid-stream failure has no headers; its payload names the request.
		body, _ = parseProviderErrorBody(string(providerErr.Body))
	}
	requestID = cmp.Or(requestID, body.RequestID)
	if requestID == "" || strings.Contains(summary, requestID) {
		return summary
	}
	return sentence(summary) + " Request " + requestID + "."
}

// headerValue returns the last value of a header, case-insensitively.
func headerValue(h http.Header, name string) string {
	if h == nil {
		return ""
	}
	if v := h.Get(name); v != "" {
		return v
	}
	// Headers built by hand may hold a non-canonical key.
	for k, vs := range h {
		if strings.EqualFold(k, name) && len(vs) > 0 {
			return vs[len(vs)-1]
		}
	}
	return ""
}

// providerErrorBody is the {"error": {...}} envelope Anthropic, OpenAI and
// Gemini share.
type providerErrorBody struct {
	Error struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
	RequestID string `json:"request_id"`
}

// summary is the envelope's message, or its type ("overloaded_error" reads
// as "Overloaded.") when it has none.
func (b providerErrorBody) summary() string {
	return sentence(cmp.Or(
		b.Error.Message,
		strings.ReplaceAll(strings.TrimSuffix(b.Error.Type, "_error"), "_", " "),
	))
}

// parseProviderErrorBody finds the error envelope at the end of text.
func parseProviderErrorBody(text string) (providerErrorBody, bool) {
	var body providerErrorBody
	start := strings.Index(text, "{")
	if start < 0 || json.Unmarshal([]byte(text[start:]), &body) != nil {
		return body, false
	}
	return body, body.Error.Message != "" || body.Error.Type != ""
}

// sentence capitalizes text and ends it with punctuation.
func sentence(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	if first, size := utf8.DecodeRuneInString(text); unicode.IsLower(first) {
		text = string(unicode.ToUpper(first)) + text[size:]
	}
	if last, _ := utf8.DecodeLastRuneInString(text); !strings.ContainsRune(".!?", last) {
		text += "."
	}
	return text
}
