package dialog

import (
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/charmbracelet/crush/internal/ui/common"
)

// RefreshStyles implements StyleRefresher.
func (m *LocalSetup) RefreshStyles() {
	t := m.com.Styles
	m.help.Styles = t.DialogHelpStyles()
	m.spinner.Style = t.Dialog.Spinner
	m.input.SetStyles(t.TextInput)
	for i := range m.models.Len() {
		m.models.ItemAt(i).(*ModelItem).RefreshStyles()
	}
}

// ShortHelp returns the actions available on the current step.
func (m *LocalSetup) ShortHelp() []key.Binding {
	enter := func(label string) key.Binding {
		return key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", label))
	}
	edit := key.NewBinding(key.WithKeys("e"), key.WithHelp("e", "edit address"))
	edit.SetEnabled(m.provider.APIEndpoint == "")
	switch m.step {
	case localAddress:
		return dialogHelp(enter("connect"), backKey)
	case localProbing:
		return []key.Binding{cancelKey}
	case localFailed:
		return dialogHelp(enter("retry"), backKey, edit)
	case localChoosing:
		return dialogHelp(enter("confirm"), backKey, upDownKey("choose"), edit)
	case localReady:
		return dialogHelp(enter("finish"), backKey, edit)
	case localServerMode, localConfigured:
		return []key.Binding{backKey}
	default:
		return nil
	}
}

// FullHelp implements help.KeyMap.
func (m *LocalSetup) FullHelp() [][]key.Binding { return [][]key.Binding{m.ShortHelp()} }

// Draw implements Dialog.
func (m *LocalSetup) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := m.com.Styles
	width, inner := authWidths(t, area, authDialogMaxWidth)
	if inner < 4 || area.Dy() < 2 {
		return nil
	}
	name := m.provider.Name
	gap := authGapPart()
	detail := t.Dialog.SecondaryText.Width(inner)
	// Keep the editor's prompt and indent when the address is read-only.
	address := detail.Render(ansi.Truncate(m.input.Prompt+m.address, max(0, inner-detail.GetHorizontalFrameSize()), "…"))
	withAddress := func(line authPart) []authPart {
		return []authPart{gap, authTextPart(address), gap, line, gap}
	}
	var title string
	var parts []authPart
	switch m.step {
	case localChoosing:
		height := max(3, area.Dy()-1-onboardingLogoHeight-onboardingTopGap(area.Dy()+1))
		f := newPickerFrameForStep(t, area, authDialogMaxWidth, defaultDialogHeight, &m.input, &m.help, m, true)
		f.height = min(height, m.models.Len()+6)
		f.AddPart(t.Dialog.PrimaryText.Render(ansi.Truncate("Choose a model on "+name+".", max(0, inner-2), "…")))
		if f.height >= 7 {
			f.AddPart(" ")
		}
		if f.height >= 5 {
			f.AddPart(address)
		}
		if f.height >= 6 {
			f.AddPart(" ")
		}
		oldHeight := m.models.Height()
		f.addList(m.models, false, "", func(int) {
			if m.models.Height() != oldHeight {
				m.models.ScrollToSelected()
			}
		})
		view := f.Render()
		m.listArea = f.listArea(area, view)
		m.listArea.Max.X = m.listArea.Min.X + m.models.Width()
		DrawOnboardingCursor(scr, area, view, nil)
		return nil
	case localAddress:
		title = "Enter the " + name + " server address."
		sizeDialogInput(t, &m.input, inner)
		parts = authInputParts(t, common.TextInputView(m.input), m.input.Cursor())
		hint := detail.Render("Use the base URL for the server’s API.")
		if err := m.input.Err; err != nil {
			text := err.Error()
			if err == errInvalidServerAddress {
				text = "Use an HTTP or HTTPS address without credentials."
			}
			hint = detail.Foreground(t.Dialog.TitleError.GetForeground()).Render(text)
		}
		parts = append(parts, authClipPart(hint), gap)
	case localFailed:
		title = t.Dialog.OAuth.ErrorText.Render(m.problem)
		hint := m.hint
		if m.provider.APIEndpoint != "" {
			hint = "Check the server address and credentials in crushrc, then retry."
		}
		parts = withAddress(authClipPart(detail.Render(hint)))
	case localReady:
		title = "Connected to " + name + "."
		model := m.models.SelectedItem().(*ModelItem).SelectedModel()
		line := t.Dialog.OAuth.Success.Padding(0, 1).Width(inner).Render(model.Model)
		parts = withAddress(authClipPart(line))
	case localConfigured:
		title = "Check your " + name + " configuration."
		hint := "Check the configured base URL in crushrc, then restart Crush."
		parts = []authPart{gap, authClipPart(detail.Render(hint)), gap}
	case localServerMode:
		title = "Set up " + name + " on the Crush server."
		hint := "Add the provider and its base URL to the server’s crushrc, then reconnect."
		parts = []authPart{gap, authClipPart(detail.Render(hint)), gap}
	default:
		status := "Looking for models on " + name + "..."
		if m.step == localSaving {
			status = "Saving configuration..."
		}
		parts = withAddress(authTextPart(authSpinnerLine(t, m.spinner, inner, status)))
	}
	title = ansi.Truncate(title, max(0, inner-t.Dialog.PrimaryText.GetHorizontalFrameSize()), "…")
	help := renderStepHelp(t, &m.help, m, inner, area.Dx(), true)
	view, cur := authFrame(t, width, area.Dy(), title, parts, help, true)
	authDraw(scr, area, view, cur, true)
	return cur
}
