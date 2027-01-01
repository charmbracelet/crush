package pinentry

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/stretchr/testify/require"
)

func TestParsePS(t *testing.T) {
	t.Parallel()

	out := []byte(`    1 /sbin/launchd
  338 /usr/libexec/logd
 1337 /opt/homebrew/bin/pinentry-curses
 1442 gpg
 2499 gpg-agent
 3000 /usr/bin/Google Chrome Helper
bad line here
`)

	procs := parsePS(out)
	require.Len(t, procs, 6)
	require.Equal(t, Proc{PID: 1, Name: "launchd", Path: "/sbin/launchd"}, procs[0])
	require.Equal(t, Proc{PID: 1337, Name: "pinentry-curses", Path: "/opt/homebrew/bin/pinentry-curses"}, procs[2])
	// Bare names (Linux ps style) carry no path.
	require.Equal(t, Proc{PID: 1442, Name: "gpg"}, procs[3])
	// gpg-agent must not be confused with gpg.
	require.Equal(t, Proc{PID: 2499, Name: "gpg-agent"}, procs[4])
	// Commands with spaces keep the full remainder as their name.
	require.Equal(t, Proc{PID: 3000, Name: "Google Chrome Helper", Path: "/usr/bin/Google Chrome Helper"}, procs[5])
}

func TestClassify(t *testing.T) {
	t.Parallel()

	handover, ctrlL, gpg := classify([]Proc{{PID: 1, Name: "pinentry-curses"}, {PID: 2, Name: "gpg"}})
	require.True(t, handover)
	require.True(t, ctrlL)
	require.Equal(t, []int{2}, gpg)

	handover, ctrlL, gpg = classify([]Proc{{PID: 1, Name: "pinentry-tty"}})
	require.True(t, handover)
	require.False(t, ctrlL, "pinentry-tty reads raw bytes; Ctrl-L would corrupt the passphrase")
	require.Empty(t, gpg)

	handover, ctrlL, _ = classify([]Proc{{PID: 1, Name: "pinentry"}})
	require.True(t, handover)
	require.True(t, ctrlL, "an unresolvable plain pinentry defaults to the curses behavior")

	// GUI pinentry flavors never need the terminal.
	handover, ctrlL, gpg = classify([]Proc{{PID: 1, Name: "pinentry-mac"}, {PID: 2, Name: "pinentry-qt"}})
	require.False(t, handover)
	require.False(t, ctrlL)
	require.Empty(t, gpg)

	// gpg-agent is not gpg.
	handover, ctrlL, gpg = classify([]Proc{{PID: 1, Name: "gpg-agent"}})
	require.False(t, handover)
	require.False(t, ctrlL)
	require.Empty(t, gpg)
}

func TestResolveFlavor(t *testing.T) {
	t.Parallel()

	t.Run("direct names", func(t *testing.T) {
		t.Parallel()
		require.Equal(t, flavorCurses, resolveFlavor(Proc{Name: "pinentry-curses"}))
		require.Equal(t, flavorTTY, resolveFlavor(Proc{Name: "pinentry-tty"}))
		require.Equal(t, flavorGUI, resolveFlavor(Proc{Name: "pinentry-mac"}))
	})

	t.Run("symlink to curses", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		real := filepath.Join(dir, "pinentry-curses")
		require.NoError(t, os.WriteFile(real, []byte(""), 0o755))
		link := filepath.Join(dir, "pinentry")
		require.NoError(t, os.Symlink(real, link))
		require.Equal(t, flavorCurses, resolveFlavor(Proc{PID: 1, Name: "pinentry", Path: link}))
	})

	t.Run("alternatives chain to gui", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		real := filepath.Join(dir, "pinentry-qt")
		require.NoError(t, os.WriteFile(real, []byte(""), 0o755))
		alt := filepath.Join(dir, "alt-pinentry")
		require.NoError(t, os.Symlink(real, alt))
		link := filepath.Join(dir, "pinentry")
		require.NoError(t, os.Symlink(alt, link))
		require.Equal(t, flavorGUI, resolveFlavor(Proc{PID: 1, Name: "pinentry", Path: link}))
	})

	t.Run("real binary defaults to curses", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		real := filepath.Join(dir, "pinentry")
		require.NoError(t, os.WriteFile(real, []byte(""), 0o755))
		require.Equal(t, flavorCurses, resolveFlavor(Proc{PID: 1, Name: "pinentry", Path: real}))
	})

	t.Run("unresolvable defaults to curses", func(t *testing.T) {
		t.Parallel()
		require.Equal(t, flavorCurses, resolveFlavor(Proc{PID: 1, Name: "pinentry"}))
	})
}

func newTestService() *Service {
	s := NewService()
	// Tests run without a terminal; treat every pinentry as drawing on
	// Crush's unless a test says otherwise.
	s.onTerminal = func(context.Context, int) bool { return true }
	s.reopenWindow = 300 * time.Millisecond
	s.touchGrace = 800 * time.Millisecond
	s.touchMax = 3 * time.Minute
	return s
}

func tickAll(s *Service, start time.Time, procs []Proc, interval time.Duration, n int) time.Time {
	now := start
	for range n {
		s.tick(now, procs)
		now = now.Add(interval)
	}
	return now
}

func TestWatcherPassphraseFlow(t *testing.T) {
	t.Parallel()

	s := newTestService()
	now := time.Now()
	pin := []Proc{{PID: 10, Name: "pinentry-curses"}, {PID: 20, Name: "gpg"}}

	// Dialog appears: terminal handover requested, dialog redraws on
	// Ctrl-L.
	s.tick(now, pin)
	require.Equal(t, Event{Active: true, CtrlLRedraw: true}, s.last)

	// Dialog closes and gpg finishes immediately: keep the handover for
	// the reopen window, then release.
	now = now.Add(100 * time.Millisecond)
	s.tick(now, nil)
	require.Equal(t, Event{Active: true, CtrlLRedraw: true}, s.last, "reopen window should keep the handover")

	tickAll(s, now, nil, 100*time.Millisecond, 4)
	require.Equal(t, Event{}, s.last)
	require.Equal(t, stateIdle, s.state)
}

func TestWatcherDialogReopenDebounce(t *testing.T) {
	t.Parallel()

	s := newTestService()
	now := time.Now()
	pin := []Proc{{PID: 10, Name: "pinentry"}}

	s.tick(now, pin)
	require.Equal(t, Event{Active: true, CtrlLRedraw: true}, s.last)

	// The dialog disappears and a new one (passphrase retry) appears
	// within the reopen window: no event flapping.
	now = now.Add(100 * time.Millisecond)
	s.tick(now, nil)
	now = now.Add(100 * time.Millisecond)
	s.tick(now, pin)
	require.Equal(t, Event{Active: true, CtrlLRedraw: true}, s.last, "no release while a follow-up dialog opens")
	require.Equal(t, stateDialog, s.state)
}

func TestWatcherGUIPinentryIgnored(t *testing.T) {
	t.Parallel()

	// A "pinentry" dispatcher resolving to a GUI flavor must not trigger
	// a terminal handover.
	dir := t.TempDir()
	real := filepath.Join(dir, "pinentry-mac")
	require.NoError(t, os.WriteFile(real, []byte(""), 0o755))
	link := filepath.Join(dir, "pinentry")
	require.NoError(t, os.Symlink(real, link))

	s := newTestService()
	s.tick(time.Now(), []Proc{{PID: 10, Name: "pinentry", Path: link}})
	require.Equal(t, Event{}, s.last)
	require.Equal(t, stateIdle, s.state)
}

func TestWatcherTouchAfterPassphrase(t *testing.T) {
	t.Parallel()

	s := newTestService()
	now := time.Now()
	pinAndGPG := []Proc{{PID: 10, Name: "pinentry-curses"}, {PID: 20, Name: "gpg"}}
	gpgOnly := []Proc{{PID: 20, Name: "gpg"}}

	// Passphrase dialog with gpg waiting behind it.
	s.tick(now, pinAndGPG)
	require.Equal(t, Event{Active: true, CtrlLRedraw: true}, s.last)

	// Dialog closes, gpg keeps running: handover released after the
	// reopen window, no touch hint yet.
	now = now.Add(100 * time.Millisecond)
	s.tick(now, gpgOnly)
	now = tickAll(s, now, gpgOnly, 100*time.Millisecond, 4)
	require.Equal(t, Event{}, s.last, "handover released, touch hint still within grace")

	// After the grace period gpg is still waiting: touch hint.
	tickAll(s, now, gpgOnly, 100*time.Millisecond, 10)
	require.Equal(t, Event{TouchPending: true}, s.last)

	// Touch happened, gpg exited: hint cleared.
	s.tick(now, nil)
	require.Equal(t, Event{}, s.last)
	require.Equal(t, stateIdle, s.state)
}

func TestWatcherTouchWithCachedCredentials(t *testing.T) {
	t.Parallel()

	s := newTestService()
	now := time.Now()
	gpgOnly := []Proc{{PID: 20, Name: "gpg2"}}

	// gpg starts waiting without ever showing a dialog (cached
	// passphrase). No hint before the grace period.
	now = tickAll(s, now, gpgOnly, 100*time.Millisecond, 7)
	require.Equal(t, Event{}, s.last)

	// After the grace period with gpg still waiting: touch hint.
	tickAll(s, now, gpgOnly, 100*time.Millisecond, 2)
	require.Equal(t, Event{TouchPending: true}, s.last)
}

func TestWatcherTouchExpiry(t *testing.T) {
	t.Parallel()

	s := newTestService()
	s.touchGrace = 100 * time.Millisecond
	s.touchMax = 500 * time.Millisecond
	now := time.Now()
	gpgOnly := []Proc{{PID: 20, Name: "gpg"}}

	now = tickAll(s, now, gpgOnly, 100*time.Millisecond, 2)
	require.Equal(t, Event{TouchPending: true}, s.last)

	// Past the maximum wait, assume gpg is stuck on something else and
	// drop the hint.
	tickAll(s, now, gpgOnly, 100*time.Millisecond, 5)
	require.Equal(t, Event{}, s.last)
}

func TestWatcherTouchAfterLingeringGPG(t *testing.T) {
	t.Parallel()

	s := newTestService()
	s.touchGrace = 100 * time.Millisecond
	s.touchMax = 500 * time.Millisecond
	now := time.Now()
	lingering := []Proc{{PID: 20, Name: "gpg"}}

	// An unrelated gpg outlives the touch wait: the hint is dropped and
	// the same process does not bring it back.
	now = tickAll(s, now, lingering, 100*time.Millisecond, 8)
	require.Equal(t, Event{}, s.last)
	now = tickAll(s, now, lingering, 100*time.Millisecond, 5)
	require.Equal(t, Event{}, s.last, "a lingering gpg must not re-arm the touch hint")

	// The watcher sleeps through the exit of the lingering gpg, and the
	// next command's gpg is already there on the first poll: a new touch
	// wait starts.
	now = now.Add(time.Hour)
	fresh := []Proc{{PID: 30, Name: "gpg"}}
	s.tick(now, fresh)
	require.Equal(t, Event{}, s.last)
	tickAll(s, now.Add(100*time.Millisecond), fresh, 100*time.Millisecond, 2)
	require.Equal(t, Event{TouchPending: true}, s.last)
}

func TestWatcherDialogReappearsDuringTouchWait(t *testing.T) {
	t.Parallel()

	s := newTestService()
	s.touchGrace = 100 * time.Millisecond
	now := time.Now()
	gpgOnly := []Proc{{PID: 20, Name: "gpg"}}
	pinAndGPG := []Proc{{PID: 10, Name: "pinentry-tty"}, {PID: 20, Name: "gpg"}}

	// Touch wait detected without a dialog.
	now = tickAll(s, now, gpgOnly, 100*time.Millisecond, 2)
	require.Equal(t, Event{TouchPending: true}, s.last)

	// A dialog appears after all (e.g. confirm dialog): hand over the
	// terminal and clear the touch hint. pinentry-tty does not support
	// Ctrl-L redraw.
	s.tick(now, pinAndGPG)
	require.Equal(t, Event{Active: true}, s.last)
}

func TestWatcherReleasePrecedesTouchHint(t *testing.T) {
	t.Parallel()

	s := newTestService()
	s.reopenWindow = 100 * time.Millisecond
	s.touchGrace = 100 * time.Millisecond
	now := time.Now()
	pinAndGPG := []Proc{{PID: 10, Name: "pinentry-curses"}, {PID: 20, Name: "gpg"}}
	gpgOnly := []Proc{{PID: 20, Name: "gpg"}}

	s.tick(now, pinAndGPG)
	require.Equal(t, Event{Active: true, CtrlLRedraw: true}, s.last)

	// The dialog disappears; the closing window starts on this tick.
	now = now.Add(20 * time.Millisecond)
	s.tick(now, gpgOnly)
	require.Equal(t, Event{Active: true, CtrlLRedraw: true}, s.last)

	// A slow poll makes the reopen window and the touch grace expire in
	// the same tick. The handover release must still be published on its
	// own before the touch hint, or a subscriber waiting for the release
	// never sees it.
	now = now.Add(300 * time.Millisecond)
	s.tick(now, gpgOnly)
	require.Equal(t, Event{}, s.last, "release is published even when the grace expires in the same tick")

	s.tick(now.Add(20*time.Millisecond), gpgOnly)
	require.Equal(t, Event{TouchPending: true}, s.last)
}

func TestTrackCommand(t *testing.T) {
	t.Parallel()

	s := newTestService()
	done := s.TrackCommand()
	require.Equal(t, 1, s.tracked)
	done()
	require.Equal(t, 0, s.tracked)
	// The returned function is idempotent.
	done()
	require.Equal(t, 0, s.tracked)
}

func TestServicePublishesOnStart(t *testing.T) {
	t.Parallel()

	s := newTestService()
	s.pollInterval = 5 * time.Millisecond
	var calls int
	s.lister = func(context.Context) ([]Proc, error) {
		calls++
		if calls > 2 {
			return []Proc{{PID: 10, Name: "pinentry-curses"}}, nil
		}
		return nil, nil
	}

	ctx := t.Context()
	s.Start(ctx)

	sub := s.Subscribe(ctx)
	done := s.TrackCommand()
	defer done()

	select {
	case ev := <-sub:
		require.Equal(t, pubsub.UpdatedEvent, ev.Type)
		require.Equal(t, Event{Active: true, CtrlLRedraw: true}, ev.Payload)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for pinentry event")
	}
}

func TestServiceSleepsWithoutTrackedCommands(t *testing.T) {
	t.Parallel()

	s := newTestService()
	s.pollInterval = time.Millisecond
	s.lister = func(context.Context) ([]Proc, error) {
		return []Proc{{PID: 10, Name: "pinentry-curses"}}, nil
	}

	ctx := t.Context()
	s.Start(ctx)

	sub := s.Subscribe(ctx)
	select {
	case ev := <-sub:
		t.Fatalf("unexpected event without tracked commands: %+v", ev.Payload)
	case <-time.After(50 * time.Millisecond):
	}

	// Once a command runs, the watcher wakes up and notices the dialog.
	done := s.TrackCommand()
	defer done()
	select {
	case ev := <-sub:
		require.Equal(t, Event{Active: true, CtrlLRedraw: true}, ev.Payload)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for pinentry event")
	}
}

// buildFakeProc builds the given helper source from testdata under the
// given binary name so the process table shows it as that name (e.g.
// "pinentry-curses", "gpg").
func buildFakeProc(t *testing.T, source, name string) string {
	t.Helper()

	goBin, err := exec.LookPath("go")
	require.NoError(t, err)

	dst := filepath.Join(t.TempDir(), name)
	out, err := exec.CommandContext(t.Context(), goBin, "build", "-o", dst, "testdata/"+source).CombinedOutput()
	require.NoError(t, err, "go build: %s", out)
	return dst
}

func TestServiceDetectsRealProcess(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("process name emulation relies on ps(1)")
	}

	fakePinentry := buildFakeProc(t, "fakeproc.go", "pinentry-curses")
	fakeGPG := buildFakeProc(t, "fakeproc.go", "gpg")

	s := newTestService()
	s.lister = psLister
	s.pollInterval = 20 * time.Millisecond
	s.reopenWindow = 50 * time.Millisecond
	s.touchGrace = 100 * time.Millisecond

	ctx := t.Context()
	s.Start(ctx)
	sub := s.Subscribe(ctx)

	expectEvent := func(want Event) {
		t.Helper()
		for {
			select {
			case ev := <-sub:
				if ev.Payload == want {
					return
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("timed out waiting for event %+v", want)
			}
		}
	}

	done := s.TrackCommand()
	defer done()

	// A "pinentry-curses" process appears while gpg runs: handover.
	gpgCmd := exec.CommandContext(ctx, fakeGPG, "30")
	require.NoError(t, gpgCmd.Start())
	defer func() { _ = gpgCmd.Process.Kill() }()
	pinCmd := exec.CommandContext(ctx, fakePinentry, "30")
	require.NoError(t, pinCmd.Start())

	expectEvent(Event{Active: true, CtrlLRedraw: true})

	// The dialog closes but gpg keeps waiting: handover released, then
	// the security key touch hint appears.
	require.NoError(t, pinCmd.Process.Kill())
	_ = pinCmd.Wait()
	expectEvent(Event{})
	expectEvent(Event{TouchPending: true})

	// gpg exits: hint cleared.
	require.NoError(t, gpgCmd.Process.Kill())
	_ = gpgCmd.Wait()
	expectEvent(Event{})
}

func TestServiceBacksOffDuringLongCommands(t *testing.T) {
	t.Parallel()

	s := newTestService()
	s.pollInterval = time.Millisecond
	s.slowPollInterval = time.Hour
	s.fastWindow = 200 * time.Millisecond
	var calls atomic.Int64
	s.lister = func(context.Context) ([]Proc, error) {
		calls.Add(1)
		return nil, nil
	}

	ctx := t.Context()
	s.Start(ctx)

	// A command starts: fast polling.
	done := s.TrackCommand()
	defer done()
	require.Eventually(t, func() bool { return calls.Load() >= 3 }, 5*time.Second, time.Millisecond)

	// The command keeps running without gpg: polling slows down.
	require.Eventually(t, func() bool {
		n := calls.Load()
		time.Sleep(50 * time.Millisecond)
		return calls.Load() == n
	}, 5*time.Second, time.Millisecond)

	// Another command starts: back to fast polling at once.
	n := calls.Load()
	done2 := s.TrackCommand()
	defer done2()
	require.Eventually(t, func() bool { return calls.Load() >= n+3 }, 5*time.Second, time.Millisecond)
}

func TestServiceStopsPollingForLingeringGPG(t *testing.T) {
	t.Parallel()

	s := newTestService()
	s.pollInterval = time.Millisecond
	s.touchGrace = 5 * time.Millisecond
	s.touchMax = 100 * time.Millisecond
	var calls atomic.Int64
	// A gpg process that outlives the command, such as an unrelated
	// interactive gpg session in another terminal.
	s.lister = func(context.Context) ([]Proc, error) {
		calls.Add(1)
		return []Proc{{PID: 20, Name: "gpg"}}, nil
	}

	ctx := t.Context()
	s.Start(ctx)
	sub := s.Subscribe(ctx)

	expectEvent := func(want Event) {
		t.Helper()
		select {
		case ev := <-sub:
			require.Equal(t, want, ev.Payload)
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for event %+v", want)
		}
	}

	done := s.TrackCommand()
	expectEvent(Event{TouchPending: true})
	done()

	// Past the maximum touch wait the hint is cleared, and polling stops
	// even though gpg is still around.
	expectEvent(Event{})
	require.Eventually(t, func() bool {
		n := calls.Load()
		time.Sleep(50 * time.Millisecond)
		return calls.Load() == n
	}, 5*time.Second, time.Millisecond)
}

func TestServiceTouchAfterLingeringGPGExitsWhileIdle(t *testing.T) {
	t.Parallel()

	s := newTestService()
	s.pollInterval = time.Millisecond
	s.touchGrace = 5 * time.Millisecond
	s.touchMax = 100 * time.Millisecond
	var procs atomic.Pointer[[]Proc]
	lingering := []Proc{{PID: 20, Name: "gpg"}}
	procs.Store(&lingering)
	var calls atomic.Int64
	s.lister = func(context.Context) ([]Proc, error) {
		calls.Add(1)
		return *procs.Load(), nil
	}

	ctx := t.Context()
	s.Start(ctx)
	sub := s.Subscribe(ctx)

	expectEvent := func(want Event) {
		t.Helper()
		select {
		case ev := <-sub:
			require.Equal(t, want, ev.Payload)
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for event %+v", want)
		}
	}

	// A gpg outlives its command and the touch wait, and the watcher
	// goes idle.
	done := s.TrackCommand()
	expectEvent(Event{TouchPending: true})
	done()
	expectEvent(Event{})
	require.Eventually(t, func() bool {
		n := calls.Load()
		time.Sleep(50 * time.Millisecond)
		return calls.Load() == n
	}, 5*time.Second, time.Millisecond)

	// The lingering gpg exits while the watcher is idle, and the next
	// command's gpg is visible on the first poll: the hint still shows.
	fresh := []Proc{{PID: 30, Name: "gpg"}}
	procs.Store(&fresh)
	done = s.TrackCommand()
	defer done()
	expectEvent(Event{TouchPending: true})
}

// A pinentry drawing on another terminal is none of Crush's business:
// handing the terminal over to it types a Ctrl-L into Crush, which opens
// the model picker. It must be ignored, and checked only once.
func TestServiceIgnoresPinentryOnAnotherTerminal(t *testing.T) {
	t.Parallel()

	s := newTestService()
	s.pollInterval = time.Millisecond
	var checks, polls atomic.Int64
	s.onTerminal = func(context.Context, int) bool {
		checks.Add(1)
		return false
	}
	s.lister = func(context.Context) ([]Proc, error) {
		polls.Add(1)
		return []Proc{{PID: 10, Name: "pinentry-curses"}}, nil
	}

	ctx := t.Context()
	s.Start(ctx)
	sub := s.Subscribe(ctx)
	done := s.TrackCommand()
	defer done()

	require.Eventually(t, func() bool { return polls.Load() >= 20 }, 5*time.Second, time.Millisecond)
	select {
	case ev := <-sub:
		t.Fatalf("a pinentry on another terminal published %+v", ev.Payload)
	default:
	}
	require.Equal(t, int64(1), checks.Load(), "the same pinentry is checked once")
}

// A pinentry that exits and a new one that takes its PID are checked
// afresh rather than inheriting the old answer.
func TestOwnProcsForgetsExitedPinentries(t *testing.T) {
	t.Parallel()

	s := newTestService()
	own := false
	s.onTerminal = func(context.Context, int) bool { return own }
	pin := []Proc{{PID: 10, Name: "pinentry-curses"}, {PID: 20, Name: "gpg"}}

	require.Equal(t, []Proc{{PID: 20, Name: "gpg"}}, s.ownProcs(t.Context(), slices.Clone(pin)))
	require.Empty(t, s.ownProcs(t.Context(), nil))

	own = true
	require.Equal(t, pin, s.ownProcs(t.Context(), slices.Clone(pin)))
}
