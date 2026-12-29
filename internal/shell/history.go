package shell

import (
	"slices"
	"time"

	"charm.land/cvt"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// Screen returns a copy of the visible cells, row by row, and how many lines
// above them [InteractiveSession.History] has, all taken at one moment so a
// frame never mixes two states of the screen.
func (s *InteractiveSession) Screen() (rows [][]uv.Cell, above int) {
	s.emuMu.RLock()
	defer s.emuMu.RUnlock()
	return s.screen(), len(s.aboveScreen())
}

// History returns a copy of every line the terminal still has, the oldest
// first and the rows of the screen last, and the width of the screen, all taken
// at one moment. Lines above the screen can be shorter than it is wide.
func (s *InteractiveSession) History() (lines [][]uv.Cell, cols int) {
	s.emuMu.RLock()
	defer s.emuMu.RUnlock()
	above := s.aboveScreen()
	lines = make([][]uv.Cell, 0, len(above)+s.emu.Height())
	for _, line := range above {
		lines = append(lines, slices.Clone(line))
	}
	return append(lines, s.screen()...), s.emu.Width()
}

// screen is Screen for callers that hold emuMu.
func (s *InteractiveSession) screen() [][]uv.Cell {
	width, height := s.emu.Width(), s.emu.Height()
	rows := make([][]uv.Cell, height)
	for y := range height {
		row := make([]uv.Cell, width)
		for x := range width {
			if cell := s.emu.CellAt(x, y); cell != nil {
				row[x] = *cell
			}
		}
		rows[y] = row
	}
	return rows
}

// heldFrame is a frame that the child asked to hold back until it is complete.
// The emulator shows the screen from before it meanwhile, but not so the
// scrollback, whose newest lines are then still on that screen.
type heldFrame struct {
	// ends is when the emulator shows the frame even if it is not complete.
	ends time.Time
	// above is how many lines were above the screen, the last blanks of them
	// blank, and newest the first cell of the one before those. The cell tells
	// where that line is now, as a full scrollback loses its oldest lines.
	// A frame longer than the whole scrollback uses the cell again, and then
	// the lines above are wrong until the frame is complete.
	above, blanks int
	newest        *uv.Cell
}

// followFrames keeps frame up to date. Its handlers only look, and run while
// the emulator is written to, so they hold emuMu and its own lock.
func (s *InteractiveSession) followFrames() {
	isFrame := func(params ansi.Params) bool {
		return slices.ContainsFunc(params, func(p ansi.Param) bool {
			return ansi.DECMode(p.Param(-1)) == ansi.ModeSynchronizedOutput
		})
	}
	s.emu.RegisterCsiHandler(ansi.Command('?', 0, 'h'), func(params ansi.Params) bool {
		// Asking again goes on with the same frame.
		if isFrame(params) && !time.Now().Before(s.frame.ends) {
			s.frame = newHeldFrame(s.emu.Emulator)
		}
		return false
	})
	s.emu.RegisterCsiHandler(ansi.Command('?', 0, 'l'), func(params ansi.Params) bool {
		if isFrame(params) {
			s.frame = heldFrame{}
		}
		return false
	})
	s.emu.RegisterEscHandler('c', func() bool { // Full reset
		s.frame = heldFrame{}
		return false
	})
}

func newHeldFrame(emu *cvt.Emulator) heldFrame {
	f := heldFrame{ends: time.Now().Add(cvt.SyncTimeout)}
	if emu.IsAltScreen() {
		return f
	}
	f.above = emu.ScrollbackLen()
	for f.blanks < f.above {
		if line := emu.Scrollback().Line(f.above - 1 - f.blanks); len(line) > 0 {
			f.newest = &line[0]
			break
		}
		f.blanks++
	}
	return f
}

// aboveScreen returns the lines that left the visible screen at its top, which
// belong to the emulator. A full-screen program has none. The caller holds
// emuMu.
func (s *InteractiveSession) aboveScreen() []uv.Line {
	lines, f := s.emu.Scrollback().Lines(), s.frame
	switch {
	case time.Now().Before(f.ends):
		if f.newest == nil {
			return lines[:min(f.above, len(lines))]
		}
		for i := len(lines) - 1; i >= 0; i-- {
			if len(lines[i]) > 0 && &lines[i][0] == f.newest {
				return lines[:i+1+f.blanks]
			}
		}
		return nil // Cleared, or only lines of the frame are left.
	case s.emu.IsAltScreen():
		return nil
	default:
		return lines
	}
}
