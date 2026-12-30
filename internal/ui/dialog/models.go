package dialog

import (
	"cmp"
	"fmt"
	"image"
	"log/slog"
	"slices"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/util"
	uv "github.com/charmbracelet/ultraviolet"
)

// ModelType represents the type of model to select.
type ModelType int

const (
	ModelTypeLarge ModelType = iota
	ModelTypeSmall
)

// String returns the string representation of the [ModelType].
func (mt ModelType) String() string {
	switch mt {
	case ModelTypeLarge:
		return "Large Task"
	case ModelTypeSmall:
		return "Small Task"
	default:
		return "Unknown"
	}
}

// Config returns the corresponding config model type.
func (mt ModelType) Config() config.SelectedModelType {
	switch mt {
	case ModelTypeLarge:
		return config.SelectedModelTypeLarge
	case ModelTypeSmall:
		return config.SelectedModelTypeSmall
	default:
		return ""
	}
}

// Placeholder returns the input placeholder for the model type.
func (mt ModelType) Placeholder() string {
	switch mt {
	case ModelTypeLarge:
		return largeModelInputPlaceholder
	case ModelTypeSmall:
		return smallModelInputPlaceholder
	default:
		return ""
	}
}

const (
	onboardingModelInputPlaceholder = "Find your fave"
	largeModelInputPlaceholder      = "Choose a model for large, complex tasks"
	smallModelInputPlaceholder      = "Choose a model for small, simple tasks"
)

// ModelsID is the identifier for the model selection dialog.
const ModelsID = "models"

const (
	defaultModelsDialogMaxWidth = 73
	onboardingLogoHeight        = 4
)

// onboardingTopGap returns the empty lines kept between the logo and the
// onboarding content. It shrinks on short terminals so the list keeps a
// usable number of rows.
func onboardingTopGap(height int) int {
	switch {
	case height >= 45:
		return 6
	case height >= 30:
		return 4
	default:
		return 2
	}
}

// Models represents a model selection dialog.
type Models struct {
	com          *common.Common
	isOnboarding bool
	provider     *catwalk.Provider

	modelType ModelType

	keyMap struct {
		Tab      key.Binding
		UpDown   key.Binding
		Select   key.Binding
		Edit     key.Binding
		Next     key.Binding
		Previous key.Binding
		Close    key.Binding
	}
	list     *ModelsList
	input    textinput.Model
	help     help.Model
	listArea image.Rectangle

	lastClickTime time.Time
	lastClickID   string
}

var _ Dialog = (*Models)(nil)

// NewModels creates a new Models dialog.
func NewModels(com *common.Common, isOnboarding bool) (*Models, error) {
	m := newModels(com, isOnboarding)
	if err := m.setProviderItems(); err != nil {
		return nil, err
	}
	return m, nil
}

// NewProviderModels limits a first-run choice to the account just connected.
func NewProviderModels(com *common.Common, provider catwalk.Provider) *Models {
	m := newModels(com, true)
	m.provider = &provider
	m.list.flat = true
	m.keyMap.Close = backKey
	m.keyMap.Edit.SetEnabled(false)
	m.input.Placeholder = "Filter models"
	m.setAccountModels()
	return m
}

func (m *Models) setAccountModels() {
	pc, _ := m.com.Config().Providers.Get(string(m.provider.ID))
	m.provider.Name = cmp.Or(m.provider.Name, pc.Name, string(m.provider.ID))
	group := NewModelGroup(m.com.Styles, "", false)
	for _, model := range pc.UsableModels() {
		if pc.Disable || model.ID == "" {
			continue
		}
		model.Name = cmp.Or(model.Name, model.ID)
		group.AppendItems(NewModelItem(m.com.Styles, *m.provider, model, ModelTypeLarge, false))
	}
	m.list.SetGroups(group)
	m.selectInitialModel("")
}

func newModels(com *common.Common, isOnboarding bool) *Models {
	t := com.Styles
	m := &Models{}
	m.com = com
	m.isOnboarding = isOnboarding

	help := help.New()
	help.Styles = t.DialogHelpStyles()

	m.help = help
	m.list = NewModelsList(t)
	m.list.Focus()
	m.list.SetSelected(0)

	m.input = textinput.New()
	m.input.SetVirtualCursor(false)
	m.input.Placeholder = onboardingModelInputPlaceholder
	m.input.SetStyles(com.Styles.TextInput)
	m.input.Focus()

	m.keyMap.Tab = key.NewBinding(
		key.WithKeys("tab", "shift+tab"),
		key.WithHelp("tab", "toggle type"),
	)
	m.keyMap.Select = key.NewBinding(
		key.WithKeys("enter", "ctrl+y"),
		key.WithHelp("enter", "confirm"),
	)
	m.keyMap.Edit = key.NewBinding(
		key.WithKeys("ctrl+e"),
		key.WithHelp("ctrl+e", "edit"),
	)
	m.keyMap.UpDown = upDownKey("choose")
	m.keyMap.Next = key.NewBinding(
		key.WithKeys("down", "ctrl+n"),
		key.WithHelp("↓", "next item"),
	)
	m.keyMap.Previous = key.NewBinding(
		key.WithKeys("up", "ctrl+p"),
		key.WithHelp("↑", "previous item"),
	)
	m.keyMap.Close = CloseKey
	// Onboarding cannot be left before a model is chosen.
	m.keyMap.Close.SetEnabled(!isOnboarding)

	return m
}

// ID implements Dialog.
func (m *Models) ID() string {
	return ModelsID
}

// ReloadProviders rebuilds the list from catalogs refreshed while the
// dialog was open, keeping the highlighted model.
func (m *Models) ReloadProviders() error {
	var selectedID string
	if item, ok := m.list.SelectedItem().(*ModelItem); ok {
		selectedID = item.ID()
	}
	if err := m.setProviderItems(); err != nil {
		return err
	}
	if m.list.SetSelectedItem(selectedID) {
		m.list.ScrollToSelected()
	}
	return nil
}

// HandleMsg implements Dialog.
func (m *Models) HandleMsg(msg tea.Msg) Action {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, m.keyMap.Close):
			return ActionClose{}
		case key.Matches(msg, m.keyMap.Previous):
			m.list.Focus()
			if m.list.IsSelectedFirst() {
				m.list.SelectLast()
			} else {
				m.list.SelectPrev()
			}
			m.list.ScrollToSelected()
		case key.Matches(msg, m.keyMap.Next):
			m.list.Focus()
			if m.list.IsSelectedLast() {
				m.list.SelectFirst()
			} else {
				m.list.SelectNext()
			}
			m.list.ScrollToSelected()
		case key.Matches(msg, m.keyMap.Select, m.keyMap.Edit):
			selectedItem := m.list.SelectedItem()
			if selectedItem == nil {
				break
			}

			modelItem, ok := selectedItem.(*ModelItem)
			if !ok {
				break
			}

			isEdit := key.Matches(msg, m.keyMap.Edit)

			return ActionSelectModel{
				Provider:       modelItem.prov,
				Model:          modelItem.SelectedModel(),
				ModelType:      modelItem.SelectedModelType(),
				ReAuthenticate: isEdit,
			}
		case key.Matches(msg, m.keyMap.Tab):
			if m.isOnboarding {
				break
			}
			if m.modelType == ModelTypeLarge {
				m.modelType = ModelTypeSmall
			} else {
				m.modelType = ModelTypeLarge
			}
			if err := m.setProviderItems(); err != nil {
				return ActionCmd{util.ReportError(err)}
			}
		default:
			return m.updateFilter(msg)
		}
	case tea.PasteMsg:
		if m.provider != nil {
			return m.updateFilter(msg)
		}
	case common.CoalescedWheelMsg:
		if image.Pt(msg.Mouse.X, msg.Mouse.Y).In(m.listArea) {
			m.list.ScrollBy(int(msg.DeltaY))
		}
	case tea.MouseClickMsg:
		return m.handleMouseClick(msg)
	}
	return nil
}

func (m *Models) updateFilter(msg tea.Msg) Action {
	prev := m.input.Value()
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	if value := m.input.Value(); value != prev {
		m.list.Focus()
		m.list.SetFilter(value)
		m.list.SelectFirst()
		m.list.ScrollToTop()
	}
	return ActionCmd{cmd}
}

// handleMouseClick selects a model item under the pointer and selects it
// for use on a quick second click, matching the sessions dialog
// behavior. Clicks on group headers, spacers, and the scrollbar column
// neither select nor reset the double-click state.
func (m *Models) handleMouseClick(msg tea.MouseClickMsg) Action {
	if msg.Button != tea.MouseLeft {
		m.resetMouseClick()
		return nil
	}
	area := m.listArea
	area.Max.X = min(area.Max.X, area.Min.X+m.list.Width())
	point := image.Pt(msg.X, msg.Y)
	if !point.In(area) {
		m.resetMouseClick()
		return nil
	}
	index, _ := m.list.ItemIndexAtPosition(point.X-area.Min.X, point.Y-area.Min.Y)
	if index < 0 {
		m.resetMouseClick()
		return nil
	}
	modelItem, ok := m.list.ItemAt(index).(*ModelItem)
	if !ok {
		m.resetMouseClick()
		return nil
	}
	m.list.Focus()
	m.list.List.SetSelected(index)
	m.list.ScrollToSelected()
	now := time.Now()
	if m.lastClickID == modelItem.ID() && now.Sub(m.lastClickTime) <= sessionDoubleClickThreshold {
		m.resetMouseClick()
		return ActionSelectModel{
			Provider:  modelItem.prov,
			Model:     modelItem.SelectedModel(),
			ModelType: modelItem.SelectedModelType(),
		}
	}
	m.lastClickTime = now
	m.lastClickID = modelItem.ID()
	return nil
}

func (m *Models) resetMouseClick() {
	m.lastClickTime = time.Time{}
	m.lastClickID = ""
}

// Cursor returns the cursor for the dialog.
func (m *Models) Cursor() *tea.Cursor {
	return InputCursor(m.com.Styles, m.input.Cursor())
}

// modelTypeRadioView returns the radio view for model type selection,
// using the short "Large"/"Small" labels when the full ones would not fit
// beside the title in width columns.
func (m *Models) modelTypeRadioView(width int) string {
	full := m.renderModelTypeRadio(ModelTypeLarge.String(), ModelTypeSmall.String())
	if lipgloss.Width(full) <= width {
		return full
	}
	return m.renderModelTypeRadio("Large", "Small")
}

func (m *Models) renderModelTypeRadio(largeLabel, smallLabel string) string {
	t := m.com.Styles
	textStyle := t.Radio.Label
	largeRadioStyle := t.Radio.Off
	smallRadioStyle := t.Radio.Off
	if m.modelType == ModelTypeLarge {
		largeRadioStyle = t.Radio.On
	} else {
		smallRadioStyle = t.Radio.On
	}

	largeRadio := largeRadioStyle.Padding(0, 1).Render()
	smallRadio := smallRadioStyle.Padding(0, 1).Render()

	return fmt.Sprintf("%s%s  %s%s",
		largeRadio, textStyle.Render(largeLabel),
		smallRadio, textStyle.Render(smallLabel))
}

// Draw implements [Dialog].
func (m *Models) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := m.com.Styles
	f := newPickerFrameForStep(t, area, defaultModelsDialogMaxWidth, defaultDialogHeight, &m.input, &m.help, m, m.isOnboarding)
	msg := emptyNoMatches
	if !m.list.HasModels() {
		msg = "No models available."
	}
	if m.isOnboarding {
		title := "To start, let’s choose a provider and model."
		if m.provider != nil {
			title = "Choose a model for " + m.provider.Name + "."
			if m.provider.ID == catwalk.InferenceProviderAzure {
				title = "Choose your Azure deployment."
			}
		}
		var cur *tea.Cursor
		m.listArea, cur = f.drawOnboarding(scr, area, m.list.List, title, "", msg)
		return cur
	}

	f.Title = "Switch Model"
	const titleGap = 1
	f.TitleInfo = m.modelTypeRadioView(f.innerWidth - t.Dialog.Title.GetHorizontalFrameSize() -
		lipgloss.Width(f.Title) - titleGap)
	f.addInput()
	f.addList(m.list, m.list.VisibleCount() == 0, msg, nil)

	cur := m.Cursor()
	view := f.Render()
	m.listArea = f.listArea(area, view)

	DrawCenterCursor(scr, area, view, cur)
	return cur
}

// ShortHelp returns the short help view.
func (m *Models) ShortHelp() []key.Binding {
	if m.isOnboarding {
		return dialogHelp(m.keyMap.Select, m.keyMap.Close, m.keyMap.UpDown)
	}
	edit := m.keyMap.Edit
	edit.SetEnabled(m.isSelectedConfigured())
	return dialogHelp(m.keyMap.Select, m.keyMap.Close, m.keyMap.UpDown, m.keyMap.Tab, edit)
}

// FullHelp returns the full help view.
func (m *Models) FullHelp() [][]key.Binding {
	return [][]key.Binding{m.ShortHelp()}
}

func (m *Models) isSelectedConfigured() bool {
	selectedItem := m.list.SelectedItem()
	if selectedItem == nil {
		return false
	}
	modelItem, ok := selectedItem.(*ModelItem)
	if !ok {
		return false
	}
	providerID := string(modelItem.prov.ID)
	_, isConfigured := m.com.Config().Providers.Get(providerID)
	return isConfigured
}

// setProviderItems sets the provider items in the list.
func (m *Models) setProviderItems() error {
	if m.provider != nil {
		m.setAccountModels()
		return nil
	}
	if !m.isOnboarding {
		m.input.Placeholder = m.modelType.Placeholder()
	}

	t := m.com.Styles
	cfg := m.com.Config()

	var selectedItemID string
	selectedType := m.modelType.Config()
	currentModel := cfg.Models[selectedType]
	recentItems := cfg.RecentModels[selectedType]

	// Track providers already added to avoid duplicates
	addedProviders := make(map[string]bool)

	// A stale catalog must not keep this dialog from opening: it is the
	// only way for the user to choose a model.
	knownProviders, err := m.com.Workspace.KnownProviders()
	if err != nil {
		if len(knownProviders) == 0 {
			return fmt.Errorf("failed to get providers: %w", err)
		}
		slog.Warn("Listing the previously known providers", "error", err)
	}

	containsProviderFunc := func(id string) func(p catwalk.Provider) bool {
		return func(p catwalk.Provider) bool {
			return p.ID == catwalk.InferenceProvider(id)
		}
	}

	// itemsMap contains the keys of added model items.
	itemsMap := make(map[string]*ModelItem)
	groups := []ModelGroup{}
	for id, p := range cfg.Providers.Seq2() {
		if p.Disable {
			continue
		}

		// Check if this provider is not in the known providers list
		if !slices.ContainsFunc(knownProviders, containsProviderFunc(id)) {
			provider := p.ToProvider()

			// Add this unknown provider to the list. The badge means the
			// provider can serve a request now, so one that declares an
			// OAuth flow it has not completed reads as unconfigured: its
			// models are listed, and selecting one opens the sign-in.
			name := cmp.Or(p.Name, id)

			addedProviders[id] = true

			// Hide nameless config overrides only while an OAuth catalog is
			// waiting to load; otherwise fall back to the model ID so custom
			// providers whose models omit a display name still appear.
			var models []catwalk.Model
			for _, model := range p.Models {
				if model.ID == "" {
					continue
				}
				if model.Name == "" {
					if p.Catalog != nil && p.NeedsSignIn() {
						continue
					}
					model.Name = model.ID
				}
				models = append(models, model)
			}

			group := NewModelGroup(t, name, !p.NeedsSignIn())
			if len(models) == 0 && p.UsesOAuth() {
				// The catalog sits behind the login, which may also be
				// stale or have failed to list models. The empty model ID
				// marks the sign-in hand-off, as for ChatGPT and Grok.
				group.AppendItems(NewModelItem(t, provider, catwalk.Model{Name: "Sign In to view the models"}, m.modelType, false))
			}
			for _, model := range models {
				item := NewModelItem(t, provider, model, m.modelType, false)
				group.AppendItems(item)
				itemsMap[item.ID()] = item
				if model.ID == currentModel.Model && string(provider.ID) == currentModel.Provider {
					selectedItemID = item.ID()
				}
			}
			if len(group.Items) > 0 {
				groups = append(groups, group)
			}
		}
	}

	// Now add known providers from the predefined list.
	// Providers already has Hyper at the front of the list.
	for _, provider := range knownProviders {
		providerID := string(provider.ID)
		if addedProviders[providerID] {
			continue
		}

		providerConfig, providerConfigured := cfg.Providers.Get(providerID)
		if providerConfigured && providerConfig.Disable {
			continue
		}

		displayProvider := provider
		if providerConfigured {
			displayProvider.Name = cmp.Or(providerConfig.Name, displayProvider.Name)
			modelIndex := make(map[string]int, len(displayProvider.Models))
			for i, model := range displayProvider.Models {
				modelIndex[model.ID] = i
			}
			for _, model := range providerConfig.Models {
				if model.ID == "" {
					continue
				}
				if idx, ok := modelIndex[model.ID]; ok {
					if model.Name != "" {
						displayProvider.Models[idx].Name = model.Name
					}
					continue
				}
				model.Name = cmp.Or(model.Name, model.ID)
				displayProvider.Models = append(displayProvider.Models, model)
				modelIndex[model.ID] = len(displayProvider.Models) - 1
			}
		}

		name := cmp.Or(displayProvider.Name, providerID)

		// A ChatGPT or Grok login lists only its subscription's models; the
		// API catalog would 404. Until that list is fetched, show the catalog.
		if subscriptionModels, _ := providerConfig.SubscriptionModels(); subscriptionModels != nil {
			group := NewModelGroup(t, name, true)
			for _, model := range subscriptionModels {
				item := NewModelItem(t, provider, model, m.modelType, false)
				group.AppendItems(item)
				itemsMap[item.ID()] = item
				if model.ID == currentModel.Model && string(provider.ID) == currentModel.Provider {
					selectedItemID = item.ID()
				}
			}
			if len(group.Items) > 0 {
				groups = append(groups, group)
			}
			continue
		}

		group := NewModelGroup(t, name, providerConfigured)
		for _, model := range displayProvider.Models {
			item := NewModelItem(t, provider, model, m.modelType, false)
			group.AppendItems(item)
			itemsMap[item.ID()] = item
			if model.ID == currentModel.Model && string(provider.ID) == currentModel.Provider {
				selectedItemID = item.ID()
			}
		}

		groups = append(groups, group)
	}

	if len(recentItems) > 0 {
		recentGroup := NewModelGroup(t, "Recently used", false)

		// Unlisted models are skipped, not pruned, so one whose provider is
		// only briefly missing returns with it.
		for _, recent := range recentItems {
			key := modelKey(recent.Provider, recent.Model)
			item, ok := itemsMap[key]
			if !ok {
				continue
			}

			// Show provider for recent items
			item = NewModelItem(t, item.prov, item.model, m.modelType, true)
			item.showProvider = true

			recentGroup.AppendItems(item)
			if recent.Model == currentModel.Model && recent.Provider == currentModel.Provider {
				selectedItemID = item.ID()
			}
		}

		if len(recentGroup.Items) > 0 {
			groups = append([]ModelGroup{recentGroup}, groups...)
		}
	}

	// Set model groups in the list.
	m.list.SetGroups(groups...)
	m.selectInitialModel(selectedItemID)

	return nil
}

func (m *Models) selectInitialModel(selectedItemID string) {
	if m.isOnboarding {
		// Onboarding offers a fresh choice: keep Hyper, the first provider,
		// and its first model visible even when startup derived a default
		// model from environment credentials.
		m.list.SelectFirst()
		m.list.ScrollToTop()
		return
	}
	if m.list.SetSelectedItem(selectedItemID) {
		m.list.ScrollToSelected()
		return
	}
	m.list.SelectFirst()
	m.list.ScrollToTop()
}

func modelKey(providerID, modelID string) string {
	if providerID == "" || modelID == "" {
		return ""
	}
	return providerID + ":" + modelID
}
