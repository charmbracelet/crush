package cmd

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/proto"
	"github.com/stretchr/testify/require"
)

func TestHasTerminal(t *testing.T) {
	t.Parallel()

	const stdin, stdout uintptr = 0, 1
	tests := []struct {
		name      string
		terminals map[uintptr]bool
		want      bool
	}{
		{"both terminals", map[uintptr]bool{stdin: true, stdout: true}, true},
		{"piped stdin", map[uintptr]bool{stdout: true}, true},
		{"redirected stdout", map[uintptr]bool{stdin: true}, true},
		{"no terminal", map[uintptr]bool{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			isTerminal := func(fd uintptr) bool { return tt.terminals[fd] }
			require.Equal(t, tt.want, hasTerminal(isTerminal, stdin, stdout))
		})
	}
}

// TestWarnPermissionMode covers the permission mode warnings in client/server
// mode, where a project the server already has open keeps its mode: -yy must
// not claim sysadmin mode it did not get, and a project an earlier client
// left in sysadmin mode must not run that way without a word.
func TestWarnPermissionMode(t *testing.T) {
	t.Parallel()

	const (
		normal   = proto.WorkspacePermissionModeNormal
		yolo     = proto.WorkspacePermissionModeYolo
		sysadmin = proto.WorkspacePermissionModeSysadmin
	)
	tests := []struct {
		name              string
		requested, actual proto.WorkspacePermissionMode
		wantKept          bool
		wantSysadmin      bool
	}{
		{"normal", normal, normal, false, false},
		{"sysadmin granted", sysadmin, sysadmin, false, true},
		{"sysadmin left by another client", normal, sysadmin, true, true},
		{"sysadmin asked of a normal project", sysadmin, normal, true, false},
		{"yolo asked of a normal project", yolo, normal, true, false},
		{"server too old to report the mode", sysadmin, "", false, true},
		{"default mode left to the server", "", yolo, false, false},
		{"default mode is sysadmin", "", sysadmin, false, true},
		{"default mode on a server too old to report it", "", "", false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var out bytes.Buffer
			warnPermissionMode(&out, tt.requested, tt.actual)
			require.Equal(t, tt.wantKept, bytes.Contains(out.Bytes(), []byte("already open on the server")), out.String())
			require.Equal(t, tt.wantSysadmin, bytes.Contains(out.Bytes(), []byte(sysadminModeWarning)), out.String())
		})
	}
}

// TestMaybePrependStdin covers piped and redirected stdin handling, including
// returning promptly when the context is cancelled while reading an open pipe.
func TestMaybePrependStdin(t *testing.T) {
	t.Parallel()

	t.Run("open pipe cancelled context", func(t *testing.T) {
		t.Parallel()

		r, w, err := os.Pipe()
		require.NoError(t, err)
		t.Cleanup(func() {
			// Close the writer first so the blocked io.ReadAll goroutine
			// receives EOF and exits before closing the read end.
			_ = w.Close()
			_ = r.Close()
		})

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		type result struct {
			got string
			err error
		}
		done := make(chan result, 1)
		go func() {
			got, err := maybePrependStdin(ctx, "Say hello.", r)
			done <- result{got: got, err: err}
		}()

		timer := time.AfterFunc(20*time.Millisecond, cancel)
		defer timer.Stop()

		select {
		case res := <-done:
			require.ErrorIs(t, res.err, context.Canceled)
		case <-time.After(2 * time.Second):
			t.Fatal("maybePrependStdin hung on open pipe after context cancellation")
		}
	})

	t.Run("open pipe pre-cancelled context", func(t *testing.T) {
		t.Parallel()

		r, w, err := os.Pipe()
		require.NoError(t, err)
		t.Cleanup(func() {
			_ = w.Close()
			_ = r.Close()
		})

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		done := make(chan error, 1)
		go func() {
			_, err := maybePrependStdin(ctx, "Say hello.", r)
			done <- err
		}()

		select {
		case err := <-done:
			require.ErrorIs(t, err, context.Canceled)
		case <-time.After(2 * time.Second):
			t.Fatal("maybePrependStdin hung on open pipe with pre-cancelled context")
		}
	})

	t.Run("pipe with data then EOF", func(t *testing.T) {
		t.Parallel()

		r, w, err := os.Pipe()
		require.NoError(t, err)
		t.Cleanup(func() {
			_ = w.Close()
			_ = r.Close()
		})

		_, err = w.WriteString("piped input")
		require.NoError(t, err)
		require.NoError(t, w.Close())

		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()

		got, err := maybePrependStdin(ctx, "Say hello.", r)
		require.NoError(t, err)
		require.Equal(t, "piped input\n\nSay hello.", got)
	})

	t.Run("empty pipe EOF", func(t *testing.T) {
		t.Parallel()

		r, w, err := os.Pipe()
		require.NoError(t, err)
		t.Cleanup(func() {
			_ = w.Close()
			_ = r.Close()
		})

		require.NoError(t, w.Close())

		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()

		got, err := maybePrependStdin(ctx, "Say hello.", r)
		require.NoError(t, err)
		require.Equal(t, "\n\nSay hello.", got)
	})

	t.Run("regular file", func(t *testing.T) {
		t.Parallel()

		path := filepath.Join(t.TempDir(), "input.txt")
		require.NoError(t, os.WriteFile(path, []byte("file data"), 0o644))

		f, err := os.Open(path)
		require.NoError(t, err)
		t.Cleanup(func() { _ = f.Close() })

		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()

		got, err := maybePrependStdin(ctx, "Summarize", f)
		require.NoError(t, err)
		require.Equal(t, "file data\n\nSummarize", got)
	})

	t.Run("non-pipe non-regular file", func(t *testing.T) {
		t.Parallel()

		f, err := os.Open(os.DevNull)
		require.NoError(t, err)
		t.Cleanup(func() { _ = f.Close() })

		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()

		got, err := maybePrependStdin(ctx, "Say hello.", f)
		require.NoError(t, err)
		require.Equal(t, "Say hello.", got)
	})
}

func TestReadAllContext(t *testing.T) {
	t.Parallel()

	t.Run("reads until EOF", func(t *testing.T) {
		t.Parallel()
		bts, err := readAllContext(t.Context(), strings.NewReader("hello"))
		require.NoError(t, err)
		require.Equal(t, "hello", string(bts))
	})

	t.Run("stops when the context is done", func(t *testing.T) {
		t.Parallel()
		pr, pw := io.Pipe()
		t.Cleanup(func() { _ = pw.Close() })

		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(10*time.Millisecond, cancel)

		_, err := readAllContext(ctx, pr)
		require.ErrorIs(t, err, context.Canceled)
	})
}
