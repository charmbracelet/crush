package server

import (
	"net/http"

	"github.com/charmbracelet/crush/internal/proto"
)

// handleGetWorkspaceGitBranch returns the current Git branch of dir, or
// of the workspace's base directory when the dir query parameter is
// empty.
//
//	@Summary		Get current Git branch
//	@Tags			git
//	@Param			id	path	string	true	"Workspace ID"
//	@Param			dir	query	string	false	"Directory to inspect (defaults to the workspace base directory)"
//	@Success		200	{object}	proto.GitBranchResponse
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/git/branch [get]
func (c *controllerV1) handleGetWorkspaceGitBranch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	branch, err := c.backend.GitBranch(id, r.URL.Query().Get("dir"))
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, proto.GitBranchResponse{Branch: branch})
}
