package mcp

import (
	"bytes"
	"encoding/base64"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

func TestEnsureRawBytes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		input    []byte
		wantData []byte
	}{
		{
			name:     "already base64 encoded",
			input:    []byte("SGVsbG8gV29ybGQh"), // "Hello World!" in base64
			wantData: []byte("Hello World!"),
		},
		{
			name:     "raw binary data (PNG header)",
			input:    []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A},
			wantData: []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A},
		},
		{
			name:     "raw binary with high bytes",
			input:    []byte{0xFF, 0xD8, 0xFF, 0xE0}, // JPEG header
			wantData: []byte{0xFF, 0xD8, 0xFF, 0xE0},
		},
		{
			name:     "empty data",
			input:    []byte{},
			wantData: []byte{},
		},
		{
			name:     "base64 with padding",
			input:    []byte("YQ=="), // "a" in base64
			wantData: []byte("a"),
		},
		{
			name:     "base64 without padding",
			input:    []byte("YQ"),
			wantData: []byte("a"),
		},
		{
			name:     "base64 with whitespace",
			input:    []byte("U0dWc2JHOGdWMjl5YkdRaA==\n"),
			wantData: []byte("SGVsbG8gV29ybGQh"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			result := ensureRawBytes(tt.input)
			require.Equal(t, tt.wantData, result)

			if len(result) > 0 && !bytes.Equal(result, tt.input) {
				reEncoded := base64.StdEncoding.EncodeToString(result)
				_, err := base64.StdEncoding.DecodeString(reEncoded)
				require.NoError(t, err, "re-encoded result should be valid base64")
			}
		})
	}
}

func TestToolResultFromCallContent(t *testing.T) {
	t.Parallel()

	t.Run("text and image blocks keep their existing shape", func(t *testing.T) {
		t.Parallel()

		result := toolResultFromCall(&mcp.CallToolResult{Content: []mcp.Content{
			&mcp.TextContent{Text: "first"},
			&mcp.TextContent{Text: "second"},
			&mcp.ImageContent{Data: []byte{0x89, 0x50, 0x4E, 0x47}, MIMEType: "image/png"},
		}})
		require.Equal(t, "image", result.Type)
		require.Equal(t, "first\nsecond", result.Content)
		require.Equal(t, "image/png", result.MediaType)
		require.Equal(t, []byte{0x89, 0x50, 0x4E, 0x47}, result.Data)
	})

	// Regression test for #3846: an embedded resource fell through to the
	// `%v` default and reached the model as "&{0x1399715f00a0 map[] <nil>}".
	t.Run("embedded text resource contributes its text", func(t *testing.T) {
		t.Parallel()

		result := toolResultFromCall(&mcp.CallToolResult{Content: []mcp.Content{
			&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{
				URI:  "qmd://notes/brief.md",
				Text: "# Brief\nthe body",
			}},
		}})
		require.Equal(t, "text", result.Type)
		require.Equal(t, "# Brief\nthe body", result.Content)
	})

	t.Run("embedded text resource joins surrounding text", func(t *testing.T) {
		t.Parallel()

		result := toolResultFromCall(&mcp.CallToolResult{Content: []mcp.Content{
			&mcp.TextContent{Text: "before"},
			&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "file:///a", Text: "body"}},
			&mcp.TextContent{Text: "after"},
		}})
		require.Equal(t, "before\nbody\nafter", result.Content)
	})

	t.Run("image resource is returned as image data", func(t *testing.T) {
		t.Parallel()

		result := toolResultFromCall(&mcp.CallToolResult{Content: []mcp.Content{
			&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{
				URI:      "file:///shot.png",
				MIMEType: "image/png",
				Blob:     []byte{0x89, 0x50, 0x4E, 0x47},
			}},
		}})
		require.Equal(t, "image", result.Type)
		require.Equal(t, "image/png", result.MediaType)
		require.Equal(t, []byte{0x89, 0x50, 0x4E, 0x47}, result.Data)
	})

	t.Run("audio resource is returned as media data", func(t *testing.T) {
		t.Parallel()

		result := toolResultFromCall(&mcp.CallToolResult{Content: []mcp.Content{
			&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{
				URI:      "file:///clip.mp3",
				MIMEType: "audio/mpeg",
				Blob:     []byte{0xFF, 0xD8, 0xFF, 0xE0},
			}},
		}})
		require.Equal(t, "media", result.Type)
		require.Equal(t, "audio/mpeg", result.MediaType)
		require.Equal(t, []byte{0xFF, 0xD8, 0xFF, 0xE0}, result.Data)
	})

	t.Run("other blob resources describe what was left out", func(t *testing.T) {
		t.Parallel()

		result := toolResultFromCall(&mcp.CallToolResult{Content: []mcp.Content{
			&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{
				URI:      "file:///doc.pdf",
				MIMEType: "application/pdf",
				Blob:     []byte("%PDF\x00"),
			}},
		}})
		require.Equal(t, "text", result.Type)
		require.Equal(t, "[binary resource file:///doc.pdf, application/pdf, 5 bytes omitted]", result.Content)
	})

	t.Run("empty resource is described, not stringified", func(t *testing.T) {
		t.Parallel()

		result := toolResultFromCall(&mcp.CallToolResult{Content: []mcp.Content{&mcp.EmbeddedResource{}}})
		require.Equal(t, "text", result.Type)
		require.Equal(t, "[empty resource]", result.Content)

		result = toolResultFromCall(&mcp.CallToolResult{Content: []mcp.Content{
			&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "file:///empty.md"}},
		}})
		require.Equal(t, "[empty resource file:///empty.md]", result.Content)
	})

	t.Run("resource link names its target", func(t *testing.T) {
		t.Parallel()

		result := toolResultFromCall(&mcp.CallToolResult{Content: []mcp.Content{
			&mcp.ResourceLink{URI: "file:///data.csv", Name: "data"},
		}})
		require.Equal(t, "text", result.Type)
		require.Equal(t, "[resource link: data (file:///data.csv)]", result.Content)

		result = toolResultFromCall(&mcp.CallToolResult{Content: []mcp.Content{
			&mcp.ResourceLink{URI: "file:///data.csv"},
		}})
		require.Equal(t, "[resource link: file:///data.csv]", result.Content)
	})

	t.Run("text blob is read, not described", func(t *testing.T) {
		t.Parallel()

		result := toolResultFromCall(&mcp.CallToolResult{Content: []mcp.Content{
			&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{
				URI: "file:///a.json", MIMEType: "application/json", Blob: []byte(`{"a":1}`),
			}},
		}})
		require.Equal(t, `{"a":1}`, result.Content)
	})
}

// Providers reject other image formats, and mislabelled ones, on every
// request that carries them.
func TestToolResultFromCallImageTypes(t *testing.T) {
	t.Parallel()

	const svg = "<svg xmlns='http://www.w3.org/2000/svg'/>"
	jpeg := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F'}
	for name, tt := range map[string]struct {
		block mcp.Content
		want  ToolResult
	}{
		"svg image":      {&mcp.ImageContent{Data: []byte(svg), MIMEType: "image/svg+xml"}, ToolResult{Type: "text", Content: svg}},
		"svg resource":   {&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{MIMEType: "image/svg+xml", Blob: []byte(svg)}}, ToolResult{Type: "text", Content: svg}},
		"bitmap":         {&mcp.ImageContent{Data: []byte("BM\x00\xff"), MIMEType: "image/bmp"}, ToolResult{Type: "text", Content: "[binary resource unnamed, image/bmp, 4 bytes omitted]"}},
		"mislabelled":    {&mcp.ImageContent{Data: jpeg, MIMEType: "image/png"}, ToolResult{Type: "image", Data: jpeg, MediaType: "image/jpeg"}},
		"alias resource": {&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{MIMEType: "image/jpg", Blob: jpeg}}, ToolResult{Type: "image", Data: jpeg, MediaType: "image/jpeg"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, toolResultFromCall(&mcp.CallToolResult{Content: []mcp.Content{tt.block}}))
		})
	}
}

func TestToolResultFromCallStructuredContent(t *testing.T) {
	t.Parallel()

	structured := map[string]any{"count": 2}
	only := toolResultFromCall(&mcp.CallToolResult{StructuredContent: structured})
	require.Equal(t, `{"count":2}`, only.Content)

	both := toolResultFromCall(&mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: "two"}}, StructuredContent: structured,
	})
	require.Equal(t, "two", both.Content)
}

func TestToolResultFromCallCountsWhatItDrops(t *testing.T) {
	t.Parallel()

	png := &mcp.ImageContent{Data: []byte("\x89PNG\r\n\x1a\n"), MIMEType: "image/png"}
	const note = "[only 1 of the 2 images and audio clips in this result is shown]"

	got := toolResultFromCall(&mcp.CallToolResult{Content: []mcp.Content{png, png}})
	require.Equal(t, note, got.Content)
	require.NotEmpty(t, got.Data)
	got = toolResultFromCall(&mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "before and after"}, png, png}})
	require.Equal(t, "before and after\n"+note, got.Content)
	require.Empty(t, toolResultFromCall(&mcp.CallToolResult{Content: []mcp.Content{png}}).Content)
}
