package cmd

import (
	"fmt"
	"os"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/stringext"
	"github.com/spf13/cobra"
)

var usageCmd = &cobra.Command{
	Use:   "usage [provider]",
	Short: "Show the quota left on a provider's plan",
	Long: `Show the remaining quota reported by providers that declare a usage endpoint.

A provider declares where its allowance is read with the usage block of a
plugin or crushrc, which is how a subscription plan surfaces what is left
without any Crush code:

  provider add example --usage-url "https://api.example.com/quota" \
    --usage-groups groups --usage-meters buckets

Providers with no declared endpoint are skipped.`,
	Example: `
# Show the quota for every provider that reports one
crush usage

# Show it for a single provider
crush usage example-plan`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cwd, err := ResolveCwd(cmd)
		if err != nil {
			return err
		}
		dataDir, _ := cmd.Flags().GetString("data-dir")
		debug, _ := cmd.Flags().GetBool("debug")

		store, err := config.Init(cmd.Context(), cwd, dataDir, debug)
		if err != nil {
			return err
		}

		wanted := ""
		if len(args) == 1 {
			wanted = args[0]
		}

		var (
			reported int
			firstErr error
		)
		for _, id := range sortedUsageProviders(store.Config(), wanted) {
			pc, ok := store.Config().Providers.Get(id)
			if !ok {
				return fmt.Errorf("provider %s is not configured", id)
			}
			reported++

			fmt.Printf("%s\n", stringext.Printable(pc.Name))
			meters, _, err := store.ProviderUsage(cmd.Context(), id)
			if err != nil {
				fmt.Fprintf(os.Stderr, "  %v\n\n", stringext.PrintableError(err))
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			for _, meter := range meters {
				fmt.Printf("  %s\n", stringext.Printable(meter.Summary()))
			}
			fmt.Println()
		}

		if reported == 0 {
			fmt.Println("No provider declares a usage endpoint.")
			fmt.Println("Add --usage-url to a provider in a plugin or crushrc to see the quota left.")
			return nil
		}
		return firstErr
	},
}

// sortedUsageProviders lists provider IDs that declare a usage endpoint,
// in name order for stable output, or just the one asked for.
func sortedUsageProviders(cfg *config.Config, wanted string) []string {
	var ids []string
	for id, pc := range cfg.Providers.Seq2() {
		if wanted != "" {
			if id == wanted {
				return []string{id}
			}
			continue
		}
		if pc.Usage != nil && !pc.Disable {
			ids = append(ids, id)
		}
	}
	return ids
}

func init() {
	rootCmd.AddCommand(usageCmd)
}
