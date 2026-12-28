package mcp

import (
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// recordingTransport counts the requests that reach the round-tripper the
// transport was configured with.
type recordingTransport struct {
	calls int
}

func (r *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r.calls++
	return http.DefaultTransport.RoundTrip(req)
}

// TestInstallChannelSSEFilterKeepsClientConfig proves the filtered client is
// derived from the transport's existing one: the timeout is still enforced on
// the wire, and the jar, redirect policy and inner transport are carried over.
func TestInstallChannelSSEFilterKeepsClientConfig(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(500 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	inner := &recordingTransport{}
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	redirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	base := &http.Client{
		Transport:     inner,
		Timeout:       50 * time.Millisecond,
		Jar:           jar,
		CheckRedirect: redirect,
	}
	tr := &mcp.StreamableClientTransport{Endpoint: srv.URL + "/mcp", HTTPClient: base}

	installChannelSSEFilter(tr, "chan", newChannelGate(pubsub.NewBroker[Event]()))

	got := tr.HTTPClient
	require.NotSame(t, base, got, "the configured client must not be mutated")
	require.Same(t, jar, got.Jar)
	require.Equal(t, reflect.ValueOf(redirect).Pointer(), reflect.ValueOf(got.CheckRedirect).Pointer())

	filter, ok := got.Transport.(*channelSSEFilter)
	require.True(t, ok, "expected *channelSSEFilter, got %T", got.Transport)
	require.Same(t, inner, filter.inner, "the filter must wrap the configured transport")
	require.Same(t, inner, base.Transport, "the original client must keep its own transport")

	// The configured timeout still applies to requests through the filter.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, nil)
	require.NoError(t, err)
	start := time.Now()
	resp, err := got.Do(req)
	require.Error(t, err, "the inherited client timeout must abort the slow request")
	require.Less(t, time.Since(start), 400*time.Millisecond)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	require.Equal(t, 1, inner.calls, "the request must reach the configured transport")
}

// TestInstallChannelSSEFilterNilClient proves a transport without an HTTP
// client still gets a filter over the default transport.
func TestInstallChannelSSEFilterNilClient(t *testing.T) {
	tr := &mcp.StreamableClientTransport{Endpoint: "http://127.0.0.1:1/mcp"}

	installChannelSSEFilter(tr, "chan", newChannelGate(pubsub.NewBroker[Event]()))

	filter, ok := tr.HTTPClient.Transport.(*channelSSEFilter)
	require.True(t, ok, "expected *channelSSEFilter, got %T", tr.HTTPClient.Transport)
	require.Same(t, http.DefaultTransport, filter.inner)
}

// TestInstallChannelSSEFilterWithoutTransport proves a client configured
// with only a timeout still has it applied after the filter is installed.
func TestInstallChannelSSEFilterWithoutTransport(t *testing.T) {
	tr := &mcp.StreamableClientTransport{
		Endpoint:   "http://127.0.0.1:1/mcp",
		HTTPClient: &http.Client{Timeout: 3 * time.Second},
	}

	installChannelSSEFilter(tr, "chan", newChannelGate(pubsub.NewBroker[Event]()))

	require.Equal(t, 3*time.Second, tr.HTTPClient.Timeout)
	filter, ok := tr.HTTPClient.Transport.(*channelSSEFilter)
	require.True(t, ok, "expected *channelSSEFilter, got %T", tr.HTTPClient.Transport)
	require.Same(t, http.DefaultTransport, filter.inner)
}

// TestInstallChannelSSEFilterIdempotent proves repeated installs, which is
// what happens on every Connect of a channel-enabled transport, keep a single
// filter around the originally configured transport instead of nesting one
// more layer per reconnect.
func TestInstallChannelSSEFilterIdempotent(t *testing.T) {
	inner := &recordingTransport{}
	base := &http.Client{Transport: inner, Timeout: time.Second}
	tr := &mcp.StreamableClientTransport{Endpoint: "http://127.0.0.1:1/mcp", HTTPClient: base}
	gate := newChannelGate(pubsub.NewBroker[Event]())

	for i := 0; i < 3; i++ {
		installChannelSSEFilter(tr, "chan", gate)
	}

	client := tr.HTTPClient
	filter, ok := client.Transport.(*channelSSEFilter)
	require.True(t, ok, "expected *channelSSEFilter, got %T", client.Transport)
	require.Same(t, inner, filter.inner, "the filter must not be wrapped around a previous filter")
	require.Equal(t, time.Second, client.Timeout)
	require.Same(t, base.Transport, inner, "the original client must be left untouched")

	// A request still passes through exactly one filter to the inner transport.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://127.0.0.1:1/mcp", nil)
	require.NoError(t, err)
	req.Header.Set("Accept", "text/event-stream")
	if resp, err := client.Do(req); err == nil {
		_ = resp.Body.Close()
	}
	require.Equal(t, inner.calls, 1, "one request must reach the configured transport once")
}
