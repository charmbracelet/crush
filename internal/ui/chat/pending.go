package chat

import (
	"image/color"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/anim"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
)

// PendingAssistantID is the placeholder spinner's id.
const PendingAssistantID = "pending-assistant"

// PendingUserID is the id of the prompt echo shown until the stored user
// message arrives.
const PendingUserID = "pending-user"

// NewPendingUserItem echoes a prompt into the transcript the moment it is
// sent, instead of waiting for the agent to store it and publish it back.
// It is an ordinary user message item over an unsaved message, so the swap
// for the stored one is invisible.
func NewPendingUserItem(sty *styles.Styles, content string, atts []message.Attachment) MessageItem {
	parts := []message.ContentPart{message.TextContent{Text: content}}
	for _, at := range atts {
		parts = append(parts, message.BinaryContent{
			Path:     at.FilePath,
			MIMEType: at.MimeType,
			Data:     at.Content,
		})
	}
	return NewUserMessageItem(sty, &message.Message{
		ID:        PendingUserID,
		Role:      message.User,
		Parts:     parts,
		CreatedAt: time.Now().Unix(),
	}, newAttachmentRenderer(sty))
}

// queuedUserIDPrefix starts the id of a prompt queued behind the running
// turn.
const queuedUserIDPrefix = "queued-user-"

// QueuedUserID returns the id of the queued prompt numbered n.
func QueuedUserID(n uint64) string {
	return queuedUserIDPrefix + strconv.FormatUint(n, 10)
}

// IsQueuedUserID reports whether id belongs to a queued prompt.
func IsQueuedUserID(id string) bool {
	return strings.HasPrefix(id, queuedUserIDPrefix)
}

// QueuedUserItem is a prompt queued behind the running turn. It reads like
// the message it becomes once sent, on a yellow card until it goes out, and
// stays last in the transcript, under the turn's output and spinner. A
// cancel button sits in the card's top right corner.
type QueuedUserItem struct {
	*list.Versioned
	*cachedMessageItem
	*focusableMessageItem

	id     string
	prompt string
	user   *UserMessageItem
	sty    *styles.Styles
	// width is the width the item last rendered at, which places the
	// cancel button.
	width int
	// cancelHovered is set while the pointer is over the cancel button.
	cancelHovered bool
}

var (
	_ MessageItem     = (*QueuedUserItem)(nil)
	_ list.Focusable  = (*QueuedUserItem)(nil)
	_ KeyEventHandler = (*QueuedUserItem)(nil)
)

// queuedCancelWidth is the width of a queued card's cancel button: the
// icon with a cell of padding on each side, all of it clickable.
const queuedCancelWidth = 3

// NewQueuedUserItem creates the item that shows prompt queued, under id.
func NewQueuedUserItem(sty *styles.Styles, id, prompt string) *QueuedUserItem {
	user := NewUserMessageItem(sty, &message.Message{
		ID:    id,
		Role:  message.User,
		Parts: []message.ContentPart{message.TextContent{Text: prompt}},
	}, nil).(*UserMessageItem)
	v := list.NewVersioned()
	return &QueuedUserItem{
		Versioned:            v,
		cachedMessageItem:    &cachedMessageItem{},
		focusableMessageItem: newFocusableMessageItem(v),
		id:                   id,
		prompt:               prompt,
		user:                 user,
		sty:                  sty,
	}
}

// ID implements [MessageItem].
func (q *QueuedUserItem) ID() string { return q.id }

// Prompt returns the queued prompt.
func (q *QueuedUserItem) Prompt() string { return q.prompt }

// RawRender implements [list.RawRenderable].
func (q *QueuedUserItem) RawRender(width int) string { return q.user.RawRender(width) }

// HandleKeyEvent implements [KeyEventHandler]: c and y copy the prompt, as
// on any message.
func (q *QueuedUserItem) HandleKeyEvent(key tea.KeyMsg) (bool, tea.Cmd) {
	return q.user.HandleKeyEvent(key)
}

// Render implements [list.Item]. The card spans the width the message text
// is capped at, with a blank row above and below the prompt; the cancel
// button ends the top one.
func (q *QueuedUserItem) Render(width int) string {
	q.width = width
	var key uint64
	if q.focused {
		key |= 1
	}
	if q.cancelHovered {
		key |= 2
	}
	if cached, ok := q.getCachedPrefixedRender(width, key); ok {
		return cached
	}
	bar := q.sty.Messages.UserQueued
	cancel := q.sty.Messages.QueuedCancel
	if q.focused {
		bar = q.sty.Messages.UserQueuedFocused
		cancel = q.sty.Messages.QueuedCancelFocused
	}
	if q.cancelHovered {
		cancel = q.sty.Messages.QueuedCancelHovered
	}
	card := queuedCardWidth(width)
	var top string
	if gap := card - MessageLeftPaddingTotal - queuedCancelWidth; gap >= 0 {
		top = strings.Repeat(" ", gap) + cancel.Render(" "+styles.RemoveIcon+" ")
	}
	body := top + "\n" + q.RawRender(width) + "\n"
	out := wash(prefixLines(body, bar.Render()), card, q.sty.Messages.UserQueuedBg)
	q.setCachedPrefixedRender(out, width, key)
	return out
}

// CancelAt reports whether x, y within the item, as it last rendered, is on
// its cancel button.
func (q *QueuedUserItem) CancelAt(x, y int) bool {
	card := queuedCardWidth(q.width)
	return y == 0 && card >= MessageLeftPaddingTotal+queuedCancelWidth &&
		x >= card-queuedCancelWidth && x < card
}

// SetCancelHovered lights the cancel button up while the pointer is over
// it, and reports whether that changed.
func (q *QueuedUserItem) SetCancelHovered(hovered bool) bool {
	if q.cancelHovered == hovered {
		return false
	}
	q.cancelHovered = hovered
	q.Bump()
	return true
}

// queuedCardWidth is the width of a queued card in a chat width cells wide:
// as wide as message text gets.
func queuedCardWidth(width int) int {
	return min(width, maxTextWidth+MessageLeftPaddingTotal)
}

// clearCache implements [cacheClearable], for the message rendered inside
// too.
func (q *QueuedUserItem) clearCache() {
	q.cachedMessageItem.clearCache()
	q.user.clearCache()
}

// wash paints bg under every cell of s, width cells wide, that has no
// background of its own, so styled text keeps its colors on the block.
func wash(s string, width int, bg color.Color) string {
	lines := strings.Split(s, "\n")
	buf := uv.NewScreenBuffer(width, len(lines))
	uv.NewStyledString(s).Draw(buf, buf.Bounds())
	for y := range lines {
		line := buf.Line(y)
		for x := range line {
			// A wide character's second column is a placeholder the
			// character's own cell paints.
			if cell := line.At(x); cell.Width > 0 && cell.Style.Bg == nil {
				cell.Style.Bg = bg
			}
		}
		lines[y] = line.Render()
	}
	return strings.Join(lines, "\n")
}

// newTurnAnim builds the working spinner shown while a turn is in flight,
// suffixed with that session's elapsed time. The placeholder and the
// assistant message that replaces it share this so the handover between
// them is invisible.
func newTurnAnim(sty *styles.Styles, id, sessionID string) *anim.Anim {
	return anim.New(anim.Settings{
		ID:          id,
		Size:        15,
		GradColorA:  sty.WorkingGradFromColor,
		GradColorB:  sty.WorkingGradToColor,
		LabelColor:  sty.ThinkingLabelColor,
		CycleColors: true,
		Suffix: func() string {
			return common.Elapsed(sessionID)
		},
		SuffixColor: sty.WorkingTimerColor,
	})
}

// PendingAssistantItem holds the turn spinner between a prompt being sent
// and the assistant message that owns the animation arriving.
type PendingAssistantItem struct {
	*list.Versioned
	sty  *styles.Styles
	anim *anim.Anim
}

var (
	_ MessageItem  = (*PendingAssistantItem)(nil)
	_ Animatable   = (*PendingAssistantItem)(nil)
	_ animRestyler = (*PendingAssistantItem)(nil)
)

// NewPendingAssistantItem creates the placeholder spinner for a turn sent
// in sessionID.
func NewPendingAssistantItem(sty *styles.Styles, sessionID string) *PendingAssistantItem {
	return &PendingAssistantItem{
		Versioned: list.NewVersioned(),
		sty:       sty,
		anim:      newTurnAnim(sty, PendingAssistantID, sessionID),
	}
}

// ID implements MessageItem.
func (p *PendingAssistantItem) ID() string { return PendingAssistantID }

// FilterValue implements list.Item.
func (p *PendingAssistantItem) FilterValue() string { return "" }

// Spinning implements [Animatable].
func (p *PendingAssistantItem) Spinning() bool { return true }

// restyleAnim implements [animRestyler]. It mirrors
// [AssistantMessageItem.restyleAnim], which takes the spinner over.
func (p *PendingAssistantItem) restyleAnim() {
	p.anim.SetColors(
		p.sty.WorkingLabelColor,
		p.sty.WorkingGradFromColor,
		p.sty.WorkingGradToColor,
		p.sty.WorkingTimerColor,
	)
}

// Advance implements [Animatable].
func (p *PendingAssistantItem) Advance() bool {
	if !p.anim.Advance() {
		return false
	}
	// A frame changes the render but not the list cache's content hashes.
	p.Bump()
	return true
}

// RawRender implements list.RawRenderable.
func (p *PendingAssistantItem) RawRender(int) string { return p.anim.Render() }

// Render implements list.Item.
func (p *PendingAssistantItem) Render(width int) string {
	prefix := p.sty.Messages.AssistantBlurred.Render()
	return prefixLines(p.RawRender(width), prefix)
}
