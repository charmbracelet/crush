package sdk

import (
	"errors"
	"fmt"
	"net/http"
)

var (
	// ErrNotFound reports that a workspace, session or other resource a
	// call named does not exist on the server. Match it with [errors.Is].
	ErrNotFound = errors.New("crush: not found")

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
}

// Error implements the error interface.
func (e *APIError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("crush: server answered %d %s", e.StatusCode, http.StatusText(e.StatusCode))
	}
	return fmt.Sprintf("crush: %s (%d)", e.Message, e.StatusCode)
}

// Is makes a 404 response match [ErrNotFound].
func (e *APIError) Is(target error) bool {
	return target == ErrNotFound && e.StatusCode == http.StatusNotFound
}
