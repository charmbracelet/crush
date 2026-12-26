package backend

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"image/color"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/crush/internal/agent"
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

// mouseGap separates a mouse event from a later one at another cell. Neovim
// takes all that reach it at once to be at the cell of the last one, so a drag
// sent in one request would select nothing.
const mouseGap = 10 * time.Millisecond

// Terminal sizes a viewer may ask for.
const (
	minTerminalCols, maxTerminalCols = 20, 500
	minTerminalRows, maxTerminalRows = 5, 200
)

// hostedTerminal is an interactive session the server runs for a
// workspace's viewers, which are clients that show terminals but cannot run
// them.
type hostedTerminal struct {
	session *shell.InteractiveSession

	mu sync.Mutex
	// req is how the user opened the session, or the agent last asked to
	// show it.
	req     terminal.Request
	version uint64
	// changed is closed and replaced at every change.
	changed chan struct{}
	// dropped is closed once the terminal's chat session is deleted.
	dropped chan struct{}
}

func (t *hostedTerminal) bump() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.version++
	close(t.changed)
	t.changed = make(chan struct{})
}

// show takes a new request of the agent to show the session.
func (t *hostedTerminal) show(req terminal.Request) {
	t.mu.Lock()
	t.req = req
	t.mu.Unlock()
	t.bump()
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
	t.mu.Lock()
	req := t.req
	t.mu.Unlock()
	return proto.Terminal{
		ID:             t.session.ID(),
		SessionID:      req.SessionID,
		ToolCallID:     req.ToolCallID,
		Command:        req.Command,
		WorkingDir:     req.WorkingDir,
		Description:    req.Description,
		Title:          t.session.Title(),
		UserOpened:     t.session.UserChat() != "",
		Private:        t.session.Private(),
		UserControlled: !t.session.AgentDriven(),
		Exited:         t.session.Exited(),
		ExitCode:       t.session.ExitCode(),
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

// trackTerminal follows a session the user opened or the agent asked to show.
// The agent asks again whenever it hands the keyboard over or takes it back;
// the session is then followed already, and only the request is new.
func (ws *Workspace) trackTerminal(req terminal.Request) *hostedTerminal {
	session := req.Session
	ws.terminalsMu.Lock()
	defer ws.terminalsMu.Unlock()
	if t, ok := ws.terminals[session.ID()]; ok {
		t.show(req)
		ws.terminalBroker().Publish(pubsub.UpdatedEvent, t.proto())
		return t
	}
	t := &hostedTerminal{session: session, req: req, changed: make(chan struct{}), dropped: make(chan struct{})}
	if ws.terminals == nil {
		ws.terminals = make(map[string]*hostedTerminal)
	}
	ws.terminals[session.ID()] = t
	// Taken before the terminal is announced, so no handover after it is
	// missed.
	control := session.ControlChanged()
	ws.terminalBroker().Publish(pubsub.CreatedEvent, t.proto())
	go ws.watchTerminal(t, control)
	return t
}

// OpenTerminal opens a terminal of the user in a chat session, as "!!" does in
// the TUI: with their shell, or a command, which is their own and so needs no
// permission.
func (b *Backend) OpenTerminal(ctx context.Context, workspaceID string, req proto.TerminalOpen) (proto.Terminal, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return proto.Terminal{}, err
	}
	if req.SessionID == "" {
		return proto.Terminal{}, agent.ErrSessionMissing
	}
	size := proto.TerminalResize{
		Cols: cmp.Or(req.Cols, shell.DefaultInteractiveCols),
		Rows: cmp.Or(req.Rows, shell.DefaultInteractiveRows),
	}
	if err := checkTerminalSize(size); err != nil {
		return proto.Terminal{}, err
	}
	if err := ws.requireSession(ctx, req.SessionID); err != nil {
		return proto.Terminal{}, err
	}

	// Held until the terminal ends, which teardown sees to: the database is
	// then still open for what the chat keeps.
	done, err := ws.beginRun(b)
	if err != nil {
		return proto.Terminal{}, err
	}
	command := strings.TrimSpace(req.Command)
	session, err := shell.GetInteractiveSessionManager().Start(shell.InteractiveSessionOptions{
		Command:    command,
		WorkingDir: ws.Path,
		// As for a "!" command, see [Backend.RunShellCommand].
		Env:      ws.Cfg.EnvOn(append(os.Environ(), ws.Env...)),
		Cols:     size.Cols,
		Rows:     size.Rows,
		UserChat: req.SessionID,
		Private:  req.Private,
	})
	if err != nil {
		done()
		return proto.Terminal{}, err
	}
	t := ws.trackTerminal(terminal.Request{
		SessionID:  req.SessionID,
		Command:    command,
		WorkingDir: ws.Path,
		Session:    session,
	})
	go b.followUserTerminal(ws, session, done)
	return t.proto(), nil
}

// followUserTerminal waits for the program of a terminal the user opened to
// end, and then keeps in the chat what the TUI would. If the workspace closes
// first, it ends the program. It owns the run registration's done.
func (b *Backend) followUserTerminal(ws *Workspace, session *shell.InteractiveSession, done func()) {
	defer done()
	select {
	case <-session.Done():
	case <-ws.ctx.Done():
		shell.GetInteractiveSessionManager().Remove(session.ID())
		_ = session.Kill()
		_ = session.Close()
		return
	}
	command, ok := session.PersistAs()
	if !ok {
		return
	}
	if err := b.RecordShellCommand(context.WithoutCancel(ws.ctx), ws.ID, session.UserChat(), proto.ShellCommandRecord{
		Command:  command,
		Output:   session.CaptureText(),
		ExitCode: session.ExitCode(),
	}); err != nil {
		slog.Error("Failed to record what a terminal showed", "error", err)
	}
}

// forgetDroppedTerminals stops listing the terminals that ended along with
// their chat session, which takes them out of the session manager: nobody is
// left to read how they ended. Their watchers announce it.
func (ws *Workspace) forgetDroppedTerminals() {
	manager := shell.GetInteractiveSessionManager()
	ws.terminalsMu.Lock()
	defer ws.terminalsMu.Unlock()
	for id, t := range ws.terminals {
		if _, kept := manager.Get(id); !kept {
			delete(ws.terminals, id)
			close(t.dropped)
		}
	}
}

// announceTerminal tells the event streams how a terminal is now. The lock
// keeps the events of a terminal in the order of the states they carry.
func (ws *Workspace) announceTerminal(t *hostedTerminal) {
	ws.terminalsMu.Lock()
	defer ws.terminalsMu.Unlock()
	ws.terminalBroker().Publish(pubsub.UpdatedEvent, t.proto())
}

// watchTerminal bumps the terminal's version at every change, tells the
// event streams when the keyboard changes hands or the program exits, and
// forgets the terminal a while after it ended. There is one for each
// session, as nothing else in a server may read its change signals: two
// readers would each get only some of them.
func (ws *Workspace) watchTerminal(t *hostedTerminal, control <-chan struct{}) {
	session := t.session
	for {
		select {
		case <-session.Dirty():
			t.bump()
		case <-control:
			// The next channel is taken only here, so that a handover that
			// came along with output is not missed, and before the look at
			// who holds the keyboard, so that one right after is not either.
			control = session.ControlChanged()
			t.bump()
			ws.announceTerminal(t)
		case <-session.Done():
			t.bump()
			ws.announceTerminal(t)
			select {
			case <-time.After(cmp.Or(ws.terminalLinger, hostedTerminalLinger)):
			case <-t.dropped:
			case <-ws.ctx.Done():
				return
			}
			ws.terminalsMu.Lock()
			defer ws.terminalsMu.Unlock()
			delete(ws.terminals, session.ID())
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
	rows := t.session.Screen()
	x, y, hidden := t.session.Cursor()
	screen := proto.TerminalScreen{
		Terminal: t.proto(),
		Version:  version,
		Rows:     len(rows),
		Cursor:   proto.TerminalCursor{X: x, Y: y, Hidden: hidden},
		Mouse:    t.session.Mouse(),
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
	session := t.session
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
	cols, rows := session.Size()
	mouse := make([]uv.MouseEvent, 0, len(input.Mouse))
	for _, m := range input.Mouse {
		cell := uv.Mouse{X: min(max(m.X, 0), cols-1), Y: min(max(m.Y, 0), rows-1)}
		for mod, held := range map[uv.KeyMod]bool{uv.ModShift: m.Shift, uv.ModAlt: m.Alt, uv.ModCtrl: m.Ctrl} {
			if held {
				cell.Mod |= mod
			}
		}
		event, err := shell.ParseMouse(m.Action, m.Button, cell)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidTerminal, err)
		}
		mouse = append(mouse, event)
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
	for i, event := range mouse {
		if i > 0 {
			last, next := mouse[i-1].Mouse(), event.Mouse()
			// Of movements in a row, only where the last one ends matters.
			if _, moving := mouse[i-1].(uv.MouseMotionEvent); !moving && (last.X != next.X || last.Y != next.Y) {
				time.Sleep(mouseGap)
			}
		}
		if err := session.SendMouse(event); err != nil {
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
	if err := checkTerminalSize(size); err != nil {
		return err
	}
	t.session.Resize(size.Cols, size.Rows)
	t.bump()
	return nil
}

func checkTerminalSize(size proto.TerminalResize) error {
	if size.Cols < minTerminalCols || size.Cols > maxTerminalCols || size.Rows < minTerminalRows || size.Rows > maxTerminalRows {
		return fmt.Errorf("%w: %dx%d is outside %dx%d to %dx%d", ErrInvalidTerminal,
			size.Cols, size.Rows, minTerminalCols, minTerminalRows, maxTerminalCols, maxTerminalRows)
	}
	return nil
}

// ControlTerminal hands a hosted terminal's keyboard to the agent or the
// user, as the TUI's terminal panel does, or ends its program.
func (b *Backend) ControlTerminal(workspaceID, terminalID string, control proto.TerminalControl) error {
	t, err := b.hostedTerminal(workspaceID, terminalID)
	if err != nil {
		return err
	}
	session := t.session
	switch control.Action {
	case proto.TerminalControlAgent:
		if session.Private() {
			return fmt.Errorf("%w: a private terminal is hidden from the agent", ErrInvalidTerminal)
		}
		session.HandToAgent(session.Chat())
	case proto.TerminalControlUser:
		session.HandToUser()
	case proto.TerminalControlKill:
		return session.Kill()
	default:
		return fmt.Errorf("%w: unknown action %q", ErrInvalidTerminal, control.Action)
	}
	return nil
}
