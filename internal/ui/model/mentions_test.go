package model

import (
	"context"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/workspace"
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

// agentPickerWorkspace is a minimal workspace stub whose config lists agents
// and whose skill catalog is empty.
type agentPickerWorkspace struct {
	workspace.Workspace
	cfg *config.Config
}

func (w agentPickerWorkspace) Config() *config.Config { return w.cfg }

func (agentPickerWorkspace) ListSkills(context.Context) ([]skills.CatalogEntry, error) {
	return nil, nil
}

// TestLoadMentionCompletionsFiltersSubagents pins the @ picker filter: only
// non-disabled agents whose mode allows being a main agent are offered.
func TestLoadMentionCompletionsFiltersSubagents(t *testing.T) {
	t.Parallel()

	cfg := &config.Config{Agents: map[string]config.Agent{
		"coder":      {Name: "Coder"},
		"reviewer":   {Name: "Reviewer", Mode: config.AgentModeSubagent},
		"planner":    {Name: "Planner", Mode: config.AgentModeAgent},
		"allrounder": {Name: "Allrounder", Mode: config.AgentModeAll},
		"hidden":     {Name: "Hidden", Mode: config.AgentModeAgent, Disabled: true},
		"unnamed":    {Mode: config.AgentModeAgent},
	}}

	u := newTestUI()
	u.com.Workspace = agentPickerWorkspace{cfg: cfg}

	agents, _ := u.loadMentionCompletions()

	names := make([]string, len(agents))
	for i, agent := range agents {
		names[i] = agent.Name
	}
	require.Equal(t, []string{"Allrounder", "Coder", "Planner", "unnamed"}, names)
}
