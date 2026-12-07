//go:build !nogoogle && !liteprovider

package agent

import (
	"strings"

	"charm.land/fantasy"
	"charm.land/fantasy/providers/google"
	"github.com/charmbracelet/crush/internal/log"
	"github.com/charmbracelet/crush/internal/message"
)

// googleProviderName is the fantasy provider key for Gemini and Vertex AI.
// It is a feature gate: builds with the nogoogle tag exclude this provider.
// Note that nogoogle does not remove the genai/Google auth dependency graph
// because fantasy's openrouter and vercel providers import the google
// provider unconditionally.
const googleProviderName = google.Name

func (c *coordinator) buildGoogleProvider(baseURL, apiKey string, headers map[string]string) (fantasy.Provider, error) {
	opts := []google.Option{
		google.WithBaseURL(baseURL),
		google.WithGeminiAPIKey(apiKey),
	}
	if c.cfg.Config().Options.Debug {
		httpClient := log.NewHTTPClient()
		opts = append(opts, google.WithHTTPClient(httpClient))
	}
	if len(headers) > 0 {
		opts = append(opts, google.WithHeaders(headers))
	}
	return google.New(opts...)
}

func (c *coordinator) buildGoogleVertexProvider(headers map[string]string, options map[string]string) (fantasy.Provider, error) {
	opts := []google.Option{}
	if c.cfg.Config().Options.Debug {
		httpClient := log.NewHTTPClient()
		opts = append(opts, google.WithHTTPClient(httpClient))
	}
	if len(headers) > 0 {
		opts = append(opts, google.WithHeaders(headers))
	}

	project := options["project"]
	location := options["location"]

	opts = append(opts, google.WithVertex(project, location))

	return google.New(opts...)
}

// applyGoogleOptions parses merged provider options for Gemini and Vertex.
// It is only compiled in when Google support is enabled.
func applyGoogleOptions(mergedOptions map[string]any, options fantasy.ProviderOptions, model Model, reasoningEffort string) {
	_, hasReasoning := mergedOptions["thinking_config"]
	if !hasReasoning {
		if strings.HasPrefix(model.CatwalkCfg.ID, "gemini-2") {
			mergedOptions["thinking_config"] = map[string]any{
				"thinking_budget":  2000,
				"include_thoughts": true,
			}
		} else {
			mergedOptions["thinking_config"] = map[string]any{
				"thinking_level":   reasoningEffort,
				"include_thoughts": true,
			}
		}
	}
	parsed, err := google.ParseOptions(mergedOptions)
	if err == nil {
		options[google.Name] = parsed
	}
}

// appendGoogleReasoningMetadata records the Google thought signature on the
// assistant message.
func appendGoogleReasoningMetadata(m *message.Message, reasoning fantasy.ReasoningContent) {
	if googleData, ok := reasoning.ProviderMetadata[google.Name]; ok {
		if reasoning, ok := googleData.(*google.ReasoningMetadata); ok {
			m.AppendThoughtSignature(reasoning.Signature, reasoning.ToolID)
		}
	}
}
