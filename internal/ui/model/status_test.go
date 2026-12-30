package model

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/ui/util"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestOnboardingCopyFeedbackCoversHelp(t *testing.T) {
	t.Parallel()

	m := providerUI(newOnboardingWorkspace("vertexai"))
	m.header = newHeader(m.com)
	m.chooseProvider("vertexai")
	draw := func() []string {
		s := uv.NewScreenBuffer(100, 24)
		m.drawBackdrop(s, s.Bounds())
		m.drawLayers(s, s.Bounds())
		return strings.Split(s.String(), "\n")
	}
	before := draw()
	require.Contains(t, before[22], "c copy command")

	const copied = "Command copied to clipboard"
	m.Update(util.NewInfoMsg(copied))
	feedback := draw()
	require.Contains(t, feedback[22], copied)
	require.NotContains(t, feedback[22], "c copy command")
	require.Empty(t, strings.TrimSpace(feedback[23]))
	require.Equal(t, before[:22], feedback[:22])

	m.Update(util.ClearStatusMsg{Seq: m.status.msgSeq})
	require.Equal(t, before, draw())
}

// leadingSpaces counts the spaces at the start of a stripped line.
func leadingSpaces(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}

// drawStatusLines draws the status bar into a screen buffer and returns the
// visible content of each row.
func drawStatusLines(t *testing.T, st *Status, w, h int) []string {
	t.Helper()
	scr := uv.NewScreenBuffer(w, h)
	st.Draw(scr, uv.Rect(0, 0, w, h))
	lines := strings.Split(ansi.Strip(scr.Render()), "\n")
	return lines
}

func TestStatusDrawExpandedHelpRowsAlignWithBadge(t *testing.T) {
	t.Parallel()

	u := newPrismTestUI()
	u.attachments = attachments.New(nil, attachments.Keymap{})
	st := u.status
	st.helpKm = u
	st.ToggleHelp()
	st.SetMode(uiInputModePlan, permission.PermissionModeNormal)

	lines := drawStatusLines(t, st, 100, 6)
	require.True(t, strings.HasPrefix(lines[0], strings.Repeat(" ", badgeLeftInset)+" "+"PLAN"),
		"the badge row must start with the badge inset and its padding: %q", lines[0])

	// Every subsequent help row must start at the same column as the hints
	// on the badge row: badge inset + badge width + separator + help padding.
	badge := st.modeBadge()
	wantHintsCol := badgeLeftInset + lipgloss.Width(badge) + 1 + u.com.Styles.Status.Help.GetPaddingLeft()
	for i, line := range lines[1:] {
		if strings.TrimSpace(line) == "" {
			break
		}
		require.Equal(t, wantHintsCol, leadingSpaces(line),
			"expanded help row %d must align with the badge row hints", i+1)
	}
}

func TestStatusDrawExpandedHelpRowsAlignWithoutBadge(t *testing.T) {
	t.Parallel()

	u := newPrismTestUI()
	u.attachments = attachments.New(nil, attachments.Keymap{})
	st := u.status
	st.helpKm = u
	st.ToggleHelp()
	st.SetMode(uiInputModeCode, permission.PermissionModeNormal)

	lines := drawStatusLines(t, st, 100, 6)
	wantCol := u.com.Styles.Status.Help.GetPaddingLeft()
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			break
		}
		require.Equal(t, wantCol, leadingSpaces(line),
			"expanded help row %d must align with the first row", i)
	}
}

func TestStatusNarrowHints(t *testing.T) {
	t.Parallel()

	u := newPrismTestUI()
	u.attachments = attachments.New(nil, attachments.Keymap{})
	st := u.status
	st.helpKm = u
	st.SetMode(uiInputModeCode, permission.PermissionModeSysadmin)

	for range 2 {
		for w := 1; w <= 100; w++ {
			line := strings.TrimSpace(drawStatusLines(t, st, w, 1)[0])
			if hints, ok := strings.CutPrefix(line, "SYSADMIN"); ok {
				require.NotEqual(t, "…", strings.TrimSpace(hints), "width %d, expanded %t", w, st.ShowingAll())
			}
		}
		st.ToggleHelp()
	}
}
