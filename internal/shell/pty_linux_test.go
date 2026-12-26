package shell

import (
	"fmt"
	"runtime"
	"sync"
	"testing"

	"github.com/charmbracelet/x/xpty"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// A new PTY's number was read as 0 when the garbage collector moved the
// goroutine's stack in the middle of it, so the child was started on
// /dev/pts/0, usually a terminal the user works in. It runs alone, as it
// keeps the collector busy.
func TestPTYIsNotAnotherTerminal(t *testing.T) {
	var wg sync.WaitGroup
	done := make(chan struct{})
	wg.Go(func() {
		for {
			select {
			case <-done:
				return
			default:
				runtime.GC()
			}
		}
	})
	defer wg.Wait()
	defer close(done)

	wrong := 0
	for range 2000 {
		growStack(100)
		pty, err := xpty.NewUnixPty(DefaultInteractiveCols, DefaultInteractiveRows)
		if err != nil {
			wrong++
			t.Log(err)
			continue
		}
		var number uint32
		require.NoError(t, pty.Control(func(fd uintptr) {
			number, err = unix.IoctlGetUint32(int(fd), unix.TIOCGPTN)
		}))
		require.NoError(t, err)
		if fmt.Sprintf("/dev/pts/%d", number) != pty.SlaveName() {
			wrong++
		}
		_ = pty.Close()
	}
	require.Zero(t, wrong)
}

// growStack leaves the goroutine a stack larger than it needs, which the
// garbage collector shrinks.
//
//go:noinline
func growStack(depth int) byte {
	var frame [1024]byte
	if depth > 0 {
		frame[depth] = growStack(depth - 1)
	}
	return frame[depth/2]
}
