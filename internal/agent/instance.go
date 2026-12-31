package agent

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/crush/internal/lock"
	"github.com/google/uuid"
)

// Instance holds a lock file while this Crush runs, so another one can tell
// cut-off work from work still running in a different window.
type Instance struct {
	ID string
	// Release marks everything the instance ran as over.
	Release func()
}

// instanceMinAge keeps a sweep off a file whose owner has not locked it yet.
const instanceMinAge = time.Minute

func instancesDir(dataDir string) string { return filepath.Join(dataDir, "instances") }

func instanceFile(dataDir, id string) string {
	return filepath.Join(instancesDir(dataDir), id+".lock")
}

// NewInstance registers this process. The ID is empty if that fails, and then
// interrupted work is left alone.
func NewInstance(dataDir string) Instance {
	none := Instance{Release: func() {}}
	if err := os.MkdirAll(instancesDir(dataDir), 0o700); err != nil {
		slog.Warn("Failed to create the instances directory", "error", err)
		return none
	}
	sweepInstances(dataDir)
	id := uuid.NewString()
	path := instanceFile(dataDir, id)
	// Another process may be probing the new file, so wait it out.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	release, err := lock.File(ctx, path)
	if err != nil {
		slog.Warn("Failed to lock this instance", "error", err)
		return none
	}
	return Instance{ID: id, Release: sync.OnceFunc(func() {
		release()
		_ = os.Remove(path)
	})}
}

// liveInstances returns the sorted IDs of the instances running on dataDir.
func liveInstances(dataDir string) []string {
	var live []string
	for _, entry := range instanceEntries(dataDir) {
		if lock.Held(filepath.Join(instancesDir(dataDir), entry.Name())) {
			live = append(live, strings.TrimSuffix(entry.Name(), ".lock"))
		}
	}
	slices.Sort(live)
	return live
}

// sweepInstances removes the files crashed instances left behind.
func sweepInstances(dataDir string) {
	for _, entry := range instanceEntries(dataDir) {
		path := filepath.Join(instancesDir(dataDir), entry.Name())
		if lock.Abandoned(path, instanceMinAge) {
			_ = os.Remove(path)
		}
	}
}

func instanceEntries(dataDir string) []os.DirEntry {
	entries, _ := os.ReadDir(instancesDir(dataDir))
	return slices.DeleteFunc(entries, func(e os.DirEntry) bool { return filepath.Ext(e.Name()) != ".lock" })
}
