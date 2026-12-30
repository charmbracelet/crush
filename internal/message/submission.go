package message

import "context"

type submissionIDKey struct{}

// WithSubmissionID attaches a transient ID to a prompt. It can be echoed
// on existing events but never reserves a turn or requests a completion.
func WithSubmissionID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, submissionIDKey{}, id)
}

// SubmissionID returns the caller's optional prompt identifier.
func SubmissionID(ctx context.Context) string {
	id, _ := ctx.Value(submissionIDKey{}).(string)
	return id
}
