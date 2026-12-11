package shell

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIsStatic(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"go test ./...", "ls -la && echo done", "grep -r 'foo bar' . | head", "echo hi > out.txt"} {
		require.True(t, IsStatic(command), command)
	}
	for _, command := range []string{"echo $HOME", "rm -rf $(pwd)", "cat <(ls)", "echo $((1+2))", "eval ls", ". ./env.sh", "f() { ls; }; f", "exec rm x", "command rm x", "unterminated '"} {
		require.False(t, IsStatic(command), command)
	}
}
