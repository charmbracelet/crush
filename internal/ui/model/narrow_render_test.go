package model

import (
	"fmt"
	"image"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestLandingViewFitsMainArea(t *testing.T) {
	t.Parallel()

	for _, sz := range [][2]int{{80, 14}, {40, 14}, {24, 20}, {36, 8}, {60, 6}, {20, 3}} {
		t.Run(fmt.Sprintf("%dx%d", sz[0], sz[1]), func(t *testing.T) {
			t.Parallel()

			com := common.DefaultCommon(nil)
			com.Workspace = &testWorkspace{cfg: &config.Config{Options: &config.Options{}}}
			u := &UI{com: com}
			for i := range 15 {
				u.skillStates = append(u.skillStates, &skills.SkillState{
					Name: fmt.Sprintf("skill-number-%02d", i),
					Path: fmt.Sprintf("/s/%02d/SKILL.md", i),
				})
			}
			u.layout.main = image.Rect(0, 0, sz[0], sz[1])
			out := u.landingView()
			lines := strings.Split(out, "\n")
			// The full layout keeps a gap above the editor; shorter areas
			// spend that row first and may then fill the whole area.
			limit := sz[1]
			if sz[1] >= landingFullHeight(lipgloss.Height(u.modelInfo(sz[0]))) {
				limit = sz[1] - 1
			}
			require.LessOrEqual(t, len(lines), limit)
			for _, l := range lines {
				require.LessOrEqual(t, ansi.StringWidth(l), sz[0])
			}
		})
	}
}

func TestTodoSummaryFitsWidth(t *testing.T) {
	t.Parallel()

	sty := common.DefaultCommon(nil).Styles
	todos := []session.Todo{
		{Content: "a", Status: session.TodoStatusCompleted},
		{Content: "Refactor the very long task name that keeps going and going", Status: session.TodoStatusInProgress},
	}
	row := func(w int) string {
		summary := todoSummary(todos, span{"*", sty.Pills.TodoSpinner}, false, sty)
		return dockRow(w, sty.Pills.Background, sty.Pills.TodoBar, summary, []span{{pillCaretClosed, sty.Pills.Muted}})
	}
	for _, w := range []int{6, 15, 20, 30, 47, 80} {
		got := row(w)
		require.Equal(t, w, lipgloss.Width(got), "width %d", w)
		require.Contains(t, ansi.Strip(got), pillCaretClosed, "width %d keeps the caret", w)
	}
	require.Contains(t, ansi.Strip(row(80)), "Refactor")
	require.Contains(t, ansi.Strip(row(30)), "Refactor t…", "the task gives way first")
	require.NotContains(t, ansi.Strip(row(15)), "Refactor")
}
