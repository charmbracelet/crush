package tools

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/session"
)

//go:embed todos.md
var todosDescription string

const TodosToolName = "todos"

type TodosParams struct {
	Todos   []TodoItem  `json:"todos,omitempty" description:"The whole list, replacing the current one"`
	Done    TodoNumbers `json:"done,omitempty" description:"Numbers of the items just finished, e.g. [2]"`
	Blocked string      `json:"blocked,omitempty" description:"What you need from the user to go on"`
}

type TodoItem struct {
	Content string `json:"content" description:"Short and imperative, e.g. \"Run tests\""`
	Status  string `json:"status,omitempty" description:"pending (default), in_progress, or completed"`
}

// TodoNumbers are 1-based. Models also send a lone number, or strings.
type TodoNumbers []int

func (n *TodoNumbers) UnmarshalJSON(data []byte) error {
	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	values, ok := raw.([]any)
	if !ok && raw != nil {
		values = []any{raw}
	}
	*n = nil
	for _, value := range values {
		number, err := strconv.Atoi(strings.TrimSpace(fmt.Sprint(value)))
		if err != nil {
			return fmt.Errorf("done takes item numbers, not %v", value)
		}
		*n = append(*n, number)
	}
	return nil
}

type TodosResponseMetadata struct {
	IsNew         bool           `json:"is_new"`
	Todos         []session.Todo `json:"todos"`
	JustCompleted []string       `json:"just_completed,omitempty"`
	JustStarted   string         `json:"just_started,omitempty"`
	Blocked       string         `json:"blocked,omitempty"`
	Completed     int            `json:"completed"`
	Total         int            `json:"total"`
}

func NewTodosTool(sessions session.Service) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		TodosToolName,
		todosDescription,
		func(ctx context.Context, params TodosParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			sessionID := GetSessionFromContext(ctx)
			if sessionID == "" {
				return fantasy.ToolResponse{}, fmt.Errorf("session ID is required for managing todos")
			}

			currentSession, err := sessions.Get(ctx, sessionID)
			if err != nil {
				return fantasy.ToolResponse{}, fmt.Errorf("failed to get session: %w", err)
			}

			old := currentSession.Todos
			todos, problem := updateTodos(old, params)
			if problem != "" {
				return fantasy.NewTextErrorResponse(problem), nil
			}

			if _, err = sessions.SetTodos(ctx, sessionID, todos); err != nil {
				return fantasy.ToolResponse{}, fmt.Errorf("failed to save todos: %w", err)
			}

			return fantasy.WithResponseMetadata(
				fantasy.NewTextResponse(todosResult(todos)),
				todosMetadata(old, todos),
			), nil
		},
	)
}

// updateTodos returns the new list, or an error message for the model.
func updateTodos(old []session.Todo, params TodosParams) ([]session.Todo, string) {
	blocked := strings.TrimSpace(params.Blocked)
	if params.Todos == nil && len(params.Done) == 0 && blocked == "" {
		return nil, "Nothing to update. Send todos, done, or blocked."
	}

	// With both set, done refers to the old list, so a non-empty todos wins.
	if len(params.Todos) > 0 {
		params.Done = nil
	} else if len(params.Done) > 0 {
		params.Todos = nil
	}

	todos := slices.Clone(old)
	if params.Todos != nil {
		todos = make([]session.Todo, len(params.Todos))
		for i, item := range params.Todos {
			status := session.TodoStatus(item.Status)
			switch status {
			case "":
				status = session.TodoStatusPending
			case session.TodoStatusPending, session.TodoStatusInProgress, session.TodoStatusCompleted:
			default:
				return nil, fmt.Sprintf("Invalid status %q for todo %q (must be pending, in_progress, or completed)", item.Status, item.Content)
			}
			todos[i] = session.Todo{Content: item.Content, Status: status}
		}
	}

	for _, number := range params.Done {
		if number < 1 || number > len(todos) {
			if len(todos) == 0 {
				return nil, "There is no list yet. Send todos to create one."
			}
			return nil, fmt.Sprintf("There is no item %d. The list is:\n%s", number, numberedTodos(todos))
		}
		todos[number-1].Status = session.TodoStatusCompleted
	}

	todos = session.Unblock(todos)
	current := session.CurrentTodo(todos)
	if current >= 0 {
		todos[current].Status = session.TodoStatusInProgress
		todos[current].Blocked = blocked
	} else if blocked != "" {
		return nil, "No item is open, so none can be blocked. Ask the user directly."
	}
	return todos, ""
}

func numberedTodos(todos []session.Todo) string {
	lines := make([]string, len(todos))
	for i, todo := range todos {
		lines[i] = fmt.Sprintf("%d. [%s] %s", i+1, todo.Status, todo.Content)
	}
	return strings.Join(lines, "\n")
}

func todosResult(todos []session.Todo) string {
	switch {
	case len(todos) == 0:
		return "Todo list cleared."
	case session.BlockedReason(todos) != "":
		return numberedTodos(todos) + "\n\nMarked as blocked. Ask the user for what you need and end your turn."
	case !session.HasIncompleteTodos(todos):
		return "All todos completed."
	}
	return numberedTodos(todos)
}

func todosMetadata(old, todos []session.Todo) TodosResponseMetadata {
	before := make(map[string]session.TodoStatus, len(old))
	for _, todo := range old {
		before[todo.Content] = todo.Status
	}
	meta := TodosResponseMetadata{
		IsNew:   len(old) == 0,
		Todos:   todos,
		Blocked: session.BlockedReason(todos),
		Total:   len(todos),
	}
	for _, todo := range todos {
		was, existed := before[todo.Content]
		switch todo.Status {
		case session.TodoStatusCompleted:
			meta.Completed++
			if existed && was != session.TodoStatusCompleted {
				meta.JustCompleted = append(meta.JustCompleted, todo.Content)
			}
		case session.TodoStatusInProgress:
			if was != session.TodoStatusInProgress {
				meta.JustStarted = todo.Content
			}
		}
	}
	return meta
}
