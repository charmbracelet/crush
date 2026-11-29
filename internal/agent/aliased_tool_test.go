package agent

import (
	"context"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"
)

type recordingTool struct {
	name    string
	gotCall fantasy.ToolCall
	opts    fantasy.ProviderOptions
}

func (r *recordingTool) Info() fantasy.ToolInfo { return fantasy.ToolInfo{Name: r.name} }
func (r *recordingTool) Run(_ context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
	r.gotCall = call
	return fantasy.NewTextResponse("ok"), nil
}
func (r *recordingTool) ProviderOptions() fantasy.ProviderOptions { return r.opts }
func (r *recordingTool) SetProviderOptions(opts fantasy.ProviderOptions) {
	r.opts = opts
}

func TestAliasedToolPresentsAliasAndResolvesCall(t *testing.T) {
	t.Parallel()

	inner := &recordingTool{name: "view"}
	wrapped := newAliasedTool(inner, "read", "view")

	info := wrapped.Info()
	require.Equal(t, "read", info.Name)
	require.Equal(t, "view", inner.Info().Name, "the original tool keeps its name")

	resp, err := wrapped.Run(context.Background(), fantasy.ToolCall{
		ID:    "call-1",
		Name:  "read",
		Input: `{"path":"file.go"}`,
	})
	require.NoError(t, err)
	require.Equal(t, "ok", resp.Content)
	require.Equal(t, "view", inner.gotCall.Name)
	require.Equal(t, "call-1", inner.gotCall.ID)
	require.Equal(t, `{"path":"file.go"}`, inner.gotCall.Input, "arguments are unchanged")
}

func TestResolveToolAliases(t *testing.T) {
	t.Parallel()

	names := []string{"view", "grep", "mcp_github_search"}
	for _, raw := range []map[string]string{
		{"read": "view"},
		{"view": "read"},
	} {
		require.Equal(t, map[string]string{"read": "view"}, resolveToolAliases(names, raw))
	}
	// MCP tools are existing tools too, so they can be aliased.
	require.Equal(t, map[string]string{"search": "mcp_github_search"},
		resolveToolAliases(names, map[string]string{"search": "mcp_github_search"}))
	// Alias names that collide with a real tool, ambiguous pairs and unknown
	// targets are ignored.
	require.Empty(t, resolveToolAliases(names, map[string]string{"grep": "view"}))
	require.Empty(t, resolveToolAliases(names, map[string]string{"foo": "bar"}))
	require.Empty(t, resolveToolAliases(names, map[string]string{"view": "grep"}))
}

func TestApplyToolAliases(t *testing.T) {
	t.Parallel()

	view := &recordingTool{name: "view"}
	grep := &recordingTool{name: "grep"}
	tools := applyToolAliases([]fantasy.AgentTool{view, grep}, map[string]string{
		"read":   "view",
		"lookup": "grep",
	})

	require.Len(t, tools, 4, "each alias adds a view while keeping the original")
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Info().Name)
	}
	require.ElementsMatch(t, []string{"view", "grep", "read", "lookup"}, names)
}
