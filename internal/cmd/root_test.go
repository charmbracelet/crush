package cmd

import (
	"bytes"
	"context"
	"io"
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
		auto     = proto.WorkspacePermissionModeAuto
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
		{"auto", auto, auto, false, false},
		{"auto asked of a normal project", auto, normal, true, false},
		{"normal asked of an auto project", normal, auto, true, false},
		{"default mode is auto", "", auto, false, false},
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
