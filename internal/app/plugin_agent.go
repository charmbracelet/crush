package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/redact"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/x/ansi"
	xstrings "github.com/charmbracelet/x/exp/strings"
)

var (
	errNoAgent   = errors.New("there is no agent yet: set up a model first")
	errNoSession = errors.New("no session is open")
	errClosing   = errors.New("Crush is about to exit") //nolint:staticcheck // Starts with a name.
	errHeldUp    = errors.New("the agent waits for this handler to end, so the handler can't wait for the agent")
)

// agentStartTimeout bounds how long a plugin waits for the agent on startup.
const agentStartTimeout = 30 * time.Second

// maxWaitingPrompts is how many prompts may wait in a session for a plugin to
// add one. One that sends a prompt for each prompt would otherwise fill the
// memory before the agent has answered the first.
const maxWaitingPrompts = 20

// pluginPrompts are the prompts that plugins sent, until they are answered.
// crush run waits for them.
type pluginPrompts struct {
	pending atomic.Int64
	failed  atomic.Pointer[error] // the first failure
}

func (p *pluginPrompts) run(prompt func() error) {
	p.pending.Add(1)
	go func() {
		defer p.pending.Add(-1)
		if err := prompt(); err != nil {
			p.failed.CompareAndSwap(nil, &err)
		}
	}()
}

// wait waits for all of them, those sent meanwhile too, and returns the first
// failure.
func (p *pluginPrompts) wait(ctx context.Context) error {
	for p.pending.Load() > 0 {
		if err := pause(ctx); err != nil {
			return err
		}
	}
	if err := p.failed.Load(); err != nil {
		return *err
	}
	return nil
}

// pause waits before the next look at something that nobody announces.
func pause(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(20 * time.Millisecond):
		return nil
	}
}

// agent returns the agent. Plugins start before it does, so with a model set
// up it is worth waiting for.
func (h pluginHost) agent(ctx context.Context) (agent.Coordinator, error) {
	ctx, cancel := context.WithTimeout(ctx, agentStartTimeout)
	defer cancel()
	for {
		if coord := h.app.Agent(); coord != nil {
			return coord, nil
		}
		if !h.app.Config().HasUsableSelection() {
			return nil, errNoAgent
		}
		if err := pause(ctx); err != nil {
			return nil, errors.New("the agent did not start")
		}
	}
}

// tellUI has the UI follow what the host did. Without one there is nothing
// to follow.
func (h pluginHost) tellUI(ctx context.Context, request any) error {
	_, err := h.app.Plugins.AskUI(ctx, request)
	if errors.Is(err, lua.ErrNoUI) {
		return nil
	}
	return err
}

// sendPrompt runs a prompt in the background. It has its place behind those
// sent before, and the session counts as busy, once this returns.
func (h pluginHost) sendPrompt(ctx context.Context, request lua.SendPrompt) error {
	if h.app.closing.Load() {
		return errClosing
	}
	coord, err := h.agent(ctx)
	if err != nil {
		return err
	}
	var files []message.Attachment
	for _, path := range request.Files {
		file, err := message.ReadAttachment(h.app.config.WorkingDir(), path)
		if err != nil {
			return err
		}
		files = append(files, file)
	}
	if strings.TrimSpace(request.Text) == "" && !message.ContainsTextAttachment(files) {
		return agent.ErrEmptyPrompt
	}
	if request.Session == "" {
		request.Session, err = h.startSession(ctx)
	} else {
		_, err = h.findOwn(ctx, request.Session)
	}
	if err != nil {
		return err
	}
	if agent.WaitingPrompts(coord, request.Session) >= maxWaitingPrompts {
		return lua.Refusal(fmt.Sprintf("%d prompts are waiting in this session already", maxWaitingPrompts))
	}
	if h.app.headless.Load() {
		// Nobody is there to ask, as for the run's own prompt.
		h.app.Permissions.AutoApproveSession(request.Session)
	}

	// Plugins pass on what commands print.
	hiding := redact.WithEnabled(ctx, h.app.config.Config().Options.SecretsRedacted())
	request.Text = redact.Hide(hiding, request.Text)

	accept := coord.BeginAccepted(request.Session)
	runCtx := agent.WithSender(h.app.globalCtx, h.app.Plugins, request.Plugin)
	h.app.pluginPrompts.run(func() error {
		defer accept.Close()
		_, err := coord.RunAccepted(runCtx, accept, request.Session, request.Text, files...)
		return h.reportPrompt(request.Plugin, err)
	})
	return h.tellUI(ctx, request)
}

// startSession returns the session for a prompt that names none, when the
// user has none open.
func (h pluginHost) startSession(ctx context.Context) (string, error) {
	h.app.pluginSession.Lock()
	defer h.app.pluginSession.Unlock()
	for h.app.headless.Load() && h.app.Plugins.Session() == "" {
		// crush run is about to open one.
		if err := pause(ctx); err != nil {
			return "", err
		}
	}
	if id := h.app.Plugins.Session(); id != "" {
		return id, nil
	}
	sess, err := h.newSession(ctx, "")
	if err != nil {
		return "", err
	}
	// Without a UI nobody goes there, but the next prompt does.
	h.app.SetCurrentSession(sess.ID)
	return sess.ID, nil
}

// reportPrompt shows the user why a prompt of a plugin failed, and returns
// that for crush run, which has no other place for it.
func (h pluginHost) reportPrompt(plugin string, err error) error {
	notice := lua.Notify{Plugin: plugin, Level: lua.LevelError}
	denied, isDenied := errors.AsType[*agent.PromptDeniedError](err)
	switch {
	case err == nil, errors.Is(err, context.Canceled), isDenied && denied.Reason == "":
		return nil
	case isDenied:
		notice.Level = lua.LevelInfo
	}
	notice.Text = err.Error()
	_ = h.tellUI(h.app.globalCtx, notice)
	return err
}

func (h pluginHost) stopAgent(ctx context.Context, request lua.StopAgent) error {
	if coord := h.app.Agent(); coord != nil {
		agent.CancelFor(ctx, coord, request.Session)
	}
	return nil
}

func (h pluginHost) agentBusy(ctx context.Context, sessionID string) bool {
	coord := h.app.Agent()
	return coord != nil && agent.BusyFor(ctx, coord, sessionID)
}

func (h pluginHost) awaitAgent(ctx context.Context, sessionID string) error {
	for h.agentBusy(ctx, sessionID) {
		if h.holdsUp(ctx, sessionID) {
			return errHeldUp
		}
		if err := pause(ctx); err != nil {
			return err
		}
	}
	return nil
}

// holdsUp reports whether the agent's work in a session waits for the plugin
// that was called with ctx, in a tool call of its own or of a subagent.
func (h pluginHost) holdsUp(ctx context.Context, sessionID string) bool {
	own := tools.GetSessionFromContext(ctx)
	if own == "" || sessionID == "" {
		return false
	}
	root, _ := h.app.SessionRoots.Resolve(ctx, h.app.Sessions, own)
	return sessionID == own || sessionID == root
}

func (h pluginHost) compactSession(ctx context.Context, request lua.CompactSession) error {
	coord, err := h.agent(ctx)
	if err != nil {
		return err
	}
	if request.Session == "" {
		return errNoSession
	}
	return coord.Summarize(ctx, request.Session, request.Instructions)
}

func (h pluginHost) currentModel(ctx context.Context, request lua.CurrentModel) (lua.Model, error) {
	coord, err := h.agent(ctx)
	if err != nil {
		return lua.Model{}, err
	}
	model, err := coord.SessionModel(ctx, request.Session)
	if err != nil {
		return lua.Model{}, err
	}
	return lua.Model{
		Provider:      model.ModelCfg.Provider,
		ID:            model.ModelCfg.Model,
		Name:          model.CatwalkCfg.Name,
		Effort:        model.Effort(),
		ContextWindow: model.CatwalkCfg.ContextWindow,
	}, nil
}

// useModel runs a session on another model or, before there is one, all that
// start from now on. The config on disk is the user's and stays as it is.
func (h pluginHost) useModel(ctx context.Context, request lua.UseModel) error {
	coord, err := h.agent(ctx)
	if err != nil {
		return err
	}
	model, err := pickModel(h.app.Config(), request.Name, request.Effort)
	if err != nil {
		return err
	}
	if request.Session == "" {
		h.app.config.OverridePreferredModel(config.SelectedModelTypeLarge, model)
		err = coord.UpdateModels(ctx)
	} else if _, err = h.find(ctx, request.Session); err == nil {
		err = coord.SetSessionModel(ctx, request.Session, model)
	}
	if err != nil {
		return err
	}
	return h.tellUI(ctx, request)
}

// pickModel finds a model by "provider/model" or, if only one provider has
// it, by its ID.
func pickModel(cfg *config.Config, name, effort string) (config.SelectedModel, error) {
	providerID, modelID := parseModelStr(cfg.Providers.Copy(), name)
	var matches []config.SelectedModel
	var providers []string
	for _, provider := range cfg.EnabledProviders() {
		for _, model := range provider.UsableModels() {
			if !filter(modelID, providerID, model.ID, provider.ID) {
				continue
			}
			providers = append(providers, provider.ID)
			matches = append(matches, config.SelectedModel{
				Provider:        provider.ID,
				Model:           model.ID,
				ReasoningEffort: model.Reasoning.DefaultEffortLevel,
				MaxTokens:       model.DefaultMaxTokens,
			})
		}
	}
	switch len(matches) {
	case 0:
		return config.SelectedModel{}, fmt.Errorf("there is no model %q; crush models lists them", name)
	case 1:
	default:
		return config.SelectedModel{}, fmt.Errorf("model %q is there from %s; say which, such as %q",
			name, xstrings.EnglishJoin(providers, true), providers[0]+"/"+modelID)
	}
	picked := matches[0]
	if effort != "" {
		if err := cfg.ValidateReasoningEffort(picked.Provider, picked.Model, effort); err != nil {
			return config.SelectedModel{}, err
		}
		picked.ReasoningEffort = effort
	}
	return picked, nil
}

// setMode switches modes as the user does. Planning is for another agent, so
// going there or back has to wait for the one that works.
func (h pluginHost) setMode(ctx context.Context, request lua.SetMode) error {
	coord, err := h.agent(ctx)
	if err != nil {
		return err
	}
	main := config.AgentCoder
	if request.Mode == "plan" {
		main = config.AgentPlan
	}
	switches := coord.MainAgent() != main
	if switches && coord.IsBusy() {
		return errors.New("the agent is busy; it has to be done before it can start or stop planning")
	}
	switch request.Mode {
	case "code":
		h.app.Permissions.SetPermissionMode(permission.PermissionModeNormal)
	case "auto":
		h.app.Permissions.SetPermissionMode(permission.PermissionModeAuto)
	case "yolo":
		h.app.Permissions.SetPermissionMode(permission.PermissionModeYolo)
	case "sysadmin":
		h.app.Permissions.SetPermissionMode(permission.PermissionModeSysadmin)
	}
	if switches {
		if err := coord.SetMainAgent(main); err != nil {
			return err
		}
		if err := coord.UpdateModels(ctx); err != nil {
			return err
		}
	}
	return h.tellUI(ctx, request)
}

// tellPluginsMode has the plugins hear when the user switches between the
// permission modes. The agent says when it starts or stops planning.
func (app *App) tellPluginsMode(ctx context.Context) {
	if app.Plugins == nil {
		return
	}
	changes := app.Permissions.SubscribeModeChanges(ctx)
	app.serviceEventsWG.Go(func() {
		for range changes {
			agent.PostMode(app.Plugins, app.Agent(), app.Permissions)
		}
	})
}

// find returns a session by its ID.
func (h pluginHost) find(ctx context.Context, id string) (session.Session, error) {
	if id == "" {
		return session.Session{}, errNoSession
	}
	sess, err := h.app.Sessions.Get(ctx, id)
	if errors.Is(err, session.ErrNotFound) {
		err = fmt.Errorf("there is no session %s", id)
	}
	return sess, err
}

// findOwn is find for what only works with a session of the user's own.
func (h pluginHost) findOwn(ctx context.Context, id string) (session.Session, error) {
	sess, err := h.find(ctx, id)
	if err == nil && sess.ParentSessionID != "" {
		err = fmt.Errorf("session %s belongs to a subagent", id)
	}
	return sess, err
}

func (h pluginHost) session(ctx context.Context, id string) (*lua.Session, error) {
	if id == "" {
		return nil, nil
	}
	sess, err := h.find(ctx, id)
	if err != nil {
		return nil, err
	}
	return h.describe(ctx, sess), nil
}

func (h pluginHost) describe(ctx context.Context, sess session.Session) *lua.Session {
	described := &lua.Session{
		ID:       sess.ID,
		Title:    sess.Title,
		Created:  sess.CreatedAt,
		Updated:  sess.UpdatedAt,
		Messages: sess.MessageCount,
		Cost:     sess.Cost,
		Input:    sess.PromptTokens,
		Output:   sess.CompletionTokens,
	}
	if coord := h.app.Agent(); coord != nil {
		if window := agent.ContextWindow(ctx, coord, sess.ID); window > 0 {
			described.Context = new(float64(sess.PromptTokens+sess.CompletionTokens) / float64(window))
		}
	}
	return described
}

func (h pluginHost) listSessions(ctx context.Context) ([]lua.Session, error) {
	sessions, err := h.app.Sessions.List(ctx)
	if err != nil {
		return nil, err
	}
	described := make([]lua.Session, len(sessions))
	for i, sess := range sessions {
		described[i] = *h.describe(ctx, sess)
	}
	return described, nil
}

func (h pluginHost) listMessages(ctx context.Context, sessionID string) ([]lua.Message, error) {
	if _, err := h.find(ctx, sessionID); err != nil {
		return nil, err
	}
	// What streams in right now may not be stored yet.
	if err := h.app.Messages.FlushAll(ctx); err != nil {
		return nil, err
	}
	msgs, err := h.app.Messages.List(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	described := make([]lua.Message, len(msgs))
	for i, msg := range msgs {
		described[i] = describeMessage(msg)
	}
	return described, nil
}

func describeMessage(msg message.Message) lua.Message {
	described := lua.Message{
		ID:       msg.ID,
		Role:     string(msg.Role),
		Thinking: msg.ReasoningContent().Thinking,
		Created:  msg.CreatedAt,
		Provider: msg.Provider,
		Model:    msg.Model,
		Summary:  msg.IsSummaryMessage,
	}
	// The user's side has more than prompts: their own shell commands, and
	// what subagents report.
	texts := []string{msg.Content().Text}
	for _, command := range msg.ShellCommands() {
		texts = append(texts, "$ "+command.Command+"\n"+ansi.Strip(command.Output))
	}
	for _, report := range msg.SubAgentReports() {
		texts = append(texts, report.PromptText())
	}
	described.Text = strings.TrimPrefix(strings.Join(texts, "\n\n"), "\n\n")
	for _, call := range msg.ToolCalls() {
		described.ToolCalls = append(described.ToolCalls, lua.MessageCall{ID: call.ID, Name: call.Name, Input: lua.ToolInput(call.Input)})
	}
	for _, result := range msg.ToolResults() {
		var recorded struct {
			Data json.RawMessage `json:"data"`
		}
		_ = json.Unmarshal([]byte(result.Metadata), &recorded)
		described.ToolResults = append(described.ToolResults, lua.MessageResult{
			ID:    result.ToolCallID,
			Name:  result.Name,
			Text:  result.Content,
			Error: result.IsError,
			Data:  recorded.Data,
		})
	}
	if card, ok := msg.Card(); ok {
		plugin, kind, _ := strings.Cut(card.Kind, "/")
		described.Card = &lua.MessageCard{Plugin: plugin, Kind: kind, Data: card.Data}
	}
	return described
}

func (h pluginHost) newSession(ctx context.Context, title string) (*lua.Session, error) {
	sess, err := h.app.CreateSession(ctx, cmp.Or(strings.TrimSpace(title), agent.DefaultSessionName))
	if err != nil {
		return nil, err
	}
	if err := h.openSession(ctx, lua.OpenSession{ID: sess.ID}); err != nil && !errors.Is(err, lua.ErrNoUI) {
		_ = h.app.Sessions.Delete(context.WithoutCancel(ctx), sess.ID)
		return nil, err
	}
	return h.describe(ctx, sess), nil
}

func (h pluginHost) openSession(ctx context.Context, request lua.OpenSession) error {
	sess, err := h.findOwn(ctx, request.ID)
	if err != nil {
		return err
	}
	if _, err := h.app.Plugins.AskUI(ctx, request); err != nil {
		return err
	}
	// The UI says so too, but maybe later than the plugin asks.
	h.app.ReportCurrentSession(sess.ID)
	return nil
}

func (h pluginHost) renameSession(ctx context.Context, request lua.RenameSession) error {
	if _, err := h.find(ctx, request.ID); err != nil {
		return err
	}
	_, err := h.app.Sessions.Rename(ctx, request.ID, request.Title)
	return err
}

func (h pluginHost) deleteSession(ctx context.Context, id string) error {
	if _, err := h.find(ctx, id); err != nil {
		return err
	}
	if h.holdsUp(ctx, id) {
		return errHeldUp
	}
	return h.app.DeleteSession(ctx, id)
}

func (h pluginHost) forkSession(ctx context.Context, request lua.ForkSession) (*lua.Session, error) {
	if _, err := h.find(ctx, request.ID); err != nil {
		return nil, err
	}
	sess, err := h.app.ForkSession(ctx, request.ID, request.Before)
	if err != nil {
		return nil, err
	}
	return h.describe(ctx, sess), nil
}
