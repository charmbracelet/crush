package model

import (
	"cmp"
	"regexp"
	"slices"
	"strings"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/oauth/copilot"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/workspace"
)

// Names and search terms belong to the chooser. Sign-in and model selection
// always use the workspace's provider ID and catalog.
var featuredProviders = []dialog.ProviderChoice{
	{ID: "hyper", Name: "Charm Hyper", Hint: "Built for Crush · Sign In", ShortHint: "Built for Crush"},
	{ID: "openai", Name: "OpenAI", Hint: "ChatGPT subscription or API Key", ShortHint: "ChatGPT or API Key", Aliases: []string{"ChatGPT", "Codex", "GPT"}},
	{ID: "copilot", Name: "GitHub Copilot", Hint: "Sign In with GitHub", ShortHint: "Sign In"},
	{ID: "anthropic", Name: "Anthropic", Hint: "API Key", Aliases: []string{"Claude", "Sonnet", "Opus"}},
	{ID: "gemini", Name: "Google Gemini", Hint: "API Key"},
	{ID: "openrouter", Name: "OpenRouter", Hint: "API Key"},
	{ID: "xai", Name: "Grok", Hint: "Grok subscription or API Key", ShortHint: "Grok or API Key", Aliases: []string{"xAI", "x.ai"}},
}

var serverPresets = []dialog.ProviderChoice{
	{ID: "ollama", Name: "Ollama", Hint: "Local server", Aliases: []string{"local"}},
	{ID: "llamacpp", Name: "llama.cpp", Hint: "Local server", Aliases: []string{"local", "llama-server"}},
	{ID: "lmstudio", Name: "LM Studio", Hint: "Local server", Aliases: []string{"local"}},
	{ID: "omlx", Name: "oMLX", Hint: "Local server", Aliases: []string{"local"}},
	{ID: "litellm", Name: "LiteLLM", Hint: "Server URL", Aliases: []string{"proxy", "server"}},
}

type providerCatalog struct {
	byID           map[string]catwalk.Provider
	featured, more []dialog.ProviderChoice
}

func onboardingProviders(known []catwalk.Provider, ws workspace.Workspace) providerCatalog {
	cfg := ws.Config()
	c := providerCatalog{byID: make(map[string]catwalk.Provider)}
	defaults := cfg.Options == nil || !cfg.Options.DisableDefaultProviders
	if defaults {
		for _, p := range known {
			if _, disabled := cfg.ProviderSetup(string(p.ID)); disabled {
				continue
			}
			if len(p.Models) != 0 || p.ID == "hyper" {
				c.byID[string(p.ID)] = p
			}
		}
	}
	for id, pc := range cfg.Providers.Seq2() {
		if pc.Disable {
			delete(c.byID, id)
			continue
		}
		p, builtIn := c.byID[id]
		if !builtIn {
			if len(pc.Models) == 0 && !pc.UsesOAuth() {
				continue
			}
			p = pc.ToProvider()
			p.ID = catwalk.InferenceProvider(id)
			p.Type = pc.Type
		}
		p.Name = cmp.Or(pc.Name, p.Name, id)
		p.APIEndpoint = cmp.Or(pc.BaseURL, p.APIEndpoint)
		c.byID[id] = p
	}

	// Bedrock's two catalogs are regions of one service. Start on a
	// configured region if possible and let the setup screen switch it.
	_, europe := cfg.Providers.Get("bedrock-europe")
	_, us := cfg.Providers.Get("bedrock")
	if _, both := c.byID["bedrock"]; both && c.byID["bedrock-europe"].ID != "" {
		if europe && !us || cfg.Models[config.SelectedModelTypeLarge].Provider == "bedrock-europe" {
			delete(c.byID, "bedrock")
		} else {
			delete(c.byID, "bedrock-europe")
		}
	}
	for _, choice := range featuredProviders {
		if _, ok := c.byID[choice.ID]; ok {
			c.featured = append(c.featured, credentialHint(choice, cfg, ws))
		}
	}
	for id, p := range c.byID {
		if slices.ContainsFunc(featuredProviders, func(f dialog.ProviderChoice) bool { return f.ID == id }) {
			continue
		}
		row := dialog.ProviderChoice{ID: id, Name: cmp.Or(p.Name, id), Hint: "API Key"}
		switch p.ID {
		case catwalk.InferenceProviderBedrock, catwalk.InferenceProviderBedrockEurope:
			row.Name, row.Hint, row.ShortHint = "Amazon Bedrock", "AWS Credentials or API Key", "AWS or API Key"
			row.Aliases = []string{"AWS", "SSO", "bedrock-europe"}
		case catwalk.InferenceProviderAzure:
			row.Hint, row.ShortHint = "API Key and endpoint", "Key + endpoint"
		case catwalk.InferenceProviderVertexAI:
			row.Hint, row.ShortHint = "Google Cloud setup", "Cloud setup"
			row.Aliases = []string{"GCP", "vertex"}
		default:
			if pc, ok := cfg.Providers.Get(id); ok {
				switch {
				case pc.UsesOAuth():
					row.Hint = "Sign In"
				case pc.APIKey == "":
					row.Hint = "Configured"
				}
			}
		}
		c.more = append(c.more, credentialHint(row, cfg, ws))
	}
	if defaults {
		for _, row := range serverPresets {
			if _, exists := cfg.Providers.Get(row.ID); exists || c.byID[row.ID].ID != "" {
				continue
			}
			endpoint, disabled := cfg.ProviderSetup(row.ID)
			if disabled {
				continue
			}
			c.byID[row.ID] = catwalk.Provider{ID: catwalk.InferenceProvider(row.ID), Name: row.Name, APIEndpoint: endpoint}
			c.more = append(c.more, row)
		}
	}
	slices.SortFunc(c.more, func(a, b dialog.ProviderChoice) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.ID, b.ID))
	})
	return c
}

var keyVariable = regexp.MustCompile(`^\$([A-Z_][A-Z_0-9]*)$`)

func credentialHint(row dialog.ProviderChoice, cfg *config.Config, ws workspace.Workspace) dialog.ProviderChoice {
	pc, ok := cfg.Providers.Get(row.ID)
	if !ok {
		// ImportCopilot runs on the workspace host, which may be remote.
		if row.ID == "copilot" && ws.HasLocalFiles() && copilot.HasRefreshTokenOnDisk() {
			row.Hint, row.ShortHint, row.Found = "OAuth Token Found", "Token Found", true
		}
		return row
	}
	switch {
	case pc.OAuthToken != nil:
		row.Hint, row.ShortHint = "Signed In", "Signed In"
	case pc.APIKey != "":
		// Azure can be loaded from the endpoint alone. Its API Key
		// template may still refer to an unset variable.
		if row.ID == "azure" && !pc.HasAPIKey(ws.Resolver()) {
			row.Hint, row.ShortHint = "API Key", "API Key"
			return row
		}
		// Only show the name of a simple environment variable. Never
		// render a literal secret or a command from the user's config.
		row.Hint, row.ShortHint, row.Found = "API Key Found", "Key Found", true
		if match := keyVariable.FindStringSubmatch(pc.APIKeyTemplate); match != nil {
			row.Hint = match[1] + " Found"
		}
	}
	return row
}
