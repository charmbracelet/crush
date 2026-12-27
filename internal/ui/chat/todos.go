package chat

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
)

// -----------------------------------------------------------------------------
// Todos Tool
// -----------------------------------------------------------------------------

// TodosToolMessageItem is a message item that represents a todos tool call.
type TodosToolMessageItem struct {
	*baseToolMessageItem
}

var _ ToolMessageItem = (*TodosToolMessageItem)(nil)

// NewTodosToolMessageItem creates a new [TodosToolMessageItem].
func NewTodosToolMessageItem(
	sty *styles.Styles,
	toolCall message.ToolCall,
	result *message.ToolResult,
	canceled bool,
) ToolMessageItem {
	return newBaseToolMessageItem(sty, toolCall, result, &TodosToolRenderContext{}, canceled)
}

// TodosToolRenderContext renders todos tool messages.
type TodosToolRenderContext struct{}

// RenderTool implements the [ToolRenderer] interface.
func (t *TodosToolRenderContext) RenderTool(sty *styles.Styles, width int, opts *ToolRenderOpts) string {
	cappedWidth := cappedMessageWidth(width)
	if opts.IsStreamingInput() {
		return pendingTool(sty, "To-Do", opts.Anim, opts.Compact)
	}

	var params tools.TodosParams
	var meta tools.TodosResponseMetadata
	var headerText string
	var body string

	// Parse params for pending state (before result is available).
	if err := json.Unmarshal([]byte(opts.ToolCall.Input), &params); err == nil {
		completedCount := 0
		inProgressTask := ""
		for _, todo := range params.Todos {
			if todo.Status == "completed" {
				completedCount++
			}
			if todo.Status == "in_progress" {
				inProgressTask = todo.Content
			}
		}

		// Default display from params (used when pending or no metadata).
		// An update by number does not carry the list to count.
		var ratio string
		if len(params.Todos) > 0 {
			ratio = sty.Tool.TodoRatio.Render(fmt.Sprintf("%d/%d", completedCount, len(params.Todos)))
		}
		headerText = ratio
		if inProgressTask != "" {
			headerText = ratio + sty.Tool.TodoStatusNote.Render(" · "+inProgressTask)
		}

		// If we have metadata, use it for richer display.
		if opts.HasResult() && opts.Result.Metadata != "" {
			if err := json.Unmarshal([]byte(opts.Result.Metadata), &meta); err == nil {
				if meta.IsNew {
					if meta.JustStarted != "" {
						headerText = fmt.Sprintf("created %d todos, starting first", meta.Total)
					} else {
						headerText = fmt.Sprintf("created %d todos", meta.Total)
					}
					body = formatTodos(sty, sty.Tool.TodoItem, meta.Todos, styles.ArrowRightIcon, cappedWidth)
				} else {
					headerText, body = todoUpdate(sty, meta, cappedWidth)
				}
			}
		}
	}

	toolParams := []string{headerText}
	header := toolHeader(sty, opts.Status, "To-Do", cappedWidth, opts, toolParams...)
	if opts.Compact {
		return header
	}

	if block, ok := toolStateBlock(sty, opts, cappedWidth, header); ok {
		return block
	}

	if body == "" {
		return header
	}

	return joinToolParts(header, sty.Tool.Body.Render(body))
}

// todoUpdate renders what an update changed.
func todoUpdate(sty *styles.Styles, meta tools.TodosResponseMetadata, width int) (header, body string) {
	if meta.Total == 0 {
		return "cleared", ""
	}
	ratio := sty.Tool.TodoRatio.Render(fmt.Sprintf("%d/%d", meta.Completed, meta.Total))
	note := func(text string) string { return ratio + sty.Tool.TodoStatusNote.Render(" · "+text) }
	if meta.Blocked != "" {
		reason := ansi.Truncate(strings.Join(strings.Fields(meta.Blocked), " "), width, "…")
		return note("needs you"), sty.Tool.TodoItem.Render(reason)
	}
	done, started := len(meta.JustCompleted), meta.JustStarted != ""
	if meta.Completed == meta.Total {
		header = ratio
		if done > 0 {
			header = note("completed all")
		}
		return header, formatTodos(sty, sty.Tool.TodoItem, meta.Todos, styles.ArrowRightIcon, width)
	}
	switch {
	case done > 0 && started:
		header = note(fmt.Sprintf("completed %d, starting next", done))
	case done > 0:
		header = note(fmt.Sprintf("completed %d", done))
	case started:
		header = note("starting task")
	default:
		header = ratio
	}
	if started {
		body = sty.Tool.TodoInProgressIcon.Render(styles.ArrowRightIcon+" ") + sty.Tool.TodoItem.Render(meta.JustStarted)
	}
	return header, body
}

// FormatTodosList formats the todos for the list below the pill.
func FormatTodosList(sty *styles.Styles, todos []session.Todo, inProgressIcon string, width int) string {
	return formatTodos(sty, sty.Pills.TodoItem, todos, inProgressIcon, width)
}

func formatTodos(sty *styles.Styles, text lipgloss.Style, todos []session.Todo, inProgressIcon string, width int) string {
	if len(todos) == 0 {
		return ""
	}

	sorted := make([]session.Todo, len(todos))
	copy(sorted, todos)
	sortTodos(sorted)

	var lines []string
	for _, todo := range sorted {
		var prefix string

		switch todo.Status {
		case session.TodoStatusCompleted:
			prefix = sty.Tool.TodoCompletedIcon.Render(styles.TodoCompletedIcon) + " "
		case session.TodoStatusInProgress:
			prefix = sty.Tool.TodoInProgressIcon.Render(inProgressIcon + " ")
		default:
			prefix = sty.Tool.TodoPendingIcon.Render(styles.TodoPendingIcon) + " "
		}

		content := todo.Content
		if todo.Status == session.TodoStatusInProgress && todo.ActiveForm != "" {
			content = todo.ActiveForm
		}
		line := prefix + text.Render(strings.Join(strings.Fields(content), " "))
		line = ansi.Truncate(line, width, "…")

		lines = append(lines, line)
	}

	return strings.Join(lines, "\n")
}

// sortTodos sorts todos by status: completed, in_progress, pending.
func sortTodos(todos []session.Todo) {
	slices.SortStableFunc(todos, func(a, b session.Todo) int {
		return statusOrder(a.Status) - statusOrder(b.Status)
	})
}

// statusOrder returns the sort order for a todo status.
func statusOrder(s session.TodoStatus) int {
	switch s {
	case session.TodoStatusCompleted:
		return 0
	case session.TodoStatusInProgress:
		return 1
	default:
		return 2
	}
}
