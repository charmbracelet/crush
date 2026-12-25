package message

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/charmbracelet/crush/internal/filepathext"
	"github.com/charmbracelet/crush/internal/home"
)

// MaxAttachmentSize is the size of the largest file that can be attached.
const MaxAttachmentSize = int64(5 * 1024 * 1024)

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

// ReadAttachment reads a file to attach to a prompt. A relative path is one
// in workingDir.
func ReadAttachment(workingDir, path string) (Attachment, error) {
	path = filepath.Clean(filepathext.SmartJoin(workingDir, home.Long(path)))
	info, err := os.Stat(path)
	if err == nil && !info.Mode().IsRegular() {
		err = errors.New("it is not a file")
	} else if err == nil && info.Size() > MaxAttachmentSize {
		err = errors.New("it is larger than 5 MB")
	}
	if err != nil {
		return Attachment{}, fmt.Errorf("can't attach %s: %w", path, err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return Attachment{}, err
	}
	return Attachment{
		FilePath: path,
		FileName: filepath.Base(path),
		MimeType: http.DetectContentType(content),
		Content:  content,
	}, nil
}
