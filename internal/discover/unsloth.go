package discover

import (
	"context"
	"encoding/json"
	"net/http"

	"charm.land/catwalk/v3/pkg/catwalk"
)

func init() {
	RegisterEnricher("unsloth", &unslothEnricher{})
}

// unslothModelsResponse mirrors the response from Unsloth's
// GET /v1/models endpoint. It follows the OpenAI listing format with an
// extra loaded flag marking the models currently held in memory.
type unslothModelsResponse struct {
	Data []unslothModelEntry `json:"data"`
}

// unslothModelEntry is a single entry from /v1/models.
type unslothModelEntry struct {
	ID     string `json:"id"`
	Loaded bool   `json:"loaded"`
}

// unslothPropsResponse mirrors the llama-server-compatible
// GET /v1/props endpoint Unsloth exposes. Only the fields used to
// enrich discovered models are decoded.
type unslothPropsResponse struct {
	DefaultGenerationSettings unslothGenerationSettings `json:"default_generation_settings"`
}

// unslothGenerationSettings holds the runtime settings llama-server
// reports for the currently loaded model.
type unslothGenerationSettings struct {
	NCtx int64 `json:"n_ctx"`
}

// unslothEnricher fetches model metadata from Unsloth's API and
// populates the context window on the loaded model discovered through
// /v1/models. Unsloth speaks the OpenAI listing dialect, so model
// discovery itself works as-is; only the loaded model's runtime context
// needs an extra lookup, via the llama-server-compatible /v1/props.
type unslothEnricher struct{}

func (e *unslothEnricher) EnrichModels(ctx context.Context, cfg Config, resolver Resolver, models []catwalk.Model) ([]catwalk.Model, error) {
	// Unsloth serves /v1/models at the server root, so the path is
	// built from the root and not from the configured base URL, which
	// commonly already ends in /v1.
	resp, err := doRequest(ctx, http.MethodGet, stripV1Suffix(cfg.BaseURL), "/v1/models", cfg.APIKey, cfg.ExtraHeaders, resolver, nil)
	if err != nil {
		return models, nil
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return models, nil
	}

	var modelsResp unslothModelsResponse
	if err := json.NewDecoder(resp.Body).Decode(&modelsResp); err != nil {
		return models, nil
	}

	loaded := make(map[string]struct{}, len(modelsResp.Data))
	for _, m := range modelsResp.Data {
		if m.Loaded {
			loaded[m.ID] = struct{}{}
		}
	}
	if len(loaded) == 0 {
		return models, nil
	}

	props, err := doRequest(ctx, http.MethodGet, stripV1Suffix(cfg.BaseURL), "/v1/props", cfg.APIKey, cfg.ExtraHeaders, resolver, nil)
	if err != nil {
		return models, nil
	}
	defer props.Body.Close()

	if props.StatusCode != http.StatusOK {
		return models, nil
	}

	var propsResp unslothPropsResponse
	if err := json.NewDecoder(props.Body).Decode(&propsResp); err != nil {
		return models, nil
	}

	nCtx := propsResp.DefaultGenerationSettings.NCtx
	if nCtx <= 0 {
		return models, nil
	}

	for i := range models {
		if _, ok := loaded[models[i].ID]; ok && models[i].ContextWindow == 0 {
			models[i].ContextWindow = nCtx
		}
	}

	return models, nil
}
