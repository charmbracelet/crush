package server

import (
	"encoding/json"
	"net/http"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
)

// maxHostThemeBody caps a host theme request; a complete theme is a few KiB.
const maxHostThemeBody = 64 << 10

// handleGetWorkspaceTheme returns the workspace's host theme.
func (c *controllerV1) handleGetWorkspaceTheme(w http.ResponseWriter, r *http.Request) {
	st, err := c.backend.GetHostTheme(r.PathValue("id"))
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, st)
}

// handlePostWorkspaceTheme sets or, with a null theme, clears the
// workspace's host theme and responds with the resulting state. A body
// without the "theme" key is rejected rather than read as a clear, so a
// theme sent without its wrapper cannot wipe the current one.
func (c *controllerV1) handlePostWorkspaceTheme(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	r.Body = http.MaxBytesReader(w, r.Body, maxHostThemeBody)
	// The theme stays raw at first so a missing key can be told apart
	// from an explicit null. The wire shape is [proto.HostThemeRequest].
	req, ok := decodeJSON[struct {
		Theme json.RawMessage `json:"theme"`
	}](c, w, r)
	if !ok {
		return
	}
	if len(req.Theme) == 0 {
		jsonError(w, http.StatusBadRequest, `missing theme; send {"theme": null} to clear it`)
		return
	}
	var theme *proto.HostTheme
	if err := json.Unmarshal(req.Theme, &theme); err != nil {
		c.server.logError(r, "Failed to decode request", "error", err)
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}
	st, err := c.backend.SetHostTheme(id, theme)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, st)
}

// replayHostTheme writes the workspace's current host theme, if one is
// set, to a client that just attached its event stream. A client that
// starts or reconnects after the host set its theme would otherwise keep
// its own colors until the host changes theme again. It runs after the
// stream subscribed, so an update racing the attach is delivered again by
// the event loop rather than lost; clients drop the duplicate.
func (c *controllerV1) replayHostTheme(w http.ResponseWriter, r *http.Request, flusher *http.ResponseController, workspaceID string) error {
	st, err := c.backend.GetHostTheme(workspaceID)
	if err != nil || st.Theme == nil {
		return nil
	}
	return c.writeEvent(w, r, flusher, pubsub.Event[proto.HostThemeState]{
		Type:    pubsub.UpdatedEvent,
		Payload: st,
	})
}

// replayClientSessions writes the session each client of the workspace
// views to a client that just attached its event stream, so that it knows
// the sessions of the clients that were already there. It runs after the
// stream subscribed, like replayHostTheme. Both return an error only when
// the stream can no longer be written to.
func (c *controllerV1) replayClientSessions(w http.ResponseWriter, r *http.Request, flusher *http.ResponseController, workspaceID string) error {
	sessions, err := c.backend.ClientSessions(workspaceID)
	if err != nil {
		return nil
	}
	for _, s := range sessions {
		if err := c.writeEvent(w, r, flusher, pubsub.Event[proto.ClientSession]{
			Type:    pubsub.UpdatedEvent,
			Payload: s,
		}); err != nil {
			return err
		}
	}
	return nil
}

// replayPluginFailure tells a client that just attached its event stream
// which plugins of the workspace did not load.
func (c *controllerV1) replayPluginFailure(w http.ResponseWriter, r *http.Request, flusher *http.ResponseController, workspaceID string) error {
	n, failed := c.backend.PluginFailure(workspaceID)
	if !failed {
		return nil
	}
	return c.writeEvent(w, r, flusher, pubsub.Event[lua.Notify]{Type: pubsub.CreatedEvent, Payload: n})
}

// replayPendingPrompts sends a newly attached client the prompts still
// waiting for an answer, out of those it would have been sent had it been
// attached when they came up. The stream has already subscribed, so a prompt
// raised in between may arrive twice; clients drop the repeated id.
func (c *controllerV1) replayPendingPrompts(w http.ResponseWriter, r *http.Request, flusher *http.ResponseController, workspaceID, clientID string) error {
	events, err := c.backend.PendingPromptEvents(workspaceID)
	if err != nil {
		return nil
	}
	for _, ev := range events {
		if !c.deliverToClient(r.Context(), workspaceID, clientID, ev) {
			continue
		}
		if err := c.writeEvent(w, r, flusher, ev); err != nil {
			return err
		}
	}
	return nil
}
