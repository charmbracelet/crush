//go:build !windows

package lua_test

import (
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

// Reading a pipe waits for a writer and a device may never end. Neither may
// hang the plugin or fill the memory.
func TestSpecialFilesAreRefused(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, syscall.Mkfifo(dir+"/pipe", 0o600))
	ev := eval(t, dir, `
		for _, path in ipairs { "pipe", "/dev/zero", "/dev/tty" } do
			local _, message = crush.fs.read(path)
			local _, other = crush.fs.write(path, "x")
			assert(message == other)
			ev[path] = message
		end`)
	require.Contains(t, ev["pipe"], "pipe is not a file")
	require.Equal(t, "/dev/zero is not a file", ev["/dev/zero"])
}

func TestWatchBelowAFileFails(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, dir+"/file.txt", "")
	ev := eval(t, dir, `ev.watch = { select(2, crush.fs.watch("file.txt/x", print)) }`)
	require.Contains(t, ev["watch"].([]any)[0], "not a directory")
}
