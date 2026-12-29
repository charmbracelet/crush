package cmd

import (
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/pprof"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	crushlog "github.com/charmbracelet/crush/internal/log"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

// heapProfiles returns the names of the profiles in dir, oldest first.
func heapProfiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if !os.IsNotExist(err) {
		require.NoError(t, err)
	}
	var names []string
	for _, entry := range entries {
		require.NotContains(t, entry.Name(), "partial", "a partial profile was left behind")
		if strings.HasPrefix(entry.Name(), heapProfilePrefix) {
			names = append(names, entry.Name())
		}
	}
	return names
}

// TestWatchHeap runs the real loop and threshold against a made up use.
func TestWatchHeap(t *testing.T) {
	t.Parallel()

	logs := filepath.Join(t.TempDir(), "logs")
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var hasDir atomic.Bool
		var use atomic.Uint64
		p := newHeapProfiler()
		p.dir = func() string {
			if !hasDir.Load() {
				return ""
			}
			return logs
		}
		p.use = use.Load
		go watchHeap(ctx, p)
		after := func(gib float64) int {
			use.Store(uint64(gib * (1 << 30)))
			time.Sleep(heapProfileInterval)
			synctest.Wait()
			return len(heapProfiles(t, logs))
		}
		require.Equal(t, 0, after(0.99))
		require.Equal(t, 0, after(1), "there is no log folder yet")
		hasDir.Store(true)
		require.Equal(t, 1, after(1))
		require.Equal(t, 1, after(1.99))
		require.Equal(t, 1, after(0.5))
		require.Equal(t, 2, after(2))
		require.Equal(t, 3, after(17), "a jump past several doublings writes one")
		require.Equal(t, 3, after(31))
		require.Equal(t, 4, after(32))
		for gib := 64.0; gib < 1<<20; gib *= 2 {
			after(gib)
		}
		require.Equal(t, maxHeapProfiles, after(0), "old profiles are pruned")
	})
}

func TestHeapProfilerRetriesFailedWrite(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "logs")
	require.NoError(t, os.WriteFile(dir, nil, 0o600))
	p := newHeapProfiler()
	p.dir = func() string { return dir }
	p.use = func() uint64 { return heapProfileThreshold }
	start := time.Now()
	p.check(start)
	require.Equal(t, start, p.failedAt)

	require.NoError(t, os.Remove(dir))
	p.check(start.Add(heapProfileRetry - time.Second))
	require.Empty(t, heapProfiles(t, dir), "it waits before trying again")
	p.check(start.Add(heapProfileRetry))
	require.Len(t, heapProfiles(t, dir), 1)
	require.Zero(t, p.failedAt)
}

var heapProfileBallast []byte

//go:noinline
func growHeapProfileBallast() { heapProfileBallast = make([]byte, 64<<20) }

// TestHeapProfileHasFreshAllocations checks that a profile shows memory
// allocated since the last collection, which is what a sudden jump is.
func TestHeapProfileHasFreshAllocations(t *testing.T) {
	// Settle what earlier tests did, then keep the runtime from collecting on
	// its own between the allocation and the profile.
	runtime.GC()
	runtime.GC()
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	defer debug.SetMemoryLimit(debug.SetMemoryLimit(math.MaxInt64))
	growHeapProfileBallast()
	path, err := writeHeapProfile(t.TempDir(), time.Now())
	require.NoError(t, err)
	require.FileExists(t, path)

	// The runtime's own view of the data that the profile was written from.
	records := make([]runtime.MemProfileRecord, 100_000)
	n, ok := runtime.MemProfile(records, false)
	require.True(t, ok)
	var seen int64
	for _, record := range records[:n] {
		frames := runtime.CallersFrames(record.Stack())
		for frame, more := frames.Next(); ; frame, more = frames.Next() {
			if strings.HasSuffix(frame.Function, ".growHeapProfileBallast") {
				seen += record.InUseBytes()
			}
			if !more {
				break
			}
		}
	}
	runtime.KeepAlive(heapProfileBallast)
	heapProfileBallast = nil
	require.GreaterOrEqual(t, seen, int64(64<<20))
}

func TestPruneHeapProfiles(t *testing.T) {
	t.Parallel()

	// Brackets mean something in a glob.
	dir := filepath.Join(t.TempDir(), "[id]")
	require.NoError(t, os.Mkdir(dir, 0o700))
	touch := func(name string) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, nil, 0o600))
		return path
	}
	log := touch("crush.log")
	var names []string
	for i := range maxHeapProfiles + 3 {
		names = append(names, filepath.Base(touch("heap-2026010"+string(rune('a'+i))+"-1.pb.gz")))
	}
	stale, active := touch(partialHeapProfilePrefix+"1"), touch(partialHeapProfilePrefix+"2")
	now := time.Now()
	require.NoError(t, os.Chtimes(stale, now, now.Add(-2*time.Hour)))
	pruneHeapProfiles(dir, names[len(names)-1], now)
	require.NoFileExists(t, stale)
	require.FileExists(t, active, "another process may be writing it")
	require.NoError(t, os.Remove(active))
	require.Equal(t, names[3:], heapProfiles(t, dir), "the newest are kept")

	// The clock went back, so the new profile sorts first.
	early := touch("heap-20250101-1.pb.gz")
	pruneHeapProfiles(dir, early, now)
	left := heapProfiles(t, dir)
	require.Len(t, left, maxHeapProfiles)
	require.Equal(t, filepath.Base(early), left[0])
	require.FileExists(t, log)
}

func TestHeldMemory(t *testing.T) {
	// Hand memory back to the system, which must not count.
	growHeapProfileBallast()
	heapProfileBallast = nil
	debug.FreeOSMemory()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	require.Greater(t, m.HeapReleased, uint64(48<<20))
	require.InDelta(t, m.Sys-m.HeapReleased, heldMemory(), 16<<20)
}

// TestEveryCommandWatchesHeap checks that the hook that runs before every
// command starts the watcher, and that it ends with the command.
func TestEveryCommandWatchesHeap(t *testing.T) {
	watching := func() bool {
		var stacks strings.Builder
		require.NoError(t, pprof.Lookup("goroutine").WriteTo(&stacks, 2))
		return strings.Contains(stacks.String(), "cmd.watchHeap(")
	}
	require.False(t, watching())

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	parent, cmd := &cobra.Command{Use: "crush"}, &cobra.Command{Use: "any"}
	parent.AddCommand(cmd)
	cmd.SetContext(ctx)
	require.NoError(t, rootCmd.PersistentPreRunE(cmd, nil))
	require.Eventually(t, watching, 5*time.Second, time.Millisecond)
	cancel()
	require.Eventually(t, func() bool { return !watching() }, 5*time.Second, time.Millisecond)
}

// TestHeapProfilerWritesNextToLog runs in a child process, as logging is set
// up once per process.
func TestHeapProfilerWritesNextToLog(t *testing.T) {
	if dir := os.Getenv("CRUSH_HEAP_TEST_DIR"); dir != "" {
		p := newHeapProfiler()
		require.Empty(t, p.dir())
		crushlog.Setup(filepath.Join(dir, "crush.log"), false)
		p.use = func() uint64 { return heapProfileThreshold }
		p.check(time.Now())
		return
	}
	dir := t.TempDir()
	exe, err := os.Executable()
	require.NoError(t, err)
	child := exec.CommandContext(t.Context(), exe, "-test.run=^TestHeapProfilerWritesNextToLog$")
	child.Env = append(os.Environ(), "CRUSH_HEAP_TEST_DIR="+dir)
	out, err := child.CombinedOutput()
	require.NoError(t, err, string(out))
	require.Len(t, heapProfiles(t, dir), 1)
	log, err := os.ReadFile(filepath.Join(dir, "crush.log"))
	require.NoError(t, err)
	require.Contains(t, string(log), "Memory use is high")
}
