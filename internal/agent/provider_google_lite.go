//go:build liteprovider && !nogoogle

package agent

import (
	"strings"

	"charm.land/fantasy"
	lpgoogle "github.com/charmbracelet/crush/internal/agent/liteprovider/google"
	"github.com/charmbracelet/crush/internal/log"
	"github.com/charmbracelet/crush/internal/message"
)

// googleProviderName is the fantasy provider key for Gemini and Vertex AI.
// It is a feature gate: builds with the nogoogle tag exclude this provider.
const googleProviderName = lpgoogle.Name

func (c *coordinator) buildGoogleProvider(baseURL, apiKey string, headers map[string]string) (fantasy.Provider, error) {
	opts := []lpgoogle.Option{
		lpgoogle.WithBaseURL(baseURL),
		lpgoogle.WithGeminiAPIKey(apiKey),
	}
	if c.cfg.Config().Options.Debug {
		httpClient := log.NewHTTPClient()
		opts = append(opts, lpgoogle.WithHTTPClient(httpClient))
	}
	if len(headers) > 0 {
		opts = append(opts, lpgoogle.WithHeaders(headers))
	}
	return lpgoogle.New(opts...)
}

func (c *coordinator) buildGoogleVertexProvider(headers map[string]string, options map[string]string) (fantasy.Provider, error) {
	opts := []lpgoogle.Option{}
	if c.cfg.Config().Options.Debug {
		httpClient := log.NewHTTPClient()
		opts = append(opts, lpgoogle.WithHTTPClient(httpClient))
	}
	if len(headers) > 0 {
		opts = append(opts, lpgoogle.WithHeaders(headers))
	}

	project := options["project"]
	location := options["location"]

	opts = append(opts, lpgoogle.WithVertex(project, location))

	return lpgoogle.New(opts...)
}

// applyGoogleOptions parses merged provider options for Gemini and Vertex.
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
	parsed, err := lpgoogle.ParseOptions(mergedOptions)
	if err == nil {
		options[lpgoogle.Name] = parsed
	}
}

// appendGoogleReasoningMetadata records the Google thought signature on the
// assistant message.
func appendGoogleReasoningMetadata(m *message.Message, reasoning fantasy.ReasoningContent) {
	if googleData, ok := reasoning.ProviderMetadata[lpgoogle.Name]; ok {
		if reasoning, ok := googleData.(*lpgoogle.ReasoningMetadata); ok {
			m.AppendThoughtSignature(reasoning.Signature, reasoning.ToolID)
		}
	}
}
