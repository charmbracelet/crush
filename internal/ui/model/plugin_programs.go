package model

import (
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/dialog"
)

const (
	// typingPause is how long after the last letter the user is still taken
	// to be typing.
	typingPause = 400 * time.Millisecond

	// interruptPause is how long after a ctrl+c that closed a program
	// another one is about Crush. The plugin may have opened the program
	// again by then, over and over.
	interruptPause = 2 * time.Second
)

type (
	// pluginPrograms are the interactive programs of Lua plugins that are
	// open.
	pluginPrograms struct {
		// open has the latest last. Of those in place of the editor, only
		// that one shows.
		open []shownProgram
		// typedAt is when the user last typed text for something other than
		// a program, zero if another key came after it.
		typedAt time.Time
		// interruptedAt is when ctrl+c last closed one.
		interruptedAt time.Time
	}

	// shownProgram is a program and the request that brought it, which is
	// answered when it is gone.
	shownProgram struct {
		view    *dialog.PluginProgram
		request pluginRequestMsg
	}

	// programOverMsg says that a program has ended.
	programOverMsg struct{ view *dialog.PluginProgram }
)

func (p shownProgram) where() string { return p.view.Program().Options().Where }

// openPluginProgram puts a program on the screen until it is over.
func (m *UI) openPluginProgram(request pluginRequestMsg, program *lua.Program) tea.Cmd {
	view := dialog.NewPluginProgram(m.com, program, func() int { return m.height })
	m.programs.open = append(m.programs.open, shownProgram{view: view, request: request})
	// One in place of the editor shows as soon as nothing else is there, see
	// syncPluginPrograms.
	if program.Options().Where != lua.ProgramEditor {
		if time.Since(m.programs.typedAt) < typingPause {
			// The user is in the middle of typing, not waiting for this.
			m.dialog.OpenDialogWithGrace(view)
		} else {
			m.dialog.OpenDialog(view)
		}
		// What needs an answer stays in front.
		for _, id := range []string{dialog.PermissionsID, dialog.PinentryID, dialog.SSHID} {
			m.dialog.BringToFront(id)
		}
	}
	return func() tea.Msg {
		<-program.Done()
		return programOverMsg{view}
	}
}

// closePluginProgram takes a program that is over off the screen.
func (m *UI) closePluginProgram(view *dialog.PluginProgram) tea.Cmd {
	i := slices.IndexFunc(m.programs.open, func(p shownProgram) bool { return p.view == view })
	m.programs.open[i].request.reply(nil, nil)
	m.programs.open = slices.Delete(m.programs.open, i, i+1)
	m.dialog.CloseDialog(view.ID())
	if m.activeInline == view {
		m.activeInline = nil
		m.updateLayoutAndSize()
	}
	if m.focus == uiFocusEditor && !m.attachments.Focused() {
		return m.textarea.Focus()
	}
	return nil
}

// updatePluginPrograms hands a message to the program it is for, before Crush
// can act on it, and reports whether there is one.
func (m *UI) updatePluginPrograms(msg tea.Msg) (cmd tea.Cmd, handled bool) {
	interrupt := false
	switch msg := msg.(type) {
	case programOverMsg:
		return m.closePluginProgram(msg.view), true
	case tea.KeyPressMsg:
		interrupt = msg.String() == "ctrl+c"
		m.programs.typedAt = time.Time{}
		switch atProgram := m.programWithKeyboard() != nil; {
		case !atProgram && msg.Text != "":
			m.programs.typedAt = time.Now()
		case atProgram && interrupt && time.Since(m.programs.interruptedAt) < interruptPause:
			return m.openQuitDialog(), true
		case atProgram && interrupt:
			m.programs.interruptedAt = time.Now()
		}
	case tea.MouseClickMsg:
		if m.lastActivation.repeatedBy(msg) {
			return nil, false // Update ignores these.
		}
	case tea.KeyReleaseMsg, tea.PasteMsg, tea.MouseMsg, common.CoalescedWheelMsg:
	default:
		return nil, false
	}
	if view := m.programInDialog(); view != nil {
		// Nothing beneath the dialog changes.
		m.dialogMotionOnly = true
		if interrupt {
			view.HandleMsg(msg)
		} else {
			m.dialog.Update(msg) // Which may still be in its grace period.
		}
		return nil, true
	}
	view := m.programInEditor()
	if view == nil || m.dialog.HasDialogs() {
		return nil, false
	}
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		// All others take their usual way through [UI.handleKeyPressMsg],
		// since Crush's shortcuts work here as they do in the editor.
		handled = interrupt && m.focus == uiFocusEditor
	case tea.KeyReleaseMsg, tea.PasteMsg:
		handled = m.focus == uiFocusEditor
	case common.CoalescedWheelMsg:
		handled = view.TakesMouse(msg.Mouse.X, msg.Mouse.Y)
	case tea.MouseMsg:
		mouse := msg.Mouse()
		handled = view.TakesMouse(mouse.X, mouse.Y)
		if click, ok := msg.(tea.MouseClickMsg); ok && handled {
			cmd = m.handleClickFocus(click)
		}
	}
	if handled {
		view.HandleMsg(msg)
	}
	return cmd, handled
}

// programInDialog returns the program in the dialog in front, if there is one.
func (m *UI) programInDialog() *dialog.PluginProgram {
	view, _ := m.dialog.DialogLast().(*dialog.PluginProgram)
	return view
}

// programInEditor returns the program that shows in place of the editor, if
// there is one.
func (m *UI) programInEditor() *dialog.PluginProgram {
	coveredByTerminal := m.activeTerminal != nil && m.layout.terminal.Empty()
	if m.state != uiLanding && m.state != uiChat || coveredByTerminal {
		return nil
	}
	view, _ := m.activeInline.(*dialog.PluginProgram)
	return view
}

// programWithKeyboard returns the program that gets the user's keys, if one
// does.
func (m *UI) programWithKeyboard() *dialog.PluginProgram {
	if m.dialog.HasDialogs() {
		return m.programInDialog()
	}
	if m.focus != uiFocusEditor {
		return nil
	}
	return m.programInEditor()
}

// syncPluginPrograms follows whatever an update changed around the programs:
// which of them can be seen, and who has the keyboard.
func (m *UI) syncPluginPrograms() {
	if len(m.programs.open) == 0 {
		return
	}
	m.showProgramInEditor()
	keyboard, inline := m.programWithKeyboard(), m.programInEditor()
	coversAll := func(p shownProgram) bool { return p.where() == lua.ProgramFull }
	for i, p := range m.programs.open {
		visible := !slices.ContainsFunc(m.programs.open[i+1:], coversAll)
		if p.where() == lua.ProgramEditor {
			visible = p.view == inline && !slices.ContainsFunc(m.programs.open, coversAll)
		} else if !m.dialog.ContainsDialog(p.view.ID()) {
			// Something closed the dialog in front without looking.
			p.view.Program().Close()
		}
		p.view.Program().SetVisible(visible)
		p.view.SetKeyboard(p.view == keyboard && m.notifyWindowFocused)
	}
}

// showProgramInEditor puts the latest program that wants the editor's place
// there, unless something of Crush's own is using it, such as a question of
// the agent.
func (m *UI) showProgramInEditor() {
	if m.state != uiLanding && m.state != uiChat {
		return
	}
	if _, free := m.activeInline.(*dialog.PluginProgram); !free && m.activeInline != nil {
		return
	}
	for _, p := range slices.Backward(m.programs.open) {
		if p.where() != lua.ProgramEditor {
			continue
		}
		if m.activeInline != p.view {
			m.activeInline = p.view
			m.textarea.Blur()
			m.focus = uiFocusEditor
			m.updateLayoutAndSize()
		}
		return
	}
}

// reportKeyReleases asks the terminal for what a program that wants to hear
// of released keys needs. Every key has to come as an escape code for that,
// or enter, tab, backspace and the modifiers would be left out.
func (m *UI) reportKeyReleases(v *tea.View) {
	if view := m.programWithKeyboard(); view != nil && view.Program().Options().Releases {
		v.KeyboardEnhancements = tea.KeyboardEnhancements{
			ReportEventTypes:           true,
			ReportAlternateKeys:        true,
			ReportAllKeysAsEscapeCodes: true,
			ReportAssociatedText:       true,
		}
	}
}
