package shell

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"charm.land/cvt"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

// historySession is a session of 40 by 5 cells that keeps 20 lines above its
// screen.
type historySession struct {
	*InteractiveSession
	t *testing.T
}

func newHistorySession(t *testing.T) historySession {
	t.Helper()

	session, err := NewInteractiveSession(InteractiveSessionOptions{
		Command: "sleep 60", WorkingDir: t.TempDir(), Cols: 40, Rows: 5, ScrollbackSize: 20,
	})
	require.NoError(t, err)
	t.Cleanup(func() { stopTestSession(session) })
	return historySession{session, t}
}

// print writes to the terminal as the program would.
func (s historySession) print(output string) {
	s.emuMu.Lock()
	defer s.emuMu.Unlock()
	_, _ = s.emu.Write([]byte(output))
}

// text returns the lines the session still has, which have to agree with its
// screen.
func (s historySession) text() []string {
	s.t.Helper()

	text := func(rows [][]uv.Cell) (lines []string) {
		for _, row := range rows {
			lines = append(lines, strings.TrimRight(uv.Line(row).String(), " "))
		}
		return lines
	}
	lines, _ := s.History()
	screen, above := s.Screen()
	require.Len(s.t, lines, above+len(screen))
	require.Equal(s.t, text(screen), text(lines[above:]))
	return text(lines)
}

// count returns the output of a program that counts.
func count(from, to int) string {
	var b strings.Builder
	for i := from; i <= to; i++ {
		fmt.Fprintf(&b, "%d\r\n", i)
	}
	return b.String()
}

// TestHistoryDuringHeldFrame covers a program that has its output held back
// until a frame is complete. Lines leave the screen meanwhile that the
// terminal still shows.
func TestHistoryDuringHeldFrame(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	const hold, show = "\x1b[?2026h", "\x1b[?2026l"
	for name, tt := range map[string]struct {
		before, frame string
		lost          int // Lines that the frame removes for good.
	}{
		"nothing above yet":          {count(1, 4), count(5, 9), 0},
		"some lines above":           {count(1, 12), count(13, 15), 0},
		"all it can keep":            {count(1, 40), count(41, 43), 3},
		"more than it can keep":      {count(1, 12), count(13, 60), 8},
		"blank lines at the border":  {count(1, 9) + strings.Repeat("\r\n", 7), count(10, 13), 0},
		"only blank lines above":     {strings.Repeat("\r\n", 9), count(1, 2), 0},
		"asked for twice":            {count(1, 12), count(13, 14) + hold + count(15, 16), 0},
		"cleared":                    {count(1, 12), "\x1b[3J" + count(13, 14), 8},
		"a full-screen program":      {count(1, 12) + "\x1b[?1049h", count(1, 9), 0},
		"a full-screen program ends": {count(1, 12) + "\x1b[?1049h", "\x1b[?1049l" + count(13, 14), 0},
		"one starts":                 {count(1, 12), "\x1b[?1049h" + count(1, 9), 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			session, plain := newHistorySession(t), newHistorySession(t)
			session.print(tt.before)
			before := session.text()
			session.print(hold + tt.frame)
			require.Equal(t, before[tt.lost:], session.text())
			session.print(show)
			plain.print(tt.before + strings.ReplaceAll(tt.frame, hold, ""))
			require.Equal(t, plain.text(), session.text())
		})
	}

	for name, end := range map[string]func(historySession){
		"a resize ends it": func(s historySession) { s.Resize(40, 6) },
		"a reset ends it":  func(s historySession) { s.print("\x1bc" + count(1, 12)) },
		"it takes too long": func(historySession) {
			time.Sleep(cvt.SyncTimeout + 50*time.Millisecond)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			session, plain := newHistorySession(t), newHistorySession(t)
			session.print(count(1, 12) + hold + count(13, 15))
			plain.print(count(1, 12) + count(13, 15))
			end(session)
			end(plain)
			require.Equal(t, plain.text(), session.text())
		})
	}
}
