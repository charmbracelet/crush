package model

import (
	"context"
	"log/slog"
	"time"

	"github.com/charmbracelet/crush/internal/workspace"
)

// hostOpenFiles returns a function that lists the files the host application
// has open, with the file the user is in first, for the file completions to
// list first. It asks the workspace each time it is called, and returns none
// when that fails or is slow.
func hostOpenFiles(ws workspace.Workspace) func() []string {
	return func() []string {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		hc, err := ws.HostContext(ctx)
		if err != nil {
			return nil
		}
		if hc.ActiveFile == "" {
			return hc.OpenFiles
		}
		return append([]string{hc.ActiveFile}, hc.OpenFiles...)
	}
}

// projectFiles returns a function that lists the project's files for the
// file completions, and none when that fails or is slow.
func projectFiles(ws workspace.Workspace) func() []string {
	return func() []string {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		files, err := ws.ListFiles(ctx)
		if err != nil {
			slog.Warn("Failed to list the project's files", "error", err)
		}
		return files
	}
}
