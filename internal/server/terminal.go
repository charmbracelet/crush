package server

import (
	"net/http"
	"strconv"
	"time"

	"github.com/charmbracelet/crush/internal/proto"
)

// handlePostWorkspaceTerminalResult resolves a terminal call the agent
// forwarded to the calling client with the result of running it there.
//
//	@Summary		Answer terminal call
//	@Tags			terminal
//	@Param			id			path	string					true	"Workspace ID"
//	@Param			client_id	query	string					true	"Client ID"
//	@Param			request		body	proto.TerminalResult	true	"Terminal result"
//	@Success		200	{object}	proto.TerminalResponse
//	@Failure		400	{object}	proto.Error
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/terminal/result [post]
func (c *controllerV1) handlePostWorkspaceTerminalResult(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	clientID, ok := c.requireClientID(w, r)
	if !ok {
		return
	}

	req, ok := decodeJSON[proto.TerminalResult](c, w, r)
	if !ok {
		return
	}

	resolved, err := c.backend.RespondTerminal(id, clientID, req)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, proto.TerminalResponse{Resolved: resolved})
}

// handlePostWorkspaceAgentSessionShellRecord stores a shell command the
// user ran on the client's machine as a message in the session.
//
//	@Summary		Record shell command
//	@Tags			agent
//	@Param			id		path	string						true	"Workspace ID"
//	@Param			sid		path	string						true	"Session ID"
//	@Param			request	body	proto.ShellCommandRecord	true	"Shell command"
//	@Success		200
//	@Failure		400	{object}	proto.Error
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/agent/sessions/{sid}/shell/record [post]
func (c *controllerV1) handlePostWorkspaceAgentSessionShellRecord(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")

	req, ok := decodeJSON[proto.ShellCommandRecord](c, w, r)
	if !ok {
		return
	}

	if err := c.backend.RecordShellCommand(r.Context(), id, sid, req); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handleGetWorkspaceTerminals lists the terminals the server runs for the
// workspace's terminal viewers.
//
//	@Summary		List hosted terminals
//	@Tags			terminal
//	@Param			id	path		string	true	"Workspace ID"
//	@Success		200	{array}		proto.Terminal
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/terminals [get]
func (c *controllerV1) handleGetWorkspaceTerminals(w http.ResponseWriter, r *http.Request) {
	terminals, err := c.backend.ListTerminals(r.PathValue("id"))
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, terminals)
}

// handlePostWorkspaceTerminals opens a terminal of the user.
//
//	@Summary		Open terminal
//	@Tags			terminal
//	@Param			id		path		string				true	"Workspace ID"
//	@Param			request	body		proto.TerminalOpen	true	"What to open"
//	@Success		200		{object}	proto.Terminal
//	@Failure		400		{object}	proto.Error
//	@Failure		404		{object}	proto.Error
//	@Failure		409		{object}	proto.Error
//	@Failure		500		{object}	proto.Error
//	@Router			/workspaces/{id}/terminals [post]
func (c *controllerV1) handlePostWorkspaceTerminals(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeJSON[proto.TerminalOpen](c, w, r)
	if !ok {
		return
	}
	opened, err := c.backend.OpenTerminal(r.Context(), r.PathValue("id"), req)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, opened)
}

// handleGetWorkspaceTerminalScreen returns what a hosted terminal shows,
// after waiting for a change when asked to.
//
//	@Summary		Get hosted terminal screen
//	@Tags			terminal
//	@Param			id		path		string	true	"Workspace ID"
//	@Param			tid		path		string	true	"Terminal ID"
//	@Param			after	query		integer	false	"Wait for a version after this one"
//	@Param			wait	query		integer	false	"Seconds to wait for it, at most 30"
//	@Success		200		{object}	proto.TerminalScreen
//	@Failure		400		{object}	proto.Error
//	@Failure		404		{object}	proto.Error
//	@Failure		500		{object}	proto.Error
//	@Router			/workspaces/{id}/terminals/{tid}/screen [get]
func (c *controllerV1) handleGetWorkspaceTerminalScreen(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	var after uint64
	var wait time.Duration
	if raw := query.Get("after"); raw != "" {
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			jsonError(w, http.StatusBadRequest, "after must be a version number")
			return
		}
		after = v
	}
	if raw := query.Get("wait"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			jsonError(w, http.StatusBadRequest, "wait must be a number of seconds")
			return
		}
		wait = time.Duration(v) * time.Second
	}
	screen, err := c.backend.TerminalScreen(r.Context(), r.PathValue("id"), r.PathValue("tid"), after, wait)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, screen)
}

// handleGetWorkspaceTerminalHistory returns every line a hosted terminal still
// has.
//
//	@Summary		Get hosted terminal history
//	@Tags			terminal
//	@Param			id	path		string	true	"Workspace ID"
//	@Param			tid	path		string	true	"Terminal ID"
//	@Success		200	{object}	proto.TerminalHistory
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/terminals/{tid}/history [get]
func (c *controllerV1) handleGetWorkspaceTerminalHistory(w http.ResponseWriter, r *http.Request) {
	history, err := c.backend.TerminalHistory(r.PathValue("id"), r.PathValue("tid"))
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, history)
}

// handlePostWorkspaceTerminalInput types into a hosted terminal whose
// keyboard the user holds.
//
//	@Summary		Type into hosted terminal
//	@Tags			terminal
//	@Param			id		path	string				true	"Workspace ID"
//	@Param			tid		path	string				true	"Terminal ID"
//	@Param			request	body	proto.TerminalInput	true	"Input"
//	@Success		200
//	@Failure		400	{object}	proto.Error
//	@Failure		404	{object}	proto.Error
//	@Failure		409	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/terminals/{tid}/input [post]
func (c *controllerV1) handlePostWorkspaceTerminalInput(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeJSON[proto.TerminalInput](c, w, r)
	if !ok {
		return
	}
	if err := c.backend.TerminalInput(r.PathValue("id"), r.PathValue("tid"), req); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceTerminalResize sizes a hosted terminal to the client
// showing it.
//
//	@Summary		Resize hosted terminal
//	@Tags			terminal
//	@Param			id		path	string					true	"Workspace ID"
//	@Param			tid		path	string					true	"Terminal ID"
//	@Param			request	body	proto.TerminalResize	true	"Size"
//	@Success		200
//	@Failure		400	{object}	proto.Error
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/terminals/{tid}/resize [post]
func (c *controllerV1) handlePostWorkspaceTerminalResize(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeJSON[proto.TerminalResize](c, w, r)
	if !ok {
		return
	}
	if err := c.backend.ResizeTerminal(r.PathValue("id"), r.PathValue("tid"), req); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceTerminalControl hands a hosted terminal's keyboard to
// the agent or the user, or ends its program.
//
//	@Summary		Control hosted terminal
//	@Tags			terminal
//	@Param			id		path	string					true	"Workspace ID"
//	@Param			tid		path	string					true	"Terminal ID"
//	@Param			request	body	proto.TerminalControl	true	"Action"
//	@Success		200
//	@Failure		400	{object}	proto.Error
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/terminals/{tid}/control [post]
func (c *controllerV1) handlePostWorkspaceTerminalControl(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeJSON[proto.TerminalControl](c, w, r)
	if !ok {
		return
	}
	if err := c.backend.ControlTerminal(r.PathValue("id"), r.PathValue("tid"), req); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}
