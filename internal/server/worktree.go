package server

import (
	"encoding/json"
	"net/http"

	"github.com/charmbracelet/crush/internal/proto"
)

// handleGetWorkspaceWorktrees lists the workspace repository's Git
// worktrees.
//
//	@Summary		List worktrees
//	@Tags			worktrees
//	@Param			id	path	string	true	"Workspace ID"
//	@Success		200	{array}	proto.Worktree
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/worktrees [get]
func (c *controllerV1) handleGetWorkspaceWorktrees(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	entries, err := c.backend.ListWorktrees(r.Context(), id)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, entries)
}

// handlePostWorkspaceWorktrees creates a worktree for a branch name.
//
//	@Summary		Create a worktree
//	@Tags			worktrees
//	@Param			id	path	string	true	"Workspace ID"
//	@Success		200	{object}	proto.WorktreeCreateResponse
//	@Failure		400	{object}	proto.Error
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/worktrees [post]
func (c *controllerV1) handlePostWorkspaceWorktrees(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	var req proto.WorktreeCreateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		c.server.logError(r, "Failed to decode request", "error", err)
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}

	dir, err := c.backend.CreateWorktree(r.Context(), id, req.Name)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, proto.WorktreeCreateResponse{Directory: dir})
}

// handleDeleteWorkspaceWorktrees removes a worktree.
//
//	@Summary		Remove a worktree
//	@Tags			worktrees
//	@Param			id		path	string	true	"Workspace ID"
//	@Param			path	query	string	true	"Worktree directory"
//	@Param			force	query	bool	false	"Remove even if dirty"
//	@Success		200
//	@Failure		400	{object}	proto.Error
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/worktrees [delete]
func (c *controllerV1) handleDeleteWorkspaceWorktrees(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	dir := r.URL.Query().Get("path")
	if dir == "" {
		jsonError(w, http.StatusBadRequest, "missing worktree path")
		return
	}
	force := r.URL.Query().Get("force") == "true"
	if err := c.backend.RemoveWorktree(r.Context(), id, dir, force); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}
