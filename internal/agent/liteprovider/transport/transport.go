//go:build liteprovider

// Package transport provides a small HTTP client for the lite provider
// backends. It handles JSON marshaling, extra-body merging, gzip request
// bodies, header merging, and provider error decoding.
package transport

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"

	"charm.land/fantasy"
)

// Options configures a Client.
type Options struct {
	HTTPClient *http.Client
	Headers    http.Header
	Debug      bool
}

// Request describes a single HTTP request.
type Request struct {
	Method    string
	URL       string
	Headers   http.Header
	Body      any
	ExtraBody map[string]any
	Gzip      bool
}

// Client is an HTTP client with provider-friendly defaults.
type Client struct {
	httpClient *http.Client
	headers    http.Header
	debug      bool
}

// New returns a Client configured with opts.
func New(opts Options) *Client {
	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	return &Client{
		httpClient: httpClient,
		headers:    opts.Headers.Clone(),
		debug:      opts.Debug,
	}
}

// Do sends req and returns the response with its body still open.
func (c *Client) Do(ctx context.Context, req *Request) (*http.Response, error) {
	body, hasBody, err := c.encodeBody(req)
	if err != nil {
		return nil, err
	}

	var reader io.Reader
	if hasBody {
		reader = bytes.NewReader(body)
	}

	httpReq, err := http.NewRequestWithContext(ctx, req.Method, req.URL, reader)
	if err != nil {
		return nil, err
	}

	headers := c.headers.Clone()
	if headers == nil {
		headers = make(http.Header)
	}
	for key, values := range req.Headers {
		headers[http.CanonicalHeaderKey(key)] = append([]string(nil), values...)
	}

	if hasBody && headers.Get("Content-Type") == "" {
		headers.Set("Content-Type", "application/json")
	}
	if req.Gzip {
		headers.Set("Content-Encoding", "gzip")
	}
	httpReq.Header = headers

	if c.debug {
		log.Printf("liteprovider transport: %s %s", httpReq.Method, httpReq.URL)
		if hasBody {
			log.Printf("liteprovider transport: request body: %s", body)
		}
	}

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	if c.debug {
		log.Printf("liteprovider transport: %s %s -> %d", httpReq.Method, httpReq.URL, resp.StatusCode)
	}
	return resp, nil
}

func (c *Client) encodeBody(req *Request) ([]byte, bool, error) {
	var body []byte
	hasBody := req.Body != nil || len(req.ExtraBody) > 0
	if hasBody {
		if len(req.ExtraBody) > 0 {
			merged, err := mergeExtraBody(req.Body, req.ExtraBody)
			if err != nil {
				return nil, false, err
			}
			body = merged
		} else {
			encoded, err := json.Marshal(req.Body)
			if err != nil {
				return nil, false, fmt.Errorf("marshal request body: %w", err)
			}
			body = encoded
		}
	}

	if req.Gzip {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		if _, err := zw.Write(body); err != nil {
			return nil, false, fmt.Errorf("gzip request body: %w", err)
		}
		if err := zw.Close(); err != nil {
			return nil, false, fmt.Errorf("gzip request body: %w", err)
		}
		body = buf.Bytes()
		hasBody = true
	}

	return body, hasBody, nil
}

func mergeExtraBody(body any, extra map[string]any) ([]byte, error) {
	object := make(map[string]any)
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("marshal request body: %w", err)
		}
		if err := json.Unmarshal(encoded, &object); err != nil {
			return nil, fmt.Errorf("request body must be a JSON object to merge extra body: %w", err)
		}
	}
	for key, value := range extra {
		object[key] = value
	}
	merged, err := json.Marshal(object)
	if err != nil {
		return nil, fmt.Errorf("marshal merged request body: %w", err)
	}
	return merged, nil
}

// ErrorFromResponse reads and closes the response body and, for status codes
// at or above 400, returns a *fantasy.ProviderError. It returns nil for a
// response with a status below 400.
func ErrorFromResponse(resp *http.Response) error {
	if resp == nil {
		return fmt.Errorf("nil response")
	}

	body := []byte{}
	if resp.Body != nil {
		read, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return fmt.Errorf("read error response body: %w", err)
		}
		body = read
	}

	if resp.StatusCode < 400 {
		return nil
	}

	title := fantasy.ErrorTitleForStatusCode(resp.StatusCode)
	message, errorType := parseErrorBody(body)

	providerErr := &fantasy.ProviderError{
		Title:           title,
		Message:         message,
		StatusCode:      resp.StatusCode,
		ResponseBody:    body,
		ResponseHeaders: headerMap(resp.Header),
		ErrorType:       errorType,
	}
	if resp.Request != nil && resp.Request.URL != nil {
		providerErr.URL = resp.Request.URL.String()
	}
	if providerErr.Message == "" {
		providerErr.Message = resp.Status
	}
	return providerErr
}

type openAIErrorEnvelope struct {
	Error json.RawMessage `json:"error"`
}

type openAIErrorBody struct {
	Message string          `json:"message"`
	Type    string          `json:"type"`
	Code    json.RawMessage `json:"code"`
	Param   string          `json:"param"`
}

type anthropicErrorEnvelope struct {
	Type  string `json:"type"`
	Error struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		Code    string `json:"code"`
	} `json:"error"`
}

func parseErrorBody(body []byte) (message, errorType string) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return "", ""
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return strings.TrimSpace(string(body)), ""
	}

	// Anthropic: {"type":"error","error":{"type":"...","message":"..."}}.
	var anthropic anthropicErrorEnvelope
	if err := json.Unmarshal(trimmed, &anthropic); err == nil && anthropic.Type == "error" {
		if anthropic.Error.Message != "" || anthropic.Error.Type != "" {
			return anthropic.Error.Message, anthropic.Error.Type
		}
	}

	// OpenAI and compatible: {"error":{"message":"...","type":"...","code":"..."}}.
	if errRaw, ok := raw["error"]; ok {
		var asString string
		if err := json.Unmarshal(errRaw, &asString); err == nil {
			return asString, ""
		}
		var openAI openAIErrorBody
		if err := json.Unmarshal(errRaw, &openAI); err == nil {
			return openAI.Message, compareOr(openAI.Type, openAI.CodeString())
		}
	}

	// A flat error object: {"message":"...","type":"...","code":"..."}.
	var flat openAIErrorBody
	if err := json.Unmarshal(trimmed, &flat); err == nil {
		if flat.Message != "" || flat.Type != "" {
			return flat.Message, compareOr(flat.Type, flat.CodeString())
		}
	}

	return strings.TrimSpace(string(body)), ""
}

func (e openAIErrorBody) CodeString() string {
	if len(e.Code) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(e.Code, &s); err == nil {
		return s
	}
	return string(e.Code)
}

func compareOr(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func headerMap(in http.Header) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in)*2)
	for key, values := range in {
		if len(values) == 0 {
			continue
		}
		value := values[len(values)-1]
		out[key] = value
		out[strings.ToLower(key)] = value
	}
	return out
}
