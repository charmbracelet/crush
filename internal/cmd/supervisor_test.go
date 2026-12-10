package cmd

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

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
