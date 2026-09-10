package dialog

import (
	"fmt"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/tone"
	"charm.land/x/nerdfont"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/keyring"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/ui/util"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

type APIKeyInputState int

const (
	APIKeyInputStateInitial APIKeyInputState = iota
	APIKeyInputStateVerifying
	APIKeyInputStateVerified
	APIKeyInputStateError
)

// APIKeyInputID is the identifier for the model selection dialog.
const APIKeyInputID = "api_key_input"

// APIKeyInput represents a model selection dialog.
type APIKeyInput struct {
	authBase
	isOnboarding bool

	provider  catwalk.Provider
	model     config.SelectedModel
	modelType config.SelectedModelType

	state APIKeyInputState

	keyMap struct {
		Submit key.Binding
	}
	input textinput.Model

	// keychainAvailable is probed once at dialog creation so the Draw
	// path never waits on a keyring daemon.
	keychainAvailable bool
}

var _ Dialog = (*APIKeyInput)(nil)

// NewAPIKeyInput creates a new Models dialog.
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
	m.input.Placeholder = "Paste your key..."
	m.input.SetStyles(com.Styles.TextInput)
	m.input.Focus()

	m.keyMap.Submit = key.NewBinding(
		key.WithKeys("enter", "ctrl+y"),
		key.WithHelp("enter", "submit"),
	)
	m.keychainAvailable = keyring.Available()

	return &m, nil
}

// ID implements Dialog.
func (m *APIKeyInput) ID() string {
	return APIKeyInputID
}

// HandleMsg implements [Dialog].
func (m *APIKeyInput) HandleMsg(msg tea.Msg) Action {
	switch msg := msg.(type) {
	case ActionChangeAPIKeyState:
		m.state = msg.State
		switch m.state {
		case APIKeyInputStateVerifying:
			cmd := tea.Batch(m.spinner.Tick, m.verifyAPIKey)
			return ActionCmd{cmd}
		}
	case spinner.TickMsg:
		switch m.state {
		case APIKeyInputStateVerifying:
			return m.tickSpinner(msg)
		}
	case tea.KeyPressMsg:
		switch {
		case m.state == APIKeyInputStateVerifying:
			// do nothing
		case key.Matches(msg, CloseKey):
			switch m.state {
			case APIKeyInputStateVerified:
				return m.saveKeyAndContinue()
			default:
				return ActionClose{}
			}
		case key.Matches(msg, m.keyMap.Submit):
			switch m.state {
			case APIKeyInputStateInitial, APIKeyInputStateError:
				return ActionChangeAPIKeyState{State: APIKeyInputStateVerifying}
			case APIKeyInputStateVerified:
				return m.saveKeyAndContinue()
			}
		default:
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			if cmd != nil {
				return ActionCmd{cmd}
			}
		}
	case tea.PasteMsg:
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		if cmd != nil {
			return ActionCmd{cmd}
		}
	}
	return nil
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
	parts := authInputParts(t, m.input.View(), m.input.Cursor())
	if m.keychainAvailable {
		parts = append(parts,
			authClipPart(textStyle.Width(contentWidth).Render("This will be stored in your system keychain.")),
			authClipPart(textStyle.Width(contentWidth).Render(fmt.Sprintf("Keychain service: %q", keyring.Service))),
		)
	} else {
		parts = append(parts,
			authClipPart(textStyle.Width(contentWidth).Render("This will be written in your global configuration:")),
			// Break the path at any character: it has no spaces to wrap at,
			// and continuation lines must keep the padding.
			authClipPart(textStyle.Width(contentWidth).Render(ansi.Hardwrap(config.GlobalConfigData(),
				max(1, contentWidth-textStyle.GetHorizontalFrameSize()), true))),
		)
	}
	parts = append(parts, authGapPart())
	help := renderDialogHelp(t, &m.help, m, contentWidth)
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
		return accentStyle.Render(fmt.Sprintf("%s Key", m.provider.Name)) + textStyle.Render(" validated.")
	case APIKeyInputStateError:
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
	case APIKeyInputStateVerifying:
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
		ts := t.TextInput
		ts.Focused.Prompt = ts.Focused.Prompt.Foreground(tone.Cherry)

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
		// Keys are ignored until verification finishes.
		return nil
	case APIKeyInputStateVerified:
		return []key.Binding{finishKey("save & continue")}
	default:
		// No sign-in is running yet, so esc has nothing to cancel.
		return []key.Binding{m.keyMap.Submit, authEscKey(true)}
	}
}

func (m *APIKeyInput) verifyAPIKey() tea.Msg {
	start := time.Now()

	providerConfig := config.ProviderConfig{
		ID:           string(m.provider.ID),
		Name:         m.provider.Name,
		APIKey:       m.input.Value(),
		Type:         m.provider.Type,
		BaseURL:      m.provider.APIEndpoint,
		ExtraHeaders: m.provider.DefaultHeaders,
	}
	err := providerConfig.TestConnection(m.com.Workspace.Resolver())

	// intentionally wait for at least 750ms to make sure the user sees the spinner
	elapsed := time.Since(start)
	minimum := 750 * time.Millisecond
	if elapsed < minimum {
		time.Sleep(minimum - elapsed)
	}

	if err == nil {
		return ActionChangeAPIKeyState{APIKeyInputStateVerified}
	}
	return ActionChangeAPIKeyState{APIKeyInputStateError}
}

func (m *APIKeyInput) saveKeyAndContinue() Action {
	providerID := string(m.provider.ID)
	secret := m.input.Value()
	err := m.com.Workspace.SetProviderAPIKey(config.ScopeGlobal, providerID, secret)
	if err != nil {
		return ActionCmd{util.ReportError(fmt.Errorf("failed to save API key: %w", err))}
	}

	selectModel := ActionSelectModel{
		Provider:  m.provider,
		Model:     m.model,
		ModelType: m.modelType,
	}
	// The dialog promised keychain storage based on the availability
	// probe; confirm the secret actually landed there. A write the
	// backend refuses silently falls back to the config file, and the
	// user must not walk away believing the key is in the keychain.
	// In client/server mode this checks the client's keyring, matching
	// the probe that drove the dialog's storage label.
	if m.keychainAvailable && !keyring.Verify(providerID, secret) {
		return ActionCmd{Cmd: tea.Batch(
			util.ReportWarn("Keychain write failed; the API key was saved to your config file instead."),
			util.CmdHandler(selectModel),
		)}
	}
	return selectModel
}
