package dialog

import (
	"fmt"
	"image"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// wheelTarget draws d and returns the cell where text is painted, so wheel
// input lands on the dialog's content.
func wheelTarget(t *testing.T, d Dialog, area image.Rectangle, text string) image.Point {
	t.Helper()
	scr := uv.NewScreenBuffer(area.Max.X, area.Max.Y)
	d.Draw(scr, area)
	for y, line := range strings.Split(ansi.Strip(scr.Render()), "\n") {
		if before, _, ok := strings.Cut(line, text); ok {
			return image.Pt(ansi.StringWidth(before), y)
		}
	}
	t.Fatalf("%q is not painted", text)
	return image.Point{}
}

// TestWheelKeepsFullDistance checks that dialogs scroll by the whole wheel
// delta rather than by a fixed step per wheel message.
func TestWheelKeepsFullDistance(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	com := &common.Common{Styles: &sty}
	area := image.Rect(0, 0, 100, 30)
	wheel := func(p image.Point, deltaY float64) tea.Msg {
		return common.CoalescedWheelMsg{Mouse: tea.Mouse{X: p.X, Y: p.Y}, DeltaY: deltaY}
	}

	t.Run("permissions", func(t *testing.T) {
		t.Parallel()
		p := NewPermissions(com, permission.PermissionRequest{
			ToolName: "custom", Description: strings.Repeat("Review this line.\n", 100),
		})
		at := wheelTarget(t, p, area, "Review this line.")
		p.HandleMsg(wheel(at, 6))
		require.Equal(t, 6, p.viewport.YOffset())
		p.HandleMsg(wheel(at, 1))
		require.Equal(t, 7, p.viewport.YOffset())
	})

	t.Run("arguments", func(t *testing.T) {
		t.Parallel()
		args := make([]commands.Argument, 15)
		for i := range args {
			args[i] = commands.Argument{ID: fmt.Sprint(i), Title: fmt.Sprintf("Field %d", i)}
		}
		a := NewArguments(com, "Arguments", "Description", args, ActionRunCustomCommand{})
		at := wheelTarget(t, a, area, "Field 1")
		a.HandleMsg(wheel(at, 6))
		require.Equal(t, 6, a.viewport.YOffset())
		// Single steps move the viewport even when they hide part of the
		// focused field, in either direction.
		a.HandleMsg(wheel(at, 1))
		require.Equal(t, 7, a.viewport.YOffset())
		a.focusInput(len(args) - 1)
		bottom := a.viewport.YOffset()
		a.HandleMsg(wheel(at, -1))
		require.Equal(t, bottom-1, a.viewport.YOffset())
	})

	t.Run("question confirmation", func(t *testing.T) {
		t.Parallel()
		f := NewQuestionForm(&sty, question.Request{Questions: []question.Question{
			{ID: "a", Type: question.TypeFreeText, Text: "First"},
			{ID: "b", Type: question.TypeFreeText, Text: "Second"},
		}})
		f.activeIdx = f.numQuestions
		require.True(t, f.isConfirmTab())
		f.HandleWheel(1, 0)
		require.False(t, f.confirmComp.userScrolled, "a horizontal wheel keeps the first view on the answers")
		for _, step := range []struct{ delta, offset int }{{6, 6}, {-3, 3}, {-1000, 0}} {
			f.HandleWheel(0, float64(step.delta))
			require.Equal(t, step.offset, f.confirmComp.scrollOffset)
		}
	})
}
