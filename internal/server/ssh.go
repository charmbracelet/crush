package server

import (
	"net/http"

	"github.com/charmbracelet/crush/internal/proto"
)

// handlePostWorkspaceSSHAnswer resolves the pending integrated SSH
// prompt with the user's secret.
//
//	@Summary		Answer SSH prompt
//	@Tags			ssh
//	@Param			id		path	string				true	"Workspace ID"
//	@Param			request	body	proto.SSHAnswer	true	"SSH answer"
//	@Success		200	{object}	proto.SSHResponse
//	@Failure		400	{object}	proto.Error
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/ssh/answer [post]
func (c *controllerV1) handlePostWorkspaceSSHAnswer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.SSHAnswer](c, w, r)
	if !ok {
		return
	}

	resolved, err := c.backend.AnswerSSH(id, req)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, proto.SSHResponse{Resolved: resolved})
}

// handlePostWorkspaceSSHCancel dismisses the pending integrated SSH
// prompt for a workspace.
//
//	@Summary		Cancel SSH prompt
//	@Tags			ssh
//	@Param			id		path	string				true	"Workspace ID"
//	@Param			request	body	proto.SSHCancel	true	"SSH cancel"
//	@Success		200	{object}	proto.SSHResponse
//	@Failure		400	{object}	proto.Error
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/ssh/cancel [post]
func (c *controllerV1) handlePostWorkspaceSSHCancel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.SSHCancel](c, w, r)
	if !ok {
		return
	}

	cancelled, err := c.backend.CancelSSH(id, req)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, proto.SSHResponse{Resolved: cancelled})
}
