package config

import (
	"context"
	"os"
	"strconv"

	"github.com/charmbracelet/crush/internal/env"
)

// LoadClientOptions reads the client/server settings and local metrics
// opt-out without setting up providers or exporting the workspace
// environment.
func LoadClientOptions(ctx context.Context, workingDir string) (experimental *ExperimentalOptions, disableMetrics bool, err error) {
	cfg, _, err := loadFromConfigPaths(ctx, lookupConfigs(workingDir))
	if err != nil {
		return nil, true, err
	}
	if cfg.Options != nil {
		experimental, disableMetrics = cfg.Options.Experimental, cfg.Options.DisableMetrics
	}
	// Leave shell substitutions to the server. If the client cannot
	// determine the value of an opt-out here, keep metrics off.
	for _, key := range []string{"CRUSH_DISABLE_METRICS", "DO_NOT_TRACK"} {
		v, _ := env.Lookup(cfg.Env, key)
		if v == "" {
			continue
		}
		if disabled, err := strconv.ParseBool(v); err != nil || disabled {
			return experimental, true, nil
		}
	}
	return experimental, disableMetrics, nil
}

// GetClientServer reports whether client/server mode is configured on,
// ignoring the environment.
func (e *ExperimentalOptions) GetClientServer() bool {
	return e != nil && e.ClientServer != nil && *e.ClientServer
}

// ExportEnv sets the environment variable behind each configured option,
// leaving any variable that is already set alone so the environment keeps
// priority over the config. Processes Crush spawns, such as the server,
// inherit the result.
func (e *ExperimentalOptions) ExportEnv() {
	if e == nil {
		return
	}
	setDefault := func(name, value string) {
		if os.Getenv(name) == "" {
			_ = os.Setenv(name, value)
		}
	}
	if e.ClientServer != nil {
		setDefault("CRUSH_CLIENT_SERVER", strconv.FormatBool(*e.ClientServer))
	}
	if e.ServerReadyTimeout != nil {
		setDefault("CRUSH_SERVER_READY_TIMEOUT", strconv.Itoa(*e.ServerReadyTimeout)+"s")
	}
	if e.ServerIdleTimeout != nil {
		setDefault("CRUSH_SERVER_IDLE_TIMEOUT", strconv.Itoa(*e.ServerIdleTimeout))
	}
	if e.ServerDetachGrace != nil {
		setDefault("CRUSH_SERVER_DETACH_GRACE", strconv.Itoa(*e.ServerDetachGrace))
	}
}
