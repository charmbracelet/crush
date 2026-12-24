package backend

import (
	"github.com/charmbracelet/crush/internal/proto"
)

// AnswerPinentry answers the workspace's pending GPG prompt, reporting false when it has no such prompt.
func (b *Backend) AnswerPinentry(workspaceID string, req proto.PinentryAnswer) (bool, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return false, err
	}
	_, gpg := ws.credentialPrompts()
	return gpg.Respond(req.RequestID, req.Secret), nil
}

// CancelPinentry dismisses the workspace's pending GPG prompt, reporting false when it has no such prompt.
func (b *Backend) CancelPinentry(workspaceID string, req proto.PinentryCancel) (bool, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return false, err
	}
	_, gpg := ws.credentialPrompts()
	return gpg.Cancel(req.RequestID), nil
}
