package model

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/goal"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/golden"
	"github.com/stretchr/testify/require"
)

func (w *testWorkspace) GoalPause(context.Context, string) (*goal.Goal, error) {
	w.goalPauseCalls++
	g := *w.goal
	g.Status = goal.GoalPaused
	w.goal = &g
	return &g, nil
}

func TestGoalSessionSwitch(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "a")
	u.mode = uiInputModeCode
	seedYolo(u, ws, false)
	ws.goal = &goal.Goal{SessionID: "a", GoalID: "one", Status: goal.GoalActive, Objective: "Fix tests"}
	u.applyLoadedGoal(loadedGoalMsg{goal: ws.goal})
	require.Equal(t, dialog.ModeYolo, u.currentMode())
	require.Equal(t, permission.PermissionModeNormal, ws.permMode)
	require.Nil(t, u.handleSlashGoal("/goal"))
	require.True(t, u.dialog.ContainsDialog(dialog.GoalID))
	u.dialog.CloseDialog(dialog.GoalID)
	event := u.toggleInputMode()().(goalChangeMsg).event
	require.Equal(t, goal.GoalPaused, event.Payload.Status)
	require.Equal(t, 1, ws.goalPauseCalls)
	u.currentGoal = nil
	u.session.ID = "b"
	require.Empty(t, u.applyLoadedGoal(loadedGoalMsg{goal: ws.goal}))
	require.Nil(t, u.currentGoal)
	require.Equal(t, dialog.ModeNormal, u.currentMode())
	u.session.ID = "a"
	ws.goal.Status = goal.GoalComplete
	require.Empty(t, u.applyLoadedGoal(loadedGoalMsg{goal: ws.goal}))
	require.Equal(t, goal.GoalComplete, u.currentGoal.Status)
}

func TestGoalPillGolden(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	var rows []string
	for _, status := range []goal.GoalStatus{goal.GoalActive, goal.GoalPaused, goal.GoalComplete} {
		g := &goal.Goal{Status: status, Objective: "Fix tests\n修正ить all failures before release"}
		pill := goalPill(g, "●", &sty, 30)
		for _, line := range strings.Split(ansi.Strip(pill), "\n") {
			require.LessOrEqual(t, ansi.StringWidth(line), 30)
			rows = append(rows, strings.TrimRight(line, " "))
		}
	}
	golden.RequireEqual(t, []byte(strings.Join(rows, "\n")))
}

func TestGoalFrameAndKeyboard(t *testing.T) {
	t.Parallel()
	u := newFrameTestUI(t)
	u.com.Workspace.(*testWorkspace).cfg.Options = &config.Options{TUI: &config.TUIOptions{}}
	u.session = &session.Session{ID: "s", Todos: []session.Todo{{Content: "Run tests", Status: session.TodoStatusInProgress}}}
	warmCaches(u, false)
	current := goal.Goal{SessionID: "s", GoalID: "g", Status: goal.GoalActive, Objective: "Fix tests", UpdatedAt: time.Now()}
	u.Update(pubsub.Event[goal.Goal]{Type: pubsub.UpdatedEvent, Payload: current})
	frame := ansi.Strip(u.View().Content)
	require.Contains(t, frame, "Fix tests")
	require.Equal(t, 1, strings.Count(frame, "Fix tests"))
	require.Contains(t, frame, "To-Do")
	require.Contains(t, frame, "YOLO")
	u.handleDialogAction(dialog.ActionOpenDialog{DialogID: dialog.GoalID})
	require.Contains(t, ansi.Strip(u.View().Content), "> Pause")
	u.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	require.Contains(t, ansi.Strip(u.View().Content), "> Edit")
	u.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	require.False(t, u.dialog.ContainsDialog(dialog.GoalID))
	stale := goalChangeMsg{u.goalRevision, pubsub.Event[goal.Goal]{Type: pubsub.UpdatedEvent, Payload: current}}
	current.Status = goal.GoalComplete
	u.Update(pubsub.Event[goal.Goal]{Type: pubsub.UpdatedEvent, Payload: current})
	u.Update(stale)
	frame = ansi.Strip(u.View().Content)
	require.Contains(t, frame, "✓ complete")
	require.NotContains(t, frame, "YOLO")
	u.Update(pubsub.Event[goal.Goal]{Type: pubsub.DeletedEvent, Payload: current})
	u.Update(loadedGoalMsg{goal: &current, revision: 0})
	require.NotContains(t, ansi.Strip(u.View().Content), "Fix tests")
}

func TestGoalPlacement(t *testing.T) {
	t.Parallel()
	u, now := newTodoSpinnerTestUI(t)
	u.session.Todos = nil
	u.todoIsSpinning = false
	warmCaches(u, false)
	u.updateLayoutAndSize()
	u.View()
	baseline := u.sidebarContent
	g := goal.Goal{SessionID: u.session.ID, GoalID: "g", Objective: "Ship release", UpdatedAt: time.Now().Add(time.Minute), ActiveSeconds: 65}
	for _, status := range []goal.GoalStatus{goal.GoalActive, goal.GoalPaused, goal.GoalComplete} {
		g.Status = status
		u.Update(pubsub.Event[goal.Goal]{Type: pubsub.UpdatedEvent, Payload: g})
		frame := ansi.Strip(u.View().Content)
		require.Equal(t, 1, strings.Count(frame, g.Objective))
		require.Contains(t, ansi.Strip(u.sidebarContent), string(status)+" · 1m5s")
		require.Empty(t, u.pillsView)
		require.Zero(t, u.layout.pills.Dy())
		require.Equal(t, status == goal.GoalActive, u.todoSpinnerVisible())
		if status == goal.GoalActive {
			before := u.sidebarContent
			*now = now.Add(150 * time.Millisecond)
			u.View()
			require.NotEqual(t, before, u.sidebarContent)
		} else if status == goal.GoalPaused {
			require.Contains(t, frame, "Ⅱ paused")
		}
		u.toggleCompactMode()
		require.Contains(t, ansi.Strip(u.pillsView), "Goal: "+g.Objective)
		u.togglePillsExpanded()
		require.Contains(t, ansi.Strip(u.pillsView), string(status)+" · 1m5s · /goal")
		u.toggleCompactMode()
		require.False(t, u.pillsExpanded)
	}
	g.Objective = "Start\n" + strings.Repeat("界", 100) + " end"
	u.Update(pubsub.Event[goal.Goal]{Type: pubsub.UpdatedEvent, Payload: g})
	section := ansi.Strip(u.sidebarGoal(29))
	require.Contains(t, section, "end")
	for _, line := range strings.Split(section, "\n") {
		require.LessOrEqual(t, ansi.StringWidth(line), 29)
	}
	u.Update(pubsub.Event[goal.Goal]{Type: pubsub.DeletedEvent, Payload: g})
	u.View()
	require.Equal(t, baseline, u.sidebarContent)
}

func TestGoalResizeWithQueueAndTodos(t *testing.T) {
	t.Parallel()
	u, _ := newTodoSpinnerTestUI(t)
	u.header = newHeader(u.com)
	warmCaches(u, false)
	u.promptQueue.SetFetched([]string{"queued"})
	u.currentGoal = &goal.Goal{Status: goal.GoalActive, Objective: "Ship release", UpdatedAt: time.Now()}
	u.focus = uiFocusSidebar
	resize := func(width int) {
		u.Update(tea.WindowSizeMsg{Width: width, Height: 40})
		require.Equal(t, 1, strings.Count(ansi.Strip(u.View().Content), u.currentGoal.Objective))
	}
	resize(100)
	require.Equal(t, uiFocusEditor, u.focus)
	u.togglePillsExpanded()
	require.Equal(t, pillSectionGoal, u.focusedPillSection)
	resize(140)
	require.Equal(t, pillSectionTodos, u.focusedPillSection)
	u.switchPillSection(1)
	require.Equal(t, pillSectionQueue, u.focusedPillSection)
	u.switchPillSection(1)
	require.Equal(t, pillSectionTodos, u.focusedPillSection)
	resize(100)
	u.switchPillSection(-1)
	require.Equal(t, pillSectionGoal, u.focusedPillSection)
}
