package sshaskpass

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/charmbracelet/crush/internal/tempdir"
)

// IntegrationConfig configures the process-wide integrated ssh askpass.
type IntegrationConfig struct {
	// AskpassPath is the path to the SSH_ASKPASS wrapper script. Empty
	// on platforms without a POSIX shell (integration is disabled there).
	AskpassPath string
	// SocketPath is the CRUSH_SSH_SOCK socket path that the wrapper
	// subprocess connects to.
	SocketPath string

	// files makes both again when they are gone. Nil when a test brings its
	// own paths.
	files *tempdir.Dir
}

var (
	integrationMu  sync.RWMutex
	integrationCfg *IntegrationConfig
)

// ConfigureIntegration enables the in-process integrated ssh askpass
// for the lifetime of the process. See DisableIntegration.
func ConfigureIntegration(cfg IntegrationConfig) {
	integrationMu.Lock()
	defer integrationMu.Unlock()
	integrationCfg = &cfg
}

// DisableIntegration disables the integrated ssh askpass.
func DisableIntegration() {
	integrationMu.Lock()
	defer integrationMu.Unlock()
	integrationCfg = nil
}

// IntegrationEnabled reports whether the integrated ssh askpass is
// active.
func IntegrationEnabled() bool {
	integrationMu.RLock()
	defer integrationMu.RUnlock()
	return integrationCfg != nil
}

// AskpassEnv returns environment variables that redirect OpenSSH's
// credential and confirmation prompts (the SSH_ASKPASS program) to the
// integrated prompt service for Crush-spawned processes, without
// changing any user or ssh configuration files. Empty when integration
// is disabled or the askpass wrapper is unavailable.
//
// The wrapper and its socket are made again first if something has cleaned
// the temp folder.
//
// SSH_ASKPASS_REQUIRE=force makes OpenSSH (>= 8.4) consult askpass even
// when DISPLAY is unset or a tty is present, which is exactly the
// headless environment Crush shells run in.
func AskpassEnv() []string {
	integrationMu.RLock()
	defer integrationMu.RUnlock()
	if integrationCfg == nil || integrationCfg.AskpassPath == "" {
		return nil
	}
	if err := integrationCfg.files.Restore(); err != nil {
		slog.Warn("Integrated ssh prompts unavailable", "error", err)
		return nil
	}
	return []string{
		"SSH_ASKPASS=" + integrationCfg.AskpassPath,
		"SSH_ASKPASS_REQUIRE=force",
		"CRUSH_SSH_SOCK=" + integrationCfg.SocketPath,
	}
}

// WriteAskpassWrapper creates a POSIX sh wrapper in dir that invokes the
// Crush binary's hidden __ssh-askpass subcommand and returns its path.
// OpenSSH execs SSH_ASKPASS directly as a single program path (commands
// are never parsed from the value), so a file that carries the
// subcommand is required.
func WriteAskpassWrapper(dir, executable string) (string, error) {
	path := filepath.Join(dir, "ssh-askpass")
	script := "#!/bin/sh\nexec " + shellQuote(executable) + " __ssh-askpass \"$@\"\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		return "", err
	}
	return path, nil
}

// shellQuote single-quotes s for POSIX sh, escaping embedded quotes.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
