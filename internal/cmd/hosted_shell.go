package cmd

import (
	"os"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/spf13/cobra"
)

// hostedShellCmd is the hidden subcommand an editor's terminal starts to run
// a command of the agent in Crush's own shell. The command comes in the
// environment; see [tools.HostedShell].
var hostedShellCmd = &cobra.Command{
	Use:                tools.HostedShellCommand,
	Short:              "Internal: run an agent's command in an editor's terminal",
	Hidden:             true,
	DisableFlagParsing: true,
	Run: func(cmd *cobra.Command, args []string) {
		os.Exit(tools.HostedShellMain(cmd.Context(), args))
	},
}

func init() {
	rootCmd.AddCommand(hostedShellCmd)
}
