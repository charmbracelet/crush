package model

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/stretchr/testify/require"
)

func TestCutOut(t *testing.T) {
	t.Parallel()

	img := tea.Image{X: 0, Y: 0, Width: 10, Height: 10}
	clips := func(imgs []tea.Image) []image.Rectangle {
		var rects []image.Rectangle
		for _, img := range imgs {
			require.NotNil(t, img.Clip)
			rects = append(rects, *img.Clip)
		}
		return rects
	}

	t.Run("leaves images away from the hole alone", func(t *testing.T) {
		t.Parallel()
		out := cutOut([]tea.Image{img}, image.Rect(20, 20, 30, 30))
		require.Equal(t, []tea.Image{img}, out)
	})

	t.Run("splits around a hole in the middle", func(t *testing.T) {
		t.Parallel()
		out := cutOut([]tea.Image{img}, image.Rect(3, 4, 6, 7))
		require.Equal(t, []image.Rectangle{
			image.Rect(0, 0, 10, 4),
			image.Rect(0, 7, 10, 10),
			image.Rect(0, 4, 3, 7),
			image.Rect(6, 4, 10, 7),
		}, clips(out))
	})

	t.Run("keeps the part above a popup at the bottom", func(t *testing.T) {
		t.Parallel()
		clipped := img
		clip := image.Rect(0, 0, 10, 8)
		clipped.Clip = &clip
		out := cutOut([]tea.Image{clipped}, image.Rect(0, 5, 40, 20))
		require.Equal(t, []image.Rectangle{image.Rect(0, 0, 10, 5)}, clips(out))
	})

	t.Run("hides images under the hole", func(t *testing.T) {
		t.Parallel()
		require.Empty(t, cutOut([]tea.Image{img}, image.Rect(-1, -1, 11, 11)))
	})
}

func TestImageAttachmentsShowNoPreview(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 100, 100))))

	m := newTestUI()
	m.imagesEnabled = true
	m.attachments = attachments.New(attachments.NewRenderer(m.com.Styles.Attachments), attachments.Keymap{})
	m.updateLayoutAndSize()
	editorHeight := m.layout.editor.Dy()

	m.changeAttachments(func() bool {
		return m.attachments.Update(message.Attachment{FileName: "cat.png", MimeType: "image/png", Content: buf.Bytes()})
	})

	require.Equal(t, editorHeight, m.layout.editor.Dy())
	require.Equal(t, m.layout.editor.Min.Y+1, m.textareaArea().Min.Y)
	require.Empty(t, m.viewImages())
}

// pictureUI drives a chat with pictures as Bubble Tea does: a draw follows
// every update, and commands only come from updates.
type pictureUI struct {
	*UI
	t *testing.T
	// decoded holds the decodes that finished and were not delivered yet.
	decoded []tea.Msg
}

func newPictureUI(t *testing.T, items func(m *UI) []chat.MessageItem) *pictureUI {
	t.Helper()
	m := newFrameTestUI(t)
	m.imagesEnabled = true
	m.chat.showImages = true
	m.chat.SetMessages(items(m)...)
	m.chat.list.Prewarm(0, func() bool { return false })
	m.chat.ScrollToBottom()
	return &pictureUI{UI: m, t: t}
}

// send updates and draws once, and runs the decodes the update started.
func (p *pictureUI) send(msg tea.Msg) {
	p.t.Helper()
	_, cmd := p.Update(msg)
	_ = p.View()
	for _, msg := range runCmdSync(cmd) {
		if _, ok := msg.(chat.ImageDecodedMsg); ok {
			p.decoded = append(p.decoded, msg)
		}
	}
}

// settle delivers finished decodes until none are left.
func (p *pictureUI) settle() {
	p.t.Helper()
	for len(p.decoded) > 0 {
		msg := p.decoded[0]
		p.decoded = p.decoded[1:]
		p.send(msg)
	}
}

// requireShown checks that every picture in view is drawn, and that few are
// held besides, then returns how many are in view.
func (p *pictureUI) requireShown() int {
	p.t.Helper()
	var want int
	start, end := p.chat.list.VisibleItemIndices()
	for i := start; i <= end; i++ {
		if item, ok := p.chat.list.ItemAt(i).(chat.ImageShower); ok && item.HasImage() {
			want++
		}
	}
	require.Len(p.t, p.viewImages(), want)
	var held int
	for i := range p.chat.list.Len() {
		if item, ok := p.chat.list.ItemAt(i).(chat.ImageShower); ok && len(item.Images(p.chat.list.Width())) > 0 {
			held++
		}
	}
	require.Less(p.t, held, 16)
	return want
}

func pictureResult(t *testing.T, id string, side int) *message.ToolResult {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, side, side))))
	return &message.ToolResult{ToolCallID: id, Data: base64.StdEncoding.EncodeToString(buf.Bytes()), MIMEType: "image/png"}
}

func pictureItems(t *testing.T, m *UI, n int) []chat.MessageItem {
	t.Helper()
	items := make([]chat.MessageItem, n)
	for i := range items {
		id := fmt.Sprintf("p%d", i)
		items[i] = chat.NewToolMessageItem(m.com.Styles, "m1",
			message.ToolCall{ID: id, Name: "view", Input: `{"file_path":"/tmp/cat.png"}`, Finished: true},
			pictureResult(t, id, 200), false, "/tmp")
	}
	return items
}

// tallItem returns an expanded shell call with lines of output.
func tallItem(m *UI, lines int) chat.MessageItem {
	item := chat.NewToolMessageItem(m.com.Styles, "m1",
		message.ToolCall{ID: "tall", Name: "bash", Input: `{"command":"seq"}`, Finished: true},
		&message.ToolResult{ToolCallID: "tall", Content: strings.TrimSpace(strings.Repeat("row\n", lines))}, false, "/tmp")
	item.(chat.Expandable).ToggleExpanded()
	return item
}

func TestPicturesFollowTheViewport(t *testing.T) {
	t.Parallel()
	p := newPictureUI(t, func(m *UI) []chat.MessageItem { return pictureItems(t, m, 60) })
	p.send(nil)
	p.settle()
	require.Positive(t, p.requireShown())

	for range 30 {
		p.chat.ScrollBy(-25)
		p.send(nil)
		p.settle()
		require.Positive(t, p.requireShown())
	}

	p.chat.ClearMessages()
	p.send(nil)
	require.Empty(t, p.chat.pictures)
}

// TestPictureShownAfterCollapse covers a scroll position that only the draw
// used to correct, after the update had picked what to decode.
func TestPictureShownAfterCollapse(t *testing.T) {
	t.Parallel()
	for _, follow := range []bool{true, false} {
		t.Run(fmt.Sprintf("follow=%t", follow), func(t *testing.T) {
			t.Parallel()
			p := newPictureUI(t, func(m *UI) []chat.MessageItem {
				return append(pictureItems(t, m, 10), tallItem(m, 400))
			})
			p.chat.follow = follow
			p.send(nil)
			require.Empty(t, p.chat.pictures)

			p.chat.MessageItem("tall").(chat.Expandable).ToggleExpanded()
			p.send(nil)
			p.settle()
			require.Positive(t, p.requireShown())
		})
	}
}

// TestResizeDecodesOnlyNearbyPictures covers a width change, which forgets
// every height while the scroll offset still counts in old rows.
func TestResizeDecodesOnlyNearbyPictures(t *testing.T) {
	t.Parallel()
	p := newPictureUI(t, func(m *UI) []chat.MessageItem {
		return append([]chat.MessageItem{tallItem(m, 1000)}, pictureItems(t, m, 100)...)
	})
	p.chat.follow = false
	p.chat.list.ScrollToTop()
	p.chat.list.ScrollBy(800)
	p.send(nil)
	p.send(tea.WindowSizeMsg{Width: p.width - 1, Height: p.height})
	require.Less(t, len(p.decoded), 16)
	p.settle()
	p.requireShown()
}

// TestPictureReplacedWhileDecoding checks that a late decode of a result that
// was replaced is not shown in place of the new one.
func TestPictureReplacedWhileDecoding(t *testing.T) {
	t.Parallel()
	p := newPictureUI(t, func(m *UI) []chat.MessageItem { return pictureItems(t, m, 1) })
	p.send(nil)
	require.Len(t, p.decoded, 1)

	p.chat.MessageItem("p0").(chat.ToolMessageItem).SetResult(pictureResult(t, "p0", 100))
	p.send(nil)
	require.Len(t, p.decoded, 2)
	p.settle()
	imgs := p.viewImages()
	require.Len(t, imgs, 1)
	require.Equal(t, 100, imgs[0].Image.Bounds().Dx())
}

// TestUndecodablePictureGivesItsRoomBack checks the height the list has for
// an item whose picture turns out broken past its header.
func TestUndecodablePictureGivesItsRoomBack(t *testing.T) {
	t.Parallel()
	p := newPictureUI(t, func(m *UI) []chat.MessageItem { return pictureItems(t, m, 1) })
	before := p.chat.list.TotalHeight()
	result := pictureResult(t, "p0", 200)
	result.Data = result.Data[:56]
	p.chat.MessageItem("p0").(chat.ToolMessageItem).SetResult(result)
	p.send(nil)
	require.Equal(t, before, p.chat.list.TotalHeight())
	p.settle()
	require.Equal(t, before-11, p.chat.list.TotalHeight())
	require.Zero(t, p.requireShown())
}

// TestReleasedRendersDrawTheSame scrolls two copies of a long chat side by
// side, one of which keeps every render, and compares every frame.
func TestReleasedRendersDrawTheSame(t *testing.T) {
	t.Parallel()

	build := func() *UI {
		m := newFrameTestUI(t)
		var items []chat.MessageItem
		for i := range 60 {
			answer := &message.Message{ID: fmt.Sprintf("a%d", i), Role: message.Assistant}
			answer.AppendReasoningContent("Thinking about **it**.\n\n- one\n- two\n")
			answer.FinishThinking()
			answer.AppendContent(fmt.Sprintf("# Answer %d\n\nWith `code` and a [link](https://example.com).\n\n```go\nfunc f() {}\n```\n", i))
			answer.AddFinishAt(message.FinishReasonEndTurn, "", "", 1)
			items = append(items,
				chat.NewAssistantMessageItem(m.com.Styles, answer),
				chat.NewToolMessageItem(m.com.Styles, answer.ID,
					message.ToolCall{ID: fmt.Sprintf("t%d", i), Name: "bash", Input: `{"command":"seq"}`, Finished: true},
					&message.ToolResult{ToolCallID: fmt.Sprintf("t%d", i), Content: strings.Repeat("row\n", 1+i%30)}, false, "/tmp"))
		}
		m.chat.SetMessages(items...)
		m.chat.list.Prewarm(0, func() bool { return false })
		m.chat.ScrollToBottom()
		return m
	}
	released, kept := build(), build()
	for step := range 200 {
		by := -7
		if step >= 120 {
			by = 11
		}
		if step == 60 {
			for _, m := range []*UI{released, kept} {
				m.chat.MessageItem("t40").(chat.Expandable).ToggleExpanded()
			}
		}
		for _, m := range []*UI{released, kept} {
			m.chat.ScrollBy(by)
		}
		_ = released.chat.syncViewport()
		kept.chat.settle()
		require.Equal(t, kept.chat.list.Render(), released.chat.list.Render(), "step %d", step)
		require.Equal(t, kept.chat.list.Offset(), released.chat.list.Offset(), "step %d", step)
	}
	require.Equal(t, kept.chat.list.TotalHeight(), released.chat.list.TotalHeight())
}

// renderCounter counts the renders and releases of an item in a chat.
type renderCounter struct {
	*testMessageItem
	renders, releases int
}

func (r *renderCounter) Render(width int) string { r.renders++; return r.testMessageItem.Render(width) }

func (r *renderCounter) RawRender(width int) string {
	r.renders++
	return r.testMessageItem.Render(width)
}
func (r *renderCounter) ReleaseRender() { r.releases++ }

// TestUpdateReleasesFarRenders checks that updates let go of what is out of
// reach, once, and do not render it again.
func TestUpdateReleasesFarRenders(t *testing.T) {
	t.Parallel()

	m := newFrameTestUI(t)
	items := make([]chat.MessageItem, 300)
	for i := range items {
		items[i] = &renderCounter{testMessageItem: &testMessageItem{id: fmt.Sprint(i), text: "line"}}
	}
	m.chat.SetMessages(items...)
	m.chat.list.Prewarm(0, func() bool { return false })
	for range 5 {
		_, _ = m.Update(nil)
		_ = m.View()
	}
	far := items[0].(*renderCounter)
	require.Equal(t, 1, far.renders)
	require.Equal(t, 1, far.releases)
	near := items[len(items)-1].(*renderCounter)
	require.Zero(t, near.releases)
}

// TestCopyingKeepsNoFarRenders copies a selection that reaches from out of
// view into the viewport.
func TestCopyingKeepsNoFarRenders(t *testing.T) {
	t.Parallel()

	m := newFrameTestUI(t)
	items := make([]chat.MessageItem, 300)
	for i := range items {
		items[i] = &highlightCounter{
			renderCounter: &renderCounter{testMessageItem: &testMessageItem{id: fmt.Sprint(i), text: "line"}},
		}
	}
	m.chat.SetMessages(items...)
	m.chat.list.Prewarm(0, func() bool { return false })
	_, _ = m.Update(nil)
	_ = m.View()

	far, near := items[0].(*highlightCounter), items[len(items)-1].(*highlightCounter)
	require.Equal(t, 1, far.releases)
	m.chat.mouseDownItem, m.chat.mouseDownX, m.chat.mouseDownY = 0, 0, 0
	m.chat.mouseDragItem, m.chat.mouseDragX, m.chat.mouseDragY = len(items)-1, 4, 0
	require.Equal(t, len(items), strings.Count(m.chat.HighlightContent(), "line"))
	require.Equal(t, 2, far.releases)
	require.Zero(t, near.releases, "an item in view keeps its render")
}

// highlightCounter is a renderCounter that is selected as a whole.
type highlightCounter struct{ *renderCounter }

func (h *highlightCounter) SetHighlight(int, int, int, int) {}
func (h *highlightCounter) Highlight() (int, int, int, int) { return 0, 0, 0, 4 }
