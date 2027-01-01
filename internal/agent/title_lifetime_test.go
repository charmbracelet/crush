package agent

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// newGatedTitleAgent returns an agent whose small (title) model blocks its
// first Stream until release is called. Cleanup releases the gate and drains
// titles before the test database closes.
func newGatedTitleAgent(t *testing.T) (*sessionAgent, fakeEnv, *gatedStreamModel, func()) {
	t.Helper()
	env := testEnv(t)
	small := &gatedStreamModel{
		text:    "Gated Title",
		gate:    make(chan struct{}),
		entered: make(chan struct{}),
	}
	sa := testSessionAgent(env, textModel("title"), small, "system").(*sessionAgent)
	var once sync.Once
	release := func() { once.Do(func() { close(small.gate) }) }
	t.Cleanup(func() {
		release()
		sa.CancelAll()
	})
	return sa, env, small, release
}

func waitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func TestTitle_CancelAllStopsInFlightTitle(t *testing.T) {
	t.Parallel()
	sa, env, small, _ := newGatedTitleAgent(t)

	sess, err := env.sessions.Create(t.Context(), "Untitled")
	require.NoError(t, err)

	go sa.GenerateTitle(t.Context(), sess.ID, "hello there")
	waitClosed(t, small.entered, "title stream")

	// The gate is never released: CancelAll must stop the title rather
	// than wait the model out.
	done := make(chan struct{})
	go func() {
		sa.CancelAll()
		close(done)
	}()
	waitClosed(t, done, "CancelAll")

	got, err := env.sessions.Get(t.Context(), sess.ID)
	require.NoError(t, err)
	require.Equal(t, DefaultSessionName, got.Title, "a stopped title still saves the fallback before CancelAll returns")
}

func TestTitle_RunDoesNotWaitForTitle(t *testing.T) {
	t.Parallel()
	sa, env, small, release := newGatedTitleAgent(t)

	sess, err := env.sessions.Create(t.Context(), "New Session")
	require.NoError(t, err)

	// The title stream stays gated until after Run returns, so Run
	// returning at all proves it does not wait for the title.
	runDone := make(chan struct{})
	var runErr error
	go func() {
		defer close(runDone)
		_, runErr = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "hello there"})
	}()
	waitClosed(t, runDone, "Run")
	require.NoError(t, runErr)
	waitClosed(t, small.entered, "title stream")

	release()
	require.True(t, sa.titles.wait(5*time.Second), "the title finishes once the model answers")

	got, err := env.sessions.Get(t.Context(), sess.ID)
	require.NoError(t, err)
	require.Equal(t, "Gated Title", got.Title)
}

func TestTitle_StartDuringDrainDoesNotPanic(t *testing.T) {
	t.Parallel()
	sa, env, small, release := newGatedTitleAgent(t)

	sess, err := env.sessions.Create(t.Context(), "New Session")
	require.NoError(t, err)

	go sa.GenerateTitle(t.Context(), sess.ID, "first")
	waitClosed(t, small.entered, "title stream")

	var wg sync.WaitGroup
	for range 4 {
		wg.Go(sa.CancelAll)
	}
	for range 8 {
		wg.Go(func() { sa.GenerateTitle(t.Context(), sess.ID, "more") })
	}
	time.Sleep(50 * time.Millisecond)
	release()
	wg.Wait()

	// Every title has ended, so a fresh drain returns at once.
	require.True(t, sa.titles.wait(0))
}

// TestTitle_FirstPromptNamesOnlyUnnamedSessions guards a session that was
// named before its first prompt, as an API client or a rename does.
func TestTitle_FirstPromptNamesOnlyUnnamedSessions(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ title, want string }{
		{"Fix the flaky test", "Fix the flaky test"},
		{"", "Gated Title"},
		{"New Session", "Gated Title"},
		{"non-interactive", "Gated Title"},
		{DefaultSessionName, "Gated Title"},
	} {
		t.Run(tt.title, func(t *testing.T) {
			t.Parallel()
			sa, env, _, release := newGatedTitleAgent(t)
			release()

			sess, err := env.sessions.Create(t.Context(), tt.title)
			require.NoError(t, err)
			_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "hello there"})
			require.NoError(t, err)
			require.True(t, sa.titles.wait(5*time.Second))

			got, err := env.sessions.Get(t.Context(), sess.ID)
			require.NoError(t, err)
			require.Equal(t, tt.want, got.Title)
		})
	}
}

// TestTitle_RenameWhileGeneratingWins renames a session while its title is
// being written, which then finishes or is stopped by a shutdown.
func TestTitle_RenameWhileGeneratingWins(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(sa *sessionAgent, release func()){
		"finished": func(_ *sessionAgent, release func()) { release() },
		"stopped":  func(sa *sessionAgent, _ func()) { sa.CancelAll() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sa, env, small, release := newGatedTitleAgent(t)

			sess, err := env.sessions.Create(t.Context(), "New Session")
			require.NoError(t, err)
			go sa.GenerateTitle(t.Context(), sess.ID, "hello there")
			waitClosed(t, small.entered, "title stream")
			_, err = env.sessions.Rename(t.Context(), sess.ID, "Mine")
			require.NoError(t, err)
			end(sa, release)
			require.True(t, sa.titles.wait(5*time.Second))

			got, err := env.sessions.Get(t.Context(), sess.ID)
			require.NoError(t, err)
			require.Equal(t, "Mine", got.Title)
		})
	}
}

// TestTitle_FirstPromptReplacesAShellTitle guards that a title made from the
// ! command that started a session still gives way to the first prompt's,
// which says what the session is about, but not once the user renamed it.
func TestTitle_FirstPromptReplacesAShellTitle(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ rename, want string }{
		{"", "Fix Login"},
		{"Mine", "Mine"},
	} {
		t.Run(tt.want, func(t *testing.T) {
			t.Parallel()
			sa, env, small, release := newGatedTitleAgent(t)
			release()

			sess, err := env.sessions.Create(t.Context(), "New Session")
			require.NoError(t, err)
			small.text = "List Files"
			sa.GenerateTitle(t.Context(), sess.ID, "$ ls")
			got, err := env.sessions.Get(t.Context(), sess.ID)
			require.NoError(t, err)
			require.Equal(t, "List Files", got.Title)

			if tt.rename != "" {
				_, err = env.sessions.Rename(t.Context(), sess.ID, tt.rename)
				require.NoError(t, err)
			}
			small.text = "Fix Login"
			_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "fix the login page"})
			require.NoError(t, err)
			require.True(t, sa.titles.wait(5*time.Second))

			got, err = env.sessions.Get(t.Context(), sess.ID)
			require.NoError(t, err)
			require.Equal(t, tt.want, got.Title)
		})
	}
}
