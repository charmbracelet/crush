package acp

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"

	mcptools "github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/proto"
	sess "github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/skills"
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

	// mu guards the fields below, and keeps the updates they lead to in
	// order. No other lock is taken while it is held, except the SDK's
	// write lock when an update is sent.
	mu       sync.Mutex
	texts    map[string]int // bytes of each message's text sent
	thoughts map[string]int // bytes of each message's reasoning sent
	calls    map[string]*toolCall
	title    string
	plan     []sess.Todo
	mode     proto.WorkspacePermissionMode
	// denied holds the requests the user rejected for the whole session.
	denied map[string]bool
	// mcp names the MCP servers the client added for this session.
	mcp []string
	// commands are the slash commands the client was last told of.
	commands []acp.AvailableCommand
	// cancels counts the client's cancels of the session's prompt turns.
	cancels int
	// known reports that the client knows of the session. It learns of a
	// new one from the session/new response, and its updates are held
	// until then.
	known bool
	held  []acp.SessionUpdate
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
	mode := proto.PermissionModeToProto(w.ws.Permissions.PermissionMode())
	a.mu.Lock()
	s := a.sessions[cs.ID]
	if s == nil {
		// Set up before the events can find it.
		s = &session{id: cs.ID, a: a, w: w, denied: make(map[string]bool)}
		s.reset(cs, mode, known)
		a.sessions[cs.ID] = s
		a.mu.Unlock()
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
	s.commands = nil
	s.title = cs.Title
	s.plan = slices.Clone(cs.Todos)
	s.mode = mode
	s.known = known
	s.held = nil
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
}

// CloseSession frees a session the client closed: its turn is cancelled,
// as session/cancel would, and requests naming it are refused as for an
// unknown session. Crush keeps the session, so the client can load it
// again. Closing a session that is not open succeeds, as the spec asks.
func (a *agent) CloseSession(ctx context.Context, p acp.CloseSessionRequest) (_ acp.CloseSessionResponse, err error) {
	defer recoverTo(&err)
	s := a.lookup(string(p.SessionId))
	if s == nil {
		return acp.CloseSessionResponse{}, nil
	}
	// Cancel finds the session open, then the run's end finds it gone, so
	// the prompt answers cancelled without updates for the closed session.
	err = a.Cancel(ctx, acp.CancelNotification{SessionId: p.SessionId})
	a.forget(s)
	return acp.CloseSessionResponse{}, err
}

func (a *agent) NewSession(ctx context.Context, p acp.NewSessionRequest) (_ acp.NewSessionResponse, err error) {
	defer recoverTo(&err)
	w, err := a.workspace(p.Cwd)
	if err != nil {
		return acp.NewSessionResponse{}, err
	}
	if err := a.ready(ctx, w); err != nil {
		return acp.NewSessionResponse{}, err
	}
	cs, err := a.b.CreateSession(ctx, w.ws.ID, "New Session")
	if err != nil {
		return acp.NewSessionResponse{}, err
	}
	s := a.open(w, cs, false)
	a.startMCP(s, p.McpServers)
	options, err := a.configOptions(ctx, s)
	if err != nil {
		a.forget(s)
		return acp.NewSessionResponse{}, err
	}
	a.out.afterResponse(s.id, func() {
		a.goSafe("announce", func() {
			s.announce()
			a.sendCommands(s)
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
	w, err := a.workspace(p.Cwd)
	if err != nil {
		return acp.LoadSessionResponse{}, err
	}
	if err := a.ready(ctx, w); err != nil {
		return acp.LoadSessionResponse{}, err
	}
	cs, err := a.b.GetSession(ctx, w.ws.ID, string(p.SessionId))
	if errors.Is(err, sql.ErrNoRows) {
		return acp.LoadSessionResponse{}, unknownSession(p.SessionId)
	}
	if err != nil {
		return acp.LoadSessionResponse{}, err
	}
	if cs.ParentSessionID != "" {
		// A subagent's session belongs to its parent's.
		return acp.LoadSessionResponse{}, acp.NewInvalidParams(map[string]string{"error": fmt.Sprintf("session %q is part of another session", p.SessionId)})
	}
	msgs, err := a.b.ListSessionMessages(ctx, w.ws.ID, cs.ID)
	if err != nil {
		return acp.LoadSessionResponse{}, err
	}
	s := a.open(w, cs, true)
	a.startMCP(s, p.McpServers)

	s.mu.Lock()
	for _, m := range msgs {
		s.messageLocked(m, true)
	}
	if len(s.plan) > 0 {
		s.sendLocked(planUpdate(s.plan))
	}
	s.mu.Unlock()
	a.sendCommands(s)

	options, err := a.configOptions(ctx, s)
	if err != nil {
		return acp.LoadSessionResponse{}, err
	}
	return acp.LoadSessionResponse{Modes: s.modes(), ConfigOptions: options}, nil
}

func (a *agent) ListSessions(ctx context.Context, p acp.ListSessionsRequest) (_ acp.ListSessionsResponse, err error) {
	defer recoverTo(&err)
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
	all, err := a.b.ListSessions(ctx, w.ws.ID)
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
		resp.Sessions = append(resp.Sessions, acp.SessionInfo{
			SessionId: acp.SessionId(cs.ID),
			Cwd:       w.ws.Path,
			Title:     new(cs.Title),
			UpdatedAt: new(timestamp(cs.UpdatedAt)),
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

func (a *agent) SetSessionMode(_ context.Context, p acp.SetSessionModeRequest) (_ acp.SetSessionModeResponse, err error) {
	defer recoverTo(&err)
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
	return acp.SetSessionModeResponse{}, a.b.SetPermissionMode(s.w.ws.ID, proto.ProtoModeToPermission(mode))
}

// configOptions lists the session's model and, when the model has effort
// levels, its reasoning effort.
func (a *agent) configOptions(ctx context.Context, s *session) ([]acp.SessionConfigOption, error) {
	info, err := a.b.GetAgentSession(ctx, s.w.ws.ID, s.id)
	if err != nil {
		return nil, err
	}
	current := info.ModelCfg.Provider + "/" + info.ModelCfg.Model
	var models acp.SessionConfigSelectOptionsUngrouped
	for _, p := range s.w.ws.Cfg.Config().UsableProviders() {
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
	return options, nil
}

func (a *agent) SetSessionConfigOption(ctx context.Context, p acp.SetSessionConfigOptionRequest) (_ acp.SetSessionConfigOptionResponse, err error) {
	defer recoverTo(&err)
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
		for _, p := range s.w.ws.Cfg.Config().UsableProviders() {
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
		info, err := a.b.GetAgentSession(ctx, s.w.ws.ID, s.id)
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
	if err := a.b.SetSessionModel(ctx, s.w.ws.ID, s.id, sel); err != nil {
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
	cfg := s.w.ws.Cfg
	want := make(map[string]config.MCPConfig)
	for _, srv := range servers {
		if name, m, ok := mcpConfig(srv); ok {
			want[mcpName(s.w, name, m)] = m
		}
	}

	// A shared server must not stop for one session while it starts for
	// another.
	a.mcpMu.Lock()
	defer a.mcpMu.Unlock()
	s.mu.Lock()
	old := s.mcp
	s.mcp = slices.Sorted(maps.Keys(want))
	s.mu.Unlock()
	for _, name := range old {
		if _, kept := want[name]; kept || !cfg.RemoveSessionMCP(name, s.id) {
			continue
		}
		if err := mcptools.DisableSingle(cfg, name); err != nil {
			slog.Warn("Failed to stop MCP server", "name", name, "error", err)
		}
	}
	for name, m := range want {
		if !cfg.AddSessionMCP(name, s.id, m) {
			continue
		}
		a.goSafe("mcp "+name, func() {
			if err := mcptools.InitializeSingle(a.ctx, name, cfg); err != nil {
				slog.Warn("Failed to start MCP server from ACP client", "name", name, "error", err)
			}
		})
	}
}

// mcpName names an MCP server the client sent after what it runs, so the
// sessions that send the same server share it. The project is part of the
// name too: MCP clients are shared by name across the process, and the
// last session of one project must not stop another project's server.
func mcpName(w *workspace, name string, m config.MCPConfig) string {
	data, _ := json.Marshal(m)
	sum := sha256.Sum256(append([]byte(w.ws.ID+"\x00"), data...))
	return fmt.Sprintf("%s-%x", name, sum[:4])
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
	custom, err := commands.LoadCustomCommands(s.w.ws.Cfg.Config())
	if err != nil {
		slog.Warn("Failed to load custom commands", "error", err)
	}
	if mgr := s.w.ws.Skills; mgr != nil {
		custom = append(custom, commands.FromSkillCatalog(skills.Catalog(mgr.ActiveSkills(), mgr.ResolvedPaths(), mgr.WorkingDir()))...)
	}
	prompts, err := a.b.ListMCPPrompts(s.w.ws.ID)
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
	owners := s.w.ws.Cfg.Overrides().SessionMCP
	for _, p := range prompts {
		// The MCP servers only other sessions added are not this one's.
		if o, ok := owners[p.ClientID]; ok && !slices.Contains(o.Sessions, s.id) {
			continue
		}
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
