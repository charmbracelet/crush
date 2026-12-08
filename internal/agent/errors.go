package agent

import "errors"

var (
	ErrRequestCancelled  = errors.New("request canceled by user")
	ErrSessionBusy       = errors.New("session is currently processing another request")
	ErrEmptyPrompt       = errors.New("prompt is empty")
	ErrSessionMissing    = errors.New("session id is missing")
	ErrSummaryIncomplete = errors.New("summary is incomplete, keeping the original conversation")
)
