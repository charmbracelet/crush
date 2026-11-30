package dialog

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/permission"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// drawOverlay renders an overlay's stack and returns the visible text.
func drawOverlay(t *testing.T, o *Overlay, w, h int) string {
	t.Helper()
	scr := uv.NewScreenBuffer(w, h)
	o.Draw(scr, scr.Bounds(), lipgloss.Color("#161513"))
	return ansi.Strip(scr.Render())
}

// TestBreadcrumbShowsHowTheTopDialogWasReached verifies a sub-dialog
// carries the trail of the titled dialog below it.
func TestBreadcrumbShowsHowTheTopDialogWasReached(t *testing.T) {
	t.Parallel()

	com := newPickerTestCommon()
	commands, err := NewCommands(com, "", permission.PermissionModeNormal, true, false, false, false, nil, nil)
	require.NoError(t, err)
	theme := NewTheme(com)

	o := NewOverlay(commands, theme)
	out := drawOverlay(t, o, 100, 40)

	require.Contains(t, out, "Commands "+breadcrumbSeparator,
		"the trail must name the dialog opened below")
	require.Contains(t, out, breadcrumbSeparator+" Themes",
		"the trail must join to the sub-dialog's title")
}

// TestBreadcrumbEmptyAtTheBottom verifies the bottom dialog carries no
// trail: nothing was opened to reach it.
func TestBreadcrumbEmptyAtTheBottom(t *testing.T) {
	t.Parallel()

	com := newPickerTestCommon()
	commands, err := NewCommands(com, "", permission.PermissionModeNormal, true, false, false, false, nil, nil)
	require.NoError(t, err)

	o := NewOverlay(commands)
	out := drawOverlay(t, o, 100, 40)

	require.NotContains(t, out, "Commands "+breadcrumbSeparator,
		"the bottom dialog must show no trail")
}

// TestBreadcrumbDropsWhenNarrow verifies the title wins the row when
// there is no space for the trail beside it.
func TestBreadcrumbDropsWhenNarrow(t *testing.T) {
	t.Parallel()

	com := newPickerTestCommon()
	commands, err := NewCommands(com, "", permission.PermissionModeNormal, true, false, false, false, nil, nil)
	require.NoError(t, err)

	// Narrow the terminal until the trail no longer fits beside the
	// title: the trail goes, the title stays.
	dropped := false
	for w := 40; w >= 12; w-- {
		o := NewOverlay(commands, NewTheme(com))
		out := drawOverlay(t, o, w, 40)
		if !strings.Contains(out, "Commands "+breadcrumbSeparator+" Themes") {
			require.Contains(t, out, "Themes", "the title must survive")
			dropped = true
			break
		}
	}
	require.True(t, dropped, "the trail must drop before the title at some narrow width")
}

// TestBreadcrumbTrailsMultipleLevels verifies a dialog opened above two
// titled dialogs names both levels.
func TestBreadcrumbTrailsMultipleLevels(t *testing.T) {
	t.Parallel()

	com := newPickerTestCommon()
	commands, err := NewCommands(com, "", permission.PermissionModeNormal, true, false, false, false, nil, nil)
	require.NoError(t, err)
	models := newModelsTestDialog(t, false)
	theme := NewTheme(com)

	o := NewOverlay(commands, models, theme)
	out := drawOverlay(t, o, 120, 44)

	require.Contains(t, out, strings.Join([]string{"Commands", "model", "Themes"}, " "+breadcrumbSeparator+" "),
		"a three-deep stack must trail every titled level")
}

// TestBreadcrumbSinkInterface verifies the picker dialogs all implement
// the sink, so the trail reaches whichever one is on top.
func TestBreadcrumbSinkInterface(t *testing.T) {
	t.Parallel()

	com := newPickerTestCommon()
	var sinks []BreadcrumbSink
	commands, err := NewCommands(com, "", permission.PermissionModeNormal, true, false, false, false, nil, nil)
	require.NoError(t, err)
	sinks = append(sinks, commands, newModelsTestDialog(t, false), NewTheme(com))

	for _, s := range sinks {
		s.SetBreadcrumb("Commands › ")
		require.NotEmpty(t, s.(interface{ DialogTitle() string }).DialogTitle(),
			"a breadcrumb sink must also name itself")
	}
}
