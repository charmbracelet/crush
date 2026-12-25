package message

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/home"
	"github.com/stretchr/testify/require"
)

func TestReadAttachment(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, data, 0o644))
		return path
	}
	notes := write("notes.md", []byte("# Notes\n"))
	picture := write("a.png", []byte("\x89PNG\r\n\x1a\n"))
	write("empty.txt", nil)
	write("limit.bin", make([]byte, MaxAttachmentSize))
	write("large.bin", make([]byte, MaxAttachmentSize+1))

	got, err := ReadAttachment(dir, "notes.md")
	require.NoError(t, err)
	require.Equal(t, Attachment{FilePath: notes, FileName: "notes.md", MimeType: "text/plain; charset=utf-8", Content: []byte("# Notes\n")}, got)
	got, err = ReadAttachment("/elsewhere", picture)
	require.NoError(t, err)
	require.True(t, got.IsImage())
	for _, name := range []string{"empty.txt", "limit.bin"} {
		_, err = ReadAttachment(dir, name)
		require.NoError(t, err, name)
	}

	for path, want := range map[string]string{
		"missing":   "can't attach " + filepath.Join(dir, "missing"),
		".":         "it is not a file",
		"large.bin": "it is larger than 5 MB",
		"~/missing": "can't attach " + filepath.Join(home.Dir(), "missing"),
	} {
		_, err = ReadAttachment(dir, path)
		require.ErrorContains(t, err, want, path)
	}
}
