package backend

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"image/color"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/crush/internal/terminal"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// Errors of the terminals a server hosts for its viewers.
var (
	ErrTerminalNotFound = errors.New("terminal not found")
	// ErrAgentHoldsKeyboard refuses input while the agent drives the
	// terminal; take the keyboard first.
	ErrAgentHoldsKeyboard = errors.New("the agent holds the keyboard of this terminal")
	ErrInvalidTerminal    = errors.New("invalid terminal request")
)

// hostedTerminalLinger is how long a terminal that ended stays listed, so
// its viewers can still read how it ended.
const hostedTerminalLinger = 5 * time.Minute

// maxTerminalWait bounds how long a screen request waits for a change.
const maxTerminalWait = 30 * time.Second

// Terminal sizes a viewer may ask for.
const (
	minTerminalCols, maxTerminalCols = 20, 500
	minTerminalRows, maxTerminalRows = 5, 200
)

// hostedTerminal is an interactive session the server runs for a
// workspace's viewers, which are clients that show terminals but cannot run
// them.
type hostedTerminal struct {
	req terminal.Request

	mu      sync.Mutex
	version uint64
	// changed is closed and replaced at every change.
	changed chan struct{}
}

func (t *hostedTerminal) bump() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.version++
	close(t.changed)
	t.changed = make(chan struct{})
}

func (t *hostedTerminal) state() (uint64, <-chan struct{}) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.version, t.changed
}

// waitChange waits until the version passes after, or wait elapses.
func (t *hostedTerminal) waitChange(ctx context.Context, after uint64, wait time.Duration) error {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		version, changed := t.state()
		if version > after {
			return nil
		}
		select {
		case <-changed:
		case <-timer.C:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (t *hostedTerminal) proto() proto.Terminal {
	session := t.req.Session
	return proto.Terminal{
		ID:             session.ID(),
		SessionID:      t.req.SessionID,
		ToolCallID:     t.req.ToolCallID,
		Command:        t.req.Command,
		WorkingDir:     t.req.WorkingDir,
		Description:    t.req.Description,
		Title:          session.Title(),
		UserControlled: !session.AgentDriven(),
		Exited:         session.Exited(),
		ExitCode:       session.ExitCode(),
	}
}

// terminalBroker returns the broker of the workspace's terminal events,
// creating it on first use.
func (ws *Workspace) terminalBroker() *pubsub.Broker[proto.Terminal] {
	ws.terminalEventsOnce.Do(func() { ws.terminalEvents = pubsub.NewBroker[proto.Terminal]() })
	return ws.terminalEvents
}

// hostTerminals follows the sessions the agent's terminal tool opens in this
// process, which it does for the workspace's viewers, so they can be listed,
// shown and typed into.
func (ws *Workspace) hostTerminals() {
	requests := ws.Terminal.Subscribe(ws.ctx)
	go func() {
		for ev := range requests {
			if ev.Type == pubsub.CreatedEvent && ev.Payload.Session != nil {
				ws.trackTerminal(ev.Payload)
			}
		}
	}()
}

func (ws *Workspace) trackTerminal(req terminal.Request) {
	t := &hostedTerminal{req: req, changed: make(chan struct{})}
	id := req.Session.ID()
	ws.terminalsMu.Lock()
	if ws.terminals == nil {
		ws.terminals = make(map[string]*hostedTerminal)
	}
	ws.terminals[id] = t
	ws.terminalsMu.Unlock()
	ws.terminalBroker().Publish(pubsub.CreatedEvent, t.proto())
	go ws.watchTerminal(t)
}

// watchTerminal bumps the terminal's version at every change, tells the
// event streams when the keyboard changes hands or the program exits, and
// forgets the terminal a while after it ended. Nothing else in a server
// reads the session's change signals.
func (ws *Workspace) watchTerminal(t *hostedTerminal) {
	session := t.req.Session
	for {
		control := session.ControlChanged()
		select {
		case <-session.Dirty():
			t.bump()
		case <-control:
			t.bump()
			ws.terminalBroker().Publish(pubsub.UpdatedEvent, t.proto())
		case <-session.Done():
			t.bump()
			ws.terminalBroker().Publish(pubsub.UpdatedEvent, t.proto())
			select {
			case <-time.After(cmp.Or(ws.terminalLinger, hostedTerminalLinger)):
			case <-ws.ctx.Done():
				return
			}
			ws.terminalsMu.Lock()
			if ws.terminals[session.ID()] == t {
				delete(ws.terminals, session.ID())
			}
			ws.terminalsMu.Unlock()
			ws.terminalBroker().Publish(pubsub.DeletedEvent, t.proto())
			return
		case <-ws.ctx.Done():
			return
		}
	}
}

func (b *Backend) hostedTerminal(workspaceID, terminalID string) (*hostedTerminal, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	ws.terminalsMu.Lock()
	defer ws.terminalsMu.Unlock()
	t, ok := ws.terminals[terminalID]
	if !ok {
		return nil, ErrTerminalNotFound
	}
	return t, nil
}

// ListTerminals returns the terminals the server runs for the workspace's
// viewers, oldest first.
func (b *Backend) ListTerminals(workspaceID string) ([]proto.Terminal, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	ws.terminalsMu.Lock()
	hosted := make([]*hostedTerminal, 0, len(ws.terminals))
	for _, t := range ws.terminals {
		hosted = append(hosted, t)
	}
	ws.terminalsMu.Unlock()
	out := make([]proto.Terminal, 0, len(hosted))
	for _, t := range hosted {
		out = append(out, t.proto())
	}
	// The manager numbers sessions in order, so their IDs sort by age.
	slices.SortFunc(out, func(a, b proto.Terminal) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

// TerminalScreen returns what a hosted terminal shows. With wait set it
// first waits, up to wait, until the terminal changed after version after.
func (b *Backend) TerminalScreen(ctx context.Context, workspaceID, terminalID string, after uint64, wait time.Duration) (proto.TerminalScreen, error) {
	t, err := b.hostedTerminal(workspaceID, terminalID)
	if err != nil {
		return proto.TerminalScreen{}, err
	}
	if wait > 0 {
		if err := t.waitChange(ctx, after, min(wait, maxTerminalWait)); err != nil {
			return proto.TerminalScreen{}, err
		}
	}
	version, _ := t.state()
	session := t.req.Session
	rows := session.Screen()
	x, y, hidden := session.Cursor()
	screen := proto.TerminalScreen{
		Terminal: t.proto(),
		Version:  version,
		Rows:     len(rows),
		Cursor:   proto.TerminalCursor{X: x, Y: y, Hidden: hidden},
		Lines:    make([][]proto.TerminalSpan, len(rows)),
	}
	if len(rows) > 0 {
		screen.Cols = len(rows[0])
	}
	for i, row := range rows {
		screen.Lines[i] = terminalSpans(row)
	}
	return screen, nil
}

// terminalSpans cuts a row into runs of one style, leaving out the blanks
// at its end.
func terminalSpans(row []uv.Cell) []proto.TerminalSpan {
	end := len(row)
	for end > 0 && blankCell(row[end-1]) {
		end--
	}
	spans := []proto.TerminalSpan{}
	var text strings.Builder
	var current proto.TerminalSpan
	flush := func() {
		if text.Len() > 0 {
			current.Text = text.String()
			spans = append(spans, current)
			text.Reset()
		}
	}
	for _, cell := range row[:end] {
		// The cells a wide character covers after its first hold nothing.
		if cell.Width == 0 && cell.Content == "" {
			continue
		}
		style := spanStyle(cell.Style)
		if style != current {
			flush()
			current = style
		}
		if cell.Content == "" {
			text.WriteByte(' ')
		} else {
			text.WriteString(cell.Content)
		}
	}
	flush()
	return spans
}

// blankCell reports whether a cell shows nothing: a space with no
// background or decoration.
func blankCell(cell uv.Cell) bool {
	if cell.Content != "" && cell.Content != " " {
		return false
	}
	style := spanStyle(cell.Style)
	return style.Bg == "" && !style.Reverse && !style.Underline && !style.Strikethrough
}

func spanStyle(style uv.Style) proto.TerminalSpan {
	return proto.TerminalSpan{
		Fg:            terminalColor(style.Fg),
		Bg:            terminalColor(style.Bg),
		Bold:          style.Attrs&uv.AttrBold != 0,
		Faint:         style.Attrs&uv.AttrFaint != 0,
		Italic:        style.Attrs&uv.AttrItalic != 0,
		Underline:     style.Underline != uv.UnderlineNone,
		Reverse:       style.Attrs&uv.AttrReverse != 0,
		Strikethrough: style.Attrs&uv.AttrStrikethrough != 0,
	}
}

// terminalColor writes a palette color as its index, so a client draws the
// ANSI colors from its own theme, and any other as #rrggbb.
func terminalColor(c color.Color) string {
	switch c := c.(type) {
	case nil:
		return ""
	case ansi.BasicColor:
		return strconv.Itoa(int(c))
	case ansi.IndexedColor:
		return strconv.Itoa(int(c))
	default:
		r, g, b, _ := c.RGBA()
		return fmt.Sprintf("#%02x%02x%02x", r>>8, g>>8, b>>8)
	}
}

// TerminalInput types into a hosted terminal whose keyboard the user holds.
func (b *Backend) TerminalInput(workspaceID, terminalID string, input proto.TerminalInput) error {
	t, err := b.hostedTerminal(workspaceID, terminalID)
	if err != nil {
		return err
	}
	session := t.req.Session
	if session.AgentDriven() {
		return ErrAgentHoldsKeyboard
	}
	keys := make([]uv.KeyPressEvent, 0, len(input.Keys))
	for _, name := range input.Keys {
		key, err := shell.ParseKey(name)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidTerminal, err)
		}
		keys = append(keys, key)
	}
	if input.Text != "" {
		if input.Paste {
			err = session.Paste(input.Text)
		} else {
			err = session.Write([]byte(input.Text))
		}
		if err != nil {
			return err
		}
	}
	for _, key := range keys {
		if err := session.SendKey(key); err != nil {
			return err
		}
	}
	return nil
}

// ResizeTerminal sizes a hosted terminal to the viewer showing it.
func (b *Backend) ResizeTerminal(workspaceID, terminalID string, size proto.TerminalResize) error {
	t, err := b.hostedTerminal(workspaceID, terminalID)
	if err != nil {
		return err
	}
	if size.Cols < minTerminalCols || size.Cols > maxTerminalCols || size.Rows < minTerminalRows || size.Rows > maxTerminalRows {
		return fmt.Errorf("%w: %dx%d is outside %dx%d to %dx%d", ErrInvalidTerminal,
			size.Cols, size.Rows, minTerminalCols, minTerminalRows, maxTerminalCols, maxTerminalRows)
	}
	t.req.Session.Resize(size.Cols, size.Rows)
	t.bump()
	return nil
}

// ControlTerminal hands a hosted terminal's keyboard to the agent or the
// user, as the TUI's terminal panel does, or ends its program.
func (b *Backend) ControlTerminal(workspaceID, terminalID string, control proto.TerminalControl) error {
	t, err := b.hostedTerminal(workspaceID, terminalID)
	if err != nil {
		return err
	}
	session := t.req.Session
	switch control.Action {
	case proto.TerminalControlAgent:
		session.HandToAgent(session.Owner())
	case proto.TerminalControlUser:
		session.HandToUser()
	case proto.TerminalControlKill:
		return session.Kill()
	default:
		return fmt.Errorf("%w: unknown action %q", ErrInvalidTerminal, control.Action)
	}
	return nil
}
