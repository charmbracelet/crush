package model

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/clipboard"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/stretchr/testify/require"
)

func encodePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

func encodeJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, img, nil))
	return buf.Bytes()
}

// fakeClipboard is a clipboard reader for tests, keyed by format.
type fakeClipboard struct {
	image   []byte
	imgErr  error
	text    string
	textErr error
}

func (f fakeClipboard) read(format clipboard.Format) ([]byte, error) {
	if format == clipboard.FormatImage {
		if f.imgErr != nil {
			return nil, f.imgErr
		}
		if f.image == nil {
			return nil, clipboard.ErrEmpty
		}
		return f.image, nil
	}
	if f.textErr != nil {
		return nil, f.textErr
	}
	if f.text == "" {
		return nil, clipboard.ErrEmpty
	}
	return []byte(f.text), nil
}

func TestClipboardImage(t *testing.T) {
	t.Parallel()

	t.Run("png becomes a numbered png attachment", func(t *testing.T) {
		t.Parallel()
		data := encodePNG(t)
		msg, found := clipboardImage(fakeClipboard{image: data}.read, 3, true)
		require.True(t, found)
		att, ok := msg.(message.Attachment)
		require.True(t, ok)
		require.Equal(t, "paste_3.png", att.FileName)
		require.Equal(t, "image/png", att.MimeType)
		require.Equal(t, data, att.Content)
	})

	t.Run("jpeg gets a jpg extension and its own mime type", func(t *testing.T) {
		t.Parallel()
		msg, found := clipboardImage(fakeClipboard{image: encodeJPEG(t)}.read, 1, true)
		require.True(t, found)
		att := msg.(message.Attachment)
		require.Equal(t, "paste_1.jpg", att.FileName)
		require.Equal(t, "image/jpeg", att.MimeType)
	})

	t.Run("empty clipboard finds nothing", func(t *testing.T) {
		t.Parallel()
		msg, found := clipboardImage(fakeClipboard{}.read, 1, true)
		require.False(t, found)
		require.Nil(t, msg)
	})

	t.Run("unsupported clipboard warns about the backend", func(t *testing.T) {
		t.Parallel()
		msg, found := clipboardImage(fakeClipboard{imgErr: clipboard.ErrUnsupported}.read, 1, true)
		require.True(t, found)
		info, ok := msg.(util.InfoMsg)
		require.True(t, ok)
		require.Equal(t, util.InfoTypeWarn, info.Type)
		require.Equal(t, clipboardUnsupportedMsg, info.Msg)
	})

	t.Run("model without vision warns and attaches nothing", func(t *testing.T) {
		t.Parallel()
		msg, found := clipboardImage(fakeClipboard{image: encodePNG(t)}.read, 1, false)
		require.True(t, found)
		info, ok := msg.(util.InfoMsg)
		require.True(t, ok)
		require.Equal(t, util.InfoTypeWarn, info.Type)
		require.Equal(t, imagesUnsupportedMsg, info.Msg)
	})

	t.Run("image over the size limit is an error", func(t *testing.T) {
		t.Parallel()
		big := append(encodePNG(t), make([]byte, common.MaxAttachmentSize)...)
		msg, found := clipboardImage(fakeClipboard{image: big}.read, 1, true)
		require.True(t, found)
		info := msg.(util.InfoMsg)
		require.Equal(t, util.InfoTypeError, info.Type)
		require.Equal(t, clipboardImageTooBigMsg, info.Msg)
	})

	t.Run("unrecognized image data is rejected", func(t *testing.T) {
		t.Parallel()
		msg, found := clipboardImage(fakeClipboard{image: []byte("not an image")}.read, 1, true)
		require.True(t, found)
		info := msg.(util.InfoMsg)
		require.Equal(t, util.InfoTypeWarn, info.Type)
		require.Equal(t, clipboardImageFormatMsg, info.Msg)
	})
}

func TestPasteFromClipboard(t *testing.T) {
	t.Parallel()

	t.Run("image wins over text", func(t *testing.T) {
		t.Parallel()
		cb := fakeClipboard{image: encodePNG(t), text: "some text"}
		msg := pasteFromClipboard(cb.read, 1, true)
		require.IsType(t, message.Attachment{}, msg)
	})

	t.Run("text without an image is pasted as text", func(t *testing.T) {
		t.Parallel()
		msg := pasteFromClipboard(fakeClipboard{text: "hello world"}.read, 1, true)
		require.Equal(t, tea.PasteMsg{Content: "hello world"}, msg)
	})

	t.Run("text is pasted even when the model has no vision", func(t *testing.T) {
		t.Parallel()
		msg := pasteFromClipboard(fakeClipboard{text: "hello"}.read, 1, false)
		require.Equal(t, tea.PasteMsg{Content: "hello"}, msg)
	})

	t.Run("empty clipboard reports it", func(t *testing.T) {
		t.Parallel()
		msg := pasteFromClipboard(fakeClipboard{}.read, 1, true)
		info, ok := msg.(util.InfoMsg)
		require.True(t, ok)
		require.Equal(t, clipboardEmptyMsg, info.Msg)
	})

	t.Run("whitespace-only text counts as empty", func(t *testing.T) {
		t.Parallel()
		msg := pasteFromClipboard(fakeClipboard{text: " \n\t"}.read, 1, true)
		info, ok := msg.(util.InfoMsg)
		require.True(t, ok)
		require.Equal(t, clipboardEmptyMsg, info.Msg)
	})
}

func TestPasteIdxCountsEveryPastedAttachment(t *testing.T) {
	t.Parallel()

	ui := newTestUIWithConfig(t, nil)
	ui.attachments = attachments.New(nil, attachments.Keymap{})
	require.Equal(t, 1, ui.pasteIdx())

	ui.attachments.Update(message.Attachment{FileName: "paste_1.png"})
	require.Equal(t, 2, ui.pasteIdx())

	ui.attachments.Update(message.Attachment{FileName: "paste_4.txt"})
	ui.attachments.Update(message.Attachment{FileName: "paste_2.jpg"})
	require.Equal(t, 5, ui.pasteIdx())

	ui.attachments.Update(message.Attachment{FileName: "notpaste_9.png"})
	ui.attachments.Update(message.Attachment{FileName: "paste_9.png.bak"})
	require.Equal(t, 5, ui.pasteIdx(), "only exact pasted names are counted")
}

func newPasteTestUI(t *testing.T, vision bool, cb fakeClipboard) *UI {
	t.Helper()
	providers := csync.NewMap[string, config.ProviderConfig]()
	providers.Set("test-provider", config.ProviderConfig{
		ID: "test-provider",
		Models: []catwalk.Model{
			{ID: "test-model", Capabilities: catwalk.Capabilities{Vision: vision}},
		},
	})
	cfg := &config.Config{
		Models: map[config.SelectedModelType]config.SelectedModel{
			config.SelectedModelTypeLarge: {Provider: "test-provider", Model: "test-model"},
		},
		Providers: providers,
		Agents: map[string]config.Agent{
			config.AgentCoder: {Model: config.SelectedModelTypeLarge},
		},
	}
	ui := newTestUIWithConfig(t, cfg)
	ui.attachments = attachments.New(nil, attachments.Keymap{})
	ui.focus = uiFocusEditor
	ui.clipboardRead = cb.read
	return ui
}

func TestEmptyPasteAttachesClipboardImage(t *testing.T) {
	t.Parallel()

	t.Run("image-only clipboard attaches on a terminal paste", func(t *testing.T) {
		t.Parallel()
		ui := newPasteTestUI(t, true, fakeClipboard{image: encodePNG(t)})
		cmd := ui.handlePasteMsg(tea.PasteMsg{Content: ""})
		require.NotNil(t, cmd)
		att, ok := cmd().(message.Attachment)
		require.True(t, ok)
		require.Equal(t, "paste_1.png", att.FileName)
	})

	t.Run("empty clipboard stays silent", func(t *testing.T) {
		t.Parallel()
		ui := newPasteTestUI(t, true, fakeClipboard{})
		cmd := ui.handlePasteMsg(tea.PasteMsg{Content: ""})
		require.NotNil(t, cmd)
		require.Nil(t, cmd())
	})

	t.Run("model without vision warns", func(t *testing.T) {
		t.Parallel()
		ui := newPasteTestUI(t, false, fakeClipboard{image: encodePNG(t)})
		cmd := ui.handlePasteMsg(tea.PasteMsg{Content: ""})
		require.NotNil(t, cmd)
		info, ok := cmd().(util.InfoMsg)
		require.True(t, ok)
		require.Equal(t, imagesUnsupportedMsg, info.Msg)
	})

	t.Run("text paste never reads the clipboard", func(t *testing.T) {
		t.Parallel()
		ui := newPasteTestUI(t, true, fakeClipboard{})
		ui.clipboardRead = func(clipboard.Format) ([]byte, error) {
			t.Error("clipboard read for a non-empty paste")
			return nil, clipboard.ErrEmpty
		}
		ui.handlePasteMsg(tea.PasteMsg{Content: strings.Repeat("a", 10)})
	})
}
