package discover

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
)

// httpClient is shared across all discovery and enrichment calls. It
// has a reasonable timeout so individual requests cannot block forever
// even if the caller forgets to set a context deadline.
var httpClient = &http.Client{Timeout: 10 * time.Second}

// stripV1Suffix removes a trailing /v1 from a base URL. Enricher
// endpoints (e.g. Ollama's /api/show, LM Studio's /api/v1/models) are
// served at the server root, not under the OpenAI-compatible /v1
// prefix. Since provider configs typically include /v1 in the base URL
// for chat completions, enrichers must strip it before constructing
// their own request paths.
func stripV1Suffix(baseURL string) string {
	return strings.TrimSuffix(strings.TrimRight(baseURL, "/"), "/v1")
}

// doRequest builds and executes an authenticated HTTP request using the
// shared client. It resolves variable references in the base URL, API
// key, and extra headers via the provided Resolver. The path is joined
// to the base URL with proper slash handling.
func doRequest(ctx context.Context, method, baseURL, path, apiKey string, extraHeaders map[string]string, resolver Resolver, body any) (*http.Response, error) {
	resolvedBase, _ := resolver.ResolveValue(baseURL)
	resolvedKey, _ := resolver.ResolveValue(apiKey)

	// An empty path means the base URL is already the whole endpoint.
	// Appending nothing, rather than a bare slash, keeps a caller that names
	// a full URL (a catalog a plugin declares, say) from drifting by one.
	url := strings.TrimRight(resolvedBase, "/")
	if path != "" {
		url += "/" + strings.TrimLeft(path, "/")
	}

	var reqBody *bytes.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("marshaling request body: %w", err)
		}
		reqBody = bytes.NewReader(data)
	}

	var req *http.Request
	var err error
	if reqBody != nil {
		req, err = http.NewRequestWithContext(ctx, method, url, reqBody)
	} else {
		req, err = http.NewRequestWithContext(ctx, method, url, nil)
	}
	if err != nil {
		return nil, err
	}

	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if resolvedKey != "" {
		req.Header.Set("Authorization", "Bearer "+resolvedKey)
	}
	for k, v := range extraHeaders {
		resolved, err := resolver.ResolveValue(v)
		if err != nil || resolved == "" {
			continue
		}
		req.Header.Set(k, resolved)
	}

	return httpClient.Do(req)
}

// Config holds the provider configuration needed for model discovery.
type Config struct {
	ID           string
	BaseURL      string
	APIKey       string
	ExtraHeaders map[string]string
	// Existing models from config — IDs present in this list are skipped
	// during discovery (user-specified models win).
	ExistingModels []catwalk.Model
}

// Resolver resolves variable references (e.g. $ENV_VAR) in config values.
type Resolver interface {
	ResolveValue(val string) (string, error)
}

// modelCapabilities holds optional nested metadata some OpenAI-compatible
// providers embed in /models entries (e.g. 9Router exposes contextWindow
// here rather than at the top level).
type modelCapabilities struct {
	ContextWindow int64 `json:"contextWindow"`
}

type modelsResponse struct {
	Data []struct {
		ID                  string            `json:"id"`
		Object              string            `json:"object"`
		Created             int64             `json:"created"`
		OwnedBy             string            `json:"owned_by"`
		ContextLength       *int64            `json:"context_length"`
		ContextWindow       *int64            `json:"context_window"`
		MaxCompletionTokens *int64            `json:"max_completion_tokens"`
		Capabilities        modelCapabilities `json:"capabilities"`
	} `json:"data"`
}

// DiscoverModels fetches available models from the provider's /models endpoint.
// It uses the provided context for cancellation and timeout; callers should set
// a deadline (e.g. context.WithTimeout) to avoid blocking indefinitely.
// Models whose IDs already appear in cfg.ExistingModels are skipped —
// user-specified models take precedence.
func DiscoverModels(ctx context.Context, cfg Config, resolver Resolver) ([]catwalk.Model, error) {
	resp, err := doRequest(ctx, http.MethodGet, cfg.BaseURL, "/models", cfg.APIKey, cfg.ExtraHeaders, resolver, nil)
	if err != nil {
		return nil, fmt.Errorf("discover models for provider %s: %w", cfg.ID, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("discover models for provider %s: %s", cfg.ID, resp.Status)
	}

	var modelsResp modelsResponse
	if err := json.NewDecoder(resp.Body).Decode(&modelsResp); err != nil {
		return nil, fmt.Errorf("discover models for provider %s: %w", cfg.ID, err)
	}

	// Build set of existing model IDs to skip.
	existing := make(map[string]struct{}, len(cfg.ExistingModels))
	for _, m := range cfg.ExistingModels {
		existing[m.ID] = struct{}{}
	}

	// Start with user-specified models.
	result := make([]catwalk.Model, len(cfg.ExistingModels))
	copy(result, cfg.ExistingModels)

	// Append discovered models not already in the list.
	for _, e := range modelsResp.Data {
		if _, ok := existing[e.ID]; ok {
			continue
		}
		m := catwalk.Model{
			ID:   e.ID,
			Name: e.ID,
		}
		// Populate context window from whichever field the provider
		// exposes: prefer top-level context_window, then context_length,
		// then a nested capabilities.contextWindow (e.g. 9Router).
		// Standard OpenAI-style responses omit all of these, leaving the
		// value at zero — which is fine, specialized enrichers can fill
		// it in later.
		switch {
		case e.ContextWindow != nil && *e.ContextWindow > 0:
			m.ContextWindow = *e.ContextWindow
		case e.ContextLength != nil && *e.ContextLength > 0:
			m.ContextWindow = *e.ContextLength
		case e.Capabilities.ContextWindow > 0:
			m.ContextWindow = e.Capabilities.ContextWindow
		}
		if e.MaxCompletionTokens != nil && *e.MaxCompletionTokens > 0 {
			m.DefaultMaxTokens = *e.MaxCompletionTokens
		}
		result = append(result, m)
	}

	return result, nil
}
