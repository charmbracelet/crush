package model

import (
	"strings"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/util"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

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

// TestStatusMessageDrawsOverOnboardingDialog verifies a status message stays
// readable while an onboarding dialog, which sits at the bottom left and
// reaches the status row, is open.
func TestStatusMessageDrawsOverOnboardingDialog(t *testing.T) {
	t.Parallel()

	u := newFrameTestUI(t)
	u.state = uiOnboarding
	u.header = newHeader(u.com)
	d, _ := dialog.NewAPIKeyInput(u.com, true, catwalk.Provider{Name: "Test"}, config.SelectedModel{}, config.SelectedModelTypeLarge)
	u.dialog.OpenDialog(d)
	u.status.Show(util.NewInfoMsg("Copied the code to the clipboard"))

	lines := strings.Split(ansi.Strip(u.View().Content), "\n")
	require.Contains(t, lines[u.layout.status.Min.Y], "Copied the code to the clipboard")
	require.Contains(t, strings.Join(lines, "\n"), "esc exit", "the rest of the dialog stays visible")
}
