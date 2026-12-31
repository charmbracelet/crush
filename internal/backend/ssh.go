package backend

import (
	"github.com/charmbracelet/crush/internal/proto"
)

// AnswerSSH answers the workspace's pending SSH prompt, reporting false when it has no such prompt.
func (b *Backend) AnswerSSH(workspaceID string, req proto.SSHAnswer) (bool, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return false, err
	}
	ssh, _ := ws.credentialPrompts()
	return ssh.Respond(req.RequestID, req.Secret), nil
}

// CancelSSH dismisses the workspace's pending SSH prompt, reporting false when it has no such prompt.
func (b *Backend) CancelSSH(workspaceID string, req proto.SSHCancel) (bool, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return false, err
	}
	ssh, _ := ws.credentialPrompts()
	return ssh.Cancel(req.RequestID), nil
}
