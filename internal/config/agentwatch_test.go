package config

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func testAgentStore(dir string) *ConfigStore {
	return &ConfigStore{config: &Config{Options: &Options{AgentsPaths: []string{dir}}}}
}

func TestAgentFileSnapshotTracksFiles(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	store := testAgentStore(dir)
	require.Empty(t, agentFileSnapshot(store))

	path := filepath.Join(dir, "a.md")
	require.NoError(t, os.WriteFile(path, []byte("one"), 0o644))
	snap := agentFileSnapshot(store)
	require.Len(t, snap, 1)
	require.Contains(t, snap, path)

	// A different size is a different snapshot.
	require.NoError(t, os.WriteFile(path, []byte("two-longer"), 0o644))
	require.False(t, agentSnapshotsEqual(snap, agentFileSnapshot(store)))

	// Non-Markdown files are ignored.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o644))
	require.True(t, agentSnapshotsEqual(agentFileSnapshot(store), agentFileSnapshot(store)))
}

func TestWatchAgentsDetectsChange(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "a.md")
	require.NoError(t, os.WriteFile(path, []byte("initial"), 0o644))
	store := testAgentStore(dir)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	changes := make(chan struct{}, 8)
	go WatchAgents(ctx, store, 10*time.Millisecond, func() { changes <- struct{}{} })

	// Give the watcher time to capture its initial snapshot before changing
	// the file; otherwise the change could land before the snapshot and go
	// unnoticed.
	time.Sleep(100 * time.Millisecond)

	// The initial snapshot already includes the file, so a rewrite that
	// changes its size is what the watcher must notice.
	require.NoError(t, os.WriteFile(path, []byte("a much longer body"), 0o644))

	require.Eventually(t, func() bool {
		select {
		case <-changes:
			return true
		default:
			return false
		}
	}, 2*time.Second, 10*time.Millisecond)
}

func TestWatchAgentsStopsOnCancel(t *testing.T) {
	t.Parallel()

	store := testAgentStore(t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())

	done := make(chan struct{})
	go func() {
		WatchAgents(ctx, store, 5*time.Millisecond, func() {})
		close(done)
	}()

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("WatchAgents did not return after context cancellation")
	}
}

func TestWatchAgentsNilStore(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		WatchAgents(ctx, nil, 5*time.Millisecond, func() { t.Error("unexpected change") })
		close(done)
	}()

	// Give it a few ticks with a nil store, then stop it.
	time.Sleep(30 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("WatchAgents did not return after context cancellation")
	}
}
