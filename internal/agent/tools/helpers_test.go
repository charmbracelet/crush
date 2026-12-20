package tools

import (
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"strings"
	"testing"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"github.com/stretchr/testify/require"
)

// testResponse is the v1-shaped view of a v2 (Result, error) pair that
// tests assert against. It mirrors how the agent folds an error into an
// error tool result.
type testResponse struct {
	Content  string
	IsError  bool
	Metadata string
	StopTurn bool
	Type     string
}

func asTestResponse(res fantasyagent.Result, err error) testResponse {
	r := testResponse{
		Content:  resultText(res),
		IsError:  err != nil,
		StopTurn: res.Halt || errors.Is(err, fantasyagent.ErrHalt),
	}
	if r.IsError && r.Content == "" && err != nil {
		r.Content = err.Error()
	}
	if meta, ok := res.Meta.(string); ok {
		r.Metadata = meta
	}
	for _, part := range res.Parts {
		if part.Kind == fantasy.PartFile && part.File != nil {
			if strings.HasPrefix(part.File.MediaType, "image/") {
				r.Type = "image"
			} else {
				r.Type = "media"
			}
			break
		}
	}
	if r.Type == "" {
		r.Type = "text"
	}
	return r
}

// newToolCall builds a call with the given JSON input. input may be a
// string, []byte or a value that marshals to JSON.
func newToolCall(id, name string, input any) fantasy.ToolCall {
	var raw []byte
	switch v := input.(type) {
	case nil:
		raw = []byte("{}")
	case string:
		raw = []byte(v)
	case []byte:
		raw = v
	default:
		var err error
		raw, err = json.Marshal(v)
		if err != nil {
			panic(err)
		}
	}
	return fantasy.ToolCall{ID: id, Name: name, Input: jsontext.Value(raw)}
}

// toolSchemaParams returns the properties and required names of a tool's
// schema.
func toolSchemaParams(t *testing.T, tool fantasyagent.Tool) (map[string]any, []string) {
	t.Helper()
	var doc struct {
		Properties map[string]any `json:"properties"`
		Required   []string       `json:"required"`
	}
	require.NoError(t, json.Unmarshal(tool.Schema, &doc))
	if doc.Properties == nil {
		doc.Properties = map[string]any{}
	}
	return doc.Properties, doc.Required
}
