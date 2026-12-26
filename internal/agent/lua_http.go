package agent

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/crush/internal/log"
	"github.com/charmbracelet/crush/internal/lua"
	"golang.org/x/net/http/httpguts"
)

// httpEvents shows Lua plugins the requests to a provider, which they may
// change, and the responses.
type httpEvents struct {
	plugins  *lua.Manager
	provider string
}

func (c *coordinator) httpEvents(provider string) httpEvents {
	return httpEvents{plugins: c.cfg.Plugins(), provider: provider}
}

// httpClient returns the client for the requests to a provider, or nil for the
// SDK's own.
func (c *coordinator) httpClient(provider string) *http.Client {
	var client *http.Client
	if c.cfg.Config().Options.Debug {
		client = log.NewHTTPClient()
	}
	return c.httpEvents(provider).client(client)
}

type httpEventKey struct{}

// do sends a request with next. As it is, it is a middleware for the OpenAI
// SDK.
func (e httpEvents) do(req *http.Request, next func(*http.Request) (*http.Response, error)) (*http.Response, error) {
	// A handler may ask a model itself. It must not get that request too, or
	// it would never come to an end.
	if req.Context().Value(httpEventKey{}) != nil {
		return next(req)
	}
	if e.plugins.HandlesEvent(lua.EventHTTPRequest) {
		var err error
		if req, err = e.request(req); err != nil {
			return nil, err
		}
	}
	resp, err := next(req)
	if err == nil && e.plugins.HandlesEvent(lua.EventHTTPResponse) {
		e.plugins.Post(lua.EventHTTPResponse, e.provider, lua.Event{
			"provider": e.provider,
			"status":   resp.StatusCode,
			"headers":  headersToEvent(resp.Header),
		})
	}
	return resp, err
}

// request returns req as the plugins want it.
func (e httpEvents) request(req *http.Request) (*http.Request, error) {
	var body []byte
	if req.Body != nil {
		var err error
		body, err = io.ReadAll(req.Body)
		req.Body.Close()
		if err != nil {
			return nil, err
		}
	}
	headers := headersToEvent(req.Header)
	after := e.plugins.Emit(context.WithValue(req.Context(), httpEventKey{}, true), lua.EventHTTPRequest, e.provider, lua.Event{
		"provider": e.provider,
		"method":   req.Method,
		"url":      req.URL.String(),
		"headers":  headers,
		"body":     string(body),
	})

	changed := req.Clone(req.Context())
	text, ok := after["body"].(string)
	if !ok {
		text = string(body)
	}
	if headers, ok := after["headers"].(map[string]any); ok {
		changeHeaders(changed.Header, headers)
	}
	if strings.HasPrefix(req.Header.Get("Authorization"), "AWS4-") {
		// AWS refuses a request that differs from the one it was signed for.
		if text != string(body) {
			slog.Warn("Ignoring what plugins changed in a request, because it is signed", "provider", e.provider)
		}
		changed, text = req.Clone(req.Context()), string(body)
	}
	if req.Body != nil {
		changed.Body = io.NopCloser(strings.NewReader(text))
		changed.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(text)), nil }
		changed.ContentLength = int64(len(text))
	}
	return changed, nil
}

// client returns client with the events around its requests. Nil stands for
// the client that the SDKs make for themselves.
func (e httpEvents) client(client *http.Client) *http.Client {
	if e.plugins == nil {
		return client
	}
	if client == nil {
		client = &http.Client{Transport: sdkTransport()}
	}
	transport := client.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	wrapped := *client
	wrapped.Transport = roundTripper(func(req *http.Request) (*http.Response, error) {
		return e.do(req, transport.RoundTrip)
	})
	return &wrapped
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// sdkTransport is the transport that the Anthropic and OpenAI SDKs use unless
// told otherwise: the default one, but it gives up on a server that never
// answers. It is shared so that rebuilding a provider leaves no idle
// connections behind.
var sdkTransport = sync.OnceValue(func() http.RoundTripper {
	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return http.DefaultTransport
	}
	transport = transport.Clone()
	transport.ResponseHeaderTimeout = 10 * time.Minute
	return transport
})

// headersToEvent returns headers by their name in lower case.
func headersToEvent(headers http.Header) map[string]any {
	event := make(map[string]any, len(headers))
	for name, values := range headers {
		event[strings.ToLower(name)] = strings.Join(values, ", ")
	}
	return event
}

// changeHeaders makes headers what the plugins left in the event. They remove
// one by setting it to nil.
func changeHeaders(headers http.Header, after map[string]any) {
	before := headersToEvent(headers)
	for name := range before {
		if _, kept := after[name]; !kept {
			headers.Del(name)
		}
	}
	for name, value := range after {
		if value == before[name] {
			continue
		}
		if number, ok := value.(float64); ok {
			value = strconv.FormatFloat(number, 'f', -1, 64)
		}
		text, ok := value.(string)
		if !ok || !httpguts.ValidHeaderFieldName(name) || !httpguts.ValidHeaderFieldValue(text) {
			// The value may be a secret.
			slog.Warn("Skipping a header of a plugin that can't be sent", "header", name)
			continue
		}
		headers.Set(name, text)
	}
}
