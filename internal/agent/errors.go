package agent

import (
	"errors"
	"fmt"
)

var (
	ErrRequestCancelled = errors.New("request canceled by user")
	ErrSessionBusy      = errors.New("session is currently processing another request")
	ErrEmptyPrompt      = errors.New("prompt is empty")
	ErrSessionMissing   = errors.New("session id is missing")
)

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
