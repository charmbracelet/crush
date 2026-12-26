package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

const (
	remoteHost = "tcp://example.com:4096"
	localHost  = "unix:///tmp/crush-test.sock"
)

func cmdWithCwd(t testing.TB, cwd, host string) *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Flags().StringP("cwd", "c", "", "Current working directory")
	cmd.Flags().String("host", "", "")
	if cwd != "" {
		require.NoError(t, cmd.Flags().Set("cwd", cwd))
	}
	if host != "" {
		require.NoError(t, cmd.Flags().Set("host", host))
	}
	return cmd
}

func TestResolveClientCwd_NoLocalDirectoryRequired(t *testing.T) {
	t.Parallel()

	before, err := os.Getwd()
	require.NoError(t, err)

	cwd, err := resolveClientCwd(cmdWithCwd(t, "/definitely/not/here/proj", remoteHost))
	require.NoError(t, err, "a remote server's path must not require local existence")
	want, err := filepath.Abs("/definitely/not/here/proj")
	require.NoError(t, err)
	require.Equal(t, want, cwd)

	after, err := os.Getwd()
	require.NoError(t, err)
	require.Equal(t, before, after, "the client process must not be chdirred")
}

func TestResolveClientCwd_RelativeMadeAbsolute(t *testing.T) {
	t.Parallel()

	cwd, err := resolveClientCwd(cmdWithCwd(t, "some/rel/path", remoteHost))
	require.NoError(t, err)
	wd, err := os.Getwd()
	require.NoError(t, err)
	require.Equal(t, filepath.Join(wd, "some/rel/path"), cwd)
}

func TestResolveClientCwd_LocalServerRequiresDirectory(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(t.TempDir())
	cwd, err := resolveClientCwd(cmdWithCwd(t, dir, localHost))
	require.NoError(t, err)
	require.Equal(t, dir, cwd)
	wd, err := os.Getwd()
	require.NoError(t, err)
	wantWd, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	gotWd, err := filepath.EvalSymlinks(wd)
	require.NoError(t, err)
	require.Equal(t, wantWd, gotWd, "a local server's client works in --cwd like local mode")

	_, err = resolveClientCwd(cmdWithCwd(t, filepath.Join(dir, "missing"), localHost))
	require.Error(t, err, "a typo must fail when the server is local")

	file := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(file, nil, 0o644))
	_, err = resolveClientCwd(cmdWithCwd(t, file, localHost))
	require.Error(t, err)
}

func TestResolveClientCwd_DefaultsToProcessCwd(t *testing.T) {
	t.Parallel()

	cwd, err := resolveClientCwd(cmdWithCwd(t, "", remoteHost))
	require.NoError(t, err)
	wd, err := os.Getwd()
	require.NoError(t, err)
	require.Equal(t, wd, cwd)
}

func TestResolveCwd_StillRequiresLocalDirectory(t *testing.T) {
	t.Parallel()

	_, err := ResolveCwd(cmdWithCwd(t, "/definitely/not/here/proj", ""))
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
	require.NoError(t, cmd.Flags().Set("host", remoteHost))

	on, _, err := clientServerMode(cmd)
	require.NoError(t, err, "client mode must not chdir into the server's path")
	require.True(t, on)

	after, err := os.Getwd()
	require.NoError(t, err)
	require.Equal(t, before, after)
}
