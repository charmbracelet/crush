package mcp

import (
	"syscall"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// TestCreateTransport_StdioPdeathsig pins that a stdio MCP server is killed if Crush dies, so a crashed server does not orphan it.
func TestCreateTransport_StdioPdeathsig(t *testing.T) {
	t.Parallel()

	m := config.MCPConfig{Type: config.MCPStdio, Command: "echo", Args: []string{"hi"}}
	tr, _, err := createTransport(t.Context(), nil, "test", m, shellResolverWithPath(t, nil))
	require.NoError(t, err)

	ct, ok := tr.(*mcp.CommandTransport)
	require.True(t, ok, "expected CommandTransport, got %T", tr)
	require.Equal(t, syscall.SIGKILL, ct.Command.SysProcAttr.Pdeathsig)
}
