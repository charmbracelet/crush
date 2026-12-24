package backend

import (
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/ui/completions"
)

// ListFiles returns up to limit of the project's files and folders, as
// [fsext.ListFiles] does: those that match query, best first, or all of them
// in order when it is empty. They are the ones the TUI suggests after an @.
func (b *Backend) ListFiles(workspaceID, query string, limit int) ([]string, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	depth, items := ws.Cfg.Config().Options.TUI.Completions.Limits()
	files, err := fsext.ListFiles(ws.Cfg.WorkingDir(), depth, items)
	if err != nil {
		return nil, err
	}
	if query != "" {
		files = completions.Match(query, files)
	}
	return files[:min(len(files), limit)], nil
}
