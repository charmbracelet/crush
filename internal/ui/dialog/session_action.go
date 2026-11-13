package dialog

import (
	"strings"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/common"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

const (
	// SessionDeleteID identifies the single-session deletion confirmation.
	SessionDeleteID = "session_delete"
	// SessionRenameID identifies the single-session rename prompt.
	SessionRenameID = "session_rename"
)

type sessionActionMode uint8

const (
	sessionActionDelete sessionActionMode = iota
	sessionActionRename
)

// SessionAction confirms deleting one session or prompts for its new title.
// The sessions picker opens it over itself, and the UI runs the result.
type SessionAction struct {
	com     *common.Common
	session session.Session
	mode    sessionActionMode
	input   textinput.Model
	help    help.Model
	confirm key.Binding
	cancel  key.Binding
}

// ActionConfirmSessionDelete asks the UI to confirm deleting a session.
type ActionConfirmSessionDelete struct{ Session session.Session }

// ActionPromptSessionRename asks the UI to prompt for a session's new title.
type ActionPromptSessionRename struct{ Session session.Session }

// ActionDeleteSession requests deletion of the explicitly confirmed session.
type ActionDeleteSession struct{ SessionID string }

// ActionRenameSession requests a new title without replacing other metadata.
type ActionRenameSession struct{ SessionID, Title string }

// NewSessionDelete creates a confirmation for deleting sess.
func NewSessionDelete(com *common.Common, sess session.Session) *SessionAction {
	d := &SessionAction{com: com, session: sess, mode: sessionActionDelete}
	d.help = help.New()
	d.help.Styles = com.Styles.DialogHelpStyles()
	d.confirm = key.NewBinding(key.WithKeys("enter", "y", "Y"), key.WithHelp("enter", "delete"))
	d.cancel = key.NewBinding(key.WithKeys("esc", "alt+esc", "n", "N"), key.WithHelp("esc", "cancel"))
	return d
}

// NewSessionRename creates a rename prompt prefilled with the current title.
func NewSessionRename(com *common.Common, sess session.Session) *SessionAction {
	d := NewSessionDelete(com, sess)
	d.mode = sessionActionRename
	d.confirm = key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "rename"))
	d.cancel = cancelKey
	d.input = textinput.New()
	d.input.SetVirtualCursor(false)
	d.input.SetStyles(com.Styles.TextInput)
	d.input.SetValue(sess.Title)
	d.input.Focus()
	return d
}

// ID implements Dialog.
func (d *SessionAction) ID() string {
	if d.mode == sessionActionRename {
		return SessionRenameID
	}
	return SessionDeleteID
}

// HandleMsg implements Dialog.
func (d *SessionAction) HandleMsg(msg tea.Msg) Action {
	if msg, ok := msg.(tea.KeyPressMsg); ok {
		switch {
		case key.Matches(msg, d.cancel):
			return ActionClose{}
		case key.Matches(msg, d.confirm):
			if d.mode == sessionActionDelete {
				return ActionDeleteSession{SessionID: d.session.ID}
			}
			if title := strings.TrimSpace(d.input.Value()); title != "" {
				return ActionRenameSession{SessionID: d.session.ID, Title: title}
			}
			return nil
		}
	}
	if d.mode == sessionActionRename {
		var cmd tea.Cmd
		d.input, cmd = d.input.Update(msg)
		return ActionCmd{cmd}
	}
	return nil
}

// Draw implements Dialog.
func (d *SessionAction) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := d.com.Styles
	width := max(0, min(defaultDialogMaxWidth, area.Dx()))
	innerWidth := max(0, width-t.Dialog.View.GetHorizontalFrameSize())
	rc := NewRenderContext(t, width)
	rc.Title = "Delete session?"
	var cursor *tea.Cursor
	if d.mode == sessionActionRename {
		rc.Title = "Rename session"
		sizeDialogInput(t, &d.input, innerWidth)
		rc.AddPart(t.Dialog.InputPrompt.Render(d.input.View()))
		cursor = InputCursor(t, d.input.Cursor())
	} else {
		title := strings.Join(strings.Fields(ansi.Strip(d.session.Title)), " ")
		rc.AddPart(t.Dialog.NormalItem.Width(innerWidth).Render(ansi.Truncate(title, max(0, innerWidth-t.Dialog.NormalItem.GetHorizontalFrameSize()), "…")))
		rc.AddPart(t.Dialog.SecondaryText.Width(innerWidth).Render("This deletes the session and its messages. It cannot be undone."))
	}
	rc.Help = renderDialogHelp(t, &d.help, d, innerWidth)
	DrawCenterCursor(scr, area, rc.Render(), cursor)
	return cursor
}

// ShortHelp implements help.KeyMap.
func (d *SessionAction) ShortHelp() []key.Binding {
	return []key.Binding{d.confirm, d.cancel}
}

// FullHelp implements help.KeyMap.
func (d *SessionAction) FullHelp() [][]key.Binding {
	return [][]key.Binding{d.ShortHelp()}
}
