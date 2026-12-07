package model

import (
	"cmp"
	"context"
	"path/filepath"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/completions"
	"github.com/charmbracelet/crush/internal/ui/util"
)

// mentionKind distinguishes the kinds of @mention the composer tracks.
type mentionKind uint8

const (
	mentionFile mentionKind = iota
	mentionSkill
	mentionAgent
)

// mention records a token inserted by a completion along with the part it
// carries. The textarea has no atomic ranges, so spans are reconciled
// against the current value whenever it changes.
type mention struct {
	Kind       mentionKind
	ID         string
	Name       string
	Text       string
	Start, End int

	Attachment    message.Attachment
	HasAttachment bool
}

// registerMention records the token just inserted for kind and id. The token
// is located from the end of the current value, which is where completion
// insertion leaves the cursor.
func (m *UI) registerMention(kind mentionKind, id, name, text string) {
	m.syncMentions()
	start := strings.LastIndex(m.textarea.Value(), text)
	if start < 0 {
		return
	}
	m.mentions = append(m.mentions, mention{
		Kind:  kind,
		ID:    id,
		Name:  name,
		Text:  text,
		Start: start,
		End:   start + len(text),
	})
}

// hasMentionID reports whether a mention of kind and id is already tracked.
func (m *UI) hasMentionID(kind mentionKind, id string) bool {
	for _, mt := range m.mentions {
		if mt.Kind == kind && mt.ID == id {
			return true
		}
	}
	return false
}

// linkMentionAttachment binds an arriving attachment to the mention that
// requested it, so deleting the token can detach it again.
func (m *UI) linkMentionAttachment(att message.Attachment) {
	for i := range m.mentions {
		mt := &m.mentions[i]
		if mt.HasAttachment || mt.Kind == mentionAgent {
			continue
		}
		switch mt.Kind {
		case mentionFile:
			if att.FilePath == mt.ID {
				mt.Attachment = att
				mt.HasAttachment = true
				return
			}
		case mentionSkill:
			base := filepath.Base(att.FileName)
			if base == mt.Name || filepath.Base(att.FilePath) == mt.Name {
				mt.Attachment = att
				mt.HasAttachment = true
				return
			}
		}
	}
}

// syncMentions drops mentions whose token no longer appears in the
// textarea, detaching their attachments. A token that merely moved is
// relocated when it remains unique.
func (m *UI) syncMentions() {
	value := m.textarea.Value()
	if value == m.mentionText {
		return
	}
	m.mentionText = value

	kept := make([]mention, 0, len(m.mentions))
	for _, mt := range m.mentions {
		if mt.End <= len(value) && value[mt.Start:mt.End] == mt.Text {
			kept = append(kept, mt)
			continue
		}
		if idx := strings.Index(value, mt.Text); idx >= 0 && idx == strings.LastIndex(value, mt.Text) {
			mt.Start = idx
			mt.End = idx + len(mt.Text)
			kept = append(kept, mt)
			continue
		}
		m.detachMention(mt)
	}
	m.mentions = kept
}

// detachMention removes the attachment owned by mt unless another mention
// still references the same part.
func (m *UI) detachMention(mt mention) {
	if !mt.HasAttachment || m.attachments == nil {
		return
	}
	for _, other := range m.mentions {
		if other.Start == mt.Start && other.End == mt.End {
			continue
		}
		if other.HasAttachment && sameAttachment(other.Attachment, mt.Attachment) {
			return
		}
	}
	if m.attachments.RemoveMatching(func(att message.Attachment) bool {
		return sameAttachment(att, mt.Attachment)
	}) {
		m.updateLayoutAndSize()
		m.invalidateFrames()
	}
}

// sameAttachment compares the fields that identify an attachment.
func sameAttachment(a, b message.Attachment) bool {
	return a.FilePath == b.FilePath &&
		a.FileName == b.FileName &&
		a.MimeType == b.MimeType
}

// resetMentions forgets every tracked mention.
func (m *UI) resetMentions() {
	m.mentions = nil
	m.mentionText = ""
}

// insertAgentCompletion inserts an @agent mention and switches the main
// agent to it.
func (m *UI) insertAgentCompletion(item completions.AgentCompletionValue) tea.Cmd {
	prevHeight := m.textarea.Height()
	if !m.insertCompletionText("@" + item.Name) {
		return nil
	}
	heightCmd := m.handleTextareaHeightChange(prevHeight)
	m.registerMention(mentionAgent, item.ID, item.Name, "@"+item.Name)
	return tea.Batch(heightCmd, func() tea.Msg {
		if err := m.com.Workspace.AgentSetMain(item.ID); err != nil {
			return util.NewErrorMsg(err)
		}
		return agentModelChangedMsg{}
	})
}

// insertSkillCompletion inserts an @skill mention and attaches the skill's
// content unless it is already attached.
func (m *UI) insertSkillCompletion(item completions.SkillCompletionValue) tea.Cmd {
	prevHeight := m.textarea.Height()
	if !m.insertCompletionText("@" + item.Name) {
		return nil
	}
	heightCmd := m.handleTextareaHeightChange(prevHeight)
	duplicate := m.hasMentionID(mentionSkill, item.ID)
	m.registerMention(mentionSkill, item.ID, item.Name, "@"+item.Name)
	if duplicate {
		return heightCmd
	}
	if m.attachments != nil && m.attachments.HasMatching(func(att message.Attachment) bool {
		return filepath.Base(att.FileName) == item.Name || filepath.Base(att.FilePath) == item.Name
	}) {
		return heightCmd
	}
	return tea.Batch(heightCmd, m.attachSkill(item.ID, item.Name))
}

// loadMentionCompletions gathers the agents and skills offered alongside
// files in the @ completion popup. It runs off the UI goroutine.
func (m *UI) loadMentionCompletions() ([]completions.AgentCompletionValue, []completions.SkillCompletionValue) {
	var agents []completions.AgentCompletionValue
	if cfg := m.com.Config(); cfg != nil {
		for id, agent := range cfg.Agents {
			if agent.Disabled || agent.Mode == config.AgentModeSubagent {
				continue
			}
			agents = append(agents, completions.AgentCompletionValue{
				ID:          id,
				Name:        cmp.Or(agent.Name, id),
				Description: agent.Description,
			})
		}
	}
	sort.Slice(agents, func(i, j int) bool { return agents[i].Name < agents[j].Name })

	var skills []completions.SkillCompletionValue
	if entries, err := m.com.Workspace.ListSkills(context.Background()); err == nil {
		for _, entry := range entries {
			if !entry.UserInvocable {
				continue
			}
			skills = append(skills, completions.SkillCompletionValue{
				ID:          entry.ID,
				Name:        entry.Name,
				Description: entry.Description,
			})
		}
	}
	sort.Slice(skills, func(i, j int) bool { return skills[i].Name < skills[j].Name })
	return agents, skills
}
