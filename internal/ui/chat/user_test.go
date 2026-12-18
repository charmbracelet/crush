package chat

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// newTestChannelUserItem builds a UserMessageItem carrying text and a creation
// timestamp, with a real attachments renderer, for the channel render tests.
func newTestChannelUserItem(text string, createdAt int64) *UserMessageItem {
	sty := styles.CharmtonePantera()
	msg := &message.Message{
		ID:        "test-id",
		Role:      message.User,
		CreatedAt: createdAt,
		Parts:     []message.ContentPart{message.TextContent{Text: text}},
	}
	r := attachments.NewRenderer(sty.Attachments)
	return NewUserMessageItem(&sty, msg, r).(*UserMessageItem)
}

func newTestChannelInfoItem(text string, createdAt int64) *ChannelInfoItem {
	sty := styles.CharmtonePantera()
	msg := &message.Message{
		ID:        "test-id",
		Role:      message.User,
		CreatedAt: createdAt,
		Parts:     []message.ContentPart{message.TextContent{Text: text}},
	}
	return NewChannelInfoItem(&sty, msg).(*ChannelInfoItem)
}

// --- UserMessageItem body tests (body only, no metadata) ---

// TestRawRender_ChannelMessageBody verifies that the UserMessageItem for a
// channel message renders only the body content, not the metadata line.
func TestRawRender_ChannelMessageBody(t *testing.T) {
	t.Parallel()

	text := `<channel source="signal" sender="+15551234567" sender_name="Alice" time="14:30">Hello from Signal!</channel>`

	item := newTestChannelUserItem(text, 0)
	out := ansi.Strip(item.RawRender(80))

	// Body should be rendered as markdown, not raw XML.
	require.Contains(t, out, "Hello from Signal!")

	// Raw XML tags must not be visible.
	require.NotContains(t, out, "<channel")
	require.NotContains(t, out, "</channel>")

	// Metadata must NOT appear in the body — it is rendered by ChannelInfoItem.
	require.NotContains(t, out, "via signal")
	require.NotContains(t, out, "at 14:30")
}

// TestRawRender_ChannelMessageSourceOnlyBody verifies that a message with
// only a source renders just the body in UserMessageItem.
func TestRawRender_ChannelMessageSourceOnlyBody(t *testing.T) {
	t.Parallel()

	text := `<channel source="signal">Just the source, no sender or time.</channel>`

	item := newTestChannelUserItem(text, 1752456000)
	out := ansi.Strip(item.RawRender(80))

	require.Contains(t, out, "Just the source")
	require.NotContains(t, out, "<channel")
	require.NotContains(t, out, "</channel>")
	require.NotContains(t, out, "via signal")
}

// TestRawRender_ChannelMessageMalformed verifies that truncated/invalid XML
// does not panic and falls back to plain markdown rendering.
func TestRawRender_ChannelMessageMalformed(t *testing.T) {
	t.Parallel()

	text := `<channel source="signal" sender="broken`

	item := newTestChannelUserItem(text, 0)
	out := ansi.Strip(item.RawRender(80))

	require.NotEmpty(t, out)
	require.Contains(t, out, "<channel")
}

// TestRawRender_NormalMessage verifies that non-channel messages are not
// affected by channel rendering logic.
func TestRawRender_NormalMessage(t *testing.T) {
	t.Parallel()

	text := `This is a normal user message.`

	item := newTestChannelUserItem(text, 0)
	out := ansi.Strip(item.RawRender(80))

	require.Contains(t, out, "This is a normal user message.")
	require.NotContains(t, out, "signal")
	require.NotContains(t, out, "via")
	require.NotContains(t, out, "<channel")
}

// TestRawRender_ChannelMessageEmptyBody verifies that a channel message with
// no body renders an empty string in UserMessageItem.
func TestRawRender_ChannelMessageEmptyBody(t *testing.T) {
	t.Parallel()

	text := `<channel source="signal" sender="+15551234567" sender_name="Bob" time="09:15"></channel>`

	item := newTestChannelUserItem(text, 0)
	out := ansi.Strip(item.RawRender(80))

	require.NotContains(t, out, "<channel")
	require.NotContains(t, out, "</channel>")
	require.NotContains(t, out, "via signal")
}

// TestRawRender_ChannelMessageSenderFallbackBody verifies that the body
// renders correctly when sender is provided but sender_name is not.
func TestRawRender_ChannelMessageSenderFallbackBody(t *testing.T) {
	t.Parallel()

	text := `<channel source="signal" sender="+15559876543">Fallback sender</channel>`

	item := newTestChannelUserItem(text, 0)
	out := ansi.Strip(item.RawRender(80))

	require.Contains(t, out, "Fallback sender")
	require.NotContains(t, out, "<channel")
}

// --- ChannelInfoItem metadata tests ---

// TestChannelInfo_Full verifies that the ChannelInfoItem renders the full
// metadata line: "[icon] [sender] via [channel] at [timestamp]".
func TestChannelInfo_Full(t *testing.T) {
	t.Parallel()

	text := `<channel source="signal" sender="+15551234567" sender_name="Alice" time="14:30">Hello!</channel>`

	item := newTestChannelInfoItem(text, 0)
	out := ansi.Strip(item.RawRender(80))

	// Must contain sender, channel source, and timestamp.
	require.Contains(t, out, "Alice")
	require.Contains(t, out, "via signal")
	require.Contains(t, out, "at 14:30")

	// Must contain the chat-bubble glyph icon.
	require.Contains(t, out, styles.ChannelIcon)

	// Must NOT contain the body content — that's in UserMessageItem.
	require.NotContains(t, out, "Hello!")

	// Must NOT contain raw XML.
	require.NotContains(t, out, "<channel")
	require.NotContains(t, out, "</channel>")
}

// TestChannelInfo_SenderFallback verifies that when sender is provided but
// sender_name is not, the raw sender value is shown.
func TestChannelInfo_SenderFallback(t *testing.T) {
	t.Parallel()

	text := `<channel source="signal" sender="+15559876543">Body text</channel>`

	item := newTestChannelInfoItem(text, 0)
	out := ansi.Strip(item.RawRender(80))

	require.Contains(t, out, "+15559876543")
	require.Contains(t, out, "via signal")
}

// TestChannelInfo_CreatedAtFallback verifies that when no time attribute is
// present, the message's CreatedAt timestamp is used.
func TestChannelInfo_CreatedAtFallback(t *testing.T) {
	t.Parallel()

	text := `<channel source="signal">Uses CreatedAt</channel>`

	item := newTestChannelInfoItem(text, 1752456000)
	out := ansi.Strip(item.RawRender(80))

	require.Contains(t, out, "via signal")
	require.Contains(t, out, "at ")
}

// TestChannelInfo_NoSource verifies that when no source attribute is present,
// the "via" clause is omitted but metadata still renders without panicking.
func TestChannelInfo_NoSource(t *testing.T) {
	t.Parallel()

	text := `<channel sender="+1234" sender_name="Eve" time="08:00">No source</channel>`

	item := newTestChannelInfoItem(text, 0)
	out := ansi.Strip(item.RawRender(80))

	require.Contains(t, out, "Eve")
	require.Contains(t, out, "at 08:00")
	require.NotContains(t, out, "via")
}

// TestChannelInfo_NoMetadata verifies that when only the body is present with
// no metadata attributes, the ChannelInfoItem renders an empty string.
func TestChannelInfo_NoMetadata(t *testing.T) {
	t.Parallel()

	text := `<channel>Just a body, nothing else.</channel>`

	item := newTestChannelInfoItem(text, 0)
	out := ansi.Strip(item.RawRender(80))

	// With no metadata, the info item should be empty.
	require.Empty(t, out)
}

// TestChannelInfo_MalformedXML verifies that malformed XML does not panic.
func TestChannelInfo_MalformedXML(t *testing.T) {
	t.Parallel()

	text := `<channel source="signal" sender="broken`

	item := newTestChannelInfoItem(text, 0)
	out := ansi.Strip(item.RawRender(80))

	// Should not panic and should be empty (XML parse fails).
	require.Empty(t, out)
}

// TestChannelInfo_RenderHasSectionHeader verifies that the Render method
// applies the SectionHeader padding ( paddingLeft(2) ), confirming the
// metadata appears as a separate item outside the message body.
func TestChannelInfo_RenderHasSectionHeader(t *testing.T) {
	t.Parallel()

	text := `<channel source="signal" sender_name="Alice" time="14:30">Hi</channel>`

	item := newTestChannelInfoItem(text, 0)
	out := ansi.Strip(item.Render(80))

	// The rendered output should start with at least 2 spaces (paddingLeft(2)).
	require.True(t, strings.HasPrefix(out, "  "), "ChannelInfoItem.Render must apply SectionHeader padding")
}

// TestExtractMessageItems_ChannelInfoOnlyWithMetadata verifies the info line
// is added below a channel message only when there is metadata to show, so a
// malformed or bare element does not leave a blank row in the chat.
func TestExtractMessageItems_ChannelInfoOnlyWithMetadata(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	extract := func(text string, createdAt int64) []MessageItem {
		msg := &message.Message{
			ID:        "test-id",
			Role:      message.User,
			CreatedAt: createdAt,
			Parts:     []message.ContentPart{message.TextContent{Text: text}},
		}
		return ExtractMessageItems(&sty, msg, nil, "")
	}

	require.Len(t, extract(`<channel source="signal" sender_name="Alice">hi</channel>`, 0), 2)
	// No attributes and no CreatedAt: nothing to show.
	require.Len(t, extract(`<channel>hi</channel>`, 0), 1)
	// Malformed element: no info line either.
	require.Len(t, extract(`<channel source="signal">unterminated`, 1752456000), 1)
	// CreatedAt alone is enough for an "at HH:MM:SS" line.
	require.Len(t, extract(`<channel>hi</channel>`, 1752456000), 2)
}

func TestFormatChannelTime(t *testing.T) {
	t.Parallel()

	const epoch = int64(1752456000)
	want := time.Unix(epoch, 0).Format(time.TimeOnly)
	rfc := time.Unix(epoch, 0).UTC().Format(time.RFC3339)

	require.Equal(t, want, formatChannelTime(rfc, 0), "RFC 3339 is reformatted to local HH:MM:SS")
	require.Equal(t, want, formatChannelTime("1752456000", 0), "epoch seconds")
	require.Equal(t, want, formatChannelTime("1752456000000", 0), "epoch milliseconds")
	require.Equal(t, want, formatChannelTime("", epoch), "empty falls back to CreatedAt")
	require.Empty(t, formatChannelTime("", 0))
	// Values that are not timestamps are shown as the server sent them.
	require.Equal(t, "14:30", formatChannelTime("14:30", epoch))
	require.Equal(t, "1430", formatChannelTime("1430", 0), "short numbers are not treated as epochs")
	require.Equal(t, "yesterday", formatChannelTime(" yesterday ", 0))
}

func TestClickOnPostedAttachmentPreviewsIt(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	msg := &message.Message{
		ID:   "test-id",
		Role: message.User,
		Parts: []message.ContentPart{
			message.TextContent{Text: "look"},
			message.BinaryContent{Path: "notes.txt", MIMEType: "text/plain", Data: []byte("hi")},
		},
	}
	item := NewUserMessageItem(&sty, msg, attachments.NewRenderer(sty.Attachments)).(*UserMessageItem)
	rows := strings.Split(ansi.Strip(item.Render(80)), "\n")
	last := len(rows) - 1
	x := strings.Index(rows[last], "notes.txt")
	require.GreaterOrEqual(t, x, 0)
	x = ansi.StringWidth(rows[last][:x])

	handled, cmd := item.HandleMouseClickCmd(ansi.MouseLeft, x, last)
	require.True(t, handled)
	require.Equal(t, attachments.PreviewMsg{Attachment: message.Attachment{
		FilePath: "notes.txt", FileName: "notes.txt", MimeType: "text/plain", Content: []byte("hi"),
	}}, cmd())

	handled, _ = item.HandleMouseClickCmd(ansi.MouseLeft, x, 0)
	require.False(t, handled, "the text above the chips is not a chip")
}

func TestUserMessageSpotsAreItsLinksAndChips(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	msg := &message.Message{
		ID:   "test-id",
		Role: message.User,
		Parts: []message.ContentPart{
			message.TextContent{Text: "see https://example.com now"},
			message.BinaryContent{Path: "notes.txt", MIMEType: "text/plain", Data: []byte("hi")},
		},
	}
	item := NewUserMessageItem(&sty, msg, attachments.NewRenderer(sty.Attachments)).(*UserMessageItem)
	rows := strings.Split(ansi.Strip(item.Render(80)), "\n")
	col := func(row int, text string) int {
		i := strings.Index(rows[row], text)
		require.GreaterOrEqual(t, i, 0, text)
		return ansi.StringWidth(rows[row][:i])
	}

	link := col(0, "https://example.com")
	start, end, ok := item.Spot(link+3, 0)
	require.True(t, ok)
	require.Equal(t, [2]int{link, link + len("https://example.com")}, [2]int{start, end})
	_, _, ok = item.Spot(col(0, "now"), 0)
	require.False(t, ok, "the text around the link is no spot")

	last := len(rows) - 1
	chip := col(last, "notes.txt")
	start, end, ok = item.Spot(chip, last)
	require.True(t, ok)
	require.LessOrEqual(t, start, chip)
	require.Greater(t, end, chip+len("notes.txt")-1)
	_, _, ok = item.Spot(chip, last-1)
	require.False(t, ok, "the chip is on the last row only")
}
