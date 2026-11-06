package agent

import (
	"context"
	"fmt"

	"github.com/charmbracelet/crush/internal/message"
)

// restoreSessionForPrompt runs inside the coordinator's activity reservation,
// so archiving cannot race between restoration and starting the turn.
func (c *coordinator) restoreSessionForPrompt(ctx context.Context, id, prompt string, attachments []message.Attachment) error {
	if err := ValidateCall(SessionAgentCall{SessionID: id, Prompt: prompt, Attachments: attachments}); err != nil {
		return err
	}
	sess, err := c.sessions.Get(ctx, id)
	if err != nil {
		return fmt.Errorf("read session before sending: %w", err)
	}
	if !sess.Archived {
		return nil
	}
	if _, err := c.sessions.SetArchived(ctx, id, false); err != nil {
		return fmt.Errorf("restore session before sending: %w", err)
	}
	return nil
}
