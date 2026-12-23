package shell

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

// requireReturns fails unless fn, which the UI does with a session, returns
// soon.
func requireReturns(t *testing.T, what string, fn func()) {
	t.Helper()

	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the terminal is stuck", what)
	}
}

// received returns what the program of a session wrote to the file "got",
// which is what reached it, once it ended.
func received(t *testing.T, session *InteractiveSession) string {
	t.Helper()

	waitForExit(t, session)
	got, err := os.ReadFile(filepath.Join(session.WorkingDir(), "got"))
	require.NoError(t, err)
	return string(got)
}

// TestUnreadAnswersDoNotStopTheTerminal guards against a program that asks
// the terminal and never reads what it answers: the terminal goes on, and so
// does everything that draws, resizes or ends it.
func TestUnreadAnswersDoNotStopTheTerminal(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	for name, question := range map[string]string{
		"attributes": `\033[c`,
		"palette":    `\033]4;1;?\a`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			session := newTestSession(t, "stty raw -echo; yes $(printf '"+strings.Repeat(question, 50)+"') | head -n 200; echo asked; sleep 60")
			waitForScreen(t, session, "asked")
			requireReturns(t, "resizing", func() { session.Resize(100, 30) })
			require.NoError(t, session.Kill())
			waitForExit(t, session)
		})
	}
}

// TestProgramWithUnreadAnswersEnds guards the end of such a program, which can
// wait until all of its output is read. On macOS, even a killed one waits.
func TestProgramWithUnreadAnswersEnds(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	const asks = `stty raw -echo; yes $(printf '\033[c')`
	t.Run("by itself", func(t *testing.T) {
		t.Parallel()

		waitForExit(t, newTestSession(t, asks+" | head -n 10000"))
	})
	t.Run("killed", func(t *testing.T) {
		t.Parallel()

		session := newTestSession(t, asks)
		time.Sleep(time.Second)
		require.NoError(t, session.Kill())
		waitForExit(t, session)
	})
}

// TestUnreadInputDoesNotStopTheTerminal is the same for a program that hangs
// with input of the user waiting, and that is to be told of its size.
func TestUnreadInputDoesNotStopTheTerminal(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	session := newTestSession(t, `stty raw -echo; printf '\033[?1004h\033[?2048hready'; sleep 60`)
	waitForScreen(t, session, "ready")
	require.NoError(t, session.Paste(strings.Repeat("x", 100_000)))
	time.Sleep(200 * time.Millisecond)
	session.Focus()
	requireReturns(t, "resizing", func() { session.Resize(100, 30) })
	requireReturns(t, "reading the screen", func() { session.ScreenText() })
}

// TestLateReaderGetsWholeAnswers covers a program that reads only after it
// asked far too much: what was not dropped is answers that are complete.
func TestLateReaderGetsWholeAnswers(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	const asked = 50_000
	session := newTestSession(t, `stty raw -echo min 0 time 20; yes $(printf '\033[c\033[c\033[c\033[c\033[c') | head -n 10000; sleep 1; cat >got`)
	got := received(t, session)
	answer := got[:strings.IndexByte(got, 'c')+1]
	require.NotEmpty(t, answer)
	require.Equal(t, strings.Repeat(answer, len(got)/len(answer)), got)
	require.Greater(t, len(got), maxUnreadAnswers)
	require.Less(t, len(got), asked*len(answer)/2, "answers pile up without end")
}

// TestAnswersArriveInOrder guards programs that ask for colors, which Crush
// answers, and then for something every terminal answers, to know when they
// have heard all.
func TestAnswersArriveInOrder(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	const pairs = 200
	session := newTestSession(t, fmt.Sprintf(
		`stty raw -echo min 0 time 20; printf '\033]4;1;?\a\033[c%%.0s' $(seq %d); cat >got`, pairs))
	got := received(t, session)
	pair := got[:strings.IndexByte(got, 'c')+1]
	require.Regexp(t, "^\x1b\\]4;1;rgb:[0-9a-f/]+\x1b\\\\\x1b\\[\\?[0-9;]+c$", pair)
	require.Equal(t, strings.Repeat(pair, pairs), got)
}

// TestSlowProgramGetsAllInput guards what the user sends to a program that
// takes its time: none of it is dropped, however much waits.
func TestSlowProgramGetsAllInput(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	pasted := strings.Repeat("0123456789", 200_000)
	session := newTestSession(t, fmt.Sprintf("stty raw -echo; echo ready; sleep 1; head -c %d >got", len(pasted)))
	waitForScreen(t, session, "ready")
	require.NoError(t, session.Paste(pasted))
	require.True(t, received(t, session) == pasted, "not all that was pasted arrived")
}

// TestInputArrivesInOrder guards the order of raw text and of what goes
// through the emulator, such as keys.
func TestInputArrivesInOrder(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	var sent strings.Builder
	session := newTestSession(t, "stty raw -echo; echo ready; head -c 2500 >got")
	waitForScreen(t, session, "ready")
	for i := range 500 {
		text, key := fmt.Sprintf("%03d.", i), rune('a'+i%26)
		require.NoError(t, session.Write([]byte(text)))
		require.NoError(t, session.SendKey(uv.KeyPressEvent{Code: key, Text: string(key)}))
		sent.WriteString(text + string(key))
	}
	require.Equal(t, sent.String(), received(t, session))
}
