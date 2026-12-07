package dialog

import (
	"slices"
	"strings"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
)

// quietSection renders a provider label with a hairline rule. It mirrors
// common.Section's geometry but uses the picker's quiet tokens so a group
// header reads as a label rather than a decorated section banner.
func quietSection(t *styles.Styles, text string, width int, info string) string {
	remaining := width - ansi.StringWidth(text) - 1
	if info != "" {
		remaining -= ansi.StringWidth(info) + 1
	}
	label := t.Dialog.Models.ModelPicker.GroupTitle.Render(text)
	if remaining <= 0 {
		return label
	}
	line := t.Dialog.Models.ModelPicker.GroupLine.Render(strings.Repeat(styles.SectionSeparator, remaining))
	if info != "" {
		return label + " " + line + " " + info
	}
	return label + " " + line
}

// ModelGroup represents a group of model items.
type ModelGroup struct {
	*list.Versioned
	Title      string
	Items      []*ModelItem
	configured bool
	t          *styles.Styles
}

// NewModelGroup creates a new ModelGroup.
func NewModelGroup(t *styles.Styles, title string, configured bool, items ...*ModelItem) ModelGroup {
	return ModelGroup{
		Versioned:  list.NewVersioned(),
		Title:      title,
		Items:      items,
		configured: configured,
		t:          t,
	}
}

// AppendItems appends [ModelItem]s to the group.
func (m *ModelGroup) AppendItems(items ...*ModelItem) {
	m.Items = append(m.Items, items...)
}

// Render implements [list.Item].
func (m *ModelGroup) Render(width int) string {
	var configured string
	if m.configured {
		configuredIcon := m.t.ToolCallSuccess.Render()
		configuredText := m.t.Dialog.Models.ConfiguredText.Render("Configured")
		configured = configuredIcon + " " + configuredText
	}

	// Leave the same right padding as the item rows so the rule does not
	// touch the dialog border.
	width = max(0, width-m.t.Dialog.NormalItem.GetPaddingRight())
	title := " " + m.Title + " "
	// Keep the "Configured" badge only when the full title fits beside it
	// (plus a separator). Otherwise drop it and let the title use the whole
	// width, rather than truncating the title to reserve room for a badge
	// that the quiet section would then drop anyway, leaving dead space.
	if configured != "" && lipgloss.Width(title)+lipgloss.Width(configured)+3 > width {
		configured = ""
	}
	if configured == "" {
		title = ansi.Truncate(title, max(0, width-1), "…")
	}

	return quietSection(m.t, title, width, configured)
}

// ModelItem represents a list item for a model type.
type ModelItem struct {
	pickerRow

	prov      catwalk.Provider
	model     catwalk.Model
	modelType ModelType

	t            *styles.Styles
	showProvider bool
}

// SelectedModel returns this model item as a [config.SelectedModel] instance.
func (m *ModelItem) SelectedModel() config.SelectedModel {
	// Carry only an effort the provider declares. A model with no levels,
	// or a default that is not among them, must not leave a made-up value
	// in the selection that a later run would send to the API.
	effort := ""
	if levels := m.model.ReasoningEffortLevels(); len(levels) > 0 {
		effort = m.model.Reasoning.DefaultEffortLevel
		if !slices.Contains(levels, effort) {
			effort = levels[0]
		}
	}
	return config.SelectedModel{
		Model:           m.model.ID,
		Provider:        string(m.prov.ID),
		ReasoningEffort: effort,
		MaxTokens:       m.model.DefaultMaxTokens,
	}
}

// SelectedModelType returns the type of model represented by this item.
func (m *ModelItem) SelectedModelType() config.SelectedModelType {
	return m.modelType.Config()
}

var _ ListItem = &ModelItem{}

// NewModelItem creates a new ModelItem.
func NewModelItem(t *styles.Styles, prov catwalk.Provider, model catwalk.Model, typ ModelType, showProvider bool) *ModelItem {
	return &ModelItem{
		pickerRow:    newPickerRow(),
		prov:         prov,
		model:        model,
		modelType:    typ,
		t:            t,
		showProvider: showProvider,
	}
}

// Filter implements ListItem.
func (m *ModelItem) Filter() string {
	return m.model.Name
}

// ID implements ListItem.
func (m *ModelItem) ID() string {
	return modelKey(string(m.prov.ID), m.model.ID)
}

// Render implements ListItem.
func (m *ModelItem) Render(width int) string {
	var providerInfo string
	if m.showProvider {
		providerInfo = string(m.prov.Name)
	}
	return m.render(defaultListItemStyles(m.t), m.model.Name, providerInfo, width)
}
