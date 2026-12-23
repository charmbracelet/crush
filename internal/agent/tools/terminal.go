package tools

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/crush/internal/terminal"
	uv "github.com/charmbracelet/ultraviolet"
	"mvdan.cc/sh/v3/syntax"
)

const (
	TerminalToolName = "terminal"

	// TerminalMaxReadWait bounds how long a read may block waiting for a
	// session to exit.
	TerminalMaxReadWait = 5 * time.Minute

	// TerminalStartWait bounds how long a waiting start blocks before
	// handing control back to the agent while the user keeps working. The
	// agent resumes waiting with a follow-up read.
	TerminalStartWait = TerminalMaxReadWait

	// terminalKillWait bounds how long a kill waits for the process to be
	// reaped so the final screen can be captured.
	terminalKillWait = 5 * time.Second
)

//go:embed terminal.md
var terminalDescription string

// Terminal actions.
const (
	terminalActionStart    = "start"
	terminalActionRead     = "read"
	terminalActionWrite    = "write"
	terminalActionPaste    = "paste"
	terminalActionKill     = "kill"
	terminalActionHandover = "handover"
	terminalActionTake     = "take"
)

type TerminalParams struct {
	Action string `json:"action" description:"start, read, write, paste, kill, handover, or take"`

	// start
	Command     string `json:"command,omitempty" description:"Command to run (start)"`
	WorkingDir  string `json:"working_dir,omitempty" description:"Working directory (start, defaults to the project)"`
	Description string `json:"description,omitempty" description:"start: what the command does; handover: what the user should do. Under ~30 chars"`
	Wait        *bool  `json:"wait,omitempty" description:"Block while the user holds the keyboard (start, handover; default true). false: return at once"`

	// write
	Text     string   `json:"text,omitempty" description:"Literal text to send (write, paste)"`
	Keys     []string `json:"keys,omitempty" description:"Named keys to send after text (write)"`
	SettleMs int      `json:"settle_ms,omitempty" description:"Redraw wait before returning the screen (write, paste; default 250)"`

	// read
	IncludeScrollback bool   `json:"include_scrollback,omitempty" description:"Include lines scrolled off screen (read)"`
	WaitSeconds       int    `json:"wait_seconds,omitempty" description:"Block until exit, keyboard handoff, or this many seconds (read)"`
	WaitFor           string `json:"wait_for,omitempty" description:"Return once this exact text is on screen (read; wait_seconds defaults to 30)"`

	// write (mouse)
	Mouse *TerminalMouse `json:"mouse,omitempty" description:"Mouse event (write)"`

	// read, write, paste, kill, handover, take
	SessionID string `json:"session_id,omitempty" description:"Session ID (defaults to the most recent)"`
}

// TerminalMouse is a mouse event to send to a session. Coordinates are
// 1-based, matching the cursor position a read reports.
type TerminalMouse struct {
	Action string `json:"action" description:"click, release, wheel, or motion"`
	Button string `json:"button,omitempty" description:"left, middle, right, wheelup, or wheeldown (optional for motion)"`
	X      int    `json:"x" description:"Column, 1-based"`
	Y      int    `json:"y" description:"Row, 1-based"`
}

type TerminalPermissionsParams struct {
	Description string `json:"description"`
	Command     string `json:"command"`
	WorkingDir  string `json:"working_dir"`
}

// TerminalResponseMetadata describes the session an action affected.
type TerminalResponseMetadata struct {
	Action     string `json:"action"`
	SessionID  string `json:"session_id"`
	Command    string `json:"command,omitempty"`
	WorkingDir string `json:"working_dir,omitempty"`
	Exited     bool   `json:"exited,omitempty"`
	ExitCode   int    `json:"exit_code,omitempty"`
	// UserControlled reports that the user holds the keyboard, so the
	// agent must take it before typing.
	UserControlled bool `json:"user_controlled,omitempty"`
}

// terminalOpInspect describes a session the agent wants to type into or
// take, so the permission prompt can name what runs there. It is not a
// tool action.
const terminalOpInspect = "inspect"

const terminalUnavailableMessage = "the terminal tool is unavailable in this environment: no terminal is attached. Run the command with bash instead, or ask the user to run it themselves"

func NewTerminalTool(permissions permission.Service, terminals terminal.Service, workingDir, spillDir string, perms *config.Permissions) fantasy.AgentTool {
	blocked := resolveBlockedCommands(perms)
	navApproved := csync.NewMap[string, struct{}]()
	pendingLines := csync.NewMap[string, typedLine]()
	pendingMu := &sync.Mutex{}
	return fantasy.NewAgentTool(
		TerminalToolName,
		terminalDescription,
		func(ctx context.Context, params TerminalParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			tool := terminalTool{
				permissions:  permissions,
				terminals:    terminals,
				workingDir:   workingDir,
				spillDir:     spillDir,
				call:         call,
				navApproved:  navApproved,
				pendingLines: pendingLines,
				pendingMu:    pendingMu,
			}
			switch params.Action {
			case terminalActionStart:
				return tool.start(ctx, params, blocked)
			case terminalActionRead, terminalActionKill, terminalActionHandover:
				// Handing the keyboard to the user only takes power away
				// from the agent, so it needs no permission.
				info, err := tool.run(ctx, params.Action, params)
				return tool.response(ctx, info, err)
			case terminalActionWrite, terminalActionPaste:
				return tool.input(ctx, params, blocked)
			case terminalActionTake:
				return tool.take(ctx, params)
			default:
				return fantasy.NewTextErrorResponse(fmt.Sprintf(
					"unknown action %q; expected one of: %s",
					params.Action, strings.Join([]string{
						terminalActionStart, terminalActionRead, terminalActionWrite, terminalActionPaste,
						terminalActionKill, terminalActionHandover, terminalActionTake,
					}, ", "),
				)), nil
			}
		},
	)
}

// terminalTool is the agent's half of the terminal tool: it validates a
// call and asks for permission, then has the process that owns the PTYs
// run it (see [ExecTerminal]). That is this process for a local TUI, or
// the client's when the agent runs on a server.
type terminalTool struct {
	permissions permission.Service
	terminals   terminal.Service
	workingDir  string
	spillDir    string
	call        fantasy.ToolCall
	// navApproved holds the terminals, per chat, where the user approved
	// a navigation-only write; later ones there go through unasked.
	navApproved *csync.Map[string, struct{}]
	// pendingLines holds, per terminal session, the line the session's
	// shell is still reading, so the deny-list sees a command split across
	// several writes whole (see [terminalTool.checkTypedInput]).
	pendingLines *csync.Map[string, typedLine]
	// pendingMu makes reading, checking, and updating a session's line one
	// step, so parallel tool calls cannot each check their text against the
	// same stale line.
	pendingMu *sync.Mutex
}

// blockFuncs returns the deny-list for blocked, or none in sysadmin mode,
// which refuses nothing, as the bash tool does.
func (t terminalTool) blockFuncs(blocked []string) []shell.BlockFunc {
	if t.permissions.PermissionMode() == permission.PermissionModeSysadmin {
		return nil
	}
	return blockFuncs(blocked)
}

// start checks and approves a command, then spawns it in the embedded
// terminal.
func (t terminalTool) start(ctx context.Context, params TerminalParams, blocked []string) (fantasy.ToolResponse, error) {
	if params.Command == "" {
		return fantasy.NewTextErrorResponse("missing command"), nil
	}

	// The interactive session spawns a real shell, so the deny-list that
	// normally runs inside the interpreter never sees this command; check
	// it here instead.
	if err := shell.CheckBlocked(params.Command, t.blockFuncs(blocked)); err != nil {
		return fantasy.NewTextErrorResponse(fmt.Sprintf(
			"%v. This command is blocked for safety; run a non-interactive alternative instead",
			err,
		)), nil
	}

	execWorkingDir := cmp.Or(params.WorkingDir, t.workingDir)

	sessionID := GetSessionFromContext(ctx)
	if sessionID == "" {
		return fantasy.ToolResponse{}, fmt.Errorf("session ID is required for starting a terminal session")
	}

	p, err := t.permissions.Request(
		ctx,
		permission.CreatePermissionRequest{
			SessionID:   sessionID,
			Path:        execWorkingDir,
			ToolCallID:  t.call.ID,
			ToolName:    TerminalToolName,
			Action:      "execute",
			Description: fmt.Sprintf("Run in an interactive terminal: %s", params.Command),
			Params: TerminalPermissionsParams{
				Description: params.Description,
				Command:     params.Command,
				WorkingDir:  execWorkingDir,
			},
			// Path is only the directory, and an interactive program can
			// do anything once running, so a session grant covers this
			// exact command alone.
			GrantKey: params.Command,
		},
	)
	if err != nil {
		return fantasy.ToolResponse{}, err
	}
	if !p {
		return NewPermissionDeniedResponse(), nil
	}

	info, err := t.run(ctx, terminalActionStart, params)
	return t.response(ctx, info, err)
}

// input asks the user before the agent types or pastes into a running
// session: whatever runs there (a shell, a REPL) executes the input with
// no further checks.
func (t terminalTool) input(ctx context.Context, params TerminalParams, blocked []string) (fantasy.ToolResponse, error) {
	// A shell running in the session executes typed lines with no
	// deny-list of its own, so check them here, before any prompt: yolo
	// mode would approve them without asking.
	if err := checkTypedLines(params.Text, t.blockFuncs(blocked)); err != nil {
		return fantasy.NewTextErrorResponse(fmt.Sprintf(
			"%v. This command is blocked for safety; nothing was sent",
			err,
		)), nil
	}

	info, err := t.run(ctx, terminalOpInspect, params)
	if err != nil || info.IsError {
		return t.response(ctx, info, err)
	}
	var session TerminalResponseMetadata
	if err := json.Unmarshal([]byte(info.Metadata), &session); err != nil {
		return fantasy.ToolResponse{}, fmt.Errorf("could not decode terminal session: %w", err)
	}

	verb, done := "Type into", "sent"
	if params.Action == terminalActionPaste {
		verb, done = "Paste into", "pasted"
	}
	if session.Exited {
		return fantasy.NewTextErrorResponse(fmt.Sprintf(
			"session %s has already exited; nothing was %s", session.SessionID, done,
		)), nil
	}

	// The check above sees only this write's text in isolation. Reassemble
	// it with the line the session's shell is already holding, so a command
	// sent a fragment at a time is checked whole before anything is sent.
	if err := t.checkTypedInput(GetSessionFromContext(ctx)+"\x00"+session.SessionID, params, t.blockFuncs(blocked)); err != nil {
		return fantasy.NewTextErrorResponse(fmt.Sprintf(
			"%v. This command is blocked for safety; nothing was sent",
			err,
		)), nil
	}

	input := params.Text
	if params.Action == terminalActionPaste {
		if params.Text == "" {
			return fantasy.NewTextErrorResponse("nothing to paste: provide text"), nil
		}
	} else {
		if params.Text == "" && len(params.Keys) == 0 && params.Mouse == nil {
			return fantasy.NewTextErrorResponse("nothing to send: provide text, keys, or mouse"), nil
		}
		if len(params.Keys) > 0 {
			input += fmt.Sprintf(" [keys: %s]", strings.Join(params.Keys, ", "))
		}
		if params.Mouse != nil {
			input += fmt.Sprintf(" [mouse %s %s at %d,%d]", params.Mouse.Action, params.Mouse.Button, params.Mouse.X, params.Mouse.Y)
		}
	}

	navKey := GetSessionFromContext(ctx) + "\x00" + session.SessionID + "\x00" + session.Command
	navigating := params.Action == terminalActionWrite && navigationOnly(params)
	if navigating {
		if _, ok := t.navApproved.Get(navKey); ok {
			params.SessionID = session.SessionID
			info, err := t.run(ctx, params.Action, params)
			return t.response(ctx, info, err)
		}
	}

	description := fmt.Sprintf("%s the interactive terminal running %s: %q", verb, commandLabel(session.Command), input)
	if navigating {
		description += " (approving lets later arrow keys, Tab, Esc, and scrolling in this terminal through without asking)"
	}
	granted, err := t.permissions.Request(ctx, permission.CreatePermissionRequest{
		SessionID:   GetSessionFromContext(ctx),
		Path:        session.WorkingDir,
		ToolCallID:  t.call.ID,
		ToolName:    TerminalToolName,
		Action:      terminalActionWrite,
		Description: description,
		Params: TerminalPermissionsParams{
			Description: verb + " the running terminal",
			Command:     input,
			WorkingDir:  session.WorkingDir,
		},
		// Whatever runs in the terminal executes the input, so a session
		// grant covers only this exact input into this program.
		GrantKey: verb + "\x00" + session.Command + "\x00" + input,
	})
	if err != nil {
		return fantasy.ToolResponse{}, err
	}
	if !granted {
		return NewPermissionDeniedResponse(), nil
	}
	if navigating {
		t.navApproved.Set(navKey, struct{}{})
	}

	// Act on the session that was approved, not whichever is newest now.
	params.SessionID = session.SessionID
	info, err = t.run(ctx, params.Action, params)
	return t.response(ctx, info, err)
}

// navigationKeys move around a program without entering anything. Enter,
// typed text, and control keys are left out: they can run things.
var navigationKeys = map[string]bool{
	"up": true, "down": true, "left": true, "right": true,
	"home": true, "end": true, "pageup": true, "pagedown": true,
	"tab": true, "shift+tab": true, "esc": true,
}

// navigationOnly reports whether a write only moves around: navigation
// keys and mouse scrolling, with no text.
func navigationOnly(params TerminalParams) bool {
	if params.Text != "" || (len(params.Keys) == 0 && params.Mouse == nil) {
		return false
	}
	for _, k := range params.Keys {
		if !navigationKeys[strings.ToLower(strings.TrimSpace(k))] {
			return false
		}
	}
	return params.Mouse == nil || params.Mouse.Action == "wheel"
}

// checkTypedLines runs the deny-list over each line of text that parses
// as a shell command. Lines that do not parse are input for something
// other than a shell (a REPL, an editor) and pass.
//
// It sees one write's text in isolation; [terminalTool.checkTypedInput]
// reassembles it with the line the session's shell is already holding, so
// a command split across several writes is checked whole.
func checkTypedLines(text string, funcs []shell.BlockFunc) error {
	for line := range strings.FieldsFuncSeq(text, func(r rune) bool { return r == '\r' || r == '\n' }) {
		if _, err := syntax.NewParser().Parse(strings.NewReader(line), ""); err != nil {
			continue
		}
		if err := shell.CheckBlocked(line, funcs); err != nil {
			return err
		}
	}
	return nil
}

// maxPendingLine bounds how much unassembled input is tracked per session.
// A terminal's own line buffer is far shorter (4 KiB), so this only keeps a
// runaway write stream from growing the tracked line without end. The head
// is kept, since the command name the deny-list matches sits there.
const maxPendingLine = 64 * 1024

// typedLine is the state of the line a session's shell is reading: the text
// accumulated since the last Enter, and whether an escape sequence split
// across writes is still waiting for the bytes that finish it.
type typedLine struct {
	line string
	esc  escapeState
}

// escapeState tracks how far through an escape sequence in the typed text
// the line model has read.
type escapeState uint8

const (
	// escNone: no escape sequence is in progress.
	escNone escapeState = iota
	// escStart: an escape byte was read; the next rune classifies it.
	escStart
	// escCSI: ESC [ was read; bytes are dropped until the final byte
	// (0x40-0x7e) of the control sequence.
	escCSI
	// escOSC: ESC ] was read; bytes are dropped until BEL or ST ends the
	// operating system command.
	escOSC
)

// checkTypedInput runs the deny-list over what a write or paste will add
// to the line the session's shell is still reading. Without that line, a
// blocked command could be sent a fragment at a time ("cu", then
// "rl example.com\r") and never appear whole in any single checked write.
//
// The tracked line holds what the shell will read once the input arrives:
// a blocked write leaves it untouched, and one that is later denied or
// fails to send leaves it ahead of the real line — which only ever checks
// more, never less.
func (t terminalTool) checkTypedInput(key string, params TerminalParams, funcs []shell.BlockFunc) error {
	t.pendingMu.Lock()
	defer t.pendingMu.Unlock()

	pending, _ := t.pendingLines.Get(key)
	submitted, next := lineEdits(pending, params.Text)
	for _, name := range params.Keys {
		edited, sent := applyTypedKey(next, name)
		if sent != "" {
			submitted = append(submitted, sent)
		}
		next = edited
	}
	// The line left pending is checked too: a write without an Enter still
	// runs as soon as the next one supplies it.
	for _, line := range append(submitted, next.line) {
		if line == "" {
			continue
		}
		if _, err := syntax.NewParser().Parse(strings.NewReader(line), ""); err != nil {
			continue
		}
		if err := shell.CheckBlocked(line, funcs); err != nil {
			return err
		}
	}
	if r := []rune(next.line); len(r) > maxPendingLine {
		next.line = string(r[:maxPendingLine])
	}
	t.pendingLines.Set(key, next)
	return nil
}

// lineEdits applies the bytes of text to the line a shell is reading and
// returns the lines the text submits (on Enter, or an end-of-file that
// hands the line over) and the line it leaves pending. The controls the
// common line editors apply are modeled: backspace erases, ctrl-c and
// ctrl-u discard the line, ctrl-w kills the last word.
//
// Other control bytes are dropped from the model. Escape sequences never
// enter the line a shell reads: a program with its own line editor
// (readline, zle) consumes them to move the cursor, and one without leaves
// their bytes on the line as garbage that matches no deny-list entry.
// Dropping them models the first and over-approximates the second, so both
// stay on the blocking side. Tab stays as whitespace.
//
// ponytail: tab completion can expand the line into text no byte-level
// model sees, and the user's own typing while they hold the keyboard is
// not tracked at all; the deny-list is a guardrail, not a sandbox.
func lineEdits(line typedLine, text string) (submitted []string, next typedLine) {
	buf := []rune(line.line)
	for _, r := range text {
		if line.esc != escNone {
			switch line.esc {
			case escStart:
				switch {
				case r == '[':
					line.esc = escCSI
				case r == ']':
					line.esc = escOSC
				case r >= 0x20 && r <= 0x2f: // intermediate bytes, one final follows
					line.esc = escCSI
				default: // a two-byte escape: both are dropped
					line.esc = escNone
				}
			case escCSI:
				if r >= 0x40 && r <= 0x7e { // final byte of the control sequence
					line.esc = escNone
				}
			case escOSC:
				if r == 0x07 { // BEL ends the command
					line.esc = escNone
				} else if r == 0x1b { // ST starts with an escape, dropped above
					line.esc = escStart
				}
			}
			continue
		}
		switch r {
		case '\r', '\n', 0x04: // Enter, and an end-of-file on a non-empty line
			submitted = append(submitted, string(buf))
			buf = buf[:0]
		case 0x7f, '\b':
			if n := len(buf); n > 0 {
				buf = buf[:n-1]
			}
		case 0x03, 0x15: // ctrl-c, ctrl-u: discard the line
			buf = buf[:0]
		case 0x17: // ctrl-w: kill the last word
			buf = killWord(buf)
		case 0x1b:
			line.esc = escStart
		default:
			if r < 0x20 && r != '\t' {
				continue
			}
			buf = append(buf, r)
		}
	}
	return submitted, typedLine{line: string(buf), esc: line.esc}
}

// killWord drops the last word of line and the whitespace before it, like
// ctrl-w in the common shells.
func killWord(line []rune) []rune {
	n := len(line)
	for n > 0 && unicode.IsSpace(line[n-1]) {
		n--
	}
	for n > 0 && !unicode.IsSpace(line[n-1]) {
		n--
	}
	return line[:n]
}

// applyTypedKey folds one named key into the line a shell is reading and
// returns the line as it now stands and, when the key submits it, the line
// as it was submitted. Enter submits, backspace erases, ctrl-c and ctrl-u
// discard, ctrl-w kills the last word. Other ctrl keys encode control
// bytes rather than text, and keys whose effect depends on the cursor or
// on the program reading the line (arrows, tab, delete) cannot remove text
// from it, so they leave the tracked line alone — which, like dropping
// escape bytes in [lineEdits], only errs toward blocking.
func applyTypedKey(line typedLine, name string) (next typedLine, submitted string) {
	switch key := strings.ToLower(strings.TrimSpace(name)); key {
	case "enter", "return":
		return typedLine{line: "", esc: line.esc}, line.line
	case "esc", "escape":
		return typedLine{line: line.line, esc: escStart}, ""
	case "backspace":
		if r := []rune(line.line); len(r) > 0 {
			return typedLine{line: string(r[:len(r)-1]), esc: line.esc}, ""
		}
		return line, ""
	case "ctrl+c", "ctrl+u":
		return typedLine{line: "", esc: line.esc}, ""
	case "ctrl+w":
		return typedLine{line: string(killWord([]rune(line.line))), esc: line.esc}, ""
	case "space":
		return typedLine{line: line.line + " ", esc: line.esc}, ""
	default:
		// A single printable character for a name ("a", "!"), with no ctrl
		// modifier — ctrl keys encode control bytes instead of text — is
		// text: the emulator sends the character itself. Anything else
		// moves a cursor or reaches the program, so the line stands.
		parts := strings.Split(key, "+")
		for _, part := range parts[:len(parts)-1] {
			if part == "ctrl" || part == "control" {
				return line, ""
			}
		}
		if r := []rune(parts[len(parts)-1]); len(r) == 1 && r[0] >= 0x20 && r[0] != 0x7f {
			return typedLine{line: line.line + string(r[0]), esc: line.esc}, ""
		}
		return line, ""
	}
}

// take asks for the keyboard of a terminal the user holds: one they opened
// themselves, or one the agent handed them. Moving control to the agent is
// the user's call, so it goes through a permission prompt.
func (t terminalTool) take(ctx context.Context, params TerminalParams) (fantasy.ToolResponse, error) {
	info, err := t.run(ctx, terminalOpInspect, params)
	if err != nil || info.IsError {
		return t.response(ctx, info, err)
	}
	var session TerminalResponseMetadata
	if err := json.Unmarshal([]byte(info.Metadata), &session); err != nil {
		return fantasy.ToolResponse{}, fmt.Errorf("could not decode terminal session: %w", err)
	}
	if session.Exited {
		return fantasy.NewTextErrorResponse(fmt.Sprintf(
			"session %s has already exited; there is nothing to take", session.SessionID,
		)), nil
	}
	if !session.UserControlled {
		return fantasy.NewTextResponse(fmt.Sprintf(
			"You already hold the keyboard of terminal session %s.", session.SessionID,
		)), nil
	}

	granted, err := t.permissions.Request(ctx, permission.CreatePermissionRequest{
		SessionID:   GetSessionFromContext(ctx),
		Path:        session.WorkingDir,
		ToolCallID:  t.call.ID,
		ToolName:    TerminalToolName,
		Action:      terminalActionTake,
		Description: fmt.Sprintf("Take over the interactive terminal running %s", commandLabel(session.Command)),
		Params: TerminalPermissionsParams{
			Description: "Hand your terminal to the agent",
			Command:     session.Command,
			WorkingDir:  session.WorkingDir,
		},
	})
	if err != nil {
		return fantasy.ToolResponse{}, err
	}
	if !granted {
		return NewPermissionDeniedResponse(), nil
	}

	params.SessionID = session.SessionID
	info, err = t.run(ctx, terminalActionTake, params)
	return t.response(ctx, info, err)
}

// commandLabel names a session's command for a prompt; an empty command is
// a bare shell.
func commandLabel(command string) string {
	if command == "" {
		return "an interactive shell"
	}
	return strconv.Quote(command)
}

// run executes op on the process that owns the terminals: a client, when
// the service forwards calls, or this one.
func (t terminalTool) run(ctx context.Context, op string, params TerminalParams) (terminal.Result, error) {
	raw, err := json.Marshal(params)
	if err != nil {
		return terminal.Result{}, err
	}
	call := terminal.Call{
		SessionID:  GetSessionFromContext(ctx),
		ToolCallID: t.call.ID,
		Op:         op,
		Params:     raw,
	}

	// A forwarded call that is never answered (its event or its answer got
	// lost) must not stall the agent for good: on the client, every
	// operation ends within its own budget.
	execCtx, cancel := context.WithTimeout(ctx, terminalCallBudget(op, params))
	defer cancel()
	result, remote, err := t.terminals.Exec(execCtx, call)
	switch {
	case !remote:
		return ExecTerminal(ctx, t.terminals, t.workingDir, call)
	case err == nil:
		return result, nil
	case ctx.Err() != nil:
		return terminal.Result{}, ctx.Err()
	case errors.Is(err, context.DeadlineExceeded):
		return terminalError(fmt.Sprintf(
			"the user's terminal did not answer the %s call in time; the user's Crush may have disconnected. Check the session with read before retrying",
			op,
		)), nil
	case errors.Is(err, terminal.ErrUnavailable):
		return terminalError(terminalUnavailableMessage), nil
	default:
		return terminalError(fmt.Sprintf("terminal %s failed: %v", op, err)), nil
	}
}

// terminalCallSlack is how long past its own budget a forwarded call may
// take to be answered. It is a var so tests can shorten it.
var terminalCallSlack = 30 * time.Second

// terminalCallBudget bounds how long op can take where the terminals live:
// the waits of a start, handover, or read, plus slack for everything else.
func terminalCallBudget(op string, params TerminalParams) time.Duration {
	switch op {
	case terminalActionStart, terminalActionHandover:
		if terminalStartWaits(params) {
			return terminalStartWaitBudget + terminalCallSlack
		}
	case terminalActionRead:
		return readWait(params) + terminalCallSlack
	}
	return terminalCallSlack
}

// readWait is how long a read may block, capped before it is multiplied so
// a huge wait_seconds cannot overflow into no wait at all.
func readWait(params TerminalParams) time.Duration {
	if params.WaitFor != "" && params.WaitSeconds <= 0 {
		return terminalWaitForDefault
	}
	limit := int(TerminalMaxReadWait / time.Second)
	return time.Duration(min(max(params.WaitSeconds, 0), limit)) * time.Second
}

// terminalWaitForDefault bounds a wait_for read that sets no wait_seconds.
const terminalWaitForDefault = 30 * time.Second

// terminalWaitForPoll is how often a wait_for read checks the screen.
//
// ponytail: polls; the PTY's change signal has a single consumer (the UI).
// Broadcast it if polling ever shows up in a profile.
const terminalWaitForPoll = 50 * time.Millisecond

// waitForText blocks until text is on the screen, the session exits, the
// keyboard changes hands, or wait elapses. It reports whether text showed.
func waitForText(ctx context.Context, session *shell.InteractiveSession, text string, wait time.Duration) (bool, error) {
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(terminalWaitForPoll)
	defer tick.Stop()
	changed := session.ControlChanged()
	for {
		if strings.Contains(session.ScreenText(), text) {
			return true, nil
		}
		select {
		case <-session.Done():
			return strings.Contains(session.ScreenText(), text), nil
		case <-changed:
			return strings.Contains(session.ScreenText(), text), nil
		case <-deadline.C:
			return false, nil
		case <-ctx.Done():
			return false, ctx.Err()
		case <-tick.C:
		}
	}
}

// response turns a terminal result into the tool's response. Oversized
// output spills here, on the agent's machine, where the agent can read
// the spilled file back.
func (t terminalTool) response(ctx context.Context, result terminal.Result, err error) (fantasy.ToolResponse, error) {
	if err != nil {
		return fantasy.ToolResponse{}, err
	}
	if result.IsError {
		return fantasy.NewTextErrorResponse(result.Content), nil
	}
	resp := fantasy.NewTextResponse(TruncateOutput(ctx, result.Content, t.spillDir))
	resp.Metadata = result.Metadata
	return resp, nil
}

// ExecTerminal runs a terminal call against this process's interactive
// sessions. It is the half of the terminal tool that runs where the PTYs
// live, after the agent's half validated the call and got permission.
// workingDir is the default directory for new sessions, and terminals
// shows them to the TUI of this process.
func ExecTerminal(ctx context.Context, terminals terminal.Service, workingDir string, call terminal.Call) (terminal.Result, error) {
	var params TerminalParams
	if err := json.Unmarshal(call.Params, &params); err != nil {
		return terminalError(fmt.Sprintf("invalid terminal parameters: %v", err)), nil
	}

	host := terminalHost{
		terminals:  terminals,
		workingDir: workingDir,
		chat:       call.SessionID,
		toolCallID: call.ToolCallID,
	}
	switch call.Op {
	case terminalOpInspect:
		return host.inspect(params)
	case terminalActionStart:
		return host.start(ctx, params)
	case terminalActionRead:
		return host.read(ctx, params)
	case terminalActionWrite:
		return host.write(ctx, params)
	case terminalActionPaste:
		return host.paste(ctx, params)
	case terminalActionKill:
		return host.kill(ctx, params)
	case terminalActionHandover:
		return host.handover(ctx, params)
	case terminalActionTake:
		return host.take(ctx, params)
	default:
		return terminalError(fmt.Sprintf("unknown terminal operation %q", call.Op)), nil
	}
}

// terminalHost runs terminal calls for one chat session against the
// interactive sessions of this process.
type terminalHost struct {
	terminals  terminal.Service
	workingDir string
	chat       string
	toolCallID string
}

func terminalError(content string) terminal.Result {
	return terminal.Result{Content: content, IsError: true}
}

func terminalResult(content string, metadata TerminalResponseMetadata) terminal.Result {
	raw, err := json.Marshal(metadata)
	if err != nil {
		return terminal.Result{Content: content}
	}
	return terminal.Result{Content: content, Metadata: string(raw)}
}

// inspect describes a session the agent wants to type into, which needs
// the keyboard, or to take, which needs the user to hold it.
func (h terminalHost) inspect(params TerminalParams) (terminal.Result, error) {
	session, err := resolveInteractiveSession(h.chat, params.SessionID, params.Action != terminalActionTake)
	if err != nil {
		return terminalError(err.Error()), nil
	}
	return terminalResult("", TerminalResponseMetadata{
		Action:         terminalOpInspect,
		SessionID:      session.ID(),
		Command:        session.Command(),
		WorkingDir:     session.WorkingDir(),
		Exited:         session.Exited(),
		ExitCode:       session.ExitCode(),
		UserControlled: !agentControls(session, h.chat),
	}), nil
}

// agentControls reports whether the agent of chat holds the keyboard.
func agentControls(session *shell.InteractiveSession, chat string) bool {
	return session.Owner() == chat && session.AgentDriven()
}

// keyboardHolder tells the agent who may type into the session.
func keyboardHolder(session *shell.InteractiveSession, chat string) string {
	if agentControls(session, chat) {
		return "You hold the keyboard."
	}
	return "The user holds the keyboard; ask for it with take before typing."
}

// start spawns a command in the embedded terminal and shows it to the
// user.
func (h terminalHost) start(ctx context.Context, params TerminalParams) (terminal.Result, error) {
	if h.terminals == nil || !h.terminals.Available() {
		return terminalError(terminalUnavailableMessage), nil
	}

	execWorkingDir := cmp.Or(params.WorkingDir, h.workingDir)

	manager := shell.GetInteractiveSessionManager()
	session, err := manager.Start(shell.InteractiveSessionOptions{
		Command:    params.Command,
		WorkingDir: execWorkingDir,
		Cols:       shell.DefaultInteractiveCols,
		Rows:       shell.DefaultInteractiveRows,
		Owner:      h.chat,
		// A waiting start puts the user at the keyboard.
		AgentDriven: !terminalStartWaits(params),
	})
	if err != nil {
		if errors.Is(err, shell.ErrInteractiveActive) {
			if active, ok := manager.Active(); ok && active.Private() {
				return terminalError("the user has a private terminal open, and only one can run at a time. You cannot see or end it; ask the user to close it, or use the bash tool instead"), nil
			}
			if active, ok := manager.Active(); ok && active.Owner() != "" && active.Owner() != h.chat {
				return terminalError("a terminal from another chat is already running, and only one can run at a time. You cannot see or end it; ask the user to close it from /terminals, or use the bash tool instead"), nil
			}
			return terminalError(fmt.Sprintf(
				"%v. If you hold its keyboard, drive it with read/write or end it with kill first; if the user holds it, wait for them (read with wait_seconds) or ask for the keyboard with take",
				err,
			)), nil
		}
		return terminalError(fmt.Sprintf("could not start terminal session: %v", err)), nil
	}

	if _, err := h.terminals.Show(ctx, terminal.Request{
		SessionID:   h.chat,
		ToolCallID:  h.toolCallID,
		Command:     params.Command,
		WorkingDir:  execWorkingDir,
		Description: params.Description,
		AgentDriven: !terminalStartWaits(params),
		Session:     session,
	}); err != nil {
		// Nobody can display it; do not leave a stray process behind.
		_ = session.Kill()
		_ = session.Close()
		manager.Remove(session.ID())
		return terminalError(fmt.Sprintf("could not open terminal: %v", err)), nil
	}

	metadata := TerminalResponseMetadata{
		Action:    terminalActionStart,
		SessionID: session.ID(),
		Command:   params.Command,
	}

	// By default a start waits for the user: the agent pauses here until
	// the user finishes their work in the terminal.
	if terminalStartWaits(params) {
		return terminalWaitForUser(ctx, session, h.chat, metadata)
	}

	output := fmt.Sprintf(
		"Terminal session %s started with command: %s\n\n"+
			"The terminal is open on the user's screen in read-only mode: they can watch but not type into it.\n\n"+
			"Next steps: read to see the current screen (set wait_seconds to block until it exits instead of polling), "+
			"write to send keystrokes (for example %q to answer a prompt), handover when the user must type (a password, a choice only they can make), "+
			"and kill to end the session.\n\n"+
			"The session keeps running until the command exits or it is killed.",
		session.ID(), params.Command, "y\\r",
	)

	return terminalResult(output, metadata), nil
}

// terminalStartWaits reports whether a start call should block until the
// user finishes in the terminal. Waiting is the default: the agent should
// pause whenever a human is the one working in the session.
func terminalStartWaits(params TerminalParams) bool {
	return params.Wait == nil || *params.Wait
}

// terminalStartWaitBudget is the cut-off for a waiting start or handover.
// It is a var so tests can shorten it.
var terminalStartWaitBudget = TerminalStartWait

// terminalWaitForUser pauses the agent while the user works in the
// terminal. The call returns once the command exits, the user hands the
// keyboard to the agent or closes the terminal (which kills the session),
// the wait budget elapses, or the run is canceled.
func terminalWaitForUser(
	ctx context.Context,
	session *shell.InteractiveSession,
	chat string,
	metadata TerminalResponseMetadata,
) (terminal.Result, error) {
	if err := awaitUser(ctx, session, chat, terminalStartWaitBudget); err != nil {
		return terminal.Result{}, err
	}

	metadata.Exited = session.Exited()
	metadata.ExitCode = session.ExitCode()

	var output string
	switch {
	case session.Exited():
		transcript := session.CaptureText()
		if transcript == "" {
			transcript = BashNoOutput
		}
		output = fmt.Sprintf(
			"Terminal session %s finished (command: %s, exit code %d).\n\n<transcript>\n%s\n</transcript>",
			session.ID(), session.Command(), session.ExitCode(), transcript,
		)
	case agentControls(session, chat):
		output = fmt.Sprintf(
			"The user handed you the keyboard of terminal session %s (command: %s): drive it with write or paste, hand it back with handover, or end it with kill.\n\n"+
				"<screen>\n%s\n</screen>\n\n%s",
			session.ID(), session.Command(), screenText(session), sessionGeometry(session),
		)
	default:
		// The wait budget elapsed with the user still working. Hand control
		// back with the current screen so the agent can decide to keep
		// waiting (read wait_seconds) or ask for the keyboard (take).
		metadata.UserControlled = true
		output = fmt.Sprintf(
			"Terminal session %s (command: %s) is still running after %s; the user may still be working in it.\n\n"+
				"Keep waiting with read (wait_seconds), or ask the user for the keyboard with take. The session ends when the command exits or it is killed.\n\n"+
				"<screen>\n%s\n</screen>",
			session.ID(), session.Command(), terminalStartWaitBudget, screenText(session),
		)
	}

	return terminalResult(output, metadata), nil
}

// awaitUser blocks while the user holds the keyboard of a running
// session: until the command exits, the user hands the keyboard to the
// agent of chat, wait elapses, or ctx ends.
func awaitUser(ctx context.Context, session *shell.InteractiveSession, chat string, wait time.Duration) error {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		// Take the channel before checking, so a handover in between is
		// not missed.
		changed := session.ControlChanged()
		if session.Exited() || agentControls(session, chat) {
			return nil
		}
		select {
		case <-session.Done():
			return nil
		case <-changed:
		case <-timer.C:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// screenText returns the visible screen, or a placeholder when it is
// blank.
func screenText(session *shell.InteractiveSession) string {
	if screen := session.ScreenText(); screen != "" {
		return screen
	}
	return BashNoOutput
}

// handover gives the user the keyboard of a session the agent drives, and
// by default waits for them to finish.
func (h terminalHost) handover(ctx context.Context, params TerminalParams) (terminal.Result, error) {
	if h.terminals == nil || !h.terminals.Available() {
		return terminalError(terminalUnavailableMessage), nil
	}
	session, err := resolveInteractiveSession(h.chat, params.SessionID, true)
	if err != nil {
		return terminalError(err.Error()), nil
	}
	if session.Exited() {
		return terminalError(fmt.Sprintf("session %s has already exited; there is nothing to hand over", session.ID())), nil
	}

	session.HandToUser()
	if _, err := h.terminals.Show(ctx, terminal.Request{
		SessionID:   h.chat,
		ToolCallID:  h.toolCallID,
		Command:     session.Command(),
		WorkingDir:  session.WorkingDir(),
		Description: params.Description,
		Session:     session,
	}); err != nil {
		session.HandToAgent(h.chat)
		return terminalError(fmt.Sprintf("could not hand the terminal over: %v", err)), nil
	}

	metadata := TerminalResponseMetadata{
		Action:    terminalActionHandover,
		SessionID: session.ID(),
		Command:   session.Command(),
	}
	if terminalStartWaits(params) {
		return terminalWaitForUser(ctx, session, h.chat, metadata)
	}

	metadata.UserControlled = true
	return terminalResult(fmt.Sprintf(
		"The user now holds the keyboard of terminal session %s; you cannot type into it until they hand it back or you take it with take. "+
			"Read it to follow along: wait_seconds blocks until the keyboard changes hands or the command exits.",
		session.ID(),
	), metadata), nil
}

// take gives the agent the keyboard of a session the user holds, once
// the user allowed it.
func (h terminalHost) take(ctx context.Context, params TerminalParams) (terminal.Result, error) {
	session, err := resolveInteractiveSession(h.chat, params.SessionID, false)
	if err != nil {
		return terminalError(err.Error()), nil
	}
	if session.Exited() {
		return terminalError(fmt.Sprintf("session %s has already exited; there is nothing to take", session.ID())), nil
	}

	session.HandToAgent(h.chat)
	if h.terminals != nil {
		// Turn the panel read-only. Without a UI there is nothing to
		// update.
		_, _ = h.terminals.Show(ctx, terminal.Request{
			SessionID:   h.chat,
			ToolCallID:  h.toolCallID,
			Command:     session.Command(),
			WorkingDir:  session.WorkingDir(),
			AgentDriven: true,
			Session:     session,
		})
	}

	return terminalResult(fmt.Sprintf(
		"You now hold the keyboard of terminal session %s; the user watches a read-only view. Drive it with write or paste, hand it back with handover, or end it with kill.\n\n"+
			"<screen>\n%s\n</screen>\n\n%s",
		session.ID(), screenText(session), sessionGeometry(session),
	), TerminalResponseMetadata{
		Action:    terminalActionTake,
		SessionID: session.ID(),
		Command:   session.Command(),
	}), nil
}

// read returns the session's current screen, optionally waiting for it to
// exit.
func (h terminalHost) read(ctx context.Context, params TerminalParams) (terminal.Result, error) {
	session, err := resolveInteractiveSession(h.chat, params.SessionID, false)
	if err != nil {
		return terminalError(err.Error()), nil
	}

	var waitNote string
	if params.WaitFor != "" {
		found, err := waitForText(ctx, session, params.WaitFor, readWait(params))
		if err != nil {
			return terminal.Result{}, err
		}
		if found {
			waitNote = fmt.Sprintf("%q is on the screen.", params.WaitFor)
		} else {
			waitNote = fmt.Sprintf("%q did not show up on the screen.", params.WaitFor)
		}
	} else if wait := readWait(params); wait > 0 && !session.Exited() {
		changed := session.ControlChanged()
		select {
		case <-session.Done():
		case <-changed:
		case <-time.After(wait):
		case <-ctx.Done():
			return terminal.Result{}, ctx.Err()
		}
	}

	var parts []string
	if params.IncludeScrollback {
		if scrollback := session.ScrollbackText(); scrollback != "" {
			parts = append(parts, "<scrollback>\n"+scrollback+"\n</scrollback>")
		}
	}

	screen := session.ScreenText()
	if screen == "" {
		screen = BashNoOutput
	}
	parts = append(parts, "<screen>\n"+screen+"\n</screen>")
	status := fmt.Sprintf("Session %s: %s.", session.ID(), sessionStatus(session))
	if !session.Exited() {
		status += " " + keyboardHolder(session, h.chat)
	}
	if waitNote != "" {
		status = waitNote + " " + status
	}
	parts = append(parts, status)
	parts = append(parts, sessionGeometry(session))

	return terminalResult(strings.Join(parts, "\n\n"), TerminalResponseMetadata{
		Action:         terminalActionRead,
		SessionID:      session.ID(),
		Command:        session.Command(),
		Exited:         session.Exited(),
		ExitCode:       session.ExitCode(),
		UserControlled: !session.Exited() && !agentControls(session, h.chat),
	}), nil
}

// sessionStatus describes whether the session still runs.
func sessionStatus(session *shell.InteractiveSession) string {
	if !session.Exited() {
		return "running"
	}
	if exitCode := session.ExitCode(); exitCode != 0 {
		return fmt.Sprintf("exited (exit code %d)", exitCode)
	}
	return "exited"
}

// sessionGeometry reports the session's state an agent needs between
// keystrokes: its logical size (which can be larger than the panel the
// user watches), the cursor position (even when hidden, since apps still
// move it while drawing), the working directory the child last reported,
// and whether a full-screen TUI is drawing.
func sessionGeometry(session *shell.InteractiveSession) string {
	cols, rows := session.Size()
	geom := fmt.Sprintf("Screen is %d columns by %d rows", cols, rows)
	if x, y, hidden := session.Cursor(); x >= 0 {
		cursor := fmt.Sprintf("Cursor at row %d, column %d", y+1, x+1)
		if hidden {
			cursor += " (the program hid its cursor)"
		}
		geom += ". " + cursor
	}
	if dir := session.WorkingDir(); dir != "" {
		geom += ". Working dir: " + dir
	}
	if session.InAltScreen() {
		geom += ". The program is drawing a full-screen TUI (alternate screen)"
	}
	if bell := session.LastBell(); !bell.IsZero() && time.Since(bell) < 10*time.Second {
		geom += ". The program rang the terminal bell just now"
	}
	return geom
}

// defaultTerminalWriteSettle is how long a write waits for the session to
// redraw before the screen is reported.
const defaultTerminalWriteSettle = 250 * time.Millisecond

// write sends text and keystrokes to the session and, after letting it
// redraw, returns the updated screen.
func (h terminalHost) write(ctx context.Context, params TerminalParams) (terminal.Result, error) {
	session, err := resolveInteractiveSession(h.chat, params.SessionID, true)
	if err != nil {
		return terminalError(err.Error()), nil
	}
	if session.Exited() {
		return terminalError(fmt.Sprintf("session %s has already exited; nothing was sent", session.ID())), nil
	}

	if params.Text != "" {
		if err := session.Write([]byte(params.Text)); err != nil {
			return terminalError(fmt.Sprintf("could not write to session %s: %v", session.ID(), err)), nil
		}
	}
	for _, name := range params.Keys {
		key, err := shell.ParseKey(name)
		if err != nil {
			return terminalError(err.Error()), nil
		}
		if err := session.SendKey(key); err != nil {
			return terminalError(err.Error()), nil
		}
	}
	if params.Mouse != nil {
		event, err := terminalMouseEvent(*params.Mouse)
		if err != nil {
			return terminalError(err.Error()), nil
		}
		if err := session.SendMouse(event); err != nil {
			return terminalError(err.Error()), nil
		}
	}

	sent := fmt.Sprintf("Sent %d bytes and %d keystrokes to terminal session %s",
		len(params.Text), len(params.Keys), session.ID())
	return terminalWriteResult(ctx, session, terminalActionWrite, sent, params)
}

// paste sends text as a paste: when the child enabled bracketed paste mode
// the text is wrapped in paste markers, so multi-line pastes are inserted
// into an editor or command line instead of executed line by line.
func (h terminalHost) paste(ctx context.Context, params TerminalParams) (terminal.Result, error) {
	session, err := resolveInteractiveSession(h.chat, params.SessionID, true)
	if err != nil {
		return terminalError(err.Error()), nil
	}
	if session.Exited() {
		return terminalError(fmt.Sprintf("session %s has already exited; nothing was pasted", session.ID())), nil
	}

	if err := session.Paste(params.Text); err != nil {
		return terminalError(fmt.Sprintf("could not paste to session %s: %v", session.ID(), err)), nil
	}
	return terminalWriteResult(ctx, session, terminalActionPaste, fmt.Sprintf("Pasted %d characters into terminal session %s", len(params.Text), session.ID()), params)
}

// terminalWriteResult waits for the session to redraw and reports the
// resulting screen.
func terminalWriteResult(ctx context.Context, session *shell.InteractiveSession, action, sent string, params TerminalParams) (terminal.Result, error) {
	// Let the session redraw before reporting the screen.
	settle := defaultTerminalWriteSettle
	if params.SettleMs > 0 {
		settle = min(time.Duration(params.SettleMs)*time.Millisecond, 10*time.Second)
	}
	select {
	case <-time.After(settle):
	case <-ctx.Done():
		return terminal.Result{}, ctx.Err()
	}

	screen := session.ScreenText()
	if screen == "" {
		screen = BashNoOutput
	}

	response := fmt.Sprintf(
		"%s. Session: %s.\n\n<screen>\n%s\n</screen>\n\n%s",
		sent, sessionStatus(session), screen, sessionGeometry(session),
	)
	return terminalResult(response, TerminalResponseMetadata{
		Action:    action,
		SessionID: session.ID(),
		Command:   session.Command(),
		Exited:    session.Exited(),
		ExitCode:  session.ExitCode(),
	}), nil
}

// kill ends the session and returns its final transcript.
func (h terminalHost) kill(ctx context.Context, params TerminalParams) (terminal.Result, error) {
	session, err := resolveInteractiveSession(h.chat, params.SessionID, true)
	if err != nil {
		return terminalError(err.Error()), nil
	}

	wasRunning := !session.Exited()
	killErr := session.Kill()
	if wasRunning {
		select {
		case <-session.Done():
		case <-time.After(terminalKillWait):
		case <-ctx.Done():
			return terminal.Result{}, ctx.Err()
		}
	}

	output := session.CaptureText()
	if output == "" {
		output = BashNoOutput
	}

	status := "The session had already exited."
	if wasRunning {
		status = "Session terminated."
		if killErr != nil {
			status = fmt.Sprintf("Session terminated (kill reported: %v).", killErr)
		}
	}

	exitCode := session.ExitCode()
	if exitCode != 0 {
		status += fmt.Sprintf(" Exit code %d.", exitCode)
	}

	result := fmt.Sprintf("%s\n\n<transcript>\n%s\n</transcript>", status, output)
	return terminalResult(result, TerminalResponseMetadata{
		Action:    terminalActionKill,
		SessionID: session.ID(),
		Command:   session.Command(),
		Exited:    true,
		ExitCode:  exitCode,
	}), nil
}

// resolveInteractiveSession finds the session named by id, or the running
// session (or most recent) when id is empty. Sessions another chat started
// are invisible. With mustControl, the agent must hold the keyboard: the
// user's own terminals and the ones handed to them are readable, but the
// agent may only type into or kill them after taking the keyboard.
func resolveInteractiveSession(chat, id string, mustControl bool) (*shell.InteractiveSession, error) {
	manager := shell.GetInteractiveSessionManager()
	visible := func(s *shell.InteractiveSession) bool {
		return !s.Private() && (s.Owner() == "" || s.Owner() == chat)
	}

	var session *shell.InteractiveSession
	if id == "" {
		for _, sid := range manager.List() {
			s, ok := manager.Get(sid)
			if !ok || !visible(s) {
				continue
			}
			// Prefer a running session, then the newest one.
			if session == nil || (!s.Exited() && session.Exited()) ||
				(s.Exited() == session.Exited() && s.ID() > session.ID()) {
				session = s
			}
		}
		if session == nil {
			return nil, fmt.Errorf("no terminal session is running")
		}
	} else {
		s, ok := manager.Get(id)
		if !ok || !visible(s) {
			return nil, fmt.Errorf("terminal session not found: %s", id)
		}
		session = s
	}

	// The keyboard of a finished session no longer matters.
	if mustControl && !session.Exited() && !agentControls(session, chat) {
		if session.Owner() == "" {
			return nil, fmt.Errorf(
				"terminal session %s belongs to the user; you can read it, but to type into it or kill it, ask for the keyboard with action take",
				session.ID(),
			)
		}
		return nil, fmt.Errorf(
			"the user holds the keyboard of terminal session %s; wait for them to hand it back (read with wait_seconds) or ask for it with action take",
			session.ID(),
		)
	}
	return session, nil
}

// terminalMouseEvent converts a tool mouse event into an emulator event.
// Input coordinates are 1-based; the emulator (and the SGR encoding) use
// 0-based positions.
func terminalMouseEvent(in TerminalMouse) (uv.MouseEvent, error) {
	button, err := terminalMouseButton(in.Button)
	if err != nil {
		return nil, err
	}

	mouse := uv.Mouse{
		X:      max(in.X-1, 0),
		Y:      max(in.Y-1, 0),
		Button: button,
	}

	switch strings.ToLower(in.Action) {
	case "click":
		if button == uv.MouseNone {
			return nil, errors.New("mouse button is required for a click")
		}
		return uv.MouseClickEvent(mouse), nil
	case "release":
		if button == uv.MouseNone {
			return nil, errors.New("mouse button is required for a release")
		}
		return uv.MouseReleaseEvent(mouse), nil
	case "wheel":
		if button != uv.MouseWheelUp && button != uv.MouseWheelDown &&
			button != uv.MouseWheelLeft && button != uv.MouseWheelRight {
			return nil, fmt.Errorf("wheel needs a wheel button (wheelup or wheeldown), got %q", in.Button)
		}
		return uv.MouseWheelEvent(mouse), nil
	case "motion":
		return uv.MouseMotionEvent(mouse), nil
	case "":
		return nil, errors.New("mouse action is required (click, release, wheel, or motion)")
	default:
		return nil, fmt.Errorf("unknown mouse action %q", in.Action)
	}
}

// terminalMouseButton maps a button name onto an emulator button.
func terminalMouseButton(name string) (uv.MouseButton, error) {
	switch strings.ToLower(name) {
	case "":
		return uv.MouseNone, nil
	case "left":
		return uv.MouseLeft, nil
	case "middle":
		return uv.MouseMiddle, nil
	case "right":
		return uv.MouseRight, nil
	case "wheelup", "wheel-up", "scrollup":
		return uv.MouseWheelUp, nil
	case "wheeldown", "wheel-down", "scrolldown":
		return uv.MouseWheelDown, nil
	case "wheelleft":
		return uv.MouseWheelLeft, nil
	case "wheelright":
		return uv.MouseWheelRight, nil
	default:
		return uv.MouseNone, fmt.Errorf("unknown mouse button %q", name)
	}
}
