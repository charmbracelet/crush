package model

import (
	"charm.land/bubbles/v2/key"

	k "github.com/charmbracelet/crush/internal/keybinds"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/dialog"
)

var (
	commandsKey  = k.Keybind("global.commands", "ctrl+p")
	suspendKey   = k.Keybind("global.suspend", "ctrl+z")
	focusKey     = k.Keybind("global.switch_focus", "tab")
	cycleModeKey = k.Keybind("global.cycle_mode", "shift+tab")
	cancelKey    = k.Keybind("global.cancel", "esc", "alt+esc")

	sendKey              = k.Keybind("editor.send", "enter")
	newlineKey           = k.Keybind("editor.newline", "ctrl+j", "shift+enter", "alt+enter")
	pasteImageKey        = k.Keybind("editor.paste_image", "ctrl+v")
	pasteTextKey         = k.Keybind("editor.paste_text", "ctrl+shift+v")
	slashCommandsKey     = k.Keybind("editor.slash_commands", "/")
	deleteAttachmentKey  = k.Keybind("editor.delete_attachment", "ctrl+r")
	editorCancelKey      = k.Keybind("editor.cancel", "esc", "alt+esc")
	focusAttachmentsKey  = k.Keybind("editor.focus_attachments", "alt+a")
	historyPrevKey       = k.Keybind("editor.history_prev", "up")
	historyNextKey       = k.Keybind("editor.history_next", "down")
	copySelectionKey     = k.Keybind("editor.copy_selection", "ctrl+shift+c")
	cutSelectionKey      = k.Keybind("editor.cut_selection", "ctrl+shift+x")
	selectAllKey         = k.Keybind("editor.select_all", "ctrl+shift+a")
	lineStartKey         = k.Keybind("editor.line_start", "home", "ctrl+a")
	deleteAllAttachments = k.Keybind("attachments.delete_all", "r")
	attachmentLeftKey    = k.Keybind("attachments.left", "left")
	attachmentRightKey   = k.Keybind("attachments.right", "right")
	openAttachmentKey    = k.Keybind("attachments.open", "enter", "space")
	removeAttachmentKey  = k.Keybind("attachments.remove", "delete", "backspace")
	attachmentsCloseKey  = k.Keybind("attachments.close", "esc", "alt+esc")

	detailsKey        = k.Keybind("chat.details", "ctrl+d")
	scrollDownKey     = k.Keybind("chat.scroll_down", "down", "ctrl+j", "j")
	scrollUpKey       = k.Keybind("chat.scroll_up", "up", "ctrl+k", "k")
	stepUpKey         = k.Keybind("chat.step_up", "shift+up", "K")
	stepDownKey       = k.Keybind("chat.step_down", "shift+down", "J")
	halfPageDownKey   = k.Keybind("chat.half_page_down", "d")
	halfPageUpKey     = k.Keybind("chat.half_page_up", "u")
	pageDownKey       = k.Keybind("chat.page_down", "f", "pgdown", " ")
	pageUpKey         = k.Keybind("chat.page_up", "b", "pgup")
	homeKey           = k.Keybind("chat.home", "g", "home")
	endKey            = k.Keybind("chat.end", "G", "end")
	endFollowKey      = k.Keybind("chat.end_follow", "ctrl+end")
	clearHighlightKey = k.Keybind("chat.clear_highlight", "esc", "alt+esc")
	expandKey         = k.Keybind("chat.expand", "space")
	focusSidebarKey   = k.Keybind("chat.focus_sidebar", "l", "right")
	focusChatKey      = k.Keybind("chat.focus_chat", "h", "left")

	pillLeftKey  = k.Keybind("pills.left", "left")
	pillRightKey = k.Keybind("pills.right", "right")

	initYesKey    = k.Keybind("initialize.yes", "y", "Y")
	initNoKey     = k.Keybind("initialize.no", "n", "N")
	initCloseKey  = k.Keybind("initialize.close", "esc", "alt+esc")
	initSwitchKey = k.Keybind("initialize.switch", "left", "right", "h", "l")
	initNextKey   = k.Keybind("initialize.next_option", "tab")
	initSelectKey = k.Keybind("initialize.select", "enter")
)

type KeyMap struct {
	Editor struct {
		SendMessage key.Binding
		OpenEditor  key.Binding
		Newline     key.Binding
		AddImage    key.Binding
		PasteImage  key.Binding
		MentionFile key.Binding
		Commands    key.Binding

		// Attachments key maps
		AttachmentDeleteMode key.Binding
		Escape               key.Binding
		DeleteAllAttachments key.Binding
		// FocusAttachments moves the keyboard to the attachment chips, where
		// AttachmentLeft and AttachmentRight pick one, OpenAttachment
		// previews it, RemoveAttachment drops it and AttachmentsClose goes
		// back to typing.
		FocusAttachments key.Binding
		AttachmentLeft   key.Binding
		AttachmentRight  key.Binding
		OpenAttachment   key.Binding
		RemoveAttachment key.Binding
		AttachmentsClose key.Binding

		// History navigation
		HistoryPrev key.Binding
		HistoryNext key.Binding

		// CopySelection copies the current textarea selection to the
		// clipboard.
		CopySelection key.Binding

		// CutSelection copies the current textarea selection to the
		// clipboard and deletes it from the textarea.
		CutSelection key.Binding

		// SelectAll selects all text in the textarea.
		SelectAll key.Binding

		// PasteText pastes clipboard text into the textarea, as an
		// alternative to bracketed paste.
		PasteText key.Binding
	}

	Chat struct {
		NewSession     key.Binding
		Cancel         key.Binding
		Details        key.Binding
		TogglePills    key.Binding
		ToggleSidebar  key.Binding
		PillLeft       key.Binding
		PillRight      key.Binding
		Down           key.Binding
		Up             key.Binding
		UpDown         key.Binding
		DownOneItem    key.Binding
		UpOneItem      key.Binding
		UpDownOneItem  key.Binding
		PageDown       key.Binding
		PageUp         key.Binding
		HalfPageDown   key.Binding
		HalfPageUp     key.Binding
		Home           key.Binding
		End            key.Binding
		EndFollow      key.Binding
		Copy           key.Binding
		ClearHighlight key.Binding
		Expand         key.Binding
		FocusSidebar   key.Binding
		FocusChat      key.Binding
	}

	Initialize struct {
		Yes,
		No,
		Enter,
		Switch key.Binding
	}

	// Global key maps
	Quit       key.Binding
	Help       key.Binding
	Commands   key.Binding
	Models     key.Binding
	Suspend    key.Binding
	Sessions   key.Binding
	Tab        key.Binding
	ToggleYolo key.Binding
	ShiftTab   key.Binding
	ModeMenu   key.Binding
}

// DefaultKeyMap returns the main keymap with the keys resolved by
// [k.Load]. Help-only entries such as UpDown join the keybinds they
// describe.
func DefaultKeyMap() KeyMap {
	km := KeyMap{
		Quit:       dialog.QuitKey.Binding("quit"),
		Help:       dialog.HelpKey.Binding("more"),
		Commands:   commandsKey.Binding("commands"),
		Models:     dialog.ModelsKey.Binding("models"),
		Suspend:    suspendKey.Binding("suspend"),
		Sessions:   dialog.SessionsKey.Binding("sessions"),
		Tab:        focusKey.Binding("change focus"),
		ToggleYolo: dialog.ToggleYoloKey.Binding("toggle yolo"),
		ShiftTab:   cycleModeKey.Binding("mode"),
		ModeMenu:   dialog.ModeMenuKey.Binding("modes"),
	}

	km.Editor.SendMessage = sendKey.Binding("send")
	km.Editor.OpenEditor = dialog.OpenEditorKey.Binding("open editor")
	// ctrl+j works in every terminal; when the terminal reports
	// shift+enter the help switches to it, see KeyboardEnhancementsMsg.
	km.Editor.Newline = newlineKey.Binding("newline")
	km.Editor.AddImage = dialog.AddAttachmentKey.Binding("add image")
	km.Editor.PasteImage = pasteImageKey.Binding("paste image from clipboard")
	km.Editor.PasteText = pasteTextKey.Binding("paste text")
	// "@" is not a keybind: completions find it in the typed text, so it
	// cannot be rebound.
	km.Editor.MentionFile = key.NewBinding(key.WithKeys("@"), key.WithHelp("@", "mention file"))
	km.Editor.Commands = slashCommandsKey.Binding("commands")
	km.Editor.AttachmentDeleteMode = deleteAttachmentKey.Binding("delete attachment at index i")
	km.Editor.AttachmentDeleteMode.SetHelp(deleteAttachmentKey.Help()+"+{i}", "delete attachment at index i")
	km.Editor.Escape = editorCancelKey.Binding("cancel delete mode")
	km.Editor.DeleteAllAttachments = deleteAllAttachments.Binding("delete all attachments")
	km.Editor.DeleteAllAttachments.SetHelp(deleteAttachmentKey.Help()+"+"+deleteAllAttachments.Help(), "delete all attachments")
	km.Editor.FocusAttachments = focusAttachmentsKey.Binding("select attachments")
	km.Editor.AttachmentLeft = k.Join("choose", attachmentLeftKey, attachmentRightKey)
	km.Editor.AttachmentLeft.SetKeys(attachmentLeftKey.Keys()...)
	km.Editor.AttachmentRight = k.Join("choose", attachmentLeftKey, attachmentRightKey)
	km.Editor.AttachmentRight.SetKeys(attachmentRightKey.Keys()...)
	km.Editor.OpenAttachment = openAttachmentKey.Binding("preview")
	km.Editor.RemoveAttachment = removeAttachmentKey.Binding("remove")
	km.Editor.AttachmentsClose = attachmentsCloseKey.Binding("back to typing")
	km.Editor.HistoryPrev = historyPrevKey.Binding("")
	km.Editor.HistoryNext = historyNextKey.Binding("")
	km.Editor.CopySelection = copySelectionKey.Binding("copy selection")
	km.Editor.CutSelection = cutSelectionKey.Binding("cut selection")
	km.Editor.SelectAll = selectAllKey.Binding("select all")

	km.Chat.NewSession = dialog.NewSessionKey.Binding("new session")
	km.Chat.Cancel = cancelKey.Binding("cancel")
	km.Chat.Details = detailsKey.Binding("toggle details")
	km.Chat.TogglePills = dialog.TogglePillsKey.Binding("toggle tasks")
	km.Chat.ToggleSidebar = dialog.ToggleSidebarKey.Binding("toggle sidebar")
	km.Chat.PillLeft = k.Join("switch section", pillLeftKey, pillRightKey)
	km.Chat.PillLeft.SetKeys(pillLeftKey.Keys()...)
	km.Chat.PillRight = k.Join("switch section", pillLeftKey, pillRightKey)
	km.Chat.PillRight.SetKeys(pillRightKey.Keys()...)
	km.Chat.Down = scrollDownKey.Binding("down")
	km.Chat.Up = scrollUpKey.Binding("up")
	km.Chat.UpDown = k.Join("scroll", scrollUpKey, scrollDownKey)
	km.Chat.UpOneItem = stepUpKey.Binding("up one item")
	km.Chat.DownOneItem = stepDownKey.Binding("down one item")
	km.Chat.UpDownOneItem = k.Join("scroll one item", stepUpKey, stepDownKey)
	km.Chat.HalfPageDown = halfPageDownKey.Binding("half page down")
	km.Chat.PageDown = pageDownKey.Binding("page down")
	km.Chat.PageUp = pageUpKey.Binding("page up")
	km.Chat.HalfPageUp = halfPageUpKey.Binding("half page up")
	km.Chat.Home = homeKey.Binding("home")
	km.Chat.End = endKey.Binding("end")
	km.Chat.EndFollow = endFollowKey.Binding("")
	km.Chat.Copy = chat.CopyKey.Binding("copy")
	km.Chat.ClearHighlight = clearHighlightKey.Binding("clear selection")
	km.Chat.Expand = expandKey.Binding("expand/collapse")
	km.Chat.FocusSidebar = focusSidebarKey.Binding("focus sidebar")
	km.Chat.FocusChat = focusChatKey.Binding("focus chat")

	km.Initialize.Yes = initYesKey.Binding("yes")
	km.Initialize.No = k.Join("no", initNoKey, initCloseKey)
	km.Initialize.No.SetHelp(initNoKey.Help(), "no")
	km.Initialize.Switch = k.Join("switch", initNextKey, initSwitchKey)
	km.Initialize.Enter = initSelectKey.Binding("select")

	return km
}
