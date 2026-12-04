package dialog

import (
	"fmt"
	"image"
	"image/color"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

func TestPermissionsMousePaintedButtons(t *testing.T) {
	t.Parallel()
	// A row, full-screen rows (even and odd widths), stacked buttons, and
	// compact rows (even and odd widths).
	for _, size := range []image.Point{{160, 60}, {70, 35}, {71, 35}, {24, 35}, {40, 12}, {41, 12}} {
		for _, danger := range []string{"", "Dangerous shell operation"} {
			t.Run(fmt.Sprintf("%v/danger=%t", size, danger != ""), func(t *testing.T) {
				t.Parallel()
				p := newTestPermissionsWithDanger(t, danger)
				screen := drawScreen(p, image.Rectangle{Max: size})
				for _, option := range permissionOptions {
					point := paintedTextPoint(t, screen, option.text)
					bg := screen.CellAt(point.X, point.Y).Style.Bg
					left, right := point.X, point.X
					for left > 0 && screen.CellAt(left-1, point.Y).Style.Bg == bg {
						left--
					}
					for right+1 < size.X && screen.CellAt(right+1, point.Y).Style.Bg == bg {
						right++
					}
					for _, button := range []tea.MouseButton{tea.MouseRight, tea.MouseMiddle} {
						require.Nil(t, p.HandleMsg(tea.MouseClickMsg{X: point.X, Y: point.Y, Button: button}))
						require.Nil(t, p.HandleMsg(tea.MouseReleaseMsg{X: point.X, Y: point.Y, Button: button}))
					}
					require.Nil(t, p.HandleMsg(tea.MouseReleaseMsg{X: point.X, Y: point.Y, Button: tea.MouseLeft}))
					for _, x := range []int{left, right} {
						response, ok := clickDialog(p, image.Pt(x, point.Y)).(ActionPermissionResponse)
						require.True(t, ok, "edge x=%d of %q must hit", x, option.text)
						require.Equal(t, option.action, response.Action)
					}
					require.Nil(t, clickDialog(p, image.Pt(left-1, point.Y)), "cell left of %q must miss", option.text)
					require.Nil(t, clickDialog(p, image.Pt(right+1, point.Y)), "cell right of %q must miss", option.text)
				}
			})
		}
	}
}

func TestPermissionsMouseInvalidation(t *testing.T) {
	t.Parallel()
	area := image.Rect(3, 2, 103, 42)
	for _, msg := range []tea.Msg{tea.BlurMsg{}, tea.WindowSizeMsg{Width: 35, Height: 20}, common.CoalescedWheelMsg{DeltaY: 5}, tea.KeyPressMsg{Code: 'f', Text: "f"}} {
		p := newTestPermissions(t)
		allow := paintedTextPoint(t, drawScreen(p, area), "Allow")
		p.HandleMsg(motionAt(allow))
		if wheel, ok := msg.(common.CoalescedWheelMsg); ok {
			// The content ends a blank row above the buttons.
			wheel.Mouse = tea.Mouse{X: allow.X, Y: allow.Y - 2}
			msg = wheel
		}
		require.Nil(t, p.HandleMsg(msg))
		require.Nil(t, clickDialog(p, allow), "%T retires the buttons until the next draw", msg)
	}
	p := newTestPermissions(t)
	drawScreen(p, image.Rect(0, 0, 40, 8))
	for y := 8; y < 30; y++ {
		require.Nil(t, clickDialog(p, image.Pt(10, y)), "buttons below the screen take no clicks")
	}
}

// TestPermissionsHoverLeavesSelection checks that hover paints only the
// button under the pointer and that Enter keeps answering the keyboard
// selection.
func TestPermissionsHoverLeavesSelection(t *testing.T) {
	t.Parallel()
	edit := permission.PermissionRequest{ToolName: tools.EditToolName, Danger: "Dangerous shell operation", Params: tools.EditPermissionsParams{
		FilePath: "example.go", OldContent: "before", NewContent: "after",
	}}
	for _, test := range []struct {
		name            string
		request         permission.PermissionRequest
		keys            []tea.Msg
		selected, hover string
		want            PermissionAction
	}{
		{"plain", permission.PermissionRequest{ToolName: "bash"}, nil, "Allow", "Allow for Session", PermissionAllow},
		// Crossing Allow on a flagged request leaves Enter on the safe
		// default.
		{"flagged fullscreen diff", edit, []tea.Msg{keyMsg('f')}, "Deny", "Allow", PermissionDeny},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			sty := styles.CharmtonePantera()
			p := NewPermissions(&common.Common{Styles: &sty}, test.request)
			for _, key := range test.keys {
				p.HandleMsg(key)
			}
			area := image.Rect(0, 0, 160, 40)
			screen := drawScreen(p, area)
			selected, hover := paintedTextPoint(t, screen, test.selected), paintedTextPoint(t, screen, test.hover)
			selectedStyle, idleStyle := screen.CellAt(selected.X, selected.Y).Style, screen.CellAt(hover.X, hover.Y).Style
			require.Nil(t, p.HandleMsg(motionAt(hover)))
			screen = drawScreen(p, area)
			require.Equal(t, color.RGBAModel.Convert(sty.Button.Hovered.GetBackground()), color.RGBAModel.Convert(screen.CellAt(hover.X, hover.Y).Style.Bg), "hover shows what a click would hit")
			require.Equal(t, selectedStyle, screen.CellAt(selected.X, selected.Y).Style, "the keyboard selection keeps its look")
			require.Nil(t, p.HandleMsg(motionAt(image.Point{})))
			require.Equal(t, idleStyle, drawScreen(p, area).CellAt(hover.X, hover.Y).Style, "departure clears the highlight")
			require.Nil(t, p.HandleMsg(motionAt(hover)))
			response, ok := p.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter}).(ActionPermissionResponse)
			require.True(t, ok)
			require.Equal(t, test.want, response.Action)
		})
	}
}

func TestPermissionsMouseBlurRequiresFocusedDraw(t *testing.T) {
	t.Parallel()
	p := newTestPermissions(t)
	area := image.Rect(0, 0, 100, 40)
	allow := paintedTextPoint(t, drawScreen(p, area), "Allow")
	p.HandleMsg(tea.BlurMsg{})
	drawScreen(p, area)
	require.Nil(t, clickDialog(p, allow), "covered draws must not rearm buttons")
	p.HandleMsg(tea.FocusMsg{})
	require.Nil(t, clickDialog(p, allow), "focus requires a fresh visible draw")
	drawScreen(p, area)
	response, ok := clickDialog(p, allow).(ActionPermissionResponse)
	require.True(t, ok)
	require.Equal(t, PermissionAllow, response.Action)
}
