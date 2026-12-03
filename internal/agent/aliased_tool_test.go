package agent

import (
	"context"
	"encoding/json"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"
)

type recordingTool struct {
	name       string
	parameters map[string]any
	gotCall    fantasy.ToolCall
	opts       fantasy.ProviderOptions
}

func (r *recordingTool) Info() fantasy.ToolInfo {
	return fantasy.ToolInfo{Name: r.name, Parameters: r.parameters}
}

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

	inner := &recordingTool{name: "read"}
	wrapped := newAliasedTool(inner, "peek", "read", nil)

	info := wrapped.Info()
	require.Equal(t, "peek", info.Name)
	require.Equal(t, "read", inner.Info().Name, "the original tool keeps its name")

	resp, err := wrapped.Run(context.Background(), fantasy.ToolCall{
		ID:    "call-1",
		Name:  "peek",
		Input: `{"path":"file.go"}`,
	})
	require.NoError(t, err)
	require.Equal(t, "ok", resp.Content)
	require.Equal(t, "read", inner.gotCall.Name)
	require.Equal(t, "call-1", inner.gotCall.ID)
	require.Equal(t, `{"path":"file.go"}`, inner.gotCall.Input, "arguments are unchanged")
}

func TestAliasedToolRemapsParameterNames(t *testing.T) {
	t.Parallel()

	inner := &recordingTool{name: "read", parameters: map[string]any{
		"type":       "object",
		"properties": map[string]any{"path": map[string]any{"type": "string"}},
		"required":   []any{"path"},
	}}
	wrapped := newAliasedTool(inner, "peek", "read", map[string]string{"file_path": "path"})

	info := wrapped.Info()
	properties := info.Parameters["properties"].(map[string]any)
	require.Contains(t, properties, "file_path", "the model sees the alias parameter")
	require.NotContains(t, properties, "path")
	require.Equal(t, []any{"file_path"}, info.Parameters["required"])

	_, err := wrapped.Run(context.Background(), fantasy.ToolCall{
		Name:  "peek",
		Input: `{"file_path":"main.go","offset":12}`,
	})
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(inner.gotCall.Input), &got))
	require.Equal(t, "main.go", got["path"])
	require.NotContains(t, got, "file_path")
	require.Equal(t, float64(12), got["offset"], "unmapped parameters pass through")
}

type fantasyReadInput struct {
	FilePath string `json:"file_path"`
	Offset   int    `json:"offset,omitempty"`
}

// fantasy generates a flat parameter map (name -> schema), unlike a raw JSON
// Schema object. The alias must rewrite that map and ToolInfo.Required or the
// model is shown the original parameter and validation rejects its call.
func TestAliasedToolWithFantasyGeneratedSchema(t *testing.T) {
	t.Parallel()

	for _, mapping := range []map[string]string{
		{"filePath": "file_path"},
		{"file_path": "filePath"},
	} {
		var got fantasyReadInput
		inner := fantasy.NewAgentTool("read", "read a file",
			func(_ context.Context, input fantasyReadInput, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
				got = input
				return fantasy.NewTextResponse("ok"), nil
			})
		wrapped := newAliasedTool(inner, "peek", "read", mapping)

		info := wrapped.Info()
		require.Equal(t, "peek", info.Name)
		require.Contains(t, info.Parameters, "filePath")
		require.NotContains(t, info.Parameters, "file_path")
		require.Contains(t, info.Required, "filePath")
		require.NotContains(t, info.Required, "file_path")

		_, err := wrapped.Run(context.Background(), fantasy.ToolCall{
			Name:  "peek",
			Input: `{"filePath":"main.go","offset":7}`,
		})
		require.NoError(t, err)
		require.Equal(t, "main.go", got.FilePath)
		require.Equal(t, 7, got.Offset)
	}
}

func TestResolveParamAliasesRejectsInvalidMappings(t *testing.T) {
	t.Parallel()

	inner := &recordingTool{name: "read", parameters: map[string]any{
		"properties": map[string]any{"path": map[string]any{}},
	}}
	// Both orders resolve to the same mapping when only one name is real.
	for _, raw := range []map[string]string{
		{"file_path": "path"},
		{"path": "file_path"},
	} {
		require.Equal(t, map[string]string{"file_path": "path"}, resolveParamAliases(inner, raw))
	}
	require.Empty(t, resolveParamAliases(inner, map[string]string{"unknown": "missing"}))
	require.Empty(t, resolveParamAliases(inner, map[string]string{"path": "path"}))
}

func TestResolveToolAliases(t *testing.T) {
	t.Parallel()

	names := []string{"read", "grep", "mcp_github_search"}
	for _, raw := range []map[string]string{
		{"peek": "read"},
		{"read": "peek"},
	} {
		require.Equal(t, map[string]string{"peek": "read"}, resolveToolAliases(names, raw))
	}
	// MCP tools are existing tools too, so they can be aliased.
	require.Equal(t, map[string]string{"search": "mcp_github_search"},
		resolveToolAliases(names, map[string]string{"search": "mcp_github_search"}))
	// Alias names that collide with a real tool, ambiguous pairs and unknown
	// targets are ignored.
	require.Empty(t, resolveToolAliases(names, map[string]string{"grep": "read"}))
	require.Empty(t, resolveToolAliases(names, map[string]string{"foo": "bar"}))
	require.Empty(t, resolveToolAliases(names, map[string]string{"read": "grep"}))
}

func TestApplyToolAliases(t *testing.T) {
	t.Parallel()

	readTool := &recordingTool{name: "read"}
	grep := &recordingTool{name: "grep"}
	tools := applyToolAliases([]fantasy.AgentTool{readTool, grep}, map[string]string{
		"peek":   "read",
		"lookup": "grep",
	}, nil)

	require.Len(t, tools, 4, "each alias adds a copy while keeping the original")
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Info().Name)
	}
	require.ElementsMatch(t, []string{"read", "grep", "peek", "lookup"}, names)
}

// A tool call recorded in the transcript uses the canonical name and
// parameters, so the UI renders the real tool view instead of a generic
// alias-and-raw-JSON row.
func TestCanonicalToolCallMapsAliasAndParams(t *testing.T) {
	t.Parallel()

	inner := &recordingTool{name: "read", parameters: map[string]any{
		"properties": map[string]any{"path": map[string]any{}},
	}}
	aliased := newAliasedTool(inner, "peek", "read", map[string]string{"file_path": "path"})

	agent := NewSessionAgent(SessionAgentOptions{}).(*sessionAgent)
	agent.SetTools([]fantasy.AgentTool{inner, aliased})

	name, input := agent.canonicalToolCall("peek", `{"file_path":"main.go"}`)
	require.Equal(t, "read", name)
	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(input), &got))
	require.Equal(t, "main.go", got["path"])
	require.NotContains(t, got, "file_path")

	name, input = agent.canonicalToolCall("read", `{"path":"other.go"}`)
	require.Equal(t, "read", name, "a canonical call is left alone")
	require.Equal(t, `{"path":"other.go"}`, input)
}
