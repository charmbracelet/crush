//go:build liteprovider

package transport

import (
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"charm.land/fantasy"
)

func TestDoMergesExtraBodyAndHeaders(t *testing.T) {
	t.Parallel()

	var gotBody map[string]any
	var gotHeader http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Clone()
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		if err := json.Unmarshal(raw, &gotBody); err != nil {
			t.Errorf("unmarshal body: %v", err)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok")
	}))
	defer server.Close()

	client := New(Options{
		Headers: http.Header{
			"X-Default":  {"default"},
			"X-Override": {"default"},
		},
	})

	body := struct {
		Model  string `json:"model"`
		Stream bool   `json:"stream"`
	}{Model: "test-model", Stream: false}

	resp, err := client.Do(t.Context(), &Request{
		Method:    http.MethodPost,
		URL:       server.URL,
		Headers:   http.Header{"X-Override": {"request"}, "X-Request": {"request"}},
		Body:      body,
		ExtraBody: map[string]any{"stream": true, "extra": "value"},
	})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer resp.Body.Close()

	if gotBody["model"] != "test-model" {
		t.Errorf("model = %v, want test-model", gotBody["model"])
	}
	if gotBody["stream"] != true {
		t.Errorf("stream = %v, want true (extra body should override)", gotBody["stream"])
	}
	if gotBody["extra"] != "value" {
		t.Errorf("extra = %v, want value", gotBody["extra"])
	}

	if got := gotHeader.Get("X-Default"); got != "default" {
		t.Errorf("X-Default = %q, want default", got)
	}
	if got := gotHeader.Get("X-Override"); got != "request" {
		t.Errorf("X-Override = %q, want request", got)
	}
	if got := gotHeader.Get("X-Request"); got != "request" {
		t.Errorf("X-Request = %q, want request", got)
	}
	if got := gotHeader.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
}

func TestDoDoesNotMutateDefaultHeaders(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	defaults := http.Header{"X-Default": {"one"}}
	client := New(Options{Headers: defaults})

	resp, err := client.Do(t.Context(), &Request{
		Method:  http.MethodGet,
		URL:     server.URL,
		Headers: http.Header{"X-Default": {"two"}},
	})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	resp.Body.Close()

	if got := defaults.Get("X-Default"); got != "one" {
		t.Fatalf("default headers mutated: %q", got)
	}
}

func TestDoSendsGzipBody(t *testing.T) {
	t.Parallel()

	var encoding string
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		encoding = r.Header.Get("Content-Encoding")
		zr, err := gzip.NewReader(r.Body)
		if err != nil {
			t.Errorf("gzip reader: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer zr.Close()
		if err := json.NewDecoder(zr).Decode(&body); err != nil {
			t.Errorf("decode gzip body: %v", err)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client := New(Options{})
	resp, err := client.Do(t.Context(), &Request{
		Method: http.MethodPost,
		URL:    server.URL,
		Body:   map[string]any{"hello": "world"},
		Gzip:   true,
	})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	resp.Body.Close()

	if encoding != "gzip" {
		t.Errorf("Content-Encoding = %q, want gzip", encoding)
	}
	if body["hello"] != "world" {
		t.Errorf("decoded body = %#v", body)
	}
}

func TestErrorFromResponseOpenAIShape(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Request-Id", "req-123")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"message":"rate limited","type":"rate_limit_error","code":"rate_limit_exceeded"}}`)
	}))
	defer server.Close()

	client := New(Options{})
	resp, err := client.Do(t.Context(), &Request{Method: http.MethodGet, URL: server.URL})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	got := ErrorFromResponse(resp)
	providerErr, ok := got.(*fantasy.ProviderError)
	if !ok {
		t.Fatalf("error type = %T, want *fantasy.ProviderError", got)
	}
	if providerErr.StatusCode != http.StatusTooManyRequests {
		t.Errorf("StatusCode = %d, want %d", providerErr.StatusCode, http.StatusTooManyRequests)
	}
	if providerErr.Message != "rate limited" {
		t.Errorf("Message = %q, want rate limited", providerErr.Message)
	}
	if providerErr.ErrorType != "rate_limit_exceeded" {
		t.Errorf("ErrorType = %q, want rate_limit_exceeded", providerErr.ErrorType)
	}
	if providerErr.Title == "" {
		t.Errorf("Title is empty")
	}
	if providerErr.ResponseHeaders["X-Request-Id"] != "req-123" {
		t.Errorf("response headers missing request id: %#v", providerErr.ResponseHeaders)
	}
}

func TestErrorFromResponseAnthropicShape(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(529)
		_, _ = io.WriteString(w, `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`)
	}))
	defer server.Close()

	client := New(Options{})
	resp, err := client.Do(t.Context(), &Request{Method: http.MethodGet, URL: server.URL})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	got := ErrorFromResponse(resp)
	providerErr, ok := got.(*fantasy.ProviderError)
	if !ok {
		t.Fatalf("error type = %T, want *fantasy.ProviderError", got)
	}
	if providerErr.StatusCode != 529 {
		t.Errorf("StatusCode = %d, want 529", providerErr.StatusCode)
	}
	if providerErr.Message != "Overloaded" {
		t.Errorf("Message = %q, want Overloaded", providerErr.Message)
	}
	if providerErr.ErrorType != "overloaded_error" {
		t.Errorf("ErrorType = %q, want overloaded_error", providerErr.ErrorType)
	}
}

func TestErrorFromResponseNonJSONBody(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, "upstream unavailable")
	}))
	defer server.Close()

	client := New(Options{})
	resp, err := client.Do(t.Context(), &Request{Method: http.MethodGet, URL: server.URL})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	got := ErrorFromResponse(resp)
	providerErr, ok := got.(*fantasy.ProviderError)
	if !ok {
		t.Fatalf("error type = %T, want *fantasy.ProviderError", got)
	}
	if providerErr.Message != "upstream unavailable" {
		t.Errorf("Message = %q, want raw body", providerErr.Message)
	}
	if string(providerErr.ResponseBody) != "upstream unavailable" {
		t.Errorf("ResponseBody = %q", providerErr.ResponseBody)
	}
}

func TestErrorFromResponseNilBelow400(t *testing.T) {
	t.Parallel()

	body := &trackedBody{Reader: strings.NewReader("fine")}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Status:     "200 OK",
		Body:       body,
		Header:     http.Header{},
		Request:    &http.Request{URL: mustURL(t, "http://example.com")},
	}

	if err := ErrorFromResponse(resp); err != nil {
		t.Fatalf("ErrorFromResponse = %v, want nil", err)
	}
	if !body.closed {
		t.Errorf("body was not closed")
	}
}

func TestErrorFromResponseDrainsBody(t *testing.T) {
	t.Parallel()

	src := strings.NewReader("bad request")
	body := &trackedBody{Reader: src}
	resp := &http.Response{
		StatusCode: http.StatusBadRequest,
		Status:     "400 Bad Request",
		Body:       body,
		Header:     http.Header{},
		Request:    &http.Request{URL: mustURL(t, "http://example.com")},
	}

	err := ErrorFromResponse(resp)
	if err == nil {
		t.Fatal("expected error")
	}
	if !body.closed {
		t.Errorf("body was not closed")
	}
	if src.Len() != 0 {
		t.Errorf("body not drained: %d bytes left", src.Len())
	}
}

func TestErrorFromResponseReadFailure(t *testing.T) {
	t.Parallel()

	body := &trackedBody{Reader: &failingReader{}}
	resp := &http.Response{
		StatusCode: http.StatusInternalServerError,
		Status:     "500 Internal Server Error",
		Body:       body,
		Header:     http.Header{},
		Request:    &http.Request{URL: mustURL(t, "http://example.com")},
	}

	if err := ErrorFromResponse(resp); err == nil {
		t.Fatal("expected read error")
	}
	if !body.closed {
		t.Errorf("body was not closed")
	}
}

func TestGzipWithoutBodyStillSetsEncoding(t *testing.T) {
	t.Parallel()

	var encoding string
	var decoded []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		encoding = r.Header.Get("Content-Encoding")
		zr, err := gzip.NewReader(r.Body)
		if err != nil {
			t.Errorf("gzip reader: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer zr.Close()
		decoded, _ = io.ReadAll(zr)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client := New(Options{})
	resp, err := client.Do(t.Context(), &Request{Method: http.MethodPost, URL: server.URL, Gzip: true})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	resp.Body.Close()

	if encoding != "gzip" {
		t.Errorf("Content-Encoding = %q, want gzip", encoding)
	}
	if len(decoded) != 0 {
		t.Errorf("decoded body = %q, want empty", decoded)
	}
}

func TestExtraBodyRequiresObject(t *testing.T) {
	t.Parallel()

	client := New(Options{})
	_, err := client.Do(t.Context(), &Request{
		Method:    http.MethodPost,
		URL:       "http://example.com",
		Body:      []string{"a"},
		ExtraBody: map[string]any{"x": 1},
	})
	if err == nil {
		t.Fatal("expected error merging extra body into array")
	}
}

type trackedBody struct {
	io.Reader
	closed bool
}

func (b *trackedBody) Close() error {
	b.closed = true
	return nil
}

type failingReader struct{}

func (f *failingReader) Read([]byte) (int, error) {
	return 0, io.ErrUnexpectedEOF
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse URL: %v", err)
	}
	return u
}
