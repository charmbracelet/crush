package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

// TestResolveCwdReturnsAbsolutePath guards a relative --cwd being sent to
// the server, which resolves it against its own working directory.
func TestResolveCwdReturnsAbsolutePath(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(root, "proj", "sub"), 0o755))
	for flag, want := range map[string]string{"sub": "proj/sub", "..": "."} {
		t.Chdir(filepath.Join(root, "proj"))
		cmd := &cobra.Command{}
		cmd.Flags().String("cwd", "", "")
		require.NoError(t, cmd.Flags().Set("cwd", flag))
		got, err := ResolveCwd(cmd)
		require.NoError(t, err)
		require.Equal(t, filepath.Join(root, filepath.FromSlash(want)), got)

		again, err := ResolveCwd(cmd)
		require.NoError(t, err)
		require.Equal(t, got, again, "a second call must not re-resolve the relative flag")
	}
}

func TestClientServerModeEnvDecides(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("CRUSH_GLOBAL_CONFIG", t.TempDir())
	t.Setenv("CRUSH_GLOBAL_DATA", t.TempDir())
	t.Setenv("CRUSH_SERVER_IDLE_TIMEOUT", "")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "crush.json"),
		[]byte(`{"options":{"experimental":{"client_server":true,"server_idle_timeout":7}}}`), 0o644))

	cmd := &cobra.Command{}
	cmd.Flags().String("cwd", "", "")

	t.Setenv("CRUSH_CLIENT_SERVER", "false")
	on, store, err := clientServerMode(cmd)
	require.NoError(t, err)
	require.False(t, on, "the environment must win over the config")
	require.Nil(t, store)
	require.Empty(t, os.Getenv("CRUSH_SERVER_IDLE_TIMEOUT"))

	t.Setenv("CRUSH_CLIENT_SERVER", "true")
	on, store, err = clientServerMode(cmd)
	require.NoError(t, err)
	require.True(t, on)
	require.Nil(t, store)
	require.Equal(t, "7", os.Getenv("CRUSH_SERVER_IDLE_TIMEOUT"))
}

func TestClientServerMetrics(t *testing.T) {
	t.Setenv("CRUSH_DISABLE_METRICS", "")
	t.Setenv("DO_NOT_TRACK", "")
	t.Setenv("CRUSH_DISABLE_PROVIDER_AUTO_UPDATE", "1")
	t.Setenv("CRUSH_GLOBAL_DATA", t.TempDir())
	t.Setenv("CRUSH_DATA_DIR", t.TempDir())
	server := &config.Config{Options: &config.Options{}}
	for _, tc := range []struct {
		name, host, filename, contents string
		enabled                        bool
	}{
		{"default", remoteHost, "crush.json", "{}", true},
		{"client option", remoteHost, "crushrc", "option metrics false", false},
		{"client export", remoteHost, "crushrc", "export DO_NOT_TRACK=1", false},
		{"client env", remoteHost, "crush.json", `{"env":{"CRUSH_DISABLE_METRICS":"true"}}`, false},
		{"client env off", remoteHost, "crush.json", `{"env":{"DO_NOT_TRACK":"0"}}`, true},
		{"unresolved", remoteHost, "crush.json", `{"env":{"DO_NOT_TRACK":"$LOCAL_SETTING"}}`, false},
		{"unreadable", remoteHost, "crush.json", "{", false},
		{"config selects server", "", "crush.json", `{"options":{"experimental":{"client_server":true},"disable_metrics":true}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			t.Setenv("CRUSH_GLOBAL_CONFIG", dir)
			t.Setenv("CRUSH_CLIENT_SERVER", "")
			require.NoError(t, os.WriteFile(filepath.Join(dir, tc.filename), []byte(tc.contents), 0o600))
			cwd := t.TempDir()
			if tc.host != "" {
				cwd = filepath.Join(cwd, "only-on-server")
			}
			cmd := cmdWithCwd(t, cwd, tc.host)
			cmd.SetContext(t.Context())
			on, _, err := clientServerMode(cmd)
			require.NoError(t, err)
			require.True(t, on)
			require.Equal(t, tc.enabled, shouldEnableClientMetrics(cmd.Context(), server))
			require.Empty(t, os.Getenv("CRUSH_DISABLE_METRICS"))
			require.Empty(t, os.Getenv("DO_NOT_TRACK"))
			require.True(t, shouldEnableClientMetrics(t.Context(), server))
		})
	}
	require.False(t, shouldEnableClientMetrics(t.Context(), nil))
	require.False(t, shouldEnableClientMetrics(t.Context(), &config.Config{}))
	server.Options.DisableMetrics = true
	require.False(t, shouldEnableClientMetrics(t.Context(), server))
	server.Options.DisableMetrics = false
	t.Setenv("DO_NOT_TRACK", "1")
	require.False(t, shouldEnableClientMetrics(t.Context(), server))
}
