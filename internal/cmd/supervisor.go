package cmd

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"
)

// supervisorEnv selects the server implementation: "go" (the default
// when unset) or "rust" for the Rust execution supervisor binary.
const supervisorEnv = "CRUSH_SUPERVISOR"

// supervisorBinEnv overrides where the Rust supervisor binary is found.
const supervisorBinEnv = "CRUSH_SUPERVISOR_BIN"

// supervisorBinaryName is the Rust supervisor executable, looked for
// next to the crush executable when CRUSH_SUPERVISOR_BIN is unset.
const supervisorBinaryName = "crush-supervisor"

// resolveSupervisorMode maps a CRUSH_SUPERVISOR value to the server
// implementation to run on goos. The rust value is unsupported on
// Windows and falls back to go, reported via warnWindows so the
// caller can log it.
func resolveSupervisorMode(goos, value string) (mode string, warnWindows bool, err error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "go":
		return "go", false, nil
	case "rust":
		if goos == "windows" {
			return "go", true, nil
		}
		return "rust", false, nil
	default:
		return "", false, fmt.Errorf(
			"invalid %s value %q: want \"go\" or \"rust\"", supervisorEnv, value)
	}
}

// supervisorMode resolves the current CRUSH_SUPERVISOR selection.
func supervisorMode() (string, error) {
	mode, warnWindows, err := resolveSupervisorMode(runtime.GOOS, os.Getenv(supervisorEnv))
	if err != nil {
		return "", err
	}
	if warnWindows {
		slog.Warn("Ignoring CRUSH_SUPERVISOR=rust on Windows; using the Go server")
	}
	return mode, nil
}

// resolveSupervisorBinary finds the Rust supervisor executable: the
// CRUSH_SUPERVISOR_BIN override when set, otherwise a crush-supervisor
// sibling of the crush executable at rawExe.
func resolveSupervisorBinary(rawExe string) (string, error) {
	if bin := os.Getenv(supervisorBinEnv); bin != "" {
		// Absolutize against this process's cwd now: a detached
		// spawn changes Dir, so a relative override would resolve
		// against the server's directory instead of the caller's.
		absBin, err := filepath.Abs(bin)
		if err != nil {
			return "", fmt.Errorf(
				"%s=%s is not usable (%v): build or install the Rust supervisor there, or unset %s",
				supervisorBinEnv, bin, err, supervisorBinEnv)
		}
		if _, err := os.Stat(absBin); err != nil {
			return "", fmt.Errorf(
				"%s=%s is not usable (%v): build or install the Rust supervisor there, or unset %s",
				supervisorBinEnv, bin, err, supervisorBinEnv)
		}
		return absBin, nil
	}
	sibling := filepath.Join(filepath.Dir(rawExe), supervisorBinaryName)
	if _, err := os.Stat(sibling); err == nil {
		return sibling, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("failed to stat %s: %v", sibling, err)
	}
	return "", fmt.Errorf(
		"Rust supervisor not found: no %s sibling next to the crush executable (%s) and %s is unset: build or install crush-supervisor there, or set %s",
		supervisorBinaryName, sibling, supervisorBinEnv, supervisorBinEnv)
}

// serverSpawnTarget returns the executable and argv prefix a detached
// server spawn should run. The Go server keeps today's `crush server`
// invocation; the Rust supervisor takes the server flags directly.
func serverSpawnTarget(rawExe string) (exe string, prefix []string, err error) {
	mode, err := supervisorMode()
	if err != nil {
		return "", nil, err
	}
	if mode != "rust" {
		return rawExe, []string{"server"}, nil
	}
	bin, err := resolveSupervisorBinary(rawExe)
	if err != nil {
		return "", nil, err
	}
	return bin, nil, nil
}

// maybeExecSupervisor replaces this process with the Rust supervisor
// when CRUSH_SUPERVISOR=rust, so `crush server` runs the supervisor
// with the same flags. It reports whether the selection was handled;
// handled=false means the caller runs the Go server as today.
func maybeExecSupervisor(cmd *cobra.Command) (bool, error) {
	mode, err := supervisorMode()
	if err != nil {
		return true, err
	}
	if mode != "rust" {
		return false, nil
	}
	rawExe, err := os.Executable()
	if err != nil {
		return true, fmt.Errorf("failed to get executable path: %v", err)
	}
	bin, err := resolveSupervisorBinary(rawExe)
	if err != nil {
		return true, err
	}
	args := supervisorExecArgs(cmd, bin)
	return true, execSupervisor(bin, args)
}

// supervisorExecArgs builds the argv for `crush server` replaced by
// the Rust supervisor at bin. The supervisor derives
// explicit-vs-spawned from CRUSH_SPAWNED_SERVER like the Go server,
// so only the flags the user actually set need forwarding: --host
// only when changed (its default matches the Go default), --data-dir
// when non-empty, and --debug when true.
func supervisorExecArgs(cmd *cobra.Command, bin string) []string {
	args := []string{bin}
	if host, err := cmd.Flags().GetString("host"); err == nil && cmd.Flags().Changed("host") {
		args = append(args, "--host", host)
	}
	if dataDir, err := cmd.Flags().GetString("data-dir"); err == nil && dataDir != "" {
		args = append(args, "--data-dir", dataDir)
	}
	if debug, err := cmd.Flags().GetBool("debug"); err == nil && debug {
		args = append(args, "--debug")
	}
	return args
}
