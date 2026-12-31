package cmd

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"testing"

	"charm.land/log/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/plugins"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/stringext"
	"github.com/stretchr/testify/require"
)

const evilText = "a\x1b]52;c;Zm9v\x07\x1b[2Jb"

func TestPluginOutputHasNoTerminalCommands(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	out := stringext.PrintableStyledWriter(&buf)
	printFileChanges(out, plugins.Result{Added: []string{evilText}, Changed: []string{evilText}, Removed: []string{evilText}})
	printPluginTable(out, []pluginRow{{cells: [6]string{evilText}}}, true)
	_, err := out.Write([]byte(errors.New(evilText).Error()))
	require.NoError(t, err)

	// A style in a name would change how the lines after it look.
	printFileChanges(out, plugins.Result{Added: []string{"\x1b[8mhidden"}})
	require.NotContains(t, buf.String(), "\x1b[8m")
	require.NotContains(t, buf.String(), "\x1b]52")
	require.NotContains(t, buf.String(), "\x1b[2J")
	require.Contains(t, buf.String(), "  + a]52;c;Zm9v[2Jb\n")
}

func TestLogLinesHaveNoTerminalCommands(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	// Without colors the logger removes sequences itself.
	log.SetColorProfile(colorprofile.TrueColor)
	t.Cleanup(func() {
		log.SetOutput(os.Stdout)
		log.SetColorProfile(colorprofile.Detect(os.Stdout, os.Environ()))
	})

	for name, line := range map[string]string{
		"message": `{"time":"2026-01-02T03:04:05Z","level":"INFO","msg":"a\u001b]52;c;Zm9v\u0007b"}`,
		"list":    `{"time":"2026-01-02T03:04:05Z","level":"INFO","msg":["a\u001b]52;c;Zm9v\u0007b"]}`,
		"key":     `{"time":"2026-01-02T03:04:05Z","level":"INFO","msg":"m","a\u001b]52;c;Zm9v\u0007b":"v"}`,
		"value":   `{"time":"2026-01-02T03:04:05Z","level":"INFO","msg":"m","k":"a\u001b]52;c;Zm9v\u0007b"}`,
	} {
		buf.Reset()
		printLogLine(line)
		require.NotContains(t, buf.String(), "\x1b]52", name)
		require.Contains(t, buf.String(), "]52;c;Zm9v", name)
	}
}

func TestProviderNamesHaveNoTerminalCommands(t *testing.T) {
	t.Parallel()

	cfg := &config.Config{Providers: csync.NewMap[string, config.ProviderConfig]()}
	cfg.Providers.Set("custom", config.ProviderConfig{Name: evilText})
	require.Equal(t, "a]52;c;Zm9v[2Jb", logoutDisplayName(cfg, "custom"))
	require.Equal(t, "a]52;c;Zm9v[2Jb", logoutDisplayName(cfg, evilText))
}

func TestPermissionModeWarningHasNoTerminalCommands(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	warnPermissionMode(&buf, proto.WorkspacePermissionModeNormal, evilText)
	require.NotContains(t, buf.String(), "\x1b")
	require.Contains(t, buf.String(), "in a]52;c;Zm9v[2Jb mode")
}

func TestVerboseLogsHaveNoTerminalCommands(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	logger := verboseLogger(&buf)
	// Without colors the logger removes sequences itself.
	logger.SetColorProfile(colorprofile.TrueColor)
	slog.New(logger).Info(evilText, evilText, evilText)
	require.NotContains(t, buf.String(), "\x1b]52")
	require.NotContains(t, buf.String(), "\x1b[2J")
	require.Contains(t, buf.String(), "\x1b[", "the colors are kept")
}
