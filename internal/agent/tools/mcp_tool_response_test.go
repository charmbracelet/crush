package tools

import (
	"context"
	"testing"

	"charm.land/fantasy/v2"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/stretchr/testify/require"
)

func TestMCPToolResponse(t *testing.T) {
	t.Parallel()

	shot := mcp.ToolResult{Type: "image", Content: "Page title: Home", Data: []byte("png"), MediaType: "image/png"}
	sees := context.WithValue(t.Context(), SupportsImagesContextKey, true)

	res, err := mcpToolResponse(sees, shot)
	got := asTestResponse(res, err)
	require.Equal(t, "image", got.Type)
	require.Equal(t, shot.Content, got.Content)
	require.Equal(t, fantasy.FilePart(shot.MediaType, shot.Data), res.Parts[len(res.Parts)-1])

	got = asTestResponse(mcpToolResponse(t.Context(), shot))
	require.False(t, got.IsError)
	require.Contains(t, got.Content, "Page title: Home")
	require.Contains(t, got.Content, "does not support image data")

	shot.Content = ""
	require.True(t, asTestResponse(mcpToolResponse(t.Context(), shot)).IsError)
}
