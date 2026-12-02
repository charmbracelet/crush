package model

import (
	"testing"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/stretchr/testify/require"
)

func newMentionTestUI() *UI {
	u := newTestUI()
	u.attachments = attachments.New(attachments.NewRenderer(u.com.Styles.Attachments), attachments.Keymap{})
	return u
}

func TestSyncMentionsRelocatesToken(t *testing.T) {
	t.Parallel()

	u := newMentionTestUI()
	u.textarea.SetValue("@foo.go ")
	u.registerMention(mentionFile, "foo.go", "foo.go", "@foo.go")
	require.Len(t, u.mentions, 1)

	u.textarea.SetValue("hi @foo.go ")
	u.syncMentions()

	require.Len(t, u.mentions, 1)
	require.Equal(t, 3, u.mentions[0].Start)
	require.Equal(t, 10, u.mentions[0].End)
}

func TestSyncMentionsDetachesRemovedToken(t *testing.T) {
	t.Parallel()

	u := newMentionTestUI()
	u.textarea.SetValue("@foo.go ")
	u.registerMention(mentionFile, "foo.go", "foo.go", "@foo.go")

	att := message.Attachment{FilePath: "foo.go", FileName: "foo.go", MimeType: "text/plain"}
	u.attachments.Update(att)
	u.linkMentionAttachment(att)
	require.True(t, u.mentions[0].HasAttachment)

	u.textarea.SetValue("hello ")
	u.syncMentions()

	require.Empty(t, u.mentions)
	require.Empty(t, u.attachments.List())
}

func TestLinkMentionAttachmentMatchesSkill(t *testing.T) {
	t.Parallel()

	u := newMentionTestUI()
	u.textarea.SetValue("@review ")
	u.registerMention(mentionSkill, "skill-id", "review", "@review")

	att := message.Attachment{FilePath: "review", FileName: "review", MimeType: "text/markdown"}
	u.linkMentionAttachment(att)

	require.True(t, u.mentions[0].HasAttachment)
}

func TestHasMentionIDDedupes(t *testing.T) {
	t.Parallel()

	u := newMentionTestUI()
	u.textarea.SetValue("@foo.go ")
	u.registerMention(mentionFile, "foo.go", "foo.go", "@foo.go")

	require.True(t, u.hasMentionID(mentionFile, "foo.go"))
	require.False(t, u.hasMentionID(mentionSkill, "foo.go"))
}
