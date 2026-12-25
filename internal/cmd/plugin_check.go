package cmd

import (
	"cmp"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/home"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/spf13/cobra"
)

var pluginCheckCmd = &cobra.Command{
	Use:   "check [<file or folder>...]",
	Short: "Check that Lua plugins load",
	Long: `Load Lua plugins the way Crush does when it starts, and say what each of them
adds, or why it does not load. This runs the files of the plugins, but none of
the functions in them that wait for something to happen.

It checks the given plugins or, without any, all those that Crush would load
here. If something is wrong with one of them, or with a tool that it adds or
replaces, the exit code is 1.`,
	Example: `
# Check the plugin you are writing
crush plugin check ./hello.lua

# Check every plugin that Crush would load here
crush plugin check`,
	RunE: runPluginCheck,
}

func runPluginCheck(cmd *cobra.Command, args []string) error {
	var paths []string
	for _, arg := range args {
		// Before --cwd changes what they are relative to.
		path, err := filepath.Abs(home.Long(arg))
		if err != nil {
			return err
		}
		paths = append(paths, path)
	}
	cwd, err := ResolveCwd(cmd)
	if err != nil {
		return err
	}
	dataDir, _ := cmd.Flags().GetString("data-dir")
	// Without a UI, a plugin may leave out most of what there is to check.
	ctx := config.WithPluginFlags(lua.WithInteractive(cmd.Context()), config.PluginFlags{Paths: paths})
	store, err := config.Load(ctx, cwd, dataDir, false)
	if err != nil {
		return err
	}
	defer store.Plugins().Close()

	out := cmd.OutOrStdout()
	mistakes, notes := checkPluginTools(store)
	checked, failed := 0, 0
	for _, info := range store.Plugins().Plugins() {
		if len(paths) > 0 && !slices.ContainsFunc(paths, func(path string) bool {
			return fsext.HasPrefix(info.File, path)
		}) {
			continue
		}
		checked++
		mark, result := "✓", cmp.Or(info.Summary(), "loads")
		switch {
		case info.Err != nil:
			failed++
			mark, result = "×", info.Err.Error()
		case info.ConfigErr != nil:
			failed++
			mark, result = "×", "what it sets in crush.config does not work: "+info.ConfigErr.Error()
		case info.Disabled:
			mark, result = "-", "off, see plugins."+info.Name+".disabled in the configuration"
		case len(mistakes[info.Name]) > 0:
			failed++
			mark, result = "×", strings.Join(mistakes[info.Name], "; ")
		}
		_, _ = lipgloss.Fprintf(out, "%s %s: %s\n  %s\n", mark, info.Name, result, dimStyle().Render(home.Short(info.File)))
		for _, note := range notes[info.Name] {
			fmt.Fprintf(out, "  %s\n", note)
		}
	}
	switch {
	case failed > 0:
		return fmt.Errorf("%d of %d plugins failed the check", failed, checked)
	case checked == 0 && len(args) > 0:
		return errors.New("there is no Lua plugin in " + strings.Join(args, " or "))
	case checked == 0:
		fmt.Fprintln(out, "No Lua plugins are installed here.")
	}
	return nil
}

// checkPluginTools finds the tools that can't be what the plugins registered
// them as, and the replacements that plan mode has nothing for, each by the
// name of the plugin.
func checkPluginTools(store *config.ConfigStore) (mistakes, notes map[string][]string) {
	mistakes, notes = map[string][]string{}, map[string][]string{}
	store.SetupAgents() // Without a model to use there are none yet.
	cfg := store.Config()
	names := cfg.ToolNames()
	for _, tool := range store.Plugins().Tools() {
		plugin := tool.Plugin()
		if slices.Contains(cfg.Options.DisabledTools, tool.Name) {
			continue
		}
		if err := tool.Conflict(names); err != nil {
			mistakes[plugin] = append(mistakes[plugin], fmt.Sprintf("the %q tool: %v", tool.Name, err))
			continue
		}
		names = append(names, tool.Name)
		if tool.Replace && slices.Contains(tool.Agents, config.AgentPlan) && slices.Contains(cfg.ToolNames(), tool.Name) &&
			!slices.Contains(cfg.Agents[config.AgentPlan].AllowedTools, tool.Name) {
			notes[plugin] = append(notes[plugin], fmt.Sprintf("Plan mode has no %s to replace, so it gets none.", tool.Name))
		}
	}
	return mistakes, notes
}
