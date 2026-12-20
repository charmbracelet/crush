package cmd

import (
	"encoding/json"
	"net/http"
	"net/url"
	"sync"
	"testing"

	"github.com/charmbracelet/crush/internal/client"
	"github.com/charmbracelet/crush/internal/client/clienttest"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

// TestRequestedPermissionMode covers which permission mode the command line
// asks for: -y, -yy, and --sysadmin always win, --normal overrides
// default_mode, and `crush run` never takes yolo or sysadmin from
// default_mode.
func TestRequestedPermissionMode(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		command string
		args    []string
		want    proto.WorkspacePermissionMode
	}{
		{"interactive leaves it to default_mode", "crush", nil, ""},
		{"interactive -y", "crush", []string{"-y"}, proto.WorkspacePermissionModeYolo},
		{"interactive -yy", "crush", []string{"-yy"}, proto.WorkspacePermissionModeSysadmin},
		{"interactive --sysadmin", "crush", []string{"--sysadmin"}, proto.WorkspacePermissionModeSysadmin},
		{"interactive --normal", "crush", []string{"--normal"}, proto.WorkspacePermissionModeNormal},
		{"interactive --auto", "crush", []string{"--auto"}, proto.WorkspacePermissionModeAuto},
		{"run ignores default_mode", "run", nil, proto.WorkspacePermissionModeNormal},
		{"run -y", "run", []string{"-y"}, proto.WorkspacePermissionModeYolo},
		{"run -yy", "run", []string{"-yy"}, proto.WorkspacePermissionModeSysadmin},
		{"run --sysadmin", "run", []string{"--sysadmin"}, proto.WorkspacePermissionModeSysadmin},
		{"run --auto", "run", []string{"--auto"}, proto.WorkspacePermissionModeAuto},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cmd := &cobra.Command{Use: tt.command}
			cmd.Flags().CountP("yolo", "y", "")
			cmd.Flags().Bool("sysadmin", false, "")
			cmd.Flags().Bool("normal", false, "")
			cmd.Flags().Bool("auto", false, "")
			require.NoError(t, cmd.ParseFlags(tt.args))
			require.Equal(t, tt.want, requestedPermissionMode(cmd))
		})
	}
}

// TestUseCoderAgent covers a headless run joining a server agent: a project
// in plan mode is switched to the coder for the run and back to plan after,
// one already coding is left alone.
func TestUseCoderAgent(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name     string
		main     string
		wantSets []string
	}{
		{"plan mode", config.AgentPlan, []string{config.AgentCoder, config.AgentPlan}},
		{"code mode", config.AgentCoder, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var (
				mu   sync.Mutex
				sets []string
			)
			srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/workspaces/ws/agent":
					require.NoError(t, json.NewEncoder(w).Encode(proto.AgentInfo{MainAgent: tt.main}))
				case "/v1/workspaces/ws/agent/main":
					var req proto.AgentSetMainRequest
					require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
					mu.Lock()
					sets = append(sets, req.AgentID)
					mu.Unlock()
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
				}
			}))
			t.Cleanup(srv.Close)
			u, err := url.Parse(srv.URL)
			require.NoError(t, err)
			c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
			require.NoError(t, err)

			restore, err := useCoderAgent(t.Context(), c, "ws")
			require.NoError(t, err)
			restore()

			mu.Lock()
			defer mu.Unlock()
			require.Equal(t, tt.wantSets, sets)
		})
	}
}
