package tools

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"testing"

	"charm.land/fantasy/v2"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/stretchr/testify/require"
)

type mockSessionService struct {
	*pubsub.Broker[session.Session]
	sessions map[string]session.Session
}

func newMockSessionService() *mockSessionService {
	return &mockSessionService{
		Broker:   pubsub.NewBroker[session.Session](),
		sessions: map[string]session.Session{},
	}
}

func (m *mockSessionService) Create(ctx context.Context, title string) (session.Session, error) {
	return session.Session{}, nil
}

func (m *mockSessionService) CreateTitleSession(ctx context.Context, parentSessionID string) (session.Session, error) {
	return session.Session{}, nil
}

func (m *mockSessionService) CreateTaskSession(ctx context.Context, toolCallID, parentSessionID, title string) (session.Session, error) {
	return session.Session{}, nil
}

func (m *mockSessionService) Get(ctx context.Context, id string) (session.Session, error) {
	return m.sessions[id], nil
}

func (m *mockSessionService) GetLast(ctx context.Context) (session.Session, error) {
	return session.Session{}, nil
}

func (m *mockSessionService) List(ctx context.Context) ([]session.Session, error) {
	return nil, nil
}

func (m *mockSessionService) Save(ctx context.Context, s session.Session) (session.Session, error) {
	m.sessions[s.ID] = s
	return s, nil
}

func (m *mockSessionService) SaveCheckpoint(_ context.Context, s session.Session) (session.Session, error) {
	return s, nil
}

func (m *mockSessionService) AddCost(context.Context, string, float64) (session.Session, error) {
	return session.Session{}, nil
}

func (m *mockSessionService) SetTodos(_ context.Context, id string, todos []session.Todo) (session.Session, error) {
	s := m.sessions[id]
	s.Todos = todos
	m.sessions[id] = s
	return s, nil
}

func (m *mockSessionService) SetChannel(ctx context.Context, sessionID, channel string) (session.Session, error) {
	return session.Session{}, nil
}

func (m *mockSessionService) UpdateTitleAndUsage(ctx context.Context, sessionID, title string, promptTokens, completionTokens int64, cost float64) error {
	return nil
}

func (m *mockSessionService) Rename(ctx context.Context, id string, title string) (session.Session, error) {
	return session.Session{}, nil
}

func (m *mockSessionService) Delete(ctx context.Context, id string) error {
	return nil
}

func (m *mockSessionService) Close() {}

func (m *mockSessionService) MCPDisabledServers(ctx context.Context) ([]string, error) {
	return nil, nil
}

func (m *mockSessionService) SetMCPServerDisabled(ctx context.Context, name string, disabled bool) error {
	return nil
}

func (m *mockSessionService) MCPServersEnabled(ctx context.Context) ([]string, error) {
	return nil, nil
}

func (m *mockSessionService) SkillsDisabled(context.Context) ([]string, error) {
	return nil, nil
}

func (m *mockSessionService) SetSkillDisabled(context.Context, string, bool, bool) error {
	return nil
}

func (m *mockSessionService) SkillsEnabled(context.Context) ([]string, error) {
	return nil, nil
}

func (m *mockSessionService) CreateAgentToolSessionID(messageID, toolCallID string) string {
	return ""
}

func (m *mockSessionService) ParseAgentToolSessionID(sessionID string) (string, string, bool) {
	return "", "", false
}

func (m *mockSessionService) IsAgentToolSession(sessionID string) bool {
	return false
}

// A todo with a bogus status is a model mistake the model can fix, so it must
// come back as a failed tool result. Returning a Go error instead ends the
// whole agent turn.
func TestTodosToolReportsInvalidStatusAsToolError(t *testing.T) {
	t.Parallel()

	sessions := newMockSessionService()
	_, err := sessions.Save(t.Context(), session.Session{ID: "test-session"})
	require.NoError(t, err)

	ctx := context.WithValue(t.Context(), SessionIDContextKey, "test-session")
	tool := NewTodosTool(sessions)

	input, err := json.Marshal(TodosParams{Todos: []TodoItem{
		{Content: "do the thing", Status: "in-progress"},
	}})
	require.NoError(t, err)

	resp := asTestResponse(tool.Run(ctx, fantasy.ToolCall{
		ID:    "todos-call",
		Name:  TodosToolName,
		Input: jsontext.Value(input),
	}))
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, `Invalid status "in-progress"`)
}

func runTodos(t *testing.T, sessions *mockSessionService, input string) (testResponse, []session.Todo) {
	t.Helper()
	ctx := context.WithValue(t.Context(), SessionIDContextKey, "s")
	resp := asTestResponse(NewTodosTool(sessions).Run(ctx, newToolCall("c", TodosToolName, input)))
	return resp, sessions.sessions["s"].Todos
}

func TestTodosToolUpdatesByNumber(t *testing.T) {
	t.Parallel()
	sessions := newMockSessionService()
	sessions.sessions["s"] = session.Session{ID: "s"}

	resp, todos := runTodos(t, sessions, `{"todos":[{"content":"a"},{"content":"b"},{"content":"c"}]}`)
	require.Equal(t, "1. [in_progress] a\n2. [pending] b\n3. [pending] c", resp.Content, "the first item starts by itself")
	require.Len(t, todos, 3)

	resp, _ = runTodos(t, sessions, `{"done":[1]}`)
	require.Equal(t, "1. [completed] a\n2. [in_progress] b\n3. [pending] c", resp.Content)
	var meta TodosResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	require.Equal(t, []string{"a"}, meta.JustCompleted)
	require.Equal(t, "b", meta.JustStarted)

	resp, after := runTodos(t, sessions, `{"done":[2,9]}`)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "There is no item 9")
	require.Equal(t, session.TodoStatusInProgress, after[1].Status, "a bad call changes nothing")

	_, after = runTodos(t, sessions, `{"blocked":"the API key"}`)
	require.Equal(t, "the API key", session.BlockedReason(after))

	resp, after = runTodos(t, sessions, `{"done":["2", 3]}`)
	require.Equal(t, "All todos completed.", resp.Content)
	require.Empty(t, session.BlockedReason(after))

	resp, _ = runTodos(t, sessions, `{}`)
	require.True(t, resp.IsError)

	_, after = runTodos(t, sessions, `{"todos":[]}`)
	require.Empty(t, after)
}

func TestTodosToolLenientInput(t *testing.T) {
	t.Parallel()
	_, required := toolSchemaParams(t, NewTodosTool(newMockSessionService()))
	require.Empty(t, required)
	for _, input := range []string{`{"done":2}`, `{"done":"2"}`, `{"done":[2]}`} {
		var params TodosParams
		require.NoError(t, json.Unmarshal([]byte(input), &params), input)
		require.Equal(t, TodoNumbers{2}, params.Done, input)

		// The tool checks a call against its schema before decoding it.
		sessions := newMockSessionService()
		sessions.sessions["s"] = session.Session{ID: "s"}
		runTodos(t, sessions, `{"todos":[{"content":"a"},{"content":"b"}]}`)
		resp, todos := runTodos(t, sessions, input)
		require.False(t, resp.IsError, resp.Content)
		require.Equal(t, session.TodoStatusCompleted, todos[1].Status, input)
	}
}

// Models send done and todos together, numbering the list they had.
func TestTodosToolDoneAlongsideAList(t *testing.T) {
	t.Parallel()
	sessions := newMockSessionService()
	sessions.sessions["s"] = session.Session{ID: "s"}
	runTodos(t, sessions, `{"todos":[{"content":"a"},{"content":"b"}]}`)

	_, todos := runTodos(t, sessions, `{"done":[1],"todos":[{"content":"b"}]}`)
	require.Equal(t, []session.Todo{{Content: "b", Status: session.TodoStatusInProgress}}, todos)

	resp, _ := runTodos(t, sessions, `{"done":[1],"todos":[]}`)
	require.Equal(t, "All todos completed.", resp.Content)
}
