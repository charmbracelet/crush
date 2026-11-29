package dialog

import (
	"cmp"
	"fmt"
	"image"
	"log/slog"
	"maps"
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
	"github.com/charmbracelet/x/ansi"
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

// ModelPickerID is the identifier for the model picker used by the router
// editor.
const ModelPickerID = "model_picker"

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

	// pickerTarget, when set, turns the dialog into a model picker for
	// the router editor: only configured providers are listed and the
	// choice is returned as [ActionRouterModelPicked].
	pickerTarget string

	modelType ModelType
	providers []catwalk.Provider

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

	// A stale catalog must not keep this dialog from opening: it is the
	// only way for the user to choose a model.
	var err error
	m.providers, err = config.Providers(m.com.Config())
	if err != nil {
		if len(m.providers) == 0 {
			return nil, fmt.Errorf("failed to get providers: %w", err)
		}
		slog.Warn("Listing the previously known providers", "error", err)
	}

	if err := m.setProviderItems(); err != nil {
		return nil, fmt.Errorf("failed to set provider items: %w", err)
	}

	return m, nil
}

// NewModelPicker creates a model picker that returns its choice for the
// given router editor target.
func NewModelPicker(com *common.Common, target string) (*Models, error) {
	m, err := NewModels(com, false)
	if err != nil {
		return nil, err
	}
	m.pickerTarget = target
	if err := m.setProviderItems(); err != nil {
		return nil, err
	}
	m.input.Placeholder = "Choose a model"
	return m, nil
}

// ID implements Dialog.
func (m *Models) ID() string {
	if m.pickerTarget != "" {
		return ModelPickerID
	}
	return ModelsID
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

			if modelItem.IsRouter() {
				if isEdit || modelItem.routerNew {
					return ActionEditRouter{Name: modelItem.RouterName()}
				}
				return ActionSelectRouter{Name: modelItem.RouterName()}
			}

			if m.pickerTarget != "" {
				return ActionRouterModelPicked{
					Target: m.pickerTarget,
					Model:  modelItem.SelectedModel(),
				}
			}

			return ActionSelectModel{
				Provider:       modelItem.prov,
				Model:          modelItem.SelectedModel(),
				ModelType:      modelItem.SelectedModelType(),
				ReAuthenticate: isEdit,
			}
		case key.Matches(msg, m.keyMap.Tab):
			if m.isOnboarding || m.pickerTarget != "" {
				break
			}
			if m.modelType == ModelTypeLarge {
				m.modelType = ModelTypeSmall
			} else {
				m.modelType = ModelTypeLarge
			}
			if err := m.setProviderItems(); err != nil {
				return util.ReportError(err)
			}
		default:
			prevValue := m.input.Value()
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			value := m.input.Value()
			if value != prevValue {
				m.list.Focus()
				m.list.SetFilter(value)
				m.list.SelectFirst()
				m.list.ScrollToTop()
			}
			return ActionCmd{cmd}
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

// basePlaceholder returns the untruncated input placeholder.
func (m *Models) basePlaceholder() string {
	if m.isOnboarding {
		return onboardingModelInputPlaceholder
	}
	return m.modelType.Placeholder()
}

// Draw implements [Dialog].
func (m *Models) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := m.com.Styles
	f := newPickerFrame(t, area, defaultModelsDialogMaxWidth, defaultDialogHeight, &m.input, &m.help, m)
	// Ellipsize the placeholder instead of letting it cut off mid-word.
	m.input.Placeholder = ansi.Truncate(m.basePlaceholder(), f.inputWidth, "…")
	if m.isOnboarding {
		// Onboarding has no title or frame and sits below the logo.
		f.IsOnboarding = true
		f.height = max(0, area.Dy()-t.Dialog.View.GetVerticalBorderSize()-
			onboardingLogoHeight-onboardingTopGap(area.Dy()))
		f.AddPart(t.Dialog.PrimaryText.Render("To start, let's choose a provider and model."))
	} else if m.pickerTarget != "" {
		f.Title = "Choose Model"
	} else {
		f.Title = "Switch Model"
		const titleGap = 1
		f.TitleInfo = m.modelTypeRadioView(f.innerWidth - t.Dialog.Title.GetHorizontalFrameSize() -
			lipgloss.Width(f.Title) - titleGap)
	}
	f.addInput()

	msg := emptyNoMatches
	if !m.list.HasModels() {
		msg = "No models available."
	}
	f.addList(m.list, m.list.VisibleCount() == 0, msg, nil)

	cur := m.Cursor()
	view := f.Render()
	m.listArea = f.listArea(area, view)

	if m.isOnboarding {
		cur = adjustOnboardingInputCursor(t, cur)
		DrawOnboardingCursor(scr, area, view, cur)
	} else {
		DrawCenterCursor(scr, area, view, cur)
	}
	return cur
}

// ShortHelp returns the short help view.
func (m *Models) ShortHelp() []key.Binding {
	if m.isOnboarding {
		return dialogHelp(m.keyMap.Select, m.keyMap.Close, m.keyMap.UpDown)
	}
	h := []key.Binding{m.keyMap.UpDown}
	if m.pickerTarget == "" {
		h = append(h, m.keyMap.Tab)
	}
	if m.isSelectedRouter() {
		h = append(h, key.NewBinding(key.WithKeys("ctrl+e"), key.WithHelp("ctrl+e", "edit router")))
	} else if m.pickerTarget == "" && m.isSelectedConfigured() {
		h = append(h, m.keyMap.Edit)
	}
	return dialogHelp(m.keyMap.Select, m.keyMap.Close, h...)
}

// FullHelp returns the full help view.
func (m *Models) FullHelp() [][]key.Binding {
	return [][]key.Binding{m.ShortHelp()}
}

func (m *Models) isSelectedRouter() bool {
	modelItem, ok := m.list.SelectedItem().(*ModelItem)
	return ok && modelItem.router != ""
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
	t := m.com.Styles
	cfg := m.com.Config()

	var selectedItemID string
	selectedType := m.modelType.Config()
	currentModel := cfg.Models[selectedType]
	recentItems := cfg.RecentModels[selectedType]

	// Track providers already added to avoid duplicates
	addedProviders := make(map[string]bool)

	// Get a list of known providers to compare against
	knownProviders, err := config.Providers(cfg)
	if err != nil && len(knownProviders) == 0 {
		return fmt.Errorf("failed to get providers: %w", err)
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
		// TypeSafe models can't chat; they are only offered as router
		// classifiers in the picker.
		if p.Type == config.ProviderTypeTypeSafe && m.pickerTarget == "" {
			continue
		}

		// Check if this provider is not in the known providers list
		if !slices.ContainsFunc(knownProviders, containsProviderFunc(id)) ||
			!slices.ContainsFunc(m.providers, containsProviderFunc(id)) {
			provider := p.ToProvider()

			// Add this unknown provider to the list. The badge means the
			// provider can serve a request now, so one that declares an
			// OAuth flow it has not completed reads as unconfigured: its
			// models are listed, and selecting one opens the sign-in.
			name := cmp.Or(p.Name, id)

			addedProviders[id] = true

			// A nameless model is a config override (a reasoning effort,
			// say) for one the catalog has not listed yet: nothing to show.
			models := slices.DeleteFunc(slices.Clone(p.Models), func(model catwalk.Model) bool {
				return model.Name == ""
			})

			group := NewModelGroup(t, name, !p.NeedsSignIn())
			if len(models) == 0 && p.UsesOAuth() {
				// The catalog sits behind the login, which may also be
				// stale or have failed to list models. The empty model ID
				// marks the sign-in hand-off, as for ChatGPT and Grok.
				group.AppendItems(NewModelItem(t, provider, catwalk.Model{Name: "Sign in to view the models"}, m.modelType, false))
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
	for _, provider := range m.providers {
		providerID := string(provider.ID)
		if addedProviders[providerID] {
			continue
		}

		providerConfig, providerConfigured := cfg.Providers.Get(providerID)
		if providerConfigured && providerConfig.Disable {
			continue
		}
		if m.pickerTarget != "" && !providerConfigured {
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

	// The picker lists configured providers only, so the recent list would
	// look stale against it; skip it rather than prune the user's recents.
	if len(recentItems) > 0 && m.pickerTarget == "" {
		recentGroup := NewModelGroup(t, "Recently used", false)

		var validRecentItems []config.SelectedModel
		for _, recent := range recentItems {
			key := modelKey(recent.Provider, recent.Model)
			item, ok := itemsMap[key]
			if !ok {
				continue
			}

			// Show provider for recent items
			item = NewModelItem(t, item.prov, item.model, m.modelType, true)
			item.showProvider = true

			validRecentItems = append(validRecentItems, recent)
			recentGroup.AppendItems(item)
			if recent.Model == currentModel.Model && recent.Provider == currentModel.Provider {
				selectedItemID = item.ID()
			}
		}

		if len(validRecentItems) != len(recentItems) {
			// FIXME: Does this need to be here? Is it mutating the config during a read?
			if err := m.com.Workspace.SetConfigField(config.ScopeGlobal, fmt.Sprintf("recent_models.%s", selectedType), validRecentItems); err != nil {
				return fmt.Errorf("failed to update recent models: %w", err)
			}
		}

		if len(recentGroup.Items) > 0 {
			groups = append([]ModelGroup{recentGroup}, groups...)
		}
	}

	// Routers stand in for the large model, so they only appear on the
	// Large tab of the regular dialog.
	if m.pickerTarget == "" && !m.isOnboarding && m.modelType == ModelTypeLarge {
		routerGroup := NewModelGroup(t, "Routers", false)
		for _, name := range slices.Sorted(maps.Keys(cfg.Routers)) {
			item := NewRouterItem(t, name, fmt.Sprintf("%d routes", len(cfg.Routers[name].Routes)))
			routerGroup.AppendItems(item)
			if name == cfg.ActiveRouter {
				selectedItemID = item.ID()
			}
		}
		routerGroup.AppendItems(NewRouterCreateItem(t))
		groups = append([]ModelGroup{routerGroup}, groups...)
	}

	// Set model groups in the list.
	m.list.SetGroups(groups...)
	m.selectInitialModel(selectedItemID)

	// Update placeholder based on model type
	if !m.isOnboarding {
		m.input.Placeholder = m.modelType.Placeholder()
	}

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
	m.list.SetSelectedItem(selectedItemID)
	if selectedItemID != "" {
		m.list.ScrollToSelected()
	} else {
		m.list.ScrollToTop()
	}
}

func modelKey(providerID, modelID string) string {
	if providerID == "" || modelID == "" {
		return ""
	}
	return providerID + ":" + modelID
}
