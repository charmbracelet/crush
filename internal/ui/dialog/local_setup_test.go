package dialog

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/event"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/workspace"
)

type localTestWorkspace struct {
	workspace.Workspace
	remote bool
	cfg    *config.Config
	fields map[string]any
	scope  config.Scope
	err    error
}

func (w *localTestWorkspace) HasLocalFiles() bool    { return !w.remote }
func (w *localTestWorkspace) Config() *config.Config { return w.cfg }
func (w *localTestWorkspace) SetConfigFields(scope config.Scope, fields map[string]any) error {
	w.scope, w.fields = scope, fields
	return w.err
}

func localTestCommon(ws *localTestWorkspace) *common.Common {
	com := newPickerTestCommon()
	com.Workspace = ws
	return com
}

func localScreen(t *testing.T, m *LocalSetup, width, height int) string {
	t.Helper()
	screen := uv.NewScreenBuffer(width, height)
	if cur := m.Draw(screen, screen.Bounds()); cur != nil {
		require.Less(t, cur.X, width)
		require.Less(t, cur.Y, height)
	}
	return screen.String()
}

// Run the network or disk command without scheduling the spinner.
func runLocalCmd(t *testing.T, m *LocalSetup, action Action) Action {
	t.Helper()
	cmd, ok := action.(ActionCmd)
	require.True(t, ok)
	batch := cmd.Cmd().(tea.BatchMsg)
	return m.HandleMsg(batch[1]())
}

func TestLocalSetupOnboardingEvents(t *testing.T) {
	t.Parallel()
	com := localTestCommon(&localTestWorkspace{})
	var steps, reasons []string
	com.Onboarding = event.NewOnboarding(func(name string, props ...any) {
		require.NotContains(t, fmt.Sprint(props...), "private")
		for i := 0; i < len(props); i += 2 {
			if name == "crush onboarding step entered" && props[i] == "step" {
				steps = append(steps, props[i+1].(string))
			}
			if name == "crush onboarding failed" && props[i] == "reason" {
				reasons = append(reasons, props[i+1].(string))
			}
		}
	})
	com.Onboarding.Start()
	m, _ := NewLocalSetup(com, catwalk.Provider{ID: "litellm"})
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	m.HandleMsg(tea.PasteMsg{Content: "https://private.example/api"})
	m.HandleMsg(enter)
	m.HandleMsg(localModelsMsg{from: m, err: errors.New("private url")})
	m.HandleMsg(enter)
	m.HandleMsg(localModelsMsg{from: m})
	m.HandleMsg(enter)
	m.HandleMsg(localModelsMsg{from: m, models: []catwalk.Model{{ID: "private model"}}})
	m.HandleMsg(enter)
	m.HandleMsg(localSavedMsg{from: m, problem: "private error"})
	require.Equal(t, []string{"network", "no models", "save"}, reasons)
	require.Equal(t, []string{
		"provider list", "server address", "model discovery", "server error",
		"model discovery", "server error", "model discovery", "model confirmation", "saving", "server error",
	}, steps)
}

func TestLocalSetupConnectAndPick(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"a"},{"id":"b"}]}`))
	})
	mux.HandleFunc("GET /model/info", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"model_name":"b","model_info":{"max_output_tokens":8192}}]}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	ws := &localTestWorkspace{cfg: &config.Config{Providers: csync.NewMap[string, config.ProviderConfig]()}}
	m, _ := NewLocalSetup(localTestCommon(ws), catwalk.Provider{ID: "litellm", Name: "LiteLLM"})
	require.Equal(t, localAddress, m.step)
	require.Contains(t, localScreen(t, m, 80, 24), "Enter the LiteLLM server address.")
	m.HandleMsg(tea.PasteMsg{Content: srv.URL + "/v1/"})
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	require.Nil(t, runLocalCmd(t, m, m.HandleMsg(enter)))
	require.Equal(t, localChoosing, m.step)
	require.Contains(t, localScreen(t, m, 80, 24), "Choose a model on LiteLLM.")
	m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
	m.HandleMsg(enter)
	require.Contains(t, localScreen(t, m, 80, 24), "Connected to LiteLLM.")
	require.Empty(t, ws.fields)
	ws.cfg.Providers.Set("litellm", config.ProviderConfig{
		ID: "litellm", BaseURL: srv.URL + "/v1", Models: []catwalk.Model{{ID: "b"}},
	})
	selected := runLocalCmd(t, m, m.HandleMsg(enter)).(ActionSelectModel)
	require.Equal(t, config.ScopeGlobal, ws.scope)
	require.Equal(t, map[string]any{
		"providers.litellm.name":     "LiteLLM",
		"providers.litellm.type":     "litellm",
		"providers.litellm.base_url": srv.URL + "/v1",
	}, ws.fields)
	require.Equal(t, config.SelectedModelTypeLarge, selected.ModelType)
	require.Equal(t, config.SelectedModel{Provider: "litellm", Model: "b", MaxTokens: 8192}, selected.Model)
}

func TestLocalSetupAddressAlignment(t *testing.T) {
	t.Parallel()
	m, _ := NewLocalSetup(localTestCommon(&localTestWorkspace{}), catwalk.Provider{ID: "omlx", Name: "oMLX"})
	m.cancel()
	draw := func() (uv.ScreenBuffer, *tea.Cursor) {
		s := uv.NewScreenBuffer(80, 24)
		cur := m.Draw(s, uv.Rect(1, 0, 80, 23))
		return s, cur
	}
	m.HandleMsg(localModelsMsg{from: m, err: errors.New("offline")})
	m.HandleMsg(tea.KeyPressMsg{Code: 'e', Text: "e"})
	active, cur := draw()
	require.NotNil(t, cur)
	line := "  > " + m.address
	require.Equal(t, line, strings.TrimRight(screenRow(active, cur.Y), " "))

	checkAddress := func(step localStep) {
		t.Helper()
		require.Equal(t, step, m.step)
		s, inactive := draw()
		require.Nil(t, inactive)
		y := cur.Y
		if step == localChoosing {
			y = m.listArea.Min.Y - 2
		}
		require.Equal(t, line, strings.TrimRight(screenRow(s, y), " "), "step %d", step)
		require.Equal(t, s.CellAt(4, y).Style.Fg, s.CellAt(2, y).Style.Fg)
		require.NotEqual(t, active.CellAt(2, cur.Y).Style.Fg, s.CellAt(2, y).Style.Fg)
	}
	m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEsc})
	checkAddress(localFailed)
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	m.HandleMsg(enter)
	m.cancel()
	checkAddress(localProbing)
	m.HandleMsg(localModelsMsg{from: m, models: []catwalk.Model{{ID: "one"}, {ID: "two"}}})
	checkAddress(localChoosing)
	m.HandleMsg(enter)
	checkAddress(localReady)
	m.HandleMsg(enter)
	checkAddress(localSaving)
}

func TestLocalSetupBackAndRetry(t *testing.T) {
	t.Parallel()
	ws := &localTestWorkspace{}
	m, _ := NewLocalSetup(localTestCommon(ws), catwalk.Provider{ID: "ollama", Name: "Ollama"})
	require.Equal(t, "http://localhost:11434/v1", m.address)
	m.cancel()
	m.HandleMsg(localModelsMsg{from: m, err: errors.New("offline")})
	require.Contains(t, localScreen(t, m, 80, 24), "Couldn’t reach Ollama.")
	m.HandleMsg(tea.KeyPressMsg{Code: 'e', Text: "e"})
	m.input.SetValue("http://host.invalid/$(whoami)")
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	require.Nil(t, m.HandleMsg(enter))
	require.Contains(t, localScreen(t, m, 80, 24), "Use an HTTP or HTTPS address without credentials.")
	esc := tea.KeyPressMsg{Code: tea.KeyEscape}
	require.Nil(t, m.HandleMsg(esc))
	require.Equal(t, localFailed, m.step)
	m.HandleMsg(enter)
	m.cancel()
	m.HandleMsg(localModelsMsg{from: m})
	require.Contains(t, localScreen(t, m, 80, 24), "No chat models")
	m.HandleMsg(enter)
	m.cancel()
	m.HandleMsg(localModelsMsg{from: new(LocalSetup), models: []catwalk.Model{{ID: "stale"}}})
	require.Equal(t, localProbing, m.step)
	m.HandleMsg(localModelsMsg{from: m, models: []catwalk.Model{
		{ID: "qwen"}, {ID: ""}, {ID: "qwen"}, {ID: "\x1b[0m"},
	}})
	require.Equal(t, localReady, m.step)
	require.Contains(t, localScreen(t, m, 80, 24), "qwen")
	require.Equal(t, ActionClose{}, m.HandleMsg(esc))
	require.Empty(t, ws.fields)
}

func TestLocalSetupDiscoveryProblems(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name              string
		status            int
		body, title, hint string
	}{
		{"protected", http.StatusUnauthorized, "", "requires authentication", "--api-key"},
		{"forbidden", http.StatusForbidden, "", "requires authentication", "provider add litellm"},
		{"unsupported", http.StatusNotFound, "", "Couldn’t list models", "model add"},
		{"wrong server", http.StatusOK, "<html>", "Couldn’t list models", "crushrc"},
		{"wrong format", http.StatusOK, `{"status":"ok"}`, "Couldn’t list models", "model add"},
		{"empty", http.StatusOK, `{"data":[]}`, "No chat models found", "Load a model"},
		{"busy", http.StatusServiceUnavailable, "", "HTTP 503", "try again"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(test.status)
				_, _ = w.Write([]byte(test.body))
			}))
			defer srv.Close()
			ws := &localTestWorkspace{}
			m, _ := NewLocalSetup(localTestCommon(ws), catwalk.Provider{ID: "litellm", Name: "LiteLLM"})
			m.input.SetValue(srv.URL)
			require.Nil(t, runLocalCmd(t, m, m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})))
			view := localScreen(t, m, 80, 24)
			require.Contains(t, view, test.title)
			require.Contains(t, view, test.hint)
			require.Contains(t, view, "retry")
			require.Contains(t, view, "edit address")
			require.Empty(t, ws.fields)
		})
	}
}

func TestLocalSetupSaveMustTakeEffect(t *testing.T) {
	t.Parallel()
	for _, err := range []error{errors.New("write failed"), nil} {
		ws := &localTestWorkspace{err: err}
		m, _ := NewLocalSetup(localTestCommon(ws), catwalk.Provider{ID: "llamacpp", Name: "llama.cpp"})
		m.cancel()
		m.HandleMsg(localModelsMsg{from: m, models: []catwalk.Model{{ID: "local"}}})
		require.Nil(t, runLocalCmd(t, m, m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})))
		require.Equal(t, localFailed, m.step)
		require.Contains(t, localScreen(t, m, 80, 24), "retry")
	}
}

func TestLocalSetupPreservesExistingDestination(t *testing.T) {
	t.Parallel()
	ws := &localTestWorkspace{cfg: &config.Config{Providers: csync.NewMap[string, config.ProviderConfig]()}}
	m, _ := NewLocalSetup(localTestCommon(ws), catwalk.Provider{ID: "ollama", Name: "Ollama"})
	m.cancel()
	m.HandleMsg(localModelsMsg{from: m, models: []catwalk.Model{{ID: "local"}}})
	ws.cfg.Providers.Set("ollama", config.ProviderConfig{BaseURL: "https://existing.example/v1", APIKey: "secret"})
	require.Nil(t, runLocalCmd(t, m, m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})))
	require.Equal(t, localFailed, m.step)
	require.Empty(t, ws.fields)
}

func TestLocalSetupServerMode(t *testing.T) {
	t.Parallel()
	ws := &localTestWorkspace{remote: true}
	m, cmd := NewLocalSetup(localTestCommon(ws), catwalk.Provider{ID: "ollama", Name: "Ollama"})
	require.Nil(t, cmd)
	require.Contains(t, localScreen(t, m, 80, 24), "crushrc")
	require.Nil(t, m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter}))
	require.Empty(t, ws.fields)
}

func TestLocalSetupVimKeys(t *testing.T) {
	t.Parallel()
	m, _ := NewLocalSetup(localTestCommon(&localTestWorkspace{}), catwalk.Provider{ID: "lmstudio"})
	m.cancel()
	m.HandleMsg(localModelsMsg{from: m, models: []catwalk.Model{{ID: "a"}, {ID: "b"}, {ID: "c"}}})
	press := func(code rune) { m.HandleMsg(tea.KeyPressMsg{Code: code, Text: string(code)}) }
	press('j')
	require.Equal(t, 1, m.models.Selected())
	press('k')
	require.Equal(t, 0, m.models.Selected())
	press('k')
	require.Equal(t, 2, m.models.Selected())
	press('j')
	require.Equal(t, 0, m.models.Selected())

	press('e')
	press('j')
	press('k')
	require.Equal(t, m.address+"jk", m.input.Value())
}

func TestLocalSetupSmallScreen(t *testing.T) {
	t.Parallel()
	m, _ := NewLocalSetup(localTestCommon(&localTestWorkspace{}), catwalk.Provider{ID: "lmstudio", Name: "LM Studio"})
	m.cancel()
	m.HandleMsg(localModelsMsg{from: m, models: []catwalk.Model{
		{ID: "first"}, {ID: strings.Repeat("x", 64)}, {ID: "last"},
	}})
	m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyUp})
	for _, height := range []int{24, 9, 6} {
		view := localScreen(t, m, 38, height)
		require.Contains(t, view, "last")
		require.Contains(t, view, "esc back")
	}
	m.HandleMsg(tea.KeyPressMsg{Code: 'e', Text: "e"})
	require.Contains(t, localScreen(t, m, 35, 6), "enter connect")
}

func TestLocalEndpoint(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{
		"file:///tmp/model", "http://", "http://:1234", "https://user:pw@example.com",
		"http://example.com/?key=secret", "http://example.com/#stuff", "http://host/$VAR",
		"http://host/`cmd`", "http://host/$(cmd)", "http://host/one two",
	} {
		_, ok := localEndpoint(bad)
		require.False(t, ok, bad)
	}
	got, ok := localEndpoint(" https://[::1]:8080/v1/ ")
	require.True(t, ok)
	require.Equal(t, "https://[::1]:8080/v1", got)
}

func TestLocalSetupUsesConfiguredAddress(t *testing.T) {
	t.Parallel()
	com := localTestCommon(&localTestWorkspace{})
	p := catwalk.Provider{ID: "ollama", Name: "Ollama", APIEndpoint: "http://localhost:12345/v1/"}
	m, _ := NewLocalSetup(com, p)
	t.Cleanup(m.cancel)
	require.Equal(t, "http://localhost:12345/v1", m.address)
	m.HandleMsg(localModelsMsg{from: m, models: []catwalk.Model{{ID: "local"}}})
	m.HandleMsg(tea.KeyPressMsg{Code: 'e', Text: "e"})
	require.Equal(t, localReady, m.step)
	require.NotContains(t, localScreen(t, m, 80, 24), "edit address")
	p.APIEndpoint = "https://user:secret@example.test/v1"
	m, cmd := NewLocalSetup(com, p)
	require.Nil(t, cmd)
	require.NotContains(t, localScreen(t, m, 80, 24), "secret")
}
