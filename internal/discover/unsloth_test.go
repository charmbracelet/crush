package discover

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/stretchr/testify/require"
)

func TestUnslothEnricher(t *testing.T) {
	t.Parallel()

	t.Run("populates context window on the loaded model", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v1/models":
				json.NewEncoder(w).Encode(unslothModelsResponse{
					Data: []unslothModelEntry{
						{ID: "unsloth/gemma-4-26B-A4B-it-GGUF", Loaded: true},
						{ID: "unsloth/Qwen4-35B-A3B-GGUF", Loaded: false},
					},
				})
			case "/v1/props":
				json.NewEncoder(w).Encode(unslothPropsResponse{
					DefaultGenerationSettings: unslothGenerationSettings{NCtx: 131072},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		cfg := Config{ID: "test-unsloth", BaseURL: srv.URL}
		models := []catwalk.Model{
			{ID: "unsloth/gemma-4-26B-A4B-it-GGUF"},
			{ID: "unsloth/Qwen4-35B-A3B-GGUF"},
		}

		e := &unslothEnricher{}
		result, err := e.EnrichModels(context.Background(), cfg, &mockResolver{}, models)
		require.NoError(t, err)
		require.Len(t, result, 2)
		require.Equal(t, int64(131072), result[0].ContextWindow)
		require.Equal(t, int64(0), result[1].ContextWindow)
	})

	t.Run("base URL that already ends in /v1", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v1/models":
				json.NewEncoder(w).Encode(unslothModelsResponse{
					Data: []unslothModelEntry{{ID: "m1", Loaded: true}},
				})
			case "/v1/props":
				json.NewEncoder(w).Encode(unslothPropsResponse{
					DefaultGenerationSettings: unslothGenerationSettings{NCtx: 8192},
				})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		cfg := Config{ID: "test-unsloth", BaseURL: srv.URL + "/v1"}
		models := []catwalk.Model{{ID: "m1"}}

		e := &unslothEnricher{}
		result, err := e.EnrichModels(context.Background(), cfg, &mockResolver{}, models)
		require.NoError(t, err)
		require.Equal(t, int64(8192), result[0].ContextWindow,
			"a base URL with /v1 must not be asked for /v1/v1/models")
	})

	t.Run("preserves existing non-zero context window", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(unslothModelsResponse{
				Data: []unslothModelEntry{{ID: "m1", Loaded: true}},
			})
		}))
		defer srv.Close()

		cfg := Config{ID: "test-unsloth", BaseURL: srv.URL}
		models := []catwalk.Model{{ID: "m1", ContextWindow: 65536}}

		e := &unslothEnricher{}
		result, err := e.EnrichModels(context.Background(), cfg, &mockResolver{}, models)
		require.NoError(t, err)
		require.Equal(t, int64(65536), result[0].ContextWindow)
	})

	t.Run("returns models unchanged when nothing is loaded", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(unslothModelsResponse{
				Data: []unslothModelEntry{{ID: "m1", Loaded: false}},
			})
		}))
		defer srv.Close()

		cfg := Config{ID: "test-unsloth", BaseURL: srv.URL}
		models := []catwalk.Model{{ID: "m1"}}

		e := &unslothEnricher{}
		result, err := e.EnrichModels(context.Background(), cfg, &mockResolver{}, models)
		require.NoError(t, err)
		require.Len(t, result, 1)
		require.Equal(t, int64(0), result[0].ContextWindow)
	})

	t.Run("returns models unchanged on HTTP error", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer srv.Close()

		cfg := Config{ID: "test-unsloth", BaseURL: srv.URL}
		models := []catwalk.Model{{ID: "m1"}}

		e := &unslothEnricher{}
		result, err := e.EnrichModels(context.Background(), cfg, &mockResolver{}, models)
		require.NoError(t, err)
		require.Len(t, result, 1)
		require.Equal(t, int64(0), result[0].ContextWindow)
	})

	t.Run("returns models unchanged when props is unavailable", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/v1/models" {
				json.NewEncoder(w).Encode(unslothModelsResponse{
					Data: []unslothModelEntry{{ID: "m1", Loaded: true}},
				})
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()

		cfg := Config{ID: "test-unsloth", BaseURL: srv.URL}
		models := []catwalk.Model{{ID: "m1"}}

		e := &unslothEnricher{}
		result, err := e.EnrichModels(context.Background(), cfg, &mockResolver{}, models)
		require.NoError(t, err)
		require.Len(t, result, 1)
		require.Equal(t, int64(0), result[0].ContextWindow)
	})

	t.Run("returns models unchanged on invalid JSON", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte("not json"))
		}))
		defer srv.Close()

		cfg := Config{ID: "test-unsloth", BaseURL: srv.URL}
		models := []catwalk.Model{{ID: "m1"}}

		e := &unslothEnricher{}
		result, err := e.EnrichModels(context.Background(), cfg, &mockResolver{}, models)
		require.NoError(t, err)
		require.Len(t, result, 1)
		require.Equal(t, int64(0), result[0].ContextWindow)
	})
}
