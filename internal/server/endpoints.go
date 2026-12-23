package server

import (
	"strings"

	"github.com/charmbracelet/crush/internal/apigen"
	"github.com/charmbracelet/crush/internal/proto"
)

// endpoints is the single source of truth for the v1 API: every entry
// drives both mux registration and the documentation served under
// /v1/docs/. Add or change an endpoint here, never by hand elsewhere.
func (c *controllerV1) endpoints() []apigen.Endpoint {
	return []apigen.Endpoint{
		apigen.Get("/v1/health").
			Summary("Health check").
			Description("Answers 503 once the server has committed to shutting down.").
			Tags("system").
			Fails(503).
			Handle(c.handleGetHealth),

		apigen.Get("/v1/version").
			Summary("Get server version").
			Tags("system").
			Responds(proto.VersionInfo{}).
			Handle(c.handleGetVersion),

		apigen.Post("/v1/control").
			Summary("Send server control command").
			Description("Accepts a control command (e.g. shutdown, shutdown_if_idle). "+
				"Shutdown is conditional: only the backend can rule on idleness without "+
				"racing a session that arrives between a client's own check and its request.").
			Tags("system").
			Accepts(proto.ServerControl{}).
			Fails(400, 409).
			Handle(c.handlePostControl),

		apigen.Delete("/v1/workspaces/{id}/agent/sessions/{sid}/summarize").
			Summary("Undo a session compaction").
			Tags("agent").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			Description("Restores the messages the session's latest checkpoint replaced and discards the checkpoint. Fails with 400 when the session has nothing to undo, and 409 while it is busy.").
			Fails(400, 404, 409, 500).
			Handle(c.handleDeleteWorkspaceAgentSessionSummarize),
		apigen.Delete("/v1/clients/{client_id}").
			Summary("Retire a client").
			Description("Releases every claim the client holds.").
			Tags("system").
			PathParam("client_id", "Client ID (UUID)").
			Fails(400).
			Handle(c.handleDeleteClient),

		apigen.Get("/v1/projects").
			Summary("List projects").
			Description("Returns the folders Crush was used in on the server's machine, the " +
				"latest first, whether or not a workspace is open there. A folder may be gone " +
				"by now. To open one, create a workspace with its path.").
			Tags("project").
			Responds([]proto.Project{}).
			Fails(500).
			Handle(c.handleGetProjects),

		apigen.Get("/v1/workspaces").
			Summary("List workspaces").
			Tags("workspaces").
			Responds([]proto.Workspace{}).
			Handle(c.handleGetWorkspaces),

		apigen.Post("/v1/workspaces").
			Summary("Create workspace").
			Tags("workspaces").
			Accepts(proto.Workspace{}).
			Responds(proto.Workspace{}).
			Fails(400, 500).
			Handle(c.handlePostWorkspaces),

		apigen.Get("/v1/workspaces/{id}").
			Summary("Get workspace").
			Tags("workspaces").
			PathParam("id", "Workspace ID").
			Responds(proto.Workspace{}).
			Fails(404, 500).
			Handle(c.handleGetWorkspace),

		apigen.Delete("/v1/workspaces/{id}").
			Summary("Delete workspace").
			Description("Releases the client's claim on the workspace. Succeeds when "+
				"the workspace is already gone or the client holds no claim.").
			Tags("workspaces").
			PathParam("id", "Workspace ID").
			RequiredQueryParam("client_id", "Client ID (UUID)").
			Fails(400).
			Handle(c.handleDeleteWorkspaces),

		apigen.Post("/v1/workspaces/{id}/current-session").
			Summary("Set current session for a client").
			Description("An empty session_id clears the entry (e.g. the client "+
				"is on the landing screen).").
			Tags("workspaces").
			PathParam("id", "Workspace ID").
			RequiredQueryParam("client_id", "Client ID (UUID)").
			Accepts(proto.CurrentSession{}).
			Fails(400, 404, 409).
			Handle(c.handlePostWorkspaceCurrentSession),

		apigen.Get("/v1/workspaces/{id}/theme").
			Summary("Get host theme").
			Description("Returns the theme a host application set for the "+
				"workspace; theme is null when none is set.").
			Tags("workspaces").
			PathParam("id", "Workspace ID").
			Responds(proto.HostThemeState{}).
			Fails(404).
			Handle(c.handleGetWorkspaceTheme),

		apigen.Post("/v1/workspaces/{id}/theme").
			Summary("Set host theme").
			Description("Sets the theme a host application (e.g. an editor "+
				"running Crush in a pane) supplies for every client of the "+
				"workspace, or clears it with a null theme. Palette keys are "+
				"theme-file keys and syntax keys are code highlighting tokens; "+
				"unknown keys are ignored, invalid colors and an unknown base "+
				"theme are rejected. The theme is kept in memory only. A change "+
				"is broadcast as a host_theme event, and clients attaching "+
				"later receive the current theme first. Setting the current "+
				"theme again is a no-op. Responds with the resulting state.").
			Tags("workspaces").
			PathParam("id", "Workspace ID").
			QueryParam("client_id", "Client ID (UUID) of the caller; only logged").
			Accepts(proto.HostThemeRequest{}).
			Responds(proto.HostThemeState{}).
			Fails(400, 404, 413).
			Handle(c.handlePostWorkspaceTheme),

		apigen.Get("/v1/workspaces/{id}/host-context").
			Summary("Get host context").
			Description("Returns what the host application (e.g. an editor "+
				"running Crush) has in view; empty when none is set.").
			Tags("workspaces").
			PathParam("id", "Workspace ID").
			Responds(proto.HostContext{}).
			Fails(404).
			Handle(c.handleGetWorkspaceHostContext),

		apigen.Post("/v1/workspaces/{id}/host-context").
			Summary("Set host context").
			Description("Records what the host application has in view: its "+
				"open files and the file and line the user is on. The agent "+
				"gets it with each prompt, and file completions list the open "+
				"files first. An empty body clears it.").
			Tags("workspaces").
			PathParam("id", "Workspace ID").
			Accepts(proto.HostContext{}).
			Fails(400, 404).
			Handle(c.handlePostWorkspaceHostContext),

		apigen.Get("/v1/workspaces/{id}/lsp-host").
			Summary("Get LSP host").
			Description("Returns the application that shares its language "+
				"servers with the workspace: the newest registration among "+
				"the workspace's clients, with the client it belongs to. "+
				"lsp_host is null when there is none.").
			Tags("workspaces").
			PathParam("id", "Workspace ID").
			Responds(proto.LSPHostState{}).
			Fails(404).
			Handle(c.handleGetWorkspaceLSPHost),

		apigen.Post("/v1/workspaces/{id}/lsp-host").
			Summary("Set LSP host").
			Description("Registers the calling client's application (e.g. "+
				"an editor running Crush in a pane) as a host that shares "+
				"its language servers, or clears the client's registration "+
				"with a null lsp_host. Crush then connects to the servers "+
				"the host offers, on the unix socket at address, instead of "+
				"starting its own with the same command. The registration "+
				"is kept in memory only and belongs to the client's claim on "+
				"the workspace: the client must hold one (409 otherwise), and "+
				"the registration goes away with it. With several "+
				"registrations the newest is used. A change of the "+
				"workspace's host is broadcast as an lsp_host event, and "+
				"clients attaching later receive the current host first. "+
				"Responds with the client's registration.").
			Tags("workspaces").
			PathParam("id", "Workspace ID").
			RequiredQueryParam("client_id", "Client ID (UUID) of the host's client").
			Accepts(proto.LSPHostRequest{}).
			Responds(proto.LSPHostState{}).
			Fails(400, 404, 409, 413).
			Handle(c.handlePostWorkspaceLSPHost),

		apigen.Get("/v1/workspaces/{id}/config").
			Summary("Get workspace config").
			Description("Returns the resolved workspace configuration (config.Config) with API keys, tokens, headers, and environment values replaced by \"[redacted]\".").
			Tags("workspaces").
			PathParam("id", "Workspace ID").
			Fails(404, 500).
			Handle(c.handleGetWorkspaceConfig),

		apigen.Get("/v1/workspaces/{id}/providers").
			Summary("Get workspace providers").
			Description("Lists the providers available to the workspace.").
			Tags("workspaces").
			PathParam("id", "Workspace ID").
			Fails(404, 500).
			Handle(c.handleGetWorkspaceProviders),

		apigen.Get("/v1/workspaces/{id}/providers/{provider}/usage").
			Summary("Get provider usage").
			Description("Reads the quota the provider's plan reports, using the server's credential. Fails with 404 when the provider is unknown, disabled, or declares no usage endpoint, and 502 when the read fails.").
			Tags("workspaces").
			PathParam("id", "Workspace ID").
			PathParam("provider", "Provider ID").
			Responds(proto.ProviderUsageResponse{}).
			Fails(400, 404, 502).
			Handle(c.handleGetWorkspaceProviderUsage),

		apigen.Get("/v1/workspaces/{id}/hyper/credits").
			Summary("Get Hyper credits").
			Description("Reads the remaining hypercredit balance, using the server's credential. available is false when Hyper has no credential.").
			Tags("workspaces").
			PathParam("id", "Workspace ID").
			Responds(proto.HyperCreditsResponse{}).
			Fails(404, 502).
			Handle(c.handleGetWorkspaceHyperCredits),

		apigen.Get("/v1/workspaces/{id}/events").
			Summary("Stream workspace events (SSE)").
			Description("Streams workspace events as Server-Sent Events. The client must "+
				"identify itself with the client_id query parameter; the stream attaches "+
				"the client to the workspace until it disconnects. The stream sends a "+
				"`: ping` comment line every 15 seconds, so a client can tell a quiet "+
				"stream from a dead connection. Permission and "+
				"question prompts are scoped to the session the client currently "+
				"views (see POST current-session): they are only delivered to clients "+
				"viewing the session that raised them, and clients viewing no session "+
				"receive none. A client that never said which session it views receives "+
				"all of them. Prompts that still wait for an answer are sent again when a "+
				"client connects, to the same clients, so skip a repeated id. "+
				"Terminal calls go to one client that hosts terminals "+
				"(terminal_host=1), and all other events are workspace-wide. A client that "+
				"falls so far behind that events are dropped for it has its stream "+
				"closed; it should reconnect and re-read the state it shows. "+
				"Every workspace event carries an SSE id of the form <epoch>-<seq>: seq "+
				"increases by one per workspace event (a client may see gaps, for "+
				"prompts scoped to other sessions), and epoch changes whenever the "+
				"workspace is re-created or the server restarts. To resume after a "+
				"dropped stream, reconnect with the last id seen in the Last-Event-ID "+
				"header (or the last_event_id query parameter): the server replays the "+
				"recent events after it (it keeps up to 1000 events from the last 5 "+
				"minutes), then continues live. If it cannot (an id from another epoch, "+
				"an unknown id, or one that has fallen out of the buffer), the first "+
				"event is instead a resync event ({\"type\":\"resync\",\"payload\":"+
				"{\"reason\",\"last_event_id\"}}), carrying the id of the latest event; "+
				"the client must re-read the state it shows. The host theme, client "+
				"sessions and waiting prompts sent on attach carry no id.").
			Tags("workspaces").
			PathParam("id", "Workspace ID").
			RequiredQueryParam("client_id", "Client ID (UUID)").
			QueryParam("session_id", "The session the client views, as if sent to POST current-session on connecting; empty for none").
			QueryParam("terminal_host", "1 when the client runs a TUI that can open the agent's interactive terminals and answer its password prompts").
			QueryParam("terminal_view", "1 when the client shows terminals but cannot run them: the server then runs the agent's terminals itself (see GET terminals)").
			QueryParam("last_event_id", "Resume after this event id; an alternative to the Last-Event-ID header").
			SSE().
			Fails(400, 404, 500).
			Handle(c.handleGetWorkspaceEvents),

		apigen.Get("/v1/workspaces/{id}/sessions").
			Summary("List sessions").
			Tags("sessions").
			PathParam("id", "Workspace ID").
			Responds([]proto.Session{}).
			Fails(404, 500).
			Handle(c.handleGetWorkspaceSessions),

		apigen.Post("/v1/workspaces/{id}/sessions").
			Summary("Create session").
			Tags("sessions").
			PathParam("id", "Workspace ID").
			Accepts(proto.Session{}).
			Responds(proto.Session{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceSessions),

		apigen.Get("/v1/workspaces/{id}/sessions/{sid}").
			Summary("Get session").
			Tags("sessions").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			Responds(proto.Session{}).
			Fails(404, 500).
			Handle(c.handleGetWorkspaceSession),

		apigen.Put("/v1/workspaces/{id}/sessions/{sid}").
			Summary("Rename session").
			Tags("sessions").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			Accepts(proto.SessionRename{}).
			Responds(proto.Session{}).
			Fails(400, 404, 500).
			Handle(c.handlePutWorkspaceSession),

		apigen.Delete("/v1/workspaces/{id}/sessions/{sid}").
			Summary("Delete session").
			Description("Stops what the agent is doing in the session, its background subagents "+
				"included, ends the terminals the server runs for it (see GET terminals), and then "+
				"deletes it with its messages and subagent sessions.").
			Tags("sessions").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			Fails(404, 500).
			Handle(c.handleDeleteWorkspaceSession),

		apigen.Get("/v1/workspaces/{id}/sessions/{sid}/history").
			Summary("Get session history").
			Tags("sessions").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			Fails(404, 500).
			Handle(c.handleGetWorkspaceSessionHistory),

		apigen.Get("/v1/workspaces/{id}/sessions/{sid}/messages").
			Summary("Get session messages").
			Tags("sessions").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			Responds([]proto.Message{}).
			Fails(404, 500).
			Handle(c.handleGetWorkspaceSessionMessages),

		apigen.Get("/v1/workspaces/{id}/sessions/{sid}/messages/user").
			Summary("Get user messages for session").
			Tags("sessions").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			Responds([]proto.Message{}).
			Fails(404, 500).
			Handle(c.handleGetWorkspaceSessionUserMessages),

		apigen.Get("/v1/workspaces/{id}/messages/user").
			Summary("Get all user messages for workspace").
			Tags("workspaces").
			PathParam("id", "Workspace ID").
			Responds([]proto.Message{}).
			Fails(404, 500).
			Handle(c.handleGetWorkspaceAllUserMessages),

		apigen.Get("/v1/workspaces/{id}/sessions/{sid}/filetracker/files").
			Summary("List tracked files for session").
			Tags("filetracker").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			Responds([]string{}).
			Fails(404, 500).
			Handle(c.handleGetWorkspaceSessionFileTrackerFiles),

		apigen.Post("/v1/workspaces/{id}/filetracker/read").
			Summary("Record file read").
			Tags("filetracker").
			PathParam("id", "Workspace ID").
			Accepts(proto.FileTrackerReadRequest{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceFileTrackerRead),

		apigen.Get("/v1/workspaces/{id}/filetracker/lastread").
			Summary("Get last read time for file").
			Tags("filetracker").
			PathParam("id", "Workspace ID").
			QueryParam("session_id", "Session ID").
			RequiredQueryParam("path", "File path").
			Fails(400, 404, 500).
			Handle(c.handleGetWorkspaceFileTrackerLastRead),

		apigen.Get("/v1/workspaces/{id}/lsps").
			Summary("List LSP clients").
			Tags("lsp").
			PathParam("id", "Workspace ID").
			Responds(map[string]proto.LSPClientInfo{}).
			Fails(404, 500).
			Handle(c.handleGetWorkspaceLSPs),

		apigen.Get("/v1/workspaces/{id}/lsps/{lsp}/diagnostics").
			Summary("Get LSP diagnostics").
			Tags("lsp").
			PathParam("id", "Workspace ID").
			PathParam("lsp", "LSP client name").
			Fails(404, 500).
			Handle(c.handleGetWorkspaceLSPDiagnostics),

		apigen.Get("/v1/workspaces/{id}/lsps/{lsp}/diagnostic-counts").
			Summary("Get LSP diagnostic counts by severity").
			Tags("lsp").
			PathParam("id", "Workspace ID").
			PathParam("lsp", "LSP client name").
			Responds(proto.LSPDiagnosticCounts{}).
			Fails(404, 500).
			Handle(c.handleGetWorkspaceLSPDiagnosticCounts),

		apigen.Post("/v1/workspaces/{id}/lsps/start").
			Summary("Start LSP server").
			Tags("lsp").
			PathParam("id", "Workspace ID").
			Accepts(proto.LSPStartRequest{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceLSPStart),

		apigen.Post("/v1/workspaces/{id}/lsps/stop").
			Summary("Stop all LSP servers").
			Tags("lsp").
			PathParam("id", "Workspace ID").
			Fails(404, 500).
			Handle(c.handlePostWorkspaceLSPStopAll),

		apigen.Post("/v1/workspaces/{id}/permissions/mode").
			Summary("Set permission mode").
			Tags("permissions").
			PathParam("id", "Workspace ID").
			Accepts(proto.PermissionSetModeRequest{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspacePermissionsMode),

		apigen.Post("/v1/workspaces/{id}/permissions/grant").
			Summary("Grant permission").
			Tags("permissions").
			PathParam("id", "Workspace ID").
			Accepts(proto.PermissionGrant{}).
			Responds(proto.PermissionGrantResponse{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspacePermissionsGrant),

		apigen.Post("/v1/workspaces/{id}/sessions/{sid}/auto-approve").
			Summary("Auto-approve a session's permissions").
			Description("Grants every permission request the session raises from "+
				"now on without prompting, as `crush run` does for its own session. "+
				"Other sessions keep prompting. The approval lasts while the "+
				"workspace is hosted.").
			Tags("permissions").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			Fails(404, 500).
			Handle(c.handlePostWorkspaceSessionAutoApprove),

		apigen.Post("/v1/workspaces/{id}/questions/answer").
			Summary("Answer question batch").
			Tags("questions").
			PathParam("id", "Workspace ID").
			Accepts(proto.QuestionAnswer{}).
			Responds(proto.QuestionAnswerResponse{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceQuestionsAnswer),

		apigen.Post("/v1/workspaces/{id}/questions/cancel").
			Summary("Cancel question batch").
			Description("Cancels the batch the body names. Without a body "+
				"it cancels the only pending batch, and nothing when "+
				"several are pending.").
			Tags("questions").
			PathParam("id", "Workspace ID").
			Accepts(proto.QuestionCancel{}).
			Responds(proto.QuestionAnswerResponse{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceQuestionsCancel),

		apigen.Post("/v1/workspaces/{id}/pinentry/answer").
			Summary("Answer pinentry prompt").
			Tags("pinentry").
			PathParam("id", "Workspace ID").
			Accepts(proto.PinentryAnswer{}).
			Responds(proto.PinentryResponse{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspacePinentryAnswer),

		apigen.Post("/v1/workspaces/{id}/pinentry/cancel").
			Summary("Cancel pinentry prompt").
			Tags("pinentry").
			PathParam("id", "Workspace ID").
			Accepts(proto.PinentryCancel{}).
			Responds(proto.PinentryResponse{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspacePinentryCancel),
		apigen.Post("/v1/workspaces/{id}/ssh/answer").
			Summary("Answer SSH prompt").
			Tags("ssh").
			PathParam("id", "Workspace ID").
			Accepts(proto.SSHAnswer{}).
			Responds(proto.SSHResponse{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceSSHAnswer),

		apigen.Post("/v1/workspaces/{id}/ssh/cancel").
			Summary("Cancel SSH prompt").
			Tags("ssh").
			PathParam("id", "Workspace ID").
			Accepts(proto.SSHCancel{}).
			Responds(proto.SSHResponse{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceSSHCancel),

		apigen.Get("/v1/workspaces/{id}/terminals").
			Summary("List hosted terminals").
			Description("Lists the terminals the server runs: those the user opened (see POST terminals), "+
				"and those of the agent, on behalf of the clients "+
				"that show terminals but cannot run them (terminal_view=1 on the event stream). "+
				"The server runs a session's terminals when no TUI that views the session, or ran its last "+
				"terminal, hosts them (terminal_host=1) and no client runs its commands (see PUT "+
				"sessions/{sid}/host). It runs one at a time, for all its workspaces. "+
				"Terminal events announce each one as it opens, changes hands or exits, and is forgotten: "+
				"5 minutes after its program ended, or at once when its session is deleted.").
			Tags("terminal").
			PathParam("id", "Workspace ID").
			Responds([]proto.Terminal{}).
			Fails(404, 500).
			Handle(c.handleGetWorkspaceTerminals),

		apigen.Post("/v1/workspaces/{id}/terminals").
			Summary("Open terminal").
			Description("Opens a terminal of the user in a session, as !! does in the TUI: with command, or "+
				"their shell without one. The user has the keyboard. The session's agent can read the terminal "+
				"and ask for the keyboard, and what it showed is stored in the session once it ends, unless the "+
				"agent had the keyboard. A private one is hidden from the agent and stores nothing. "+
				"The size is 80 columns by 24 rows by default, within the limits of a resize. "+
				"Answers 409 while the server runs another terminal, in any workspace.").
			Tags("terminal").
			PathParam("id", "Workspace ID").
			Accepts(proto.TerminalOpen{}).
			Responds(proto.Terminal{}).
			Fails(400, 404, 409, 500).
			Handle(c.handlePostWorkspaceTerminals),

		apigen.Get("/v1/workspaces/{id}/terminals/{tid}/screen").
			Summary("Get hosted terminal screen").
			Description("Returns what a hosted terminal shows, as runs of styled text per row, emulated on the server. "+
				"With after and wait, the request first waits up to wait seconds (at most 30) for a version after after, "+
				"so a client can follow the screen with one request at a time.").
			Tags("terminal").
			PathParam("id", "Workspace ID").
			PathParam("tid", "Terminal ID").
			QueryParam("after", "Wait for a version after this one").
			QueryParam("wait", "Seconds to wait for it, at most 30").
			Responds(proto.TerminalScreen{}).
			Fails(400, 404, 500).
			Handle(c.handleGetWorkspaceTerminalScreen),

		apigen.Post("/v1/workspaces/{id}/terminals/{tid}/input").
			Summary("Type into hosted terminal").
			Description("Sends text and named keys to a hosted terminal whose keyboard the user holds. "+
				"A terminal the agent drives answers 409; take its keyboard first. "+
				"So does one whose program has ended.").
			Tags("terminal").
			PathParam("id", "Workspace ID").
			PathParam("tid", "Terminal ID").
			Accepts(proto.TerminalInput{}).
			Fails(400, 404, 409, 500).
			Handle(c.handlePostWorkspaceTerminalInput),

		apigen.Post("/v1/workspaces/{id}/terminals/{tid}/resize").
			Summary("Resize hosted terminal").
			Description("Sets the size every client sees a hosted terminal at, from 20 to 500 columns by 5 to 200 rows.").
			Tags("terminal").
			PathParam("id", "Workspace ID").
			PathParam("tid", "Terminal ID").
			Accepts(proto.TerminalResize{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceTerminalResize),

		apigen.Post("/v1/workspaces/{id}/terminals/{tid}/control").
			Summary("Control hosted terminal").
			Description("Hands the keyboard back to the agent (agent), takes it from the agent (user), "+
				"or ends the program (kill), as the TUI's terminal panel does.").
			Tags("terminal").
			PathParam("id", "Workspace ID").
			PathParam("tid", "Terminal ID").
			Accepts(proto.TerminalControl{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceTerminalControl),

		apigen.Post("/v1/workspaces/{id}/terminal/result").
			Summary("Answer terminal call").
			Description("Resolves a terminal call the agent forwarded to the calling client.").
			Tags("terminal").
			PathParam("id", "Workspace ID").
			RequiredQueryParam("client_id", "Client ID (UUID)").
			Accepts(proto.TerminalResult{}).
			Responds(proto.TerminalResponse{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceTerminalResult),

		apigen.Get("/v1/workspaces/{id}/agent").
			Summary("Get agent info").
			Tags("agent").
			PathParam("id", "Workspace ID").
			Responds(proto.AgentInfo{}).
			Fails(404, 500).
			Handle(c.handleGetWorkspaceAgent),

		apigen.Post("/v1/workspaces/{id}/agent").
			Summary("Send message to agent").
			Description("Validates and accepts the prompt, then dispatches the run "+
				"detached from the requesting HTTP connection: the run survives client "+
				"disconnects and is only ended by the explicit cancel endpoint.").
			Tags("agent").
			PathParam("id", "Workspace ID").
			Accepts(proto.AgentMessage{}).
			Status(202).
			Fails(400, 404, 409, 500).
			Handle(c.handlePostWorkspaceAgent),

		apigen.Post("/v1/workspaces/{id}/agent/init").
			Summary("Initialize agent").
			Description("The request body is optional.").
			Tags("agent").
			PathParam("id", "Workspace ID").
			Accepts(proto.AgentInitRequest{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceAgentInit),

		apigen.Post("/v1/workspaces/{id}/agent/update").
			Summary("Update agent").
			Tags("agent").
			PathParam("id", "Workspace ID").
			Fails(404, 500).
			Handle(c.handlePostWorkspaceAgentUpdate),

		apigen.Post("/v1/workspaces/{id}/agent/main").
			Summary("Set main agent").
			Description(`Switches the workspace's active agent (e.g. "coder" or "plan").`).
			Tags("agent").
			PathParam("id", "Workspace ID").
			Accepts(proto.AgentSetMainRequest{}).
			Fails(400, 404, 409, 500).
			Handle(c.handlePostWorkspaceAgentMain),

		apigen.Post("/v1/workspaces/{id}/agent/sessions/{sid}/model").
			Summary("Set session model").
			Description("Pins a session to a model selection, applying from its next turn without changing the default for other sessions.").
			Tags("agent").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			Accepts(proto.AgentSetSessionModelRequest{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceSessionModel),

		apigen.Post("/v1/workspaces/{id}/agent/sessions/{sid}/small-model").
			Summary("Set session small model").
			Description("Pins the model a session uses for titles and web pages, without changing the default for other sessions.").
			Tags("agent").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			Accepts(proto.AgentSetSessionModelRequest{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceSessionSmallModel),

		apigen.Get("/v1/workspaces/{id}/agent/sessions/{sid}").
			Summary("Get agent session").
			Tags("agent").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			Responds(proto.AgentSession{}).
			Fails(404, 500).
			Handle(c.handleGetWorkspaceAgentSession),

		apigen.Post("/v1/workspaces/{id}/agent/sessions/{sid}/cancel").
			Summary("Cancel agent session").
			Tags("agent").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			QueryParam("client_id", "Client ID (UUID); cancels only what this client started").
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceAgentSessionCancel),

		apigen.Get("/v1/workspaces/{id}/agent/sessions/{sid}/prompts/queued").
			Summary("Get queued prompt status").
			Description("Returns the number of queued prompts for the session.").
			Tags("agent").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			Responds(0).
			Fails(404, 500).
			Handle(c.handleGetWorkspaceAgentSessionPromptQueued),

		apigen.Get("/v1/workspaces/{id}/agent/sessions/{sid}/jobs/running").
			Summary("Get running background jobs").
			Description("Returns the number of background shells the agent has running for the session's tree.").
			Tags("agent").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			Responds(0).
			Fails(404, 500).
			Handle(c.handleGetWorkspaceAgentSessionRunningJobs),

		apigen.Get("/v1/workspaces/{id}/agent/sessions/{sid}/prompts/list").
			Summary("List queued prompts").
			Tags("agent").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			Responds([]string{}).
			Fails(404, 500).
			Handle(c.handleGetWorkspaceAgentSessionPromptList),

		apigen.Post("/v1/workspaces/{id}/agent/sessions/{sid}/prompts/clear").
			Summary("Clear prompt queue").
			Tags("agent").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			Fails(404, 500).
			Handle(c.handlePostWorkspaceAgentSessionPromptClear),

		apigen.Post("/v1/workspaces/{id}/agent/sessions/{sid}/prompts/cancel").
			Summary("Cancel a queued prompt").
			Description("Takes one prompt the user queued out of the session's queue: the nth, "+
				"counting from zero, of those that read the given text. Returns whether it was still queued.").
			Tags("agent").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			Accepts(proto.QueuedPromptCancel{}).
			Responds(false).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceAgentSessionPromptCancel),

		apigen.Post("/v1/workspaces/{id}/agent/sessions/{sid}/notes").
			Summary("Add a note for the next prompt").
			Description("Keeps text for the session's next prompt, which the agent reads "+
				"with it. Starts no run and is not shown in the chat.").
			Tags("agent").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			Accepts(proto.SessionNote{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceAgentSessionNote),

		apigen.Post("/v1/workspaces/{id}/agent/sessions/{sid}/summarize").
			Summary("Summarize session").
			Tags("agent").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			Description("The request body is optional, and so is its emphasis. A body left empty, or an instructions field left empty, keeps the default summarization.").
			Accepts(proto.SessionSummarizeRequest{}).
			Fails(400, 404, 409, 500).
			Handle(c.handlePostWorkspaceAgentSessionSummarize),

		apigen.Post("/v1/workspaces/{id}/agent/sessions/{sid}/summarize/preview").
			Summary("Preview a session compaction").
			Tags("agent").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			Description("Writes a checkpoint without adopting it. The session keeps its full history until the preview is accepted. The request body and its instructions are optional. Answers 409 when the preview was cancelled or a prompt sent meanwhile took its place, and 400 when there is nothing to compact.").
			Accepts(proto.SessionSummarizeRequest{}).
			Responds(proto.SummarizePreview{}).
			Fails(400, 404, 409, 500).
			Handle(c.handlePostWorkspaceAgentSessionSummarizePreview),

		apigen.Post("/v1/workspaces/{id}/agent/sessions/{sid}/summarize/preview/accept").
			Summary("Accept a previewed compaction").
			Tags("agent").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			Description("Adopts a checkpoint written by a preview. The body is the preview exactly as the server returned it.").
			Accepts(proto.SummarizePreview{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceAgentSessionSummarizePreviewAccept),

		apigen.Delete("/v1/workspaces/{id}/agent/sessions/{sid}/summarize/preview/{cid}").
			Summary("Discard a previewed compaction").
			Tags("agent").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			PathParam("cid", "Checkpoint ID").
			Description("Throws away a checkpoint written by a preview and leaves the session unchanged.").
			Fails(400, 404, 500).
			Handle(c.handleDeleteWorkspaceAgentSessionSummarizePreview),

		apigen.Post("/v1/workspaces/{id}/agent/sessions/{sid}/shell").
			Summary("Run shell command").
			Description("Runs a shell command in the workspace on behalf of the session, and answers "+
				"once it is done. Until then, the session's viewers get its output so far in "+
				"shell_progress events, which echo the request's run_id.").
			Tags("agent").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			Accepts(proto.ShellCommandRequest{}).
			Responds(proto.ShellCommandResponse{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceAgentSessionShell),

		apigen.Post("/v1/workspaces/{id}/agent/sessions/{sid}/shell/record").
			Summary("Record shell command").
			Description("Stores a shell command the user ran on the client's machine as a message in the session.").
			Tags("agent").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			Accepts(proto.ShellCommandRecord{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceAgentSessionShellRecord),

		apigen.Get("/v1/workspaces/{id}/agent/default-small-model").
			Summary("Get default small model").
			Description("Returns the default small model (config.SelectedModel) for the provider.").
			Tags("agent").
			PathParam("id", "Workspace ID").
			QueryParam("provider_id", "Provider ID").
			Fails(404, 500).
			Handle(c.handleGetWorkspaceAgentDefaultSmallModel),

		apigen.Post("/v1/workspaces/{id}/config/set").
			Summary("Set a config field").
			Description("Only the TUI preferences "+strings.Join(settableConfigKeys, ", ")+" can be set; any other key answers 403.").
			Tags("config").
			PathParam("id", "Workspace ID").
			Accepts(proto.ConfigSetRequest{}).
			Fails(400, 403, 404, 500).
			Handle(c.handlePostWorkspaceConfigSet),

		apigen.Post("/v1/workspaces/{id}/config/remove").
			Summary("Remove a config field").
			Description("Only the keys config/set accepts and providers.<id>."+strings.Join(removableProviderFields, ", providers.<id>.")+" can be removed; any other key answers 403.").
			Tags("config").
			PathParam("id", "Workspace ID").
			Accepts(proto.ConfigRemoveRequest{}).
			Fails(400, 403, 404, 500).
			Handle(c.handlePostWorkspaceConfigRemove),

		apigen.Post("/v1/workspaces/{id}/config/model").
			Summary("Set the preferred model").
			Tags("config").
			PathParam("id", "Workspace ID").
			Accepts(proto.ConfigModelRequest{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceConfigModel),

		apigen.Post("/v1/workspaces/{id}/config/compact").
			Summary("Set compact mode").
			Tags("config").
			PathParam("id", "Workspace ID").
			Accepts(proto.ConfigCompactRequest{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceConfigCompact),

		apigen.Post("/v1/workspaces/{id}/config/active-router").
			Summary("Set the active model router").
			Tags("config").
			PathParam("id", "Workspace ID").
			Accepts(proto.ConfigActiveRouterRequest{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceConfigActiveRouter),

		apigen.Post("/v1/workspaces/{id}/config/provider-key").
			Summary("Set provider API key").
			Tags("config").
			PathParam("id", "Workspace ID").
			Accepts(proto.ConfigProviderKeyRequest{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceConfigProviderKey),

		apigen.Post("/v1/workspaces/{id}/config/import-copilot").
			Summary("Import Copilot credentials").
			Tags("config").
			PathParam("id", "Workspace ID").
			Responds(proto.ImportCopilotResponse{}).
			Fails(404, 500).
			Handle(c.handlePostWorkspaceConfigImportCopilot),

		apigen.Post("/v1/workspaces/{id}/config/refresh-oauth").
			Summary("Refresh OAuth token").
			Tags("config").
			PathParam("id", "Workspace ID").
			Accepts(proto.ConfigRefreshOAuthRequest{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceConfigRefreshOAuth),

		apigen.Get("/v1/workspaces/{id}/project/needs-init").
			Summary("Check if project needs initialization").
			Tags("project").
			PathParam("id", "Workspace ID").
			Responds(proto.ProjectNeedsInitResponse{}).
			Fails(404, 500).
			Handle(c.handleGetWorkspaceProjectNeedsInit),

		apigen.Post("/v1/workspaces/{id}/project/init").
			Summary("Mark project as initialized").
			Tags("project").
			PathParam("id", "Workspace ID").
			Fails(404, 500).
			Handle(c.handlePostWorkspaceProjectInit),

		apigen.Get("/v1/workspaces/{id}/project/init-prompt").
			Summary("Get project initialization prompt").
			Tags("project").
			PathParam("id", "Workspace ID").
			Responds(proto.ProjectInitPromptResponse{}).
			Fails(404, 500).
			Handle(c.handleGetWorkspaceProjectInitPrompt),

		apigen.Get("/v1/workspaces/{id}/git/branch").
			Summary("Get current Git branch").
			Tags("git").
			PathParam("id", "Workspace ID").
			Responds(proto.GitBranchResponse{}).
			Fails(404, 500).
			Handle(c.handleGetWorkspaceGitBranch),

		apigen.Get("/v1/workspaces/{id}/files").
			Summary("List or search files").
			Description("Returns the project's files and folders, as the TUI suggests them "+
				"after an @. Paths are relative to the project and use forward slashes, and "+
				"a folder's path ends in one. Ignored files are left out. With a query, the "+
				"paths that match it come back, best first; without one, all of them in order.").
			Tags("project").
			PathParam("id", "Workspace ID").
			QueryParam("query", "Text to search the paths for; the match is fuzzy and ignores case").
			QueryParam("limit", "Most paths to return; defaults to 100, at most 10000").
			Responds([]string{}).
			Fails(400, 404, 500).
			Handle(c.handleGetWorkspaceFiles),

		apigen.Get("/v1/workspaces/{id}/skills").
			Summary("List visible skills").
			Tags("skills").
			PathParam("id", "Workspace ID").
			Responds([]proto.SkillInfo{}).
			Fails(404, 500).
			Handle(c.handleGetWorkspaceSkills),

		apigen.Post("/v1/workspaces/{id}/skills/read").
			Summary("Read skill content").
			Tags("skills").
			PathParam("id", "Workspace ID").
			Accepts(proto.ReadSkillRequest{}).
			Responds(proto.ReadSkillResponse{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceSkillRead),

		apigen.Get("/v1/workspaces/{id}/commands").
			Summary("List custom commands").
			Description("Returns the custom commands kept as Markdown files in the user's and "+
				"the project's commands folders, each with an id such as user:review or "+
				"project:git:fix, its content, and its arguments (id, title, required). To run "+
				"one, put the value of each argument in place of $ID in the content, and send "+
				"the result as a prompt.").
			Tags("commands").
			PathParam("id", "Workspace ID").
			Responds([]proto.CustomCommand{}).
			Fails(404, 500).
			Handle(c.handleGetWorkspaceCommands),

		apigen.Post("/v1/workspaces/{id}/mcp/refresh-tools").
			Summary("Refresh MCP tools").
			Tags("mcp").
			PathParam("id", "Workspace ID").
			Accepts(proto.MCPNameRequest{}).
			Fails(400, 404, 409, 500).
			Handle(c.handlePostWorkspaceMCPRefreshTools),

		apigen.Post("/v1/workspaces/{id}/mcp/read-resource").
			Summary("Read MCP resource").
			Tags("mcp").
			PathParam("id", "Workspace ID").
			Accepts(proto.MCPReadResourceRequest{}).
			Fails(400, 404, 409, 500).
			Handle(c.handlePostWorkspaceMCPReadResource),

		apigen.Get("/v1/workspaces/{id}/mcp/resources").
			Summary("List MCP resources").
			Description("Returns the resources the connected MCP servers offer, keyed by server "+
				"name; a server without any is left out. Each has a uri and a name, and a title, "+
				"description and mime_type when the server gives one. With session_id, the "+
				"resources of MCP servers a client added only for other sessions are left "+
				"out. Read one with mcp/read-resource.").
			Tags("mcp").
			PathParam("id", "Workspace ID").
			QueryParam("session_id", "Session the resources are for").
			Responds(map[string][]proto.MCPResource{}).
			Fails(404, 500).
			Handle(c.handleGetWorkspaceMCPResources),

		apigen.Get("/v1/workspaces/{id}/mcp/prompts").
			Summary("Get MCP prompts").
			Description("With session_id, the prompts of MCP servers a client added only for other sessions are left out.").
			Tags("mcp").
			PathParam("id", "Workspace ID").
			QueryParam("session_id", "Session the prompts are for").
			Responds([]proto.MCPPrompt{}).
			Fails(404, 500).
			Handle(c.handleGetWorkspaceMCPPrompts),

		apigen.Put("/v1/workspaces/{id}/sessions/{sid}/mcp").
			Summary("Set a session's MCP servers").
			Description("Sets the MCP servers a client added for one session, in place of the ones it set before. "+
				"Sessions that add the same server share one copy, which stops once none of them uses it. "+
				"Only those sessions get its tools, and the servers are never written to the user's config. "+
				"An empty set releases the session's servers.").
			Tags("mcp").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			QueryParam("client_id", "Client that added the servers; they stop when it goes").
			Accepts(proto.SessionMCPRequest{}).
			Fails(400, 404, 500).
			Handle(c.handlePutWorkspaceSessionMCP),

		apigen.Put("/v1/workspaces/{id}/sessions/{sid}/context").
			Summary("Set a session's context").
			Description("Sets what a client set for one session, in place of what it set before: absolute directories "+
				"its tools read without asking, as they read the working directory, and instructions added to its "+
				"system prompt or replacing it. An empty body clears it. It is never written to the user's config.").
			Tags("sessions").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			QueryParam("client_id", "Client that set the context; it is cleared when the client goes").
			Accepts(proto.SessionContextRequest{}).
			Fails(400, 404, 500).
			Handle(c.handlePutWorkspaceSessionContext),

		apigen.Put("/v1/workspaces/{id}/sessions/{sid}/host").
			Summary("Host a session's tools").
			Description("Makes a client the host of a session's tools for what it does: \"read\" and \"write\" files, "+
				"and \"run\" commands. The session's tools then send it host_call events, which it answers with "+
				"POST host-calls/{cid}. No ops stop it hosting the session. Leaving stops it too.").
			Tags("sessions").
			PathParam("id", "Workspace ID").
			PathParam("sid", "Session ID").
			Accepts(proto.SessionHostRequest{}).
			Fails(400, 404, 500).
			Handle(c.handlePutWorkspaceSessionHost),

		apigen.Get("/v1/workspaces/{id}/prompts/pending").
			Summary("List pending prompts").
			Description("Names the permission requests and question batches still waiting for an answer.").
			Tags("permissions").
			PathParam("id", "Workspace ID").
			Responds(proto.PendingPrompts{}).
			Fails(404, 500).
			Handle(c.handleGetWorkspacePendingPrompts),

		apigen.Post("/v1/workspaces/{id}/host-calls/{cid}/output").
			Summary("Stream a host call's output").
			Description("Passes on output of a run host call that asked for it as it comes (stream), as content.").
			Tags("sessions").
			PathParam("id", "Workspace ID").
			PathParam("cid", "Host call ID").
			RequiredQueryParam("client_id", "Client ID (UUID) the call was made to").
			Accepts(proto.HostResult{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceHostOutput),

		apigen.Post("/v1/workspaces/{id}/host-calls/{cid}").
			Summary("Answer a host call").
			Tags("sessions").
			PathParam("id", "Workspace ID").
			PathParam("cid", "Host call ID").
			RequiredQueryParam("client_id", "Client ID (UUID) the call was made to").
			Accepts(proto.HostResult{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceHostCall),

		apigen.Post("/v1/workspaces/{id}/mcp/get-prompt").
			Summary("Get MCP prompt").
			Tags("mcp").
			PathParam("id", "Workspace ID").
			Accepts(proto.MCPGetPromptRequest{}).
			Responds(proto.MCPGetPromptResponse{}).
			Fails(400, 404, 409, 500).
			Handle(c.handlePostWorkspaceMCPGetPrompt),

		apigen.Get("/v1/workspaces/{id}/mcp/states").
			Summary("Get MCP client states").
			Tags("mcp").
			PathParam("id", "Workspace ID").
			Responds(map[string]proto.MCPClientInfo{}).
			Fails(404, 500).
			Handle(c.handleGetWorkspaceMCPStates),

		apigen.Get("/v1/workspaces/{id}/mcp/pending-auth").
			Summary("Get MCP servers pending OAuth").
			Tags("mcp").
			PathParam("id", "Workspace ID").
			Responds([]proto.MCPPendingAuthServer{}).
			Fails(404, 500).
			Handle(c.handleGetWorkspaceMCPPendingAuth),

		apigen.Get("/v1/workspaces/{id}/mcp/auth-url").
			Summary("Get MCP OAuth authorization URL").
			Description("Returns the current OAuth authorization URL for a named MCP "+
				"server, if a flow is in progress.").
			Tags("mcp").
			PathParam("id", "Workspace ID").
			RequiredQueryParam("name", "MCP server name").
			Responds(proto.MCPAuthResponse{}).
			Fails(400).
			Handle(c.handleGetWorkspaceMCPAuthURL),

		apigen.Post("/v1/workspaces/{id}/mcp/auth").
			Summary("Authenticate an MCP server").
			Description("Runs the OAuth flow for a named MCP server. The local browser "+
				"is suppressed on the server; the client polls pending-auth and auth-url "+
				"to surface the authorization URL. The call blocks until the flow "+
				"completes or the request context is cancelled.").
			Tags("mcp").
			PathParam("id", "Workspace ID").
			Accepts(proto.MCPNameRequest{}).
			Responds(proto.MCPAuthResponse{}).
			Fails(400, 404, 409, 500).
			Handle(c.handlePostWorkspaceMCPAuth),

		apigen.Post("/v1/workspaces/{id}/mcp/finish-auth").
			Summary("Finish an MCP login from another machine").
			Description("An MCP server's OAuth login ends by sending the browser to a "+
				"localhost address, which only a browser on the server's own machine "+
				"reaches. A client on another machine passes that address on here. The "+
				"mcp/auth call that waits for the login then returns.").
			Tags("mcp").
			PathParam("id", "Workspace ID").
			Accepts(proto.MCPFinishAuthRequest{}).
			Fails(400, 404, 409, 500).
			Handle(c.handlePostWorkspaceMCPFinishAuth),

		apigen.Post("/v1/workspaces/{id}/mcp/refresh-prompts").
			Summary("Refresh MCP prompts").
			Tags("mcp").
			PathParam("id", "Workspace ID").
			Accepts(proto.MCPNameRequest{}).
			Fails(400, 404, 409, 500).
			Handle(c.handlePostWorkspaceMCPRefreshPrompts),

		apigen.Post("/v1/workspaces/{id}/mcp/refresh-resources").
			Summary("Refresh MCP resources").
			Tags("mcp").
			PathParam("id", "Workspace ID").
			Accepts(proto.MCPNameRequest{}).
			Fails(400, 404, 409, 500).
			Handle(c.handlePostWorkspaceMCPRefreshResources),

		apigen.Post("/v1/workspaces/{id}/mcp/docker/enable").
			Summary("Enable Docker MCP").
			Tags("mcp").
			PathParam("id", "Workspace ID").
			Fails(404, 500).
			Handle(c.handlePostWorkspaceMCPEnableDocker),

		apigen.Post("/v1/workspaces/{id}/mcp/docker/disable").
			Summary("Disable Docker MCP").
			Tags("mcp").
			PathParam("id", "Workspace ID").
			Fails(404, 500).
			Handle(c.handlePostWorkspaceMCPDisableDocker),

		apigen.Get("/v1/workspaces/{id}/mcp/disabled").
			Summary("List disabled MCP servers").
			Tags("mcp").
			PathParam("id", "Workspace ID").
			Responds([]string{}).
			Fails(404, 500).
			Handle(c.handleGetWorkspaceMCPServersDisabled),

		apigen.Post("/v1/workspaces/{id}/mcp/disabled").
			Summary("Toggle an MCP server for the repository").
			Tags("mcp").
			PathParam("id", "Workspace ID").
			Accepts(proto.MCPSetServerDisabledRequest{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceMCPSetServerDisabled),

		apigen.Get("/v1/workspaces/{id}/mcp/enabled").
			Summary("List enabled-override MCP servers").
			Tags("mcp").
			PathParam("id", "Workspace ID").
			Responds([]string{}).
			Fails(404, 500).
			Handle(c.handleGetWorkspaceMCPServersEnabled),

		apigen.Post("/v1/workspaces/{id}/mcp/config-disabled").
			Summary("Toggle an MCP server in the config").
			Tags("mcp").
			PathParam("id", "Workspace ID").
			Accepts(proto.MCPSetServerDisabledRequest{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceMCPSetServerConfigDisabled),

		apigen.Post("/v1/workspaces/{id}/mcp/start").
			Summary("Start an MCP server").
			Tags("mcp").
			PathParam("id", "Workspace ID").
			Accepts(proto.MCPNameRequest{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceMCPStartServer),

		apigen.Get("/v1/workspaces/{id}/skills/disabled").
			Summary("List disabled skills").
			Tags("skills").
			PathParam("id", "Workspace ID").
			Responds([]string{}).
			Fails(404, 500).
			Handle(c.handleGetWorkspaceSkillsDisabled),

		apigen.Post("/v1/workspaces/{id}/skills/disabled").
			Summary("Toggle a skill for the repository").
			Tags("skills").
			PathParam("id", "Workspace ID").
			Accepts(proto.SkillSetDisabledRequest{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceSetSkillDisabled),

		apigen.Get("/v1/workspaces/{id}/skills/enabled").
			Summary("List enabled-override skills").
			Tags("skills").
			PathParam("id", "Workspace ID").
			Responds([]string{}).
			Fails(404, 500).
			Handle(c.handleGetWorkspaceSkillsEnabled),

		apigen.Post("/v1/workspaces/{id}/skills/config-disabled").
			Summary("Toggle a skill in the config").
			Tags("skills").
			PathParam("id", "Workspace ID").
			Accepts(proto.SkillSetDisabledRequest{}).
			Fails(400, 404, 500).
			Handle(c.handlePostWorkspaceSetSkillConfigDisabled),
	}
}
