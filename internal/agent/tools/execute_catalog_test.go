package tools

import (
	"context"
	"encoding/json"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/codemode"
)

type stubTool struct {
	name        string
	description string
	run         func(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error)
}

func (t *stubTool) Info() fantasy.ToolInfo {
	return fantasy.ToolInfo{Name: t.name, Description: t.description}
}

func (t *stubTool) Run(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
	if t.run != nil {
		return t.run(ctx, call)
	}
	return fantasy.NewTextResponse(""), nil
}

func (t *stubTool) ProviderOptions() fantasy.ProviderOptions     { return nil }
func (t *stubTool) SetProviderOptions(_ fantasy.ProviderOptions) {}

func catalogTool(t *testing.T, catalog codemode.Catalog, name string) codemode.Tool {
	t.Helper()
	for _, tool := range catalog.Tools {
		if tool.Name == name {
			return tool
		}
	}
	t.Fatalf("catalog does not contain tool %q", name)
	return codemode.Tool{}
}

func TestBuildExecuteCatalogExcludes(t *testing.T) {
	t.Parallel()

	agentTools := []fantasy.AgentTool{
		&stubTool{name: ExecuteToolName},
		&stubTool{name: "subagent"},
		&stubTool{name: QuestionToolName},
		&stubTool{name: "read", description: "read a file"},
	}

	catalog := BuildExecuteCatalog(agentTools)
	require.Len(t, catalog.Tools, 1)
	require.Equal(t, "read", catalog.Tools[0].Name)
	require.Equal(t, "read a file", catalog.Tools[0].Description)

	custom := BuildExecuteCatalog(agentTools, "read")
	require.Len(t, custom.Tools, 3)
	for _, tool := range custom.Tools {
		require.NotEqual(t, "read", tool.Name)
	}
}

func TestBuildExecuteCatalogForwardsInput(t *testing.T) {
	t.Parallel()

	var got fantasy.ToolCall
	readTool := &stubTool{
		name: "read",
		run: func(_ context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			got = call
			var args map[string]string
			if err := json.Unmarshal([]byte(call.Input), &args); err != nil {
				return fantasy.ToolResponse{}, err
			}
			return fantasy.NewTextResponse("content:" + args["path"]), nil
		},
	}

	catalog := BuildExecuteCatalog([]fantasy.AgentTool{readTool})
	tool := catalogTool(t, catalog, "read")

	result, err := tool.Run(context.Background(), map[string]any{"path": "main.go"})
	require.NoError(t, err)
	require.False(t, result.IsError)
	require.Equal(t, "content:main.go", result.Output)
	require.Equal(t, "read", got.Name)
}

func TestBuildExecuteCatalogPropagatesError(t *testing.T) {
	t.Parallel()

	badTool := &stubTool{
		name: "bad",
		run: func(_ context.Context, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return fantasy.NewTextErrorResponse("bad input"), nil
		},
	}

	catalog := BuildExecuteCatalog([]fantasy.AgentTool{badTool})
	tool := catalogTool(t, catalog, "bad")

	result, err := tool.Run(context.Background(), nil)
	require.NoError(t, err)
	require.True(t, result.IsError)
	require.Equal(t, "bad input", result.Output)
}

func TestBuildExecuteCatalogDerivesFiles(t *testing.T) {
	t.Parallel()

	writeTool := &stubTool{
		name: "write",
		run: func(_ context.Context, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			resp := fantasy.NewTextResponse("ok")
			return fantasy.WithResponseMetadata(resp, map[string]any{
				"files": []string{"a.go", "b.go"},
				"path":  "c.go",
			}), nil
		},
	}

	catalog := BuildExecuteCatalog([]fantasy.AgentTool{writeTool})
	tool := catalogTool(t, catalog, "write")

	result, err := tool.Run(context.Background(), nil)
	require.NoError(t, err)
	require.Equal(t, "ok", result.Output)
	require.ElementsMatch(t, []string{"a.go", "b.go", "c.go"}, result.Files)
	require.NotNil(t, result.Metadata)
}
