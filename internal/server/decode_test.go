package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/backend"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// repeatReader yields the same byte forever, to stream huge bodies cheaply.
type repeatReader byte

func (b repeatReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(b)
	}
	return len(p), nil
}

// controlBody is a control request whose command is n bytes long.
func controlBody(n int64) io.Reader {
	return io.MultiReader(
		strings.NewReader(`{"command":"`),
		io.LimitReader(repeatReader('x'), n),
		strings.NewReader(`"}`),
	)
}

// limitBody caps h's request bodies at n bytes.
func limitBody(n int64, h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, n)
		h(w, r)
	})
}

func decodeErrorMessage(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var e proto.Error
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&e))
	return e.Message
}

func TestBodyLimit_OversizedBodyIs413(t *testing.T) {
	t.Parallel()
	c := newTestController()
	h := limitBody(64, c.handlePostControl)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/control", controlBody(128))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
	require.Equal(t, "request body is too large", decodeErrorMessage(t, rec))
}

func TestBodyLimit_BodyUnderLimitIsDecoded(t *testing.T) {
	t.Parallel()
	c := newTestController()
	h := limitBody(64, c.handlePostControl)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/control", controlBody(16))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	// Rejected as unknown, so the body got through the limit intact.
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Equal(t, "unknown command", decodeErrorMessage(t, rec))
}

func TestBodyLimit_MalformedBodyIs400(t *testing.T) {
	t.Parallel()
	c := newTestController()
	h := limitBody(64, c.handlePostControl)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/control", strings.NewReader("{"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Equal(t, "failed to decode request", decodeErrorMessage(t, rec))
}

func TestBodyLimit_ServerHandlerAppliesLimit(t *testing.T) {
	t.Parallel()
	srv := &Server{}
	srv.installHandler()
	require.Equal(t, readHeaderTimeout, srv.h.ReadHeaderTimeout)
	require.Zero(t, srv.h.ReadTimeout)
	require.Zero(t, srv.h.WriteTimeout)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/control", controlBody(maxRequestBody))
	req.Host = "localhost"
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
}

// A prompt past maxRequestBody, like ten base64 5 MiB attachments, is still decoded.
func TestBodyLimit_PromptAllowsLargerBody(t *testing.T) {
	t.Parallel()
	srv := &Server{backend: backend.New(t.Context(), nil, "", nil)}
	srv.installHandler()

	const size = 70_000_000
	require.Greater(t, size, maxRequestBody)
	body := io.MultiReader(
		strings.NewReader(`{"session_id":"s","prompt":"`),
		io.LimitReader(repeatReader('x'), size),
		strings.NewReader(`"}`),
	)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
		"/v1/workspaces/"+uuid.New().String()+"/agent", body)
	req.Host = "localhost"
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	// Decoded, then rejected for the unknown workspace.
	require.Equal(t, http.StatusNotFound, rec.Code)
}

func TestBodyLimit_OtherRouteRejectsPromptSizedBody(t *testing.T) {
	t.Parallel()
	srv := &Server{backend: backend.New(t.Context(), nil, "", nil)}
	srv.installHandler()

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
		"/v1/workspaces/"+uuid.New().String()+"/agent/init", controlBody(70_000_000))
	req.Host = "localhost"
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
}

// Every routeBodyLimits key must be a registered pattern, or the override silently stops applying.
func TestBodyLimit_RouteLimitsMatchEndpoints(t *testing.T) {
	t.Parallel()
	patterns := map[string]bool{}
	for _, e := range newTestController().endpoints() {
		patterns[e.Method()+" "+e.Path()] = true
	}
	for pattern := range routeBodyLimits {
		require.True(t, patterns[pattern], pattern)
	}
}

// The theme endpoint keeps its tighter 64 KiB limit.
func TestBodyLimit_ThemeKeepsTighterLimit(t *testing.T) {
	t.Parallel()
	h := newE2EHarness(t)

	body := `{"theme":{"name":"` + strings.Repeat("x", maxHostThemeBody) + `"}}`
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
		h.httpSrv.URL+"/v1/workspaces/"+h.workspace.ID+"/theme?client_id="+uuid.New().String(),
		strings.NewReader(body))
	require.NoError(t, err)
	resp, err := h.httpSrv.Client().Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusRequestEntityTooLarge, resp.StatusCode)
	var e proto.Error
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&e))
	require.Equal(t, "request body is too large", e.Message)
}

// Event streams still deliver through the production chain after a limited request.
func TestBodyLimit_EventStreamUnaffected(t *testing.T) {
	t.Parallel()
	h := newE2EHarness(t)
	ctx := t.Context()

	evc, cancel := h.subscribeSSE(t, ctx, h.workspace.ID, uuid.New().String())
	t.Cleanup(cancel)
	h.waitForAttached(t, 1)

	theme := &proto.HostTheme{Name: "limited", Palette: map[string]string{"primary": "#6B50FF"}}
	h.postHostTheme(t, ctx, h.workspace.ID, theme)

	ev := nextHostTheme(t, ctx, evc)
	require.Equal(t, "limited", ev.Payload.Theme.Name)
}

func TestDecode_EmptyNoteIs400(t *testing.T) {
	t.Parallel()
	c := newTestController()

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(`{"text":""}`))
	rec := httptest.NewRecorder()
	c.handlePostWorkspaceAgentSessionNote(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Equal(t, "text is required", decodeErrorMessage(t, rec))
}

func TestDecode_OptionalBodyMayBeEmpty(t *testing.T) {
	t.Parallel()
	c := newTestController()

	for _, body := range []string{"", `{"instructions":"x"}`} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(body))
		rec := httptest.NewRecorder()
		got, ok := decodeOptionalJSON[proto.SessionSummarizeRequest](c, rec, req)
		require.True(t, ok, body)
		require.Equal(t, http.StatusOK, rec.Code)
		if body != "" {
			require.Equal(t, "x", got.Instructions)
		}
	}
}
