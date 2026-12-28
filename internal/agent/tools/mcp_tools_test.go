package tools

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/stretchr/testify/require"
)

func mcpToolForSchema(input map[string]any) *Tool {
	return newMCPTool("mcp", &mcp.Tool{Name: "t", InputSchema: input}, nil, nil, "")
}

func infoForSchema(t *testing.T, schema string) (map[string]any, []string) {
	t.Helper()
	var input map[string]any
	require.NoError(t, json.Unmarshal([]byte(schema), &input))
	tool := mcpToolForSchema(input)
	return toolSchemaParams(t, tool.Tool)
}

func TestToolInfoInlinesRefs(t *testing.T) {
	t.Parallel()

	t.Run("defs and definitions with nested refs", func(t *testing.T) {
		t.Parallel()
		for _, key := range []string{"$defs", "definitions"} {
			params, required := infoForSchema(t, `{
				"type": "object",
				"required": ["a"],
				"properties": {
					"a": {"$ref": "#/`+key+`/A", "description": "the a"},
					"list": {"type": "array", "items": {"$ref": "#/`+key+`/B"}}
				},
				"`+key+`": {
					"A": {"type": "object", "properties": {"b": {"$ref": "#/`+key+`/B"}}},
					"B": {"type": "string", "enum": ["x", "y"]}
				}
			}`)
			require.Equal(t, []string{"a"}, required)
			require.Equal(t, map[string]any{
				"type":        "object",
				"description": "the a",
				"properties": map[string]any{
					"b": map[string]any{"type": "string", "enum": []any{"x", "y"}},
				},
			}, params["a"])
			require.Equal(t, map[string]any{
				"type":  "array",
				"items": map[string]any{"type": "string", "enum": []any{"x", "y"}},
			}, params["list"])
		}
	})

	t.Run("recursive ref becomes accept-anything", func(t *testing.T) {
		t.Parallel()
		params, _ := infoForSchema(t, `{
			"properties": {"node": {"$ref": "#/$defs/Node"}},
			"$defs": {"Node": {"type": "object", "properties": {
				"value": {"type": "string"},
				"next": {"$ref": "#/$defs/Node"}
			}}}
		}`)
		require.Equal(t, map[string]any{
			"type": "object",
			"properties": map[string]any{
				"value": map[string]any{"type": "string"},
				"next":  map[string]any{},
			},
		}, params["node"])
	})

	t.Run("unresolvable ref becomes accept-anything", func(t *testing.T) {
		t.Parallel()
		params, _ := infoForSchema(t, `{
			"properties": {
				"missing": {"$ref": "#/$defs/Nope"},
				"remote": {"$ref": "https://example.com/s.json"}
			}
		}`)
		require.Equal(t, map[string]any{}, params["missing"])
		require.Equal(t, map[string]any{}, params["remote"])
	})

	t.Run("arbitrary pointers and escapes", func(t *testing.T) {
		t.Parallel()
		params, _ := infoForSchema(t, `{
			"properties": {
				"a": {"type": "integer", "minimum": 1},
				"same": {"$ref": "#/properties/a"},
				"slash": {"$ref": "#/$defs/a~1b"},
				"tilde": {"$ref": "#/$defs/c~0d"},
				"pct": {"$ref": "#/$defs/e%20f"},
				"nested": {"$ref": "#/$defs/A/properties/x"},
				"idx": {"$ref": "#/$defs/L/anyOf/1"}
			},
			"$defs": {
				"a/b": {"type": "string"},
				"c~d": {"type": "boolean"},
				"e f": {"type": "number"},
				"A": {"properties": {"x": {"type": "null"}}},
				"L": {"anyOf": [{"type": "string"}, {"type": "array"}]}
			}
		}`)
		require.Equal(t, params["a"], params["same"])
		require.Equal(t, map[string]any{"type": "string"}, params["slash"])
		require.Equal(t, map[string]any{"type": "boolean"}, params["tilde"])
		require.Equal(t, map[string]any{"type": "number"}, params["pct"])
		require.Equal(t, map[string]any{"type": "null"}, params["nested"])
		require.Equal(t, map[string]any{"type": "array", "items": map[string]any{}}, params["idx"])
	})

	t.Run("diamond chain stays bounded", func(t *testing.T) {
		t.Parallel()
		const n = 20
		defs := map[string]any{}
		for i := range n {
			next := map[string]any{"$ref": fmt.Sprintf("#/$defs/D%d", i+1)}
			defs[fmt.Sprintf("D%d", i)] = map[string]any{
				"type":       "object",
				"properties": map[string]any{"l": next, "r": next},
			}
		}
		defs[fmt.Sprintf("D%d", n)] = map[string]any{"type": "string"}
		input := map[string]any{
			"properties": map[string]any{"root": map[string]any{"$ref": "#/$defs/D0"}},
			"$defs":      defs,
		}
		start := time.Now()
		tool := mcpToolForSchema(input)
		require.Less(t, time.Since(start), 2*time.Second)
		out, err := json.Marshal(tool.Schema)
		require.NoError(t, err)
		require.Less(t, len(out), 5<<20)
	})

	t.Run("info is cached", func(t *testing.T) {
		t.Parallel()
		tool := mcpToolForSchema(map[string]any{
			"properties": map[string]any{"q": map[string]any{"type": "string"}},
		})
		first := string(tool.Schema)
		tool.tool.InputSchema = map[string]any{}
		require.Equal(t, first, string(tool.Schema))
	})

	t.Run("does not mutate the source schema", func(t *testing.T) {
		t.Parallel()
		input := map[string]any{
			"properties": map[string]any{"a": map[string]any{"$ref": "#/$defs/A"}},
			"$defs":      map[string]any{"A": map[string]any{"type": "string"}},
		}
		tool := mcpToolForSchema(input)
		toolSchemaParams(t, tool.Tool)
		require.Equal(t, map[string]any{"$ref": "#/$defs/A"}, input["properties"].(map[string]any)["a"])
	})

	t.Run("schema without refs is unchanged", func(t *testing.T) {
		t.Parallel()
		params, required := infoForSchema(t, `{"properties":{"q":{"type":"string"}},"required":["q"]}`)
		require.Equal(t, map[string]any{"q": map[string]any{"type": "string"}}, params)
		require.Equal(t, []string{"q"}, required)
	})
}
