package list

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// Item represents a single item in the lazy-loaded list.
//
// Items participate in the list-level render memo (F6). The cache key
// for each item is (pointer, width, version), so items must bump their
// version (via the embedded *Versioned helper) on every mutation that
// changes the rendered output.
type Item interface {
	// Render returns the string representation of the item for the given
	// width.
	Render(width int) string

	// Version returns a monotonic counter that the list-level cache
	// uses to detect mutations. Items must increment the version
	// (via Versioned.Bump) on every state change that would alter
	// the rendered output.
	Version() uint64

	// reportTo makes the item's bumps also advance version, the items
	// version of the list holding it. Only embedding *Versioned provides
	// it, so every item tells its list about changes.
	reportTo(version *uint64)
	// leave stops the item reporting to version once a list drops it, so
	// a dropped item neither invalidates that list nor keeps it alive.
	leave(version *uint64)
}

// Versioned is a tiny embeddable helper that satisfies Item.Version()
// and provides a Bump() method to call from every state-mutating
// method. Items typically embed *Versioned alongside their other
// helpers; see chat.AssistantMessageItem for the canonical wiring.
//
// Bump() is not safe for concurrent use; callers must hold whatever
// synchronization their item type already requires for state
// mutations. The list itself never reads Version() from a goroutine
// other than the UI thread.
type Versioned struct {
	v uint64
	// listVersion is the items version of the list that last took the
	// item. A bump advances it too, so the list learns of any item change
	// in O(1); polling every item would be O(n) per frame, and a global
	// counter would invalidate unrelated lists.
	listVersion *uint64
}

// NewVersioned returns a fresh *Versioned at version zero.
func NewVersioned() *Versioned {
	return &Versioned{}
}

// Version returns the current version counter.
func (vc *Versioned) Version() uint64 {
	return vc.v
}

// Bump advances the version counter by one. Mutators on items that
// affect the rendered output must call Bump exactly once per
// observable state change. Bumping more than once per change is
// harmless other than a single extra cache miss.
// Bump on a nil *Versioned is a no-op.
func (vc *Versioned) Bump() {
	if vc == nil {
		return
	}
	vc.v++
	if vc.listVersion != nil {
		*vc.listVersion++
	}
}

func (vc *Versioned) reportTo(version *uint64) {
	vc.listVersion = version
}

func (vc *Versioned) leave(version *uint64) {
	// Another list may have taken the item since.
	if vc.listVersion == version {
		vc.listVersion = nil
	}
}

// RawRenderable represents an item that can provide a raw rendering
// without additional styling.
type RawRenderable interface {
	// RawRender returns the raw rendered string without any additional
	// styling.
	RawRender(width int) string
}

// Focusable represents an item that can be aware of focus state changes.
type Focusable interface {
	// SetFocused sets the focus state of the item.
	SetFocused(focused bool)
}

// Highlightable represents an item that can highlight a portion of its content.
type Highlightable interface {
	// SetHighlight highlights the content from the given start to end
	// positions. Use -1 for no highlight.
	SetHighlight(startLine, startCol, endLine, endCol int)
	// Highlight returns the current highlight positions within the item.
	Highlight() (startLine, startCol, endLine, endCol int)
}

// HeightStable is implemented by items whose line count at a given width
// does not change when their version does, such as picker rows whose match
// or focus changes only restyle them. The list then reuses the last cached
// height for scroll geometry instead of rendering the item again, and
// renders it only when it is drawn. A height that does change anyway is
// picked up on that draw.
type HeightStable interface {
	// HeightStable reports whether the item's height is stable across
	// version bumps.
	HeightStable() bool
}

// MouseClickable represents an item that can handle mouse click events.
type MouseClickable interface {
	// HandleMouseClick processes a mouse click event at the given coordinates.
	// It returns true if the event was handled, false otherwise.
	HandleMouseClick(btn ansi.MouseButton, x, y int) bool
}

// MouseClickCommandable represents an item that can handle mouse click
// events and produce a command, such as opening a hyperlink in the
// browser. When the returned command is non-nil, the chat click dispatcher
// suppresses the generic expansion toggle, so acting on a discrete
// clickable region never also toggles the item.
type MouseClickCommandable interface {
	// HandleMouseClickCmd processes a mouse click event at the given
	// coordinates. It returns whether the event was handled and an
	// optional command to execute.
	HandleMouseClickCmd(btn ansi.MouseButton, x, y int) (bool, tea.Cmd)
}

// SpacerItem is a spacer item that adds vertical space in the list.
type SpacerItem struct {
	*Versioned
	Height int
}

// NewSpacerItem creates a new [SpacerItem] with the specified height.
func NewSpacerItem(height int) *SpacerItem {
	return &SpacerItem{
		Versioned: NewVersioned(),
		Height:    max(0, height-1),
	}
}

// Render implements the Item interface for [SpacerItem].
func (s *SpacerItem) Render(width int) string {
	return strings.Repeat("\n", s.Height)
}
