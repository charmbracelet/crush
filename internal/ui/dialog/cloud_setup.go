package dialog

import (
	"context"
	"errors"
	"image"
	"regexp"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/workspace"
)

// CloudSetupID identifies the first-run cloud provider dialog.
const CloudSetupID = "cloud_setup"

var cloudCopyKey = key.NewBinding(key.WithKeys("c"), key.WithHelp("c", "copy command"))

// ActionCloudKey opens the usual API key dialog for this resource.
type ActionCloudKey struct{ Provider catwalk.Provider }

// ActionCloudReady passes the configured provider to model selection.
// The cloud SDK authenticates when it uses the selected model.
type ActionCloudReady struct{ Provider catwalk.Provider }

type cloudStep int

const (
	bedrockMethod cloudStep = iota
	awsProfile
	vertexSetup
	azureEndpoint
	azureServer
)

// CloudSetup collects the prerequisites specific to the cloud provider.
type CloudSetup struct {
	authBase
	provider catwalk.Provider
	step     cloudStep
	input    textinput.Model
	rows     image.Rectangle
	useKey   bool
	busy     bool
	problem  string
}

// RefreshStyles picks up theme changes while onboarding is open.
func (m *CloudSetup) RefreshStyles() {
	m.help.Styles = m.com.Styles.DialogHelpStyles()
	m.input.SetStyles(m.com.Styles.TextInput)
}

// NewCloudSetup starts setup with the workspace's provider configuration.
func NewCloudSetup(com *common.Common, provider catwalk.Provider) (*CloudSetup, tea.Cmd) {
	m := &CloudSetup{authBase: newAuthBase(com, com.Styles.Dialog.OAuth.Spinner), provider: provider}
	defer m.TrackStep()
	switch provider.ID {
	case catwalk.InferenceProviderVertexAI:
		m.step = vertexSetup
	case catwalk.InferenceProviderAzure:
		m.step = azureEndpoint
		m.input = textinput.New()
		m.input.Prompt = "> "
		m.input.SetStyles(com.Styles.TextInput)
		m.input.SetVirtualCursor(false)
		m.input.Placeholder = "https://example.openai.azure.com"
		m.input.Focus()
		// The server deliberately forbids changing credential destinations.
		if serverCloudConfig(com.Workspace) {
			m.step = azureServer
		}
		if pc, ok := cloudProvider(com.Workspace, provider.ID); ok {
			if address := azureResourceRoot(pc.BaseURL); azureResource.MatchString(address) {
				m.input.SetValue(address)
			}
			return m, m.check(false)
		}
	}
	return m, nil
}

// TrackStep also runs when returning from the nested key prompt.
func (m *CloudSetup) TrackStep() {
	tracker := m.com.Onboarding
	if m.busy {
		tracker.Step("cloud configuration")
		return
	}
	switch m.step {
	case bedrockMethod:
		tracker.Method("", "", "aws method")
	case awsProfile:
		tracker.Method("aws chain", "sdk", "aws credentials")
	case vertexSetup:
		tracker.Method("google adc", "sdk", "google credentials")
	case azureEndpoint:
		tracker.Method("api key", "", "azure endpoint")
	case azureServer:
		tracker.Step("server configuration")
	}
}

// A server owns its provider configuration even over a local socket.
func serverCloudConfig(ws workspace.Workspace) bool {
	_, client := ws.(*workspace.ClientWorkspace)
	return client || !ws.HasLocalFiles()
}

func cloudProvider(ws workspace.Workspace, id catwalk.InferenceProvider) (config.ProviderConfig, bool) {
	cfg := ws.Config()
	if cfg == nil || cfg.Providers == nil {
		return config.ProviderConfig{}, false
	}
	pc, ok := cfg.Providers.Get(string(id))
	if !ok || pc.Disable {
		return pc, false
	}
	switch id {
	case catwalk.InferenceProviderVertexAI:
		// The server only enables built-in Vertex AI when both values
		// are set. ExtraParams stays private to the server.
		if pc.ExtraParams == nil && serverCloudConfig(ws) && (cfg.Options == nil || !cfg.Options.DisableDefaultProviders) {
			return pc, true
		}
		return pc, pc.ExtraParams["project"] != "" && pc.ExtraParams["location"] != ""
	case catwalk.InferenceProviderAzure:
		return pc, pc.BaseURL != ""
	default:
		return pc, true
	}
}

type cloudResult struct {
	from     *CloudSetup
	provider catwalk.Provider
	problem  string
	needsKey bool
	reason   string
}

// check reloads local configuration on retry, including profiles added
// since Crush started. A client uses its server's latest configuration.
func (m *CloudSetup) check(reload bool) tea.Cmd {
	m.busy = true
	ws, provider := m.com.Workspace, m.provider
	return func() tea.Msg {
		result := cloudResult{from: m, provider: provider}
		if local, ok := ws.(*workspace.AppWorkspace); ok && reload {
			if err := local.Store().ReloadFromDisk(context.Background()); err != nil {
				result.reason = "reload"
				result.problem = "Couldn’t reload your Crush configuration."
				return result
			}
		}
		pc, ok := cloudProvider(ws, provider.ID)
		if !ok {
			result.reason = "missing configuration"
			result.problem = "Crush couldn’t find this provider’s settings."
		} else if provider.ID == catwalk.InferenceProviderAzure {
			result.provider.APIEndpoint = pc.BaseURL
			if pc.APIKey == "" || !pc.HasAPIKey(ws.Resolver()) {
				// A project may have supplied a URL. Only prompt for a
				// new key when it points at an Azure resource.
				if !azureResource.MatchString(azureResourceRoot(pc.BaseURL)) {
					result.reason = "invalid endpoint"
					result.problem = "Check the Azure resource endpoint in your configuration."
				} else {
					result.needsKey = true
				}
			}
		}
		return result
	}
}

// bedrockRegion loads the other region's catalog, including its own
// default model IDs. The two regions do not share a model list.
func (m *CloudSetup) bedrockRegion() tea.Cmd {
	m.com.Onboarding.Step("aws region")
	m.busy = true
	ws := m.com.Workspace
	target := catwalk.InferenceProviderBedrockEurope
	if m.provider.ID == target {
		target = catwalk.InferenceProviderBedrock
	}
	return func() tea.Msg {
		pc, configured := cloudProvider(ws, target)
		cfg := ws.Config()
		_, disabled := cfg.ProviderSetup(string(target))
		if pc.Disable || disabled || (!configured && cfg != nil && cfg.Options != nil && cfg.Options.DisableDefaultProviders) {
			return cloudResult{from: m, reason: "disabled", problem: "The other region is disabled."}
		}
		providers, _ := ws.KnownProviders()
		for _, p := range providers {
			if p.ID == target {
				return cloudResult{from: m, provider: p}
			}
		}
		return cloudResult{from: m, reason: "unavailable", problem: "The other region is unavailable."}
	}
}

// ID implements [Dialog].
func (m *CloudSetup) ID() string { return CloudSetupID }

// loginCommand is the plain text shown and copied on this step.
func (m *CloudSetup) loginCommand() string {
	switch m.step {
	case awsProfile:
		return "aws sso login --profile default"
	case vertexSetup:
		return "gcloud auth application-default login"
	}
	return ""
}

// HandleMsg implements [Dialog].
func (m *CloudSetup) HandleMsg(msg tea.Msg) Action {
	switch msg := msg.(type) {
	case cloudResult:
		if msg.from != m || !m.busy {
			return nil
		}
		m.busy, m.problem = false, msg.problem
		if msg.problem != "" {
			m.com.Onboarding.Failed("cloud configuration", msg.reason, true)
			m.TrackStep()
			return nil
		}
		if m.step == bedrockMethod {
			m.provider = msg.provider
			m.TrackStep()
			return nil
		}
		if msg.needsKey {
			return ActionCloudKey{Provider: msg.provider}
		}
		if m.step == awsProfile {
			pc, _ := cloudProvider(m.com.Workspace, msg.provider.ID)
			return m.bedrockReady(pc)
		}
		return ActionCloudReady{Provider: msg.provider}
	case tea.MouseClickMsg:
		if !m.busy && m.step == bedrockMethod && msg.Button == tea.MouseLeft && image.Pt(msg.X, msg.Y).In(m.rows) {
			useKey := msg.Y > m.rows.Min.Y
			if m.useKey == useKey {
				return m.submit()
			}
			m.useKey = useKey
		}
	case tea.KeyPressMsg:
		if cmd := m.loginCommand(); cmd != "" && key.Matches(msg, cloudCopyKey) {
			return ActionCmd{common.CopyToClipboard(cmd, "Command copied to clipboard")}
		}
		if key.Matches(msg, backKey) {
			if m.step == awsProfile && !m.busy {
				m.step, m.problem = bedrockMethod, ""
				m.com.Onboarding.Back()
				m.TrackStep()
				return nil
			}
			return ActionClose{}
		}
		if m.busy {
			return nil
		}
		switch msg.String() {
		case "enter", "ctrl+y":
			return m.submit()
		case "up", "down", "j", "k", "ctrl+n", "ctrl+p", "tab", "shift+tab":
			if m.step == bedrockMethod {
				m.useKey = !m.useKey
			}
		case "r":
			if m.step == bedrockMethod {
				return ActionCmd{m.bedrockRegion()}
			}
		}
	}
	if m.step == azureEndpoint && !m.busy {
		before := m.input.Value()
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		if m.input.Value() != before {
			m.problem = ""
		}
		if cmd != nil {
			return ActionCmd{cmd}
		}
	}
	return nil
}

func (m *CloudSetup) bedrockReady(pc config.ProviderConfig) Action {
	if pc.APIKey != "" {
		m.com.Onboarding.Method("api key", pc.APIKeySource(), "aws credentials")
	} else if m.step == bedrockMethod {
		m.com.Onboarding.Method("aws chain", "sdk", "aws credentials")
	}
	return ActionCloudReady{Provider: m.provider}
}

func (m *CloudSetup) submit() Action {
	pc, configured := cloudProvider(m.com.Workspace, m.provider.ID)
	switch m.step {
	case bedrockMethod:
		if m.useKey {
			return ActionCloudKey{Provider: m.provider}
		}
		if configured {
			return m.bedrockReady(pc)
		}
		m.step, m.problem = awsProfile, ""
		m.TrackStep()
		return nil
	case azureEndpoint:
		address := strings.TrimSuffix(strings.TrimSpace(m.input.Value()), "/")
		if !azureResource.MatchString(address) {
			m.com.Onboarding.InlineError("cloud configuration", "invalid endpoint")
			m.problem = "Enter an HTTPS resource URL ending in .openai.azure.com."
			return nil
		}
		if configured {
			if azureResourceRoot(pc.BaseURL) != address {
				m.com.Onboarding.InlineError("cloud configuration", "configured endpoint")
				m.problem = "To change your Azure endpoint, update your configuration."
				return nil
			}
			address = pc.BaseURL
		} else if endpoint, disabled := m.com.Config().ProviderSetup(string(m.provider.ID)); endpoint != "" || disabled {
			m.com.Onboarding.InlineError("cloud configuration", "invalid endpoint")
			m.problem = "Check the Azure resource endpoint in your configuration."
			return nil
		}
		p := m.provider
		p.APIEndpoint = address
		return ActionCloudKey{Provider: p}
	case vertexSetup:
		if configured {
			return ActionCloudReady{Provider: m.provider}
		}
	}
	m.com.Onboarding.Step("cloud configuration")
	return ActionCmd{m.check(true)}
}

// A new endpoint must be an Azure resource root, without credentials,
// query parameters or any shell expansion in the saved configuration.
var azureResource = regexp.MustCompile(`^https://[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?\.openai\.azure\.com$`)

// Show the resource root in the input while keeping the configured API
// path and trailing slash intact for verification and saving.
func azureResourceRoot(endpoint string) string {
	return strings.TrimSuffix(strings.TrimSuffix(endpoint, "/"), "/openai/v1")
}

// saveAzureSetup pairs a new endpoint with the freshly submitted key in
// one write. Never redirect an existing credential to a new endpoint.
func saveAzureSetup(ws workspace.Workspace, provider catwalk.Provider, apiKey string) error {
	id := string(catwalk.InferenceProviderAzure)
	if pc, ok := cloudProvider(ws, catwalk.InferenceProviderAzure); ok {
		if pc.BaseURL != provider.APIEndpoint {
			return errors.New("the Azure endpoint changed during setup, please reconnect")
		}
		return ws.SetProviderAPIKey(config.ScopeGlobal, id, apiKey)
	}
	if endpoint, disabled := ws.Config().ProviderSetup(id); endpoint != "" || disabled {
		return errors.New("the configured Azure endpoint is unavailable")
	}
	if !azureResource.MatchString(provider.APIEndpoint) {
		return errors.New("invalid Azure OpenAI endpoint")
	}
	if serverCloudConfig(ws) {
		return errors.New("set AZURE_OPENAI_API_ENDPOINT on the Crush server")
	}
	if err := ws.SetConfigFields(config.ScopeGlobal, map[string]any{
		config.ProviderPath(id, "base_url"): provider.APIEndpoint,
		config.ProviderPath(id, "api_key"):  apiKey,
	}); err != nil {
		return err
	}
	if pc, ok := cloudProvider(ws, catwalk.InferenceProviderAzure); !ok || pc.BaseURL != provider.APIEndpoint {
		return errors.New("could not load the new Azure OpenAI endpoint")
	}
	return nil
}

// Draw implements [Dialog].
func (m *CloudSetup) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := m.com.Styles
	width, inner := authWidths(t, area, authDialogMaxWidth)
	if inner < 4 || area.Dy() < 2 {
		return nil
	}
	var title string
	var parts []authPart
	gap := authGapPart()
	line := func(style lipgloss.Style, text string) {
		parts = append(parts, authClipPart(style.Padding(0, 1).Width(inner).Render(text)), gap)
	}
	pc, configured := cloudProvider(m.com.Workspace, m.provider.ID)
	switch m.step {
	case bedrockMethod:
		title = "Connect to Amazon Bedrock."
		region := "us-east-1"
		if m.provider.ID == catwalk.InferenceProviderBedrockEurope {
			region = "eu-west-1"
		}
		// Keep the current frame until the new region or an error is ready.
		if m.problem != "" {
			title = t.Dialog.OAuth.ErrorText.Render(m.problem)
		}
		parts = append(parts, gap)
		line(t.Dialog.OAuth.StatusText, ansi.Truncate("Region  "+region, inner-2, "…"))
		options := []string{"AWS credentials · Profile or SSO", "Bedrock API Key"}
		if configured && pc.APIKey != "" {
			options = []string{"Use existing Bedrock API Key", "Enter a new Bedrock API Key"}
		}
		for i, label := range options {
			style := t.Dialog.NormalItem
			if (i == 1) == m.useKey {
				style = t.Dialog.SelectedItem
			}
			row := authTextPart(style.Width(inner).Render(ansi.Truncate(label, inner-2, "…")))
			if i == 0 {
				// Let authFrame locate the first row after fitting the gaps.
				row.cur = tea.NewCursor(0, 0)
			}
			parts = append(parts, row)
		}
		parts = append(parts, gap)
	case awsProfile:
		title = "Connect with AWS credentials."
		parts = append(parts, gap)
		line(t.Dialog.OAuth.StatusText, "Set AWS_PROFILE in crushrc or restart Crush with your profile selected.")
		line(t.Dialog.OAuth.Instructions, "If you use SSO, run this in another terminal.")
	case vertexSetup:
		title = "Connect to Google Vertex AI."
		parts = append(parts, gap)
		if configured {
			line(t.Dialog.OAuth.Instructions, "Project and location found.")
		} else {
			line(t.Dialog.OAuth.Instructions, "Set VERTEXAI_PROJECT and VERTEXAI_LOCATION in crushrc or restart Crush with both variables set.")
		}
		line(t.Dialog.OAuth.StatusText, "To connect to Google Cloud, run this in another terminal.")
	case azureEndpoint:
		title = "Enter your Azure OpenAI endpoint."
		sizeDialogInput(t, &m.input, inner)
		input := m.input
		if m.busy {
			input.Blur()
		}
		parts = authInputParts(t, common.TextInputView(input), input.Cursor())
		if !m.busy && m.problem == "" {
			line(t.Dialog.OAuth.StatusText, "Use your resource endpoint.")
		}
	case azureServer:
		title = "Connect to Azure OpenAI."
		parts = append(parts, gap)
		line(t.Dialog.OAuth.StatusText, "Set AZURE_OPENAI_API_ENDPOINT on the Crush server and restart it.")
	}
	if cmd := m.loginCommand(); cmd != "" {
		line(t.Dialog.OAuth.Success, cmd)
	}
	if m.step != bedrockMethod {
		if m.busy {
			line(t.Dialog.OAuth.StatusText, "Checking configuration…")
		} else if m.problem != "" {
			line(t.Dialog.OAuth.ErrorText, m.problem)
		}
	}
	help := renderStepHelp(t, &m.help, m, inner, area.Dx(), true)
	heading := ansi.Truncate(title, inner-2, "…")
	view, cur := authFrame(t, width, area.Dy(), heading, parts, help, true)
	if m.step == bedrockMethod {
		m.rows = image.Rectangle{}
		if cur != nil {
			start := area.Max.Y - lipgloss.Height(view) + cur.Y
			m.rows = image.Rect(area.Min.X, start, area.Min.X+inner, min(start+2, area.Max.Y-1))
			cur = nil
		}
	}
	DrawOnboardingCursor(scr, area, view, cur)
	return cur
}

// ShortHelp implements [help.KeyMap].
func (m *CloudSetup) ShortHelp() []key.Binding {
	label := "retry"
	var extra []key.Binding
	switch m.step {
	case bedrockMethod:
		label = "confirm"
		extra = []key.Binding{upDownKey("choose"), key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "change region"))}
	case azureEndpoint:
		label = "continue"
	case vertexSetup:
		if _, ok := cloudProvider(m.com.Workspace, m.provider.ID); ok {
			label = "continue"
		}
	}
	if m.loginCommand() != "" {
		extra = append(extra, cloudCopyKey)
	}
	if m.busy && m.step != bedrockMethod {
		return append([]key.Binding{backKey}, extra...)
	}
	enter := key.NewBinding(key.WithKeys("enter", "ctrl+y"), key.WithHelp("enter", label))
	return dialogHelp(enter, backKey, extra...)
}

// FullHelp implements [help.KeyMap].
func (m *CloudSetup) FullHelp() [][]key.Binding { return [][]key.Binding{m.ShortHelp()} }
