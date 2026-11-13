package dialog

import (
	"image"
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

const (
	ThemeID = "theme"

	// newThemeItemName is the sentinel name for the "New Theme…" entry.
	newThemeItemName = "__new_theme__"
)

type themesMode uint8

const (
	themesModeNormal themesMode = iota
	themesModeRenaming
	themesModeDeleting
)

// Theme is the theme management dialog. It lists all available themes
// with shortcuts to switch, rename, and create new themes.
type Theme struct {
	scrollbar
	com   *common.Common
	help  help.Model
	list  *list.FilterableList
	input textinput.Model

	mode          themesMode
	selectedIndex int
	bodyArea      image.Rectangle
	bodyOrigin    image.Point
	pointer       hoverPointer
	blurred       bool
	clickItem     *ThemeItem
	clickTime     time.Time

	keyMap struct {
		Select        key.Binding
		Next          key.Binding
		Previous      key.Binding
		UpDown        key.Binding
		EditTheme     key.Binding
		Rename        key.Binding
		Revert        key.Binding
		Delete        key.Binding
		ConfirmRename key.Binding
		CancelRename  key.Binding
		ConfirmDelete key.Binding
		CancelDelete  key.Binding
		Close         key.Binding
	}
}

// ThemeSectionHeader is a non-selectable section divider in the theme
// list. It renders as a titled horizontal rule via common.Section.
type ThemeSectionHeader struct {
	*list.Versioned
	title string
	t     *styles.Styles
}

func (h *ThemeSectionHeader) Filter() string { return "" }
func (h *ThemeSectionHeader) Render(width int) string {
	// Leave the same right padding as the item rows so the rule does not
	// touch the dialog border.
	return common.Section(h.t, " "+h.title+" ", max(0, width-h.t.Dialog.NormalItem.GetPaddingRight()))
}

// themeSpacer is a filterable spacer that adds vertical space between
// sections in the theme list. Unlike list.SpacerItem it satisfies
// FilterableItem so it can live in a FilterableList.
type themeSpacer struct {
	*list.Versioned
	height int
}

func (s *themeSpacer) Filter() string          { return "" }
func (s *themeSpacer) Render(width int) string { return strings.Repeat("\n", s.height) }

// ThemeItem represents a single theme entry in the picker.
type ThemeItem struct {
	pickerRow
	name       string
	label      string
	isCurrent  bool
	overridden bool
	t          *styles.Styles
	hideInfo   bool

	mode        themesMode
	renameInput textinput.Model
}

var (
	_ Dialog              = (*Theme)(nil)
	_ ListItem            = (*ThemeItem)(nil)
	_ list.FilterableItem = (*ThemeSectionHeader)(nil)
)

// NewTheme creates a new theme management dialog.
func NewTheme(com *common.Common) *Theme {
	th := &Theme{com: com}

	h := help.New()
	h.Styles = com.Styles.DialogHelpStyles()
	th.help = h

	th.list = list.NewFilterableList()
	th.list.Focus()

	th.input = textinput.New()
	th.input.SetVirtualCursor(false)
	th.input.Placeholder = "Type to filter"
	th.input.SetStyles(com.Styles.TextInput)
	th.input.Focus()

	th.keyMap.Select = key.NewBinding(
		key.WithKeys("enter", "ctrl+y"),
		key.WithHelp("enter", "confirm"),
	)
	th.keyMap.Next = key.NewBinding(
		key.WithKeys("down", "ctrl+n"),
		key.WithHelp("↓", "next item"),
	)
	th.keyMap.Previous = key.NewBinding(
		key.WithKeys("up", "ctrl+p"),
		key.WithHelp("↑", "previous item"),
	)
	th.keyMap.UpDown = upDownKey("choose")
	th.keyMap.EditTheme = key.NewBinding(
		key.WithKeys("ctrl+e"),
		key.WithHelp("ctrl+e", "edit"),
	)
	th.keyMap.Rename = key.NewBinding(
		key.WithKeys("ctrl+r"),
		key.WithHelp("ctrl+r", "rename"),
	)
	th.keyMap.Revert = key.NewBinding(
		key.WithKeys("ctrl+d"),
		key.WithHelp("ctrl+d", "revert"),
	)
	th.keyMap.Delete = key.NewBinding(
		key.WithKeys("ctrl+x"),
		key.WithHelp("ctrl+x", "delete"),
	)
	th.keyMap.ConfirmDelete = key.NewBinding(
		key.WithKeys("y", "enter"),
		key.WithHelp("y", "delete"),
	)
	th.keyMap.CancelDelete = key.NewBinding(
		key.WithKeys("n", "esc"),
		key.WithHelp("n", "cancel"),
	)
	th.keyMap.ConfirmRename = key.NewBinding(
		key.WithKeys("enter"),
		key.WithHelp("enter", "confirm"),
	)
	th.keyMap.CancelRename = cancelKey
	th.keyMap.Close = CloseKey

	th.setThemeItems()
	return th
}

func (th *Theme) ID() string {
	return ThemeID
}

// RefreshThemes rebuilds the theme list after on-disk changes (e.g. the
// theme editor saved an override), so labels like "(overridden)" and the
// revert keybind update immediately. The selection moves to selectName
// when it still exists.
func (th *Theme) RefreshThemes(selectName string) {
	th.setThemeItems()
	for i, item := range th.list.FilteredItems() {
		if ti, ok := item.(*ThemeItem); ok && strings.EqualFold(ti.name, selectName) {
			th.list.SetSelected(i)
			break
		}
	}
}

// RefreshStyles invalidates cached renders on all theme items so they
// pick up in-place style mutations after a theme switch or preview.
func (th *Theme) RefreshStyles() {
	// The input and help models keep their own copies of style structs,
	// so re-apply them to pick up the previewed theme's colors.
	th.input.SetStyles(th.com.Styles.TextInput)
	th.help.Styles = th.com.Styles.DialogHelpStyles()
	// Every row, not just the filtered ones: a row hidden by the filter
	// keeps its cached colors until it is refreshed too.
	refreshItems(th.list.Items())
}

// isSelectableThemeItem reports whether the item at the given index is a
// selectable ThemeItem (not a section header or spacer).
func (th *Theme) isSelectableThemeItem(idx int) bool {
	_, ok := th.list.ItemAt(idx).(*ThemeItem)
	return ok
}

func hasThemeItem(items []list.Item) bool {
	for _, item := range items {
		if _, ok := item.(*ThemeItem); ok {
			return true
		}
	}
	return false
}

// hasSelectableTheme reports whether the filtered list contains a theme item.
func (th *Theme) hasSelectableTheme() bool {
	return hasThemeItem(th.list.FilteredItems())
}

// selectNextTheme skips section headers and spacers when moving down.
func (th *Theme) selectNextTheme() {
	if !th.hasSelectableTheme() {
		return
	}
	for {
		if th.list.IsSelectedLast() {
			th.list.SelectFirst()
			th.list.ScrollToTop()
		} else {
			th.list.SelectNext()
		}
		if th.isSelectableThemeItem(th.list.Selected()) {
			return
		}
	}
}

// selectPrevTheme skips section headers and spacers when moving up.
func (th *Theme) selectPrevTheme() {
	if !th.hasSelectableTheme() {
		return
	}
	for {
		if th.list.IsSelectedFirst() {
			th.list.SelectLast()
			th.list.ScrollToBottom()
		} else {
			th.list.SelectPrev()
		}
		if th.isSelectableThemeItem(th.list.Selected()) {
			return
		}
	}
}

func (th *Theme) HandleMsg(msg tea.Msg) Action {
	if wheel, ok := msg.(common.CoalescedWheelMsg); ok && !th.wheelOver(wheel) {
		return nil
	}
	th.pointer.track(msg)
	switch msg.(type) {
	case tea.BlurMsg:
		th.blurred = true
	case tea.FocusMsg:
		th.blurred = false
	}
	switch msg.(type) {
	case tea.BlurMsg, tea.FocusMsg, tea.WindowSizeMsg, tea.KeyPressMsg, tea.PasteMsg, common.CoalescedWheelMsg:
		th.bodyArea = image.Rectangle{}
		th.clickItem = nil
	}
	if offset, scroll, handled := th.handleMsg(msg); handled {
		th.clickItem = nil
		if scroll {
			th.list.ScrollBy(offset - th.list.Offset())
			th.bodyArea = image.Rectangle{}
		}
		return nil
	}
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		switch th.mode {
		case themesModeDeleting:
			switch {
			case key.Matches(msg, th.keyMap.ConfirmDelete):
				action := th.confirmDelete()
				th.mode = themesModeNormal
				th.setThemeItems()
				return action
			case key.Matches(msg, th.keyMap.CancelDelete):
				th.mode = themesModeNormal
				th.setThemeItems()
			}
		case themesModeRenaming:
			switch {
			case key.Matches(msg, th.keyMap.ConfirmRename):
				action := th.confirmRename()
				th.setThemeItems()
				return action
			case key.Matches(msg, th.keyMap.CancelRename):
				th.mode = themesModeNormal
				th.setThemeItems()
			default:
				item := th.list.SelectedItem()
				if item == nil {
					return nil
				}
				if themeItem, ok := item.(*ThemeItem); ok {
					return themeItem.HandleInput(msg)
				}
			}
		default:
			switch {
			case key.Matches(msg, th.keyMap.Close):
				return ActionRevertThemePreview{}
			case key.Matches(msg, th.keyMap.EditTheme):
				selectedItem := th.list.SelectedItem()
				if selectedItem == nil {
					break
				}
				themeItem, ok := selectedItem.(*ThemeItem)
				if !ok || themeItem.name == newThemeItemName {
					break
				}
				return ActionEditTheme{Name: themeItem.name}
			case key.Matches(msg, th.keyMap.Rename):
				selectedItem := th.list.SelectedItem()
				if selectedItem == nil {
					break
				}
				themeItem, ok := selectedItem.(*ThemeItem)
				if !ok || themeItem.name == newThemeItemName {
					break
				}
				if styles.IsBuiltinTheme(themeItem.name) {
					break
				}
				th.selectedIndex = th.list.Selected()
				th.mode = themesModeRenaming
				th.setThemeItems()
			case key.Matches(msg, th.keyMap.Delete):
				if !th.canDeleteSelected() {
					break
				}
				th.selectedIndex = th.list.Selected()
				th.mode = themesModeDeleting
				th.setThemeItems()
			case key.Matches(msg, th.keyMap.Revert):
				selectedItem := th.list.SelectedItem()
				if selectedItem == nil {
					break
				}
				themeItem, ok := selectedItem.(*ThemeItem)
				if !ok || themeItem.name == newThemeItemName || !themeItem.overridden {
					break
				}
				return ActionRevertOverriddenTheme{Name: themeItem.name}
			case key.Matches(msg, th.keyMap.Previous):
				th.list.Focus()
				th.selectPrevTheme()
				th.list.ScrollToSelected()
				return th.previewAction()
			case key.Matches(msg, th.keyMap.Next):
				th.list.Focus()
				th.selectNextTheme()
				th.list.ScrollToSelected()
				return th.previewAction()
			case key.Matches(msg, th.keyMap.Select):
				return th.selectAction()
			default:
				var cmd tea.Cmd
				th.input, cmd = th.input.Update(msg)
				value := th.input.Value()
				th.list.SetFilter(value)
				th.list.ScrollToTop()
				// Select first selectable item after filtering.
				th.list.SetSelected(0)
				if !th.isSelectableThemeItem(0) {
					th.selectNextTheme()
				}
				return ActionCmd{cmd}
			}
		}
	case common.CoalescedWheelMsg:
		if msg.DeltaY != 0 && th.wheelOver(msg) {
			th.list.ScrollBy(int(msg.DeltaY))
			th.scrolled = true
		}
	case tea.MouseClickMsg:
		if msg.Button != tea.MouseLeft || th.mode != themesModeNormal {
			return nil
		}
		index := th.themeIndexAt(image.Pt(msg.X, msg.Y))
		if index < 0 {
			th.clickItem = nil
			return nil
		}
		th.list.SetSelected(index)
		th.scrolled = true
		item := th.selectedThemeItem()
		if item != nil && item.name == newThemeItemName {
			th.clickItem = nil
			return th.selectAction()
		}
		now := time.Now()
		if th.clickItem == item && now.Sub(th.clickTime) <= 400*time.Millisecond {
			th.clickItem = nil
			return th.selectAction()
		}
		th.clickItem, th.clickTime = item, now
		return th.previewAction()
	}
	return nil
}

// HandlesHover requests motion reports even when the list has no scrollbar.
func (th *Theme) HandlesHover() bool { return true }

func (th *Theme) themeIndexAt(point image.Point) int {
	if !point.In(th.bodyArea) {
		return -1
	}
	index, line := th.list.ItemIndexAtPosition(point.X-th.bodyOrigin.X, point.Y-th.bodyOrigin.Y)
	// Theme rows are single lines. Never activate a clipped or wrapped row.
	if line != 0 || !th.isSelectableThemeItem(index) || lipgloss.Height(th.list.ItemAt(index).Render(th.list.Width())) != 1 {
		return -1
	}
	return index
}

func (th *Theme) selectAction() Action {
	item := th.selectedThemeItem()
	if item == nil {
		return nil
	}
	if item.name == newThemeItemName {
		return ActionOpenDialog{ThemeNewID}
	}
	return ActionSwitchTheme{Theme: item.name}
}

func (th *Theme) confirmDelete() Action {
	item := th.selectedThemeItem()
	if item == nil || item.name == newThemeItemName {
		return nil
	}
	return ActionDeleteTheme{Name: item.name}
}

// canDeleteSelected reports whether the currently selected theme item
// supports deletion (user-defined, not the sentinel). Built-in themes
// and overrides use revert instead.
func (th *Theme) canDeleteSelected() bool {
	item := th.selectedThemeItem()
	if item == nil || item.name == newThemeItemName {
		return false
	}
	return !styles.IsBuiltinTheme(item.name)
}

func (th *Theme) confirmRename() Action {
	item := th.selectedThemeItem()
	th.mode = themesModeNormal
	if item == nil {
		return nil
	}
	newName := strings.TrimSpace(item.InputValue())
	if newName == "" {
		return nil
	}
	oldName := item.name
	if strings.EqualFold(newName, oldName) {
		return nil
	}
	return ActionRenameTheme{OldName: oldName, NewName: newName}
}

func (th *Theme) selectedThemeItem() *ThemeItem {
	if item := th.list.SelectedItem(); item != nil {
		if ti, ok := item.(*ThemeItem); ok {
			return ti
		}
	}
	return nil
}

func (th *Theme) previewAction() Action {
	selectedItem := th.list.SelectedItem()
	if selectedItem == nil {
		return nil
	}
	themeItem, ok := selectedItem.(*ThemeItem)
	if !ok || themeItem.name == newThemeItemName {
		return nil
	}
	return ActionPreviewTheme{Theme: themeItem.name}
}

// currentThemeName returns the active theme name from config, defaulting
// to the built-in default when unset.
func (th *Theme) currentThemeName() string {
	cfg := th.com.Config()
	if cfg == nil || cfg.Options == nil || cfg.Options.TUI == nil || cfg.Options.TUI.ActiveTheme == "" {
		return "charmtone-panther"
	}
	return cfg.Options.TUI.ActiveTheme
}

func (th *Theme) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := th.com.Styles
	f := newPickerFrame(t, area, defaultDialogMaxWidth, defaultDialogHeight, &th.input, &th.help, th)
	f.Title = "Themes"
	var cur *tea.Cursor
	var renaming *ThemeItem
	messageHeight := 0
	switch th.mode {
	case themesModeDeleting:
		f.TitleStyle = t.Dialog.Sessions.DeletingTitle
		f.TitleGradientFromColor = t.Dialog.Sessions.DeletingTitleGradientFromColor
		f.TitleGradientToColor = t.Dialog.Sessions.DeletingTitleGradientToColor
		f.ViewStyle = t.Dialog.Sessions.DeletingView
		f.AddPart(t.Dialog.Sessions.DeletingMessage.Render("Delete this theme?"))
	case themesModeRenaming:
		f.TitleStyle = t.Dialog.Sessions.RenamingingTitle
		f.TitleGradientFromColor = t.Dialog.Sessions.RenamingTitleGradientFromColor
		f.TitleGradientToColor = t.Dialog.Sessions.RenamingTitleGradientToColor
		f.ViewStyle = t.Dialog.Sessions.RenamingView
		message := t.Dialog.Sessions.RenamingingMessage.Render("Rename this theme?")
		f.AddPart(message)
		renaming = th.selectedThemeItem()
		if renaming == nil {
			return nil
		}
		cur = renaming.Cursor()
		messageHeight = lipgloss.Height(message)
	default:
		f.addInput()
		cur = InputCursor(t, th.input.Cursor())
	}

	visibleCount := th.list.Len()
	f.scrollbar = &th.scrollbar
	f.addList(th.list, !th.hasSelectableTheme(), emptyNoMatches, func(int) {
		if th.list.Height() >= visibleCount {
			th.list.ScrollToTop()
		} else if !th.scrolled {
			th.list.ScrollToSelected()
		}
		if renaming != nil {
			start, end := th.list.VisibleItemIndices()
			cur = renameCursorOffset(t, cur, messageHeight, start, end, th.list.Selected())
		}
	})
	view := f.Render()
	f.placeScrollbar(area, view)
	origin, rows := f.listArea(area, view)
	th.bodyOrigin = origin
	th.bodyArea = image.Rect(origin.X, origin.Y, origin.X+th.list.Width(), origin.Y+th.list.Height()).Intersect(rows)
	if th.blurred {
		th.bodyArea = image.Rectangle{}
	}
	th.content = th.bodyArea

	DrawCenterCursor(scr, area, view, cur)
	// Theme rows are single lines, so the hovered row is the pointer's line.
	if th.pointer.shown && th.mode == themesModeNormal {
		if index := th.themeIndexAt(th.pointer.at); index >= 0 {
			row := image.Rect(th.bodyArea.Min.X, th.pointer.at.Y, th.bodyArea.Max.X, th.pointer.at.Y+1)
			common.PaintHover(scr, t, row)
		}
	}
	return cur
}

// canRenameSelected reports whether the currently selected theme item
// supports renaming (user-defined, not the sentinel).
func (th *Theme) canRenameSelected() bool {
	item := th.selectedThemeItem()
	if item == nil || item.name == newThemeItemName {
		return false
	}
	return !styles.IsBuiltinTheme(item.name)
}

// canEditSelected reports whether the currently selected theme item
// supports editing (not the sentinel).
func (th *Theme) canEditSelected() bool {
	item := th.selectedThemeItem()
	return item != nil && item.name != newThemeItemName
}

// canRevertSelected reports whether the currently selected theme item is a
// built-in whose colors have been overridden, so it can be reset to the
// original built-in palette.
func (th *Theme) canRevertSelected() bool {
	item := th.selectedThemeItem()
	return item != nil && item.name != newThemeItemName && item.overridden
}

func (th *Theme) ShortHelp() []key.Binding {
	switch th.mode {
	case themesModeDeleting:
		return []key.Binding{
			th.keyMap.ConfirmDelete,
			th.keyMap.CancelDelete,
		}
	case themesModeRenaming:
		return []key.Binding{
			th.keyMap.ConfirmRename,
			th.keyMap.CancelRename,
		}
	}
	bindings := dialogHelp(th.keyMap.Select, th.keyMap.Close, th.keyMap.UpDown)
	if th.mode == themesModeNormal {
		if th.canEditSelected() {
			bindings = append(bindings, th.keyMap.EditTheme)
		}
		if th.canRenameSelected() {
			bindings = append(bindings, th.keyMap.Rename)
		}
		if th.canRevertSelected() {
			bindings = append(bindings, th.keyMap.Revert)
		}
		if th.canDeleteSelected() {
			bindings = append(bindings, th.keyMap.Delete)
		}
	}
	return bindings
}

func (th *Theme) FullHelp() [][]key.Binding {
	if th.mode == themesModeRenaming {
		return [][]key.Binding{{th.keyMap.ConfirmRename, th.keyMap.CancelRename}}
	}
	if th.mode == themesModeDeleting {
		return [][]key.Binding{{th.keyMap.ConfirmDelete, th.keyMap.CancelDelete}}
	}
	row2 := []key.Binding{th.keyMap.Close}
	if th.canRevertSelected() {
		row2 = append([]key.Binding{th.keyMap.Revert}, row2...)
	}
	if th.canDeleteSelected() {
		row2 = append([]key.Binding{th.keyMap.Delete}, row2...)
	}
	if th.canRenameSelected() {
		row2 = append([]key.Binding{th.keyMap.Rename}, row2...)
	}
	if th.canEditSelected() {
		row2 = append([]key.Binding{th.keyMap.EditTheme}, row2...)
	}
	return [][]key.Binding{
		{th.keyMap.Select, th.keyMap.Next, th.keyMap.Previous},
		row2,
	}
}

func (th *Theme) setThemeItems() {
	th.bodyArea = image.Rectangle{}
	th.clickItem = nil
	currentTheme := th.currentThemeName()
	allThemes := styles.ListAllThemes()

	// Separate builtin (including overridden) from user-only themes.
	var systemThemes, userThemes []styles.ThemeInfo
	for _, info := range allThemes {
		if info.Source == styles.ThemeSourceBuiltin || info.Overridden {
			systemThemes = append(systemThemes, info)
		} else {
			userThemes = append(userThemes, info)
		}
	}

	items := make([]list.FilterableItem, 0, len(allThemes)+5)

	// "New Theme…" sentinel — no divider above it.
	items = append(items, &ThemeItem{
		pickerRow: newPickerRow(),
		name:      newThemeItemName,
		label:     "New Theme…",
		t:         th.com.Styles,
		mode:      th.mode,
	})

	// Spacer after "New Theme…".
	items = append(items, &themeSpacer{Versioned: &list.Versioned{}, height: 1})

	// System section.
	items = append(items, &ThemeSectionHeader{
		Versioned: &list.Versioned{},
		title:     "System",
		t:         th.com.Styles,
	})
	for _, info := range systemThemes {
		items = append(items, th.newThemeItem(info, currentTheme))
	}

	// User section — only shown when custom themes exist.
	if len(userThemes) > 0 {
		items = append(items, &themeSpacer{Versioned: &list.Versioned{}, height: 1})
		items = append(items, &ThemeSectionHeader{
			Versioned: &list.Versioned{},
			title:     "User",
			t:         th.com.Styles,
		})
		for _, info := range userThemes {
			items = append(items, th.newThemeItem(info, currentTheme))
		}
	}

	th.list.SetItems(items...)

	// Restore selection or default to the currently active theme, matching
	// the behavior of the session and model pickers. Indices are into the
	// shown rows, which a filter can narrow.
	switch {
	case (th.mode == themesModeRenaming || th.mode == themesModeDeleting) &&
		th.selectedIndex >= 0 && th.selectedIndex < th.list.Len():
		th.list.SetSelected(th.selectedIndex)
	default:
		selected := 0
		for i := range th.list.Len() {
			if ti, ok := th.list.ItemAt(i).(*ThemeItem); ok && strings.EqualFold(ti.name, currentTheme) && ti.name != newThemeItemName {
				selected = i
				break
			}
		}
		th.list.SetSelected(selected)
	}
	th.list.ScrollToSelected()
}

func (th *Theme) newThemeItem(info styles.ThemeInfo, currentTheme string) *ThemeItem {
	label := info.Name
	if info.Overridden {
		label += " (overridden)"
	}
	item := &ThemeItem{
		pickerRow:  newPickerRow(),
		name:       info.Name,
		label:      label,
		isCurrent:  strings.EqualFold(info.Name, currentTheme),
		overridden: info.Overridden,
		t:          th.com.Styles,
		mode:       th.mode,
	}
	if th.mode == themesModeRenaming && th.selectedIndex >= 0 {
		filteredItems := th.list.FilteredItems()
		if th.selectedIndex < len(filteredItems) {
			if si, ok := filteredItems[th.selectedIndex].(*ThemeItem); ok && si.name == info.Name {
				item.renameInput = textinput.New()
				item.renameInput.SetVirtualCursor(false)
				item.renameInput.Prompt = ""
				inputStyle := th.com.Styles.TextInput
				inputStyle.Focused.Placeholder = th.com.Styles.Dialog.Sessions.RenamingPlaceholder
				item.renameInput.SetStyles(inputStyle)
				item.renameInput.SetValue(info.Name)
				item.renameInput.Focus()
			}
		}
	}
	return item
}

func (r *ThemeItem) Filter() string {
	return r.label
}

func (r *ThemeItem) ID() string {
	return r.name
}

// InfoText returns the secondary text shown on the right of the item.
func (r *ThemeItem) InfoText() string {
	if r.isCurrent {
		return "current"
	}
	return ""
}

// SetHideInfo controls whether the info column is shown.
func (r *ThemeItem) SetHideInfo(v bool) {
	if r.hideInfo == v {
		return
	}
	r.hideInfo = v
	r.invalidate()
}

func (r *ThemeItem) InputValue() string {
	return r.renameInput.Value()
}

func (r *ThemeItem) HandleInput(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	r.renameInput, cmd = r.renameInput.Update(msg)
	r.Bump()
	return cmd
}

func (r *ThemeItem) Cursor() *tea.Cursor {
	return r.renameInput.Cursor()
}

func (r *ThemeItem) Render(width int) string {
	info := r.InfoText()
	if r.hideInfo {
		info = ""
	}
	s := modalItemStyles(r.t, r.isCurrent, true)

	// Modes belong to every rebuilt item, but only the focused row is the
	// action target. Keep applied identity elsewhere; danger wins on overlap.
	switch r.mode {
	case themesModeDeleting:
		s.ItemFocused = r.t.Dialog.Sessions.DeletingItemFocused
	case themesModeRenaming:
		s.ItemFocused = r.t.Dialog.Sessions.RenamingingItemFocused
		if r.focused {
			const cursorPadding = 1
			inputWidth := max(0, width-s.ItemFocused.GetHorizontalFrameSize()-cursorPadding)
			r.renameInput.SetWidth(inputWidth)
			r.renameInput.Placeholder = ansi.Truncate(r.label, width, "…")
			return s.ItemFocused.Render(r.renameInput.View())
		}
	}
	s.InfoTextFocused = s.InfoTextFocused.Foreground(s.ItemFocused.GetForeground())

	return r.render(s, r.label, info, width)
}
