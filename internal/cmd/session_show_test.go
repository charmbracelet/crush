package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// Not parallel: it replaces os.Stdout.
func TestOutputSessionHuman_InlineCodeIsPaddedWithPlainSpaces(t *testing.T) {
	out, err := os.Create(filepath.Join(t.TempDir(), "out"))
	require.NoError(t, err)
	defer out.Close()
	stdout := os.Stdout
	os.Stdout = out
	defer func() { os.Stdout = stdout }()

	msg := &message.Message{
		ID:   "m1",
		Role: message.Assistant,
		Parts: []message.ContentPart{
			message.TextContent{Text: "open `dir/example.js` now"},
			message.Finish{Reason: message.FinishReasonEndTurn},
		},
	}
	require.NoError(t, outputSessionHuman(t.Context(), &config.Config{}, session.Session{ID: "s1"}, []*message.Message{msg}))

	data, err := os.ReadFile(out.Name())
	require.NoError(t, err)
	content := ansi.Strip(string(data))
	require.Contains(t, content, "open  dir/example.js  now")
	require.NotContains(t, content, styles.CodespanPadding)
}

func TestOutputSessionJSON_Card(t *testing.T) {
	t.Parallel()

	msg := &message.Message{ID: "m1", Role: message.Plugin, Parts: []message.ContentPart{
		message.Card{Kind: "demo/deploy", Data: json.RawMessage(`{"name":"web"}`)},
	}}
	var out bytes.Buffer
	require.NoError(t, outputSessionJSON(&out, session.Session{ID: "s1"}, []*message.Message{msg}))
	require.Contains(t, out.String(), `"role":"plugin"`)
	require.Contains(t, out.String(), `"parts":[{"type":"card","kind":"demo/deploy","data":{"name":"web"}}]`)
}
