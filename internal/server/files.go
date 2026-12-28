package server

import (
	"net/http"
	"strconv"

	"github.com/charmbracelet/crush/internal/proto"
)

// defaultFilesLimit is how many paths a request without a limit gets.
const defaultFilesLimit = 100

// handleGetWorkspaceFiles lists the project's files and folders, or searches
// them.
func (c *controllerV1) handleGetWorkspaceFiles(w http.ResponseWriter, r *http.Request) {
	params := r.URL.Query()
	limit := defaultFilesLimit
	if v := params.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			jsonError(w, http.StatusBadRequest, "limit must be a positive integer")
			return
		}
		limit = min(n, proto.MaxListedFiles)
	}
	files, err := c.backend.ListFiles(r.PathValue("id"), params.Get("query"), limit)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, files)
}
