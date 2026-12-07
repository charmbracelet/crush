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

func TestTodoPillFitsWidth(t *testing.T) {
	t.Parallel()

	sty := common.DefaultCommon(nil).Styles
	todos := []session.Todo{
		{Content: "a", Status: session.TodoStatusCompleted},
		{Content: "Refactor the very long task name that keeps going and going", Status: session.TodoStatusInProgress},
	}
	pill := func(w int) string { return todoPill(todos, "*", false, false, -1, sty, w) }
	for _, w := range []int{20, 30, 47, 80} {
		got := pill(w)
		require.LessOrEqual(t, lipgloss.Width(got), max(w, lipgloss.Width(pill(0))), "width %d", w)
		rows := strings.Split(got, "\n")
		require.Len(t, rows, pillHeightWithBorder)
		for _, row := range rows {
			require.Equal(t, lipgloss.Width(rows[0]), lipgloss.Width(row), "the progress edge spans the pill at width %d", w)
		}
	}
	require.Contains(t, ansi.Strip(pill(80)), "Refactor")
	require.NotContains(t, ansi.Strip(pill(15)), "Refactor")
}
