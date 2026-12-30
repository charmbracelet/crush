package dialog

import (
	"encoding/json"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/event"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/workspace"
)

type cloudWorkspace struct {
	workspace.Workspace
	cfg     config.Config
	catalog []catwalk.Provider
	saved   map[string]any
	remote  bool
}

func (w *cloudWorkspace) Config() *config.Config                      { return &w.cfg }
func (w *cloudWorkspace) Resolver() config.VariableResolver           { return config.IdentityResolver() }
func (w *cloudWorkspace) HasLocalFiles() bool                         { return !w.remote }
func (w *cloudWorkspace) KnownProviders() ([]catwalk.Provider, error) { return w.catalog, nil }
func (w *cloudWorkspace) SetProviderAPIKey(_ config.Scope, id string, apiKey any) error {
	w.saved = map[string]any{config.ProviderPath(id, "api_key"): apiKey}
	return nil
}

func (w *cloudWorkspace) SetConfigFields(_ config.Scope, fields map[string]any) error {
	w.saved = fields
	w.cfg.Providers.Set("azure", config.ProviderConfig{
		ID: "azure", BaseURL: fields["providers.azure.base_url"].(string), APIKey: fields["providers.azure.api_key"].(string),
	})
	return nil
}

func cloudCommon() (*common.Common, *cloudWorkspace) {
	ws := &cloudWorkspace{
		cfg: config.Config{Providers: csync.NewMap[string, config.ProviderConfig]()},
		catalog: []catwalk.Provider{
			{ID: "bedrock", DefaultLargeModelID: "us.model"},
			{ID: "bedrock-europe", DefaultLargeModelID: "eu.model"},
		},
	}
	return common.DefaultCommon(ws), ws
}

func cloudKey(code rune) tea.KeyPressMsg { return tea.KeyPressMsg{Code: code} }

func cloudScreen(m *CloudSetup, width, height int) string {
	scr := uv.NewScreenBuffer(width, height)
	m.Draw(scr, scr.Bounds())
	return scr.String()
}

func TestCloudSetupBedrock(t *testing.T) {
	t.Parallel()

	com, ws := cloudCommon()
	m, _ := NewCloudSetup(com, ws.catalog[0])
	require.Contains(t, cloudScreen(m, 80, 20), "us-east-1")
	require.Nil(t, m.HandleMsg(cloudKey('c')))
	m.HandleMsg(cloudKey('j'))
	require.True(t, m.useKey)
	m.HandleMsg(cloudKey('k'))
	require.False(t, m.useKey)
	change := m.HandleMsg(cloudKey('r')).(ActionCmd)
	require.Nil(t, m.HandleMsg(change.Cmd()))
	require.Contains(t, cloudScreen(m, 80, 20), "eu-west-1")
	require.Nil(t, m.HandleMsg(cloudKey(tea.KeyEnter)))
	require.Contains(t, cloudScreen(m, 80, 20), "aws sso login --profile default")
	require.NotNil(t, m.HandleMsg(cloudKey('c')).(ActionCmd).Cmd)
	retry := m.HandleMsg(cloudKey(tea.KeyEnter)).(ActionCmd)
	require.NotNil(t, m.HandleMsg(cloudKey('c')).(ActionCmd).Cmd)
	require.Nil(t, m.HandleMsg(retry.Cmd()))
	require.NotEmpty(t, m.problem)

	require.Nil(t, m.HandleMsg(cloudKey(tea.KeyEsc)))
	require.Nil(t, m.HandleMsg(cloudKey(tea.KeyDown)))
	require.Equal(t, ActionCloudKey{Provider: ws.catalog[1]}, m.HandleMsg(cloudKey(tea.KeyEnter)))
	require.Nil(t, m.HandleMsg(cloudKey(tea.KeyUp)))
	require.Nil(t, m.HandleMsg(cloudKey(tea.KeyEnter)))
	ws.cfg.Providers.Set("bedrock-europe", config.ProviderConfig{ID: "bedrock-europe"})
	retry = m.HandleMsg(cloudKey(tea.KeyEnter)).(ActionCmd)
	require.Equal(t, ActionCloudReady{Provider: ws.catalog[1]}, m.HandleMsg(retry.Cmd()))
}

func TestBedrockRegionChangeKeepsRows(t *testing.T) {
	t.Parallel()

	for _, size := range [][2]int{{80, 24}, {36, 7}, {32, 5}} {
		com, ws := cloudCommon()
		m, _ := NewCloudSetup(com, ws.catalog[0])
		m.HandleMsg(cloudKey(tea.KeyDown))
		draw := func() []string {
			return strings.Split(cloudScreen(m, size[0], size[1]), "\n")
		}
		before := draw()
		rows := m.rows
		require.Contains(t, before[rows.Min.Y+1], "Bedrock API Key")
		check := func(region string) {
			t.Helper()
			lines := draw()
			require.Equal(t, rows, m.rows, "click targets moved at %v", size)
			require.Equal(t, before[rows.Min.Y:], lines[rows.Min.Y:], "choices or help moved at %v", size)
			require.Contains(t, strings.Join(lines, "\n"), region)
			require.True(t, m.useKey)
		}

		change := m.HandleMsg(cloudKey('r')).(ActionCmd)
		require.Equal(t, before, draw(), "region switch flashed an intermediate frame at %v", size)
		require.Equal(t, rows, m.rows)
		m.HandleMsg(change.Cmd())
		check("eu-west-1")

		ws.catalog = ws.catalog[1:]
		change = m.HandleMsg(cloudKey('r')).(ActionCmd)
		m.HandleMsg(change.Cmd())
		require.NotEmpty(t, m.problem)
		check("eu-west-1")
	}
}

func TestCloudSetupBedrockUnavailableRegion(t *testing.T) {
	t.Parallel()

	com, ws := cloudCommon()
	ws.catalog = ws.catalog[:1]
	m, _ := NewCloudSetup(com, ws.catalog[0])
	change := m.HandleMsg(cloudKey('r')).(ActionCmd)
	require.Nil(t, m.HandleMsg(change.Cmd()))
	require.Contains(t, cloudScreen(m, 80, 20), "unavailable")
	require.Equal(t, ws.catalog[0], m.provider)
	require.Equal(t, ActionClose{}, m.HandleMsg(cloudKey(tea.KeyEsc)))

	ws.cfg.Providers.Set("bedrock-europe", config.ProviderConfig{Disable: true})
	change = m.HandleMsg(cloudKey('r')).(ActionCmd)
	require.Nil(t, m.HandleMsg(change.Cmd()))
	require.Contains(t, m.problem, "disabled")
	require.Equal(t, ws.catalog[0], m.provider)
}

func TestCloudSetupVertexAI(t *testing.T) {
	t.Parallel()

	com, ws := cloudCommon()
	p := catwalk.Provider{ID: "vertexai"}
	m, _ := NewCloudSetup(com, p)
	view := cloudScreen(m, 80, 20)
	require.Contains(t, view, "VERTEXAI_PROJECT")
	require.Contains(t, view, "VERTEXAI_LOCATION")
	require.Contains(t, view, "gcloud auth application-default login")
	require.Contains(t, view, "c copy command")
	// Leave the system clipboard untouched.
	require.NotNil(t, m.HandleMsg(cloudKey('c')).(ActionCmd).Cmd)
	pc := config.ProviderConfig{ID: "vertexai", ExtraParams: map[string]string{"project": "demo"}}
	ws.cfg.Providers.Set(pc.ID, pc)
	retry := m.HandleMsg(cloudKey(tea.KeyEnter)).(ActionCmd)
	require.Nil(t, m.HandleMsg(retry.Cmd()))
	pc.ExtraParams["location"] = "us-central1"
	view = cloudScreen(m, 80, 20)
	require.Contains(t, view, "Project and location found")
	require.Contains(t, view, "c copy command")
	require.NotNil(t, m.HandleMsg(cloudKey('c')).(ActionCmd).Cmd)
	require.Equal(t, ActionCloudReady{Provider: p}, m.HandleMsg(cloudKey(tea.KeyEnter)))
}

func TestCloudSetupVertexAIServer(t *testing.T) {
	t.Parallel()

	com, ws := cloudCommon()
	ws.remote = true
	p := catwalk.Provider{ID: "vertexai"}
	m, _ := NewCloudSetup(com, p)
	require.Contains(t, cloudScreen(m, 80, 20), "VERTEXAI_PROJECT")
	retry := m.HandleMsg(cloudKey(tea.KeyEnter)).(ActionCmd)

	// Simulate receiving the updated workspace on the client.
	ws.cfg.Providers.Set("vertexai", config.ProviderConfig{
		ID: "vertexai", ExtraParams: map[string]string{"project": "demo", "location": "us-central1"},
	})
	data, err := json.Marshal(ws.cfg.Redacted())
	require.NoError(t, err)
	ws.cfg = config.Config{}
	require.NoError(t, json.Unmarshal(data, &ws.cfg))
	pc, ok := ws.cfg.Providers.Get("vertexai")
	require.True(t, ok)
	require.Nil(t, pc.ExtraParams)
	require.Equal(t, ActionCloudReady{Provider: p}, m.HandleMsg(retry.Cmd()))
	require.Contains(t, cloudScreen(m, 80, 20), "Project and location found")
	require.Equal(t, ActionCloudReady{Provider: p}, m.HandleMsg(cloudKey(tea.KeyEnter)))
	require.Nil(t, ws.saved)

	ws.remote = false
	_, ready := cloudProvider(ws, p.ID)
	require.False(t, ready, "local setup requires both values")
	ws.remote = true
	ws.cfg.Options = &config.Options{DisableDefaultProviders: true}
	_, ready = cloudProvider(ws, p.ID)
	require.False(t, ready, "a custom provider has no built-in checks")
	ws.cfg.Options = nil
	pc.Disable = true
	ws.cfg.Providers.Set("vertexai", pc)
	_, ready = cloudProvider(ws, p.ID)
	require.False(t, ready)
}

func TestCloudSetupAzure(t *testing.T) {
	t.Parallel()

	com, ws := cloudCommon()
	p := catwalk.Provider{ID: "azure"}
	m, _ := NewCloudSetup(com, p)
	require.Contains(t, cloudScreen(m, 80, 20), "Enter your Azure OpenAI endpoint.")
	for _, url := range []string{
		"", "http://example.openai.azure.com", "https://example.openai.azure.com.evil",
		"https://user@example.openai.azure.com", "https://example.openai.azure.com/?key",
		"https://$(command).openai.azure.com",
	} {
		m.input.SetValue(url)
		require.Nil(t, m.HandleMsg(cloudKey(tea.KeyEnter)))
		require.NotEmpty(t, m.problem)
	}
	const endpoint = "https://example.openai.azure.com"
	m.input.Reset()
	m.HandleMsg(tea.PasteMsg{Content: endpoint + "/"})
	request := m.HandleMsg(cloudKey(tea.KeyEnter)).(ActionCloudKey)
	require.Equal(t, endpoint, request.Provider.APIEndpoint)
	require.Nil(t, ws.saved, "leaving the key prompt must preserve the original configuration")
	require.NoError(t, saveAzureSetup(ws, request.Provider, "new-key"))
	require.Equal(t, map[string]any{
		"providers.azure.base_url": endpoint,
		"providers.azure.api_key":  "new-key",
	}, ws.saved)
	m, check := NewCloudSetup(com, p)
	checking := uv.NewScreenBuffer(80, 24)
	require.Nil(t, m.Draw(checking, checking.Bounds()))
	require.Equal(t, ActionCloudReady(request), m.HandleMsg(check()))
	editing := uv.NewScreenBuffer(80, 24)
	cur := m.Draw(editing, editing.Bounds())
	require.NotNil(t, cur)
	require.Contains(t, screenRow(checking, cur.Y), "> "+endpoint)
	require.Equal(t, screenRow(editing, cur.Y), screenRow(checking, cur.Y))
	require.NotEqual(t, editing.CellAt(1, cur.Y).Style.Fg, checking.CellAt(1, cur.Y).Style.Fg)
	request.Provider.APIEndpoint = "https://another.openai.azure.com"
	require.Error(t, saveAzureSetup(ws, request.Provider, "other-key"))
	require.Equal(t, endpoint, ws.saved["providers.azure.base_url"])
}

func TestCloudSetupAzureServer(t *testing.T) {
	t.Parallel()

	com, ws := cloudCommon()
	ws.remote = true
	p := catwalk.Provider{ID: "azure", APIEndpoint: "https://example.openai.azure.com"}
	m, _ := NewCloudSetup(com, p)
	view := cloudScreen(m, 80, 20)
	require.Contains(t, view, "AZURE_OPENAI_API_ENDPOINT")
	require.NotContains(t, view, "Enter your Azure OpenAI endpoint.")
	require.Error(t, saveAzureSetup(ws, p, "new-key"))
	require.Nil(t, ws.saved)
	ws.cfg.Providers.Set("azure", config.ProviderConfig{ID: "azure", BaseURL: "https://another-host.invalid"})
	retry := m.HandleMsg(cloudKey(tea.KeyEnter)).(ActionCmd)
	require.Nil(t, m.HandleMsg(retry.Cmd()))
	require.NotEmpty(t, m.problem)
	ws.cfg.Providers.Set("azure", config.ProviderConfig{ID: "azure", BaseURL: p.APIEndpoint})
	retry = m.HandleMsg(cloudKey(tea.KeyEnter)).(ActionCmd)
	require.Equal(t, ActionCloudKey{Provider: p}, m.HandleMsg(retry.Cmd()))
}

func TestCloudSetupAzureVersionedEndpoint(t *testing.T) {
	t.Parallel()

	const root = "https://example.openai.azure.com"
	for _, endpoint := range []string{root + "/openai/v1", root + "/openai/v1/"} {
		com, ws := cloudCommon()
		p := catwalk.Provider{ID: "azure", APIEndpoint: endpoint}
		ws.cfg.Providers.Set("azure", config.ProviderConfig{ID: "azure", BaseURL: endpoint})
		m, check := NewCloudSetup(com, p)
		require.Equal(t, ActionCloudKey{Provider: p}, m.HandleMsg(check()))
		// Returning from the key prompt must restore the editable root
		// without changing the URL used to verify or save the key.
		require.Equal(t, root, m.input.Value())
		require.Equal(t, ActionCloudKey{Provider: p}, m.HandleMsg(cloudKey(tea.KeyEnter)))
		m.input.SetValue("https://other.openai.azure.com")
		require.Nil(t, m.HandleMsg(cloudKey(tea.KeyEnter)))
		require.NotEmpty(t, m.problem)
		require.Error(t, saveAzureSetup(ws, catwalk.Provider{ID: "azure", APIEndpoint: root}, "new-key"))
		require.Nil(t, ws.saved)
		require.NoError(t, saveAzureSetup(ws, p, "new-key"))
		require.Equal(t, map[string]any{"providers.azure.api_key": "new-key"}, ws.saved)
	}
}

func TestCloudSetupBedrockCredentialMethod(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		key, method, source string
		retry               bool
	}{
		{"", "aws chain", "sdk", false},
		{"$AWS_BEARER_TOKEN_BEDROCK", "api key", "environment", false},
		{oauth.RedactedValue, "api key", "configured", false},
		{"test-key", "api key", "configured", true},
	} {
		com, ws := cloudCommon()
		ws.remote = tc.key == oauth.RedactedValue
		var last map[string]any
		com.Onboarding = event.NewOnboarding(func(name string, props ...any) {
			if name == "crush onboarding step entered" {
				last = make(map[string]any)
				for i := 0; i < len(props); i += 2 {
					last[props[i].(string)] = props[i+1]
				}
			}
		})
		com.Onboarding.Start()
		m, _ := NewCloudSetup(com, ws.catalog[0])
		enter := cloudKey(tea.KeyEnter)
		if tc.retry {
			require.Nil(t, m.HandleMsg(enter))
		}
		ws.cfg.Providers.Set("bedrock", config.ProviderConfig{ID: "bedrock", APIKey: tc.key})
		action := m.HandleMsg(enter)
		if tc.retry {
			action = m.HandleMsg(action.(ActionCmd).Cmd())
		}
		require.Equal(t, ActionCloudReady{Provider: ws.catalog[0]}, action)
		require.Equal(t, tc.method, last["method"])
		require.Equal(t, tc.source, last["credential source"])
	}
}

func TestCloudSetupExistingBedrockKey(t *testing.T) {
	t.Parallel()

	com, ws := cloudCommon()
	ws.cfg.Providers.Set("bedrock", config.ProviderConfig{ID: "bedrock", APIKey: "test-key"})
	m, _ := NewCloudSetup(com, ws.catalog[0])
	view := cloudScreen(m, 80, 20)
	require.Contains(t, view, "Use existing Bedrock API Key")
	require.NotContains(t, view, "test-key")
	require.Equal(t, ActionCloudReady{Provider: ws.catalog[0]}, m.HandleMsg(cloudKey(tea.KeyEnter)))
}

func TestCloudSetupLayout(t *testing.T) {
	t.Parallel()

	com, _ := cloudCommon()
	for _, id := range []catwalk.InferenceProvider{"azure", "bedrock", "vertexai"} {
		m, _ := NewCloudSetup(com, catwalk.Provider{ID: id})
		for _, height := range []int{5, 7, 12} {
			view := cloudScreen(m, 36, height)
			require.Contains(t, view, "esc back")
			if id == "bedrock" {
				lines := strings.Split(view, "\n")
				require.Contains(t, lines[m.rows.Min.Y+1], "Bedrock API Key")
				click := tea.MouseClickMsg{X: m.rows.Min.X, Y: m.rows.Min.Y + 1, Button: tea.MouseLeft}
				require.Nil(t, m.HandleMsg(click))
				require.IsType(t, ActionCloudKey{}, m.HandleMsg(click))
				m.HandleMsg(cloudKey(tea.KeyUp))
			}
		}
	}
}
