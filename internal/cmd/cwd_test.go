package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func cmdWithCwd(t testing.TB, cwd string) *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Flags().StringP("cwd", "c", "", "Current working directory")
	if cwd != "" {
		require.NoError(t, cmd.Flags().Set("cwd", cwd))
	}
	return cmd
}

func TestResolveClientCwd_NoLocalDirectoryRequired(t *testing.T) {
	t.Parallel()

	before, err := os.Getwd()
	require.NoError(t, err)

	cwd, err := resolveClientCwd(cmdWithCwd(t, "/definitely/not/here/proj"))
	require.NoError(t, err, "a server-side path must not require local existence")
	require.Equal(t, "/definitely/not/here/proj", cwd)

	after, err := os.Getwd()
	require.NoError(t, err)
	require.Equal(t, before, after, "the client process must not be chdirred")
}

func TestResolveClientCwd_RelativeMadeAbsolute(t *testing.T) {
	t.Parallel()

	cwd, err := resolveClientCwd(cmdWithCwd(t, "some/rel/path"))
	require.NoError(t, err)
	wd, err := os.Getwd()
	require.NoError(t, err)
	require.Equal(t, filepath.Join(wd, "some/rel/path"), cwd)
}

func TestResolveClientCwd_DefaultsToProcessCwd(t *testing.T) {
	t.Parallel()

	cwd, err := resolveClientCwd(cmdWithCwd(t, ""))
	require.NoError(t, err)
	wd, err := os.Getwd()
	require.NoError(t, err)
	require.Equal(t, wd, cwd)
}

func TestResolveCwd_StillRequiresLocalDirectory(t *testing.T) {
	t.Parallel()

	_, err := ResolveCwd(cmdWithCwd(t, "/definitely/not/here/proj"))
	require.Error(t, err, "local mode resolves --cwd through the filesystem")
}

func TestClientServerModeDoesNotRequireLocalDirectory(t *testing.T) {
	t.Setenv("CRUSH_CLIENT_SERVER", "1")
	t.Setenv("CRUSH_GLOBAL_CONFIG", t.TempDir())
	t.Setenv("CRUSH_GLOBAL_DATA", t.TempDir())

	before, err := os.Getwd()
	require.NoError(t, err)

	cmd := &cobra.Command{}
	cmd.Flags().String("cwd", "", "")
	cmd.Flags().String("host", "", "")
	require.NoError(t, cmd.Flags().Set("cwd", "/definitely/not/here/remote"))

	on, _, err := clientServerMode(cmd)
	require.NoError(t, err, "client mode must not chdir into the server's path")
	require.True(t, on)

	after, err := os.Getwd()
	require.NoError(t, err)
	require.Equal(t, before, after)
}
