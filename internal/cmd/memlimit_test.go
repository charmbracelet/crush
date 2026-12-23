package cmd

import (
	"math"
	"runtime"
	"runtime/debug"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSetSoftMemoryLimit(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		env       map[string]string
		wantLimit int64
	}{
		{"default", nil, softMemoryLimit},
		{"GOMEMLIMIT", map[string]string{"GOMEMLIMIT": "1GiB"}, 0},
		{"GOMEMLIMIT off", map[string]string{"GOMEMLIMIT": "off"}, 0},
		{"GOGC", map[string]string{"GOGC": "200"}, 0},
		{"GOGC off", map[string]string{"GOGC": "off"}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var got int64
			var tracked bool
			applied := setSoftMemoryLimit(
				func(key string) string { return tc.env[key] },
				func(n int64) int64 {
					got = n
					return math.MaxInt64
				},
				func() func() {
					tracked = true
					return func() {}
				},
			)
			require.Equal(t, tc.wantLimit, got)
			require.Equal(t, tc.wantLimit != 0, applied)
			require.Equal(t, applied, tracked)
		})
	}
}

func TestMemoryLimitFor(t *testing.T) {
	t.Parallel()

	const mib = 1 << 20
	// A small heap gets the floor.
	require.Equal(t, int64(softMemoryLimit), memoryLimitFor(20*mib, 15*mib))
	// A heap near the floor still gets half its size to grow into.
	require.Equal(t, int64(15*mib+57*mib+28*mib+mib/2), memoryLimitFor(57*mib, 15*mib))
}

// TestTrackMemoryLimit checks that the hook moves the runtime limit after a
// collection and that stopping it leaves nothing behind: a hook left armed
// would reset whatever limit the rest of the test binary runs under.
func TestTrackMemoryLimit(t *testing.T) {
	prev := debug.SetMemoryLimit(math.MaxInt64)
	t.Cleanup(func() { debug.SetMemoryLimit(prev) })

	stop := trackMemoryLimit()
	require.Eventually(t, func() bool {
		runtime.GC()
		return debug.SetMemoryLimit(-1) < math.MaxInt64
	}, 5*time.Second, 10*time.Millisecond)
	require.GreaterOrEqual(t, debug.SetMemoryLimit(-1), int64(softMemoryLimit))

	stop()
	requireNoMemoryLimitHook(t)
}

// requireNoMemoryLimitHook fails if a trackMemoryLimit hook still resets the
// limit after collections.
func requireNoMemoryLimitHook(t *testing.T) {
	t.Helper()
	// Let a finalizer queued before the hook stopped run first.
	for range 3 {
		runtime.GC()
		time.Sleep(10 * time.Millisecond)
	}
	debug.SetMemoryLimit(math.MaxInt64)
	for range 3 {
		runtime.GC()
		time.Sleep(10 * time.Millisecond)
	}
	require.Equal(t, int64(math.MaxInt64), debug.SetMemoryLimit(-1), "a memory limit hook is still armed")
}
