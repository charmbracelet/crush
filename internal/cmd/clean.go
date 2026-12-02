package cmd

import (
	"fmt"
	"os"
	"path/filepath"
)

// cleanDir is the scratch directory a --clean start keeps its config and
// data in. Execute removes it on the way out.
var cleanDir string

// startClean points every place Crush keeps its own config and data at a
// fresh scratch directory and turns on clean mode, so nothing the user has
// set up is read: no config, plugins, skills, context files, custom
// commands, or saved sessions. The settings live in the environment so a
// Crush the agent runs starts clean too. Keys and credentials the
// environment already holds still work, so a provider can be used without
// onboarding.
func startClean() error {
	dir, err := os.MkdirTemp("", "crush-clean-*")
	if err != nil {
		return fmt.Errorf("failed to create a scratch directory for --clean: %w", err)
	}
	cleanDir = dir
	for key, value := range map[string]string{
		"CRUSH_CLEAN":         "true",
		"CRUSH_GLOBAL_CONFIG": filepath.Join(dir, "config"),
		"CRUSH_GLOBAL_DATA":   filepath.Join(dir, "data"),
		"CRUSH_CACHE_DIR":     filepath.Join(dir, "cache"),
		"CRUSH_SKILLS_DIR":    filepath.Join(dir, "skills"),
		"CRUSH_DATA_DIR":      filepath.Join(dir, "project"),
		// A shared server runs with its own config, so a clean start
		// always runs on its own.
		"CRUSH_CLIENT_SERVER": "false",
	} {
		if err := os.Setenv(key, value); err != nil {
			return fmt.Errorf("failed to set up --clean: %w", err)
		}
	}
	return nil
}
