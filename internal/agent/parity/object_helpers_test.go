package parity_test

import (
	"context"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/agent/parity"
)

func objectCall() fantasy.ObjectCall {
	return fantasy.ObjectCall{
		Prompt:     fantasy.Prompt{fantasy.NewUserMessage("make a record")},
		Schema:     parity.ObjectSchema(),
		SchemaName: parity.ObjectSchemaName,
	}
}

func collectObjectResponse(t *testing.T, model fantasy.LanguageModel) *fantasy.ObjectResponse {
	t.Helper()

	response, err := model.GenerateObject(context.Background(), objectCall())
	require.NoError(t, err)
	return response
}

func collectObjectStream(t *testing.T, model fantasy.LanguageModel) []fantasy.ObjectStreamPart {
	t.Helper()

	stream, err := model.StreamObject(context.Background(), objectCall())
	require.NoError(t, err)

	var parts []fantasy.ObjectStreamPart
	for part := range stream {
		parts = append(parts, part)
	}
	return parts
}
