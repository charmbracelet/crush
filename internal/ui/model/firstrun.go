package model

import (
	"cmp"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/lipgloss/v2"
	agenttools "github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/event"
	"github.com/charmbracelet/crush/internal/home"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/tips"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/ui/util"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// firstRunState holds what the first-run experience needs to remember. There
// is no separate onboarding screen: a user without a provider lands in the
// regular editor, and only the first send asks them to pick one.
type firstRunState struct {
	// noProvider is true until a provider and model are set up.
	noProvider bool
	// needsInit is true while the project has no context file yet.
	needsInit bool
	// held is the message the user sent before a model was ready. It goes
	// out as soon as one is.
	held *heldMessage

	// startedAt is when the UI opened without a provider. It is zero when a
	// provider was already set up.
	startedAt time.Time
	// onboarding is what telemetry knows about this onboarding attempt.
	onboarding event.Onboarding
	// firstTurn follows the first prompt after onboarding, for telemetry.
	firstTurn *firstTurn
}

// heldMessage is a prompt waiting for a model.
type heldMessage struct {
	content     string
	attachments []message.Attachment
}

// featuredProviders are the providers the first-run card lists, in order.
// The detail says how each one signs in; it must match what Crush supports.
var featuredProviders = []struct {
	id     catwalk.InferenceProvider
	name   string
	detail string
	// needsKey marks providers that only need an API key, which the card
	// asks for in place.
	needsKey bool
	// keyURL is where to create a key, shown on the key step.
	keyURL string
}{
	{"hyper", "Hyper", "Charm account · optimized for Crush", false, ""},
	{catwalk.InferenceProviderAnthropic, "Anthropic", "paste an API key", true, "console.anthropic.com/settings/keys"},
	{catwalk.InferenceProviderOpenAI, "OpenAI", "ChatGPT sign-in or API key", false, ""},
	{catwalk.InferenceProviderCopilot, "GitHub Copilot", "sign in with GitHub", false, ""},
}

// isOnboarding reports whether no provider is set up yet.
func (m *UI) isOnboarding() bool {
	return m.firstRun.noProvider
}

// providerCardChoices lists the rows of the first-run provider card. The
// providers that already have a credential come first, since choosing one
// needs nothing more than enter; then the featured providers the catalog
// offers, then a way to see the rest.
func providerCardChoices(providers []catwalk.Provider, ready []config.ProviderConfig) []dialog.ProviderChoice {
	available := make(map[catwalk.InferenceProvider]catwalk.Provider, len(providers))
	for _, p := range providers {
		available[p.ID] = p
	}

	featuredName := make(map[string]string, len(featuredProviders))
	order := make(map[string]int, len(featuredProviders))
	for i, fp := range featuredProviders {
		featuredName[string(fp.id)] = fp.name
		order[string(fp.id)] = i
	}

	// Only catalog providers can be set up from the card, which picks the
	// catalog's default model for them.
	var found []config.ProviderConfig
	for _, pc := range ready {
		if _, ok := available[catwalk.InferenceProvider(pc.ID)]; ok {
			found = append(found, pc)
		}
	}
	slices.SortStableFunc(found, func(a, b config.ProviderConfig) int {
		ai, aFeatured := order[a.ID]
		bi, bFeatured := order[b.ID]
		switch {
		case aFeatured && bFeatured:
			return cmp.Compare(ai, bi)
		case aFeatured:
			return -1
		case bFeatured:
			return 1
		}
		return cmp.Compare(a.ID, b.ID)
	})

	choices := make([]dialog.ProviderChoice, 0, len(found)+len(featuredProviders)+1)
	listed := make(map[string]bool, len(found))
	for _, pc := range found {
		name := cmp.Or(featuredName[pc.ID], available[catwalk.InferenceProvider(pc.ID)].Name, pc.Name, pc.ID)
		choices = append(choices, dialog.ProviderChoice{
			ID:     pc.ID,
			Name:   name,
			Detail: readyDetail(pc),
			Ready:  true,
		})
		listed[pc.ID] = true
	}
	for _, fp := range featuredProviders {
		if _, ok := available[fp.id]; !ok || listed[string(fp.id)] {
			continue
		}
		choices = append(choices, dialog.ProviderChoice{
			ID:       string(fp.id),
			Name:     fp.name,
			Detail:   fp.detail,
			NeedsKey: fp.needsKey,
			KeyURL:   fp.keyURL,
		})
	}
	choices = append(choices, dialog.ProviderChoice{
		ID:     dialog.ChoiceMoreProviders,
		Name:   "More providers…",
		Detail: "",
	})
	return choices
}

// readyDetail says where a ready provider's credential was found, without
// revealing it.
func readyDetail(pc config.ProviderConfig) string {
	switch {
	case pc.OAuthToken != nil:
		return "already signed in"
	case strings.HasPrefix(pc.APIKey, "$"):
		return credentialSource(pc) + " found"
	default:
		return "key found"
	}
}

// defaultSelection returns the model a provider starts with: its default
// large model, or its first model when the catalog names none.
func defaultSelection(p catwalk.Provider) (config.SelectedModel, bool) {
	var picked *catwalk.Model
	for i := range p.Models {
		if p.Models[i].ID == p.DefaultLargeModelID {
			picked = &p.Models[i]
			break
		}
	}
	if picked == nil && len(p.Models) > 0 {
		picked = &p.Models[0]
	}
	if picked == nil {
		return config.SelectedModel{}, false
	}
	return config.SelectedModel{
		Model:           picked.ID,
		Provider:        string(p.ID),
		ReasoningEffort: picked.Reasoning.DefaultEffortLevel,
		MaxTokens:       picked.DefaultMaxTokens,
	}, true
}

// holdMessage keeps a prompt until a model is ready and asks which provider
// to use.
func (m *UI) holdMessage(content string, attachments []message.Attachment) tea.Cmd {
	m.firstRun.held = &heldMessage{content: content, attachments: attachments}
	event.OnboardingPromptHeld(m.onboardingEvent(), len(attachments) > 0)
	return m.openProviderCard()
}

// providerCard returns the first-run card when it is the active inline
// editor.
func (m *UI) providerCard() *dialog.ProviderInline {
	card, _ := m.activeInline.(*dialog.ProviderInline)
	return card
}

// openProviderCard replaces the editor with the first-run provider card. Like
// the question form, it takes over the editor area while it needs an answer,
// so no text input competes with it.
func (m *UI) openProviderCard() tea.Cmd {
	if m.providerCard() != nil {
		return nil
	}

	providers, err := config.Providers(m.com.Config())
	if err != nil || len(providers) == 0 {
		// Without a catalog the card has nothing to list, so go straight
		// to the full model list, which reports the problem itself.
		return m.openModelsDialog()
	}

	return m.showProviderCard(providerCardChoices(providers, m.com.Config().UsableProviders()))
}

// showProviderCard puts the card with the given rows in the editor area.
func (m *UI) showProviderCard(choices []dialog.ProviderChoice) tea.Cmd {
	title := "Pick a provider to start"
	if m.firstRun.held != nil {
		title = "Pick a provider to send this"
	}
	card := dialog.NewProviderInline(m.com, title, choices)
	card.OnChoose = m.onProviderChosen
	card.OnSelect = m.handleProviderChoice
	card.OnSubmitKey = m.submitProviderKey
	card.SavePath = home.Short(config.GlobalConfigData())
	card.OnCancel = func() tea.Cmd {
		event.OnboardingCardDismissed(m.onboardingEvent(), m.firstRun.held != nil)
		m.restoreHeldMessage()
		return nil
	}

	m.activeInline = card
	m.textarea.Blur()
	m.focus = uiFocusEditor
	card.SetFocused(true)
	m.updateLayoutAndSize()
	return nil
}

// closeProviderCard removes the card and gives the editor back.
func (m *UI) closeProviderCard() tea.Cmd {
	if m.providerCard() == nil {
		return nil
	}
	m.activeInline = nil
	m.updateLayoutAndSize()
	return m.textarea.Focus()
}

// providerByID looks a provider up in the catalog.
func (m *UI) providerByID(id string) (catwalk.Provider, error) {
	providers, err := config.Providers(m.com.Config())
	if err != nil {
		return catwalk.Provider{}, err
	}
	for _, p := range providers {
		if string(p.ID) == id {
			return p, nil
		}
	}
	return catwalk.Provider{}, fmt.Errorf("provider %q is not available", id)
}

// handleProviderChoice starts the sign-in flow for a card row that is not
// key-only. The card stays in the editor area while the flow's dialog is open,
// so backing out of the dialog lands back on the card.
func (m *UI) handleProviderChoice(choice dialog.ProviderChoice) tea.Cmd {
	if choice.ID == dialog.ChoiceMoreProviders {
		return m.openModelsDialog()
	}

	p, err := m.providerByID(choice.ID)
	if err != nil {
		return util.ReportError(err)
	}
	selected, ok := defaultSelection(p)
	if !ok {
		return util.ReportError(fmt.Errorf("%s has no models to choose from", cmp.Or(p.Name, choice.ID)))
	}
	return m.handleSelectModel(dialog.ActionSelectModel{
		Provider:  p,
		Model:     selected,
		ModelType: config.SelectedModelTypeLarge,
	})
}

// providerKeyResultMsg reports the outcome of checking and saving a key
// entered in the card.
type providerKeyResultMsg struct {
	provider catwalk.Provider
	model    config.SelectedModel
	// rejected means the provider did not accept the key.
	rejected bool
	// err is a failure to check or save the key, other than a rejection.
	err error
}

// submitProviderKey checks a key against the provider and, if it works,
// saves it. Both steps are I/O, so they run in a command; the card learns the
// outcome from a providerKeyResultMsg.
func (m *UI) submitProviderKey(choice dialog.ProviderChoice, apiKey string) tea.Cmd {
	p, err := m.providerByID(choice.ID)
	if err != nil {
		return func() tea.Msg { return providerKeyResultMsg{err: err} }
	}
	selected, ok := defaultSelection(p)
	if !ok {
		err := fmt.Errorf("%s has no models to choose from", cmp.Or(p.Name, choice.ID))
		return func() tea.Msg { return providerKeyResultMsg{provider: p, err: err} }
	}
	ws := m.com.Workspace
	return func() tea.Msg {
		result := providerKeyResultMsg{provider: p, model: selected}
		check := config.ProviderConfig{
			ID:      string(p.ID),
			Name:    p.Name,
			APIKey:  apiKey,
			Type:    p.Type,
			BaseURL: p.APIEndpoint,
		}
		if err := check.TestConnection(ws.Resolver()); err != nil {
			result.rejected = true
			return result
		}
		if err := ws.SetProviderAPIKey(config.ScopeGlobal, string(p.ID), apiKey); err != nil {
			result.err = fmt.Errorf("failed to save API key: %w", err)
		}
		return result
	}
}

// handleProviderKeyResult applies the outcome of a key submitted in the card.
func (m *UI) handleProviderKeyResult(msg providerKeyResultMsg) tea.Cmd {
	card := m.providerCard()
	if card == nil {
		// The user left the card while the key was being checked.
		return nil
	}
	switch {
	case msg.err != nil:
		event.OnboardingAPIKeyFailed(m.onboardingEvent(), "error")
		card.KeyResult(false)
		return util.ReportError(msg.err)
	case msg.rejected:
		event.OnboardingAPIKeyFailed(m.onboardingEvent(), "rejected")
		card.KeyResult(false)
		return nil
	}
	card.KeyResult(true)
	return m.handleSelectModel(dialog.ActionSelectModel{
		Provider:  msg.provider,
		Model:     msg.model,
		ModelType: config.SelectedModelTypeLarge,
	})
}

// restoreHeldMessage puts a held prompt back into the editor so nothing the
// user typed is lost when they back out of the provider card.
func (m *UI) restoreHeldMessage() {
	held := m.firstRun.held
	m.firstRun.held = nil
	if held == nil {
		return
	}
	m.textarea.SetValue(held.content)
	m.textarea.MoveToEnd()
	for _, a := range held.attachments {
		m.changeAttachments(func() bool { return m.attachments.Update(a) })
	}
}

// releaseHeldMessage sends the held prompt, if any, once a model is ready.
func (m *UI) releaseHeldMessage() tea.Cmd {
	held := m.firstRun.held
	m.firstRun.held = nil
	if held == nil {
		return nil
	}
	return m.sendMessage(held.content, held.attachments...)
}

// credentialSource describes where the selected model's credential comes
// from, for the notice shown on launch.
func credentialSource(pc config.ProviderConfig) string {
	switch {
	case pc.OAuthToken != nil:
		return "your " + pc.Name + " login"
	case strings.HasPrefix(pc.APIKey, "$"):
		name := strings.TrimPrefix(pc.APIKey, "$")
		name = strings.TrimSuffix(strings.TrimPrefix(name, "{"), "}")
		if name != "" {
			return name
		}
	}
	return "your " + pc.Name + " key"
}

// Copy for the launch screen.
const (
	introLine1 = "Crush can configure itself."
	introLine2 = "Ask it to add an MCP server, set up an LSP or change a permission."

	readyLine = "Ready when you are. You'll pick a provider once you hit send."
)

// welcomeView renders the top of the landing page below the path: where the
// model comes from, a line on what Crush can do, and how to set up the
// project. It replaces both the launch-time model picker and the "initialize
// project" dialog.
//
// During first run it is only the intro, and not even that while a provider
// is being asked for, so the question below has the screen to itself.
func (m *UI) welcomeView(width int) string {
	t := m.com.Styles
	text := t.Initialize.Header
	muted := t.Initialize.Content
	accent := t.Initialize.Accent

	var lines []string
	add := func(s string) { lines = append(lines, ansi.Truncate(s, width, "…")) }

	if m.isOnboarding() {
		if m.firstRun.held != nil {
			return ""
		}
		add(muted.Render(introLine1))
		add(muted.Render(introLine2))
		return lipgloss.JoinVertical(lipgloss.Left, lines...)
	}

	if model := m.selectedLargeModel(); model != nil {
		name := cmp.Or(model.CatwalkCfg.Name, model.ModelCfg.Model)
		source := "your provider"
		if pc, ok := m.com.Config().Providers.Get(model.ModelCfg.Provider); ok {
			source = credentialSource(pc)
		}
		add(accent.Render(styles.CheckIcon) + " " + text.Render("Using "+name+" through ") + accent.Render(source) + text.Render("."))
		add(muted.Render("  Switch any time with ") + text.Render("ctrl+l") + muted.Render("."))
		lines = append(lines, "")
	}

	add(muted.Render(introLine1))
	add(muted.Render(introLine2))

	if m.firstRun.needsInit {
		initFile := cmp.Or(m.com.Config().Options.InitializeAs, "AGENTS.md")
		lines = append(lines, "")
		add(muted.Render("No "+initFile+" in this project yet. ") + text.Render("/init") + muted.Render(" creates one."))
	}

	return lipgloss.JoinVertical(lipgloss.Left, lines...)
}

// firstRunPromptView renders the line anchored just above the editor while no
// provider is set up: the instruction on a fresh launch, or the message that
// is waiting for a provider. The ◇ icon is left out on purpose; it marks a
// model name or a model's response.
func (m *UI) firstRunPromptView(width int) string {
	t := m.com.Styles
	text := t.Initialize.Header
	muted := t.Initialize.Content
	accent := t.Initialize.Accent

	if held := m.firstRun.held; held != nil {
		first, _, _ := strings.Cut(held.content, "\n")
		return lipgloss.JoinVertical(lipgloss.Left,
			ansi.Truncate(accent.Render("▌")+" "+text.Render(first), width, "…"),
			ansi.Truncate(muted.Render("  held · sends once your provider is set up"), width, "…"),
		)
	}
	return ansi.Truncate(text.Render(readyLine), width, "…")
}

// anchorBottom lays out a block of the given height with top flush to the
// top (after one row of padding) and bottom flush to the bottom. When both do
// not fit, the top block is dropped so the bottom one is never the part that
// is cut.
func anchorBottom(width, height int, top, bottom string) string {
	layout := func(top string) (string, bool) {
		lines := []string{""}
		if top != "" {
			lines = append(lines, strings.Split(top, "\n")...)
		}
		var tail []string
		if bottom != "" {
			tail = strings.Split(bottom, "\n")
		}
		gap := height - len(lines) - len(tail)
		if gap < 0 {
			return "", false
		}
		lines = append(lines, make([]string, gap)...)
		lines = append(lines, tail...)
		return strings.Join(lines, "\n"), true
	}

	body, ok := layout(top)
	if !ok {
		body, _ = layout("")
	}
	return lipgloss.NewStyle().Width(width).Height(height).MaxHeight(height).Render(body)
}

// frontDialogID returns the ID of the dialog on top of the stack, or "".
func (m *UI) frontDialogID() string {
	if d := m.dialog.DialogLast(); d != nil {
		return d.ID()
	}
	return ""
}

// projectInitStateMsg reports whether the project still lacks a context
// file.
type projectInitStateMsg struct{ needs bool }

// checkProjectInitCmd asks the workspace whether the project needs a context
// file. The question is a workspace round-trip, so it runs off the Update
// loop.
func (m *UI) checkProjectInitCmd() tea.Cmd {
	return func() tea.Msg {
		needs, err := m.com.Workspace.ProjectNeedsInitialization()
		return projectInitStateMsg{needs: err == nil && needs}
	}
}

// One-time hints. Each is shown the first time the feature it explains shows
// up, and never again.
const (
	permissionsTip = `"Allow for session" stops asking for edits until you quit. ctrl+y turns off all prompts (yolo).`
	foldingTip     = "Long output is folded. tab moves to the chat, then space opens it."

	// foldedOutputLines is how many lines of tool output Crush shows before
	// folding the rest.
	foldedOutputLines = 10
)

// claimTipCmd records that a tip was shown. It writes a file, so it runs off
// the Update loop.
func (m *UI) claimTipCmd(name string) tea.Cmd {
	return func() tea.Msg {
		first, err := m.tips.Claim(name)
		if err != nil {
			slog.Warn("Could not remember that a tip was shown", "tip", name, "error", err)
		}
		if first {
			event.TipShown(name)
		}
		return nil
	}
}

// permissionsTipFor returns the hint to show on a permission prompt and the
// command that records it, or nothing once it has been shown. Only edits
// qualify: the hint explains how "Allow for session" applies to them.
func (m *UI) permissionsTipFor(toolName string) (string, tea.Cmd) {
	switch toolName {
	case agenttools.EditToolName, agenttools.MultiEditToolName, agenttools.WriteToolName:
	default:
		return "", nil
	}
	if m.tips.Seen(tips.Permissions) {
		return "", nil
	}
	return permissionsTip, m.claimTipCmd(tips.Permissions)
}

// foldingTipFor returns a command that shows the folding hint when a tool
// result is long enough to be folded and the hint was not shown before.
func (m *UI) foldingTipFor(tr message.ToolResult) tea.Cmd {
	if tr.IsError || tr.Data != "" || m.tips.Seen(tips.Folding) {
		return nil
	}
	if strings.Count(tr.Content, "\n")+1 <= foldedOutputLines+1 {
		return nil
	}
	return tea.Sequence(
		m.claimTipCmd(tips.Folding),
		func() tea.Msg {
			return util.InfoMsg{Type: util.InfoTypeInfo, Msg: foldingTip, TTL: 12 * time.Second}
		},
	)
}

// firstRunDialogIDs are the dialogs that make up the first-run flow. They are
// drawn unframed, at the bottom of the area they are given.
var firstRunDialogIDs = map[string]bool{
	dialog.APIKeyInputID: true,
	dialog.AuthMethodID:  true,
	dialog.OAuthID:       true,
	dialog.ModelsID:      true,
}

// firstRunDialogArea is where a first-run step draws: the column and bottom
// edge the provider card it came from used, so moving on to a sign-in or the
// full model list keeps the same left edge instead of jumping to the screen's.
func (m *UI) firstRunDialogArea() uv.Rectangle {
	main, editor := m.layout.main, m.layout.editor
	return uv.Rect(
		editor.Min.X+dialog.ProviderInlineIndent,
		main.Min.Y,
		max(1, main.Max.X-editor.Min.X-dialog.ProviderInlineIndent),
		max(1, editor.Max.Y-main.Min.Y),
	)
}

// firstRunDialogFront reports whether a first-run dialog is on top. First run
// shows one prompt at a time, so while a step is open the landing page, the
// provider card it came from and the status line are all hidden. The dialogs
// are unframed and sit at the bottom of the screen, where anything left
// showing beside them would read as part of the step. Closing the dialog
// brings the card back.
func (m *UI) firstRunDialogFront() bool {
	return m.isOnboarding() && firstRunDialogIDs[m.frontDialogID()]
}
