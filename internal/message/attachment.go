package message

import (
	"cmp"
	"slices"
	"strings"
)

type Attachment struct {
	FilePath string
	FileName string
	MimeType string
	Content  []byte
}

func (a Attachment) IsText() bool     { return strings.HasPrefix(a.MimeType, "text/") }
func (a Attachment) IsImage() bool    { return strings.HasPrefix(a.MimeType, "image/") }
func (a Attachment) IsAudio() bool    { return strings.HasPrefix(a.MimeType, "audio/") }
func (a Attachment) IsMarkdown() bool { return a.MimeType == "text/markdown" }

// ContainsTextAttachment returns true if any of the attachments is a text attachment.
func ContainsTextAttachment(attachments []Attachment) bool {
	return slices.ContainsFunc(attachments, func(a Attachment) bool {
		return a.IsText()
	})
}

// QueuedLabel is how a waiting prompt reads in a list: its text, or the names
// of its attachments when it has none, as a skill sent by itself does.
func QueuedLabel(prompt string, attachments []Attachment) string {
	if strings.TrimSpace(prompt) != "" {
		return prompt
	}
	names := make([]string, len(attachments))
	for i, a := range attachments {
		names[i] = cmp.Or(a.FileName, a.FilePath)
	}
	return strings.Join(names, ", ")
}
