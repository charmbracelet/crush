package cmd

import (
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"sync/atomic"
)

// softMemoryLimit is the floor of the Go soft memory limit for the
// long-lived TUI and server processes. With only GOGC=100 the heap grows to
// twice its live size before a collection, so a session holding 40 MiB
// keeps 80 MiB of heap mapped. A soft limit makes the collector run earlier
// instead, trading some collections for a smaller footprint.
const softMemoryLimit = 64 << 20

// setSoftMemoryLimit applies softMemoryLimit through set and starts track to
// keep it in step with the heap, and reports whether it did. Only the TUI
// and the server call it: short-lived commands never grow a heap near the
// limit, so it would only cost them CPU. A GOMEMLIMIT or GOGC from the
// environment, including "off", always wins, as the user has tuned the
// collector themselves.
func setSoftMemoryLimit(getenv func(string) string, set func(int64) int64, track func() (stop func())) bool {
	if getenv("GOMEMLIMIT") != "" || getenv("GOGC") != "" {
		return false
	}
	set(softMemoryLimit)
	track()
	return true
}

// memoryLimitFor returns the limit to use given the live heap and the
// runtime memory that is not heap (stacks, GC metadata, and so on). Once
// the live heap nears a fixed limit the collector runs nearly nonstop, which
// cost 6x the CPU in a 160-turn session, so the limit leaves the heap room
// to grow by half its live size. Fragmentation (heap/unused) and free spans
// not yet returned to the OS (heap/free) eat into that room, so collections
// come somewhat more often than under GOGC=50.
func memoryLimitFor(live, nonHeap uint64) int64 {
	return max(softMemoryLimit, int64(nonHeap+live+live/2))
}

// trackMemoryLimit keeps the soft limit at memoryLimitFor the current memory
// use, raising or lowering it after every collection. The TUI and the server
// never stop it; tests call the returned func so they leave no hook running.
func trackMemoryLimit() (stop func()) {
	// The sentinel must stay 16 bytes: smaller pointer-free objects go to
	// the tiny allocator, which packs them into shared blocks, and their
	// finalizers may never run.
	type sentinel struct{ _ [16]byte }
	var stopped atomic.Bool
	var rearm func(*sentinel)
	rearm = func(s *sentinel) {
		if stopped.Load() {
			return
		}
		debug.SetMemoryLimit(memoryLimitFor(readMemoryUse()))
		// Finalizers run once per collection that finds the object
		// unreachable, so re-arming fires this again after the next one.
		runtime.SetFinalizer(s, rearm)
	}
	runtime.SetFinalizer(&sentinel{}, rearm)
	return func() { stopped.Store(true) }
}

// readMemoryUse reports the live heap and the runtime's non-heap memory. It
// runs in a finalizer, where a panic kills the process, so if any metric is
// not a uint64 it reports zero and the limit falls back to the floor.
func readMemoryUse() (live, nonHeap uint64) {
	s := readMetrics(
		"/gc/heap/live:bytes",
		"/memory/classes/total:bytes",
		"/memory/classes/heap/released:bytes",
		"/memory/classes/heap/free:bytes",
		"/memory/classes/heap/objects:bytes",
		"/memory/classes/heap/unused:bytes",
	)
	if s == nil {
		return 0, 0
	}
	heap := s[2] + s[3] + s[4] + s[5]
	if total := s[1]; total > heap {
		nonHeap = total - heap
	}
	return s[0], nonHeap
}

// readMetrics returns the values of runtime metrics, or nil if any of them is
// not a uint64.
func readMetrics(names ...string) []uint64 {
	samples := make([]metrics.Sample, len(names))
	for i, name := range names {
		samples[i].Name = name
	}
	metrics.Read(samples)
	values := make([]uint64, len(names))
	for i, sample := range samples {
		if sample.Value.Kind() != metrics.KindUint64 {
			return nil
		}
		values[i] = sample.Value.Uint64()
	}
	return values
}
