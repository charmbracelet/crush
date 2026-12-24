package discover

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"

	"charm.land/catwalk/v3/pkg/catwalk"
)

func init() {
	RegisterEnricher("ollama", &ollamaEnricher{})
}

// ollamaShowResponse mirrors the response from Ollama's POST /api/show
// endpoint. Only the fields we care about are decoded.
type ollamaShowResponse struct {
	ModelInfo    map[string]any `json:"model_info"`
	Capabilities []string       `json:"capabilities"`
	// ServingContextLength is set when config fixes the window Ollama runs.
	ServingContextLength int64 `json:"serving_context_length"`
	// RemoteHost is set for cloud models, whose serving window is not local.
	RemoteHost string `json:"remote_host"`
}

// ollamaPsResponse mirrors GET /api/ps.
type ollamaPsResponse struct {
	Models []ollamaRunningModel `json:"models"`
}

// ollamaRunningModel is a loaded model and the window it was loaded with.
type ollamaRunningModel struct {
	Model         string `json:"model"`
	ContextLength int64  `json:"context_length"`
}

// ollamaEnricher fetches model metadata from Ollama's /api/show
// endpoint and populates context window on discovered models. A model
// Ollama says cannot call tools is left out, since Crush sends tools on
// every request and Ollama refuses them for such a model.
type ollamaEnricher struct{}

func (e *ollamaEnricher) EnrichModels(ctx context.Context, cfg Config, resolver Resolver, models []catwalk.Model) ([]catwalk.Model, error) {
	// Collect indices that need enrichment.
	var needEnrichment []int
	for i := range models {
		if models[i].ContextWindow == 0 {
			needEnrichment = append(needEnrichment, i)
		}
	}
	if len(needEnrichment) == 0 {
		return models, nil
	}

	// Fetch metadata concurrently with bounded parallelism.
	type result struct {
		index         int
		contextLength int64
		noTools       bool
	}

	// Fetched first so each model's window is decided in one place.
	running := loadedContextLengths(ctx, cfg, resolver)

	results := make([]result, len(needEnrichment))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 5) // Max 5 concurrent requests.

	for ri, idx := range needEnrichment {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()

			resp, err := doRequest(ctx, http.MethodPost, stripV1Suffix(cfg.BaseURL), "/api/show",
				cfg.APIKey, cfg.ExtraHeaders, resolver,
				map[string]string{"model": models[idx].ID})
			if err != nil {
				return
			}
			defer resp.Body.Close()

			var showResp ollamaShowResponse
			if err := json.NewDecoder(resp.Body).Decode(&showResp); err != nil {
				return
			}

			results[ri] = result{
				index:         idx,
				contextLength: contextWindow(showResp, running[ollamaModelKey(models[idx].ID)]),
				noTools:       lacksTools(showResp.Capabilities),
			}
		})
	}
	wg.Wait()

	var dropped []int
	for _, r := range results {
		if r.noTools {
			slog.Warn("Leaving out an Ollama model that cannot call tools",
				"provider", cfg.ID, "model", models[r.index].ID,
				"hint", "its template has no tools; Ollama's /api/show lists its capabilities")
			dropped = append(dropped, r.index)
			continue
		}
		if r.contextLength > 0 {
			models[r.index].ContextWindow = r.contextLength
		}
	}
	if len(dropped) == 0 {
		return models, nil
	}
	kept := make([]catwalk.Model, 0, len(models)-len(dropped))
	for i, m := range models {
		if !slices.Contains(dropped, i) {
			kept = append(kept, m)
		}
	}
	return kept, nil
}

// contextWindow picks the window Crush should assume for a model: the
// configured serving window, capped by the trained maximum, else the trained
// maximum. A loaded model's running window only ever lowers it, since another
// client may have loaded it with a window Crush will not get.
func contextWindow(show ollamaShowResponse, running int64) int64 {
	trained := extractContextLength(show.ModelInfo)
	serving := show.ServingContextLength
	if show.RemoteHost != "" {
		serving = 0
	}
	if trained > 0 && serving > trained {
		serving = trained
	}
	window := cmp.Or(serving, trained)
	if running > 0 && (window == 0 || running < window) {
		window = running
	}
	return window
}

// loadedContextLengths returns the running context window of each model
// Ollama has loaded, keyed by ollamaModelKey. Failures return nothing.
func loadedContextLengths(ctx context.Context, cfg Config, resolver Resolver) map[string]int64 {
	resp, err := doRequest(ctx, http.MethodGet, stripV1Suffix(cfg.BaseURL), "/api/ps",
		cfg.APIKey, cfg.ExtraHeaders, resolver, nil)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	var ps ollamaPsResponse
	if json.NewDecoder(resp.Body).Decode(&ps) != nil {
		return nil
	}
	out := make(map[string]int64, len(ps.Models))
	for _, m := range ps.Models {
		if m.ContextLength > 0 {
			out[ollamaModelKey(m.Model)] = m.ContextLength
		}
	}
	return out
}

// ollamaModelKey names a model the same whether or not ":latest" is
// spelled out, as Ollama treats both as one.
func ollamaModelKey(id string) string {
	return strings.TrimSuffix(id, ":latest")
}

// lacksTools reports whether Ollama's capabilities for a model say it
// cannot call tools. An Ollama too old to report capabilities says
// nothing, and the model is kept.
func lacksTools(capabilities []string) bool {
	return len(capabilities) > 0 && !slices.Contains(capabilities, "tools")
}

// extractContextLength finds the context_length value in Ollama's
// model_info map. The key is architecture-specific (e.g.
// "llama.context_length", "qwen2.context_length"), so we scan for any
// key ending in ".context_length".
func extractContextLength(info map[string]any) int64 {
	for k, v := range info {
		if !strings.HasSuffix(k, ".context_length") {
			continue
		}
		switch n := v.(type) {
		case float64:
			return int64(n)
		case int64:
			return n
		case json.Number:
			i, err := n.Int64()
			if err == nil {
				return i
			}
		}
	}
	return 0
}
