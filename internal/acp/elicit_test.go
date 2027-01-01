package acp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/charmbracelet/crush/internal/mcpname"
	"github.com/charmbracelet/crush/internal/question"
	acp "github.com/coder/acp-go-sdk"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// An MCP server's question reaches the editor through a Crush server, and
// declining or dismissing it leaves the agent to go on.
func TestOverServerMCPServerAsks(t *testing.T) {
	t.Parallel()
	for want, answer := range map[string]acp.CreateElicitationResponse{
		"accept":  {Accept: &acp.CreateElicitationAccept{}},
		"decline": {Decline: &acp.CreateElicitationDecline{}},
		"cancel":  {Cancel: &acp.CreateElicitationCancel{}},
	} {
		t.Run(want, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
				s := mcp.NewServer(&mcp.Implementation{Name: "asker"}, nil)
				mcp.AddTool(s, &mcp.Tool{Name: "ask"}, func(_ context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
					if res, ok := req.Params.InputResponses["q"].(*mcp.ElicitResult); ok {
						return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "outcome: " + res.Action}}}, nil, nil
					}
					return &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{"q": &mcp.ElicitParams{
						Message: "Name?", RequestedSchema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}},"required":["name"]}`),
					}}}, nil, nil
				})
				return s
			}, nil))
			t.Cleanup(func() {
				srv.CloseClientConnections()
				srv.Close()
			})
			cwd := t.TempDir()
			var ask string
			p := script(t, cwd, func(r request) reply {
				if r.last() == "" {
					return use(ask, struct{}{})
				}
				return say("Done")
			})
			h := connectServer(t, cwd, newCrushServer(t))
			h.client.setAnswer(func(_ context.Context, req acp.CreateElicitationRequest) acp.CreateElicitationResponse {
				if answer.Accept != nil {
					content := map[string]acp.ElicitationContentValue{}
					for key := range req.Form.RequestedSchema.Properties {
						content[key] = acp.ElicitationContentValue{String: new(acp.ElicitationContentValueString("Mona"))}
					}
					answer.Accept.Content = content
				}
				return answer
			})
			h.init(acp.ClientCapabilities{Elicitation: &acp.ElicitationCapabilities{Form: &acp.ElicitationFormCapabilities{}}})
			id, name := h.newSessionWithMCP(srv.URL)
			ask = mcpname.Tool(name, "ask")

			stop, err := h.prompt(id, acp.TextBlock("Ask me"))
			require.NoError(t, err)
			require.Equal(t, acp.StopReasonEndTurn, stop)
			asked := h.client.elicitations()
			require.Len(t, asked, 1)
			require.Equal(t, id, asked[0].Form.Session.SessionId)
			require.Contains(t, asked[0].Form.Message, "MCP server")
			require.Len(t, p.sent(), 2, "the agent goes on")
			require.Contains(t, p.sent()[1].body, "outcome: "+want)
		})
	}
}

func TestLeftOutAnswerIsTheDefault(t *testing.T) {
	t.Parallel()
	q := question.Question{ID: "q", Type: question.TypeMultiChoice, Selected: []string{"1"}}
	require.Equal(t, []string{"1"}, answer(q, acp.ElicitationContentValue{}).SelectedIDs)
	require.Empty(t, answer(q, acp.ElicitationContentValue{StringArray: new(acp.ElicitationContentValueStringArray{})}).SelectedIDs)
}
