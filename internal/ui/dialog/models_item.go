package dialog

import (
	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
)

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
	// that common.Section would then drop anyway, leaving dead space.
	if configured != "" && lipgloss.Width(title)+lipgloss.Width(configured)+3 > width {
		configured = ""
	}
	if configured == "" {
		title = ansi.Truncate(title, max(0, width-1), "…")
	}

	return common.Section(m.t, title, width, configured)
}

// ModelItem represents a list item for a model type.
type ModelItem struct {
	pickerRow

	prov      catwalk.Provider
	model     catwalk.Model
	modelType ModelType

	t            *styles.Styles
	showProvider bool

	// router is set for items that stand for a model router rather than
	// a model. routerNew marks the "New router" entry.
	router     string
	routerNew  bool
	routerInfo string
}

// routerItemPrefix namespaces router item IDs away from model keys.
const routerItemPrefix = "router:"

// NewRouterItem creates a list item that stands for a model router.
func NewRouterItem(t *styles.Styles, name, info string) *ModelItem {
	item := NewModelItem(t, catwalk.Provider{}, catwalk.Model{ID: name, Name: name}, ModelTypeLarge, false)
	item.router = name
	item.routerInfo = info
	return item
}

// NewRouterCreateItem creates the "New router" list item.
func NewRouterCreateItem(t *styles.Styles) *ModelItem {
	item := NewModelItem(t, catwalk.Provider{}, catwalk.Model{Name: "New router…"}, ModelTypeLarge, false)
	item.routerNew = true
	return item
}

// IsRouter reports whether the item stands for a router (or creating one).
func (m *ModelItem) IsRouter() bool {
	return m.router != "" || m.routerNew
}

// RouterName returns the router name, empty for the "New router" item.
func (m *ModelItem) RouterName() string {
	return m.router
}

// SelectedModel returns this model item as a [config.SelectedModel] instance.
func (m *ModelItem) SelectedModel() config.SelectedModel {
	return config.SelectedModel{
		Model:           m.model.ID,
		Provider:        string(m.prov.ID),
		ReasoningEffort: m.model.Reasoning.DefaultEffortLevel,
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
	if m.routerNew {
		return routerItemPrefix + "+new"
	}
	if m.router != "" {
		return routerItemPrefix + m.router
	}
	return modelKey(string(m.prov.ID), m.model.ID)
}

// Render implements ListItem.
func (m *ModelItem) Render(width int) string {
	var providerInfo string
	if m.showProvider {
		providerInfo = string(m.prov.Name)
	}
	if m.router != "" {
		providerInfo = m.routerInfo
	}
	return m.render(defaultListItemStyles(m.t), m.model.Name, providerInfo, width)
}
