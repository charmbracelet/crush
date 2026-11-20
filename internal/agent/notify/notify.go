// Package notify defines domain notification types for agent events.
// These types are decoupled from UI concerns so the agent can publish
// events without importing UI packages.
package notify

// Type identifies the kind of agent notification.
type Type string

const (
	// TypeAgentFinished indicates the agent has completed its turn.
	TypeAgentFinished Type = "agent_finished"
	// TypeReAuthenticate indicates the agent encountered an
	// authentication error and the user needs to re-authenticate.
	TypeReAuthenticate Type = "re_authenticate"
	// TypeAgentError indicates the agent's turn terminated with an
	// error. The error text is carried in Notification.Message.
	TypeAgentError Type = "error"
	// TypeAWSSSOAuth indicates AWS SSO credentials have expired and the
	// coordinator is running the configured refresh command. It opens the
	// AWS SSO dialog; a follow-up with the same type carries the SSO URL
	// once it appears in the command output. AWSSOCommand carries the
	// command being run; AWSSOURL carries the verification URL when known.
	TypeAWSSSOAuth Type = "aws_sso_auth"
	// TypeAWSSSOAuthResult indicates the AWS SSO refresh command has
	// finished. Message carries the error text when it failed, empty on
	// success.
	TypeAWSSSOAuthResult Type = "aws_sso_auth_result"
	// TypeSummarizing indicates the agent is compacting a session: writing a
	// checkpoint and dropping the transcript it replaces. Published again
	// with Done set when the session resumes, whether the compaction
	// succeeded, failed, or was canceled.
	TypeSummarizing Type = "summarize"
	// TypeRetrying indicates a request to the provider failed and is sent
	// again after a wait. Progress says what failed and how long the wait
	// is. Nothing marks its end: the wait is over once the reply has
	// content or the turn ends.
	TypeRetrying Type = "retrying"
	// TypeCredentialsRequired asks the external owner of a managed
	// credential (see config.ManagedCredentials) to push a fresh one for
	// ProviderID. Reason says why.
	TypeCredentialsRequired Type = "credentials_required"
)

// Reasons carried by a TypeCredentialsRequired notification.
const (
	// CredentialsReasonExpiring means the managed credential is about to
	// expire and a turn is waiting to start.
	CredentialsReasonExpiring = "expiring"
	// CredentialsReasonUnauthorized means the provider rejected the
	// managed credential.
	CredentialsReasonUnauthorized = "unauthorized"
)

// Notification represents a domain event published by the agent.
type Notification struct {
	SessionID    string
	SessionTitle string
	Type         Type
	ProviderID   string
	// RunID, when non-empty, is the caller-supplied correlator
	// (proto.AgentMessage.RunID) for the run that produced this
	// notification. It lets observers attribute a TypeAgentError to a
	// specific request rather than to any in-flight run on the
	// session. Empty when no caller set one.
	RunID string
	// Message carries the error text for TypeAgentError. Other
	// notification types ignore it.
	Message string
	// AWSSOCommand carries the shell command for TypeAWSSSOAuth.
	AWSSOCommand string
	// AWSSOURL carries the SSO verification URL for TypeAWSSSOAuth once it
	// appears in the refresh command's output.
	AWSSOURL string
	// Progress carries a human-readable status for TypeSummarizing: what is
	// about to happen as it starts, and what went wrong once Done is set. For
	// TypeRetrying it is the failure and the wait. It is deliberately not
	// Message, which crosses the wire as an error and would make a
	// successful compaction look like a failed run to non-interactive
	// clients.
	Progress string
	// Done marks the closing half of a TypeSummarizing pair. Ignored by
	// other notification types.
	Done bool
	// Reason carries why a fresh credential is needed for
	// TypeCredentialsRequired.
	Reason string
}

// RunComplete is the authoritative end-of-run signal for a session.
// It is published exactly once per top-level agent run (per
// [sessionAgent.Run] invocation that actually executed) after all
// message updates for the turn have been flushed via
// message.Service.FlushAll. Carries the final assistant text and
// message ID so non-interactive clients can reconcile stdout even if
// SSE events arrive out of order or are dropped by the broker. Error
// is non-empty when the run terminated with an error; Cancelled is
// true when the run terminated due to context cancellation. The two
// are mutually exclusive in the success case but may overlap when a
// cancel triggers a downstream error.
//
// RunID identifies the specific request that produced this event.
// It is the value the caller set on `proto.AgentMessage.RunID` (or
// equivalently propagated via agent.WithRunID on the context that
// reaches the coordinator); empty when no caller set one. Filtering
// by RunID lets a client correlate a SendMessage call with its
// terminal event even when the session is busy and other turns are
// finishing on the same session.
type RunComplete struct {
	SessionID string
	RunID     string
	MessageID string
	Text      string
	Error     string
	Cancelled bool
}

// QueueChanged reports the prompts waiting for a session's agent after they
// changed. Prompts holds those a user sees, in the order they will run. Count
// can be higher, as it includes the ones Crush queues for itself, such as the
// continuation after a compaction.
type QueueChanged struct {
	SessionID string
	Count     int
	Prompts   []string
}
