package dialog

import (
	"cmp"
	"slices"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/dustin/go-humanize"
	"github.com/rivo/uniseg"
	"github.com/sahilm/fuzzy"
)

// sameFuzzyMatch reports whether two fuzzy.Match values are
// observably equal. Because Match contains a slice (MatchedIndexes)
// it is not directly comparable with ==; we compare the scalar
// fields and then walk the indexes. The dialog list items use this
// to skip gratuitous version bumps when SetMatch reapplies the same
// match.
func sameFuzzyMatch(a, b fuzzy.Match) bool {
	return a.Str == b.Str &&
		a.Index == b.Index &&
		a.Score == b.Score &&
		slices.Equal(a.MatchedIndexes, b.MatchedIndexes)
}

// ListItem represents a selectable and searchable item in a dialog list.
type ListItem interface {
	list.FilterableItem
	list.Focusable
	list.MatchSettable

	// ID returns the unique identifier of the item.
	ID() string
}

// sessionGutter is the width of the column left of the titles, where a mark
// shows what a session is doing.
const sessionGutter = 2

// sessionMark is what the gutter shows for a session. The zero value is one
// with nothing new.
type sessionMark struct {
	kind  sessionMarkKind
	glyph string
}

type sessionMarkKind uint8

const (
	sessionNeedsYou sessionMarkKind = iota + 1
	sessionRunning
	sessionFinished
)

// SessionItem wraps a [session.Session] to implement the [ListItem] interface.
type SessionItem struct {
	pickerRow
	session.Session
	t                *styles.Styles
	sessionsMode     sessionsMode
	updateTitleInput textinput.Model
	hideInfo         bool
	mark             sessionMark
}

var _ ListItem = &SessionItem{}

// Filter returns the filterable value of the session.
func (s *SessionItem) Filter() string {
	return s.Title
}

// ID returns the unique identifier of the session.
func (s *SessionItem) ID() string {
	return s.Session.ID
}

// InputValue returns the updated title value
func (s *SessionItem) InputValue() string {
	return s.updateTitleInput.Value()
}

// HandleInput forwards input message to the update title input
func (s *SessionItem) HandleInput(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	s.updateTitleInput, cmd = s.updateTitleInput.Update(msg)
	s.Bump()
	return cmd
}

// Cursor returns the cursor of the update title input
func (s *SessionItem) Cursor() *tea.Cursor {
	cur := s.updateTitleInput.Cursor()
	if cur != nil {
		cur.X += sessionGutter
	}
	return cur
}

// InfoText returns the secondary text shown on the right of the item.
func (s *SessionItem) InfoText() string {
	switch s.mark.kind {
	case sessionNeedsYou:
		return "needs you"
	case sessionRunning:
		return "now"
	}
	return humanize.Time(time.Unix(s.UpdatedAt, 0))
}

// SetHideInfo controls whether the timestamp info column is shown. The
// dialog hides it uniformly when it would crowd the title.
func (s *SessionItem) SetHideInfo(v bool) {
	if s.hideInfo == v {
		return
	}
	s.hideInfo = v
	s.invalidate()
}

// Render returns the string representation of the session item.
func (s *SessionItem) Render(width int) string {
	info := s.InfoText()
	if s.hideInfo && s.mark.kind != sessionNeedsYou {
		// Its words tell a dot that needs the user from one that does not.
		info = ""
	}
	styles := ListItemStyles{
		ItemBlurred:     s.t.Dialog.NormalItem,
		ItemFocused:     s.t.Dialog.SelectedItem,
		InfoTextBlurred: s.t.Dialog.Sessions.InfoBlurred,
		InfoTextFocused: s.t.Dialog.Sessions.InfoFocused,
	}
	if s.mark.kind == sessionNeedsYou && s.sessionsMode == sessionsModeNormal {
		// The selected row keeps its own color, which reads better on it.
		styles.InfoTextBlurred = s.t.Dialog.Sessions.NeedsYou
	}

	switch s.sessionsMode {
	case sessionsModeDeleting:
		styles.ItemBlurred = s.t.Dialog.Sessions.DeletingItemBlurred
		styles.ItemFocused = s.t.Dialog.Sessions.DeletingItemFocused
	case sessionsModeUpdating:
		styles.ItemBlurred = s.t.Dialog.Sessions.RenamingItemBlurred
		styles.ItemFocused = s.t.Dialog.Sessions.RenamingingItemFocused
		if s.focused {
			const cursorPadding = 1
			inputWidth := max(0, width-sessionGutter-styles.ItemFocused.GetHorizontalFrameSize()-cursorPadding)
			s.updateTitleInput.SetWidth(inputWidth)
			s.updateTitleInput.Placeholder = s.Title
			return s.gutter(styles) + styles.ItemFocused.Render(common.TextInputView(s.updateTitleInput))
		}
	}

	return s.gutter(styles) + s.render(styles, s.Title, info, max(0, width-sessionGutter))
}

// gutter renders the mark of the session, on the background of its row.
func (s *SessionItem) gutter(row ListItemStyles) string {
	rowStyle := row.ItemBlurred
	if s.focused {
		rowStyle = row.ItemFocused
	}
	style := rowStyle.Padding(0)
	// The colors are made for the plain background. On the selected row, and
	// while deleting or renaming, the mark goes with the title.
	if !s.focused && s.sessionsMode == sessionsModeNormal {
		switch s.mark.kind {
		case sessionNeedsYou:
			style = s.t.Dialog.Sessions.NeedsYou
		case sessionRunning:
			style = s.t.Dialog.Spinner
		}
	}
	return style.Background(rowStyle.GetBackground()).Render(" " + cmp.Or(s.mark.glyph, " "))
}

// sessionItems takes a slice of [session.Session]s and convert them to a slice
// of [ListItem]s.
func sessionItems(t *styles.Styles, mode sessionsMode, sessions ...session.Session) []list.FilterableItem {
	items := make([]list.FilterableItem, len(sessions))
	for i, s := range sessions {
		item := &SessionItem{pickerRow: newPickerRow(), Session: s, t: t, sessionsMode: mode}
		if mode == sessionsModeUpdating {
			item.updateTitleInput = textinput.New()
			item.updateTitleInput.SetVirtualCursor(false)
			item.updateTitleInput.Prompt = ""
			item.updateTitleInput.SetStyles(sessionRenameInputStyles(t))
			item.updateTitleInput.SetValue(s.Title)
			item.updateTitleInput.Focus()
		}
		items[i] = item
	}
	return items
}

// sessionRenameInputStyles returns the styles of the input that renames a
// session.
func sessionRenameInputStyles(t *styles.Styles) textinput.Styles {
	inputStyle := t.TextInput
	inputStyle.Focused.Placeholder = t.Dialog.Sessions.RenamingPlaceholder
	return inputStyle
}

func matchedRanges(in []int) [][2]int {
	if len(in) == 0 {
		return [][2]int{}
	}
	current := [2]int{in[0], in[0]}
	if len(in) == 1 {
		return [][2]int{current}
	}
	var out [][2]int
	for i := 1; i < len(in); i++ {
		if in[i] == current[1]+1 {
			current[1] = in[i]
		} else {
			out = append(out, current)
			current = [2]int{in[i], in[i]}
		}
	}
	out = append(out, current)
	return out
}

func bytePosToVisibleCharPos(str string, rng [2]int) (int, int) {
	bytePos, byteStart, byteStop := 0, rng[0], rng[1]
	pos, start, stop := 0, 0, 0
	gr := uniseg.NewGraphemes(str)
	for byteStart > bytePos {
		if !gr.Next() {
			break
		}
		bytePos += len(gr.Str())
		pos += max(1, gr.Width())
	}
	start = pos
	for byteStop > bytePos {
		if !gr.Next() {
			break
		}
		bytePos += len(gr.Str())
		pos += max(1, gr.Width())
	}
	stop = pos
	return start, stop
}
