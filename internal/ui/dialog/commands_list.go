package dialog

import (
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
)

// Command palette groups. The palette answers "what can I do" only when
// related actions sit under a label, so a flat list of everything is
// grouped the way the brief's instrument panel reads: session actions,
// view chrome, agent behavior, project actions.
const (
	commandGroupSession = "Session"
	commandGroupView    = "View"
	commandGroupAgent   = "Agent"
	commandGroupProject = "Project"
)

// commandGroup is one labeled section of the commands palette.
type commandGroup struct {
	title string
	items []*CommandItem
	t     *styles.Styles
}

// add appends items to the group.
func (g *commandGroup) add(items ...*CommandItem) {
	g.items = append(g.items, items...)
}

// commandGroupLabel is a section label row. It is not actionable: the
// palette's navigation skips it, and its Filter never matches so labels
// only show while the palette is unfiltered — a query yields a flat list
// of matches rather than headers above empty sections.
type commandGroupLabel struct {
	*list.Versioned
	title string
	t     *styles.Styles
}

var _ list.FilterableItem = (*commandGroupLabel)(nil)

func newCommandGroupLabel(t *styles.Styles, title string) *commandGroupLabel {
	return &commandGroupLabel{Versioned: list.NewVersioned(), title: title, t: t}
}

// Render implements list.Item.
func (g *commandGroupLabel) Render(width int) string {
	st := g.t.Dialog.SecondaryText
	return st.Render(ansi.Truncate(g.title, max(0, width-st.GetHorizontalFrameSize()), "…"))
}

// Filter implements list.FilterableItem.
func (g *commandGroupLabel) Filter() string { return "" }

// commandGroupSpacer is the blank row between palette groups.
type commandGroupSpacer struct {
	*list.Versioned
}

var _ list.FilterableItem = (*commandGroupSpacer)(nil)

func newCommandGroupSpacer() *commandGroupSpacer {
	return &commandGroupSpacer{Versioned: list.NewVersioned()}
}

// Render implements list.Item.
func (s *commandGroupSpacer) Render(int) string { return "" }

// Filter implements list.FilterableItem.
func (s *commandGroupSpacer) Filter() string { return "" }

// flattenCommandGroups turns labeled groups into list rows: a label, the
// group's items, and a spacer after each group. Empty groups are dropped
// so the palette never shows a label with nothing under it.
func flattenCommandGroups(groups []commandGroup) []list.FilterableItem {
	items := make([]list.FilterableItem, 0, len(groups)*4)
	for _, g := range groups {
		if len(g.items) == 0 {
			continue
		}
		items = append(items, newCommandGroupLabel(g.t, g.title))
		for _, item := range g.items {
			items = append(items, item)
		}
		items = append(items, newCommandGroupSpacer())
	}
	return items
}
