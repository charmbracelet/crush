//go:build liteprovider

package anthropic

import (
	"context"

	"charm.land/fantasy"
	"charm.land/fantasy/object"
)

// GenerateObject implements fantasy.LanguageModel.
func (a languageModel) GenerateObject(ctx context.Context, call fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
	switch a.options.objectMode {
	case fantasy.ObjectModeText:
		return object.GenerateWithText(ctx, a, call)
	default:
		return object.GenerateWithTool(ctx, a, call)
	}
}

// StreamObject implements fantasy.LanguageModel.
func (a languageModel) StreamObject(ctx context.Context, call fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	switch a.options.objectMode {
	case fantasy.ObjectModeText:
		return object.StreamWithText(ctx, a, call)
	default:
		return object.StreamWithTool(ctx, a, call)
	}
}
