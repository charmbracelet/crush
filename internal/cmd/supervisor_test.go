package cmd

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

// writeFakeSupervisor drops an executable stub at dir/crush-supervisor.
func writeFakeSupervisor(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, supervisorBinaryName)
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755))
	return path
}

// TestServerSpawnTarget_GoDefault guards the untouched path: with no
// CRUSH_SUPERVISOR selection the spawn stays `crush server`.
func TestServerSpawnTarget_GoDefault(t *testing.T) {
	t.Parallel()

	exe, prefix, err := serverSpawnTarget("crush")
	require.NoError(t, err)
	require.Equal(t, "crush", exe)
	require.Equal(t, []string{"server"}, prefix)
}

// TestServerSpawnTarget_GoExplicit is the same guard for the explicit
// go value.
func TestServerSpawnTarget_GoExplicit(t *testing.T) {
	t.Setenv(supervisorEnv, "go")

	exe, prefix, err := serverSpawnTarget("crush")
	require.NoError(t, err)
	require.Equal(t, "crush", exe)
	require.Equal(t, []string{"server"}, prefix)
}

// TestServerSpawnTarget_RustEnvBin covers CRUSH_SUPERVISOR_BIN: the
// spawn execs that binary with no `server` prefix, matching the Rust
// CLI which takes the server flags directly.
func TestServerSpawnTarget_RustEnvBin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("rust is ignored on Windows")
	}
	// Not parallel: it sets env vars the resolver reads.
	bin := filepath.Join(t.TempDir(), "fake-supervisor")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755))
	t.Setenv(supervisorEnv, "rust")
	t.Setenv(supervisorBinEnv, bin)

	exe, prefix, err := serverSpawnTarget("crush")
	require.NoError(t, err)
	require.Equal(t, bin, exe)
	require.Empty(t, prefix, "the supervisor takes server flags directly, no subcommand")
}

// TestServerSpawnTarget_RustSibling covers the fallback when the bin
// override is unset: a crush-supervisor sibling of the crush binary.
func TestServerSpawnTarget_RustSibling(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("rust is ignored on Windows")
	}
	// Not parallel: it sets env vars the resolver reads.
	dir := t.TempDir()
	sibling := writeFakeSupervisor(t, dir)
	t.Setenv(supervisorEnv, "rust")
	t.Setenv(supervisorBinEnv, "")

	exe, prefix, err := serverSpawnTarget(filepath.Join(dir, "crush"))
	require.NoError(t, err)
	require.Equal(t, sibling, exe)
	require.Empty(t, prefix)
}

// TestServerSpawnTarget_RustMissing tells the user to build or install
// the supervisor instead of silently falling back to Go.
func TestServerSpawnTarget_RustMissing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("rust is ignored on Windows")
	}
	// Not parallel: it sets env vars the resolver reads.
	t.Setenv(supervisorEnv, "rust")
	t.Setenv(supervisorBinEnv, "")

	_, _, err := serverSpawnTarget(filepath.Join(t.TempDir(), "crush"))
	require.ErrorContains(t, err, supervisorBinaryName)
	require.ErrorContains(t, err, supervisorBinEnv)
}

// TestServerSpawnTarget_RustBinMissing reports an unusable override
// rather than exec-ing a path that does not exist.
func TestServerSpawnTarget_RustBinMissing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("rust is ignored on Windows")
	}
	// Not parallel: it sets env vars the resolver reads.
	t.Setenv(supervisorEnv, "rust")
	t.Setenv(supervisorBinEnv, filepath.Join(t.TempDir(), "nope"))

	_, _, err := serverSpawnTarget("crush")
	require.ErrorContains(t, err, supervisorBinEnv)
}

// TestResolveSupervisorBinary_RelativeEnvBinAbsolutized guards the
// detached-spawn dir change: a relative CRUSH_SUPERVISOR_BIN must be
// resolved against this process's cwd at resolve time, not against
// the spawned server's directory.
func TestResolveSupervisorBinary_RelativeEnvBinAbsolutized(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("rust is ignored on Windows")
	}
	// Not parallel: it chdirs and sets env vars the resolver reads.
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "fake-supervisor"), []byte("#!/bin/sh\n"), 0o755))
	t.Chdir(dir)
	t.Setenv(supervisorEnv, "rust")
	t.Setenv(supervisorBinEnv, "./fake-supervisor")

	want, err := filepath.Abs("./fake-supervisor")
	require.NoError(t, err)
	got, err := resolveSupervisorBinary("crush")
	require.NoError(t, err)
	require.True(t, filepath.IsAbs(got), "resolved bin must be absolute: %s", got)
	require.Equal(t, want, got)
}

// TestServerSpawnTarget_InvalidValue guards misconfiguration: an
// unknown CRUSH_SUPERVISOR value is an error, not a silent Go spawn.
func TestServerSpawnTarget_InvalidValue(t *testing.T) {
	// Not parallel: it sets env vars the resolver reads.
	t.Setenv(supervisorEnv, "bogus")

	_, _, err := serverSpawnTarget("crush")
	require.ErrorContains(t, err, supervisorEnv)
}

// TestResolveSupervisorMode_WindowsIgnoresRust guards the Windows
// rule: rust is ignored (go mode) with a warning flagged for the
// caller, on every platform the pure function can be exercised.
func TestResolveSupervisorMode_WindowsIgnoresRust(t *testing.T) {
	t.Parallel()

	mode, warn, err := resolveSupervisorMode("windows", "rust")
	require.NoError(t, err)
	require.Equal(t, "go", mode)
	require.True(t, warn, "the caller must slog.Warn about ignoring rust on Windows")

	mode, warn, err = resolveSupervisorMode("linux", "rust")
	require.NoError(t, err)
	require.Equal(t, "rust", mode)
	require.False(t, warn)

	mode, warn, err = resolveSupervisorMode("darwin", "")
	require.NoError(t, err)
	require.Equal(t, "go", mode)
	require.False(t, warn)

	_, _, err = resolveSupervisorMode("linux", "bogus")
	require.ErrorContains(t, err, supervisorEnv)
}

// serverFlagCmd builds a `crush server`-shaped command with the
// flags supervisorExecArgs reads, so the pure argv builder can be
// exercised without the exec path.
func serverFlagCmd(t *testing.T) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{Use: "server"}
	cmd.Flags().String("host", "", "")
	cmd.Flags().String("data-dir", "", "")
	cmd.Flags().Bool("debug", false, "")
	return cmd
}

func setServerFlag(t *testing.T, cmd *cobra.Command, name, value string) {
	t.Helper()
	require.NoError(t, cmd.Flags().Set(name, value))
}

// TestSupervisorExecArgs_ForwardsSetFlags guards the flag forwarding
// maybeExecSupervisor performs before exec: only flags the user
// actually set reach the supervisor, in host, data-dir, debug order.
func TestSupervisorExecArgs_ForwardsSetFlags(t *testing.T) {
	t.Parallel()

	cmd := serverFlagCmd(t)
	setServerFlag(t, cmd, "host", "tcp://127.0.0.1:9")
	setServerFlag(t, cmd, "data-dir", "/tmp/data")
	setServerFlag(t, cmd, "debug", "true")

	require.Equal(t, []string{
		"/bin/crush-supervisor",
		"--host", "tcp://127.0.0.1:9",
		"--data-dir", "/tmp/data",
		"--debug",
	}, supervisorExecArgs(cmd, "/bin/crush-supervisor"))
}

// TestSupervisorExecArgs_OmitsUnsetFlags guards the defaults: an
// untouched `crush server` forwards nothing, so the supervisor's
// own host/data-dir defaults (which mirror Go's) apply.
func TestSupervisorExecArgs_OmitsUnsetFlags(t *testing.T) {
	t.Parallel()

	cmd := serverFlagCmd(t)
	require.Equal(t, []string{"/bin/crush-supervisor"},
		supervisorExecArgs(cmd, "/bin/crush-supervisor"))
}

// TestSupervisorExecArgs_OmitsExplicitDefaults guards the edge where
// the user sets a flag to its default/zero value: --host to the empty
// default is still a change and must forward, while an empty
// --data-dir and a false --debug forward nothing.
func TestSupervisorExecArgs_OmitsExplicitDefaults(t *testing.T) {
	t.Parallel()

	cmd := serverFlagCmd(t)
	setServerFlag(t, cmd, "host", "")
	setServerFlag(t, cmd, "data-dir", "")
	setServerFlag(t, cmd, "debug", "false")

	require.Equal(t, []string{
		"/bin/crush-supervisor",
		"--host", "",
	}, supervisorExecArgs(cmd, "/bin/crush-supervisor"))
}
