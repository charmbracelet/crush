package acp

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/proto"
	sess "github.com/charmbracelet/crush/internal/session"
)

const (
	configModel     = "model"
	configReasoning = "reasoning_effort"

	// listPageSize is how many sessions one session/list page holds.
	listPageSize = 50
)

// session is an ACP session: a Crush session and what its client has been
// told about it.
type session struct {
	id string
	a  *agent
	w  *workspace

	// setup serializes telling Crush what the client set for the session.
	// It is taken before mu.
	setup sync.Mutex

	// mu guards the fields below, and keeps the updates they lead to in
	// order. No other lock is taken while it is held, except the SDK's
	// write lock when an update is sent.
	mu       sync.Mutex
	texts    map[string]int // bytes of each message's text sent
	thoughts map[string]int // bytes of each message's reasoning sent
	calls    map[string]*toolCall
	// terminals holds the client terminals of calls not in calls yet.
	terminals map[string]string
	title     string
	plan      []sess.Todo
	mode      proto.WorkspacePermissionMode
	// denied holds the requests the user rejected for the whole session.
	denied map[string]bool
	// mcp holds the MCP servers the client added for the session.
	mcp map[string]config.MCPConfig
	// turns counts the session's prompt turns waiting on their run.
	turns int
	// context is what the client set for the session beyond its working
	// directory and Crush's own instructions.
	context config.SessionContext
	// hosted reports that the client hosts some of the session's tools.
	hosted bool
	// commands are the slash commands the client was last told of.
	commands []acp.AvailableCommand
	// cancels counts the client's cancels of the session's prompt turns.
	cancels int
	// known reports that the client knows of the session. It learns of a
	// new one from the session/new response, and its updates are held
	// until then.
	known bool
	held  []acp.SessionUpdate
	// options are the config options the client was last told of; window
	// is the context window of the session's model, and used and cost
	// what the session spent of it. usage is what the client last heard.
	options []acp.SessionConfigOption
	window  int64
	used    int64
	cost    float64
	usage   acp.UsageUpdate
	// compacts and notices report that the client shows compactions and
	// notices. compactions holds the bytes of each compaction's summary
	// sent, by its message ID, or that it ended.
	compacts, notices bool
	compactions       map[string]int
	// subagent holds the tool calls subagents made for the session.
	subagent map[string]bool
}

func (a *agent) lookup(id string) *session {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sessions[id]
}

// session finds the session a request names. Naming it shows the client
// knows of it, even before the response telling of it was written.
func (a *agent) session(id acp.SessionId) (*session, error) {
	if s := a.lookup(string(id)); s != nil {
		s.announce()
		return s, nil
	}
	return nil, unknownSession(id)
}

// unknownSession answers a request naming a session that does not exist or
// is not open on the connection.
func unknownSession(id acp.SessionId) error {
	return acp.NewRequestError(-32002, "Resource not found", map[string]string{"sessionId": string(id)})
}

// open registers the session, replacing what the client knew of it. The
// client knows of a session it loads, but not yet of a new one.
func (a *agent) open(w *workspace, cs sess.Session, known bool) *session {
	mode := proto.PermissionModeToProto(w.p.PermissionMode())
	a.mu.Lock()
	s := a.sessions[cs.ID]
	if s == nil {
		// Set up before the events can find it.
		s = &session{id: cs.ID, a: a, w: w, denied: make(map[string]bool)}
		if sc := a.caps.Session; sc != nil {
			s.compacts, s.notices = sc.Compaction != nil, sc.Notices != nil
		}
		s.reset(cs, mode, known)
		a.sessions[cs.ID] = s
		early := w.early
		w.early = nil
		a.mu.Unlock()
		for _, u := range early {
			s.notice(u)
		}
		return s
	}
	a.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reset(cs, mode, known)
	return s
}

// reset starts what the client knows of the session over. The caller
// holds s.mu, or nothing else can reach s yet.
func (s *session) reset(cs sess.Session, mode proto.WorkspacePermissionMode, known bool) {
	s.texts = make(map[string]int)
	s.thoughts = make(map[string]int)
	s.calls = make(map[string]*toolCall)
	s.terminals = make(map[string]string)
	s.compactions = make(map[string]int)
	s.subagent = make(map[string]bool)
	s.commands = nil
	s.title = cs.Title
	s.plan = slices.Clone(cs.Todos)
	s.mode = mode
	s.known = known
	s.held = nil
	s.used = cs.PromptTokens + cs.CompletionTokens
	s.cost = cs.Cost
	s.usage = acp.UsageUpdate{}
}

// forget drops a session the client closed, or never learned of as its
// session/new failed, stopping the MCP servers no other session uses.
func (a *agent) forget(s *session) {
	a.mu.Lock()
	if a.sessions[s.id] == s {
		delete(a.sessions, s.id)
	}
	a.mu.Unlock()
	a.startMCP(s, nil)
	if err := a.setContext(a.ctx, s, config.SessionContext{}); err != nil {
		slog.Warn("Failed to clear the context of a session", "session", s.id, "error", err)
	}
	if err := a.setHost(a.ctx, s, false); err != nil {
		slog.Warn("Failed to stop hosting the tools of a session", "session", s.id, "error", err)
	}
}

// setHost makes the client the host of the session's tools for what it
// offered to do, or stops it being one.
func (a *agent) setHost(ctx context.Context, s *session, on bool) error {
	s.setup.Lock()
	defer s.setup.Unlock()
	var h *host
	if on {
		h = a.newHost(s)
	}
	s.mu.Lock()
	had := s.hosted
	s.hosted = h != nil
	s.mu.Unlock()
	if !had && h == nil {
		return nil
	}
	return s.w.p.SetSessionHost(ctx, s.id, h)
}

// sessionContext checks what the client asked a session to have beyond
// its working directory and Crush's own instructions.
func sessionContext(dirs []string, prompt *acp.SystemPrompt) (config.SessionContext, error) {
	var sc config.SessionContext
	for _, dir := range dirs {
		if !filepath.IsAbs(dir) {
			return sc, acp.NewInvalidParams(map[string]string{"error": fmt.Sprintf("additional directories must be absolute paths, got %q", dir)})
		}
		sc.Roots = append(sc.Roots, filepath.Clean(dir))
	}
	if prompt == nil {
		return sc, nil
	}
	switch prompt.Mode {
	case acp.SystemPromptModeAppend:
	case acp.SystemPromptModeOverride:
		sc.ReplaceSystemPrompt = true
	default:
		return sc, acp.NewInvalidParams(map[string]string{"error": fmt.Sprintf("unsupported system prompt mode %q", prompt.Mode)})
	}
	if len(prompt.Content) == 0 {
		return sc, acp.NewInvalidParams(map[string]string{"error": "the system prompt has no content"})
	}
	var text []string
	for _, block := range prompt.Content {
		if block.Text == nil {
			return sc, acp.NewInvalidParams(map[string]string{"error": "the system prompt can only hold text"})
		}
		text = append(text, block.Text.Text)
	}
	sc.SystemPrompt = strings.Join(text, "\n\n")
	return sc, nil
}

// setContext gives the session what the client asked it to have beyond
// its working directory and Crush's own instructions.
func (a *agent) setContext(ctx context.Context, s *session, sc config.SessionContext) error {
	s.setup.Lock()
	defer s.setup.Unlock()
	s.mu.Lock()
	had := s.context
	s.context = sc
	s.mu.Unlock()
	if !had.Empty() || !sc.Empty() {
		return s.w.p.SetSessionContext(ctx, s.id, sc)
	}
	return nil
}

// restoreSetup tells Crush again what the client set for the sessions open
// on w, which it may have lost.
func (a *agent) restoreSetup(w *workspace) {
	ctx, cancel := context.WithTimeout(a.ctx, restoreTimeout)
	defer cancel()
	for _, s := range a.sessionsOf(w) {
		if err := a.restoreSession(ctx, s); err != nil {
			slog.Warn("Failed to set up a session again after reconnecting", "session", s.id, "error", err)
		}
	}
}

func (a *agent) restoreSession(ctx context.Context, s *session) error {
	s.setup.Lock()
	defer s.setup.Unlock()
	if a.lookup(s.id) != s {
		// Closed meanwhile.
		return nil
	}
	s.mu.Lock()
	servers, sc, hosted := s.mcp, s.context, s.hosted
	s.mu.Unlock()
	var errs []error
	if len(servers) > 0 {
		errs = append(errs, s.w.p.SetSessionMCP(ctx, s.id, servers))
	}
	if !sc.Empty() {
		errs = append(errs, s.w.p.SetSessionContext(ctx, s.id, sc))
	}
	if hosted {
		errs = append(errs, s.w.p.SetSessionHost(ctx, s.id, a.newHost(s)))
	}
	return errors.Join(errs...)
}

// CloseSession frees a session the client closed: the turns it started are
// cancelled, but not those of other front ends on the session, and requests naming it are refused as for an
// unknown session. Crush keeps the session, so the client can load it
// again. Closing a session that is not open succeeds, as the spec asks.
func (a *agent) CloseSession(ctx context.Context, p acp.CloseSessionRequest) (_ acp.CloseSessionResponse, err error) {
	defer recoverTo(&err)
	if err := a.initialized(); err != nil {
		return acp.CloseSessionResponse{}, err
	}
	s := a.lookup(string(p.SessionId))
	if s == nil {
		return acp.CloseSessionResponse{}, nil
	}
	// The cancel finds the session open, then the run's end finds it gone, so
	// the prompt answers cancelled without updates for the closed session.
	s.mu.Lock()
	s.cancels++
	s.mu.Unlock()
	err = s.w.p.CancelOwnRuns(a.ctx, s.id)
	a.forget(s)
	return acp.CloseSessionResponse{}, err
}

func (a *agent) NewSession(ctx context.Context, p acp.NewSessionRequest) (_ acp.NewSessionResponse, err error) {
	defer recoverTo(&err)
	if err := a.initialized(); err != nil {
		return acp.NewSessionResponse{}, err
	}
	sc, err := sessionContext(p.AdditionalDirectories, p.SystemPrompt)
	if err != nil {
		return acp.NewSessionResponse{}, err
	}
	w, err := a.workspace(p.Cwd)
	if err != nil {
		return acp.NewSessionResponse{}, err
	}
	if err := a.ready(ctx, w); err != nil {
		return acp.NewSessionResponse{}, err
	}
	cs, err := w.p.CreateSession(ctx, "New Session")
	if err != nil {
		return acp.NewSessionResponse{}, err
	}
	s := a.open(w, cs, false)
	a.startMCP(s, p.McpServers)
	if err := a.setContext(ctx, s, sc); err != nil {
		a.forget(s)
		return acp.NewSessionResponse{}, err
	}
	if err := a.setHost(ctx, s, true); err != nil {
		a.forget(s)
		return acp.NewSessionResponse{}, err
	}
	options, err := a.configOptions(ctx, s)
	if err != nil {
		a.forget(s)
		return acp.NewSessionResponse{}, err
	}
	a.out.afterResponse(s.id, func() {
		a.goSafe("announce", func() {
			s.announce()
			a.sendCommands(s)
			a.mcpSignIns(w)
		})
	})
	return acp.NewSessionResponse{
		SessionId:     acp.SessionId(s.id),
		Modes:         s.modes(),
		ConfigOptions: options,
	}, nil
}

// LoadSession replays the session's history to the client before
// answering, as the spec asks.
func (a *agent) LoadSession(ctx context.Context, p acp.LoadSessionRequest) (_ acp.LoadSessionResponse, err error) {
	defer recoverTo(&err)
	if err := a.initialized(); err != nil {
		return acp.LoadSessionResponse{}, err
	}
	sc, err := sessionContext(p.AdditionalDirectories, p.SystemPrompt)
	if err != nil {
		return acp.LoadSessionResponse{}, err
	}
	modes, options, err := a.restore(ctx, p.Cwd, p.SessionId, p.McpServers, sc, true)
	return acp.LoadSessionResponse{Modes: modes, ConfigOptions: options}, err
}

// ResumeSession opens a stored session again, as session/load does, but
// without replaying it: the client still shows it.
func (a *agent) ResumeSession(ctx context.Context, p acp.ResumeSessionRequest) (_ acp.ResumeSessionResponse, err error) {
	defer recoverTo(&err)
	if err := a.initialized(); err != nil {
		return acp.ResumeSessionResponse{}, err
	}
	sc, err := sessionContext(p.AdditionalDirectories, p.SystemPrompt)
	if err != nil {
		return acp.ResumeSessionResponse{}, err
	}
	modes, options, err := a.restore(ctx, p.Cwd, p.SessionId, p.McpServers, sc, false)
	return acp.ResumeSessionResponse{Modes: modes, ConfigOptions: options}, err
}

// restore opens a stored session of the project in cwd, replaying what it
// holds when replay is set.
func (a *agent) restore(ctx context.Context, cwd string, id acp.SessionId, servers []acp.McpServer, sc config.SessionContext, replay bool) (*acp.SessionModeState, []acp.SessionConfigOption, error) {
	w, err := a.workspace(cwd)
	if err != nil {
		return nil, nil, err
	}
	if err := a.ready(ctx, w); err != nil {
		return nil, nil, err
	}
	cs, err := w.p.GetSession(ctx, string(id))
	if errors.Is(err, errNoSession) {
		return nil, nil, unknownSession(id)
	}
	if err != nil {
		return nil, nil, err
	}
	if cs.ParentSessionID != "" {
		// A subagent's session belongs to its parent's.
		return nil, nil, acp.NewInvalidParams(map[string]string{"error": fmt.Sprintf("session %q is part of another session", id)})
	}
	msgs, err := w.p.ListMessages(ctx, cs.ID)
	if err != nil {
		return nil, nil, err
	}
	s := a.open(w, cs, true)
	a.startMCP(s, servers)
	if err := a.setContext(ctx, s, sc); err != nil {
		return nil, nil, err
	}
	if err := a.setHost(ctx, s, true); err != nil {
		return nil, nil, err
	}

	s.mu.Lock()
	if replay {
		for _, m := range msgs {
			s.messageLocked(m, true)
		}
		if len(s.plan) > 0 {
			s.sendLocked(planUpdate(s.plan))
		}
	} else {
		// The client shows the session as it was; what it is told from
		// now on builds on the messages it already has.
		for _, m := range msgs {
			s.recordLocked(m)
		}
	}
	s.mu.Unlock()
	a.sendCommands(s)
	a.goSafe("mcp sign-ins", func() { a.mcpSignIns(w) })

	options, err := a.configOptions(ctx, s)
	if err != nil {
		return nil, nil, err
	}
	return s.modes(), options, nil
}

// DeleteSession deletes a stored session, closing it first when it is
// open. Deleting a session that does not exist succeeds, as the spec asks.
func (a *agent) DeleteSession(ctx context.Context, p acp.DeleteSessionRequest) (_ acp.DeleteSessionResponse, err error) {
	defer recoverTo(&err)
	if err := a.initialized(); err != nil {
		return acp.DeleteSessionResponse{}, err
	}
	w, err := a.owningWorkspace(ctx, p.SessionId)
	if err != nil || w == nil {
		return acp.DeleteSessionResponse{}, err
	}
	if _, err := a.CloseSession(ctx, acp.CloseSessionRequest{SessionId: p.SessionId}); err != nil {
		return acp.DeleteSessionResponse{}, err
	}
	return acp.DeleteSessionResponse{}, w.p.DeleteSession(ctx, string(p.SessionId))
}

// owningWorkspace finds the open project that stores a session: the one it
// is open on, or else the first that has it, the directory Crush started
// in included. It finds none for a session that does not exist.
func (a *agent) owningWorkspace(ctx context.Context, id acp.SessionId) (*workspace, error) {
	if s := a.lookup(string(id)); s != nil {
		return s.w, nil
	}
	if _, err := a.workspace(a.opts.Config.WorkingDir()); err != nil {
		return nil, err
	}
	a.mu.Lock()
	var candidates []*workspace
	for _, w := range a.workspaces {
		if !slices.Contains(candidates, w) {
			candidates = append(candidates, w)
		}
	}
	a.mu.Unlock()
	for _, w := range candidates {
		_, err := w.p.GetSession(ctx, string(id))
		if err == nil {
			return w, nil
		}
		if !errors.Is(err, errNoSession) {
			return nil, err
		}
	}
	return nil, nil
}

func (a *agent) ListSessions(ctx context.Context, p acp.ListSessionsRequest) (_ acp.ListSessionsResponse, err error) {
	defer recoverTo(&err)
	if err := a.initialized(); err != nil {
		return acp.ListSessionsResponse{}, err
	}
	cwd := a.opts.Config.WorkingDir()
	if p.Cwd != nil {
		cwd = *p.Cwd
	}
	var after *sess.Session
	if p.Cursor != nil {
		last, err := decodeCursor(*p.Cursor)
		if err != nil {
			return acp.ListSessionsResponse{}, acp.NewInvalidParams(map[string]string{"error": "invalid cursor"})
		}
		after = &last
	}
	w, err := a.workspace(cwd)
	if err != nil {
		return acp.ListSessionsResponse{}, err
	}
	all, err := w.p.ListSessions(ctx)
	if err != nil {
		return acp.ListSessionsResponse{}, err
	}
	slices.SortFunc(all, newestFirst)
	start := 0
	if after != nil {
		i, found := slices.BinarySearchFunc(all, *after, newestFirst)
		if found {
			i++
		}
		start = i
	}
	end := min(start+listPageSize, len(all))
	resp := acp.ListSessionsResponse{Sessions: make([]acp.SessionInfo, 0, end-start)}
	for _, cs := range all[start:end] {
		var roots []string
		if open := a.lookup(cs.ID); open != nil {
			open.mu.Lock()
			roots = open.context.Roots
			open.mu.Unlock()
		}
		resp.Sessions = append(resp.Sessions, acp.SessionInfo{
			AdditionalDirectories: roots,
			SessionId:             acp.SessionId(cs.ID),
			Cwd:                   w.p.Path(),
			Title:                 new(cs.Title),
			UpdatedAt:             new(timestamp(cs.UpdatedAt)),
		})
	}
	if end < len(all) {
		resp.NextCursor = new(encodeCursor(all[end-1]))
	}
	return resp, nil
}

func timestamp(unix int64) string {
	return time.Unix(unix, 0).UTC().Format(time.RFC3339)
}

// newestFirst orders sessions by most recent update first, and sessions
// updated in the same second by ID.
func newestFirst(x, y sess.Session) int {
	return cmp.Or(cmp.Compare(y.UpdatedAt, x.UpdatedAt), strings.Compare(x.ID, y.ID))
}

// A cursor names the last session of a page by what places it in the
// list, so sessions added, updated or deleted before the next page is
// asked for don't make it repeat or skip others.
func encodeCursor(s sess.Session) string {
	return base64.RawURLEncoding.EncodeToString(fmt.Appendf(nil, "%d:%s", s.UpdatedAt, s.ID))
}

func decodeCursor(cursor string) (sess.Session, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return sess.Session{}, err
	}
	at, id, ok := strings.Cut(string(raw), ":")
	updated, err := strconv.ParseInt(at, 10, 64)
	if !ok || err != nil || id == "" {
		return sess.Session{}, fmt.Errorf("invalid cursor %q", cursor)
	}
	return sess.Session{ID: id, UpdatedAt: updated}, nil
}

// The session modes are Crush's permission modes. Crush keeps one mode
// per workspace, so a mode set on one session holds for every session on
// the same directory.
var sessionModes = []acp.SessionMode{
	{
		Id:          acp.SessionModeId(proto.WorkspacePermissionModeNormal),
		Name:        "Ask",
		Description: new("Ask before running tools that change things"),
	},
	{
		Id:          acp.SessionModeId(proto.WorkspacePermissionModeAuto),
		Name:        "Auto",
		Description: new("Ask for permission only when a classifier is unsure"),
	},
	{
		Id:          acp.SessionModeId(proto.WorkspacePermissionModeYolo),
		Name:        "Yolo",
		Description: new("Run tools without asking; dangerous commands are refused"),
	},
	{
		Id:          acp.SessionModeId(proto.WorkspacePermissionModeSysadmin),
		Name:        "Sysadmin",
		Description: new("Run every tool without asking, dangerous commands included"),
	},
}

func (s *session) modes() *acp.SessionModeState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &acp.SessionModeState{
		AvailableModes: sessionModes,
		CurrentModeId:  acp.SessionModeId(s.mode),
	}
}

func (a *agent) SetSessionMode(ctx context.Context, p acp.SetSessionModeRequest) (_ acp.SetSessionModeResponse, err error) {
	defer recoverTo(&err)
	if err := a.initialized(); err != nil {
		return acp.SetSessionModeResponse{}, err
	}
	s, err := a.session(p.SessionId)
	if err != nil {
		return acp.SetSessionModeResponse{}, err
	}
	mode := proto.WorkspacePermissionMode(p.ModeId)
	if !slices.ContainsFunc(sessionModes, func(m acp.SessionMode) bool { return m.Id == p.ModeId }) {
		return acp.SetSessionModeResponse{}, acp.NewInvalidParams(map[string]string{"error": fmt.Sprintf("unknown mode %q", p.ModeId)})
	}
	// The client knows the mode it set; the others hear of it from the
	// mode change event.
	s.mu.Lock()
	s.mode = mode
	s.mu.Unlock()
	perm, err := proto.ProtoModeToPermission(mode)
	if err != nil {
		return acp.SetSessionModeResponse{}, acp.NewInvalidParams(map[string]string{"error": err.Error()})
	}
	return acp.SetSessionModeResponse{}, s.w.p.SetPermissionMode(ctx, perm)
}

// configOptions lists the session's model and, when the model has effort
// levels, its reasoning effort. It records them as what the client knows.
func (a *agent) configOptions(ctx context.Context, s *session) ([]acp.SessionConfigOption, error) {
	info, err := s.w.p.AgentSession(ctx, s.id)
	if err != nil {
		return nil, err
	}
	current := info.ModelCfg.Provider + "/" + info.ModelCfg.Model
	var models acp.SessionConfigSelectOptionsUngrouped
	for _, p := range s.w.p.Config().UsableProviders() {
		for _, m := range p.UsableModels() {
			models = append(models, acp.SessionConfigSelectOption{
				Value:       acp.SessionConfigValueId(p.ID + "/" + m.ID),
				Name:        cmp.Or(m.Name, m.ID),
				Description: new(cmp.Or(p.Name, p.ID)),
			})
		}
	}
	if !slices.ContainsFunc(models, func(o acp.SessionConfigSelectOption) bool { return string(o.Value) == current }) {
		models = append(models, acp.SessionConfigSelectOption{
			Value: acp.SessionConfigValueId(current),
			Name:  cmp.Or(info.Model.Name, info.ModelCfg.Model),
		})
	}
	options := []acp.SessionConfigOption{{Select: &acp.SessionConfigOptionSelect{
		Id:           configModel,
		Name:         "Model",
		Category:     new(acp.SessionConfigOptionCategoryModel),
		CurrentValue: acp.SessionConfigValueId(current),
		Options:      acp.SessionConfigSelectOptions{Ungrouped: &models},
		Type:         "select",
	}}}

	if levels := info.Model.Reasoning.EffortLevels; len(levels) > 0 {
		efforts := make(acp.SessionConfigSelectOptionsUngrouped, 0, len(levels))
		for _, l := range levels {
			efforts = append(efforts, acp.SessionConfigSelectOption{
				Value: acp.SessionConfigValueId(l.Value),
				Name:  cmp.Or(l.Display, l.Value),
			})
		}
		effort := cmp.Or(info.ModelCfg.ReasoningEffort, info.Model.Reasoning.DefaultEffortLevel, levels[0].Value)
		options = append(options, acp.SessionConfigOption{Select: &acp.SessionConfigOptionSelect{
			Id:           configReasoning,
			Name:         "Reasoning effort",
			Category:     new(acp.SessionConfigOptionCategoryThoughtLevel),
			CurrentValue: acp.SessionConfigValueId(effort),
			Options:      acp.SessionConfigSelectOptions{Ungrouped: &efforts},
			Type:         "select",
		}})
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.options = options
	s.window = info.Model.ContextWindow
	s.usageLocked()
	return options, nil
}

// optionsChanged tells the client of the session's config options when
// they changed without it, as when the TUI picks another model for the
// session over the Crush server.
func (a *agent) optionsChanged(ctx context.Context, s *session) {
	s.mu.Lock()
	before := s.options
	s.mu.Unlock()
	options, err := a.configOptions(ctx, s)
	if err != nil {
		slog.Warn("Failed to list the config options of a session", "session", s.id, "error", err)
		return
	}
	if reflect.DeepEqual(before, options) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sendLocked(acp.SessionUpdate{ConfigOptionUpdate: &acp.SessionConfigOptionUpdate{ConfigOptions: options}})
}

func (a *agent) SetSessionConfigOption(ctx context.Context, p acp.SetSessionConfigOptionRequest) (_ acp.SetSessionConfigOptionResponse, err error) {
	defer recoverTo(&err)
	if err := a.initialized(); err != nil {
		return acp.SetSessionConfigOptionResponse{}, err
	}
	v := p.ValueId
	if v == nil {
		return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams(map[string]string{"error": "only select options are supported"})
	}
	s, err := a.session(v.SessionId)
	if err != nil {
		return acp.SetSessionConfigOptionResponse{}, err
	}
	invalid := acp.NewInvalidParams(map[string]string{"error": fmt.Sprintf("invalid value %q for %q", v.Value, v.ConfigId)})

	var sel config.SelectedModel
	switch v.ConfigId {
	case configModel:
		providerID, modelID, _ := strings.Cut(string(v.Value), "/")
		found := false
		for _, p := range s.w.p.Config().UsableProviders() {
			if p.ID != providerID {
				continue
			}
			for _, m := range p.UsableModels() {
				if m.ID == modelID {
					sel = config.SelectedModel{
						Provider:        providerID,
						Model:           modelID,
						ReasoningEffort: m.Reasoning.DefaultEffortLevel,
						MaxTokens:       m.DefaultMaxTokens,
					}
					found = true
				}
			}
		}
		if !found {
			return acp.SetSessionConfigOptionResponse{}, invalid
		}
	case configReasoning:
		info, err := s.w.p.AgentSession(ctx, s.id)
		if err != nil {
			return acp.SetSessionConfigOptionResponse{}, err
		}
		if !slices.Contains(info.Model.ReasoningEffortLevels(), string(v.Value)) {
			return acp.SetSessionConfigOptionResponse{}, invalid
		}
		sel = info.ModelCfg
		sel.ReasoningEffort = string(v.Value)
	default:
		return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams(map[string]string{"error": fmt.Sprintf("unknown config option %q", v.ConfigId)})
	}
	if err := s.w.p.SetSessionModel(ctx, s.id, sel); err != nil {
		return acp.SetSessionConfigOptionResponse{}, err
	}
	options, err := a.configOptions(ctx, s)
	if err != nil {
		return acp.SetSessionConfigOptionResponse{}, err
	}
	return acp.SetSessionConfigOptionResponse{ConfigOptions: options}, nil
}

// startMCP starts the MCP servers the client sent for the session, in
// place of the ones it sent before. Sessions of a project that send the
// same server share one copy of it, which stops once none of them uses it.
// The servers are never written to the user's config.
func (a *agent) startMCP(s *session, servers []acp.McpServer) {
	want := make(map[string]config.MCPConfig)
	for _, srv := range servers {
		if name, m, ok := mcpConfig(srv); ok {
			want[name] = m
		}
	}
	s.setup.Lock()
	defer s.setup.Unlock()
	s.mu.Lock()
	had := s.mcp
	s.mcp = want
	s.mu.Unlock()
	if len(had) == 0 && len(want) == 0 {
		return
	}
	if err := s.w.p.SetSessionMCP(a.ctx, s.id, want); err != nil {
		slog.Warn("Failed to set the MCP servers of a session", "session", s.id, "error", err)
	}
}

// mcpConfig turns an MCP server the client sent into Crush's config for
// it. Crush expands $VAR, $(cmd) and backslashes in MCP config values, so
// the client's literal values are escaped.
func mcpConfig(srv acp.McpServer) (string, config.MCPConfig, bool) {
	esc := strings.NewReplacer(`\`, `\\`, "$", `\$`, "`", "\\`").Replace
	pairs := func(name, value string, m map[string]string) map[string]string {
		if m == nil {
			m = make(map[string]string)
		}
		m[name] = esc(value)
		return m
	}
	switch {
	case srv.Stdio != nil:
		m := config.MCPConfig{Type: config.MCPStdio, Command: esc(srv.Stdio.Command)}
		for _, arg := range srv.Stdio.Args {
			m.Args = append(m.Args, esc(arg))
		}
		for _, e := range srv.Stdio.Env {
			m.Env = pairs(e.Name, e.Value, m.Env)
		}
		return srv.Stdio.Name, m, true
	case srv.Http != nil:
		m := config.MCPConfig{Type: config.MCPHttp, URL: esc(srv.Http.Url)}
		for _, h := range srv.Http.Headers {
			m.Headers = pairs(h.Name, h.Value, m.Headers)
		}
		return srv.Http.Name, m, true
	case srv.Sse != nil:
		m := config.MCPConfig{Type: config.MCPSSE, URL: esc(srv.Sse.Url)}
		for _, h := range srv.Sse.Headers {
			m.Headers = pairs(h.Name, h.Value, m.Headers)
		}
		return srv.Sse.Name, m, true
	}
	return "", config.MCPConfig{}, false
}

// commandList lists the slash commands of a session as the TUI does:
// custom commands, user-invocable skills, then MCP prompts. A name an
// earlier command took hides the later ones.
func (a *agent) commandList(s *session) []command {
	custom, err := s.w.p.CustomCommands(a.ctx)
	if err != nil {
		slog.Warn("Failed to load custom commands", "error", err)
	}
	catalog, err := s.w.p.Skills(a.ctx)
	if err != nil {
		slog.Warn("Failed to list skills", "error", err)
	}
	custom = append(custom, commands.FromSkillCatalog(catalog)...)
	prompts, err := s.w.p.MCPPrompts(a.ctx, s.id)
	if err != nil {
		slog.Warn("Failed to list MCP prompts", "error", err)
	}

	var list []command
	seen := make(map[string]bool)
	add := func(c command) {
		if c.name != "" && !seen[c.name] {
			seen[c.name] = true
			list = append(list, c)
		}
	}
	for _, c := range custom {
		description := titleLine(c.Content)
		if c.Skill != nil {
			description = c.Skill.Description
		}
		add(command{name: c.ID, description: cmp.Or(description, c.ID), custom: &c})
	}
	for _, p := range prompts {
		add(command{name: p.ID, description: cmp.Or(p.Description, p.Title, p.ID), prompt: &p})
	}
	return list
}

// command is a slash command: a custom command or skill, or an MCP prompt.
type command struct {
	name, description string
	custom            *commands.CustomCommand
	prompt            *proto.MCPPrompt
}

func (c command) argumentIDs() []string {
	var ids []string
	if c.prompt != nil {
		for _, arg := range c.prompt.Arguments {
			ids = append(ids, arg.ID)
		}
		return ids
	}
	for _, arg := range c.custom.Arguments {
		ids = append(ids, arg.ID)
	}
	return ids
}

// sendCommands tells the client the session's slash commands, when they
// changed since it was last told.
func (a *agent) sendCommands(s *session) {
	list := a.commandList(s)
	available := make([]acp.AvailableCommand, 0, len(list))
	for _, c := range list {
		cmd := acp.AvailableCommand{Name: c.name, Description: c.description}
		if hint := strings.Join(c.argumentIDs(), " "); hint != "" {
			cmd.Input = &acp.AvailableCommandInput{Unstructured: &acp.UnstructuredCommandInput{Hint: hint}}
		}
		available = append(available, cmd)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if reflect.DeepEqual(available, s.commands) {
		return
	}
	s.commands = available
	s.sendLocked(acp.SessionUpdate{AvailableCommandsUpdate: &acp.SessionAvailableCommandsUpdate{AvailableCommands: available}})
}
