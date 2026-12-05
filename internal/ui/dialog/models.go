package dialog

import (
	"cmp"
	"fmt"
	"image"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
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
	onboardingModelInputPlaceholder = "Filter models"
	largeModelInputPlaceholder      = "Choose a model for large, complex tasks"
	smallModelInputPlaceholder      = "Choose a model for small, simple tasks"
)

// ModelsID is the identifier for the model selection dialog.
const ModelsID = "models"

const (
	defaultModelsDialogMaxWidth = 64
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
	// filterOpen hides the search field until the user asks for it, so the
	// picker opens as a list rather than a form.
	filterOpen bool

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
		Filter   key.Binding
	}
	list     *ModelsList
	input    textinput.Model
	help     help.Model
	listArea image.Rectangle

	lastClickTime time.Time
	lastClickID   string

	// breadcrumb is the trail of dialogs opened to reach this
	// one, shown ahead of the title. Empty at the bottom of the stack.
	breadcrumb string
}

var _ Dialog = (*Models)(nil)

// NewModels creates a new Models dialog.
func NewModels(com *common.Common, isOnboarding bool) (*Models, error) {
	t := com.Styles
	m := &Models{}
	m.com = com
	m.isOnboarding = isOnboarding
	m.filterOpen = isOnboarding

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
	if isOnboarding {
		m.input.Focus()
	} else {
		// The regular picker opens as a list. A focused but hidden input
		// would still consume keystrokes and filter the list invisibly.
		m.setFilterOpen(false)
	}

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
	m.keyMap.Filter = key.NewBinding(
		key.WithKeys("/"),
		key.WithHelp("/", "filter"),
	)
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

// ID implements Dialog.
func (m *Models) ID() string {
	return ModelsID
}

// HandleMsg implements Dialog.
func (m *Models) HandleMsg(msg tea.Msg) Action {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, m.keyMap.Close):
			if !m.isOnboarding && m.filterOpen {
				m.closeFilter()
				return nil
			}
			return ActionClose{}
		case !m.isOnboarding && key.Matches(msg, m.keyMap.Filter):
			return ActionCmd{m.openFilter()}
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
				return util.ReportError(err)
			}
		default:
			var cmds []tea.Cmd
			// Typing a word character while the field is hidden opens it
			// with that character, so filtering stays one keystroke away.
			if !m.isOnboarding && !m.filterOpen && len(msg.Text) == 1 {
				for _, r := range msg.Text {
					if unicode.IsLetter(r) || unicode.IsDigit(r) {
						cmds = append(cmds, m.openFilter())
						break
					}
				}
			}
			prevValue := m.input.Value()
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			cmds = append(cmds, cmd)
			value := m.input.Value()
			if value != prevValue {
				m.list.Focus()
				m.list.SetFilter(value)
				m.list.SelectFirst()
				m.list.ScrollToTop()
			}
			return ActionCmd{tea.Batch(cmds...)}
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

// setFilterOpen reveals or hides the filter field and keeps input focus in
// sync: a blurred input cannot consume keys meant for the list.
func (m *Models) setFilterOpen(open bool) tea.Cmd {
	m.filterOpen = open
	if open {
		return m.input.Focus()
	}
	m.input.Blur()
	return nil
}

// openFilter reveals the filter field and focuses it.
func (m *Models) openFilter() tea.Cmd {
	return m.setFilterOpen(true)
}

// closeFilter hides the filter field and clears its query.
func (m *Models) closeFilter() {
	m.setFilterOpen(false)
	m.input.SetValue("")
	m.list.SetFilter("")
	m.list.SelectFirst()
	m.list.ScrollToTop()
}

// Cursor returns the cursor for the dialog. There is no cursor while the
// filter is hidden, because there is no input field on screen to host it.
func (m *Models) Cursor() *tea.Cursor {
	if !m.isOnboarding && !m.filterOpen {
		return nil
	}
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

// emptyListMessage states why the list shows nothing: no models are
// available at all, or none match what was typed, with the way out.
func (m *Models) emptyListMessage() string {
	switch {
	case !m.list.HasModels():
		return "No models available."
	case m.input.Value() != "":
		return fmt.Sprintf("No model matches %q. esc clears.", m.input.Value())
	default:
		return emptyNoMatches
	}
}

// basePlaceholder returns the untruncated input placeholder.
func (m *Models) basePlaceholder() string {
	if m.isOnboarding {
		return onboardingModelInputPlaceholder
	}
	return m.modelType.Placeholder()
}

// Draw implements [Dialog].
// SetBreadcrumb implements [BreadcrumbSink]. The overlay sets the trail
// before each draw; an empty trail means this dialog is the bottom of
// the stack.
func (m *Models) SetBreadcrumb(trail string) {
	m.breadcrumb = trail
}

// DialogTitle implements [TitledDialog].
func (m *Models) DialogTitle() string { return "model" }

func (m *Models) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := m.com.Styles
	f := newPickerFrame(t, area, defaultModelsDialogMaxWidth, defaultDialogHeight, &m.input, &m.help, m)
	f.Breadcrumb = m.breadcrumb
	// Ellipsize the placeholder instead of letting it cut off mid-word.
	m.input.Placeholder = ansi.Truncate(m.basePlaceholder(), f.inputWidth, "…")
	if m.isOnboarding {
		// Onboarding has no frame and sits below the wordmark. Its title
		// and subtitle answer "what is this" from inside the dialog, so
		// there is no intro line floating above the list.
		mp := t.Dialog.Models.ModelPicker
		f.IsOnboarding = true
		f.height = max(0, area.Dy()-t.Dialog.View.GetVerticalBorderSize()-
			onboardingLogoHeight-onboardingTopGap(area.Dy()))
		f.AddPart(mp.Title.Render("Choose a model to begin"))
		f.AddPart(t.Dialog.SecondaryText.Render("You can change this anytime with ctrl+l."))
	} else {
		// The zen picker trades the gradient banner for a small wordmark,
		// a horizontal hairline and a quiet frame.
		mp := t.Dialog.Models.ModelPicker
		f.ViewStyle = mp.View
		const title = "model"
		wordmark := mp.Title.Render(title)
		radio := m.modelTypeRadioView(f.innerWidth - len(title) - 2)
		radioWidth := lipgloss.Width(radio)
		switch {
		case len(title)+radioWidth+2 <= f.innerWidth:
			// The hairline fills whatever is left between the wordmark
			// and the Large/Small switch.
			ruleWidth := f.innerWidth - len(title) - radioWidth - 2
			rule := lipgloss.NewStyle().Foreground(mp.RuleColor).
				Render(strings.Repeat(styles.SectionSeparator, ruleWidth))
			f.AddPart(wordmark + " " + rule + " " + radio)
		case radioWidth <= f.innerWidth:
			// Too narrow for the wordmark: keep the switch so the user
			// can still see which model size is selected.
			f.AddPart(radio)
		case len(title) <= f.innerWidth:
			f.AddPart(wordmark)
		}
	}
	if m.isOnboarding || m.filterOpen {
		f.addInput()
	}

	f.addList(m.list, m.list.VisibleCount() == 0, m.emptyListMessage(), nil)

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
	selectKey := m.keyMap.Select
	selectKey.SetHelp("enter", "use")
	chooseKey := m.keyMap.UpDown
	chooseKey.SetHelp("↑↓", "choose")
	tabKey := m.keyMap.Tab
	tabKey.SetHelp("tab", "large/small")
	edit := m.keyMap.Edit
	edit.SetHelp("ctrl+e", "reconnect")
	edit.SetEnabled(m.isSelectedConfigured())
	closeKey := m.keyMap.Close
	if m.filterOpen {
		// Escape clears the query while the field is showing; it only
		// exits the picker on the next press.
		closeKey.SetHelp("esc", "clear")
	}
	rest := []key.Binding{chooseKey, tabKey}
	if !m.filterOpen {
		rest = append(rest, m.keyMap.Filter)
	}
	rest = append(rest, edit)
	return dialogHelp(selectKey, closeKey, rest...)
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

		// Check if this provider is not in the known providers list
		if !slices.ContainsFunc(knownProviders, containsProviderFunc(id)) ||
			!slices.ContainsFunc(m.providers, containsProviderFunc(id)) {
			provider := p.ToProvider()

			// Add this unknown provider to the list
			name := cmp.Or(p.Name, id)

			addedProviders[id] = true

			group := NewModelGroup(t, name, true)
			for _, model := range p.Models {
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

		// The regular picker only lists providers that are set up. A
		// provider absent from the config has no credential (the loader
		// drops credential-less known providers), so listing its catalog
		// would only offer models that cannot run. Onboarding keeps the
		// full catalog so a new user can choose a provider to sign in to.
		if !providerConfigured && !m.isOnboarding {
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
