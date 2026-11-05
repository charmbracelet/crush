package dialog

import (
	"image/color"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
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

// SessionItem wraps a [session.Session] to implement the [ListItem] interface.
type SessionItem struct {
	pickerRow
	session.Session
	t          *styles.Styles
	isCurrent  bool
	hasCurrent bool
	hideInfo   bool
	// activity and unread choose the status dot and the shimmer.
	activity session.Activity
	unread   bool
	// frameTime is the shimmer frame a working title shows.
	frameTime time.Time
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

// InfoText returns the secondary text shown on the right of the item.
func (s *SessionItem) InfoText() string {
	return common.FormatAge(time.Since(time.Unix(s.UpdatedAt, 0)))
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
	if s.hideInfo {
		info = ""
	}
	styles := modalItemStyles(s.t, s.isCurrent, s.hasCurrent)

	styles.InfoTextFocused = styles.InfoTextFocused.Foreground(styles.ItemFocused.GetForeground())

	status := SessionStatusColor(s.t, s.activity.State, s.unread)
	return s.renderFormatted(styles, s.Title, info, width, rowFormat{
		truncate: common.TruncateMiddle,
		markup: func(title string, matched []int) string {
			return SessionTitle(title, matched, s.activity, s.frameTime)
		},
		marker: status,
	})
}

// setActivity sets what the status dot and the shimmer show.
func (s *SessionItem) setActivity(activity session.Activity, unread bool) {
	if s.activity == activity && s.unread == unread {
		return
	}
	s.activity, s.unread, s.frameTime = activity, unread, time.Now()
	s.invalidate()
}

// advance moves a shimmering title to the frame at now and reports whether
// it shimmers.
func (s *SessionItem) advance(now time.Time) bool {
	if !SessionShimmers(s.activity) {
		return false
	}
	s.frameTime = now
	s.invalidate()
	return true
}

// SessionStatusColor returns the colour of a session's status dot, or nil
// when the session needs no attention: it is blocked on a prompt, ended in
// an error, or idle with a reply this client has not read. A working
// session has no dot; its title shimmers instead.
func SessionStatusColor(t *styles.Styles, state session.ActivityState, unread bool) color.Color {
	switch state {
	case session.ActivityBlocked:
		return t.Status.WarnIndicator.GetBackground()
	case session.ActivityError:
		return t.Status.ErrorIndicator.GetBackground()
	case session.ActivityWorking:
		return nil
	}
	if unread {
		return t.Dialog.Sessions.UnreadIndicator.GetForeground()
	}
	return nil
}

// sessionShimmerStep is how long the shimmer's bright patch takes to move
// one grapheme.
const sessionShimmerStep = 60 * time.Millisecond

// SGR toggles that change one attribute and leave the row's colours alone.
var (
	titleNormal      = ansi.NewStyle().Normal().String()
	titleFaint       = ansi.NewStyle().Normal().Faint().String()
	titleBright      = ansi.NewStyle().Normal().Bold().String()
	titleUnderline   = ansi.NewStyle().Underline(true).String()
	titleNoUnderline = ansi.NewStyle().Underline(false).String()
)

// SessionShimmers reports whether a session's title shimmers: the session
// is working, and the server reported when its run started, which times the
// shimmer.
func SessionShimmers(activity session.Activity) bool {
	return activity.State == session.ActivityWorking && !activity.StartedAt.IsZero()
}

// SessionTitle marks up a plain session title for a row of the session
// sidebar or the sessions picker. It underlines the graphemes at the byte
// offsets in matched. While the session shimmers, it dims the title and
// moves a bright patch across it at frame, timed from the run's start so a
// rebuilt row neither restarts nor synchronizes its shimmer. It emits only
// intensity and underline toggles, never a full reset, so the row style
// around it keeps its colours; that style therefore sets neither bold nor
// faint.
func SessionTitle(title string, matched []int, activity session.Activity, frame time.Time) string {
	shimmers := SessionShimmers(activity)
	if !shimmers && len(matched) == 0 {
		return title
	}
	// The trailing patch grows from one to three graphemes, then leaves a
	// short quiet interval before the next pass. Never split combining marks.
	position := -3
	if shimmers {
		elapsed := max(0, frame.Sub(activity.StartedAt))
		position = int(elapsed/sessionShimmerStep) % (uniseg.GraphemeClusterCount(title) + 12)
	}
	var result strings.Builder
	intensity, underlined := titleNormal, false
	characters := uniseg.NewGraphemes(title)
	for index, offset := 0, 0; characters.Next(); index++ {
		want := titleNormal
		switch {
		case shimmers && index >= position-2 && index <= position:
			want = titleBright
		case shimmers:
			want = titleFaint
		}
		if want != intensity {
			result.WriteString(want)
			intensity = want
		}
		if match := slices.Contains(matched, offset); match != underlined {
			if match {
				result.WriteString(titleUnderline)
			} else {
				result.WriteString(titleNoUnderline)
			}
			underlined = match
		}
		result.WriteString(characters.Str())
		offset += len(characters.Str())
	}
	if intensity != titleNormal {
		result.WriteString(titleNormal)
	}
	if underlined {
		result.WriteString(titleNoUnderline)
	}
	return result.String()
}

// sessionItems takes a slice of [session.Session]s and convert them to a slice
// of [ListItem]s.
func sessionItems(t *styles.Styles, currentSessionID string, sessions ...session.Session) []list.FilterableItem {
	items := make([]list.FilterableItem, len(sessions))
	for i, s := range sessions {
		items[i] = &SessionItem{
			pickerRow: newPickerRow(), Session: s, t: t,
			isCurrent:  currentSessionID != "" && s.ID == currentSessionID,
			hasCurrent: currentSessionID != "",
		}
	}
	return items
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
