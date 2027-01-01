package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/stringext"
)

// Refusals tells the user of a non-interactive run which commands were
// refused, since the answer on stdout need not mention them. It reads the
// stored messages, because events can still be queued when a run ends.
type Refusals struct {
	sessionID string
	list      func(ctx context.Context, sessionID string) ([]message.Message, error)
	seen      map[string]bool // IDs of messages reported, or from before the run.
}

// NewRefusals returns the refusals of a run that is about to start in the
// given session. Those already stored in a continued session do not count.
func NewRefusals(ctx context.Context, sessionID string, continued bool, list func(ctx context.Context, sessionID string) ([]message.Message, error)) (*Refusals, error) {
	r := &Refusals{sessionID: sessionID, list: list, seen: make(map[string]bool)}
	if !continued {
		return r, nil
	}
	msgs, err := list(ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("failed to list session messages: %w", err)
	}
	for _, msg := range msgs {
		r.seen[msg.ID] = true
	}
	return r, nil
}

// Print writes one line per command refused since the run started, to its
// agent or a subagent. It also works once ctx is cancelled.
func (r *Refusals) Print(ctx context.Context, w io.Writer) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	r.print(ctx, w, r.sessionID)
}

func (r *Refusals) print(ctx context.Context, w io.Writer, sessionID string) {
	msgs, err := r.list(ctx, sessionID)
	if err != nil {
		slog.Warn("Could not check the run for refused commands", "session_id", sessionID, "error", err)
		return
	}
	for _, msg := range msgs {
		if r.seen[msg.ID] {
			continue
		}
		// The provider picks the call IDs, so one could lead back here.
		r.seen[msg.ID] = true
		for _, result := range msg.ToolResults() {
			var meta tools.BashResponseMetadata
			if json.Unmarshal([]byte(result.Metadata), &meta) == nil && meta.Refused != "" {
				fmt.Fprintf(w, "warn: refused a command: %s. See `crush run --help` for how to allow it.\n", stringext.Printable(meta.Refused))
			}
		}
		for _, call := range msg.ToolCalls() {
			if call.Name == agent.AgentToolName || call.Name == agent.AgentDispatchToolName {
				// See session.Service.CreateAgentToolSessionID.
				r.print(ctx, w, msg.ID+"$$"+call.ID)
			}
		}
	}
}
