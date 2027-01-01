package message

import "context"

type hiddenUserMessageKey struct{}

// WithHiddenUserMessage marks a generated continuation for model history only.
func WithHiddenUserMessage(ctx context.Context) context.Context {
	return context.WithValue(ctx, hiddenUserMessageKey{}, true)
}

// HiddenUserMessage reports whether the caller requested a hidden continuation.
func HiddenUserMessage(ctx context.Context) bool {
	hidden, _ := ctx.Value(hiddenUserMessageKey{}).(bool)
	return hidden
}

type headlessKey struct{}

// WithHeadless marks a prompt from a client that cannot show reports arriving
// after its turn, such as `crush run` or an editor.
func WithHeadless(ctx context.Context) context.Context {
	return context.WithValue(ctx, headlessKey{}, true)
}

// Headless reports whether [WithHeadless] marked the prompt.
func Headless(ctx context.Context) bool {
	headless, _ := ctx.Value(headlessKey{}).(bool)
	return headless
}
