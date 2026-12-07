package model

import (
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/list"
)

// mediumVisibleTools are the tools that stay in view at medium verbosity:
// the ones that change files, run commands, or ask the user something.
var mediumVisibleTools = map[string]bool{
	tools.EditToolName:          true,
	tools.MultiEditToolName:     true,
	tools.WriteToolName:         true,
	tools.BashToolName:          true,
	tools.RenameToolName:        true,
	tools.ReplaceSymbolToolName: true,
	tools.QuestionToolName:      true,
}

// foldsTool reports whether a call to the named tool is folded into a
// summary at verbosity v.
func foldsTool(v config.Verbosity, name string) bool {
	switch v {
	case config.VerbosityLow:
		// The agent asking the user something is part of the
		// conversation, so it stays even at low.
		return name != tools.QuestionToolName
	case config.VerbosityMedium:
		return !mediumVisibleTools[name]
	}
	return false
}

// SetVerbosity sets how much of each turn the chat shows and refolds the
// transcript. Unknown values show everything.
func (m *Chat) SetVerbosity(v config.Verbosity) {
	if _, ok := config.ParseVerbosity(string(v)); !ok {
		v = config.VerbosityMax
	}
	if m.verbosity == v {
		return
	}
	m.verbosity = v
	m.applyVerbosity()
}

// Verbosity returns how much of each turn the chat shows.
func (m *Chat) Verbosity() config.Verbosity {
	return m.verbosity
}

// SyncVerbosity refolds the transcript when its items changed since the
// last fold. Items arrive and change from many places, so this runs once
// per frame instead of after each of them; it costs one pass over the
// items, and only when one of them changed.
func (m *Chat) SyncVerbosity() {
	if m.verbosity == config.VerbosityMax && !m.folded {
		return
	}
	if m.list.Len() == m.foldedLen && m.list.ItemsVersion() == m.foldedVersion {
		return
	}
	m.applyVerbosity()
}

// refold makes the next SyncVerbosity fold again, for when the items were
// added or removed.
func (m *Chat) refold() {
	m.foldedLen = -1
}

// foldRun is a run of items being folded behind one summary.
type foldRun struct {
	item    *chat.SummaryItem
	summary chat.Summary
	files   map[string]struct{}
}

// applyVerbosity folds every run of items that the verbosity setting hides
// behind a summary item, and unfolds the rest. A run is everything the
// agent did between two things that stay in view: thinking and tool calls,
// along with the step footers in between. Summaries are kept by the id of
// the run's first item, so a run keeps its expanded state as it grows.
func (m *Chat) applyVerbosity() {
	existing := make(map[string]*chat.SummaryItem)
	base := make([]list.Item, 0, m.list.Len())
	for i := range m.list.Len() {
		item := m.list.ItemAt(i)
		if s, ok := item.(*chat.SummaryItem); ok {
			existing[s.ID()] = s
			continue
		}
		base = append(base, item)
	}

	items := make([]list.Item, 0, len(base)+len(existing))
	hidden := make(map[list.Item]struct{})
	var run *foldRun

	open := func(first chat.MessageItem) {
		id := chat.SummaryID(first.ID())
		s := existing[id]
		if s == nil {
			s = chat.NewSummaryItem(m.com.Styles, id)
		}
		items = append(items, s)
		run = &foldRun{item: s, files: make(map[string]struct{})}
	}
	closeRun := func() {
		if run != nil {
			run.item.SetSummary(run.summary)
			run = nil
		}
	}
	// fold adds item to the open run, hidden unless the run is expanded.
	// Without a run there is no summary to expand, so it is just hidden.
	fold := func(item list.Item) {
		items = append(items, item)
		if run == nil || !run.item.Expanded() {
			hidden[item] = struct{}{}
		}
	}

	for _, item := range base {
		if m.verbosity == config.VerbosityMax {
			if a, ok := item.(*chat.AssistantMessageItem); ok {
				a.SetThinkingHidden(false)
			}
			items = append(items, item)
			continue
		}
		switch it := item.(type) {
		case chat.ToolMessageItem:
			tc := it.ToolCall()
			if !foldsTool(m.verbosity, tc.Name) {
				closeRun()
				items = append(items, it)
				continue
			}
			if run == nil {
				open(it)
			}
			run.summary.Tools++
			if path, ok := chat.EditedFile(tc); ok {
				run.files[path] = struct{}{}
				run.summary.Files = len(run.files)
			}
			switch chat.EffectiveStatus(it) {
			case chat.ToolStatusError:
				run.summary.Failed++
			case chat.ToolStatusAwaitingPermission, chat.ToolStatusRunning:
				run.summary.Running++
			}
			fold(it)
		case *chat.AssistantMessageItem:
			thinking := it.HasThinking()
			if thinking {
				if run == nil {
					open(it)
				}
				run.summary.Thinking = true
			}
			// At low verbosity the narration between tool calls folds
			// away too, leaving the prompt and the answer.
			body := it.HasBody()
			if !body || (m.verbosity == config.VerbosityLow && it.IsStep()) {
				// The whole message folds, and shows in full when the
				// run is expanded.
				if run == nil && body {
					open(it)
				}
				it.SetThinkingHidden(false)
				fold(it)
				continue
			}
			it.SetThinkingHidden(thinking && !run.item.Expanded())
			closeRun()
			items = append(items, it)
		case *chat.AssistantInfoItem:
			if it.IsFinalTurn() {
				closeRun()
				items = append(items, it)
				continue
			}
			// The footer of a step in the middle of a turn folds into
			// the run around it without ending it.
			fold(it)
		default:
			closeRun()
			items = append(items, item)
		}
	}
	closeRun()

	if !sameItems(items, m.list) {
		m.list.ReplaceItems(items...)
		m.reindex()
	}
	m.list.SetHidden(hidden)
	m.folded = m.verbosity != config.VerbosityMax
	m.foldedLen = m.list.Len()
	m.foldedVersion = m.list.ItemsVersion()
}

// sameItems reports whether l holds exactly items, in order.
func sameItems(items []list.Item, l *list.List) bool {
	if len(items) != l.Len() {
		return false
	}
	for i, item := range items {
		if l.ItemAt(i) != item {
			return false
		}
	}
	return true
}

// reindex rebuilds the id-to-index map, nested tools included, after
// items moved.
func (m *Chat) reindex() {
	m.idInxMap = make(map[string]int, m.list.Len())
	for i := range m.list.Len() {
		item, ok := m.list.ItemAt(i).(chat.MessageItem)
		if !ok {
			continue
		}
		m.idInxMap[item.ID()] = i
		if container, ok := item.(chat.NestedToolContainer); ok {
			for _, nested := range container.NestedTools() {
				m.idInxMap[nested.ID()] = i
			}
		}
	}
}

// isHidden reports whether the item at index is folded out of view.
func (m *Chat) isHidden(index int) bool {
	return m.list.IsHidden(m.list.ItemAt(index))
}

// isSummary reports whether v is a summary item.
func isSummary(v any) bool {
	_, ok := v.(*chat.SummaryItem)
	return ok
}
