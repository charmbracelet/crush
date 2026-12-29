package cmd

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"strings"
	"time"

	crushlog "github.com/charmbracelet/crush/internal/log"
)

const (
	// heapProfileThreshold is the memory use that writes the first profile. A
	// healthy session stays far below it.
	heapProfileThreshold = 1 << 30
	heapProfileInterval  = 10 * time.Second
	// heapProfileRetry spaces out attempts after a failed one, as each forces
	// a collection of a heap that is already large.
	heapProfileRetry = time.Minute
	maxHeapProfiles  = 10

	heapProfilePrefix = "heap-"
	heapProfileSuffix = ".pb.gz"
	// partialHeapProfilePrefix names profiles that are still being written.
	partialHeapProfilePrefix = "partial-heap-"
)

// heapProfiler writes a heap profile when memory use passes a threshold, so a
// process that balloons after hours leaves behind what held the memory.
type heapProfiler struct {
	// dir returns the folder for profiles, or "" while there is none.
	dir func() string
	// use returns the memory the process holds.
	use func() uint64
	// threshold doubles past the use of each profile written.
	threshold uint64
	// failedAt is when the last attempt failed, zero if it did not.
	failedAt time.Time
}

// newHeapProfiler returns a profiler that writes next to the log.
func newHeapProfiler() *heapProfiler {
	return &heapProfiler{dir: crushlog.Dir, use: heldMemory, threshold: heapProfileThreshold}
}

// watchHeap checks the memory use until ctx is done.
func watchHeap(ctx context.Context, p *heapProfiler) {
	ticker := time.NewTicker(heapProfileInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			p.check(now)
		}
	}
}

// check writes a profile if the memory use has reached the threshold.
func (p *heapProfiler) check(now time.Time) {
	use, dir := p.use(), p.dir()
	if use < p.threshold || dir == "" || now.Sub(p.failedAt) < heapProfileRetry {
		return
	}
	path, err := writeHeapProfile(dir, now)
	if err != nil {
		if p.failedAt.IsZero() {
			slog.Error("Failed to write a heap profile", "memory_mb", use>>20, "error", err)
		}
		p.failedAt = now
		return
	}
	p.failedAt = time.Time{}
	for p.threshold <= use {
		p.threshold *= 2
	}
	pruneHeapProfiles(dir, path, now)

	// Little of it live means that the rest was garbage, not a leak.
	var live uint64
	if m := readMetrics("/gc/heap/live:bytes"); m != nil {
		live = m[0]
	}
	slog.Warn("Memory use is high, wrote a heap profile", "memory_mb", use>>20, "live_mb", live>>20, "path", path)
}

// heldMemory returns the memory the Go runtime holds from the system. It
// leaves out what is mapped outside of Go, such as by SQLite.
func heldMemory() uint64 {
	m := readMetrics("/memory/classes/total:bytes", "/memory/classes/heap/released:bytes")
	if m == nil {
		return 0
	}
	return m[0] - m[1]
}

// writeHeapProfile writes a heap profile to dir and returns its path.
func writeHeapProfile(dir string, now time.Time) (path string, err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// A name of its own until it is complete, as the process may be killed.
	f, err := os.CreateTemp(dir, partialHeapProfilePrefix+"*")
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(f.Name())
		}
	}()
	runtime.GC() // A profile only covers up to the last collection.
	if err := pprof.Lookup("heap").WriteTo(f, 0); err != nil {
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	name := fmt.Sprintf("%s%s-%d%s", heapProfilePrefix, now.UTC().Format("20060102T150405.000"), os.Getpid(), heapProfileSuffix)
	path = filepath.Join(dir, name)
	return path, os.Rename(f.Name(), path)
}

// pruneHeapProfiles removes the oldest profiles in dir beyond
// [maxHeapProfiles], but never keep, which sorts as old if the clock was set
// back. It also removes what a process killed while writing left behind.
func pruneHeapProfiles(dir, keep string, now time.Time) {
	entries, _ := os.ReadDir(dir) // Sorted by name, which starts with the time.
	var old []string
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, partialHeapProfilePrefix) {
			if info, err := entry.Info(); err == nil && now.Sub(info.ModTime()) > time.Hour {
				_ = os.Remove(filepath.Join(dir, name))
			}
			continue
		}
		if strings.HasPrefix(name, heapProfilePrefix) && strings.HasSuffix(name, heapProfileSuffix) && name != filepath.Base(keep) {
			old = append(old, name)
		}
	}
	for _, name := range old[:max(0, len(old)-(maxHeapProfiles-1))] {
		_ = os.Remove(filepath.Join(dir, name))
	}
}
