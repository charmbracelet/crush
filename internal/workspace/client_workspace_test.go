package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/client"
	"github.com/charmbracelet/crush/internal/client/clienttest"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/charmbracelet/crush/internal/version"
	"github.com/charmbracelet/x/powernap/pkg/lsp/protocol"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestProtoToMessageToolResult ensures that ToolResult metadata,
// data, and MIME type survive the conversion from proto on the
// client. Without these fields the TUI cannot render rich tool
// output (e.g. syntax-highlighted code from view, diffs from edit,
// images, etc.) and falls back to the raw LLM-facing string.
func TestProtoToMessageToolResult(t *testing.T) {
	t.Parallel()

	src := proto.Message{
		ID:   "m1",
		Role: proto.Tool,
		Parts: []proto.ContentPart{
			proto.ToolResult{
				ToolCallID: "call-1",
				Name:       "view",
				Content:    "<file>\n  1| hi\n</file>",
				Data:       "base64data",
				MIMEType:   "image/png",
				Metadata:   `{"file_path":"/tmp/x","content":"hi"}`,
				IsError:    false,
				Outcome:    "interrupted",
			},
		},
	}

	got := protoToMessage(src)
	require.Len(t, got.Parts, 1)
	tr, ok := got.Parts[0].(message.ToolResult)
	require.True(t, ok, "expected message.ToolResult, got %T", got.Parts[0])
	require.Equal(t, "call-1", tr.ToolCallID)
	require.Equal(t, "view", tr.Name)
	require.Equal(t, "<file>\n  1| hi\n</file>", tr.Content)
	require.Equal(t, "base64data", tr.Data)
	require.Equal(t, "image/png", tr.MIMEType)
	require.Equal(t, `{"file_path":"/tmp/x","content":"hi"}`, tr.Metadata)
	require.False(t, tr.IsError)
	require.Equal(t, message.ToolResultOutcomeInterrupted, tr.Outcome)
}

// TestProtoToMessagePrismModel ensures the Prism-routed model fields survive
// the conversion from proto. Without them the client TUI cannot show which
// model actually served each turn on Hyper's model router.
func TestProtoToMessagePrismModel(t *testing.T) {
	t.Parallel()

	src := proto.Message{
		ID:                   "m1",
		Role:                 proto.Assistant,
		Model:                "prism-model",
		Provider:             "hyper",
		PrismModelID:         "prism-42",
		PrismModelName:       "GLM 5.3",
		PrismModelEffortID:   "high",
		PrismModelEffortName: "High",

		PrismHypercreditSavings: protoPtrFloat(1.5),
		PrismDollarSavings:      protoPtrFloat(0.002),
	}

	got := protoToMessage(src)
	require.Equal(t, "prism-42", got.PrismModelID)
	require.Equal(t, "GLM 5.3", got.PrismModelName)
	require.Equal(t, "high", got.PrismModelEffortID)
	require.Equal(t, "High", got.PrismModelEffortName)
	require.NotNil(t, got.PrismHypercreditSavings)
	require.Equal(t, 1.5, *got.PrismHypercreditSavings)
	require.NotNil(t, got.PrismDollarSavings)
	require.Equal(t, 0.002, *got.PrismDollarSavings)
}

func protoPtrFloat(v float64) *float64 { return &v }

// TestClientWorkspace_ShouldOnboard verifies that the client reports the
// onboarding flag from the server's workspace snapshot, so clients stay in
// the same fresh-install flow as local mode.
func TestClientWorkspace_ShouldOnboard(t *testing.T) {
	t.Parallel()

	t.Run("fresh install", func(t *testing.T) {
		t.Parallel()

		w := NewClientWorkspace(nil, proto.Workspace{ID: "ws-1", ShouldOnboard: true})
		require.True(t, w.ShouldOnboard())
	})

	t.Run("already onboarded", func(t *testing.T) {
		t.Parallel()

		w := NewClientWorkspace(nil, proto.Workspace{ID: "ws-1"})
		require.False(t, w.ShouldOnboard())
	})
}

// TestClientWorkspace_PermissionGrantMapping verifies that
// PermissionGrant on the ClientWorkspace serializes a one-time grant
// (proto.PermissionAllow) and PermissionGrantPersistent serializes a
// persistent grant (proto.PermissionAllowForSession). A swap between
// these two would silently flip "allow once" into "remember for the
// session", and vice versa, so we pin the wire mapping here.
func TestClientWorkspace_PermissionGrantMapping(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		call func(*ClientWorkspace, permission.PermissionRequest)
		want proto.PermissionAction
	}{
		{
			name: "Grant -> PermissionAllow",
			call: func(w *ClientWorkspace, p permission.PermissionRequest) {
				w.PermissionGrant(p)
			},
			want: proto.PermissionAllow,
		},
		{
			name: "GrantPersistent -> PermissionAllowForSession",
			call: func(w *ClientWorkspace, p permission.PermissionRequest) {
				w.PermissionGrantPersistent(p)
			},
			want: proto.PermissionAllowForSession,
		},
		{
			name: "Deny -> PermissionDeny",
			call: func(w *ClientWorkspace, p permission.PermissionRequest) {
				w.PermissionDeny(p)
			},
			want: proto.PermissionDeny,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var got proto.PermissionGrant
			srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, http.MethodPost, r.Method)
				require.Equal(t, "/v1/workspaces/ws-1/permissions/grant", r.URL.Path)
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				require.NoError(t, json.Unmarshal(body, &got))
				require.NoError(t, json.NewEncoder(w).Encode(proto.PermissionGrantResponse{Resolved: true}))
			}))
			defer srv.Close()

			u, err := url.Parse(srv.URL)
			require.NoError(t, err)
			c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
			require.NoError(t, err)

			ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})

			perm := permission.PermissionRequest{
				ID:          "req-1",
				SessionID:   "sess-1",
				ToolCallID:  "tc-1",
				ToolName:    "tool",
				Description: "do thing",
				Action:      "act",
				Path:        "/tmp/p",
				Params:      `{"repo":"charmbracelet/crush"}`,
			}
			tc.call(ws, perm)

			require.Equal(t, tc.want, got.Action)
			require.Equal(t, "req-1", got.Permission.ID)
			require.Equal(t, "sess-1", got.Permission.SessionID)
			require.Equal(t, "tc-1", got.Permission.ToolCallID)
			require.Equal(t, "tool", got.Permission.ToolName)
			require.Equal(t, "act", got.Permission.Action)
			require.Equal(t, "/tmp/p", got.Permission.Path)
			// Older servers reject an MCP tool's string params.
			require.Nil(t, got.Permission.Params)
		})
	}
}

// TestProtoToSkillStates verifies that the wire representation of skill
// discovery states reconstructs identical values on the client,
// including synthetic errors derived from Error strings.
func TestProtoToSkillStates(t *testing.T) {
	t.Parallel()

	in := []proto.SkillState{
		{Name: "ok", Path: "/p/ok", State: proto.SkillStateNormal},
		{Name: "broken", Path: "/p/broken", State: proto.SkillStateError, Error: "bad frontmatter"},
	}

	got := protoToSkillStates(in)
	require.Len(t, got, 2)
	require.Equal(t, "ok", got[0].Name)
	require.Equal(t, skills.StateNormal, got[0].State)
	require.NoError(t, got[0].Err)
	require.Equal(t, "broken", got[1].Name)
	require.Equal(t, skills.StateError, got[1].State)
	require.EqualError(t, got[1].Err, "bad frontmatter")
}

// TestTranslateEvent_Skills verifies that an incoming proto.SkillsEvent
// is converted into pubsub.Event[skills.Event] and that the
// client-process skill cache is updated as a side effect, so callers
// reading skills.GetLatestStates see fresh data after each delta.
func TestTranslateEvent_Skills(t *testing.T) {
	// Not parallel - touches the package-level skills cache via the
	// manager constructed with WithGlobalMirror.
	prev := skills.GetLatestStates()
	t.Cleanup(func() { skills.SetLatestStates(prev) })

	skills.SetLatestStates(nil)

	w := NewClientWorkspace(nil, proto.Workspace{})
	ev := pubsub.Event[proto.SkillsEvent]{
		Type: pubsub.UpdatedEvent,
		Payload: proto.SkillsEvent{
			States: []proto.SkillState{
				{Name: "from-server", Path: "/p", State: proto.SkillStateNormal},
			},
		},
	}

	out := w.translateEvent(ev)
	got, ok := out.(pubsub.Event[skills.Event])
	require.True(t, ok, "expected pubsub.Event[skills.Event], got %T", out)
	require.Len(t, got.Payload.States, 1)
	require.Equal(t, "from-server", got.Payload.States[0].Name)

	// Manager (with WithGlobalMirror) propagated to the package cache.
	cached := skills.GetLatestStates()
	require.Len(t, cached, 1)
	require.Equal(t, "from-server", cached[0].Name)
}

// TestTranslateEvent_MCPChannel verifies the client reconstructs a channel
// push from the wire with its type and rendered <channel> body intact, so the
// TUI's channel handler fires in client/server mode.
func TestTranslateEvent_MCPChannel(t *testing.T) {
	t.Parallel()

	w := NewClientWorkspace(nil, proto.Workspace{})
	ev := pubsub.Event[proto.MCPEvent]{
		Type: pubsub.CreatedEvent,
		Payload: proto.MCPEvent{
			Type:           proto.MCPEventChannelMessage,
			Name:           "webhook",
			ChannelMessage: `<channel source="webhook">build failed</channel>`,
		},
	}

	out := w.translateEvent(ev)
	got, ok := out.(pubsub.Event[mcp.Event])
	require.True(t, ok, "expected pubsub.Event[mcp.Event], got %T", out)
	require.Equal(t, mcp.EventChannelMessage, got.Payload.Type)
	require.Equal(t, "webhook", got.Payload.Name)
	require.Equal(t, `<channel source="webhook">build failed</channel>`, got.Payload.ChannelMessage)
}

// TestNewClientWorkspace_SeedsSkillsCache verifies that the snapshot in
// proto.Workspace.Skills populates the package-level cache the TUI
// reads at construction time, eliminating the race between TUI startup
// and the first SSE event.
func TestNewClientWorkspace_SeedsSkillsCache(t *testing.T) {
	// Not parallel - touches the package-level skills cache.
	prev := skills.GetLatestStates()
	t.Cleanup(func() { skills.SetLatestStates(prev) })

	skills.SetLatestStates(nil)

	_ = NewClientWorkspace(nil, proto.Workspace{
		Skills: []proto.SkillState{
			{Name: "seeded", Path: "/p", State: proto.SkillStateNormal},
		},
	})

	got := skills.GetLatestStates()
	require.Len(t, got, 1)
	require.Equal(t, "seeded", got[0].Name)
}

// TestSessionConversionKeepsEstimatedUsage verifies that the flag marking a
// session's usage as estimated survives the trip from the server, so the TUI
// can mark the numbers as estimates.
func TestSessionConversionKeepsEstimatedUsage(t *testing.T) {
	t.Parallel()

	in := proto.Session{ID: "s1", PromptTokens: 10, EstimatedUsage: true}
	require.True(t, protoToSession(in).EstimatedUsage)
}

// TestTranslateEvent_HostTheme verifies that host theme events reach the
// TUI as HostThemeEvent: the theme for an update, nil for a clear.
func TestTranslateEvent_HostTheme(t *testing.T) {
	t.Parallel()

	w := NewClientWorkspace(nil, proto.Workspace{})
	theme := &proto.HostTheme{Name: "charmtone-dark", Palette: map[string]string{"primary": "#6B50FF"}}

	out := w.translateEvent(pubsub.Event[proto.HostThemeState]{
		Type:    pubsub.UpdatedEvent,
		Payload: proto.HostThemeState{WorkspaceID: "ws1", Theme: theme},
	})
	got, ok := out.(HostThemeEvent)
	require.True(t, ok, "expected HostThemeEvent, got %T", out)
	require.Same(t, theme, got.Theme)

	out = w.translateEvent(pubsub.Event[proto.HostThemeState]{
		Type:    pubsub.DeletedEvent,
		Payload: proto.HostThemeState{WorkspaceID: "ws1"},
	})
	got, ok = out.(HostThemeEvent)
	require.True(t, ok, "expected HostThemeEvent, got %T", out)
	require.Nil(t, got.Theme)
}

// TestTranslateEvent_UnusedEventsAreQuiet verifies that the events the TUI
// has no use for are dropped without a warning: the server sends them
// whenever any client switches sessions, a prompt is queued or started, or a
// terminal the server runs changes.
func TestTranslateEvent_UnusedEventsAreQuiet(t *testing.T) {
	var logs strings.Builder
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	w := NewClientWorkspace(nil, proto.Workspace{})
	require.Nil(t, w.translateEvent(pubsub.Event[proto.ClientSession]{
		Type:    pubsub.UpdatedEvent,
		Payload: proto.ClientSession{ClientID: "c1", SessionID: "s1"},
	}))
	require.Nil(t, w.translateEvent(pubsub.Event[proto.PromptQueue]{
		Type:    pubsub.UpdatedEvent,
		Payload: proto.PromptQueue{SessionID: "s1", Count: 1, Prompts: []string{"p"}},
	}))
	require.Nil(t, w.translateEvent(pubsub.Event[proto.Terminal]{
		Type:    pubsub.CreatedEvent,
		Payload: proto.Terminal{ID: "001", SessionID: "s1"},
	}))
	require.Empty(t, logs.String())
}

func TestTranslateReauthenticateEvent(t *testing.T) {
	t.Parallel()

	event := pubsub.Event[proto.AgentEvent]{
		Type:    pubsub.CreatedEvent,
		Payload: proto.AgentEvent{Type: proto.AgentEventType(notify.TypeReAuthenticate), ProviderID: "example"},
	}
	w := NewClientWorkspace(nil, proto.Workspace{})
	out := w.translateEvent(event).(pubsub.Event[notify.Notification])
	require.Equal(t, notify.TypeReAuthenticate, out.Payload.Type)
	require.Equal(t, "example", out.Payload.ProviderID)
}

// TestTranslateEvent_UpdateAvailable verifies that an incoming
// proto.UpdateAvailable event is converted back into the
// app.UpdateAvailableMsg that the TUI expects, so client/server mode
// shows the same update notification as local mode.
func TestTranslateEvent_UpdateAvailable(t *testing.T) {
	t.Parallel()

	w := NewClientWorkspace(nil, proto.Workspace{})
	ev := pubsub.Event[proto.UpdateAvailable]{
		Type: pubsub.UpdatedEvent,
		Payload: proto.UpdateAvailable{
			CurrentVersion: "1.0.0",
			LatestVersion:  "1.1.0",
			IsDevelopment:  true,
		},
	}

	out := w.translateEvent(ev)
	got, ok := out.(app.UpdateAvailableMsg)
	require.True(t, ok, "expected app.UpdateAvailableMsg, got %T", out)
	require.Equal(t, "1.0.0", got.CurrentVersion)
	require.Equal(t, "1.1.0", got.LatestVersion)
	require.True(t, got.IsDevelopment)
}

func TestClientWorkspaceListMCPPrompts(t *testing.T) {
	t.Parallel()

	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/workspaces/ws-1/mcp/prompts", r.URL.Path)
		require.NoError(t, json.NewEncoder(w).Encode([]proto.MCPPrompt{
			{
				ID:       "server:review",
				PromptID: "review",
				ClientID: "server",
				Arguments: []proto.MCPPromptArgument{
					{ID: "focus", Title: "Focus", Required: true},
				},
			},
		}))
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)
	workspace := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})

	got, err := workspace.ListMCPPrompts(t.Context())
	require.NoError(t, err)
	require.Equal(t, []commands.MCPPrompt{
		{
			ID:       "server:review",
			PromptID: "review",
			ClientID: "server",
			Arguments: []commands.Argument{
				{ID: "focus", Title: "Focus", Required: true},
			},
		},
	}, got)
}

// TestClientWorkspaceListCustomCommands checks the custom commands come from
// the server, and are read from this machine only for a server that predates
// listing them.
func TestClientWorkspaceListCustomCommands(t *testing.T) {
	t.Parallel()

	dataDir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dataDir, "commands"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, "commands", "local.md"), []byte("Local."), 0o644))

	list := func(t *testing.T, handler http.HandlerFunc) ([]commands.CustomCommand, error) {
		t.Helper()
		srv := clienttest.NewServer(handler)
		t.Cleanup(srv.Close)
		u, err := url.Parse(srv.URL)
		require.NoError(t, err)
		c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
		require.NoError(t, err)
		workspace := NewClientWorkspace(c, proto.Workspace{
			ID:     "ws-1",
			Config: &config.Config{Options: &config.Options{DataDirectory: dataDir}},
		})
		return workspace.ListCustomCommands(t.Context())
	}

	got, err := list(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/workspaces/ws-1/commands" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode([]proto.CustomCommand{{
			ID:        "project:fix",
			Content:   "Fix $ISSUE.",
			Arguments: []proto.MCPPromptArgument{{ID: "ISSUE", Title: "ISSUE", Required: true}},
		}})
	})
	require.NoError(t, err)
	require.Equal(t, []commands.CustomCommand{{
		ID:        "project:fix",
		Name:      "project:fix",
		Content:   "Fix $ISSUE.",
		Arguments: []commands.Argument{{ID: "ISSUE", Title: "ISSUE", Required: true}},
	}}, got)

	got, err = list(t, http.NotFound)
	require.NoError(t, err)
	require.Equal(t, []commands.CustomCommand{{ID: "project:local", Name: "project:local", Content: "Local."}}, got)

	_, err = list(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(proto.Error{Message: "workspace not found"})
	})
	require.ErrorContains(t, err, "workspace not found")
}

// A '!' command that starts a session must tell the server so, or the
// session is never titled.
func TestClientWorkspaceRunShellCommandSendsFirstMessage(t *testing.T) {
	t.Parallel()

	got := make(chan proto.ShellCommandRequest, 1)
	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req proto.ShellCommandRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		got <- req
		_ = json.NewEncoder(w).Encode(proto.ShellCommandResponse{})
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)
	workspace := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})

	_, err = workspace.AgentRunShellCommand(t.Context(), "s1", "ls", 80, nil, true)
	require.NoError(t, err)
	require.Equal(t, proto.ShellCommandRequest{Command: "ls", TermWidth: 80, IsFirstMessage: true}, <-got)
}

func TestClientWorkspaceMCPResources(t *testing.T) {
	t.Parallel()

	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/workspaces/ws-1/mcp/resources" || r.URL.Query().Get("session_id") != "sess-1" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string][]proto.MCPResource{
			"docs": {{URI: "file:///a.md", Name: "a", Title: "A", Description: "First", MIMEType: "text/markdown"}},
		})
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)

	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})
	ws.lastSession = "sess-1"
	require.Equal(t, map[string][]*mcp.Resource{
		"docs": {{URI: "file:///a.md", Name: "a", Title: "A", Description: "First", MIMEType: "text/markdown"}},
	}, ws.MCPResources())
	require.Empty(t, NewClientWorkspace(c, proto.Workspace{ID: "gone"}).MCPResources())
}

func TestClientWorkspaceListMCPPromptsServerError(t *testing.T) {
	t.Parallel()

	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)
	workspace := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})

	_, err = workspace.ListMCPPrompts(t.Context())
	require.Error(t, err)
	require.Contains(t, err.Error(), "status code 500")
}

// The diagnostic counts come from the server's cached counts, so the full
// diagnostics are never fetched only to be counted.
func TestClientWorkspace_LSPGetDiagnosticCounts(t *testing.T) {
	t.Parallel()

	var paths []string
	var mu sync.Mutex
	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		require.Equal(t, "/v1/workspaces/ws-1/lsps/gopls/diagnostic-counts", r.URL.Path)
		require.NoError(t, json.NewEncoder(w).Encode(proto.LSPDiagnosticCounts{
			Error: 3, Warning: 2, Information: 1, Hint: 4,
		}))
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)
	workspace := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})

	require.Equal(t, lsp.DiagnosticCounts{Error: 3, Warning: 2, Information: 1, Hint: 4},
		workspace.LSPGetDiagnosticCounts("gopls"))
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, paths, 1)
}

// A server predating the counts endpoint answers 404 for it; the counts
// then come from its full diagnostics, as before.
func TestClientWorkspace_LSPGetDiagnosticCountsOlderServer(t *testing.T) {
	t.Parallel()

	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/workspaces/ws-1/lsps/gopls/diagnostics" {
			http.NotFound(w, r)
			return
		}
		require.NoError(t, json.NewEncoder(w).Encode(map[protocol.DocumentURI][]protocol.Diagnostic{
			"file:///a.go": {
				{Severity: protocol.SeverityError},
				{Severity: protocol.SeverityWarning},
			},
			"file:///b.go": {
				{Severity: protocol.SeverityError},
				{Severity: protocol.SeverityHint},
			},
		}))
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)
	workspace := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})

	require.Equal(t, lsp.DiagnosticCounts{Error: 2, Warning: 1, Hint: 1},
		workspace.LSPGetDiagnosticCounts("gopls"))
}

// TestClientWorkspace_MCPGetStatesTimeout pins the probe deadline: a hung
// server must not wedge MCPGetStates (and with it the UI's in-flight
// refresh flag, freezing every later MCP refresh) forever. The fetch gives
// up at mcpStatesTimeout and reports nil states.
func TestClientWorkspace_MCPGetStatesTimeout(t *testing.T) {
	t.Parallel()

	// The handler never answers; it unblocks when the client's deadline
	// cancels the request.
	srv := clienttest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()

	orig := mcpStatesTimeout
	mcpStatesTimeout = 50 * time.Millisecond
	t.Cleanup(func() { mcpStatesTimeout = orig })

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)
	workspace := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})

	start := time.Now()
	require.Nil(t, workspace.MCPGetStates())
	require.Less(t, time.Since(start), 5*time.Second,
		"the probe must give up at its deadline instead of hanging")
}

// TestClientWorkspace_ReconnectsOnStreamDrop verifies that the event
// subscription loop reconnects after the SSE stream drops instead of
// leaving the TUI permanently orphaned (which surfaced as a stuck
// "coder agent is offline"), and that Shutdown stops the loop.
func TestClientWorkspace_ReconnectsOnStreamDrop(t *testing.T) {
	// Shrink the backoff so several reconnects happen quickly.
	origInitial, origMax := sseReconnectInitialBackoff, sseReconnectMaxBackoff
	sseReconnectInitialBackoff = 5 * time.Millisecond
	sseReconnectMaxBackoff = 20 * time.Millisecond
	t.Cleanup(func() {
		sseReconnectInitialBackoff = origInitial
		sseReconnectMaxBackoff = origMax
	})

	var subscribes atomic.Int32
	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/events") {
			// Any other bookkeeping call (e.g. GetWorkspace) just
			// gets an empty OK; the test only cares about the stream.
			w.WriteHeader(http.StatusOK)
			return
		}
		subscribes.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		// Drop the stream immediately so the client must reconnect.
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)

	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})

	done := make(chan struct{})
	go func() {
		ws.runSubscription(func(tea.Msg) {})
		close(done)
	}()

	// The loop must reconnect several times as the server keeps
	// dropping the stream.
	require.Eventually(t, func() bool { return subscribes.Load() >= 3 },
		2*time.Second, 5*time.Millisecond,
		"subscription loop should reconnect after the stream drops")

	// Shutdown cancels the subscription context; the loop must return.
	ws.Shutdown()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("runSubscription did not return after Shutdown")
	}
}

// TestClientWorkspace_SubscriptionStopsWhenServerDown verifies the
// reconnect loop does not spin forever after Shutdown even when it can
// never connect (server unreachable).
func TestClientWorkspace_SubscriptionStopsWhenServerDown(t *testing.T) {
	origInitial, origMax := sseReconnectInitialBackoff, sseReconnectMaxBackoff
	sseReconnectInitialBackoff = 5 * time.Millisecond
	sseReconnectMaxBackoff = 20 * time.Millisecond
	t.Cleanup(func() {
		sseReconnectInitialBackoff = origInitial
		sseReconnectMaxBackoff = origMax
	})

	// Port 1 is not listening: SubscribeEvents fails on every attempt.
	c, err := client.NewClient(t.TempDir(), "tcp", "127.0.0.1:1")
	require.NoError(t, err)
	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})

	done := make(chan struct{})
	go func() {
		ws.runSubscription(func(tea.Msg) {})
		close(done)
	}()

	// Let it retry a few times, then shut down.
	time.Sleep(30 * time.Millisecond)
	ws.Shutdown()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("runSubscription did not return after Shutdown while server was down")
	}
}

// TestClientWorkspace_AgentReadyErr distinguishes a server that reports
// an uninitialized agent from a server that cannot be reached, so the UI
// can show an actionable message instead of a blanket "agent offline".
func TestClientWorkspace_AgentReadyErr(t *testing.T) {
	t.Parallel()

	t.Run("ready", func(t *testing.T) {
		t.Parallel()
		ws := agentInfoWorkspace(t, proto.AgentInfo{IsReady: true})
		require.NoError(t, ws.AgentReadyErr())
		require.True(t, ws.AgentIsReady())
	})

	t.Run("not initialized", func(t *testing.T) {
		t.Parallel()
		ws := agentInfoWorkspace(t, proto.AgentInfo{IsReady: false})
		err := ws.AgentReadyErr()
		require.ErrorIs(t, err, ErrAgentNotInitialized)
		require.NotErrorIs(t, err, ErrServerUnreachable)
		require.False(t, ws.AgentIsReady())
	})

	t.Run("server unreachable", func(t *testing.T) {
		t.Parallel()
		c, err := client.NewClient(t.TempDir(), "tcp", "127.0.0.1:1")
		require.NoError(t, err)
		ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})
		readyErr := ws.AgentReadyErr()
		require.ErrorIs(t, readyErr, ErrServerUnreachable)
		require.NotErrorIs(t, readyErr, ErrAgentNotInitialized)
		require.False(t, ws.AgentIsReady())
	})
}

// The TUI's busy probe reads the shared main agent from the agent info it
// already fetches for the model, so following another client's switch to
// plan mode costs no extra request.
func TestClientWorkspace_AgentModelReportsMainAgent(t *testing.T) {
	t.Parallel()
	ws := agentInfoWorkspace(t, proto.AgentInfo{IsReady: true, MainAgent: config.AgentPlan})
	require.Equal(t, config.AgentPlan, ws.AgentModel().Agent)
}

// AgentStatus answers readiness, busy state and model from one agent info
// request rather than one request each.
func TestClientWorkspace_AgentStatus(t *testing.T) {
	t.Parallel()

	t.Run("ready", func(t *testing.T) {
		t.Parallel()
		var requests atomic.Int32
		srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			require.Equal(t, "/v1/workspaces/ws-1/agent", r.URL.Path)
			require.NoError(t, json.NewEncoder(w).Encode(proto.AgentInfo{
				IsReady: true, IsBusy: true, MainAgent: config.AgentPlan,
			}))
		}))
		t.Cleanup(srv.Close)
		u, err := url.Parse(srv.URL)
		require.NoError(t, err)
		c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
		require.NoError(t, err)
		ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})

		st := ws.AgentStatus()
		require.NoError(t, st.ReadyErr)
		require.True(t, st.Busy)
		require.Equal(t, config.AgentPlan, st.Model.Agent)
		require.Equal(t, int32(1), requests.Load())
	})

	t.Run("not initialized", func(t *testing.T) {
		t.Parallel()
		ws := agentInfoWorkspace(t, proto.AgentInfo{IsReady: false, IsBusy: true})
		st := ws.AgentStatus()
		require.ErrorIs(t, st.ReadyErr, ErrAgentNotInitialized)
		require.False(t, st.Busy)
	})

	t.Run("server unreachable", func(t *testing.T) {
		t.Parallel()
		c, err := client.NewClient(t.TempDir(), "tcp", "127.0.0.1:1")
		require.NoError(t, err)
		ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})
		require.ErrorIs(t, ws.AgentStatus().ReadyErr, ErrServerUnreachable)
	})
}

// agentInfoWorkspace returns a ClientWorkspace whose server answers the
// agent-info endpoint with the given info.
func agentInfoWorkspace(t *testing.T, info proto.AgentInfo) *ClientWorkspace {
	t.Helper()
	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/workspaces/ws-1/agent", r.URL.Path)
		require.NoError(t, json.NewEncoder(w).Encode(info))
	}))
	t.Cleanup(srv.Close)

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)
	return NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})
}

// -- Workspace recovery --
//
// The bug these cover: the reconnect loop retried SubscribeEvents with
// the workspace ID captured at startup, forever. Once the server no
// longer knew that ID — because the workspace was torn down under the
// client, or the server was replaced — every retry and every other
// request answered 404 permanently, and a sibling session kept the
// server (and its 404s) alive.

// recoveryServer is a scripted server for the recovery tests. It 404s
// event subscriptions for stale workspace IDs, mints a new ID on create,
// and records what the client did.
type recoveryServer struct {
	mu sync.Mutex
	// liveID is the only workspace ID whose event stream is served.
	liveID string
	// nextID names the workspace the next create hands back.
	nextID string
	// createErr, when set, fails creates instead of serving them.
	createErr func() int
	// hangUpOnCreate drops the connection mid-response so the client
	// never learns the ID of a workspace the server did register.
	hangUpOnCreate bool

	// hostTheme is the host theme the theme endpoint reports.
	hostTheme *proto.HostTheme
	// abortStreams kills each event stream mid-response, as a server
	// that dies does, instead of ending it cleanly.
	abortStreams bool
	// config is the config creates report; a configured one makes
	// recovery initialize the agent.
	config *config.Config
	// permissionMode is the permission mode workspace reads report.
	permissionMode proto.WorkspacePermissionMode
	// refuseMode fails requests to set the permission mode.
	refuseMode bool

	creates      int
	createReqs   []proto.Workspace
	streams      int
	sessionPosts []string
	retired      []string
	deleted      []string
	// agentCalls logs agent calls as "<call> <id> [<agent>]".
	agentCalls []string
}

func (s *recoveryServer) start(t *testing.T) *client.Client {
	t.Helper()
	srv := clienttest.NewServer(s.handler(t))
	t.Cleanup(srv.Close)

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)
	return c
}

// handler serves the scripted API, so a test can put it on any listener.
func (s *recoveryServer) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/workspaces":
			s.creates++
			var req proto.Workspace
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			s.createReqs = append(s.createReqs, req)
			if s.createErr != nil {
				http.Error(w, "no", s.createErr())
				return
			}
			if s.hangUpOnCreate {
				// Register the workspace, then hang up before the client
				// can read the ID. This is the case no amount of client
				// bookkeeping can name.
				s.liveID = s.nextID
				panic(http.ErrAbortHandler)
			}
			s.liveID = s.nextID
			require.NoError(t, json.NewEncoder(w).Encode(proto.Workspace{
				ID: s.liveID, Path: "/tmp/recover", Config: s.config,
			}))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/clients/"):
			s.retired = append(s.retired, strings.TrimPrefix(r.URL.Path, "/v1/clients/"))
			s.liveID = ""
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/workspaces/"):
			s.deleted = append(s.deleted, strings.TrimPrefix(r.URL.Path, "/v1/workspaces/"))
		case strings.HasSuffix(r.URL.Path, "/current-session"):
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/workspaces/"), "/current-session")
			if id != s.liveID {
				http.Error(w, "workspace not found", http.StatusNotFound)
				return
			}
			var req proto.CurrentSession
			// A client shutting down may cancel the request mid-body.
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				return
			}
			s.sessionPosts = append(s.sessionPosts, req.SessionID)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/theme"):
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/workspaces/"), "/theme")
			if id != s.liveID {
				http.Error(w, "workspace not found", http.StatusNotFound)
				return
			}
			require.NoError(t, json.NewEncoder(w).Encode(proto.HostThemeState{
				WorkspaceID: id, Theme: s.hostTheme,
			}))
		case strings.HasSuffix(r.URL.Path, "/permissions/mode"):
			if s.refuseMode {
				http.Error(w, "no", http.StatusInternalServerError)
				return
			}
			var req proto.PermissionSetModeRequest
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			s.permissionMode = req.Mode
		case strings.Contains(r.URL.Path, "/agent/"):
			id, call, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/v1/workspaces/"), "/")
			if id != s.liveID {
				http.Error(w, "workspace not found", http.StatusNotFound)
				return
			}
			var req proto.AgentSetMainRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			s.agentCalls = append(s.agentCalls, strings.TrimSpace(call+" "+id+" "+req.AgentID))
		case strings.HasSuffix(r.URL.Path, "/events"):
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/workspaces/"), "/events")
			if id != s.liveID {
				http.Error(w, "workspace not found", http.StatusNotFound)
				return
			}
			s.streams++
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			if s.abortStreams {
				panic(http.ErrAbortHandler)
			}
			// Drop the stream so the loop keeps cycling.
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/workspaces/") &&
			!strings.Contains(strings.TrimPrefix(r.URL.Path, "/v1/workspaces/"), "/"):
			id := strings.TrimPrefix(r.URL.Path, "/v1/workspaces/")
			if id != s.liveID {
				http.Error(w, "workspace not found", http.StatusNotFound)
				return
			}
			require.NoError(t, json.NewEncoder(w).Encode(proto.Workspace{
				ID: id, Path: "/tmp/recover", PermissionMode: s.permissionMode,
			}))
		default:
			w.WriteHeader(http.StatusOK)
		}
	})
}

func (s *recoveryServer) snapshot(f func(*recoveryServer)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s)
}

// connectionRecorder collects the ConnectionEvents the subscription loop
// reports to the UI.
type connectionRecorder struct {
	mu     sync.Mutex
	events []ConnectionEvent
}

func (r *connectionRecorder) send(msg tea.Msg) {
	ev, ok := msg.(ConnectionEvent)
	if !ok {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, ev)
}

func (r *connectionRecorder) states() []ConnectionState {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]ConnectionState, len(r.events))
	for i, ev := range r.events {
		out[i] = ev.State
	}
	return out
}

func (r *connectionRecorder) sawStuck() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ev := range r.events {
		if ev.Stuck {
			return true
		}
	}
	return false
}

// TestRecreateArgs_KeepsPromptOverrides verifies that re-registering a
// workspace the server lost asks for the --prompt overrides the client
// started with, so the agent does not silently fall back to the built-in
// prompts after a server restart.
func TestRecreateArgs_KeepsPromptOverrides(t *testing.T) {
	t.Parallel()

	prompts := config.PromptPaths{"coder": "/tmp/coder.md.tpl"}
	ws := NewClientWorkspace(nil, proto.Workspace{ID: "ws-1", Path: "/tmp/p", Prompts: prompts})
	require.Equal(t, prompts, ws.recreateArgs().Prompts)
}

// TestClientWorkspace_RecoversFromWorkspaceGone is the headline client
// regression: a 404 for the cached workspace ID must make the client
// re-register, adopt the new ID, re-assert the session it was viewing,
// and tell the UI to resync — not retry a dead ID forever.
func TestClientWorkspace_RecoversFromWorkspaceGone(t *testing.T) {
	t.Cleanup(SetSSEBackoffForTest(time.Millisecond, 5*time.Millisecond))

	srv := &recoveryServer{liveID: "", nextID: "ws-2"}
	c := srv.start(t)

	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1", Path: "/tmp/recover"})
	// The client was viewing a session, so recovery has to restore that
	// selection: the server's presence entry died with the workspace.
	ws.mu.Lock()
	ws.lastSession = "sess-1"
	ws.mu.Unlock()

	rec := &connectionRecorder{}
	done := make(chan struct{})
	go func() {
		ws.runSubscription(rec.send)
		close(done)
	}()

	require.Eventually(t, func() bool { return ws.workspaceID() == "ws-2" },
		3*time.Second, 5*time.Millisecond,
		"a 404 must make the client re-register instead of retrying a dead ID")
	require.Eventually(t, func() bool {
		var posts []string
		srv.snapshot(func(s *recoveryServer) { posts = append(posts, s.sessionPosts...) })
		return len(posts) > 0 && posts[0] == "sess-1"
	}, 3*time.Second, 5*time.Millisecond,
		"the recovered workspace must be told which session the client is on")

	require.Eventually(t, func() bool {
		states := rec.states()
		var degraded, recovered bool
		for _, s := range states {
			degraded = degraded || s == ConnectionDegraded
			recovered = recovered || s == ConnectionRecovered
		}
		return degraded && recovered
	}, 3*time.Second, 5*time.Millisecond,
		"the UI must be told to resync after the workspace was re-created")

	ws.Shutdown()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("runSubscription did not return after Shutdown")
	}
}

// TestClientWorkspace_ReportsLandingScreenOnAttach covers a window that
// opens on the landing screen: it must tell the server it views no session
// as soon as its event stream attaches. The server sends a client that never
// reported a session the permission and question prompts of every session.
func TestClientWorkspace_ReportsLandingScreenOnAttach(t *testing.T) {
	t.Cleanup(SetSSEBackoffForTest(time.Millisecond, 5*time.Millisecond))

	srv := &recoveryServer{liveID: "ws-1"}
	c := srv.start(t)
	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1", Path: "/tmp/landing"})

	done := make(chan struct{})
	go func() {
		ws.runSubscription(func(tea.Msg) {})
		close(done)
	}()

	require.Eventually(t, func() bool {
		var posts []string
		srv.snapshot(func(s *recoveryServer) { posts = append(posts, s.sessionPosts...) })
		return len(posts) > 0 && posts[0] == ""
	}, 3*time.Second, 5*time.Millisecond,
		"the first attach must report the landing screen")

	ws.Shutdown()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("runSubscription did not return after Shutdown")
	}
}

// TestClientWorkspace_ResyncsAfterPlainStreamDrop covers the quieter
// failure: the stream closes and the very next subscribe succeeds. That
// used to be treated as a non-event, so the TUI silently showed state
// frozen at the moment of the drop — everything published while the
// client was away is gone, and the server had dropped its presence entry.
func TestClientWorkspace_ResyncsAfterPlainStreamDrop(t *testing.T) {
	t.Cleanup(SetSSEBackoffForTest(time.Millisecond, 5*time.Millisecond))

	srv := &recoveryServer{liveID: "ws-1"}
	c := srv.start(t)

	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1", Path: "/tmp/blip"})
	ws.mu.Lock()
	ws.lastSession = "sess-9"
	ws.mu.Unlock()

	rec := &connectionRecorder{}
	done := make(chan struct{})
	go func() {
		ws.runSubscription(rec.send)
		close(done)
	}()

	require.Eventually(t, func() bool {
		states := rec.states()
		var degraded, recovered bool
		for _, s := range states {
			degraded = degraded || s == ConnectionDegraded
			recovered = recovered || s == ConnectionRecovered
		}
		return degraded && recovered
	}, 3*time.Second, 5*time.Millisecond,
		"a reconnect that succeeds first try must still resync")

	var posts int
	var creates int
	srv.snapshot(func(s *recoveryServer) { posts, creates = len(s.sessionPosts), s.creates })
	require.Positive(t, posts, "the session selection must be re-asserted after the drop")
	require.Zero(t, creates, "a live workspace must not be re-created")
	require.Equal(t, "ws-1", ws.workspaceID())

	ws.Shutdown()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("runSubscription did not return after Shutdown")
	}
}

// TestClientWorkspace_ResyncsHostThemeAfterReconnect covers a host theme
// cleared while the stream was down: the attach replay only carries a
// theme that is set, so the client must re-read it after the reconnect and
// hand the UI the clear. Once the host sets a theme again, the next
// reconnect hands that over too.
func TestClientWorkspace_ResyncsHostThemeAfterReconnect(t *testing.T) {
	t.Cleanup(SetSSEBackoffForTest(time.Millisecond, 5*time.Millisecond))

	srv := &recoveryServer{liveID: "ws-1"}
	c := srv.start(t)
	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1", Path: "/tmp/theme"})

	var (
		mu     sync.Mutex
		themes []*proto.HostTheme
	)
	send := func(msg tea.Msg) {
		if ev, ok := msg.(HostThemeEvent); ok {
			mu.Lock()
			themes = append(themes, ev.Theme)
			mu.Unlock()
		}
	}
	last := func() (*proto.HostTheme, int) {
		mu.Lock()
		defer mu.Unlock()
		if len(themes) == 0 {
			return nil, 0
		}
		return themes[len(themes)-1], len(themes)
	}

	done := make(chan struct{})
	go func() {
		ws.runSubscription(send)
		close(done)
	}()

	require.Eventually(t, func() bool {
		theme, n := last()
		return n > 0 && theme == nil
	}, 3*time.Second, 5*time.Millisecond,
		"a reconnect must hand the UI the host theme the server holds, even none")

	theme := &proto.HostTheme{Name: "host", Palette: map[string]string{"primary": "#112233"}}
	srv.snapshot(func(s *recoveryServer) { s.hostTheme = theme })
	require.Eventually(t, func() bool {
		got, _ := last()
		return theme.Equal(got)
	}, 3*time.Second, 5*time.Millisecond)

	ws.Shutdown()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("runSubscription did not return after Shutdown")
	}
}

// TestClientWorkspace_RefreshesWorkspaceAfterReconnect covers a permission
// mode switched by another client while this one was detached: the
// permission_mode_changed event is lost with the stream, so a reconnect must
// re-read the workspace, and do so before telling the UI it recovered.
func TestClientWorkspace_RefreshesWorkspaceAfterReconnect(t *testing.T) {
	t.Cleanup(SetSSEBackoffForTest(time.Millisecond, 5*time.Millisecond))

	srv := &recoveryServer{
		liveID:         "ws-1",
		permissionMode: proto.WorkspacePermissionModeYolo,
	}
	c := srv.start(t)
	ws := NewClientWorkspace(c, proto.Workspace{
		ID:             "ws-1",
		Path:           "/tmp/recover",
		PermissionMode: proto.WorkspacePermissionModeNormal,
	})

	var (
		mu          sync.Mutex
		modeAtRecov []permission.PermissionMode
	)
	send := func(msg tea.Msg) {
		if ev, ok := msg.(ConnectionEvent); ok && ev.State == ConnectionRecovered {
			mu.Lock()
			modeAtRecov = append(modeAtRecov, ws.PermissionMode())
			mu.Unlock()
		}
	}

	done := make(chan struct{})
	go func() {
		ws.runSubscription(send)
		close(done)
	}()

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(modeAtRecov) > 0
	}, 3*time.Second, 5*time.Millisecond)

	ws.Shutdown()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("runSubscription did not return after Shutdown")
	}

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, permission.PermissionModeYolo, modeAtRecov[0],
		"a reconnect must refresh the cached permission mode before recovering")
	require.Equal(t, "ws-1", ws.WorkspaceIDForTest())
}

// TestClientWorkspace_ResyncsHostThemeAfterAbortedStream covers a stream
// that dies mid-response (the server was killed) instead of ending
// cleanly: the loop must still resubscribe and re-read the host theme, so a
// clear published meanwhile reaches the UI.
func TestClientWorkspace_ResyncsHostThemeAfterAbortedStream(t *testing.T) {
	t.Cleanup(SetSSEBackoffForTest(time.Millisecond, 5*time.Millisecond))

	srv := &recoveryServer{liveID: "ws-1", abortStreams: true}
	c := srv.start(t)
	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1", Path: "/tmp/abort"})

	var resynced atomic.Bool
	send := func(msg tea.Msg) {
		if ev, ok := msg.(HostThemeEvent); ok && ev.Theme == nil {
			resynced.Store(true)
		}
	}
	done := make(chan struct{})
	go func() {
		ws.runSubscription(send)
		close(done)
	}()

	require.Eventually(t, func() bool {
		var streams int
		srv.snapshot(func(s *recoveryServer) { streams = s.streams })
		return streams >= 2 && resynced.Load()
	}, 3*time.Second, 5*time.Millisecond,
		"an aborted stream must be resubscribed and the host theme re-read")

	ws.Shutdown()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("runSubscription did not return after Shutdown")
	}
}

// TestClientWorkspace_EscalatesUnrecoverableConnection checks the loop
// keeps trying when re-registration itself keeps failing, and escalates
// the UI notice rather than stopping: a hard stop would strand a user
// whose server comes back a minute later.
func TestClientWorkspace_EscalatesUnrecoverableConnection(t *testing.T) {
	t.Cleanup(SetSSEBackoffForTest(time.Millisecond, 2*time.Millisecond))

	srv := &recoveryServer{createErr: func() int { return http.StatusInternalServerError }}
	c := srv.start(t)

	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1", Path: "/tmp/hopeless"})
	rec := &connectionRecorder{}
	done := make(chan struct{})
	go func() {
		ws.runSubscription(rec.send)
		close(done)
	}()

	require.Eventually(t, rec.sawStuck, 5*time.Second, 5*time.Millisecond,
		"repeated recovery failures must escalate to a persistent notice")
	var creates int
	srv.snapshot(func(s *recoveryServer) { creates = s.creates })
	require.GreaterOrEqual(t, creates, maxRecoveryEscalate,
		"the loop must keep retrying rather than giving up")

	ws.Shutdown()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("runSubscription did not return after Shutdown")
	}
}

// runSubscriptionUntilStreams runs the subscription loop until srv has
// served n event streams, then shuts the workspace down.
func runSubscriptionUntilStreams(t *testing.T, ws *ClientWorkspace, srv *recoveryServer, n int, send func(tea.Msg)) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		ws.runSubscription(send)
		close(done)
	}()
	require.Eventually(t, func() bool {
		var streams int
		srv.snapshot(func(s *recoveryServer) { streams = s.streams })
		return streams >= n
	}, 3*time.Second, 5*time.Millisecond)
	ws.Shutdown()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("runSubscription did not return after Shutdown")
	}
}

// TestClientWorkspace_RespawnsDeadServer guards against the reconnect loop
// retrying a dead server's address forever instead of respawning it.
func TestClientWorkspace_RespawnsDeadServer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows servers listen on named pipes; see the npipe twin")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0") //nolint:noctx
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())
	testRespawnsDeadServer(t, "tcp", addr, func() (net.Listener, error) {
		return net.Listen("tcp", addr) //nolint:noctx
	})
}

// testRespawnsDeadServer points a client at an address nothing listens on
// and expects the respawn hook to bring up a server there, on which the
// workspace is re-registered.
func testRespawnsDeadServer(t *testing.T, network, addr string, listen func() (net.Listener, error)) {
	t.Helper()
	t.Cleanup(SetSSEBackoffForTest(time.Millisecond, 5*time.Millisecond))
	c, err := client.NewClient(t.TempDir(), network, addr)
	require.NoError(t, err)

	next := &recoveryServer{nextID: "ws-2"}
	var respawns atomic.Int32
	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1", Path: "/tmp/respawn"},
		WithServerRespawn(func(context.Context) error {
			ln, err := listen()
			if err != nil {
				return err
			}
			hs := &http.Server{Handler: next.handler(t), Protocols: clienttest.Protocols()}
			go func() { _ = hs.Serve(ln) }()
			t.Cleanup(func() { _ = hs.Close() })
			respawns.Add(1)
			return nil
		}))
	runSubscriptionUntilStreams(t, ws, next, 1, func(tea.Msg) {})
	require.Equal(t, "ws-2", ws.workspaceID())
	require.EqualValues(t, 1, respawns.Load())
}

// TestClientWorkspace_ShutdownRetiresAfterLostCreateResponse is the
// quit-during-recovery case, in its nastiest form: the client asks for a
// replacement workspace and the connection dies before it can read the
// ID. The server registered the workspace anyway, so the client is
// holding a claim it cannot name. Retiring the client is what makes
// teardown exact here — there is nothing to guess and nothing to scan.
func TestClientWorkspace_ShutdownRetiresAfterLostCreateResponse(t *testing.T) {
	t.Cleanup(SetSSEBackoffForTest(time.Millisecond, 5*time.Millisecond))

	srv := &recoveryServer{nextID: "ws-orphan", hangUpOnCreate: true}
	c := srv.start(t)

	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1", Path: "/tmp/recover"})
	done := make(chan struct{})
	go func() {
		ws.runSubscription(func(tea.Msg) {})
		close(done)
	}()

	// Wait until the server has registered a workspace the client never
	// learned about: that is the state Shutdown has to clean up.
	require.Eventually(t, func() bool {
		var live string
		srv.snapshot(func(s *recoveryServer) { live = s.liveID })
		return live == "ws-orphan"
	}, 3*time.Second, 5*time.Millisecond)
	require.NotEqual(t, "ws-orphan", ws.workspaceID(),
		"the client must genuinely not know the workspace's ID")

	ws.Shutdown()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("runSubscription did not return after Shutdown")
	}

	srv.snapshot(func(s *recoveryServer) {
		require.Equal(t, []string{c.ClientID()}, s.retired,
			"Shutdown must retire the client, which releases claims it cannot name")
		require.Empty(t, s.liveID, "no workspace may be left holding the server open")
	})
}

// TestClientWorkspace_ShutdownFallsBackForLegacyServer keeps quits working
// against a server that predates client retirement: a 404 for the retire
// endpoint must fall back to releasing the workspace by ID, not be
// reported as a failed teardown.
func TestClientWorkspace_ShutdownFallsBackForLegacyServer(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	var deleted []string
	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.HasPrefix(r.URL.Path, "/v1/clients/"):
			http.NotFound(w, r)
		case r.Method == http.MethodDelete:
			deleted = append(deleted, strings.TrimPrefix(r.URL.Path, "/v1/workspaces/"))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	t.Cleanup(srv.Close)

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)

	NewClientWorkspace(c, proto.Workspace{ID: "ws-1"}).Shutdown()

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{"ws-1"}, deleted)
}

// TestClientWorkspace_ShutdownIsBounded checks quitting cannot hang on a
// server that accepts the goodbye and never answers it, such as one stopped
// in a debugger or suspended with Ctrl+Z. The client SDK sets no request
// timeout of its own, and by the time Shutdown runs the TUI is gone and the
// root signal handler swallows Ctrl+C, so nothing else can end the wait.
func TestClientWorkspace_ShutdownIsBounded(t *testing.T) {
	// Shrink the bound so the test does not wait out the production window,
	// keeping enough of it for the goodbye to reach the server on a loaded
	// machine. Not parallel: other tests read the bound through Shutdown.
	orig := shutdownRetireTimeout
	shutdownRetireTimeout = 200 * time.Millisecond
	t.Cleanup(func() { shutdownRetireTimeout = orig })

	for _, tc := range []struct {
		name string
		// wedged is the path of the goodbye request that never answers.
		// Every other request gets a 404, which is how a server that
		// predates client retirement answers the retire.
		wedged string
	}{
		{name: "retire", wedged: "/v1/clients/"},
		{name: "legacy server", wedged: "/v1/workspaces/ws-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reached := make(chan struct{})
			var once sync.Once
			release := make(chan struct{})
			srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodDelete || !strings.HasPrefix(r.URL.Path, tc.wedged) {
					http.NotFound(w, r)
					return
				}
				once.Do(func() { close(reached) })
				// Accept the request and never answer it.
				select {
				case <-r.Context().Done():
				case <-release:
				}
			}))
			// Unwedge the handler first: closing the server waits on it.
			t.Cleanup(func() {
				close(release)
				srv.Close()
			})

			u, err := url.Parse(srv.URL)
			require.NoError(t, err)
			c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
			require.NoError(t, err)
			ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})

			done := make(chan struct{})
			go func() {
				ws.Shutdown()
				close(done)
			}()

			select {
			case <-reached:
			case <-time.After(5 * time.Second):
				t.Fatal("Shutdown never said goodbye to the server")
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("Shutdown blocked on an unresponsive server")
			}
		})
	}
}

// TestClientWorkspace_AgentReadyErr_WorkspaceGone checks the status the
// UI is given while recovery runs. A 404 from a live server used to print
// "lost connection to the crush server: ... status code 404", which is
// both wrong and unactionable.
func TestClientWorkspace_AgentReadyErr_WorkspaceGone(t *testing.T) {
	t.Parallel()

	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)

	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})
	readyErr := ws.AgentReadyErr()
	require.ErrorIs(t, readyErr, ErrWorkspaceGone)
	require.NotErrorIs(t, readyErr, ErrServerUnreachable)
	require.NotErrorIs(t, readyErr, ErrAgentNotInitialized)
}

// TestClientWorkspace_ShutdownWaitsForInFlightRecovery pins the ordering
// requirement: quitting must stop recovery before saying goodbye to the
// server. Cancelling alone does not unwind a create that is already in
// flight, so a goodbye sent first would be followed by the workspace the
// create went on to register — an orphan keeping the server alive and
// blocking the next upgrade.
func TestClientWorkspace_ShutdownWaitsForInFlightRecovery(t *testing.T) {
	t.Cleanup(SetSSEBackoffForTest(time.Millisecond, 5*time.Millisecond))

	var mu sync.Mutex
	var ops []string
	creating := make(chan struct{})
	var once sync.Once
	live := ""

	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/workspaces":
			once.Do(func() { close(creating) })
			// Slow enough that Shutdown lands mid-create.
			//nolint:forbidigo // The overlap is the point of the test.
			time.Sleep(300 * time.Millisecond)
			mu.Lock()
			ops = append(ops, "create")
			live = "ws-2"
			mu.Unlock()
			require.NoError(t, json.NewEncoder(w).Encode(proto.Workspace{ID: "ws-2"}))
		case strings.HasPrefix(r.URL.Path, "/v1/clients/"):
			mu.Lock()
			ops = append(ops, "retire")
			live = ""
			mu.Unlock()
		case strings.HasSuffix(r.URL.Path, "/events"):
			mu.Lock()
			known := live == strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/workspaces/"), "/events")
			mu.Unlock()
			if !known {
				http.Error(w, "workspace not found", http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	t.Cleanup(srv.Close)

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)

	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1", Path: "/tmp/quit-mid-recovery"})
	done := make(chan struct{})
	go func() {
		ws.runSubscription(func(tea.Msg) {})
		close(done)
	}()

	<-creating
	ws.Shutdown()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("runSubscription did not return after Shutdown")
	}

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{"create", "retire"}, ops,
		"the goodbye must follow the create it was racing, not precede it")
	require.Empty(t, live, "the recovered workspace must not outlive the client")
	require.Equal(t, "ws-2", ws.workspaceID(),
		"the client must have adopted the workspace it created before releasing it")
}

// TestClientWorkspace_RecoveryCreateIsBounded checks a wedged server cannot
// pin the recovery attempt forever. The client SDK sets no request timeout,
// so without a bound here the subscription goroutine would block for good
// on a server that accepts the create and never answers.
func TestClientWorkspace_RecoveryCreateIsBounded(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/workspaces" {
			<-release // Accept the create and never answer it.
			return
		}
		http.NotFound(w, r)
	}))
	// Unwedge the handler before closing the server, which waits on it.
	t.Cleanup(func() {
		close(release)
		srv.Close()
	})

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)

	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1", Path: "/tmp/wedged"})
	// Shrink the bound so the test does not wait out the production window.
	// The recovery must give up on its own, without anything cancelling it:
	// the create is deliberately detached from the subscription context.
	orig := recoveryCreateTimeoutForTest(50 * time.Millisecond)
	t.Cleanup(orig)

	done := make(chan error, 1)
	go func() { done <- ws.recoverWorkspace() }()

	select {
	case err := <-done:
		require.Error(t, err, "a create that never answers must not report success")
	case <-time.After(5 * time.Second):
		t.Fatal("recoverWorkspace blocked on an unresponsive server")
	}
}

// TestClientWorkspace_RecoveryRestoresMainAgent guards against a
// re-created workspace dropping plan mode.
func TestClientWorkspace_RecoveryRestoresMainAgent(t *testing.T) {
	t.Cleanup(SetSSEBackoffForTest(time.Millisecond, 5*time.Millisecond))

	srv := &recoveryServer{
		liveID: "ws-1",
		nextID: "ws-2",
		config: &config.Config{
			Options: &config.Options{},
			Providers: csync.NewMapFrom(map[string]config.ProviderConfig{
				"fake": {ID: "fake"},
			}),
		},
	}
	ws := NewClientWorkspace(srv.start(t), proto.Workspace{ID: "ws-1", Path: "/tmp/recover"})
	require.NoError(t, ws.AgentSetMain(config.AgentPlan))

	srv.snapshot(func(s *recoveryServer) { s.liveID = "" })
	runSubscriptionUntilStreams(t, ws, srv, 1, func(tea.Msg) {})

	srv.snapshot(func(s *recoveryServer) {
		require.Len(t, s.createReqs, 1)
		require.Equal(t, []string{"agent/main ws-1 plan", "agent/init ws-2", "agent/main ws-2 plan"}, s.agentCalls)
	})
}

// TestClientWorkspace_WarnsAboutServerVersionMismatch guards that the user
// is warned, once, when the workspace's server runs another Crush version.
func TestClientWorkspace_WarnsAboutServerVersionMismatch(t *testing.T) {
	t.Cleanup(SetSSEBackoffForTest(time.Millisecond, 5*time.Millisecond))

	otherVersion := "not-" + version.Version
	srv := &recoveryServer{liveID: "ws-1"}
	ws := NewClientWorkspace(srv.start(t), proto.Workspace{
		ID: "ws-1", Path: "/tmp/version", Version: otherVersion,
	})

	var mu sync.Mutex
	var msgs []util.InfoMsg
	runSubscriptionUntilStreams(t, ws, srv, 3, func(msg tea.Msg) {
		if info, ok := msg.(util.InfoMsg); ok {
			mu.Lock()
			msgs = append(msgs, info)
			mu.Unlock()
		}
	})

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, msgs, 1)
	require.Equal(t, util.InfoTypeWarn, msgs[0].Type)
	require.Contains(t, msgs[0].Msg, strconv.Quote(otherVersion))
}

// TestServerVersionWarning maps server version and protocol to the warning.
func TestServerVersionWarning(t *testing.T) {
	t.Parallel()

	other := "not-" + version.Version
	for _, tc := range []struct {
		name     string
		version  string
		protocol int
		want     string
	}{
		{"equal", version.Version, proto.ProtocolVersion, ""},
		{"missing protocol, same version", version.Version, 0, ""},
		{"missing protocol and version", "", 0, ""},
		{"missing protocol, other version", other, 0, strconv.Quote(other)},
		{"equal protocol, other version", other, proto.ProtocolVersion, strconv.Quote(other)},
		{"newer protocol", other, proto.ProtocolVersion + 1, "Upgrade this crush"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ServerVersionWarning(tc.version, tc.protocol)
			if tc.want == "" {
				require.Empty(t, got)
				return
			}
			require.Contains(t, got, tc.want)
		})
	}
}

// TestTranslateEvent_PermissionNotification verifies that the
// notification's session ID survives the proto-to-domain translation,
// keeping it available for session-scoped consumers.
func TestTranslateEvent_PermissionNotification(t *testing.T) {
	t.Parallel()

	w := NewClientWorkspace(nil, proto.Workspace{})
	ev := pubsub.Event[proto.PermissionNotification]{
		Type: pubsub.CreatedEvent,
		Payload: proto.PermissionNotification{
			SessionID:  "s1",
			ToolCallID: "tc-1",
			Granted:    true,
		},
	}

	out := w.translateEvent(ev)
	got, ok := out.(pubsub.Event[permission.PermissionNotification])
	require.True(t, ok, "expected pubsub.Event[permission.PermissionNotification], got %T", out)
	require.Equal(t, "s1", got.Payload.SessionID)
	require.Equal(t, "tc-1", got.Payload.ToolCallID)
	require.True(t, got.Payload.Granted)
}

// TestClientWorkspace_GitBranch verifies that GitBranch asks the server and
// returns what it reports. Caching and scheduling are the TUI's business, so
// nothing here pretends otherwise.
func TestClientWorkspace_GitBranch(t *testing.T) {
	t.Parallel()

	var hits atomic.Int64
	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/workspaces/ws-1/git/branch", r.URL.Path)
		hits.Add(1)
		require.NoError(t, json.NewEncoder(w).Encode(proto.GitBranchResponse{Branch: "feature/x"}))
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)

	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})
	t.Cleanup(ws.Shutdown)

	branch, err := ws.GitBranch(t.Context())
	require.NoError(t, err)
	require.Equal(t, "feature/x", branch)
	require.Equal(t, int64(1), hits.Load(), "one call must make exactly one request")
}

// TestClientWorkspace_GitBranchServerError verifies that a failing server
// surfaces as an error rather than a silently empty branch, so the caller can
// decide whether to keep what it already had.
func TestClientWorkspace_GitBranchServerError(t *testing.T) {
	t.Parallel()

	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)

	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})
	t.Cleanup(ws.Shutdown)
	_, err = ws.GitBranch(t.Context())
	require.Error(t, err)
}

// TestClientWorkspace_RenameSession sends a title-only body to protocol v1+
// servers and a full read-modify-write session to older ones.
func TestClientWorkspace_RenameSession(t *testing.T) {
	t.Parallel()

	for _, protocol := range []int{0, proto.ProtocolVersion} {
		t.Run(strconv.Itoa(protocol), func(t *testing.T) {
			t.Parallel()

			current := proto.Session{ID: "s-1", Title: "old", MessageCount: 7, Cost: 1.5}
			var gets atomic.Int64
			var body map[string]any
			srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "/v1/workspaces/ws-1/sessions/s-1", r.URL.Path)
				switch r.Method {
				case http.MethodGet:
					gets.Add(1)
					require.NoError(t, json.NewEncoder(w).Encode(current))
				case http.MethodPut:
					require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
					saved := current
					saved.Title, _ = body["title"].(string)
					require.NoError(t, json.NewEncoder(w).Encode(saved))
				default:
					t.Errorf("unexpected %s", r.Method)
				}
			}))
			defer srv.Close()

			u, err := url.Parse(srv.URL)
			require.NoError(t, err)
			c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
			require.NoError(t, err)

			ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1", ProtocolVersion: protocol})
			t.Cleanup(ws.Shutdown)

			saved, err := ws.RenameSession(t.Context(), "s-1", "new")
			require.NoError(t, err)
			require.Equal(t, "new", saved.Title)
			require.Equal(t, "new", body["title"])
			if protocol == 0 {
				require.Equal(t, int64(1), gets.Load())
				require.Equal(t, "s-1", body["id"])
				require.EqualValues(t, 7, body["message_count"])
				require.InDelta(t, 1.5, body["cost"], 0)
				return
			}
			require.Zero(t, gets.Load())
			require.Len(t, body, 1)
		})
	}
}

// A mode the server refused is not claimed, nor sent later, unless it is a
// stricter one set while disconnected; a later refused change keeps it.
func TestClientWorkspace_RefusedPermissionMode(t *testing.T) {
	normal, yolo := proto.WorkspacePermissionModeNormal, proto.WorkspacePermissionModeYolo
	for name, tt := range map[string]struct {
		from         proto.WorkspacePermissionMode
		to           []permission.PermissionMode
		connected    bool
		want, unsent proto.WorkspacePermissionMode
	}{
		"looser while disconnected":            {normal, []permission.PermissionMode{permission.PermissionModeYolo}, false, normal, ""},
		"stricter while connected":             {yolo, []permission.PermissionMode{permission.PermissionModeNormal}, true, yolo, ""},
		"stricter while disconnected":          {yolo, []permission.PermissionMode{permission.PermissionModeNormal}, false, normal, normal},
		"repeated stricter while disconnected": {yolo, []permission.PermissionMode{permission.PermissionModeNormal, permission.PermissionModeNormal}, false, normal, normal},
		"looser after stricter disconnected":   {yolo, []permission.PermissionMode{permission.PermissionModeNormal, permission.PermissionModeYolo}, false, normal, normal},
	} {
		t.Run(name, func(t *testing.T) {
			srv := &recoveryServer{liveID: "ws-1", permissionMode: tt.from, refuseMode: true}
			ws := NewClientWorkspace(srv.start(t), proto.Workspace{ID: "ws-1", PermissionMode: tt.from})
			ws.setConnected(tt.connected)
			for _, m := range tt.to {
				ws.PermissionSetMode(m)
			}
			require.Equal(t, tt.want, ws.cached().PermissionMode)
			require.Equal(t, tt.unsent, ws.unsentMode)
			if tt.unsent != "" {
				srv.snapshot(func(s *recoveryServer) { s.refuseMode = false })
				ws.PermissionSetMode(permission.PermissionModeYolo)
				require.Empty(t, ws.unsentMode)
			}
		})
	}
}

// Turning YOLO off while the server is unreachable must survive the
// reconnect, both on the live workspace and on one recovery re-creates.
func TestClientWorkspace_KeepsPermissionModeSetWhileDisconnected(t *testing.T) {
	t.Cleanup(SetSSEBackoffForTest(time.Millisecond, 5*time.Millisecond))

	srv := &recoveryServer{liveID: "ws-1", permissionMode: proto.WorkspacePermissionModeYolo, refuseMode: true}
	ws := NewClientWorkspace(srv.start(t), proto.Workspace{
		ID: "ws-1", Path: "/tmp/recover", PermissionMode: proto.WorkspacePermissionModeYolo,
	})
	ws.PermissionSetMode(permission.PermissionModeNormal)
	require.Equal(t, proto.WorkspacePermissionModeNormal, ws.recreateArgs().PermissionMode)

	srv.snapshot(func(s *recoveryServer) { s.refuseMode = false })
	done := make(chan struct{})
	go func() {
		ws.runSubscription(func(tea.Msg) {})
		close(done)
	}()
	require.Eventually(t, func() bool {
		var mode proto.WorkspacePermissionMode
		srv.snapshot(func(s *recoveryServer) { mode = s.permissionMode })
		return mode == proto.WorkspacePermissionModeNormal
	}, 3*time.Second, 5*time.Millisecond)
	ws.Shutdown()
	<-done
	require.Equal(t, permission.PermissionModeNormal, ws.PermissionMode())
}

// A dropped stream resumes after the last event it delivered, so events that
// cannot be read back, such as a request to run a terminal, are not lost.
func TestClientWorkspace_ResumesADroppedStream(t *testing.T) {
	t.Cleanup(SetSSEBackoffForTest(time.Millisecond, 5*time.Millisecond))

	resumes := make(chan string, 8)
	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/events") {
			http.NotFound(w, r)
			return
		}
		resumes <- r.Header.Get("Last-Event-ID")
		w.Header().Set("Content-Type", "text/event-stream")
		if len(resumes) == 1 {
			fmt.Fprint(w, "id: e-7\ndata: {\"type\":\"update_available\",\"payload\":{}}\n\n")
			return
		}
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)

	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ws.runSubscription(func(tea.Msg) {})
	}()
	require.Eventually(t, func() bool { return len(resumes) == 2 }, 5*time.Second, 5*time.Millisecond)
	require.Empty(t, <-resumes)
	require.Equal(t, "e-7", <-resumes)
	ws.Shutdown()
	<-done
}

// TestClientWorkspace_PendingQuestions tells a server with no open question
// from one that cannot say, whose questions must be kept.
func TestClientWorkspace_PendingQuestions(t *testing.T) {
	t.Parallel()

	status := http.StatusOK
	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/workspaces/ws-1/prompts/pending", r.URL.Path)
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(proto.PendingPrompts{Permissions: []string{"p"}, Questions: []string{"b1"}})
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)
	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})
	t.Cleanup(ws.Shutdown)

	ids, err := ws.PendingQuestions(t.Context())
	require.NoError(t, err)
	require.Equal(t, []string{"b1"}, ids)

	status = http.StatusNotFound
	_, err = ws.PendingQuestions(t.Context())
	require.Error(t, err)
}

func TestClientWorkspace_ListSessionActivity(t *testing.T) {
	t.Parallel()
	status, requests := http.StatusOK, 0
	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/workspaces/ws-1/sessions", r.URL.Path)
		requests++
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode([]proto.Session{{ID: "s1"}, {ID: "s2", IsBusy: true}, {ID: "s3", IsBusy: true, NeedsUser: true}, {ID: "s4", IsBusy: true, NeedsUser: true}})
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)
	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})
	t.Cleanup(ws.Shutdown)

	list, err := ws.ListSessionActivity(t.Context())
	require.NoError(t, err)
	require.Len(t, list.Sessions, 4)
	require.Equal(t, []string{"s2", "s3", "s4"}, list.Running)
	require.Equal(t, []string{"s3", "s4"}, list.NeedUser)
	require.Equal(t, 1, requests)

	status = http.StatusInternalServerError
	_, err = ws.ListSessionActivity(t.Context())
	require.Error(t, err)
}
