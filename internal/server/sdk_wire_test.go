package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/stretchr/testify/require"
)

var updateSDKWire = flag.Bool("update", false, "update the SDK wire fixtures")

// sdkTestdata holds the fixtures shared with the SDK module at sdk/, which
// cannot import this one. The tests here write what the server sends to
// wire/ and decode what the SDK sends from requests/; the SDK's tests do
// the reverse. A change to either side's wire format fails one of them.
const sdkTestdata = "../../sdk/testdata"

// TestSDKWireResponses pins the JSON of server responses and events the
// SDK decodes. Run with -update after an intended change, then run the SDK
// tests, which decode the same files.
func TestSDKWireResponses(t *testing.T) {
	t.Parallel()

	msg := message.Message{
		ID:        "msg-1",
		Role:      message.Assistant,
		SessionID: "session-1",
		Model:     "model-1",
		Provider:  "provider-1",
		CreatedAt: 1700000000,
		UpdatedAt: 1700000001,
		Parts: []message.ContentPart{
			message.ReasoningContent{Thinking: "Thinking.", StartedAt: 1700000000, FinishedAt: 1700000001},
			message.TextContent{Text: "Hello."},
			message.TextContent{Text: "Hidden.", Hidden: true},
			message.ToolCall{ID: "call-1", Name: "bash", Input: `{"command":"ls"}`, Finished: true},
			message.ToolResult{ToolCallID: "call-1", Name: "bash", Content: "main.go", Metadata: `{"exit_code":0}`, IsError: false},
			message.BinaryContent{Path: "image.png", MIMEType: "image/png", Data: []byte("png")},
			message.Finish{Reason: message.FinishReasonEndTurn, Time: 1700000002},
		},
	}
	sess := session.Session{
		ID:               "session-1",
		Title:            "Title",
		MessageCount:     2,
		PromptTokens:     10,
		CompletionTokens: 20,
		Cost:             0.5,
		CreatedAt:        1700000000,
		UpdatedAt:        1700000001,
	}

	events := map[string]any{
		"event_message": pubsub.Event[message.Message]{Type: pubsub.UpdatedEvent, Payload: msg},
		"event_session": pubsub.Event[session.Session]{Type: pubsub.CreatedEvent, Payload: sess},
		"event_permission_request": pubsub.Event[permission.PermissionRequest]{
			Type: pubsub.CreatedEvent,
			Payload: permission.PermissionRequest{
				ID:          "perm-1",
				SessionID:   "session-1",
				ToolCallID:  "call-1",
				ToolName:    tools.BashToolName,
				Description: "List files",
				Action:      "execute",
				Path:        "/project",
				Params:      tools.BashPermissionsParams{Command: "ls", Description: "List files"},
				Danger:      "",
			},
		},
		"event_question_request": pubsub.Event[question.Request]{
			Type: pubsub.CreatedEvent,
			Payload: question.Request{
				ID:                 "batch-1",
				SessionID:          "session-1",
				ToolCallID:         "call-2",
				ConfirmTitle:       "Ready?",
				ConfirmDescription: "Check your answers.",
				Questions: []question.Question{
					{ID: "q-1", Type: question.TypeYesNo, Text: "Continue?"},
					{
						ID: "q-2", Type: question.TypeSingleChoice, Label: "Color", Text: "Which color?",
						Choices: []question.Choice{{ID: "c-1", Label: "Red"}, {ID: "c-2", Label: "Blue", Description: "Calm."}},
					},
				},
			},
		},
		"event_run_complete": pubsub.Event[notify.RunComplete]{
			Type: pubsub.CreatedEvent,
			Payload: notify.RunComplete{
				SessionID: "session-1", RunID: "run-1", MessageID: "msg-1", Text: "Hello.",
			},
		},
		"event_agent_error": pubsub.Event[notify.Notification]{
			Type: pubsub.CreatedEvent,
			Payload: notify.Notification{
				Type: notify.TypeAgentError, SessionID: "session-1", RunID: "run-1", Message: "Provider failed.",
			},
		},
		"event_permission_notification": pubsub.Event[permission.PermissionNotification]{
			Type:    pubsub.UpdatedEvent,
			Payload: permission.PermissionNotification{SessionID: "session-1", ToolCallID: "call-1", Granted: true},
		},
		"event_question_notification": pubsub.Event[question.Notification]{
			Type:    pubsub.UpdatedEvent,
			Payload: question.Notification{BatchID: "batch-1", SessionID: "session-1"},
		},
		"event_client_session": pubsub.Event[proto.ClientSession]{
			Type:    pubsub.UpdatedEvent,
			Payload: proto.ClientSession{ClientID: "client-1", SessionID: "session-1"},
		},
		"event_host_theme": pubsub.Event[proto.HostThemeState]{
			Type: pubsub.UpdatedEvent,
			Payload: proto.HostThemeState{WorkspaceID: "ws-1", Theme: &proto.HostTheme{
				Name: "Joy", Source: "joy", Base: "charmtone-panther",
				Palette: map[string]string{"primary": "#ff00ff"}, Syntax: map[string]string{"keyword": "#00ff00"},
			}},
		},
		"event_tool_progress": pubsub.Event[tools.ToolProgress]{
			Type:    pubsub.UpdatedEvent,
			Payload: tools.ToolProgress{SessionID: "session-1", ToolCallID: "call-1", Output: "partial"},
		},
	}
	for name, ev := range events {
		wrapped := wrapEvent(ev)
		require.NotNil(t, wrapped, name)
		requireSDKWire(t, name, wrapped)
	}

	protoSess := sessionToProto(sess)
	protoSess.IsBusy = true
	responses := map[string]any{
		"response_workspace": proto.Workspace{ID: "ws-1", Path: "/project", PermissionMode: proto.WorkspacePermissionModeYolo, Version: "v1.0.0"},
		"response_session":   protoSess,
		"response_messages":  messagesToProto([]message.Message{msg}),
		"response_version":   proto.VersionInfo{Version: "v1.0.0", Commit: "abc", GoVersion: "go1.27", Platform: "linux/amd64"},
		"response_agent": proto.AgentInfo{
			IsBusy:    true,
			IsReady:   true,
			Model:     catwalk.Model{ID: "model-1", Name: "Model"},
			ModelCfg:  config.SelectedModel{Model: "model-1", Provider: "provider-1"},
			MainAgent: config.AgentCoder,
		},
		"response_error": proto.Error{Message: "workspace not found"},
	}
	for name, v := range responses {
		requireSDKWire(t, name, v)
	}
}

// TestSDKWireRequests decodes the request bodies the SDK sends, as written
// by its tests, into the types the server's handlers decode them into.
// Unknown fields fail: a misspelled field would otherwise be dropped.
func TestSDKWireRequests(t *testing.T) {
	t.Parallel()

	decode := func(t *testing.T, name string, v any) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(sdkTestdata, "requests", name+".json"))
		require.NoError(t, err)
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		require.NoError(t, dec.Decode(v), name)
	}

	var ws proto.Workspace
	decode(t, "open_workspace", &ws)
	require.Equal(t, "/project", ws.Path)
	require.Equal(t, proto.WorkspacePermissionModeYolo, ws.PermissionMode)
	require.NotEmpty(t, ws.ClientID)
	require.Equal(t, []string{"KEY=value"}, ws.Env)
	require.Equal(t, "/data", ws.DataDir)
	require.True(t, ws.Debug)

	var sess proto.Session
	decode(t, "new_session", &sess)
	require.Equal(t, "Title", sess.Title)

	var msg proto.AgentMessage
	decode(t, "send", &msg)
	require.Equal(t, "session-1", msg.SessionID)
	require.Equal(t, "Hello", msg.Prompt)
	require.NotEmpty(t, msg.RunID)
	require.Len(t, msg.Attachments, 1)
	require.Equal(t, []byte("png"), msg.Attachments[0].Content)
	require.Equal(t, "image/png", msg.Attachments[0].MimeType)

	var grant proto.PermissionGrant
	decode(t, "answer_permission", &grant)
	require.Equal(t, proto.PermissionAllowForSession, grant.Action)
	require.Equal(t, "perm-1", grant.Permission.ID)
	require.Equal(t, proto.BashPermissionsParams{Command: "ls", Description: "List files"}, grant.Permission.Params)

	var answer proto.QuestionAnswer
	decode(t, "answer_question", &answer)
	require.Equal(t, "batch-1", answer.BatchRequestID)
	require.Len(t, answer.Responses, 2)
	require.Equal(t, "q-1", answer.Responses[0].QuestionID)
	require.NotNil(t, answer.Responses[0].Yes)
	require.True(t, *answer.Responses[0].Yes)
	require.Equal(t, []string{"c-2"}, answer.Responses[1].SelectedIDs)
	require.Equal(t, map[string]string{"c-2": "Calmer."}, answer.Responses[1].Notes)

	var cancel proto.QuestionCancel
	decode(t, "cancel_question", &cancel)
	require.Equal(t, "batch-1", cancel.BatchRequestID)

	var current proto.CurrentSession
	decode(t, "view_session", &current)
	require.Equal(t, "session-1", current.SessionID)

	var hc proto.HostContext
	decode(t, "set_host_context", &hc)
	require.Equal(t, proto.HostContext{OpenFiles: []string{"a.go", "b.go"}, ActiveFile: "a.go", Line: 3}, hc)

	var note proto.SessionNote
	decode(t, "add_note", &note)
	require.Equal(t, "The user turned down the edit.", note.Text)

	var theme proto.HostThemeRequest
	decode(t, "set_theme", &theme)
	require.Equal(t, &proto.HostTheme{Name: "Joy", Source: "joy", Palette: map[string]string{"primary": "#ff00ff"}}, theme.Theme)

	var mode proto.PermissionSetModeRequest
	decode(t, "set_permission_mode", &mode)
	require.Equal(t, proto.WorkspacePermissionModeSysadmin, mode.Mode)
}

// requireSDKWire compares the indented JSON of v with the fixture name, or
// rewrites the fixture with -update.
func requireSDKWire(t *testing.T, name string, v any) {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	var buf bytes.Buffer
	require.NoError(t, json.Indent(&buf, raw, "", "  "))
	buf.WriteByte('\n')

	path := filepath.Join(sdkTestdata, "wire", name+".json")
	if *updateSDKWire {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, buf.Bytes(), 0o644))
		return
	}
	want, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing SDK wire fixture %s; run go test ./internal/server -run TestSDKWire -update", path)
	}
	require.NoError(t, err)
	require.Equal(t, strings.ReplaceAll(string(want), "\r\n", "\n"), buf.String(),
		"the server's wire format changed for %s; if intended, run go test ./internal/server -run TestSDKWire -update and make the SDK decode it", name)
}
