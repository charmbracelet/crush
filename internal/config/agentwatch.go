package config

import (
	"context"
	"io/fs"
	"path/filepath"
	"strings"
	"time"
)

// agentFileState is the identity of a Markdown agent file for change
// detection: its size and modification time.
type agentFileState struct {
	size    int64
	modTime time.Time
}

// WatchAgents polls the configured agent directories and calls onChange when
// any Markdown file is added, removed, or modified. It is detection-only: the
// snapshot is refreshed after every onChange, success or failure, so a broken
// file cannot trigger a hot loop. Cancelling ctx stops the watcher.
func WatchAgents(ctx context.Context, store *ConfigStore, interval time.Duration, onChange func()) {
	if interval <= 0 {
		interval = 2 * time.Second
	}

	snapshot := agentFileSnapshot(store)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			next := agentFileSnapshot(store)
			if agentSnapshotsEqual(snapshot, next) {
				continue
			}
			// Adopt the new state before running the callback so a slow or
			// failing reload is not retried on the next tick.
			snapshot = next
			if onChange != nil {
				onChange()
			}
			snapshot = agentFileSnapshot(store)
		}
	}
}

// agentFileSnapshot records the state of every Markdown file under the
// configured agent directories.
func agentFileSnapshot(store *ConfigStore) map[string]agentFileState {
	out := make(map[string]agentFileState)
	if store == nil {
		return out
	}
	cfg := store.Config()
	if cfg == nil || cfg.Options == nil {
		return out
	}
	for _, dir := range cfg.Options.AgentsPaths {
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if !strings.EqualFold(filepath.Ext(d.Name()), ".md") {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			out[path] = agentFileState{size: info.Size(), modTime: info.ModTime()}
			return nil
		})
	}
	return out
}

// agentSnapshotsEqual reports whether two snapshots describe the same files.
func agentSnapshotsEqual(a, b map[string]agentFileState) bool {
	if len(a) != len(b) {
		return false
	}
	for path, state := range a {
		other, ok := b[path]
		if !ok || other.size != state.size || !other.modTime.Equal(state.modTime) {
			return false
		}
	}
	return true
}
