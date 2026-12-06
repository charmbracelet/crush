//go:build noq

package shell

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestJQ_NotRegistered verifies that the jq builtin is absent under the
// noq build tag, so dispatch falls through to a system jq binary.
func TestJQ_NotRegistered(t *testing.T) {
	if _, ok := builtins["jq"]; ok {
		t.Fatal("jq builtin is registered under the noq tag; want it absent")
	}
}

// TestJQ_FallsThroughToSystem verifies that, with no builtin registered,
// a jq invocation is served by the system jq binary on PATH. It skips
// when no system jq is available.
func TestJQ_FallsThroughToSystem(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skipf("system jq not in PATH: %v", err)
	}

	var stdout bytes.Buffer
	err := Run(t.Context(), RunOptions{
		Command: `echo '{"a":1}' | jq .a`,
		Cwd:     t.TempDir(),
		Env:     os.Environ(),
		Stdout:  &stdout,
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	got := strings.ReplaceAll(stdout.String(), "\r\n", "\n")
	if got != "1\n" {
		t.Fatalf("stdout = %q, want %q", got, "1\n")
	}
}
