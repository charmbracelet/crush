package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// refusingCoordinator refuses calls the way the real coordinator does for a
// busy session, a session that was never compacted and an unknown agent.
type refusingCoordinator struct{ stubCoordinator }

func (*refusingCoordinator) Summarize(context.Context, string, string) error {
	return agent.ErrSessionBusy
}

func (*refusingCoordinator) SuggestCompactInstructions(context.Context, string) (string, error) {
	return "", nil
}

func (*refusingCoordinator) SummarizePreview(context.Context, string, string) (compaction.Preview, error) {
	return compaction.Preview{}, agent.ErrSessionBusy
}

func (*refusingCoordinator) RestoreSummarize(context.Context, string) error {
	return agent.ErrNoCompaction
}

func (*refusingCoordinator) SetMainAgent(name string) error {
	return fmt.Errorf("%w: %s", agent.ErrMainAgentNotFound, name)
}

// request sends a request through the server's router, as a client does.
func request(t *testing.T, c *controllerV1, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	req.Host = "localhost"
	rec := httptest.NewRecorder()
	c.server.Handler().ServeHTTP(rec, req)
	return rec
}

// TestClientMistakes verifies that a request which cannot work as sent answers
// a 4xx the API reference declares and says what is wrong with it.
func TestClientMistakes(t *testing.T) {
	t.Parallel()

	c, ws := newValidateWorkspace(t)
	ws.Cfg = config.NewTestStore(&config.Config{
		Options:   &config.Options{},
		Providers: csync.NewMapFrom(map[string]config.ProviderConfig{"p": {ID: "p", APIKey: "key"}}),
	})
	ws.Skills = skills.NewManager(nil, nil, nil)
	ws.MCPManager = mcp.NewManager(ws.Cfg)
	ws.LSPManager = lsp.NewManager(ws.Cfg)
	ws.AgentCoordinator = &refusingCoordinator{}
	c.server.installHandler()

	declared := map[string][]int{}
	for _, e := range c.endpoints() {
		declared[e.Method()+" "+e.Path()] = e.Errors()
	}

	const workspace = "/v1/workspaces/{id}"
	for _, tc := range []struct {
		name, method, path, query, body string
		want                            int
		message                         string
	}{
		{"empty prompt", "POST", "/agent", "", `{"session_id":"s"}`, 400, "prompt is empty"},
		{"prompt without a session", "POST", "/agent", "", `{"prompt":"hi"}`, 400, "session id is missing"},
		{"prompt of a malformed client", "POST", "/agent", "", `{"session_id":"s","prompt":"hi","client_id":"me"}`, 400, "client_id"},
		{"cancel for a malformed client", "POST", "/agent/sessions/{sid}/cancel", "client_id=me", "", 400, "client_id"},
		{"unknown agent", "POST", "/agent/main", "", `{"agent_id":"bogus"}`, 400, "main agent not found: bogus"},
		{"compact a busy session", "POST", "/agent/sessions/{sid}/summarize", "", "", 409, "currently processing"},
		{"preview on a busy session", "POST", "/agent/sessions/{sid}/summarize/preview", "", "", 409, "currently processing"},
		{"undo without a compaction", "DELETE", "/agent/sessions/{sid}/summarize", "", "", 400, "no compaction to undo"},
		{"record a read without a path", "POST", "/filetracker/read", "", `{"session_id":"s"}`, 400, "path is required"},
		{"last read without a path", "GET", "/filetracker/lastread", "session_id=s", "", 400, "path is required"},
		{"start an LSP without a path", "POST", "/lsps/start", "", `{}`, 400, "path is required"},
		{"unknown skill", "POST", "/skills/read", "", `{"skill_id":"bogus"}`, 400, "skill not found: bogus"},
		{"no skill", "POST", "/skills/read", "", `{}`, 400, "skill not found"},
		{"resource of an unknown MCP server", "POST", "/mcp/read-resource", "", `{"name":"bogus","uri":"x"}`, 409, "MCP client not found: bogus"},
		{"prompt of an unknown MCP server", "POST", "/mcp/get-prompt", "", `{"client_id":"bogus","prompt_id":"x"}`, 409, "MCP client not found: bogus"},
		{"sign in to an unknown MCP server", "POST", "/mcp/auth", "", `{"name":"bogus"}`, 409, "MCP client not found: bogus"},
		{"finish a sign-in that nobody started", "POST", "/mcp/finish-auth", "", `{"name":"bogus","url":"http://localhost:40704/callback?code=a&state=b"}`, 409, "no sign-in waits for this address"},
		{"model of an unknown type", "POST", "/config/model", "", `{"model_type":"medium","model":{"provider":"p","model":"m"}}`, 400, "model_type must be"},
		{"model without a provider", "POST", "/config/model", "", `{"model_type":"large","model":{"model":"m"}}`, 400, "provider and model are required"},
		{"refresh the login of an unknown provider", "POST", "/config/refresh-oauth", "", `{"provider_id":"bogus"}`, 400, "provider bogus not found"},
		{"refresh without a login", "POST", "/config/refresh-oauth", "", `{"provider_id":"p"}`, 400, "provider p does not have an OAuth token"},
		{"current session without a stream", "POST", "/current-session", "client_id=" + uuid.NewString(), `{"session_id":"s"}`, 409, "client not attached"},
		{"release without a client", "DELETE", "", "", "", 400, "client_id is required"},
		{"answer to an unknown host call", "POST", "/host-calls/{cid}", "client_id=" + uuid.NewString(), `{}`, 404, "no such host call"},
		{"terminal without a session", "POST", "/terminals", "", `{"command":"top"}`, 400, "session id is missing"},
		{"terminal in an unknown session", "POST", "/terminals", "", `{"session_id":"bogus"}`, 404, "session not found"},
		{"terminal of an impossible size", "POST", "/terminals", "", `{"session_id":"s","cols":5}`, 400, "5x24 is outside 20x5 to 500x200"},
		{"output of an unknown host call", "POST", "/host-calls/{cid}/output", "client_id=" + uuid.NewString(), `{}`, 404, "no such host call"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := strings.NewReplacer("{id}", ws.ID, "{sid}", "s").Replace(workspace + tc.path)
			rec := request(t, c, tc.method, path+"?"+tc.query, tc.body)
			require.Equal(t, tc.want, rec.Code, rec.Body.String())
			require.Contains(t, decodeErrorMessage(t, rec), tc.message)
			require.Contains(t, declared[tc.method+" "+workspace+tc.path], tc.want, "missing from the API reference")
		})
	}
}

// TestMissingSession verifies that the endpoints of a session answer 404 when
// it does not exist, and never in the words of a missing workspace: a client
// that reads "workspace not found" opens the workspace again.
func TestMissingSession(t *testing.T) {
	t.Parallel()

	c, ws := newValidateWorkspace(t)
	ws.Cfg = config.NewTestStore(&config.Config{Options: &config.Options{}})
	ws.MCPManager = mcp.NewManager(ws.Cfg)
	ws.AgentCoordinator = &stubCoordinator{}
	c.server.installHandler()

	clientID := uuid.NewString()
	for _, tc := range []struct{ method, path, body string }{
		{"DELETE", "/sessions/SID", ""},
		{"GET", "/sessions/SID/history", ""},
		{"GET", "/sessions/SID/messages", ""},
		{"GET", "/sessions/SID/messages/user", ""},
		{"GET", "/sessions/SID/filetracker/files", ""},
		{"POST", "/filetracker/read", `{"session_id":"SID","path":"/x"}`},
		{"GET", "/filetracker/lastread?path=/x&session_id=SID", ""},
		{"POST", "/agent/sessions/SID/model", `{"model":{"provider":"p","model":"m"}}`},
		{"POST", "/agent/sessions/SID/notes", `{"text":"remember"}`},
		{"PUT", "/sessions/SID/mcp?client_id=" + clientID, `{"servers":{"notes":{"type":"http","url":"http://localhost","disabled":true}}}`},
		{"PUT", "/sessions/SID/context", `{"system_prompt":"Be brief."}`},
		{"PUT", "/sessions/SID/host", `{"client_id":"` + clientID + `","ops":["read"]}`},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			t.Parallel()
			sess, err := ws.Sessions.Create(t.Context(), "exists")
			require.NoError(t, err)
			call := func(workspaceID, sessionID string) *httptest.ResponseRecorder {
				fill := strings.NewReplacer("SID", sessionID).Replace
				return request(t, c, tc.method, "/v1/workspaces/"+workspaceID+fill(tc.path), fill(tc.body))
			}

			rec := call(ws.ID, "missing")
			require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
			require.Regexp(t, "^session not found", decodeErrorMessage(t, rec))

			rec = call("missing", sess.ID)
			require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
			require.Regexp(t, "^workspace not found", decodeErrorMessage(t, rec))

			rec = call(ws.ID, sess.ID)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		})
	}

	// What a client set up is undone even once the session is deleted.
	for path, body := range map[string]string{
		"/mcp": `{}`, "/context": `{}`, "/host": `{"client_id":"` + clientID + `"}`,
	} {
		rec := request(t, c, "PUT", "/v1/workspaces/"+ws.ID+"/sessions/missing"+path, body)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}

	// The session is optional when looking up a read.
	rec := request(t, c, "GET", "/v1/workspaces/"+ws.ID+"/filetracker/lastread?path=/x", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}
