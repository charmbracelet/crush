package dialog

import (
	"image"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestArchiveAgeCutoff(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		now, want string
		age       ArchiveAge
	}{
		{"2024-03-31T15:12:07Z", "2024-02-29T15:12:07Z", ArchiveAge{1, ArchiveMonths}},
		{"2025-03-31T15:12:07Z", "2025-02-28T15:12:07Z", ArchiveAge{1, ArchiveMonths}},
		{"2025-01-30T15:12:07Z", "2024-11-30T15:12:07Z", ArchiveAge{2, ArchiveMonths}},
		{"2025-03-31T15:12:07Z", "2025-03-01T15:12:07Z", ArchiveAge{30, ArchiveDays}},
		{"2025-03-31T15:12:07Z", "2025-01-20T15:12:07Z", ArchiveAge{10, ArchiveWeeks}},
		{"2025-03-31T15:12:07Z", "2025-03-31T12:12:07Z", ArchiveAge{3, ArchiveHours}},
	} {
		t.Run(tc.now+tc.age.String(), func(t *testing.T) {
			t.Parallel()
			now, err := time.Parse(time.RFC3339, tc.now)
			require.NoError(t, err)
			want, err := time.Parse(time.RFC3339, tc.want)
			require.NoError(t, err)
			got, err := tc.age.Cutoff(now)
			require.NoError(t, err)
			require.Equal(t, want.Unix(), got)
		})
	}
	_, err := (ArchiveAge{0, ArchiveWeeks}).Cutoff(time.Now())
	require.Error(t, err)
	require.Equal(t, "1 month", (ArchiveAge{1, ArchiveMonths}).String())
}

func TestArchiveIdleKeyboardAndMouse(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	d := NewArchiveIdle(&common.Common{Styles: &sty})
	press := func(code rune, text string) Action {
		return d.HandleMsg(tea.KeyPressMsg(tea.Key{Code: code, Text: text}))
	}
	press('1', "1")
	press('0', "0")
	press(tea.KeyTab, "")
	press('w', "w")
	press('e', "e")
	chosen, ok := press(tea.KeyEnter, "").(ActionArchiveIdle)
	require.True(t, ok)
	require.Equal(t, ArchiveAge{10, ArchiveWeeks}, chosen.Age)
	require.InDelta(t, time.Now().Unix()-10*7*86400, chosen.Before, 2)
	// Locate actual rendered labels; clicking private hitboxes would miss a
	// mismatch between the painted buttons and their registered coordinates.
	d = NewArchiveIdle(&common.Common{Styles: &sty})
	click := func(label string) Action {
		screen := uv.NewScreenBuffer(100, 28)
		d.Draw(screen, screen.Bounds())
		for y, line := range strings.Split(ansi.Strip(screen.Render()), "\n") {
			if index := strings.Index(line, label); index >= 0 {
				x := ansi.StringWidth(line[:index])
				return clickDialog(d, image.Pt(x, y))
			}
		}
		t.Fatalf("label %q missing", label)
		return nil
	}
	click("+")
	click("weeks")
	chosen, ok = click("Archive  ").(ActionArchiveIdle)
	require.True(t, ok)
	require.Equal(t, ArchiveAge{31, ArchiveWeeks}, chosen.Age)
	click("−")
	chosen, ok = press(tea.KeyEnter, "").(ActionArchiveIdle)
	require.True(t, ok)
	require.Equal(t, 30, chosen.Age.Amount)
	click("Age")
	d.HandleMsg(tea.PasteMsg{Content: "0"})
	require.Nil(t, press(tea.KeyEnter, ""))
	d.HandleMsg(tea.PasteMsg{Content: "1"})
	chosen, ok = press(tea.KeyEnter, "").(ActionArchiveIdle)
	require.True(t, ok)
	require.Equal(t, "1 week", chosen.Age.String())
	press(tea.KeyTab, "")
	press('z', "z")
	require.Nil(t, press(tea.KeyEnter, ""))
	_, ok = press(tea.KeyEscape, "").(ActionClose)
	require.True(t, ok)
}

func TestArchiveIdleGuardsBlurResizeSmallAreaAndHover(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	d := NewArchiveIdle(&common.Common{Styles: &sty})
	require.True(t, NewOverlay(d).HandlesHover(), "archive idle dialog needs all-motion hover reporting")

	draw := func(w, h int) string {
		screen := uv.NewScreenBuffer(w, h)
		d.Draw(screen, screen.Bounds())
		return screen.Render()
	}
	find := func(rendered, label string) (int, int) {
		t.Helper()
		for y, line := range strings.Split(ansi.Strip(rendered), "\n") {
			if idx := strings.Index(line, label); idx >= 0 {
				return ansi.StringWidth(line[:idx]), y
			}
		}
		t.Fatalf("label %q missing", label)
		return 0, 0
	}

	// Blur and resize must drop stale hitboxes so unfocused clicks never submit.
	idle := draw(100, 28)
	ax, ay := find(idle, "Archive  ")
	d.HandleMsg(tea.BlurMsg{})
	draw(100, 28)
	require.Nil(t, d.HandleMsg(tea.MouseClickMsg(tea.Mouse{X: ax, Y: ay, Button: tea.MouseLeft})))
	d.HandleMsg(tea.FocusMsg{})
	draw(100, 28)
	d.HandleMsg(tea.WindowSizeMsg{Width: 120, Height: 30})
	require.Nil(t, d.HandleMsg(tea.MouseClickMsg(tea.Mouse{X: ax, Y: ay, Button: tea.MouseLeft})))

	// Hovering a button or unit row visibly changes the painted frame.
	idle = draw(100, 28)
	ax, ay = find(idle, "Archive  ")
	d.HandleMsg(tea.MouseMotionMsg(tea.Mouse{X: ax, Y: ay}))
	require.NotEqual(t, idle, draw(100, 28), "hovering Archive must highlight it")
	wx, wy := find(idle, "weeks")
	d.HandleMsg(tea.MouseMotionMsg(tea.Mouse{X: wx, Y: wy}))
	require.NotEqual(t, idle, draw(100, 28), "hovering a unit row must highlight it")

	// Small terminals hide the form and must not submit on Enter.
	small := ansi.Strip(draw(30, 8))
	require.Contains(t, small, "Enlarge the terminal")
	require.Nil(t, d.HandleMsg(tea.KeyPressMsg(tea.Key{Code: tea.KeyEnter})))

	// No matching units must not claim a valid archive explanation.
	d = NewArchiveIdle(&common.Common{Styles: &sty})
	d.HandleMsg(tea.KeyPressMsg(tea.Key{Code: tea.KeyTab}))
	d.HandleMsg(tea.KeyPressMsg(tea.Key{Code: 'z', Text: "z"}))
	plain := ansi.Strip(draw(100, 28))
	require.Contains(t, plain, "No matching units")
	require.NotContains(t, plain, "last activity was more than")
}
