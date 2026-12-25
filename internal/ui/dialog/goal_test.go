package dialog

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/goal"
	"github.com/charmbracelet/x/exp/golden"
	"github.com/stretchr/testify/require"
)

func TestGoalDialog(t *testing.T) {
	t.Parallel()
	com := newPickerTestCommon()
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	d := NewGoal(com, nil)
	require.Nil(t, d.HandleMsg(enter))
	d.HandleMsg(tea.PasteMsg{Content: "Fix tests"})
	require.Equal(t, ActionGoalSave{Objective: "Fix tests"}, d.HandleMsg(enter))
	g := &goal.Goal{GoalID: "id", Objective: "Fix tests", Status: goal.GoalPaused, ActiveSeconds: 65}
	d = NewGoal(com, g)
	require.Equal(t, ActionGoalResume{}, d.HandleMsg(enter))
	d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
	require.Equal(t, ActionGoalEdit{}, d.HandleMsg(enter))
	d.Edit(g.Objective, true)
	require.Equal(t, ActionGoalResume{}, d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEsc}))
	require.Equal(t, ActionGoalSave{ID: "id", Objective: g.Objective, Resume: true}, d.HandleMsg(enter))
	g.Objective = strings.Repeat("修正ить ", 40)
	for _, width := range []int{24, 40, 80} {
		for _, height := range []int{8, 16} {
			drawFits(t, NewGoal(com, g), width, height)
			drawFits(t, NewGoal(com, nil), width, height)
		}
	}
}

func TestGoalDialogGolden(t *testing.T) {
	t.Parallel()
	com := newPickerTestCommon()
	var screens []string
	for _, g := range []*goal.Goal{nil, {Objective: "Fix failing tests", Status: goal.GoalPaused, ActiveSeconds: 95}, {Objective: "Fix failing tests", Status: goal.GoalComplete, ActiveSeconds: 120}} {
		screens = append(screens, strings.Trim(strings.Join(drawFits(t, NewGoal(com, g), 64, 14), "\n"), "\n"))
	}
	golden.RequireEqual(t, []byte(strings.Join(screens, "\n\n")))
}
