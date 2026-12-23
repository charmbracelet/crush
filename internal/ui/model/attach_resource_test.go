package model

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/completions"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/charmbracelet/crush/internal/workspace"
)

func TestAttachResource(t *testing.T) {
	m, _ := newQueueUI(t)
	item := completions.ResourceCompletionValue{URI: "docs://all", MIMEType: "text/markdown"}

	batch, ok := m.attachResource(item, "docs", []workspace.MCPResourceContents{
		{URI: "docs://a", Text: "one"},
		{URI: "docs://empty"},
		{URI: "docs://b", MIMEType: "application/json", Blob: []byte("{}")},
	}).(tea.BatchMsg)
	require.True(t, ok)
	require.Len(t, batch, 2)
	require.Equal(t, message.Attachment{FilePath: "docs://a", FileName: "docs", MimeType: "text/markdown", Content: []byte("one")}, batch[0]())
	require.Equal(t, message.Attachment{FilePath: "docs://b", FileName: "docs", MimeType: "application/json", Content: []byte("{}")}, batch[1]())

	require.IsType(t, util.InfoMsg{}, m.attachResource(item, "docs", nil))
}
