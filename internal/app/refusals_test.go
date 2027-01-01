package app

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

func TestRefusals(t *testing.T) {
	t.Parallel()
	refused := func(id, name string) message.Message {
		return message.Message{ID: id, Role: message.Tool, Parts: []message.ContentPart{
			message.ToolResult{Metadata: `{"refused":"` + name + ` is a dangerous command"}`},
		}}
	}
	stored := map[string][]message.Message{"run": {refused("m1", "wget")}}
	list := func(ctx context.Context, sessionID string) ([]message.Message, error) {
		return stored[sessionID], ctx.Err()
	}
	ctx, cancel := context.WithCancel(t.Context())
	r, err := NewRefusals(ctx, "run", true, list)
	require.NoError(t, err)

	stored["run"] = append(stored["run"],
		refused("m2", "curl"),
		message.Message{ID: "m3", Parts: []message.ContentPart{message.ToolCall{ID: "c", Name: agent.AgentToolName}, message.ToolCall{ID: "d", Name: agent.AgentDispatchToolName}}},
		message.Message{ID: "m4", Parts: []message.ContentPart{message.ToolResult{Metadata: `{"description":"ran"}`}, message.ToolResult{}}},
	)
	stored["m3$$c"] = []message.Message{refused("m5", "ssh")}
	stored["m3$$d"] = []message.Message{refused("m7", "sudo")}
	stored["other"] = []message.Message{refused("m6", "scp")}
	cancel() // An interrupted run reports them too.

	var out bytes.Buffer
	r.Print(ctx, &out)
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	require.Len(t, lines, 3, "earlier refusals and other sessions do not count")
	require.Contains(t, lines[0], "curl is a dangerous command")
	require.Contains(t, lines[1], "ssh is a dangerous command")
	require.Contains(t, lines[2], "sudo is a dangerous command")

	// A call ID that leads back to the run does not make it loop.
	stored["run"] = append(stored["run"], refused("m8", "nc"),
		message.Message{ID: "m9", Parts: []message.ContentPart{message.ToolCall{ID: "loop", Name: agent.AgentToolName}}})
	reads := 0
	r, err = NewRefusals(t.Context(), "run", false, func(_ context.Context, sessionID string) ([]message.Message, error) {
		if reads++; reads > 20 {
			return nil, errors.New("looping")
		}
		if sessionID == "m9$$loop" {
			sessionID = "run"
		}
		return stored[sessionID], nil
	})
	require.NoError(t, err)
	out.Reset()
	r.Print(t.Context(), &out)
	require.Equal(t, 1, strings.Count(out.String(), "nc is a dangerous command"))

	_, err = NewRefusals(t.Context(), "run", true, func(context.Context, string) ([]message.Message, error) {
		return nil, errors.New("gone")
	})
	require.Error(t, err, "earlier refusals would be reported as new")
}
