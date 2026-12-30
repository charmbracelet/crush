package dialog

import (
	"context"
	"fmt"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/util"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/pkg/browser"
)

type OAuthProvider interface {
	name() string
	// The dialog runs initiateAuth, startPolling and submitCode off the
	// update loop. Their context ends with the sign-in, and whatever they
	// return after that is dropped.
	initiateAuth(ctx context.Context) tea.Msg
	startPolling(ctx context.Context, deviceCode string, expiresIn int) tea.Msg
	// supportsCodeEntry reports whether the sign-in can finish with a
	// code pasted back from the authorization page instead of the
	// loopback redirect — for when the user declines the browser
	// permission or the browser cannot reach the callback.
	supportsCodeEntry() bool
	// submitCode exchanges a pasted code (or full callback URL) for a
	// token. Only called when supportsCodeEntry is true.
	submitCode(ctx context.Context, input string) tea.Msg
}

// OAuthState represents the current state of the device flow.
type OAuthState int

const (
	OAuthStateInitializing OAuthState = iota
	OAuthStateDisplay
	OAuthStateSuccess
	OAuthStateSaving
	OAuthStateError
	OAuthStateExchangingCode
)

// OAuthID is the identifier for the model selection dialog.
const OAuthID = "oauth"

// OAuth handles the OAuth flow authentication.
type OAuth struct {
	authBase
	isOnboarding bool

	provider      catwalk.Provider
	model         config.SelectedModel
	modelType     config.SelectedModelType
	oAuthProvider OAuthProvider

	State OAuthState

	keyMap struct {
		Copy      key.Binding
		CopyURL   key.Binding
		Submit    key.Binding
		FocusCode key.Binding
	}

	deviceCode      string
	userCode        string
	verificationURL string
	expiresIn       int
	interval        int
	token           *oauth.Token
	grantReceived   bool
	// ctx lasts from the dialog opening until the sign-in ends.
	ctx    context.Context
	cancel context.CancelFunc
	// codeInput is the paste field for providers whose browser flow
	// can finish with a code entered back in the terminal.
	codeInput textinput.Model
	// errMsg is the reason the sign-in failed, shown in the error state.
	errMsg string
}

var _ Dialog = (*OAuth)(nil)

// newOAuth creates a new device flow component.
func newOAuth(
	com *common.Common,
	isOnboarding bool,
	provider catwalk.Provider,
	model config.SelectedModel,
	modelType config.SelectedModelType,
	oAuthProvider OAuthProvider,
) (*OAuth, tea.Cmd) {
	t := com.Styles

	m := OAuth{authBase: newAuthBase(com, t.Dialog.OAuth.Spinner)}
	m.isOnboarding = isOnboarding
	m.provider = provider
	m.model = model
	m.modelType = modelType
	m.oAuthProvider = oAuthProvider
	m.ctx, m.cancel = context.WithCancel(context.Background())
	m.State = OAuthStateInitializing

	m.keyMap.Copy = key.NewBinding(
		key.WithKeys("c"),
		key.WithHelp("c", "copy code"),
	)
	m.keyMap.CopyURL = key.NewBinding(
		key.WithKeys("u"),
		key.WithHelp("u", "copy url"),
	)
	m.keyMap.Submit = key.NewBinding(
		key.WithKeys("enter", "ctrl+y"),
	)
	m.keyMap.FocusCode = key.NewBinding(
		key.WithKeys("tab"),
		key.WithHelp("tab", "enter code"),
	)

	if m.oAuthProvider.supportsCodeEntry() {
		m.codeInput = textinput.New()
		m.codeInput.SetVirtualCursor(false)
		m.codeInput.Prompt = "> "
		m.codeInput.Placeholder = "Paste the code from the browser..."
		m.codeInput.SetStyles(t.TextInput)
		m.codeInput.Blur()
	}

	return &m, tea.Batch(m.spinner.Tick, m.authCmd(m.oAuthProvider.initiateAuth))
}

// oauthResultMsg ties a result to the dialog whose sign-in produced it, so
// a dismissed sign-in cannot answer for the next one.
type oauthResultMsg struct {
	from   *OAuth
	result tea.Msg
}

// A pasted code and the browser callback can finish concurrently.
type oauthManualResult struct{ result tea.Msg }

// ownCmd tags cmd's result as this dialog's.
func (m *OAuth) ownCmd(cmd tea.Cmd) tea.Cmd {
	return func() tea.Msg {
		return oauthResultMsg{from: m, result: cmd()}
	}
}

// authCmd runs one step of the sign-in, dropping its result once cancelled.
func (m *OAuth) authCmd(step func(context.Context) tea.Msg) tea.Cmd {
	return m.ownCmd(func() tea.Msg {
		msg := step(m.ctx)
		if m.ctx.Err() != nil {
			return nil
		}
		return msg
	})
}

// ID implements Dialog.
func (m *OAuth) ID() string {
	return OAuthID
}

// HandleMsg handles messages and state transitions.
func (m *OAuth) HandleMsg(msg tea.Msg) Action {
	metrics := m.onboardingMetrics()
	switch msg := msg.(type) {
	case oauthResultMsg:
		if msg.from != m {
			return nil
		}
		if manual, ok := msg.result.(oauthManualResult); ok {
			return m.HandleMsg(manual.result)
		}
		// A successful callback can still finish sign-in. A late browser
		// error or device fallback must not interrupt the pasted code.
		if m.State == OAuthStateExchangingCode {
			if _, ok := msg.result.(ActionCompleteOAuth); !ok {
				return nil
			}
		}
		return m.HandleMsg(msg.result)

	case spinner.TickMsg:
		switch m.State {
		case OAuthStateInitializing, OAuthStateDisplay, OAuthStateSaving, OAuthStateExchangingCode:
			return m.tickSpinner(msg)
		}

	case tea.KeyPressMsg:
		if m.State == OAuthStateExchangingCode && !key.Matches(msg, CloseKey) {
			return nil
		}
		// The paste field swallows keys while focused so typing lands in
		// it: enter submits the pasted code, esc steps back to the
		// buttons.
		if m.codeEntryActive() && m.codeInput.Focused() {
			switch {
			case key.Matches(msg, m.keyMap.Submit):
				if value := m.codeInput.Value(); value != "" {
					m.codeInput.Blur()
					m.State = OAuthStateExchangingCode
					metrics.OAuth("manual submitted")
					metrics.Step("oauth exchange")
					return ActionCmd{m.authCmd(func(ctx context.Context) tea.Msg {
						return oauthManualResult{m.oAuthProvider.submitCode(ctx, value)}
					})}
				}
				cmd := m.copyCodeAndOpenURL()
				return ActionCmd{cmd}

			case key.Matches(msg, CloseKey):
				m.codeInput.Blur()
				metrics.Step("oauth browser wait")
				return nil

			default:
				var cmd tea.Cmd
				m.codeInput, cmd = m.codeInput.Update(msg)
				if cmd != nil {
					return ActionCmd{cmd}
				}
				return nil
			}
		}

		switch {
		case m.codeEntryActive() && key.Matches(msg, m.keyMap.FocusCode):
			metrics.Step("oauth manual code")
			m.codeInput.Focus()
			return nil

		case key.Matches(msg, m.keyMap.Copy):
			cmd := m.copyCode()
			return ActionCmd{cmd}

		case key.Matches(msg, m.keyMap.CopyURL):
			cmd := m.copyURL()
			return ActionCmd{cmd}

		case key.Matches(msg, m.keyMap.Submit), key.Matches(msg, CloseKey):
			switch m.State {
			case OAuthStateSuccess:
				return m.confirmAndSelectModel()

			case OAuthStateSaving:
				// Save in progress; ignore enter and esc until it finishes.
				return nil
			}
			if key.Matches(msg, CloseKey) {
				// Cancel the in-flight authorization so a dismissed dialog
				// does not leave a poller or loopback listener behind.
				m.cancel()
				return ActionCloseOAuth{}
			}
			return ActionCmd{m.copyCodeAndOpenURL()}
		}

	case oauthDeviceFallback:
		if m.ctx.Err() != nil {
			return nil
		}
		m.recordOAuthError(msg.err)
		return m.HandleMsg(msg.device)

	case ActionInitiateOAuth:
		if m.ctx.Err() != nil {
			return nil
		}
		m.deviceCode = msg.DeviceCode
		m.userCode = msg.UserCode
		m.expiresIn = msg.ExpiresIn
		m.verificationURL = msg.VerificationURL
		m.interval = msg.Interval
		m.State = OAuthStateDisplay
		if m.deviceFlow() {
			metrics.Method("oauth device", "entered", "oauth device code")
			metrics.OAuth("code displayed")
		} else {
			metrics.Method("oauth browser", "entered", "oauth browser wait")
			if m.codeEntryActive() {
				metrics.OAuth("manual shown")
			}
		}
		return ActionCmd{m.authCmd(func(ctx context.Context) tea.Msg {
			return m.oAuthProvider.startPolling(ctx, msg.DeviceCode, msg.ExpiresIn)
		})}

	case oauthExchange:
		if m.ctx.Err() != nil || m.grantReceived {
			return nil
		}
		m.grantReceived = true
		metrics.OAuth("granted")
		metrics.Step("oauth exchange")
		return ActionCmd{m.authCmd(msg)}

	case ActionCompleteOAuth:
		if m.ctx.Err() != nil {
			return nil
		}
		if !m.grantReceived {
			metrics.OAuth("granted")
		}
		metrics.Step("saving")
		// The device flow finished and we have a token. Immediately
		// persist it and fetch models in the background (this triggers a
		// config reload that can take a few seconds), showing a spinner.
		// The success screen is presented only once that work completes,
		// so it truthfully means "ready to use" rather than gating the
		// work behind a keypress.
		m.State = OAuthStateSaving
		m.token = msg.Token
		m.cancel()
		return ActionCmd{tea.Batch(
			m.spinner.Tick,
			m.ownCmd(m.saveCredential()),
		)}

	case ActionOAuthErrored:
		if m.ctx.Err() != nil {
			return nil
		}
		m.recordOAuthError(msg.Error)
		metrics.Step("oauth error")
		m.State = OAuthStateError
		m.errMsg = errText(msg.Error)
		m.cancel()
		return ActionCmd{util.ReportError(msg.Error)}

	case tea.PasteMsg:
		// Pasting into the dialog goes straight into the paste field,
		// no focus step needed.
		if m.codeEntryActive() {
			if !m.codeInput.Focused() {
				metrics.Step("oauth manual code")
			}
			m.codeInput.Focus()
			var cmd tea.Cmd
			m.codeInput, cmd = m.codeInput.Update(msg)
			if cmd != nil {
				return ActionCmd{cmd}
			}
		}

	case oauthSaveDoneMsg:
		if m.State != OAuthStateSaving {
			return nil
		}
		metrics.Step("oauth success")
		// Credential saved and models fetched. Present the confirmation
		// screen; the actual model selection happens when the user
		// acknowledges it (fast, since the work is already done).
		m.State = OAuthStateSuccess
		return nil

	case oauthSaveErrMsg:
		if m.State != OAuthStateSaving {
			return nil
		}
		metrics.Failed("credential save", "write", true)
		metrics.Step("oauth error")
		// Save failed; surface the error and move to the error state so
		// the user can dismiss and retry the flow.
		m.State = OAuthStateError
		m.errMsg = errText(msg.err)
		return ActionCmd{util.ReportError(msg.err)}
	}
	return nil
}

// oauthSaveDoneMsg is emitted by the background save command once the
// credential has been persisted and models fetched. The model-selection
// details are read from the dialog's own fields when the user confirms.
type oauthSaveDoneMsg struct{}

// oauthSaveErrMsg is emitted by the background save command when persisting
// the credential fails.
type oauthSaveErrMsg struct {
	err error
}

// Draw renders the device flow dialog.
func (m *OAuth) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := m.com.Styles
	width, innerWidth := authWidths(t, area, authDialogMaxWidth)
	title := fmt.Sprintf("Authenticate with %s", m.oAuthProvider.name())
	help := renderStepHelp(t, &m.help, m, innerWidth, area.Dx(), m.isOnboarding)
	view, cur := authFrame(t, width, area.Dy(), title, m.body(innerWidth), help, m.isOnboarding)
	authDraw(scr, area, view, cur, m.isOnboarding)
	return cur
}

// body renders the dialog's content for the current state, innerWidth
// cells wide; the paste field carries its cursor while it is focused.
func (m *OAuth) body(innerWidth int) []authPart {
	var (
		t               = m.com.Styles
		statusTextStyle = t.Dialog.OAuth.StatusText
		gap             = authGapPart()
	)

	switch m.State {
	case OAuthStateInitializing:
		status := authSpinnerLine(t, m.spinner, innerWidth, "Initializing...")
		return []authPart{gap, authTextPart(status), gap}

	case OAuthStateExchangingCode:
		status := authSpinnerLine(t, m.spinner, innerWidth, "Verifying code...")
		return []authPart{gap, authTextPart(status), gap}

	case OAuthStateDisplay:
		flow := m.flowCopy()
		// Render each text segment with its own style. Wrapping the
		// whole concatenation in a single style would lose the text
		// color after the enter key's reset code.
		instructions := lipgloss.NewStyle().
			Width(innerWidth).
			Padding(0, 1).
			Render(t.Dialog.OAuth.Instructions.Render("Press ") +
				t.Dialog.OAuth.Enter.Render("enter") +
				t.Dialog.OAuth.Instructions.Render(" to "+flow.enterHint+"."))

		parts := []authPart{gap, authTextPart(instructions), gap}
		if m.deviceFlow() {
			// The code box gives up its padding rows first on a short
			// screen, down to the code with one row around it.
			codeBox := authPart{
				kind:   authBox,
				height: oauthCodeBoxHeight,
				render: func(height int) string {
					return lipgloss.NewStyle().
						Width(innerWidth).
						Height(height).
						Align(lipgloss.Center, lipgloss.Center).
						Background(t.Dialog.OAuth.UserCodeBg).
						Render(t.Dialog.OAuth.UserCode.Render(m.userCode))
				},
			}
			parts = append(parts, codeBox, gap)
		}

		url := authLinkBlock(t, innerWidth, m.verificationURL, "oauth-verify", "Browser not opening? Pay a visit to:")
		waiting := authSpinnerLine(t, m.spinner, innerWidth, flow.waiting)
		parts = append(parts, authClipPart(url), gap, authTextPart(waiting), gap)

		if m.codeEntryActive() {
			// The manual fallback: the authorization page shows a code
			// to paste when the redirect cannot come back on its own.
			sizeDialogInput(t, &m.codeInput, innerWidth)
			parts = append(parts, authClipPart(statusTextStyle.
				Width(innerWidth).
				Padding(0, 1).
				Render("Declined or browser didn't connect? Enter the code from the page:")))
			var cur *tea.Cursor
			if m.codeInput.Focused() {
				cur = m.codeInput.Cursor()
			}
			parts = append(parts, authInputParts(t, common.TextInputView(m.codeInput), cur)...)
		}
		return parts

	case OAuthStateSuccess:
		return authSuccessParts(t, innerWidth)

	case OAuthStateSaving:
		status := authSpinnerLine(t, m.spinner, innerWidth, "Fetching models...")
		if m.isOnboarding {
			return []authPart{gap, authTextPart(status), gap}
		}
		// In a framed dialog the empty help row provides the gap.
		return []authPart{gap, authTextPart(status)}

	case OAuthStateError:
		return authErrorParts(t, innerWidth, m.errMsg)

	default:
		return nil
	}
}

// oauthCodeBoxHeight is the device code box's height with room to spare.
const oauthCodeBoxHeight = 7

// FullHelp returns the full help view.
func (m *OAuth) FullHelp() [][]key.Binding {
	return [][]key.Binding{m.ShortHelp()}
}

// ShortHelp returns the full help view.
func (m *OAuth) ShortHelp() []key.Binding {
	switch m.State {
	case OAuthStateError:
		return []key.Binding{authEscKey(true)}

	case OAuthStateSuccess:
		return []key.Binding{finishKey("finish")}

	case OAuthStateSaving:
		// No actionable keys while the save completes.
		return nil

	case OAuthStateInitializing, OAuthStateExchangingCode:
		// Only esc does anything yet: it abandons the sign-in.
		return []key.Binding{authEscKey(false)}

	default:
		if m.codeEntryActive() && m.codeInput.Focused() {
			return []key.Binding{
				key.NewBinding(
					key.WithKeys("enter", "ctrl+y"),
					key.WithHelp("enter", "submit code"),
				),
				backKey,
			}
		}
		submit := m.keyMap.Submit
		submit.SetHelp("enter", m.flowCopy().enterHelp)
		// The main action and esc come first so a narrow help bar
		// truncates the optional hints rather than the way out.
		h := []key.Binding{submit, authEscKey(false)}
		if m.codeEntryActive() {
			h = append(h, m.keyMap.FocusCode)
		}
		if m.deviceFlow() {
			h = append(h, m.keyMap.Copy)
		}
		return append(h, m.keyMap.CopyURL)
	}
}

// oauthFlowCopy is the text that differs between the two sign-in flows,
// kept together so the instructions and the help bar say the same thing.
type oauthFlowCopy struct {
	// enterHint finishes "Press enter to ..." in the instructions.
	enterHint string
	// enterHelp labels enter in the help bar.
	enterHelp string
	// waiting is shown beside the spinner while the sign-in completes.
	waiting string
}

var (
	browserFlowCopy = oauthFlowCopy{
		enterHint: "open the browser and authenticate",
		enterHelp: "open browser",
		waiting:   "Waiting for browser authentication...",
	}
	deviceFlowCopy = oauthFlowCopy{
		enterHint: "copy the code below and open the browser",
		enterHelp: "copy & open",
		waiting:   "Verifying...",
	}
)

// deviceFlow reports whether the sign-in is a device flow: the user
// copies a code out and enters it on the verification page, rather than
// authorizing in a browser that calls back.
func (m *OAuth) deviceFlow() bool {
	return m.userCode != ""
}

// flowCopy returns the text for the current flow.
func (m *OAuth) flowCopy() oauthFlowCopy {
	if m.deviceFlow() {
		return deviceFlowCopy
	}
	return browserFlowCopy
}

// codeEntryActive reports whether the paste field is shown: a browser
// flow in its display state with no device code in play (the device
// flow's code is only ever copied out, never pasted in).
func (m *OAuth) codeEntryActive() bool {
	return m.oAuthProvider.supportsCodeEntry() &&
		m.State == OAuthStateDisplay && !m.deviceFlow()
}

func (m *OAuth) copyCode() tea.Cmd {
	if m.State != OAuthStateDisplay || !m.deviceFlow() {
		return nil
	}
	return common.CopyToClipboard(m.userCode, "Code copied to clipboard")
}

func (m *OAuth) copyURL() tea.Cmd {
	if m.State != OAuthStateDisplay {
		return nil
	}
	return common.CopyToClipboard(m.verificationURL, "URL copied to clipboard")
}

func (m *OAuth) copyCodeAndOpenURL() tea.Cmd {
	if m.State != OAuthStateDisplay {
		return nil
	}
	m.onboardingMetrics().OAuth("browser requested")
	url := m.verificationURL
	openURL := m.ownCmd(func() tea.Msg {
		if err := browser.OpenURL(url); err != nil {
			return ActionOAuthErrored{fmt.Errorf("%w: %w", errBrowserOpen, err)}
		}
		return nil
	})
	if !m.deviceFlow() {
		// Browser flows have no code to copy; just open the URL.
		return openURL
	}
	return common.CopyToClipboardWithCallback(m.userCode, "Code copied and URL opened", openURL)
}

// saveCredential returns a command that persists the OAuth token and
// triggers the config reload (including model discovery) off the UI update
// loop. It reports completion via oauthSaveDoneMsg or oauthSaveErrMsg.
func (m *OAuth) saveCredential() tea.Cmd {
	// Capture the fields the command needs so it does not race with
	// dialog state.
	var (
		com      = m.com
		provider = m.provider
		token    = m.token
	)
	return func() tea.Msg {
		if err := com.Workspace.SetProviderAPIKey(config.ScopeGlobal, string(provider.ID), token); err != nil {
			return oauthSaveErrMsg{err: fmt.Errorf("failed to save API key: %w", err)}
		}
		return oauthSaveDoneMsg{}
	}
}

// confirmAndSelectModel is invoked when the user acknowledges the success
// screen. The credential is already saved, so this only resumes model
// selection, which closes the dialog.
func (m *OAuth) confirmAndSelectModel() Action {
	return ActionSelectModel{
		Provider:  m.provider,
		Model:     m.model,
		ModelType: m.modelType,
	}
}
