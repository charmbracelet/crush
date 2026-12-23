package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/jq"
)

// maxSearchResponseBytes bounds how much of an API provider's response is
// read, so a misbehaving endpoint cannot exhaust memory.
const maxSearchResponseBytes = 5 << 20

// searchProvider runs one search against an API provider: it builds the
// request from the provider's URL, headers, and body program, then maps the
// JSON response to results with its results program.
func searchProvider(ctx context.Context, client *http.Client, p config.WebSearchProvider, query string, maxResults int) ([]SearchResult, error) {
	reqURL := strings.NewReplacer(
		"{query}", url.QueryEscape(query),
		"{count}", strconv.Itoa(maxResults),
		"{api_key}", url.QueryEscape(p.APIKey),
	).Replace(p.URL)

	method, body := http.MethodGet, io.Reader(nil)
	if p.Body != "" {
		payload, err := runSearchProgram(ctx, p.Body, map[string]any{"query": query, "count": maxResults})
		if err != nil {
			return nil, fmt.Errorf("%s body program: %w", p.Name, err)
		}
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("%s body program: %w", p.Name, err)
		}
		method, body = http.MethodPost, bytes.NewReader(data)
	}

	req, err := http.NewRequestWithContext(ctx, method, reqURL, body)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", searchRequestError(p, err))
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	key := strings.NewReplacer("{api_key}", p.APIKey)
	for k, v := range p.Headers {
		req.Header.Set(k, key.Replace(v))
	}

	// Go forwards custom headers such as X-Subscription-Token across hosts
	// on redirect, so a redirect could hand the key to someone else.
	noRedirect := *client
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := noRedirect.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to execute search: %w", searchRequestError(p, err))
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSearchResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}
	if err := searchStatusError(p, resp.StatusCode, data); err != nil {
		return nil, err
	}

	var doc any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s returned a response that is not JSON", p.Name)
	}
	out, err := runSearchProgram(ctx, p.Results, doc)
	if err != nil {
		return nil, fmt.Errorf("%s results program: %w", p.Name, err)
	}
	items, ok := out.([]any)
	if !ok {
		return nil, fmt.Errorf("%s results program must produce an array, got %T", p.Name, out)
	}

	var results []SearchResult
	for _, item := range items {
		m, _ := item.(map[string]any)
		link, _ := m["url"].(string)
		if link == "" {
			continue
		}
		title, _ := m["title"].(string)
		snippet, _ := m["snippet"].(string)
		results = append(results, SearchResult{
			Title:    html.UnescapeString(title),
			Link:     link,
			Snippet:  html.UnescapeString(snippet),
			Position: len(results) + 1,
		})
		if len(results) >= maxResults {
			break
		}
	}
	return results, nil
}

func runSearchProgram(ctx context.Context, source string, input any) (any, error) {
	program, err := jq.Compile(source)
	if err != nil {
		return nil, err
	}
	return program.Run(ctx, input)
}

// searchRequestError returns err without the request's address, which can
// contain the API key: the error reaches the model and the log.
func searchRequestError(p config.WebSearchProvider, err error) error {
	if urlErr, ok := errors.AsType[*url.Error](err); ok {
		err = urlErr.Err
	}
	// What is left can still quote a part of the address, like the host.
	if text := hideSearchKey(p, err.Error()); text != err.Error() {
		return errors.New(text)
	}
	return err
}

// hideSearchKey replaces the API key in text, as it is and as it is written
// in an address.
func hideSearchKey(p config.WebSearchProvider, text string) string {
	if p.APIKey == "" {
		return text
	}
	text = strings.ReplaceAll(text, p.APIKey, "[redacted]")
	return strings.ReplaceAll(text, url.QueryEscape(p.APIKey), "[redacted]")
}

// searchStatusError turns a non-2xx response into an error the model can
// act on. Auth, billing, and quota failures say not to retry, because a
// retry against a paid provider cannot succeed and may be billed.
func searchStatusError(p config.WebSearchProvider, status int, body []byte) error {
	switch {
	case status >= 200 && status < 300:
		return nil
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return fmt.Errorf("%s rejected the API key (HTTP %d). Do not retry; the user needs to fix the key", p.Name, status)
	case status == http.StatusPaymentRequired:
		return fmt.Errorf("%s has no search credit left (HTTP 402). Do not retry; the user needs to top up the account", p.Name)
	case status == http.StatusTooManyRequests:
		return fmt.Errorf("%s is rate-limiting searches or the quota is used up (HTTP 429). Do not retry or rephrase; fetch known URLs directly", p.Name)
	case status >= 300 && status < 400:
		return fmt.Errorf("%s redirected the search (HTTP %d); redirects are not followed so the API key stays with the provider", p.Name, status)
	}
	excerpt := strings.Join(strings.Fields(TruncateUTF8(hideSearchKey(p, string(body)), 200)), " ")
	return fmt.Errorf("%s search failed with HTTP %d: %s", p.Name, status, excerpt)
}
