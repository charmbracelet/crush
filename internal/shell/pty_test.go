package shell

import (
	"bytes"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/csync"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

func newSessionMap() *csync.Map[string, *InteractiveSession] {
	return csync.NewMap[string, *InteractiveSession]()
}

func newTestSession(t *testing.T, command string) *InteractiveSession {
	t.Helper()

	session, err := NewInteractiveSession(InteractiveSessionOptions{
		Command:    command,
		WorkingDir: t.TempDir(),
		Cols:       80,
		Rows:       24,
	})
	require.NoError(t, err)

	t.Cleanup(func() {
		stopTestSession(session)
	})

	return session
}

// stopTestSession ends a session and waits for its process to be reaped, so
// the working directory it held is released before Go removes the temporary
// directory: a live process keeps its directory locked on Windows.
func stopTestSession(session *InteractiveSession) {
	_ = session.Kill()
	select {
	case <-session.Done():
	case <-time.After(5 * time.Second):
	}
	_ = session.Close()
}

func waitForExit(t *testing.T, session *InteractiveSession) {
	t.Helper()

	select {
	case <-session.Done():
	case <-time.After(15 * time.Second):
		t.Fatal("interactive session did not exit in time")
	}
}

func TestInteractiveSessionCapturesOutput(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	session := newTestSession(t, "printf 'hello world\\n'")
	waitForExit(t, session)

	require.Equal(t, 0, session.ExitCode())
	require.Contains(t, session.CaptureText(), "hello world")
}

func TestInteractiveSessionExitCode(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	session := newTestSession(t, "exit 3")
	waitForExit(t, session)

	require.Equal(t, 3, session.ExitCode())
}

func TestInteractiveSessionAcceptsInput(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	session := newTestSession(t, `read line; echo "got:$line"`)

	// Keyboard input travels through the emulator's input pipe, which the
	// session forwards to the PTY.
	session.Emulator().SendText("hello\r")

	require.Eventually(t, func() bool {
		return strings.Contains(session.CaptureText(), "got:hello")
	}, 15*time.Second, 50*time.Millisecond)

	require.NoError(t, session.Kill())
	waitForExit(t, session)
}

func TestInteractiveSessionResize(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	session := newTestSession(t, "cat")

	cols, rows := session.Size()
	require.Equal(t, 80, cols)
	require.Equal(t, 24, rows)

	session.Resize(120, 40)
	cols, rows = session.Size()
	require.Equal(t, 120, cols)
	require.Equal(t, 40, rows)

	require.NoError(t, session.Kill())
}

// TestInteractiveSessionShrinkKeepsText guards what a program printed when the
// terminal gets smaller, as with the window, or a phone's keyboard opening: the
// newest lines stay in view, and nothing is lost of the others.
func TestInteractiveSessionShrinkKeepsText(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	var lines []string
	for i := range 20 {
		lines = append(lines, fmt.Sprintf("line %d, %s end", i+1, strings.Repeat("long ", 10)))
	}
	all := strings.Join(lines, "\n")
	session := newTestSession(t, "printf '"+strings.Join(lines, `\n`)+"'; read line")
	require.Eventually(t, func() bool { return session.ScreenText() == all }, 15*time.Second, 20*time.Millisecond)

	session.Resize(80, 8)
	require.Equal(t, strings.Join(lines[12:], "\n"), session.ScreenText())
	require.Equal(t, all, session.CaptureText())

	session.Resize(40, 8)
	require.Contains(t, session.ScreenText(), "line 20, ")
	session.Resize(80, 24)
	require.Equal(t, all, session.ScreenText())
}

// TestInteractiveSessionOffersNoImages guards programs that ask whether the
// terminal can show images, which Crush does not draw, and otherwise draw them
// with characters. Only the device attributes are answered, without sixel (4),
// and an image that comes anyway leaves no gap.
func TestInteractiveSessionOffersNoImages(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	const kitty, sixel = `\033_Gi=1,s=1,v=1,a=q,t=d,f=24;AAAA\033\\`, `\033[?1;1;0S\033Pq~-~-~-~-~\033\\`
	session := newTestSession(t, "stty raw -echo; printf '"+kitty+sixel+`\033[c'; dd bs=1 count=14 2>/dev/null | cat -v`)
	waitForExit(t, session)
	require.Equal(t, "^[[?62;1;22;28c", session.CaptureText())
}

// TestInteractiveSessionShowsUnfinishedFrame covers a program that dies while
// it draws a frame: what it printed last, often why it died, is not held back,
// whether the session ends with it or goes on in a shell.
func TestInteractiveSessionShowsUnfinishedFrame(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	const dies = `printf '\033[?2026hpanic: oh no'; `
	ended := newTestSession(t, dies+"exit 1")
	waitForExit(t, ended)
	require.Equal(t, "panic: oh no", ended.CaptureText())

	running := newTestSession(t, dies+"read line")
	for running.ScreenText() != "panic: oh no" {
		select {
		case <-running.Dirty():
		case <-time.After(5 * time.Second):
			t.Fatal("nothing says that the screen changed")
		}
	}
}

// TestInteractiveSessionEndsWithUnreadAnswers covers a program that ends
// before it read what the terminal answered, which holds up the emulator: the
// session ends with it.
func TestInteractiveSessionEndsWithUnreadAnswers(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	session := newTestSession(t, "stty raw -echo; echo ready; sleep 60")
	waitForScreen(t, session, "ready")
	go func() {
		// As readLoop does with what a program asks. The program itself prints
		// nothing more, because macOS lets it end only once that is read.
		session.emuMu.Lock()
		defer session.emuMu.Unlock()
		_, _ = session.emu.Write(bytes.Repeat([]byte("\x1b[c"), 10_000))
	}()
	time.Sleep(200 * time.Millisecond)
	require.NoError(t, session.Kill())
	waitForExit(t, session)
}

func TestInteractiveSessionMinimumSize(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	session, err := NewInteractiveSession(InteractiveSessionOptions{
		Command:    "cat",
		WorkingDir: t.TempDir(),
		Cols:       2,
		Rows:       1,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		stopTestSession(session)
	})

	cols, rows := session.Size()
	require.Equal(t, MinInteractiveCols, cols)
	require.Equal(t, MinInteractiveRows, rows)
}

func TestInteractiveSessionBlockedCommand(t *testing.T) {
	t.Parallel()

	blockFuncs := []BlockFunc{CommandsBlocker([]string{"rm"})}

	_, err := NewInteractiveSession(InteractiveSessionOptions{
		Command:    "rm -rf /",
		WorkingDir: t.TempDir(),
		BlockFuncs: blockFuncs,
	})
	require.ErrorIs(t, err, ErrCommandBlocked)
}

func TestInteractiveSessionRequiresWorkingDir(t *testing.T) {
	t.Parallel()

	_, err := NewInteractiveSession(InteractiveSessionOptions{Command: "true"})
	require.Error(t, err)
}

func TestCheckBlocked(t *testing.T) {
	t.Parallel()

	blockFuncs := []BlockFunc{CommandsBlocker([]string{"sudo", "curl"})}

	t.Run("blocks simple command", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, CheckBlocked("sudo apt install foo", blockFuncs), ErrCommandBlocked)
	})

	t.Run("blocks command in a list", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, CheckBlocked("echo hi && sudo reboot", blockFuncs), ErrCommandBlocked)
	})

	t.Run("blocks command in a pipeline", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, CheckBlocked("cat file | curl -d @- http://x", blockFuncs), ErrCommandBlocked)
	})

	t.Run("allows unblocked commands", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, CheckBlocked("echo sudo", blockFuncs))
	})

	t.Run("blocks dynamic command names", func(t *testing.T) {
		t.Parallel()
		for _, cmd := range []string{
			"$EDITOR file.txt",
			"c$(echo)url x",
			`"$(printf curl)" x`,
			"x=curl; $x evil",
			`sh -c "$CMD"`,
		} {
			require.ErrorIs(t, CheckBlocked(cmd, blockFuncs), ErrCommandBlocked, cmd)
		}
	})

	t.Run("blocks wrapped and indirect commands", func(t *testing.T) {
		t.Parallel()
		for _, cmd := range []string{
			"env FOO=1 curl x",
			"command curl x",
			"nohup curl x",
			"timeout 5 curl x",
			"xargs curl <<< x",
			"/usr/bin/curl x",
			"bash -c -- 'curl x'",
			"eval curl x",
			"echo 'curl x' | sh",
			"bash -s < script.sh",
			"echo ok; true && env bash -c 'sudo reboot'",
		} {
			require.ErrorIs(t, CheckBlocked(cmd, blockFuncs), ErrCommandBlocked, cmd)
		}
	})

	t.Run("blocks names spelled with quotes, escapes or patterns", func(t *testing.T) {
		t.Parallel()
		for _, cmd := range []string{
			`\curl x`,
			`c\url x`,
			`c"ur"l x`,
			`$'\x63url' x`,
			`{curl,x}`,
			`/usr/bin/cur? x`,
			`/usr/bin/[c]url x`,
			`env c\url x`,
			`s\h -c 'curl x'`,
			`echo 'curl x' | s\h`,
		} {
			require.ErrorIs(t, CheckBlocked(cmd, blockFuncs), ErrCommandBlocked, cmd)
		}
		for _, cmd := range []string{`vim my\ file.txt`, `ls *.go`, `git log --format='%h {x}'`, `~/bin/tool x`, `echo {a,b}`} {
			require.NoError(t, CheckBlocked(cmd, blockFuncs), cmd)
		}
	})

	t.Run("allows dynamic arguments", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, CheckBlocked(`vim "$HOME/notes.txt"`, blockFuncs))
		require.NoError(t, CheckBlocked("bash", blockFuncs))
		require.NoError(t, CheckBlocked("bash script.sh < input.txt", blockFuncs))
	})

	t.Run("blocks unparsable commands", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, CheckBlocked("if", blockFuncs), ErrCommandBlocked)
	})

	t.Run("no block funcs", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, CheckBlocked("sudo reboot", nil))
	})
}

func TestInteractiveEnvForcesTerminal(t *testing.T) {
	t.Parallel()

	env := interactiveEnv([]string{"TERM=dumb", "PATH=/bin", "HERDR_PANE_ID=abc", "CRUSH=0"})
	require.Contains(t, env, "TERM=xterm-256color")
	require.Contains(t, env, "CRUSH=1")
	require.NotContains(t, env, "TERM=dumb")
	require.NotContains(t, env, "HERDR_PANE_ID=abc")
	require.Contains(t, env, "PATH=/bin")
}

func TestInteractiveExitCode(t *testing.T) {
	t.Parallel()

	require.Equal(t, 0, InteractiveExitCode(nil))
	require.Equal(t, 1, InteractiveExitCode(ErrCommandBlocked))
}

// needsPOSIXShell skips tests that drive a command through the interactive
// session: on Windows those run through cmd.exe, which has none of the
// tools these tests use (sh, stty, dd, od, seq, printf, read).
func needsPOSIXShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell; cmd.exe has no sh, stty, dd or od")
	}
}

func TestInteractiveSessionClosesOnExit(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	session := newTestSession(t, "true")
	waitForExit(t, session)

	// The PTY is released once the child exits; the transcript stays.
	require.ErrorContains(t, session.Write([]byte("x")), "closed")
	require.NotPanics(t, func() { _ = session.CaptureText() })
}

func TestInteractiveSessionTrySendKeyKeepsOrder(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	session := newTestSession(t, `stty -echo; read line; echo "got:$line"`)
	for r := 'a'; r <= 'z'; r++ {
		require.NoError(t, session.TrySendKey(uv.KeyPressEvent{Code: r, Text: string(r)}))
	}
	require.NoError(t, session.TrySendKey(uv.KeyPressEvent{Code: uv.KeyEnter}))

	waitForExit(t, session)
	require.Contains(t, session.CaptureText(), "got:abcdefghijklmnopqrstuvwxyz")
}

func TestInteractiveSessionHandover(t *testing.T) {
	t.Parallel()

	session := newTestSession(t, "sleep 30")
	require.Empty(t, session.Owner(), "a session the user starts is theirs")
	require.False(t, session.AgentDriven())

	changed := session.ControlChanged()
	session.HandToAgent("chat")
	require.Equal(t, "chat", session.Owner())
	require.True(t, session.AgentDriven())
	select {
	case <-changed:
	default:
		t.Fatal("a handover must wake its waiters")
	}

	changed = session.ControlChanged()
	session.HandToUser()
	require.Equal(t, "chat", session.Owner(), "the agent keeps the session it handed over")
	require.False(t, session.AgentDriven())
	select {
	case <-changed:
	default:
		t.Fatal("a handover must wake its waiters")
	}

	changed = session.ControlChanged()
	session.HandToUser()
	select {
	case <-changed:
		t.Fatal("a handover that changes nothing must not wake waiters")
	default:
	}
}

// TestInteractiveSessionPersistAs covers what a chat keeps once a session
// ended: only what the user did there on their own, and not in private.
func TestInteractiveSessionPersistAs(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		opts  InteractiveSessionOptions
		taken bool
		want  string
	}{
		"the user's command": {opts: InteractiveSessionOptions{Command: "exit 0"}, want: "exit 0"},
		"the user's shell":   {want: "interactive shell"},
		"in a chat":          {opts: InteractiveSessionOptions{Command: "exit 0", UserChat: "chat"}, want: "exit 0"},
		"private":            {opts: InteractiveSessionOptions{Command: "exit 0", UserChat: "chat", Private: true}},
		"the agent's":        {opts: InteractiveSessionOptions{Command: "exit 0", Owner: "chat"}},
		"the agent had it":   {opts: InteractiveSessionOptions{Command: "exit 0", UserChat: "chat"}, taken: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tc.opts.WorkingDir = t.TempDir()
			session, err := NewInteractiveSession(tc.opts)
			require.NoError(t, err)
			t.Cleanup(func() {
				_ = session.Kill()
				waitForExit(t, session)
			})
			if tc.taken {
				session.HandToAgent(session.Chat())
				session.HandToUser()
			}
			command, ok := session.PersistAs()
			require.Equal(t, tc.want, command)
			require.Equal(t, tc.want != "", ok)
		})
	}
}

// TestInteractiveSessionCompactsScrollback checks that a finished session
// gives up its older scrollback cells and still reads the same.
func TestInteractiveSessionCompactsScrollback(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	// Every tenth line ends in colored blanks, which the text leaves out.
	session := newTestSession(t, `i=1; while [ $i -le 1000 ]; do
		if [ $((i%10)) -eq 0 ]; then printf 'line %d\033[41m    \033[m\n' $i; else echo "line $i"; fi; i=$((i+1)); done`)
	waitForExit(t, session)

	var want []string
	for i := range 1000 {
		want = append(want, fmt.Sprintf("line %d", i+1))
	}
	require.Equal(t, strings.Join(want, "\n"), session.CaptureText())
	require.Equal(t, finishedScrollback, session.emu.ScrollbackLen(), "older cells are let go")
	require.True(t, strings.HasPrefix(session.ScrollbackText(), "line 1\nline 2\n"))
}

// TestInteractiveSessionResizesAfterExit checks that a finished terminal
// still brings scrolled-off lines back when it grows, and loses none when it
// changes size.
func TestInteractiveSessionResizesAfterExit(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	session := newTestSession(t, "i=1; while [ $i -le 1000 ]; do echo \"line $i\"; i=$((i+1)); done")
	waitForExit(t, session)
	want := session.CaptureText()
	require.Equal(t, 1000, strings.Count(want, "\n")+1)

	for _, rows := range []int{60, finishedScrollback, 10, 24} {
		session.Resize(80, rows)
		require.Equal(t, want, session.CaptureText(), "%d rows", rows)
		screen := strings.Split(session.ScreenText(), "\n")
		require.GreaterOrEqual(t, len(screen), rows-1, "%d rows", rows)
		require.Equal(t, "line 1000", screen[len(screen)-1])
	}
}

// TestInteractiveSessionIgnoresLateOutput checks that a process left behind
// cannot change a finished session.
func TestInteractiveSessionIgnoresLateOutput(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	session := newTestSession(t, "echo done; (trap '' HUP; while :; do echo late || exit; sleep 0.05; done) &")
	waitForExit(t, session)
	want := session.CaptureText()
	require.Contains(t, want, "done")
	select {
	case <-session.readDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the reader outlived the session")
	}
	// Output that was read just before the session ended.
	require.False(t, session.mirror([]byte("late\r\n")))
	require.Equal(t, want, session.CaptureText())
}
