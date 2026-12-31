package dialog

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/x/nerdfont"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/event"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

type APIKeyInputState int

const (
	APIKeyInputStateInitial APIKeyInputState = iota
	APIKeyInputStateVerifying
	APIKeyInputStateVerified
	APIKeyInputStateError
	APIKeyInputStateSaving
)

// APIKeyInputID identifies the API Key dialog.
const APIKeyInputID = "api_key_input"

// APIKeyInput verifies and saves a provider credential.
type APIKeyInput struct {
	authBase
	isOnboarding bool

	provider  catwalk.Provider
	model     config.SelectedModel
	modelType config.SelectedModelType

	state     APIKeyInputState
	detected  *config.ProviderConfig
	cancel    context.CancelFunc
	problem   string
	validated bool

	keyMap struct {
		Submit key.Binding
	}
	input textinput.Model
}

var _ Dialog = (*APIKeyInput)(nil)

// NewAPIKeyInput prompts for a new provider credential.
func NewAPIKeyInput(
	com *common.Common,
	isOnboarding bool,
	provider catwalk.Provider,
	model config.SelectedModel,
	modelType config.SelectedModelType,
) (*APIKeyInput, tea.Cmd) {
	t := com.Styles

	m := APIKeyInput{authBase: newAuthBase(com, t.Dialog.APIKey.Spinner)}
	m.isOnboarding = isOnboarding
	m.provider = provider
	m.model = model
	m.modelType = modelType

	m.input = textinput.New()
	m.input.SetVirtualCursor(false)
	m.input.EchoMode = textinput.EchoPassword
	m.input.EchoCharacter = '•'
	m.input.Placeholder = "Paste your key..."
	m.input.SetStyles(com.Styles.TextInput)
	m.input.Focus()

	m.keyMap.Submit = key.NewBinding(
		key.WithKeys("enter", "ctrl+y"),
		key.WithHelp("enter", "submit"),
	)

	return &m, nil
}

// ID implements Dialog.
func (m *APIKeyInput) ID() string {
	return APIKeyInputID
}

// NewDetectedAPIKey checks an existing credential in place. It never copies
// the resolved value into the input or writes it to the configuration.
func NewDetectedAPIKey(com *common.Common, p catwalk.Provider, pc config.ProviderConfig) (*APIKeyInput, tea.Cmd) {
	m, _ := NewAPIKeyInput(com, true, p, config.SelectedModel{Provider: string(p.ID)}, config.SelectedModelTypeLarge)
	m.detected = &pc
	return m, m.verifyAPIKey()
}

type apiKeyResult struct {
	from    *APIKeyInput
	check   config.APIKeyCheck
	problem string
}

func (m *APIKeyInput) onboardingMetrics() *event.Onboarding {
	if !m.isOnboarding {
		return nil
	}
	return m.com.Onboarding
}

// HandleMsg implements [Dialog].
func (m *APIKeyInput) HandleMsg(msg tea.Msg) Action {
	switch msg := msg.(type) {
	case apiKeyResult:
		if msg.from != m {
			return nil
		}
		metrics := m.onboardingMetrics()
		if m.state == APIKeyInputStateVerifying {
			metrics.CheckFinished(msg.check.Kind, msg.check.Result, msg.check.Reason)
		} else if m.state == APIKeyInputStateSaving && msg.problem != "" {
			metrics.Failed("credential save", "write", true)
		}
		if msg.problem != "" {
			m.state, m.problem = APIKeyInputStateError, msg.problem
			metrics.Step("key entry")
			return nil
		}
		if m.state == APIKeyInputStateSaving || m.detected != nil && m.input.Value() == "" {
			return ActionSelectModel{Provider: m.provider, Model: m.model, ModelType: m.modelType}
		}
		m.state = APIKeyInputStateVerified
		m.validated = msg.check.Result == "accepted"
		metrics.Step("key verified")
	case spinner.TickMsg:
		if m.state == APIKeyInputStateVerifying || m.state == APIKeyInputStateSaving {
			return m.tickSpinner(msg)
		}
	case tea.KeyPressMsg:
		switch {
		case m.state == APIKeyInputStateSaving:
			return nil
		case m.state == APIKeyInputStateVerified:
			if key.Matches(msg, m.keyMap.Submit, CloseKey) {
				return ActionCmd{m.saveKey()}
			}
		case key.Matches(msg, CloseKey):
			if m.cancel != nil {
				m.cancel()
			}
			if m.state == APIKeyInputStateVerifying {
				m.onboardingMetrics().CheckFinished("", "cancelled", "")
			}
			return ActionClose{}
		case m.state == APIKeyInputStateVerifying:
			return nil
		case m.offerSignIn() && msg.String() == "ctrl+o":
			return ActionSelectAuthMethod{Provider: m.provider, Model: m.model, ModelType: m.modelType, UseOAuth: true}
		case key.Matches(msg, m.keyMap.Submit):
			if m.input.Value() != "" || m.detected != nil {
				return ActionCmd{m.verifyAPIKey()}
			}
		default:
			return m.editKey(msg)
		}
	case tea.PasteMsg:
		if m.state == APIKeyInputStateInitial || m.state == APIKeyInputStateError {
			msg.Content = strings.TrimSpace(msg.Content)
			return m.editKey(msg)
		}
	}
	return nil
}

func (m *APIKeyInput) editKey(msg tea.Msg) Action {
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	if cmd != nil {
		return ActionCmd{cmd}
	}
	return nil
}

func (m *APIKeyInput) offerSignIn() bool {
	return m.detected != nil && m.state == APIKeyInputStateError &&
		(m.provider.ID == catwalk.InferenceProviderOpenAI || m.provider.ID == catwalk.InferenceProviderXAI)
}

// Draw implements [Dialog].
func (m *APIKeyInput) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := m.com.Styles
	width, contentWidth := authWidths(t, area, authDialogMaxWidth)
	// The prompt icon differs per state (the error icon is wider), so
	// set it before sizing the text area around it.
	m.applyInputState()
	sizeDialogInput(t, &m.input, contentWidth)

	textStyle := t.Dialog.SecondaryText
	// The input is the first thing in the body; the note about where
	// the key is saved gives way first on a short screen.
	parts := authInputParts(t, common.TextInputView(m.input), m.input.Cursor())
	if m.detected != nil && m.input.Value() == "" {
		notice := "Checking the existing API Key."
		if m.state == APIKeyInputStateError {
			notice = "Press enter to retry or paste another API Key."
		}
		parts = append(parts, authClipPart(textStyle.Width(contentWidth).Render(notice)), authGapPart())
	} else {
		parts = append(parts,
			authClipPart(textStyle.Width(contentWidth).Render("This will be written in your global configuration:")),
			// Break the path at any character: it has no spaces to wrap at,
			// and continuation lines must keep the padding.
			authClipPart(textStyle.Width(contentWidth).Render(ansi.Hardwrap(config.GlobalConfigData(),
				max(1, contentWidth-textStyle.GetHorizontalFrameSize()), true))),
			authGapPart(),
		)
	}
	help := renderStepHelp(t, &m.help, m, contentWidth, area.Dx(), m.isOnboarding)
	view, cur := authFrame(t, width, area.Dy(), m.dialogTitle(), parts, help, m.isOnboarding)
	authDraw(scr, area, view, cur, m.isOnboarding)
	return cur
}

func (m *APIKeyInput) dialogTitle() string {
	var (
		t           = m.com.Styles
		textStyle   = t.Dialog.TitleText
		errorStyle  = t.Dialog.TitleError
		accentStyle = t.Dialog.TitleAccent
	)
	switch m.state {
	case APIKeyInputStateInitial:
		return textStyle.Render("Enter your ") + accentStyle.Render(fmt.Sprintf("%s Key", m.provider.Name)) + textStyle.Render(".")
	case APIKeyInputStateVerifying:
		return textStyle.Render("Verifying your ") + accentStyle.Render(fmt.Sprintf("%s Key", m.provider.Name)) + textStyle.Render("...")
	case APIKeyInputStateVerified:
		// A skipped or inconclusive check doesn't establish validity.
		if !m.validated {
			return textStyle.Render("Save your ") + accentStyle.Render(m.provider.Name+" API Key") + textStyle.Render("?")
		}
		return accentStyle.Render(fmt.Sprintf("%s Key", m.provider.Name)) + textStyle.Render(" validated.")
	case APIKeyInputStateSaving:
		return textStyle.Render("Saving your API Key...")
	case APIKeyInputStateError:
		if m.problem != "" {
			return errorStyle.Render(m.problem)
		}
		return errorStyle.Render("Invalid ") + accentStyle.Render(fmt.Sprintf("%s Key", m.provider.Name)) + errorStyle.Render(". Try again?")
	}
	return ""
}

// applyInputState sets the input's prompt, styles and focus for the
// current state.
func (m *APIKeyInput) applyInputState() {
	t := m.com.Styles

	switch m.state {
	case APIKeyInputStateInitial:
		m.input.Prompt = "> "
		m.input.SetStyles(t.TextInput)
		m.input.Focus()
	case APIKeyInputStateVerifying, APIKeyInputStateSaving:
		if m.detected != nil {
			m.input.Placeholder = ""
		}
		ts := t.TextInput
		ts.Blurred.Prompt = ts.Focused.Prompt

		m.input.Prompt = m.spinner.View()
		m.input.SetStyles(ts)
		m.input.Blur()
	case APIKeyInputStateVerified:
		ts := t.TextInput
		ts.Blurred.Prompt = ts.Focused.Prompt

		m.input.Prompt = styles.CheckIcon + " "
		m.input.SetStyles(ts)
		m.input.Blur()
	case APIKeyInputStateError:
		m.input.Placeholder = "Paste your key..."
		ts := t.TextInput
		ts.Focused.Prompt = ts.Focused.Prompt.Foreground(t.Dialog.TitleError.GetForeground())

		m.input.Prompt = nerdfont.Glyph(styles.LSPErrorIcon, "E") + " "
		m.input.SetStyles(ts)
		m.input.Focus()
	}
}

// FullHelp returns the full help view.
func (m *APIKeyInput) FullHelp() [][]key.Binding {
	return [][]key.Binding{m.ShortHelp()}
}

// ShortHelp returns the short help view for the current state.
func (m *APIKeyInput) ShortHelp() []key.Binding {
	switch m.state {
	case APIKeyInputStateVerifying:
		return []key.Binding{authEscKey(false)}
	case APIKeyInputStateSaving:
		return nil
	case APIKeyInputStateVerified:
		return []key.Binding{finishKey("save & continue")}
	default:
		bindings := []key.Binding{m.keyMap.Submit, authEscKey(true)}
		if m.offerSignIn() {
			bindings = append(bindings, key.NewBinding(key.WithKeys("ctrl+o"), key.WithHelp("ctrl+o", "Sign In")))
		}
		return bindings
	}
}

func (m *APIKeyInput) verifyAPIKey() tea.Cmd {
	m.state = APIKeyInputStateVerifying
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	pc := config.ProviderConfig{
		ID:           string(m.provider.ID),
		Name:         m.provider.Name,
		APIKey:       m.input.Value(),
		Type:         m.provider.Type,
		BaseURL:      m.provider.APIEndpoint,
		ExtraHeaders: m.provider.DefaultHeaders,
	}
	source := "entered"
	if m.detected != nil && m.input.Value() == "" {
		pc = *m.detected
		source = pc.APIKeySource()
	}
	m.onboardingMetrics().CheckStarted(source)
	ws := m.com.Workspace
	return tea.Batch(m.spinner.Tick, func() tea.Msg {
		defer cancel()
		start := time.Now()
		check, err := pc.CheckAPIKey(ctx, ws.Resolver())
		// Give the spinner time to appear even for a fast response.
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(750*time.Millisecond - time.Since(start)):
		}
		result := apiKeyResult{from: m, check: check}
		switch {
		case errors.Is(err, config.ErrKeyRejected):
			result.problem = "API Key rejected. Try again?"
		case err != nil && check.Reason == "permission denied":
			result.problem = "Access denied. Check the API Key’s permissions."
		case err != nil && check.Reason == "rate limit":
			result.problem = "Rate limit reached. Try again later."
		case err != nil && check.Reason == "service unavailable":
			result.problem = "Provider unavailable. Try again later."
		case err != nil && check.Reason == "invalid endpoint":
			result.problem = "Check the provider’s endpoint in your configuration."
		case err != nil:
			result.problem = "Couldn’t verify the API Key. Try again?"
		}
		return result
	})
}

func (m *APIKeyInput) saveKey() tea.Cmd {
	m.state = APIKeyInputStateSaving
	m.onboardingMetrics().Step("saving")
	ws, provider, value, onboarding := m.com.Workspace, m.provider, m.input.Value(), m.isOnboarding
	return tea.Batch(m.spinner.Tick, func() tea.Msg {
		var err error
		if onboarding && provider.ID == catwalk.InferenceProviderAzure {
			err = saveAzureSetup(ws, provider, value)
		} else {
			err = ws.SetProviderAPIKey(config.ScopeGlobal, string(provider.ID), value)
		}
		result := apiKeyResult{from: m}
		if err != nil {
			result.problem = "Couldn’t save the API Key. Try again?"
		}
		return result
	})
}
