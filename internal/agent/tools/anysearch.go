package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	defaultAnySearchAPIURL = "https://api.anysearch.com"
	// maxAnySearchResults is the documented limit for /v1/search.
	maxAnySearchResults = 10
)

// anySearchAPIKey returns the optional AnySearch credential. Keeping the key
// in the environment means it is never written to Crush configuration, logs,
// tool output, or the repository.
func anySearchAPIKey() string {
	return strings.TrimSpace(os.Getenv("ANYSEARCH_API_KEY"))
}

// anySearchEndpoint builds an endpoint from ANYSEARCH_API_URL. The variable
// may point at the API root or at /v1/search, which makes local HTTP testing
// and compatible gateways straightforward.
func anySearchEndpoint(path string) string {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("ANYSEARCH_API_URL")), "/")
	if base == "" {
		base = defaultAnySearchAPIURL
	}
	base = strings.TrimSuffix(base, "/v1/search")
	base = strings.TrimSuffix(base, "/v1/extract")
	return base + path
}

type anySearchSearchRequest struct {
	Query    string         `json:"query"`
	Max      int            `json:"max_results,omitempty"`
	Tag      string         `json:"tag,omitempty"`
	Zone     string         `json:"zone,omitempty"`
	Language string         `json:"language,omitempty"`
	Params   map[string]any `json:"params,omitempty"`
}

type anySearchResult struct {
	Title       string `json:"title"`
	URL         string `json:"url"`
	Link        string `json:"link"`
	Snippet     string `json:"snippet"`
	Content     string `json:"content"`
	PublishedAt string `json:"published_at"`
}

type anySearchEnvelope struct {
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

type anySearchResultsData struct {
	Results []anySearchResult `json:"results"`
}

func doAnySearchRequest(ctx context.Context, client *http.Client, path string, payload any) (json.RawMessage, error) {
	if client == nil {
		client = DefaultHTTPClient(30 * time.Second)
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("failed to encode AnySearch request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, anySearchEndpoint(path), bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("failed to create AnySearch request: %w", err)
	}
	if key := anySearchAPIKey(); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	req.Header.Set("Content-Type", "application/json")

	// Never follow redirects for API calls. A redirecting endpoint could
	// otherwise cause credentials to be forwarded to a different origin.
	requestClient := *client
	requestClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	resp, err := requestClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to execute AnySearch request: %w", err)
	}
	defer resp.Body.Close()

	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, fmt.Errorf("failed to read AnySearch response: %w", err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		requestID := resp.Header.Get("X-Request-ID")
		if requestID == "" {
			requestID = "unknown"
		}
		return nil, fmt.Errorf("AnySearch request failed with HTTP %d; request_id=%s", resp.StatusCode, requestID)
	}

	var envelope anySearchEnvelope
	if err := json.Unmarshal(responseBody, &envelope); err != nil {
		return nil, fmt.Errorf("failed to decode AnySearch response: %w", err)
	}
	if len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		if envelope.Message == "" {
			envelope.Message = "response did not include data"
		}
		return nil, fmt.Errorf("AnySearch request failed: %s", envelope.Message)
	}
	return envelope.Data, nil
}

func searchAnySearch(ctx context.Context, client *http.Client, params WebSearchParams) ([]SearchResult, error) {
	payload := anySearchSearchRequest{
		Query:    params.Query,
		Max:      params.MaxResults,
		Tag:      params.Tag,
		Zone:     params.Zone,
		Language: params.Language,
		Params:   params.Params,
	}
	raw, err := doAnySearchRequest(ctx, client, "/v1/search", payload)
	if err != nil {
		return nil, err
	}

	var data anySearchResultsData
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, fmt.Errorf("failed to decode AnySearch results: %w", err)
	}
	results := make([]SearchResult, 0, len(data.Results))
	for i, result := range data.Results {
		link := result.URL
		if link == "" {
			link = result.Link
		}
		snippet := strings.TrimSpace(result.Snippet)
		if snippet == "" {
			snippet = strings.TrimSpace(result.Content)
		}
		if len(snippet) > 2000 {
			snippet = truncateUTF8(snippet, 2000)
		}
		results = append(results, SearchResult{
			Title:    result.Title,
			Link:     link,
			Snippet:  snippet,
			Position: i + 1,
		})
	}
	return results, nil
}

func extractAnySearch(ctx context.Context, client *http.Client, targetURL string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(targetURL))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil {
		return "", fmt.Errorf("AnySearch extraction requires an absolute public HTTP(S) URL")
	}

	raw, err := doAnySearchRequest(ctx, client, "/v1/extract", map[string]string{"url": parsed.String()})
	if err != nil {
		return "", err
	}

	var data struct {
		Title   string `json:"title"`
		Content string `json:"content"`
		URL     string `json:"url"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		var content string
		if json.Unmarshal(raw, &content) == nil {
			return content, nil
		}
		return "", fmt.Errorf("failed to decode AnySearch extraction: %w", err)
	}
	if data.Content == "" {
		return "", fmt.Errorf("AnySearch extraction returned no content")
	}
	if data.Title != "" {
		return "# " + data.Title + "\n\n" + data.Content, nil
	}
	return data.Content, nil
}

func truncateUTF8(value string, maxBytes int) string {
	if len(value) <= maxBytes {
		return value
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut] + "…"
}
