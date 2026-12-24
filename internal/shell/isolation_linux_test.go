package shell

import (
	"os/exec"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestIsolateProcess_NoPdeathsig guards killing a deliberately detached shell child (`nohup cmd &`) when Crush exits.
func TestIsolateProcess_NoPdeathsig(t *testing.T) {
	t.Parallel()

	var cmd exec.Cmd
	isolateProcess(&cmd)
	require.Zero(t, cmd.SysProcAttr.Pdeathsig)
}
