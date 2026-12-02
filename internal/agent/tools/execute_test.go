package tools

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/codemode"
)

func runExecute(t *testing.T, tool fantasy.AgentTool, code string) fantasy.ToolResponse {
	t.Helper()
	input, err := json.Marshal(ExecuteParams{Code: code})
	require.NoError(t, err)
	resp, err := tool.Run(context.Background(), fantasy.ToolCall{Name: ExecuteToolName, Input: string(input)})
	require.NoError(t, err)
	return resp
}

func TestExecuteToolSchema(t *testing.T) {
	t.Parallel()

	info := NewExecuteTool(func() codemode.Catalog { return codemode.Catalog{} }, codemode.Options{}).Info()
	require.Equal(t, ExecuteToolName, info.Name)
	require.NotEmpty(t, info.Description)

	params := make([]string, 0, len(info.Parameters))
	for name := range info.Parameters {
		params = append(params, name)
	}
	sort.Strings(params)
	require.Equal(t, []string{"code"}, params)

	required := append([]string(nil), info.Required...)
	sort.Strings(required)
	require.Equal(t, []string{"code"}, required)
}

func TestExecuteToolRun(t *testing.T) {
	t.Parallel()

	catalog := codemode.Catalog{
		Tools: []codemode.Tool{{
			Name:        "ping",
			Description: "echo args",
			Run: func(_ context.Context, args map[string]any) (codemode.Result, error) {
				b, _ := json.Marshal(args)
				return codemode.Result{Output: string(b)}, nil
			},
		}},
	}
	tool := NewExecuteTool(func() codemode.Catalog { return catalog }, codemode.Options{})

	resp := runExecute(t, tool, `return tools.ping({ x: 1 })`)
	require.False(t, resp.IsError)
	require.Contains(t, resp.Content, `"x":1`)

	var meta ExecuteResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	require.Len(t, meta.ToolCalls, 1)
	require.Equal(t, "ping", meta.ToolCalls[0].Name)
}

func TestExecuteToolEmptyCode(t *testing.T) {
	t.Parallel()

	tool := NewExecuteTool(func() codemode.Catalog { return codemode.Catalog{} }, codemode.Options{})
	resp := runExecute(t, tool, "   ")
	require.True(t, resp.IsError)
	require.Equal(t, "code is required", resp.Content)
}

func TestExecuteToolThrow(t *testing.T) {
	t.Parallel()

	tool := NewExecuteTool(func() codemode.Catalog { return codemode.Catalog{} }, codemode.Options{})
	resp := runExecute(t, tool, `throw new Error("boom")`)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "boom")
}

func TestExecuteToolConsole(t *testing.T) {
	t.Parallel()

	tool := NewExecuteTool(func() codemode.Catalog { return codemode.Catalog{} }, codemode.Options{})
	resp := runExecute(t, tool, `console.log("hello from console")`)
	require.False(t, resp.IsError)
	require.True(t, strings.Contains(resp.Content, "hello from console"))
}
