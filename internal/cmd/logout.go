package cmd

import (
	"cmp"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/keyring"
	"github.com/charmbracelet/crush/internal/logout"
	"github.com/charmbracelet/crush/internal/ui/keyhint"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/cobra"
)

// providerDisplayNames maps OAuth-capable provider IDs to display names.
// Keep this list in sync with the switch in RunE and the login command.
var providerDisplayNames = map[string]string{
	"hyper":   "Charm Hyper",
	"copilot": "GitHub Copilot",
	"openai":  "ChatGPT",
	"xai":     "Grok",
}

// platformChoice is a logged-in provider offered by the logout picker.
type platformChoice struct {
	id   string
	name string
}

var logoutCmd = &cobra.Command{
	Aliases: []string{"signout"},
	Use:     "logout [platform]",
	Short:   "Logout Crush from a platform",
	Long: `Logout Crush from a specified platform, removing stored credentials.
The platform should be provided as an argument.
If no argument is given, a list of logged-in platforms will be shown.
Available platforms are: hyper, copilot, openai (chatgpt), grok (xai), plus
any provider whose OAuth flow is declared in config.`,
	Example: `
# Sign out from Charm Hyper
crush logout hyper

# Sign out from GitHub Copilot
crush logout copilot

# Sign out from your ChatGPT (OpenAI) account
crush logout openai

# Sign out from your Grok (xAI) account
crush logout grok
  `,
	ValidArgs: []cobra.Completion{
		"hyper",
		"copilot",
		"github",
		"github-copilot",
		"openai",
		"chatgpt",
		"grok",
		"xai",
	},
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		ws, cleanup, err := setupWorkspaceWithProgressBar(cmd)
		if err != nil {
			return err
		}
		defer cleanup()

		// The confirmation and picker TUIs show key hints too, so they honor
		// the same option as the main one.
		keyhint.Configure(ws.Config())

		cfg := ws.Config()
		progressEnabled := cfg.Options.Progress == nil || *cfg.Options.Progress
		if progressEnabled && supportsProgressBar() {
			_, _ = fmt.Fprintf(os.Stderr, ansi.SetIndeterminateProgressBar)
			defer func() { _, _ = fmt.Fprintf(os.Stderr, ansi.ResetProgressBar) }()
		}

		var provider string
		chose := false
		if len(args) == 0 {
			provider, chose, err = pickLoggedInProvider(cfg)
			if err != nil {
				return err
			}
			if provider == "" {
				return nil
			}
		} else {
			provider = args[0]
		}

		// Canonicalize aliases before prompting.
		switch provider {
		case "hyper":
		case "copilot", "github", "github-copilot":
			provider = "copilot"
		case "openai", "chatgpt":
			provider = "openai"
		case "grok", "xai":
			provider = "xai"
		default:
			// A provider whose OAuth flow comes from config, which is how a
			// plugin provider signs in, is logged out like any other.
			if p, ok := cfg.Providers.Get(provider); !ok || !p.UsesOAuth() {
				return fmt.Errorf("unknown platform: %s", provider)
			}
		}

		force, _ := cmd.Flags().GetBool("force")
		// Picking a platform from the list is an explicit choice already,
		// so only ask for confirmation when no choice was made.
		if !force && !chose {
			ok, err := logout.Confirm(fmt.Sprintf("Are you sure you want to log out of %s?", logoutDisplayName(cfg, provider)))
			if err != nil {
				return err
			}
			if !ok {
				fmt.Println("Logout cancelled.")
				return nil
			}
		}

		switch provider {
		case "hyper":
			return logoutHyper(ws)
		case "copilot":
			return logoutCopilot(ws)
		case "openai":
			return logoutOpenAI(ws)
		case "xai":
			return logoutXAI(ws)
		default:
			return logoutConfiguredProvider(ws, provider)
		}
	},
}

// logoutDisplayName is the human name used in logout prompts, falling back
// to the configured provider name so plugin providers read properly.
func logoutDisplayName(cfg *config.Config, provider string) string {
	if name, ok := providerDisplayNames[provider]; ok {
		return name
	}
	if p, ok := cfg.Providers.Get(provider); ok && p.Name != "" {
		return p.Name
	}
	return provider
}

// logoutConfiguredProvider clears the stored credentials of a provider that
// declares its own OAuth flow. Both fields go: the token, and the API key
// that mirrors its access token.
func logoutConfiguredProvider(ws workspace.Workspace, provider string) error {
	if err := cmp.Or(
		ws.RemoveConfigField(config.ScopeGlobal, config.ProviderPath(provider, "oauth")),
		ws.RemoveConfigField(config.ScopeGlobal, config.ProviderPath(provider, "api_key")),
	); err != nil {
		return err
	}
	deleteKeyringSecret(provider)

	fmt.Printf("Successfully logged out of %s.\n", logoutDisplayName(ws.Config(), provider))
	return nil
}

func logoutHyper(ws workspace.Workspace) error {
	if err := cmp.Or(
		ws.RemoveConfigField(config.ScopeGlobal, "providers.hyper.api_key"),
		ws.RemoveConfigField(config.ScopeGlobal, "providers.hyper.oauth"),
	); err != nil {
		return err
	}
	deleteKeyringSecret("hyper")

	fmt.Printf("Successfully logged out of %s.\n", providerDisplayNames["hyper"])
	return nil
}

func logoutCopilot(ws workspace.Workspace) error {
	if err := cmp.Or(
		ws.RemoveConfigField(config.ScopeGlobal, "providers.copilot.api_key"),
		ws.RemoveConfigField(config.ScopeGlobal, "providers.copilot.oauth"),
	); err != nil {
		return err
	}
	deleteKeyringSecret("copilot")

	fmt.Printf("Successfully logged out of %s.\n", providerDisplayNames["copilot"])
	return nil
}

func logoutOpenAI(ws workspace.Workspace) error {
	// Logout clears every OpenAI credential: the ChatGPT token and its
	// model catalog, and the API key too. The API key mirrors the access
	// token when it came from the OAuth flow, and an explicit logout
	// should leave nothing behind either way.
	if err := cmp.Or(
		ws.RemoveConfigField(config.ScopeGlobal, "providers.openai.oauth"),
		ws.RemoveConfigField(config.ScopeGlobal, "providers.openai.chatgpt_models"),
		ws.RemoveConfigField(config.ScopeGlobal, "providers.openai.api_key"),
	); err != nil {
		return err
	}
	deleteKeyringSecret("openai")

	fmt.Printf("Successfully logged out of %s.\n", providerDisplayNames["openai"])
	return nil
}

func logoutXAI(ws workspace.Workspace) error {
	// Logout clears both stored xAI credentials: the OAuth token, its
	// model catalog, and the API key, which mirrors the OAuth access
	// token when the sign-in wrote it.
	if err := cmp.Or(
		ws.RemoveConfigField(config.ScopeGlobal, "providers.xai.oauth"),
		ws.RemoveConfigField(config.ScopeGlobal, "providers.xai.grok_models"),
		ws.RemoveConfigField(config.ScopeGlobal, "providers.xai.api_key"),
	); err != nil {
		return err
	}

	deleteKeyringSecret("xai")

	fmt.Printf("Successfully logged out of %s.\n", providerDisplayNames["xai"])
	return nil
}

// deleteKeyringSecret removes the provider's system keyring entry after
// a successful logout. Best effort: logout must succeed even when the
// keyring is unreachable. A missing entry is not an error.
func deleteKeyringSecret(providerID string) {
	if !keyring.Available() {
		return
	}
	if err := keyring.Delete(providerID); err != nil {
		slog.Warn("Failed to remove API key from system keyring", "provider", providerID, "error", err)
	}
}

// pickLoggedInProvider returns the provider to log out of and whether the
// user explicitly picked it from a list of logged-in platforms.
func pickLoggedInProvider(cfg *config.Config) (string, bool, error) {
	// A stored OAuth token means the platform is logged in: the built-in
	// subscription providers plus any provider that declares its own flow,
	// which is how a plugin provider signs in.
	var loggedIn []platformChoice
	for id, p := range cfg.Providers.Seq2() {
		if p.OAuthToken == nil {
			continue
		}
		if _, builtin := providerDisplayNames[id]; !builtin && !p.UsesOAuth() {
			continue
		}
		loggedIn = append(loggedIn, platformChoice{
			id:   id,
			name: logoutDisplayName(cfg, id),
		})
	}
	// Providers come out of the config in map order; the picker reads best
	// sorted by name.
	slices.SortFunc(loggedIn, func(a, b platformChoice) int {
		return strings.Compare(a.name, b.name)
	})

	if len(loggedIn) == 0 {
		fmt.Println("You are not logged in to any platform.")
		return "", false, nil
	}

	if len(loggedIn) == 1 {
		return loggedIn[0].id, false, nil
	}

	names := make([]string, len(loggedIn))
	for i, p := range loggedIn {
		names[i] = p.name
	}
	choice, err := logout.Choose("Which platform do you want to log out of?", names)
	if err != nil {
		return "", false, err
	}
	if choice < 0 {
		fmt.Println("Logout cancelled.")
		return "", false, nil
	}

	return loggedIn[choice].id, true, nil
}

func init() {
	logoutCmd.Flags().BoolP("force", "f", false, "Skip logout confirmation prompt")
}
