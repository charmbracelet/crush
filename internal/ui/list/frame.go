package list

import (
	"slices"
	"strings"
	"unsafe"
)

// frameMemo joins a window of rendered lines into a frame. Rendered lines
// are immutable strings owned by cache entries, so a window made of the same
// strings as the last one joins to the same frame, which is returned without
// copying every visible line again.
type frameMemo struct {
	frame string
	// lines is the window frame was joined from, and spare the buffer the
	// next window is collected into.
	lines, spare []string
}

// buf returns an empty buffer for the next window, never the last one.
func (f *frameMemo) buf() []string { return f.spare[:0] }

// join returns lines joined by newlines, reusing the last frame when lines
// are the very strings it was joined from.
func (f *frameMemo) join(lines []string) string {
	if f.lines != nil && slices.EqualFunc(lines, f.lines, sameString) {
		f.spare = lines
		return f.frame
	}
	f.frame = strings.Join(lines, "\n")
	f.lines, f.spare = lines, f.lines
	return f.frame
}

// sameString reports whether a and b are the same string in memory, which
// is cheaper than comparing their bytes and enough for strings taken from
// the same render.
func sameString(a, b string) bool {
	return len(a) == len(b) && unsafe.StringData(a) == unsafe.StringData(b)
}
