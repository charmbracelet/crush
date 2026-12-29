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

// QueuedPrompt is a prompt waiting for the agent, as a list shows it.
type QueuedPrompt struct {
	Text        string             `json:"text"`
	Attachments []QueuedAttachment `json:"attachments,omitempty"`
}

// QueuedAttachment names a file or skill sent with a waiting prompt.
type QueuedAttachment struct {
	Name     string `json:"name"`
	MimeType string `json:"mime_type"`
}

// NewQueuedPrompt describes a prompt without the attachments' content.
func NewQueuedPrompt(prompt string, attachments []Attachment) QueuedPrompt {
	queued := QueuedPrompt{Text: prompt}
	for _, a := range attachments {
		queued.Attachments = append(queued.Attachments, QueuedAttachment{Name: cmp.Or(a.FileName, a.FilePath), MimeType: a.MimeType})
	}
	return queued
}

// Label is the prompt as plain text: what it says, or the names of its
// attachments when it says nothing, as a skill sent by itself does.
func (p QueuedPrompt) Label() string {
	if strings.TrimSpace(p.Text) != "" {
		return p.Text
	}
	names := make([]string, len(p.Attachments))
	for i, a := range p.Attachments {
		names[i] = a.Name
	}
	return strings.Join(names, ", ")
}

// Equal reports whether two prompts look the same in a list.
func (p QueuedPrompt) Equal(other QueuedPrompt) bool {
	return p.Text == other.Text && slices.Equal(p.Attachments, other.Attachments)
}
