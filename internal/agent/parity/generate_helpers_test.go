package parity_test

import (
	"context"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"
)

func collectResponse(t *testing.T, model fantasy.LanguageModel) *fantasy.Response {
	t.Helper()

	response, err := model.Generate(context.Background(), fantasy.Call{
		Prompt: fantasy.Prompt{fantasy.NewUserMessage("hi")},
	})
	require.NoError(t, err)
	return response
}

func collectGenerateError(t *testing.T, model fantasy.LanguageModel) error {
	t.Helper()

	_, err := model.Generate(context.Background(), fantasy.Call{
		Prompt: fantasy.Prompt{fantasy.NewUserMessage("hi")},
	})
	require.Error(t, err)
	return err
}
