package cmd

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/charmbracelet/crush/internal/update"
	"github.com/charmbracelet/crush/internal/version"
	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"
)

var updateCmd = &cobra.Command{
	Use:   "update",
	Short: "Update Crush to the latest version",
	Long: `Update Crush to the latest release, with the package manager it was installed
with, or by replacing the binary with the one from the GitHub release. When
updating needs administrator rights, sudo asks for your password.`,
	Example: `
# Update Crush
crush update

# Only check whether an update is available
crush update --check
`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		slog.SetDefault(slog.New(slog.DiscardHandler))
		ctx := cmd.Context()
		out := cmd.OutOrStdout()

		current := strings.TrimPrefix(version.Version, "v")
		if !update.IsStable(current) {
			return fmt.Errorf("this is a development build of Crush (%s), which crush update leaves alone. Install a release to update it", version.Version)
		}
		release, err := update.Default.Latest(ctx)
		if err != nil {
			return fmt.Errorf("could not check for updates: %w", err)
		}
		latest := strings.TrimPrefix(release.TagName, "v")
		if !update.Newer(latest, current) {
			fmt.Fprintf(out, "Crush v%s is up to date.\n", current)
			return nil
		}

		method := update.DetectMethod(ctx)
		if check, _ := cmd.Flags().GetBool("check"); check {
			fmt.Fprintf(out, "Crush v%s is available. You have v%s.\n", latest, current)
			if method.Automatic() {
				fmt.Fprintf(out, "Run crush update to install it %s.\n", method.Via())
			} else {
				fmt.Fprintln(out, method.Manual)
			}
			return nil
		}
		if !method.Automatic() {
			return errors.New(method.Manual)
		}

		fmt.Fprintf(out, "Updating Crush from v%s to v%s %s.\n", current, latest, method.Via())
		progress, endProgress := updateProgress(cmd.ErrOrStderr(), term.IsTerminal(os.Stderr.Fd()))
		err = update.Apply(ctx, method, latest, update.ApplyOptions{
			Terminal: true,
			Progress: progress,
		})
		endProgress()
		if err != nil {
			return err
		}

		if err := update.Verify(ctx, method, latest); err != nil {
			return err
		}
		fmt.Fprintf(out, "Crush is now v%s.\n", latest)
		return nil
	},
}

func init() {
	updateCmd.Flags().Bool("check", false, "Only check whether an update is available")
}

// updateProgress prints the steps of an update. On a terminal the download
// percentage redraws in place. end finishes a line the percentage is still
// drawn on, as a download of unknown size or one that fails leaves it.
func updateProgress(w io.Writer, tty bool) (progress func(update.Progress), end func()) {
	var last string
	drawing := false
	end = func() {
		if drawing {
			fmt.Fprintln(w)
			drawing = false
		}
	}
	progress = func(p update.Progress) {
		if p.Fraction >= 0 && tty {
			fmt.Fprintf(w, "\r%s %3.0f%%", p.Status, p.Fraction*100)
			drawing = true
			if p.Fraction == 1 {
				end()
			}
			last = p.Status
			return
		}
		if p.Status != last {
			end()
			fmt.Fprintln(w, p.Status)
			last = p.Status
		}
	}
	return progress, end
}
