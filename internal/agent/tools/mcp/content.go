package mcp

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/crush/internal/imagetype"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The values of [ToolResult.Type].
const (
	textKind  = "text"
	imageKind = "image"
	mediaKind = "media"
)

// toolResultFromCall folds the content blocks of an MCP reply into the one
// result Crush carries, keeping at most one image and one audio payload.
func toolResultFromCall(result *mcp.CallToolResult) ToolResult {
	var text []string
	var image, audio mediaPayload
	sent := 0
	for _, block := range result.Content {
		kind, data, mimeType := blockMedia(block)
		if len(data) > 0 {
			sent++
		}
		switch kind {
		case imageKind:
			image.offer(data, mimeType)
		case mediaKind:
			audio.offer(data, mimeType)
		default:
			text = append(text, blockText(block))
		}
	}

	// Servers should repeat structured content as text, but not all do.
	if len(result.Content) == 0 && result.StructuredContent != nil {
		if data, err := json.Marshal(result.StructuredContent); err == nil {
			text = append(text, string(data))
		}
	}

	out := ToolResult{Type: textKind, Content: strings.Join(text, "\n"), IsError: result.IsError}
	switch {
	case image.seen && (len(image.data) > 0 || !audio.seen):
		out.Type, out.Data, out.MediaType = imageKind, image.data, image.mimeType
	case audio.seen:
		out.Type, out.Data, out.MediaType = mediaKind, audio.data, audio.mimeType
	}
	if sent > 1 {
		out.Content = strings.TrimPrefix(fmt.Sprintf("%s\n[only 1 of the %d images and audio clips in this result is shown]", out.Content, sent), "\n")
	}
	return out
}

// mediaPayload keeps the first non-empty payload offered, or the first one
// if they are all empty.
type mediaPayload struct {
	data     []byte
	mimeType string
	seen     bool
}

func (m *mediaPayload) offer(data []byte, mimeType string) {
	if m.seen && len(m.data) > 0 {
		return
	}
	*m = mediaPayload{data: data, mimeType: mimeType, seen: true}
}

// blockMedia returns the payload of an image or audio block. Any other block
// is textKind, including images no provider accepts: one in the history would
// fail every later request.
func blockMedia(block mcp.Content) (kind string, data []byte, mimeType string) {
	switch b := block.(type) {
	case *mcp.ImageContent:
		data = ensureRawBytes(b.Data)
		if mimeType = imagetype.Detect(data, b.MIMEType); mimeType != "" {
			return imageKind, data, mimeType
		}
	case *mcp.AudioContent:
		return mediaKind, ensureRawBytes(b.Data), b.MIMEType
	case *mcp.EmbeddedResource:
		if r := b.Resource; r != nil && r.Text == "" && len(r.Blob) > 0 {
			if strings.HasPrefix(r.MIMEType, "audio/") {
				return mediaKind, r.Blob, r.MIMEType
			}
			if mimeType = imagetype.Detect(r.Blob, r.MIMEType); mimeType != "" {
				return imageKind, r.Blob, mimeType
			}
		}
	}
	return textKind, nil, ""
}

// blockText returns what a block says, or names what it holds when that is
// not text.
func blockText(block mcp.Content) string {
	switch b := block.(type) {
	case *mcp.TextContent:
		return b.Text
	case *mcp.ImageContent:
		return resourceText(&ResourceContents{MIMEType: b.MIMEType, Blob: ensureRawBytes(b.Data)})
	case *mcp.AudioContent:
		return resourceText(&ResourceContents{MIMEType: b.MIMEType, Blob: ensureRawBytes(b.Data)})
	case *mcp.EmbeddedResource:
		if b.Resource == nil {
			return "[empty resource]"
		}
		return cmp.Or(resourceText(b.Resource), fmt.Sprintf("[empty resource %s]", b.Resource.URI))
	case *mcp.ResourceLink:
		if b.Name == "" || b.Name == b.URI {
			return fmt.Sprintf("[resource link: %s]", b.URI)
		}
		return fmt.Sprintf("[resource link: %s (%s)]", b.Name, b.URI)
	default:
		return fmt.Sprintf("[unsupported content: %T]", block)
	}
}

// ResourceText joins the contents of a resource read into the text placed in
// the conversation. Binary blobs are replaced by a short placeholder, and the
// joined text is bounded like tool output, with oversized text spilled into
// spillDir.
func ResourceText(contents []*ResourceContents, spillDir string) string {
	var textParts []string
	for _, content := range contents {
		if content == nil {
			continue
		}
		if text := resourceText(content); text != "" {
			textParts = append(textParts, text)
			continue
		}
		slog.Debug("MCP resource content missing text/blob", "uri", content.URI)
	}
	return capResult(strings.Join(textParts, "\n"), spillDir)
}

// resourceText returns a resource's text, or a short placeholder for a binary
// one, so binary data never reaches the conversation.
func resourceText(r *ResourceContents) string {
	if r.Text != "" {
		return r.Text
	}
	if utf8.Valid(r.Blob) && !bytes.Contains(r.Blob, []byte{0}) {
		return string(r.Blob)
	}
	return fmt.Sprintf(
		"[binary resource %s, %s, %d bytes omitted]",
		cmp.Or(r.URI, "unnamed"), cmp.Or(r.MIMEType, "unknown type"), len(r.Blob),
	)
}

// ensureRawBytes normalizes MCP media data into raw binary bytes.
//
// The MCP Go SDK's json.Unmarshal normally base64-decodes
// ImageContent.Data into raw bytes automatically. However, some MCP
// transports (notably Docker over stdio) can deliver data in
// unexpected formats. This function handles both cases:
//
//   - If data looks like a valid base64 string (ASCII-only, decodable)
//     it is decoded and the raw bytes are returned.
//   - If data is already raw binary (contains bytes > 127) it is
//     returned as-is.
func ensureRawBytes(data []byte) []byte {
	if len(data) == 0 {
		return data
	}

	normalized := normalizeBase64Input(data)
	if decoded, ok := decodeBase64(normalized); ok {
		return decoded
	}

	// Already raw binary — return unchanged.
	return data
}

func normalizeBase64Input(data []byte) []byte {
	normalized := strings.Join(strings.Fields(string(data)), "")
	return []byte(normalized)
}

func decodeBase64(data []byte) ([]byte, bool) {
	if len(data) == 0 {
		return data, true
	}

	for _, b := range data {
		if b > 127 {
			return nil, false
		}
	}

	s := string(data)
	decoded, err := base64.StdEncoding.DecodeString(s)
	if err == nil {
		return decoded, true
	}
	decoded, err = base64.RawStdEncoding.DecodeString(s)
	if err == nil {
		return decoded, true
	}
	return nil, false
}

// capResult bounds the text a server is allowed to place in the conversation.
//
// MCP servers are third-party, and nothing about their output size is ours to
// assume: one result can be hundreds of kilobytes, and because tool results are
// never rewritten it then rides along in every later request. The full text is
// spilled into the data directory with a pointer left in its place, which is
// the same bargain command output already strikes, so the data is deferred
// rather than destroyed.
func capResult(text, spillDir string) string {
	if text == "" {
		return text
	}
	return shell.TruncateForPersist(text, spillDir)
}
