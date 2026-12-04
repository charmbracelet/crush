package discover

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/stretchr/testify/require"
)

// anthropicCatalog is the shape a Claude plan publishes: a listing whose
// capability tree says which effort levels a model takes, and how much context
// it holds. Nothing here is a field name Crush knows.
const anthropicCatalog = `{
  "data": [
    {"id": "claude-opus-5-5", "display_name": "Claude Opus 5.5",
     "max_input_tokens": 1000000, "max_tokens": 128000,
     "capabilities": {
       "effort": {"supported": true, "low": {"supported": true}, "medium": {"supported": true},
                  "high": {"supported": true}, "xhigh": {"supported": true}, "max": {"supported": true}},
       "thinking": {"supported": true}, "image_input": {"supported": true}}},
    {"id": "claude-opus-4-6", "display_name": "Claude Opus 4.6",
     "max_input_tokens": 1000000, "max_tokens": 128000,
     "capabilities": {
       "effort": {"supported": true, "low": {"supported": true}, "medium": {"supported": true},
                  "high": {"supported": true}, "xhigh": {"supported": false}, "max": {"supported": true}},
       "thinking": {"supported": true}, "image_input": {"supported": true}}},
    {"id": "claude-haiku-4-5", "display_name": "Claude Haiku 4.5",
     "max_input_tokens": 200000, "max_tokens": 64000,
     "capabilities": {
       "effort": {"supported": false, "low": {"supported": false}, "medium": {"supported": false},
                  "high": {"supported": false}, "xhigh": {"supported": false}, "max": {"supported": false}},
       "thinking": {"supported": true}, "image_input": {"supported": false}}}
  ]
}`

// catalogProgram is the mapping the plugin declares: pick the supported rungs
// of the effort ladder, in the ladder's order rather than the response's.
const catalogProgram = `def ladder: ["low", "medium", "high", "xhigh", "max"];
def supported($effort): ladder | map(select(($effort[.] // {})["supported"] == true));
def preferred($levels):
  if ($levels | index("medium")) then "medium"
  elif ($levels | index("high")) then "high"
  elif ($levels | index("low")) then "low"
  else "" end;
def display: {"low": "Low", "medium": "Medium", "high": "High", "xhigh": "X-High", "max": "Max"};
.data | map(
  (.capabilities // {}) as $caps
  | supported($caps.effort // {}) as $levels
  | {id, name: (.display_name // .id), context_window: (.max_input_tokens // 0),
     default_max_tokens: (.max_tokens // 0),
     reasoning: {
       thinking: (if (($caps.thinking // {})["supported"] == true) then "toggleable" else "never" end),
       effort_levels: ($levels | map({value: ., display: display[.]})),
       default_effort_level: preferred($levels)},
     capabilities: {vision: (($caps.image_input // {})["supported"] == true)}})`

func TestCatalogReadsAProvidersOwnListing(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/models", r.URL.Path)
		require.Equal(t, "Bearer at-123", r.Header.Get("Authorization"))
		// A listing can be gated behind a header the inference endpoint does
		// not want; it rides on the catalog call alone.
		require.Equal(t, "2023-06-01", r.Header.Get("anthropic-version"))
		_, _ = w.Write([]byte(anthropicCatalog))
	}))
	defer server.Close()

	models, err := Catalog(context.Background(), CatalogConfig{
		ID:      "plan",
		BaseURL: server.URL,
		Spec: &oauth.CatalogSpec{
			URL:     "/v1/models",
			Program: catalogProgram,
			Headers: map[string]string{"anthropic-version": "2023-06-01"},
		},
		Bearer: "at-123",
	}, &mockResolver{})
	require.NoError(t, err)
	require.Len(t, models, 3)

	opus := models[0]
	require.Equal(t, "claude-opus-5-5", opus.ID)
	require.Equal(t, "Claude Opus 5.5", opus.Name)
	require.Equal(t, int64(1000000), opus.ContextWindow)
	require.Equal(t, int64(128000), opus.DefaultMaxTokens)
	require.True(t, opus.CanReason())
	require.True(t, opus.Capabilities.Vision)
	require.Equal(t, []string{"low", "medium", "high", "xhigh", "max"}, opus.ReasoningEffortLevels())
	require.Equal(t, "medium", opus.Reasoning.DefaultEffortLevel)

	// A rung the listing marks unsupported is left out, and the levels stay
	// in ladder order rather than the order the response listed them.
	require.Equal(t, []string{"low", "medium", "high", "max"}, models[1].ReasoningEffortLevels())

	// A model that takes no effort at all gets no default rather than a
	// made-up one, and reports the smaller window it actually has.
	haiku := models[2]
	require.Empty(t, haiku.ReasoningEffortLevels())
	require.Empty(t, haiku.Reasoning.DefaultEffortLevel)
	require.Equal(t, int64(200000), haiku.ContextWindow)
	require.False(t, haiku.Capabilities.Vision)
}

func TestCatalogMigratesLegacyModels(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"legacy","context_window":200000}]}`))
	}))
	defer server.Close()

	models, err := Catalog(context.Background(), CatalogConfig{
		ID:      "plan",
		BaseURL: server.URL,
		Spec: &oauth.CatalogSpec{
			URL:     "/v1/models",
			Program: `.data | map({id, context_window, can_reason: true, reasoning_levels: ["low", "medium"], default_reasoning_effort: "medium", supports_attachments: true})`,
		},
	}, &mockResolver{})
	require.NoError(t, err)
	require.Len(t, models, 1)
	require.Equal(t, []string{"low", "medium"}, models[0].ReasoningEffortLevels())
	require.Equal(t, "medium", models[0].Reasoning.DefaultEffortLevel)
	require.Equal(t, catwalk.ThinkingToggleable, models[0].Reasoning.Thinking)
	require.True(t, models[0].Capabilities.Vision)
}

// A catalog fills in what a declared model leaves out and leaves alone what it
// sets, so a plugin can pin one field without restating the rest.
func TestCatalogKeepsDeclaredFields(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(anthropicCatalog))
	}))
	defer server.Close()

	models, err := Catalog(context.Background(), CatalogConfig{
		ID:      "plan",
		BaseURL: server.URL,
		Spec: &oauth.CatalogSpec{
			URL: "/v1/models",
			Program: catalogProgram + ` | map(. + {
				type: "responses", max_attachments: 1, options: {temperature: 0.5, top_k: 10}})`,
		},
		Existing: []catwalk.Model{{
			ID:             "claude-opus-5-5",
			Name:           "Pinned Name",
			Type:           catwalk.TypeMessages,
			MaxAttachments: 3,
			Options:        catwalk.ModelOptions{Temperature: new(0.0)},
			Capabilities:   catwalk.Capabilities{Audio: true},
			Reasoning:      catwalk.Reasoning{DefaultEffortLevel: "high"},
		}},
	}, &mockResolver{})
	require.NoError(t, err)
	require.Len(t, models, 3, "declared models are not duplicated by the catalog")

	first := models[0]
	require.Equal(t, "Pinned Name", first.Name, "a declared name wins")
	require.Equal(t, "high", first.Reasoning.DefaultEffortLevel, "a declared effort wins")
	require.Equal(t, int64(1000000), first.ContextWindow, "the catalog fills what was left unset")
	require.Equal(t, []string{"low", "medium", "high", "xhigh", "max"}, first.ReasoningEffortLevels())
	require.True(t, first.Capabilities.Vision, "declared false does not veto a reported capability")
	require.True(t, first.Capabilities.Audio)
	require.Equal(t, catwalk.TypeMessages, first.Type)
	require.Equal(t, 3, first.MaxAttachments)
	require.Equal(t, catwalk.ModelOptions{Temperature: new(0.0), TopK: new(int64(10))}, first.Options)

	// A declared model the catalog never lists survives as it was.
	models, err = Catalog(context.Background(), CatalogConfig{
		ID:       "plan",
		BaseURL:  server.URL,
		Spec:     &oauth.CatalogSpec{URL: "/v1/models", Program: catalogProgram},
		Existing: []catwalk.Model{{ID: "claude-from-the-future", Name: "Unreleased"}},
	}, &mockResolver{})
	require.NoError(t, err)
	require.Len(t, models, 4)
	require.Equal(t, "claude-from-the-future", models[0].ID)
	require.Equal(t, "Unreleased", models[0].Name)
}

// A program that maps one entry rather than the listing returns an object, and
// an entry with no id cannot be selected, so it is dropped.
func TestCatalogAcceptsSingleEntryAndDropsNameless(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"model": {"id": "only", "display_name": "Only"}}`))
	}))
	defer server.Close()

	models, err := Catalog(context.Background(), CatalogConfig{
		ID:      "plan",
		BaseURL: server.URL,
		Spec:    &oauth.CatalogSpec{URL: "/v1/models", Program: `.model | {id, name: .display_name}`},
	}, &mockResolver{})
	require.NoError(t, err)
	require.Len(t, models, 1)
	require.Equal(t, "only", models[0].ID)

	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data": [{"display_name": "no id"}, {"id": "kept"}]}`))
	})
	models, err = Catalog(context.Background(), CatalogConfig{
		ID:      "plan",
		BaseURL: server.URL,
		Spec:    &oauth.CatalogSpec{URL: "/v1/models", Program: `.data | map({id, name: .display_name})`},
	}, &mockResolver{})
	require.NoError(t, err)
	require.Len(t, models, 1)
	require.Equal(t, "kept", models[0].ID)
}

// Some gateways serve their catalog the way they serve their quota: over
// POST, answering any client but only to an empty JSON body.
func TestCatalogPostsWhenTheGatewayDemandsIt(t *testing.T) {
	t.Parallel()

	var sawMethod, sawBody, sawContentType string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawMethod = r.Method
		sawContentType = r.Header.Get("Content-Type")
		raw, _ := io.ReadAll(r.Body)
		sawBody = string(raw)
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprint(w, `{"data": [{"id": "posted", "display_name": "Posted"}]}`)
	}))
	defer server.Close()

	models, err := Catalog(context.Background(), CatalogConfig{
		ID:      "plan",
		BaseURL: server.URL,
		Spec: &oauth.CatalogSpec{
			URL:     "/v1internal:fetchAvailableModels",
			Method:  "POST",
			Program: `.data | map({id, name: .display_name})`,
		},
	}, &mockResolver{})
	require.NoError(t, err)
	require.Len(t, models, 1)
	require.Equal(t, "posted", models[0].ID)
	require.Equal(t, http.MethodPost, sawMethod)
	require.Equal(t, "application/json", sawContentType)
	require.JSONEq(t, "{}", sawBody, "a POST catalog defaults to an empty body")
}

func TestCatalogErrors(t *testing.T) {
	t.Parallel()

	_, err := Catalog(context.Background(), CatalogConfig{
		ID: "plan", Spec: &oauth.CatalogSpec{URL: "/v1/models"},
	}, &mockResolver{})
	require.ErrorContains(t, err, "names no url or program")

	_, err = Catalog(context.Background(), CatalogConfig{
		ID:   "plan",
		Spec: &oauth.CatalogSpec{URL: "/v1/models", Program: `if`},
	}, &mockResolver{})
	require.ErrorContains(t, err, "catalog program for provider plan")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error": "expired"}`))
	}))
	defer server.Close()

	_, err = Catalog(context.Background(), CatalogConfig{
		ID:      "plan",
		BaseURL: server.URL,
		Spec:    &oauth.CatalogSpec{URL: "/v1/models", Program: `.data`},
	}, &mockResolver{})
	require.ErrorContains(t, err, "401")
}
