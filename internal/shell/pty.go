package shell

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"image/color"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"charm.land/cvt"
	"github.com/charmbracelet/crush/internal/env"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/xpty"
	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/syntax"
)

// Interactive terminal defaults.
const (
	// DefaultInteractiveScrollback is the number of scrolled-off lines kept
	// for the final transcript handed back to the caller.
	DefaultInteractiveScrollback = 2000
	// MinInteractiveCols and MinInteractiveRows clamp the emulated terminal
	// so a tiny window still yields a usable screen.
	MinInteractiveCols = 20
	MinInteractiveRows = 5
	// DefaultInteractiveCols and DefaultInteractiveRows size a session
	// spawned before the UI has attached; the dialog resizes it to the
	// real window on the first frame.
	DefaultInteractiveCols = 80
	DefaultInteractiveRows = 24
	// interactiveReadBufferSize is the per-read buffer for PTY output.
	interactiveReadBufferSize = 32 * 1024
)

// interactiveEnvVars make a PTY-backed command behave like it is running in
// a real terminal: programs that honor FORCE_COLOR/CLICOLOR_FORCE emit color
// even when they only check those variables, and TERM describes what the
// embedded emulator actually implements.
var interactiveEnvVars = []string{
	"TERM=xterm-256color",
	"COLORTERM=truecolor",
	"CLICOLOR_FORCE=1",
	"FORCE_COLOR=1",
}

// InteractiveSessionOptions configures a new [InteractiveSession].
type InteractiveSessionOptions struct {
	// Command is the shell source to run. An empty command starts an
	// interactive shell instead.
	Command string
	// WorkingDir is the directory the session starts in.
	WorkingDir string
	// Env is the full environment. nil inherits the Crush process
	// environment (minus herdr pane ownership variables).
	Env []string
	// BlockFuncs is an optional deny-list applied to the parsed command
	// before the session is spawned. nil disables blocking entirely.
	BlockFuncs []BlockFunc
	// Cols and Rows size the PTY and its emulator.
	Cols, Rows int
	// ScrollbackSize overrides [DefaultInteractiveScrollback].
	ScrollbackSize int
	// Owner is the chat session that started the session through the
	// agent. Empty means the user started it.
	Owner string
	// UserChat is the chat session the user started the session in, where
	// one process runs those of many projects: agents of other chats then
	// cannot see it. Empty lets the agent of every chat see it.
	UserChat string
	// AgentDriven gives the keyboard to the agent of Owner from the start.
	// Otherwise the user holds it.
	AgentDriven bool
	// Private hides a terminal the user started from the agent: it can
	// neither read nor take the session.
	Private bool
}

// InteractiveSession runs a command attached to a real PTY while mirroring
// its output into an in-process terminal emulator. Callers render the
// emulator, forward input through its input pipe, and read [CaptureText]
// once the session ends.
//
// This intentionally bypasses the mvdan interpreter used by [Shell] and
// [Run]: those run with piped stdio and a detached session (see
// [isolateProcess]), which is exactly what makes prompts and full-screen
// TUIs impossible. Here the child is a session leader with the PTY slave as
// its controlling terminal.
type InteractiveSession struct {
	emu     *cvt.SafeEmulator
	pty     xpty.Pty
	cmd     *exec.Cmd
	command string

	// controlMu guards who controls the session. owner is the chat session
	// whose agent may drive it, empty for a terminal the user started and
	// never handed over; agentDriven reports whether the agent or the user
	// holds the keyboard now. controlChanged is closed and replaced at
	// every handover.
	controlMu      sync.Mutex
	owner          string
	agentDriven    bool
	controlChanged chan struct{}

	userChat string
	private  bool

	// id is assigned by the manager; empty for sessions that never
	// registered.
	id string

	// registeredAt and completedAt (Unix minutes) drive retention.
	registeredAt int64
	completedAt  atomic.Int64

	// input is the emulator's input pipe. Everything the emulator encodes
	// (keys, mouse, paste) is read from it and written to the PTY. Closing
	// it ends the forwarding goroutine.
	input io.Closer

	// inputCh serializes input into a single writer goroutine so callers
	// never block on a wedged child: enqueueing stops with an error once
	// the queue is full instead of blocking on a PTY write forever.
	inputCh   chan func()
	inputStop chan struct{}

	// toChild holds all that the emulator has for the child and that writer
	// has not taken yet, and writing is set while it writes.
	toChild chan []byte
	writing atomic.Bool

	dirty    chan struct{}
	done     chan struct{}
	readDone chan struct{}

	// emuMu serializes mutations of the emulator with text extraction.
	// [cvt.SafeEmulator] locks its rendering and write paths, but not
	// String/Scrollback, so the session guards those itself.
	emuMu sync.RWMutex
	// compacted is set once the session has ended and holds its older lines
	// as text in scrolledOff. Guarded by emuMu.
	compacted   bool
	scrolledOff string

	mu      sync.Mutex
	exitErr error
	closed  bool

	titleMu sync.Mutex
	title   string
	cwdMu   sync.Mutex
	cwd     string
	focusMu sync.Mutex
	focused bool

	// altScreen tracks whether the child switched to the alternate screen
	// (a full-screen TUI is running).
	altScreen atomic.Bool

	// mouse has a bit for each of [mouseModes] that the child has set.
	mouse atomic.Uint32

	// lastBell is when the child last rang the terminal bell, zero never.
	lastBell atomic.Int64

	// paletteMu guards the theme palette and per-session palette overrides
	// (OSC 4), which OSC 104 uses to restore defaults.
	paletteMu sync.Mutex
	palette   [16]color.Color
	paletteOK bool
	overrides map[int]color.Color

	// cancel tears the child down with the session. It is released once the
	// process is reaped or killed.
	cancel context.CancelFunc
}

// ErrCommandBlocked is returned when a block function rejects the command
// before an interactive session is spawned.
var ErrCommandBlocked = fmt.Errorf("command blocked")

// CheckBlocked parses command and applies blockFuncs to the argv of every
// simple command it contains, recursing into the bodies of shell
// interpreters ("sh -c ...", "bash -lc ...", "eval ...") and the commands
// run by wrappers ("env curl", "nohup curl"): without that, a denied
// command could simply be wrapped. It exists because interactive sessions
// spawn a real shell, so the deny-list that normally runs inside the mvdan
// exec middleware never sees these commands.
//
// The check fails closed: a command that cannot be parsed, a command name
// that only resolves at runtime ("$x", "c$(echo)url"), and a shell reading
// its script from a pipe or redirect are all blocked, since none of them
// can be matched against the deny-list before they run.
func CheckBlocked(command string, blockFuncs []BlockFunc) error {
	if len(blockFuncs) == 0 {
		return nil
	}
	return checkScript(command, blockFuncs, 0)
}

// checkBlockDepth bounds how deep the checker recurses into nested shell
// bodies and wrappers; anything nested deeper is blocked.
const checkBlockDepth = 8

// dynamicArg stands in for a word that only resolves at runtime. It cannot
// appear in a parsed shell literal, so it never matches a deny-list entry.
const dynamicArg = "\x00"

// argWrappers run their arguments as a command, so every suffix of their
// argv is checked as a command of its own.
//
// ponytail: fixed list; programs with their own exec flags (find -exec,
// git -c) are not unwrapped.
var argWrappers = map[string]bool{
	"builtin": true, "caffeinate": true, "command": true, "doas": true,
	"env": true, "exec": true, "nice": true, "nohup": true, "setsid": true,
	"stdbuf": true, "sudo": true, "time": true, "timeout": true,
	"watch": true, "xargs": true,
}

// shellNames are interpreters whose script can be passed with -c or read
// from stdin.
var shellNames = map[string]bool{
	"sh": true, "bash": true, "dash": true, "zsh": true, "ksh": true,
	"ash": true, "fish": true,
}

func blockedErr(reason string) error {
	return fmt.Errorf("%w: %s", ErrCommandBlocked, reason)
}

// checkScript parses a script and walks its commands.
func checkScript(command string, blockFuncs []BlockFunc, depth int) error {
	if depth > checkBlockDepth {
		return blockedErr("command is nested too deeply to check")
	}

	file, err := syntax.NewParser().Parse(strings.NewReader(command), "")
	if err != nil {
		return blockedErr(fmt.Sprintf("could not parse the command to check it (%v)", err))
	}

	var blockErr error
	syntax.Walk(file, func(node syntax.Node) bool {
		// Returning false only skips this node's children, so keep the
		// first error from being overwritten by a later sibling.
		if blockErr != nil {
			return false
		}
		switch n := node.(type) {
		case *syntax.BinaryCmd:
			if (n.Op == syntax.Pipe || n.Op == syntax.PipeAll) && readsScriptFromStdin(n.Y) {
				blockErr = blockedErr("piping a script into a shell")
			}
		case *syntax.Stmt:
			if hasInputRedirect(n) && readsScriptFromStdin(n) {
				blockErr = blockedErr("redirecting a script into a shell")
			}
		case *syntax.CallExpr:
			blockErr = checkCall(n, blockFuncs, depth)
		}
		return blockErr == nil
	})
	return blockErr
}

// checkCall checks one simple command as the shell will run it, with quotes,
// escapes and braces resolved. Its name must be literal; other words that
// expand at runtime become [dynamicArg].
func checkCall(call *syntax.CallExpr, blockFuncs []BlockFunc, depth int) error {
	if len(call.Args) == 0 {
		return nil
	}
	var args []string
	for i, word := range call.Args {
		values, ok := wordValues(word)
		if !ok || i == 0 && (len(values) == 0 || strings.ContainsAny(values[0], "*?[")) {
			values = []string{dynamicArg}
		}
		args = append(args, values...)
	}
	return checkArgs(args, blockFuncs, depth)
}

// checkArgs applies the deny-list to an argv, then to whatever it runs: a
// shell body or a wrapped command.
func checkArgs(args []string, blockFuncs []BlockFunc, depth int) error {
	if depth > checkBlockDepth {
		return blockedErr("command is nested too deeply to check")
	}
	if args[0] == dynamicArg {
		return blockedErr("the command name must be literal, not expanded at runtime")
	}

	base := filepath.Base(args[0])
	named := append([]string{base}, args[1:]...)
	for _, block := range blockFuncs {
		if block(args) || block(named) {
			return blockedErr(args[0])
		}
	}

	if body, ok := shellBody(args); ok {
		if strings.Contains(body, dynamicArg) {
			return blockedErr(base + " runs a script that is expanded at runtime")
		}
		if err := checkScript(body, blockFuncs, depth+1); err != nil {
			return err
		}
	}

	if argWrappers[base] {
		for i := 1; i < len(args); i++ {
			if err := checkArgs(args[i:], blockFuncs, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkShellBody applies blockFuncs to the script a shell interpreter runs,
// looking through wrappers, so `sh -c 'curl x'` is refused like `curl x`.
// The script is judged by [CheckCommand], the rules the static check uses,
// so the two agree and approving a command waives it in both. It is a no-op
// for any other command.
func checkShellBody(args []string, blockFuncs []BlockFunc) error {
	if len(blockFuncs) == 0 {
		return nil
	}
	inner, _, _ := ResolveArgv(args)
	if len(inner) == 0 {
		return nil
	}
	body, ok := shellBody(inner)
	if !ok {
		return nil
	}
	if c := CheckCommand(body, blockFuncs); c.Matched {
		return blockedErr(c.Reason)
	}
	return nil
}

// shellBody extracts a script body from a shell interpreter or eval
// invocation, so the deny-list can recurse into it.
func shellBody(args []string) (string, bool) {
	base := filepath.Base(args[0])
	if base == "eval" {
		return strings.Join(args[1:], " "), len(args) > 1
	}
	if !shellNames[base] {
		return "", false
	}

	// The script is the argument right after a flag that asks the shell to
	// read it from the command line: -c, and combined forms like -lc or
	// -ec. A "--" between the flag and the script is skipped.
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if len(arg) < 2 || arg[0] != '-' || strings.HasPrefix(arg, "--") {
			continue
		}
		if !strings.Contains(arg[1:], "c") {
			continue
		}
		next := i + 1
		if next < len(args) && args[next] == "--" {
			next++
		}
		if next < len(args) {
			return args[next], true
		}
		return "", false
	}
	return "", false
}

// readsScriptFromStdin reports whether stmt runs a shell that takes its
// script from stdin: no -c body and no script file argument.
func readsScriptFromStdin(stmt *syntax.Stmt) bool {
	call, ok := stmt.Cmd.(*syntax.CallExpr)
	if !ok || len(call.Args) == 0 {
		return false
	}
	var args []string
	for _, word := range call.Args {
		values, ok := wordValues(word)
		if !ok {
			return false
		}
		args = append(args, values...)
	}
	if len(args) == 0 || !shellNames[filepath.Base(args[0])] {
		return false
	}
	return !slices.ContainsFunc(args[1:], func(arg string) bool {
		return !strings.HasPrefix(arg, "-") || strings.Contains(arg, "c")
	})
}

// hasInputRedirect reports whether stmt feeds its stdin from a file or a
// here-document.
func hasInputRedirect(stmt *syntax.Stmt) bool {
	for _, redir := range stmt.Redirs {
		switch redir.Op {
		case syntax.RdrIn, syntax.Hdoc, syntax.DashHdoc, syntax.WordHdoc:
			return true
		}
	}
	return false
}

// wordValues returns the arguments a word becomes, or false when any of it is
// only known at runtime. Glob patterns are left as written.
func wordValues(word *syntax.Word) ([]string, bool) {
	if isDynamicWord(word) {
		return nil, false
	}
	values, err := expand.Fields(&expand.Config{Env: expand.FuncEnviron(func(string) string { return "" })}, word)
	return values, err == nil
}

// NewInteractiveSession spawns command on a new PTY with a terminal
// emulator attached. The returned session is already running.
func NewInteractiveSession(opts InteractiveSessionOptions) (*InteractiveSession, error) {
	if opts.WorkingDir == "" {
		return nil, fmt.Errorf("interactive session: working directory is required")
	}
	if err := CheckBlocked(opts.Command, opts.BlockFuncs); err != nil {
		return nil, err
	}

	cols := max(opts.Cols, MinInteractiveCols)
	rows := max(opts.Rows, MinInteractiveRows)

	emulator := cvt.NewSafeEmulator(cols, rows)
	emulator.SetScrollbackSize(cmpOr(opts.ScrollbackSize, DefaultInteractiveScrollback))

	pty, err := xpty.NewPty(cols, rows)
	if err != nil {
		return nil, fmt.Errorf("interactive session: could not allocate pty: %w", err)
	}

	// The emulator's input pipe is an io.PipeWriter, which the interface
	// only exposes as an io.Writer. It is the handle that unblocks the
	// input forwarding goroutine, so keep a closable reference.
	input, _ := emulator.InputPipe().(io.Closer)

	startTime := time.Now().Unix() / 60

	session := &InteractiveSession{
		emu:            emulator,
		pty:            pty,
		input:          input,
		command:        opts.Command,
		owner:          opts.Owner,
		agentDriven:    opts.AgentDriven,
		userChat:       opts.UserChat,
		private:        opts.Private,
		controlChanged: make(chan struct{}),
		dirty:          make(chan struct{}, 1),
		done:           make(chan struct{}),
		readDone:       make(chan struct{}),
		inputCh:        make(chan func(), interactiveInputQueueSize),
		inputStop:      make(chan struct{}),
		toChild:        make(chan []byte, 1),
		registeredAt:   startTime,
		overrides:      make(map[int]color.Color),
	}

	emulator.SetCallbacks(cvt.Callbacks{
		Title:            session.setTitle,
		WorkingDirectory: session.setWorkingDir,
		AltScreen:        session.setAltScreen,
		Bell:             session.ringBell,
		EnableMode:       func(mode ansi.Mode) { session.setMode(mode, true) },
		DisableMode:      func(mode ansi.Mode) { session.setMode(mode, false) },
	})
	registerOscHandlers(session)
	refuseImages(emulator)
	// In a full-screen program that does not ask for the mouse, like less, the
	// wheel presses the arrow keys, as in most terminals.
	_, _ = emulator.WriteString("\x1b[?1007h")

	shellPath, args := interactiveShellCommand(opts.Command)
	// The child runs for as long as the session does: the context exists so
	// the process cannot outlive it, and it is released once the child is
	// reaped or killed.
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, shellPath, args...) // #nosec G204 -- the command is the caller's intent.
	cmd.Dir = opts.WorkingDir
	cmd.Env = interactiveEnv(opts.Env)
	session.cancel = cancel

	if err := configureInteractiveProcess(cmd, pty); err != nil {
		_ = pty.Close()
		return nil, fmt.Errorf("interactive session: could not configure process: %w", err)
	}

	session.cmd = cmd
	if err := pty.Start(cmd); err != nil {
		_ = pty.Close()
		return nil, fmt.Errorf("interactive session: could not start %s: %w", shellPath, err)
	}

	// Serialize all input (keys, mouse, paste, palette replies) through one
	// writer goroutine so a wedged child can never block a caller forever.
	go session.inputLoop()

	go session.forwardLoop()
	go session.readLoop()
	go session.waitLoop()

	return session, nil
}

// interactiveInputQueueSize bounds the pending input operations; a wedged
// child fills the queue, and further writes fail instead of blocking.
const interactiveInputQueueSize = 128

// inputWriteTimeout bounds how long a caller waits for room in the input
// queue before giving up.
const inputWriteTimeout = 2 * time.Second

// inputLoop applies queued input operations in order. Operations that
// cannot run (closed PTY) fail fast; a single wedged write blocks this
// goroutine and the queue, never the callers.
func (s *InteractiveSession) inputLoop() {
	for {
		select {
		case fn := <-s.inputCh:
			fn()
		case data := <-s.toChild:
			s.writing.Store(true)
			if _, err := s.pty.Write(data); err != nil {
				slog.Debug("Failed to write to interactive session", "error", err)
			}
			s.writing.Store(false)
		case <-s.inputStop:
			return
		}
	}
}

// maxUnreadAnswers bounds the answers, in bytes, that wait for a child to
// read them. A child that does read has far fewer waiting.
const maxUnreadAnswers = 16 * 1024

// forwardLoop hands inputLoop what the emulator has for the child: the user's
// input, encoded, and answers to what the child asks. The emulator holds the
// locks that drawing needs until this takes an answer, so it never waits for
// the child, and drops the answers that a child leaves unread. All that comes
// while inputLoop writes is answers, as it sends the user's input itself.
func (s *InteractiveSession) forwardLoop() {
	buf := make([]byte, interactiveReadBufferSize)
	for {
		n, err := s.emu.Read(buf)
		if err != nil {
			return
		}
		var waiting []byte
		select {
		case waiting = <-s.toChild:
		default:
		}
		if !s.writing.Load() || len(waiting) < maxUnreadAnswers {
			waiting = append(waiting, buf[:n]...)
		}
		s.toChild <- waiting
	}
}

// enqueue schedules an input operation. It fails instead of blocking when
// the child stopped consuming input and the queue is full.
func (s *InteractiveSession) enqueue(fn func()) error {
	return s.submit(fn, inputWriteTimeout)
}

// submit queues fn, waiting up to wait for room in the queue. A zero wait
// never blocks, which keeps the order of calls made from one goroutine.
func (s *InteractiveSession) submit(fn func(), wait time.Duration) error {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return ErrInteractiveClosed
	}

	select {
	case s.inputCh <- fn:
		return nil
	default:
	}
	if wait <= 0 {
		return errInputQueueFull
	}
	select {
	case s.inputCh <- fn:
		return nil
	case <-time.After(wait):
		return errInputQueueFull
	}
}

// ErrInteractiveClosed refuses input to a session whose program has ended.
var ErrInteractiveClosed = errors.New("interactive session: session is closed")

var errInputQueueFull = errors.New("interactive session: the child is not reading input")

// tryEnqueue schedules a best-effort input operation, dropping it when the
// queue is full. Used for what the child asks of the emulator, where silence
// is better than stalling the PTY reader.
func (s *InteractiveSession) tryEnqueue(fn func()) {
	select {
	case s.inputCh <- fn:
	default:
	}
}

// readLoop mirrors PTY output into the emulator and signals the UI. It
// closes when the PTY master stops producing output, which normally
// happens once every process holding the slave has exited.
func (s *InteractiveSession) readLoop() {
	defer close(s.readDone)

	// The emulator holds back a frame that the child does not end for this
	// long, and then shows it with no output to tell.
	late := time.AfterFunc(cvt.SyncTimeout, s.signalDirty)
	defer late.Stop()

	buf := make([]byte, interactiveReadBufferSize)
	for {
		n, err := s.pty.Read(buf)
		if n > 0 {
			if !s.mirror(buf[:n]) {
				return
			}
			s.signalDirty()
			late.Reset(cvt.SyncTimeout)
		}
		if err != nil {
			return
		}
	}
}

// mirror writes output into the emulator, and reports false once the session
// is over: a process left behind may still print.
func (s *InteractiveSession) mirror(output []byte) bool {
	s.emuMu.Lock()
	defer s.emuMu.Unlock()
	if s.compacted {
		return false
	}
	_, _ = s.emu.Write(output)
	return true
}

// readDrainTimeout bounds how long waitLoop waits for the reader to drain
// remaining output after the process exits. A grandchild that inherited
// the slave keeps the master readable forever, so the wait is not unbounded.
const readDrainTimeout = 250 * time.Millisecond

// waitLoop reaps the child, lets the reader drain any remaining output,
// and records the exit error.
func (s *InteractiveSession) waitLoop() {
	err := xpty.WaitProcess(context.Background(), s.cmd)

	// The process is gone, but buffered output may still be in flight;
	// give the reader a moment so the final screen is complete.
	select {
	case <-s.readDone:
	case <-time.After(readDrainTimeout):
	}

	s.mu.Lock()
	s.exitErr = err
	s.mu.Unlock()
	s.completedAt.Store(time.Now().Unix() / 60)
	syncWorkDir(s)

	// The child is gone: release the context that would otherwise kill it.
	if s.cancel != nil {
		s.cancel()
	}

	// Nothing can be sent to an exited child: release the PTY and the
	// input goroutines before reporting the exit, so a session that is done
	// refuses input instead of dropping it. The emulator stays readable for
	// the transcript.
	_ = s.Close()

	// Closing the PTY ends the reader, which may still hold output it read.
	select {
	case <-s.readDone:
	case <-time.After(readDrainTimeout):
	}

	// A child that died while drawing a frame did not end it, and the
	// emulator would hold back what it printed last. This comes after Close,
	// which frees an emulator that is stuck with replies nobody reads.
	s.emuMu.Lock()
	_, _ = s.emu.Write([]byte(ansi.ResetModeSynchronizedOutput))
	s.compactScrollback()
	s.emuMu.Unlock()

	close(s.done)
	s.signalDirty()
}

// signalDirty wakes the UI without blocking the PTY reader: renderable
// output is coalesced into a single pending notification.
func (s *InteractiveSession) signalDirty() {
	select {
	case s.dirty <- struct{}{}:
	default:
	}
}

func (s *InteractiveSession) setTitle(title string) {
	s.titleMu.Lock()
	defer s.titleMu.Unlock()
	s.title = title
}

func (s *InteractiveSession) setWorkingDir(dir string) {
	s.cwdMu.Lock()
	defer s.cwdMu.Unlock()
	s.cwd = dir
}

// Title returns the title last reported by the child, if any.
func (s *InteractiveSession) Title() string {
	s.titleMu.Lock()
	defer s.titleMu.Unlock()
	return s.title
}

// WorkingDir returns the child's current working directory when it has
// reported one (via OSC 7), falling back to the configured one.
func (s *InteractiveSession) WorkingDir() string {
	s.cwdMu.Lock()
	defer s.cwdMu.Unlock()
	if s.cwd == "" {
		return s.cmd.Dir
	}
	return s.cwd
}

// syncWorkDir persists an OSC 7 directory change for later queries.
func syncWorkDir(s *InteractiveSession) {
	s.cwdMu.Lock()
	defer s.cwdMu.Unlock()
	if s.cwd == "" {
		s.cwd = s.cmd.Dir
	}
}

// Emulator returns the terminal emulator backing this session. It is safe
// for concurrent use.
func (s *InteractiveSession) Emulator() *cvt.SafeEmulator { return s.emu }

// View runs draw while the child's output waits, so a frame is of one moment
// and does not wait for the output at every cell. draw reads the emulator, not
// the session, whose text methods wait too.
func (s *InteractiveSession) View(draw func()) {
	s.emuMu.RLock()
	defer s.emuMu.RUnlock()
	draw()
}

// Dirty returns a coalesced signal that fires when the emulator changed.
func (s *InteractiveSession) Dirty() <-chan struct{} { return s.dirty }

// Done is closed once the child has exited.
func (s *InteractiveSession) Done() <-chan struct{} { return s.done }

// Exited reports whether the child has exited.
func (s *InteractiveSession) Exited() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

// ExitErr returns the error the child exited with, or nil on success. It is
// only meaningful after [InteractiveSession.Done] is closed.
func (s *InteractiveSession) ExitErr() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exitErr
}

// ExitCode returns the child's exit status using shell conventions.
func (s *InteractiveSession) ExitCode() int {
	return InteractiveExitCode(s.ExitErr())
}

// InteractiveExitCode maps an exit error to a conventional exit status.
func InteractiveExitCode(err error) int {
	if err == nil {
		return 0
	}
	if code, ok := signaledExitCode(err); ok {
		return code
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		if code := exitErr.ExitCode(); code >= 0 {
			return code
		}
	}
	return 1
}

// Write sends raw bytes to the child, bypassing the emulator's encoding.
func (s *InteractiveSession) Write(p []byte) error {
	return s.enqueue(func() {
		s.emu.SendText(string(p))
	})
}

// SendKey sends a semantic keystroke to the child. It goes through the
// emulator's input path, so the encoding matches the modes the child
// enabled (application cursor keys, keypad, mouse), which is what makes
// full-screen programs controllable.
func (s *InteractiveSession) SendKey(key uv.KeyPressEvent) error {
	return s.enqueue(func() {
		s.emu.SendKey(key)
	})
}

// SendMouse sends a mouse event to the child, encoded for the mouse modes
// the child enabled. Without mouse tracking only the wheel does anything: it
// presses the arrow keys in a full-screen program.
func (s *InteractiveSession) SendMouse(event uv.MouseEvent) error {
	return s.enqueue(func() {
		s.emu.SendMouse(event)
	})
}

// Paste sends text as a paste: when the child enabled bracketed paste mode
// the text is wrapped in the paste markers, so multi-line pastes are
// inserted instead of executed line by line.
func (s *InteractiveSession) Paste(text string) error {
	return s.enqueue(func() {
		s.emu.Paste(text)
	})
}

// TrySendKey is [InteractiveSession.SendKey] without blocking: it fails at
// once when the input queue is full. Calls from one goroutine (the UI
// loop) reach the child in order.
func (s *InteractiveSession) TrySendKey(key uv.KeyPressEvent) error {
	return s.submit(func() { s.emu.SendKey(key) }, 0)
}

// TrySendMouse is [InteractiveSession.SendMouse] without blocking.
func (s *InteractiveSession) TrySendMouse(event uv.MouseEvent) error {
	return s.submit(func() { s.emu.SendMouse(event) }, 0)
}

// TryPaste is [InteractiveSession.Paste] without blocking.
func (s *InteractiveSession) TryPaste(text string) error {
	return s.submit(func() { s.emu.Paste(text) }, 0)
}

// Focus tells the child it gained focus, if it asked for focus events.
func (s *InteractiveSession) Focus() {
	s.setFocused(true)
}

// Blur tells the child it lost focus, if it asked for focus events.
func (s *InteractiveSession) Blur() {
	s.setFocused(false)
}

// focused tracks the last focus state sent to the child so repeated calls
// do not re-send the event.
func (s *InteractiveSession) setFocused(focused bool) {
	s.focusMu.Lock()
	had := s.focused
	s.focusMu.Unlock()
	if had == focused {
		return
	}
	s.focusMu.Lock()
	s.focused = focused
	s.focusMu.Unlock()

	s.tryEnqueue(func() {
		// Focus and Blur are not wrapped by [cvt.SafeEmulator], so they would
		// race with the read loop's writes to the emulator's modes. The
		// session mutex serializes them like SendKey and Paste are by the
		// emulator's own lock.
		s.emuMu.Lock()
		defer s.emuMu.Unlock()
		if focused {
			s.emu.Focus()
		} else {
			s.emu.Blur()
		}
	})
}

// SetPalette records the theme palette backing the emulator's default ANSI
// colors, which OSC 104 uses to restore defaults after a program changes
// them.
func (s *InteractiveSession) SetPalette(palette [16]color.Color) {
	s.paletteMu.Lock()
	defer s.paletteMu.Unlock()
	s.palette = palette
	s.paletteOK = true
}

// effectiveColor returns the color an index currently resolves to: a
// program-set override, else the theme palette, else the plain palette.
func (s *InteractiveSession) effectiveColor(i int) color.Color {
	s.paletteMu.Lock()
	defer s.paletteMu.Unlock()
	return s.effectiveColorLocked(i)
}

// effectiveColorLocked is effectiveColor for callers that already hold the
// palette mutex.
func (s *InteractiveSession) effectiveColorLocked(i int) color.Color {
	if c, ok := s.overrides[i]; ok {
		return c
	}
	if i < 16 && s.paletteOK {
		return s.palette[i]
	}
	return ansi.IndexedColor(i)
}

// setOverride records a program's palette change and schedules it on the
// emulator. The emulator update is deferred: OSC handlers run inside the
// emulator's write lock, so touching it here would deadlock.
func (s *InteractiveSession) setOverride(i int, c color.Color) {
	s.paletteMu.Lock()
	s.overrides[i] = c
	s.paletteMu.Unlock()

	s.tryEnqueue(func() {
		s.emu.SetIndexedColor(i, c)
	})
}

// clearOverride drops a program's palette change and restores the default.
func (s *InteractiveSession) clearOverride(i int) {
	s.paletteMu.Lock()
	delete(s.overrides, i)
	c := s.effectiveColorLocked(i)
	s.paletteMu.Unlock()

	s.tryEnqueue(func() {
		s.emu.SetIndexedColor(i, c)
	})
}

// clearOverrides drops every program palette change and restores defaults.
func (s *InteractiveSession) clearOverrides() {
	s.paletteMu.Lock()
	overrides := s.overrides
	s.overrides = make(map[int]color.Color)
	palette := s.palette
	paletteOK := s.paletteOK
	s.paletteMu.Unlock()

	if len(overrides) == 0 {
		return
	}
	s.tryEnqueue(func() {
		for i := range overrides {
			if i < 16 && paletteOK {
				s.emu.SetIndexedColor(i, palette[i])
			} else {
				s.emu.SetIndexedColor(i, ansi.IndexedColor(i))
			}
		}
	})
}

// InAltScreen reports whether the child switched to the alternate screen,
// which means a full-screen TUI is drawing.
func (s *InteractiveSession) InAltScreen() bool {
	return s.altScreen.Load()
}

// LastBell is when the child last rang the terminal bell, zero never.
func (s *InteractiveSession) LastBell() time.Time {
	n := s.lastBell.Load()
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n)
}

// setAltScreen tracks alternate-screen changes and repaints the panel,
// whose header shows whether a full-screen TUI is running.
func (s *InteractiveSession) setAltScreen(on bool) {
	if s.altScreen.Swap(on) != on {
		s.signalDirty()
	}
}

// ringBell records a terminal bell and repaints so the UI can surface it.
func (s *InteractiveSession) ringBell() {
	s.lastBell.Store(time.Now().UnixNano())
	s.signalDirty()
}

// Resize resizes both the emulator and the underlying PTY.
func (s *InteractiveSession) Resize(cols, rows int) {
	cols = max(cols, MinInteractiveCols)
	rows = max(rows, MinInteractiveRows)

	s.emuMu.Lock()
	s.emu.Resize(cols, rows)
	s.emuMu.Unlock()

	if err := s.pty.Resize(cols, rows); err != nil {
		slog.Debug("Failed to resize interactive session", "error", err)
	}
}

// Size returns the current PTY dimensions.
func (s *InteractiveSession) Size() (cols, rows int) {
	s.emuMu.RLock()
	defer s.emuMu.RUnlock()
	cols, rows = s.emu.Width(), s.emu.Height()
	return cols, rows
}

// Kill terminates the child and its descendants.
func (s *InteractiveSession) Kill() error {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return nil
	}
	err := killInteractiveProcess(s.cmd)
	if s.cancel != nil {
		s.cancel()
	}
	return err
}

// Close releases the PTY and unblocks the emulator's input pipe. The child
// is not terminated; call [InteractiveSession.Kill] first when needed.
//
// The emulator's own Close is deliberately not used: it flips a flag that
// the (unlocked) input reader checks, which the race detector flags. Closing
// the pipe writer ends the reader instead, without touching that state.
func (s *InteractiveSession) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()

	if s.input != nil {
		_ = s.input.Close()
	}
	// Stop applying queued input. The channel is never closed so a sender
	// that raced past the closed check cannot panic; its operation is just
	// dropped.
	close(s.inputStop)
	return s.pty.Close()
}

// CaptureText renders the session for a reader that never saw the screen:
// every line that scrolled off, followed by the final visible screen. Raw
// ANSI bytes are deliberately not used because a full-screen app's redraw
// stream repeats itself and would read as garbage.
func (s *InteractiveSession) CaptureText() string {
	s.emuMu.RLock()
	defer s.emuMu.RUnlock()

	var b strings.Builder
	s.writeScrollback(&b)
	b.WriteString(strings.TrimRight(s.emu.String(), " \n"))
	return strings.TrimRight(b.String(), " \n")
}

// ID returns the session's manager-assigned ID, or the empty string for
// sessions that never registered with a manager.
func (s *InteractiveSession) ID() string { return s.id }

// Command returns the command the session is running. An empty string
// means the session is a bare interactive shell.
func (s *InteractiveSession) Command() string { return s.command }

// Owner returns the chat session whose agent may drive this session: the
// one that started it, or the one the user handed it to. It is empty for a
// terminal the user started and never handed over.
func (s *InteractiveSession) Owner() string {
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	return s.owner
}

// UserChat returns the chat session the user started the session in, see
// [InteractiveSessionOptions].
func (s *InteractiveSession) UserChat() string { return s.userChat }

// Chat returns the chat session the session belongs to: its owner, or else
// the one the user started it in. It is empty for a session that belongs to
// none.
func (s *InteractiveSession) Chat() string { return cmp.Or(s.Owner(), s.userChat) }

// Private reports whether the session is hidden from the agent.
func (s *InteractiveSession) Private() bool { return s.private }

// PersistAs returns the command a chat keeps the session's output under once
// it ended, like that of a shell command the user ran. The chat keeps nothing,
// and ok is false, of a private session, and of one the agent started or took
// over, as the terminal tool returned its output.
func (s *InteractiveSession) PersistAs() (command string, ok bool) {
	if s.private || s.Owner() != "" {
		return "", false
	}
	return cmp.Or(s.command, "interactive shell"), true
}

// AgentDriven reports whether the agent holds the keyboard. Otherwise the
// user does, and the agent may not type into the session.
func (s *InteractiveSession) AgentDriven() bool {
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	return s.agentDriven
}

// ControlChanged returns a channel that is closed at the next handover.
func (s *InteractiveSession) ControlChanged() <-chan struct{} {
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	return s.controlChanged
}

// HandToUser gives the keyboard to the user. The owner keeps the session,
// and gets the keyboard back when the user hands it over.
func (s *InteractiveSession) HandToUser() {
	s.updateControl(func() { s.agentDriven = false })
}

// HandToAgent gives the session and the keyboard to the agent of the chat
// session chat.
func (s *InteractiveSession) HandToAgent(chat string) {
	s.updateControl(func() { s.owner, s.agentDriven = chat, true })
}

// updateControl applies a handover and, when it changed anything, wakes
// the waiters on [InteractiveSession.ControlChanged] and the UI.
func (s *InteractiveSession) updateControl(apply func()) {
	s.controlMu.Lock()
	owner, agentDriven := s.owner, s.agentDriven
	apply()
	changed := owner != s.owner || agentDriven != s.agentDriven
	if changed {
		close(s.controlChanged)
		s.controlChanged = make(chan struct{})
	}
	s.controlMu.Unlock()
	if changed {
		s.signalDirty()
	}
}

// completedAgeMinutes is how many minutes have passed since the process
// exited; 0 while it is still running.
func (s *InteractiveSession) completedAgeMinutes() int64 {
	completed := s.completedAt.Load()
	if completed == 0 {
		return 0
	}
	return time.Now().Unix()/60 - completed
}

// ScreenText returns the emulator's current visible screen as plain text.
func (s *InteractiveSession) ScreenText() string {
	s.emuMu.RLock()
	defer s.emuMu.RUnlock()
	return strings.TrimRight(s.emu.String(), " \n")
}

// ScrollbackText returns every line that scrolled off the visible screen.
func (s *InteractiveSession) ScrollbackText() string {
	s.emuMu.RLock()
	defer s.emuMu.RUnlock()

	var b strings.Builder
	s.writeScrollback(&b)
	return strings.TrimRight(b.String(), " \n")
}

// writeScrollback writes every line that scrolled off the visible screen to
// b. Callers must hold emuMu.
func (s *InteractiveSession) writeScrollback(b *strings.Builder) {
	b.WriteString(s.scrolledOff)
	writeLines(b, s.emu.Scrollback(), s.emu.ScrollbackLen())
}

// writeLines writes the oldest n lines of scrollback to b.
func writeLines(b *strings.Builder, scrollback *cvt.Scrollback, n int) {
	for i := range n {
		b.WriteString(strings.TrimRight(scrollback.Line(i).String(), " \t"))
		b.WriteByte('\n')
	}
}

// finishedScrollback is how many scrolled-off lines a finished session keeps
// as cells, which growing the terminal brings back on screen.
const finishedScrollback = 200

// compactScrollback turns all but the newest scrolled-off lines into text, as
// a finished session is kept for hours and cells take 100 times the memory.
// Callers must hold emuMu for writing.
func (s *InteractiveSession) compactScrollback() {
	s.compacted = true
	scrollback := s.emu.Scrollback()
	old := s.emu.ScrollbackLen() - finishedScrollback
	if old <= 0 {
		return
	}
	var b strings.Builder
	writeLines(&b, scrollback, old)
	s.scrolledOff = b.String()
	limit := scrollback.MaxLines()
	s.emu.SetScrollbackSize(finishedScrollback) // Frees the older lines.
	s.emu.SetScrollbackSize(limit)              // Shrinking the terminal adds lines.
}

// Screen returns a copy of the visible cells, row by row, all taken at one
// moment so a frame never mixes two states of the screen.
func (s *InteractiveSession) Screen() [][]uv.Cell {
	s.emuMu.RLock()
	defer s.emuMu.RUnlock()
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

// Cursor returns the emulator cursor position and whether it is hidden.
func (s *InteractiveSession) Cursor() (x, y int, hidden bool) {
	pos := s.emu.CursorPosition()
	return pos.X, pos.Y, s.emu.CursorHidden()
}

// interactiveShellCommand resolves the shell that will host the command. An
// empty command starts an interactive shell so callers can hand the user a
// prompt.
func interactiveShellCommand(command string) (string, []string) {
	return platformInteractiveShell(command)
}

// InteractiveShellName is the name of the shell a bare interactive session
// runs, such as "bash".
func InteractiveShellName() string {
	shellPath, _ := platformInteractiveShell("")
	return filepath.Base(shellPath)
}

// interactiveEnv builds the environment for an interactive session.
func interactiveEnv(base []string) []string {
	if base == nil {
		base = os.Environ()
	}
	return env.Merge(withoutHerdrEnv(base), env.Parse(append(CrushEnvMarkers(), interactiveEnvVars...)))
}

// cmpOr returns fallback when value is the zero value.
func cmpOr(value, fallback int) int {
	if value <= 0 {
		return fallback
	}
	return value
}
