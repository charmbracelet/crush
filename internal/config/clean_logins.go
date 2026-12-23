package config

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/agent/hyper"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/lock"
	"github.com/charmbracelet/crush/internal/plugins"
	"github.com/charmbracelet/crush/internal/shellconfig"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// cleanLoginsEnv names the real global data file a --clean start copied its
// provider logins from.
const cleanLoginsEnv = "CRUSH_CLEAN_LOGINS"

// loginFields are the parts of a provider's saved config that keep it
// signed in.
var loginFields = []string{"api_key", "oauth"}

// CopyLogins writes the provider logins saved in the global data file from
// into a fresh global data file at to, and records from as where refreshed
// tokens are saved back, so a --clean start stays signed in. A signed-in
// provider Crush does not know comes from a plugin, and the clean start runs
// no plugins of its own, so only when there is one are the global plugins run
// here, once, to find its definition; it comes along with its login, and so
// does a model selection on a provider that came along. Nothing else in from, or from the plugins, is copied. A missing
// from copies nothing. It must run before the global paths move to the
// scratch directory.
func CopyLogins(ctx context.Context, from, to string) error {
	if err := os.Setenv(cleanLoginsEnv, from); err != nil {
		return err
	}
	data, err := fsext.ReadFile(from)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read saved logins: %w", err)
	}
	if !json.Valid(data) {
		return fmt.Errorf("saved logins in %s are not valid JSON", from)
	}

	signedIn := map[string]gjson.Result{}
	for id, provider := range gjson.GetBytes(data, "providers").Map() {
		for _, field := range loginFields {
			if provider.Get(field).Exists() {
				signedIn[id] = provider
			}
		}
	}
	if len(signedIn) == 0 {
		return nil
	}

	fromPlugins := map[string]gjson.Result{}
	for id, provider := range signedIn {
		if !isBuiltinProvider(id) {
			fromPlugins[id] = provider
		}
	}

	// Without the object, sjson makes a list for an ID that is a number.
	out := `{"providers":{}}`
	for id, def := range pluginProviders(ctx, fromPlugins) {
		if out, err = sjson.SetRaw(out, "providers."+gjson.Escape(id), def); err != nil {
			return err
		}
	}
	for id, provider := range signedIn {
		for _, field := range loginFields {
			if v := provider.Get(field); v.Exists() {
				if out, err = sjson.SetRaw(out, ProviderPath(id, field), v.Raw); err != nil {
					return err
				}
			}
		}
	}
	for kind, sel := range gjson.GetBytes(data, "models").Map() {
		if _, ok := signedIn[sel.Get("provider").String()]; ok {
			if out, err = sjson.SetRaw(out, "models."+gjson.Escape(kind), sel.Raw); err != nil {
				return err
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	return atomicWriteFile(to, []byte(out), 0o600)
}

// cleanLoginsPath is the real global data file a --clean start copied its
// logins from, or empty outside one.
func cleanLoginsPath() string {
	if !IsClean() {
		return ""
	}
	return os.Getenv(cleanLoginsEnv)
}

// saveLoginBack writes refreshed token fields to the file the logins came
// from, but only for a provider signed in there: its old refresh token is
// spent, so leaving it behind would sign out every other session.
func saveLoginBack(path, providerID string, fields map[string]any) error {
	ctx, cancel := context.WithTimeout(context.Background(), configLockDeadline)
	defer cancel()
	release, err := lock.File(ctx, path+".lock")
	if err != nil {
		return fmt.Errorf("acquire config lock: %w", err)
	}
	defer release()
	data, err := fsext.ReadFile(path)
	if err != nil {
		return err
	}
	if !gjson.GetBytes(data, ProviderPath(providerID, "oauth")).Exists() {
		return nil
	}
	v := string(data)
	for key, value := range fields {
		if v, err = sjson.Set(v, key, value); err != nil {
			return err
		}
	}
	return atomicWriteFile(path, []byte(v), 0o600)
}

// pluginProviders runs the global plugins and returns the definitions they
// give the signed-in providers, later plugins winning as they do in a normal
// load. Everything else a plugin sets is dropped. A plugin that fails is
// skipped: its provider just stays signed out.
func pluginProviders(ctx context.Context, signedIn map[string]gjson.Result) map[string]string {
	defs := map[string]string{}
	if len(signedIn) == 0 {
		return defs
	}
	slog.Info("Running global plugins once to find the providers --clean is signed in to", "providers", slices.Sorted(maps.Keys(signedIn)))
	for _, path := range plugins.Scripts(plugins.GlobalRoot(GlobalConfig())) {
		src, err := fsext.ReadFile(path)
		if err != nil {
			continue
		}
		out, err := shellconfig.LoadShellConfig(ctx, path, src, startEnviron())
		if err != nil {
			slog.Warn("Skipping plugin for --clean", "path", path, "error", err)
			continue
		}
		for id, def := range gjson.GetBytes(out, "providers").Map() {
			if _, ok := signedIn[id]; ok {
				defs[id] = def.Raw
			}
		}
	}
	return defs
}

// isBuiltinProvider reports whether Crush defines the provider itself, so no
// plugin is needed to sign in to it.
func isBuiltinProvider(id string) bool {
	return id == hyper.Name || slices.Contains(catwalk.KnownProviders(), catwalk.InferenceProvider(id))
}
