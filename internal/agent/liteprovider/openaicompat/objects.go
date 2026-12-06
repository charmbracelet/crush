//go:build liteprovider

package openaicompat

import (
	"context"

	"charm.land/fantasy"
	"charm.land/fantasy/object"
)

func generateObjectWithTool(ctx context.Context, model fantasy.LanguageModel, call fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
	return object.GenerateWithTool(ctx, model, call)
}

func generateObjectWithText(ctx context.Context, model fantasy.LanguageModel, call fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
	return object.GenerateWithText(ctx, model, call)
}

func streamObjectWithTool(ctx context.Context, model fantasy.LanguageModel, call fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	return object.StreamWithTool(ctx, model, call)
}

func streamObjectWithText(ctx context.Context, model fantasy.LanguageModel, call fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	return object.StreamWithText(ctx, model, call)
}
