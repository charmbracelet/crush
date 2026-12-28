package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

// unnormalizedSchema has the two shapes OpenAI-compatible providers reject.
const unnormalizedSchema = `{"a":{"type":"array"},"b":{"type":["string","null"]},
	"c":{"type":"object","properties":{"d":{"type":["array","null"]},"e":{"anyOf":[{"type":"array"}]},"type":{"type":"string"}}}}`

const normalizedSchema = `{"a":{"type":"array","items":{}},"b":{"anyOf":[{"type":"string"},{"type":"null"}]},
	"c":{"type":"object","properties":{"d":{"anyOf":[{"type":"array","items":{}},{"type":"null"}]},"e":{"anyOf":[{"type":"array","items":{}}]},"type":{"type":"string"}}}}`

func TestConfiguredToolSchemasAreNormalized(t *testing.T) {
	t.Parallel()

	properties := func(t *testing.T) map[string]any {
		t.Helper()
		var out map[string]any
		require.NoError(t, json.Unmarshal([]byte(unnormalizedSchema), &out))
		return out
	}
	requireNormalized := func(t *testing.T, schema []byte) {
		t.Helper()
		var doc struct {
			Properties json.RawMessage `json:"properties"`
		}
		require.NoError(t, json.Unmarshal(schema, &doc))
		require.JSONEq(t, normalizedSchema, string(doc.Properties))
	}

	t.Run("objectSchema leaves its source alone", func(t *testing.T) {
		t.Parallel()
		source := properties(t)
		requireNormalized(t, objectSchema(source, nil))
		require.Equal(t, properties(t), source)
	})

	t.Run("MCP tool", func(t *testing.T) {
		t.Parallel()
		requireNormalized(t, mcpToolForSchema(map[string]any{"properties": properties(t)}).Schema)
	})

	t.Run("custom tool", func(t *testing.T) {
		t.Parallel()
		tool := newTestCustomTool(t, config.CustomToolConfig{
			Description: "d",
			Schema:      map[string]any{"properties": properties(t)},
		}).Tool()
		requireNormalized(t, tool.Schema)
	})

	t.Run("large bounds stay exact", func(t *testing.T) {
		t.Parallel()
		schema := objectSchema(map[string]any{"n": map[string]any{"maximum": int64(9007199254740993)}}, nil)
		require.Contains(t, string(schema), "9007199254740993")
	})
}

func TestOptionalNullMembers(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "a.go")
	require.NoError(t, os.WriteFile(path, []byte("package a\n"), 0o600))
	view := func(t *testing.T, input string) testResponse {
		t.Helper()
		ctx := context.WithValue(t.Context(), SessionIDContextKey, "s")
		return asTestResponse(newViewToolForTest(dir).Run(ctx, newToolCall("c", ViewToolName, input)))
	}
	quoted, err := json.Marshal(path)
	require.NoError(t, err)

	t.Run("optional null is omitted", func(t *testing.T) {
		t.Parallel()
		resp := view(t, `{"file_path":`+string(quoted)+`,"limit":null,"offset":null}`)
		require.False(t, resp.IsError, resp.Content)
		require.Contains(t, resp.Content, "package a")
	})

	t.Run("required null is rejected", func(t *testing.T) {
		t.Parallel()
		resp := view(t, `{"file_path":null}`)
		require.True(t, resp.IsError)
		require.Contains(t, resp.Content, "file_path must not be null")
	})

	t.Run("unknown null member is rejected", func(t *testing.T) {
		t.Parallel()
		resp := view(t, `{"file_path":`+string(quoted)+`,"bogus":null}`)
		require.True(t, resp.IsError)
		require.Contains(t, resp.Content, "bogus")
	})

	t.Run("serial tools too", func(t *testing.T) {
		t.Parallel()
		type params struct {
			Name  string `json:"name"`
			Count int    `json:"count,omitempty"`
		}
		var got params
		tool := NewTool("probe", "d", func(_ context.Context, p params, _ fantasy.ToolCall) (fantasyagent.Result, error) {
			got = p
			return TextResult("ok"), nil
		})
		_, err := tool.Run(t.Context(), newToolCall("c", "probe", `{"name":"n","count":null}`))
		require.NoError(t, err)
		require.Equal(t, params{Name: "n"}, got)
	})
}
