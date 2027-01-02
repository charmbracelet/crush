package app

import (
	"context"
	"slices"
)

// SessionsNeedingUser returns the top-level sessions with a permission request
// or question that waits for an answer, their subagents' included.
func (app *App) SessionsNeedingUser(ctx context.Context) []string {
	var ids []string
	add := func(id string) {
		// On error this is the session that asked, which is the best guess.
		root, _ := app.SessionRoots.Resolve(ctx, app.Sessions, id)
		if root != "" && !slices.Contains(ids, root) {
			ids = append(ids, root)
		}
	}
	if app.Permissions != nil {
		for _, req := range app.Permissions.ActiveRequests() {
			add(req.SessionID)
		}
	}
	if app.Questions != nil {
		for _, req := range app.Questions.Pending() {
			add(req.SessionID)
		}
	}
	return ids
}
