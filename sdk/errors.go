package sdk

import (
	"errors"
	"fmt"
	"net/http"
)

var (
	// ErrNotFound reports that the workspace a call named is gone from the
	// server. Match it with [errors.Is]. A missing session is reported as
	// an [*APIError] of its own.
	ErrNotFound = errors.New("crush: not found")

	// ErrUnsupported reports a call the server does not know, because it
	// predates the feature. Optional features, such as
	// [Workspace.ViewSession] or [Workspace.SetHostContext], are skipped
	// with a debug log instead of failing with it.
	ErrUnsupported = errors.New("crush: not supported by this server")

	// ErrClosed reports a call on a [Client] or [Workspace] that has been
	// closed.
	ErrClosed = errors.New("crush: closed")

	// ErrAgentNotReady reports that the workspace's agent did not become
	// ready in time, usually because no provider is configured.
	ErrAgentNotReady = errors.New("crush: agent not ready; is a provider configured?")

	// ErrRunCancelled reports a run that was cancelled before it finished,
	// by [Workspace.Cancel] or by another client.
	ErrRunCancelled = errors.New("crush: run cancelled")

	// ErrStreamClosed reports that the event stream ended before a run
	// completed: the server went away or the subscriber fell too far
	// behind. The run itself may still be going on the server.
	ErrStreamClosed = errors.New("crush: event stream closed")
)

// APIError is an error response from the server.
type APIError struct {
	// StatusCode is the HTTP status the server answered with.
	StatusCode int
	// Message is the server's explanation.
	Message string

	// unsupported is set when the server has no such endpoint at all.
	unsupported bool
}

// Error implements the error interface.
func (e *APIError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("crush: server answered %d %s", e.StatusCode, http.StatusText(e.StatusCode))
	}
	return fmt.Sprintf("crush: %s (%d)", e.Message, e.StatusCode)
}

// Is matches [ErrUnsupported] for an endpoint the server lacks, and
// [ErrNotFound] for a missing resource.
func (e *APIError) Is(target error) bool {
	switch target {
	case ErrUnsupported:
		return e.unsupported
	case ErrNotFound:
		return !e.unsupported && e.StatusCode == http.StatusNotFound
	}
	return false
}
