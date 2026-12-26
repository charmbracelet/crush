//go:build !windows

package shell

import "testing"

func TestNormalizeHomeForPOSIXShell_NoOpOnPOSIX(t *testing.T) {
	env := []string{"HOME=/home/alice", "TERM=xterm"}
	got := normalizeHomeForPOSIXShell(env)
	if len(got) != 2 || got[0] != env[0] || got[1] != env[1] {
		t.Errorf("POSIX HOME should pass through unchanged, got %v", got)
	}
}
