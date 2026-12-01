package dialog

import (
	"fmt"
	"path/filepath"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/gitutil"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
)

// WorktreesID is the identifier for the worktrees dialog.
const WorktreesID = "worktrees"

// WorktreesLoadedMsg carries the result of listing a repository's worktrees.
// It is produced by the UI in a tea.Cmd, never by the dialog itself.
type WorktreesLoadedMsg struct {
	Root      string
	Current   string
	Worktrees []gitutil.Worktree
	Err       error
}

// ActionWorktreeSwitch asks the UI to move the session into a worktree.
type ActionWorktreeSwitch struct {
	Path   string
	Branch string
	Main   bool
}

// ActionWorktreeCreate asks the UI to create a worktree and its new branch.
type ActionWorktreeCreate struct {
	Name string
}

// ActionWorktreeRemove asks the UI to remove a worktree.
type ActionWorktreeRemove struct {
	Path  string
	Force bool
}

type worktreeMode uint

const (
	worktreeListMode worktreeMode = iota
	worktreeCreateMode
	worktreeDeleteMode
)

// Worktrees is a picker for creating, removing and switching to Git
// worktrees. Listing and mutations happen in the UI via tea.Cmd, so this
// dialog never performs IO during Update.
type Worktrees struct {
	com        *common.Common
	mode       worktreeMode
	root       string
	current    string
	entry      []gitutil.Worktree
	err        string
	deletePath string
	loading    bool

	input textinput.Model
	list  *list.FilterableList
	help  help.Model

	keyMap struct {
		Select, Create, Remove, Next, Previous, Back, Close key.Binding
	}

	// breadcrumb is the trail of dialogs opened to reach this
	// one, shown ahead of the title. Empty at the bottom of the stack.
	breadcrumb string
}

var _ Dialog = (*Worktrees)(nil)

// NewWorktrees creates a worktree dialog. The worktree list is populated when
// a WorktreesLoadedMsg arrives.
func NewWorktrees(com *common.Common) *Worktrees {
	w := &Worktrees{com: com}
	w.help = help.New()
	w.help.Styles = com.Styles.DialogHelpStyles()
	w.list = list.NewFilterableList()
	w.list.Focus()
	w.list.SetSelected(0)

	w.input = textinput.New()
	w.input.SetVirtualCursor(false)
	w.input.Placeholder = "New branch name"
	w.input.SetStyles(com.Styles.TextInput)

	w.keyMap.Select = key.NewBinding(key.WithKeys("enter", "ctrl+y"), key.WithHelp("enter", "switch"))
	w.keyMap.Create = key.NewBinding(key.WithKeys("n"), key.WithHelp("n", "new worktree"))
	w.keyMap.Remove = key.NewBinding(key.WithKeys("d"), key.WithHelp("d", "remove"))
	w.keyMap.Next = key.NewBinding(key.WithKeys("down"), key.WithHelp("↓", "next"))
	w.keyMap.Previous = key.NewBinding(key.WithKeys("up"), key.WithHelp("↑", "previous"))
	w.keyMap.Back = key.NewBinding(key.WithKeys("esc", "alt+esc"), key.WithHelp("esc", "back"))
	w.keyMap.Close = escKey("exit")
	return w
}

// ID implements [Dialog].
func (w *Worktrees) ID() string { return WorktreesID }

// StartLoading marks the dialog as waiting for the worktree list.
func (w *Worktrees) StartLoading() { w.loading = true }

// StopLoading clears the loading flag.
func (w *Worktrees) StopLoading() { w.loading = false }

// HandleMsg implements [Dialog].
func (w *Worktrees) HandleMsg(msg tea.Msg) Action {
	switch msg := msg.(type) {
	case WorktreesLoadedMsg:
		w.loading = false
		if msg.Err != nil {
			w.err = msg.Err.Error()
			return nil
		}
		w.err = ""
		w.root, w.current = msg.Root, msg.Current
		items := make([]list.FilterableItem, 0, len(msg.Worktrees))
		for _, wt := range msg.Worktrees {
			items = append(items, &worktreeItem{entry: wt, current: msg.Current, t: w.com.Styles, pickerRow: newPickerRow()})
		}
		w.list.SetItems(items...)
		w.list.SetSelected(0)
		return nil

	case tea.KeyPressMsg:
		switch w.mode {
		case worktreeCreateMode:
			return w.handleCreateKey(msg)
		case worktreeDeleteMode:
			return w.handleDeleteKey(msg)
		default:
			return w.handleListKey(msg)
		}
	}
	return nil
}

func (w *Worktrees) handleListKey(msg tea.KeyPressMsg) Action {
	switch {
	case key.Matches(msg, w.keyMap.Close):
		return ActionClose{}
	case key.Matches(msg, w.keyMap.Create):
		w.mode = worktreeCreateMode
		w.err = ""
		w.input.SetValue("")
		w.input.Placeholder = "New branch name"
		w.input.Focus()
		return nil
	case key.Matches(msg, w.keyMap.Remove):
		item, ok := w.list.SelectedItem().(*worktreeItem)
		if !ok || item == nil || item.entry.Main {
			w.err = "The main worktree cannot be removed."
			return nil
		}
		w.deletePath = item.entry.Path
		w.mode = worktreeDeleteMode
		w.err = ""
		return nil
	case key.Matches(msg, w.keyMap.Select):
		item, ok := w.list.SelectedItem().(*worktreeItem)
		if !ok || item == nil {
			return nil
		}
		return ActionWorktreeSwitch{Path: item.entry.Path, Branch: item.entry.Branch, Main: item.entry.Main}
	case key.Matches(msg, w.keyMap.Previous):
		if w.list.IsSelectedFirst() {
			w.list.SelectLast()
		} else {
			w.list.SelectPrev()
		}
		w.list.ScrollToSelected()
		return nil
	case key.Matches(msg, w.keyMap.Next):
		if w.list.IsSelectedLast() {
			w.list.SelectFirst()
		} else {
			w.list.SelectNext()
		}
		w.list.ScrollToSelected()
		return nil
	}
	var cmd tea.Cmd
	prev := w.input.Value()
	w.input, cmd = w.input.Update(msg)
	if w.input.Value() != prev {
		w.list.SetFilter(w.input.Value())
		w.list.ScrollToTop()
		w.list.SetSelected(0)
	}
	if cmd != nil {
		return ActionCmd{Cmd: cmd}
	}
	return nil
}

// backToList leaves the create form without leaving a stale filter behind.
func (w *Worktrees) backToList() {
	w.mode = worktreeListMode
	w.err = ""
	w.input.SetValue("")
	w.list.SetFilter("")
	w.list.ScrollToTop()
	w.list.SetSelected(0)
}

func (w *Worktrees) handleCreateKey(msg tea.KeyPressMsg) Action {
	switch {
	case key.Matches(msg, w.keyMap.Back):
		w.backToList()
		return nil
	case key.Matches(msg, w.keyMap.Select):
		name := w.input.Value()
		if !gitutil.ValidBranchName(name) {
			w.err = fmt.Sprintf("Invalid branch name %q.", name)
			return nil
		}
		w.backToList()
		return ActionWorktreeCreate{Name: name}
	}
	var cmd tea.Cmd
	w.input, cmd = w.input.Update(msg)
	if cmd != nil {
		return ActionCmd{Cmd: cmd}
	}
	return nil
}

func (w *Worktrees) handleDeleteKey(msg tea.KeyPressMsg) Action {
	switch msg.String() {
	case "y", "Y":
		path := w.deletePath
		w.mode = worktreeListMode
		w.deletePath = ""
		w.err = ""
		return ActionWorktreeRemove{Path: path}
	case "f", "F":
		path := w.deletePath
		w.mode = worktreeListMode
		w.deletePath = ""
		w.err = ""
		return ActionWorktreeRemove{Path: path, Force: true}
	}
	if key.Matches(msg, w.keyMap.Back) {
		w.mode = worktreeListMode
		w.deletePath = ""
		w.err = ""
		return nil
	}
	return nil
}

// ShortHelp implements [help.KeyMap].
func (w *Worktrees) ShortHelp() []key.Binding {
	switch w.mode {
	case worktreeCreateMode:
		return dialogHelp(w.keyMap.Select, w.keyMap.Back)
	case worktreeDeleteMode:
		return dialogHelp(
			key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "remove")),
			w.keyMap.Back,
			key.NewBinding(key.WithKeys("f"), key.WithHelp("f", "force")),
		)
	default:
		return dialogHelp(w.keyMap.Select, w.keyMap.Close, w.keyMap.Create, w.keyMap.Remove)
	}
}

// FullHelp implements [help.KeyMap].
func (w *Worktrees) FullHelp() [][]key.Binding { return [][]key.Binding{w.ShortHelp()} }

// Draw implements [Dialog].
// SetBreadcrumb implements [BreadcrumbSink]. The overlay sets the trail
// before each draw; an empty trail means this dialog is the bottom of
// the stack.
func (w *Worktrees) SetBreadcrumb(trail string) {
	w.breadcrumb = trail
}

// DialogTitle implements [TitledDialog].
func (w *Worktrees) DialogTitle() string { return "Worktrees" }

func (w *Worktrees) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := w.com.Styles
	title := "Worktrees"
	switch w.mode {
	case worktreeCreateMode:
		title = "New Worktree"
	case worktreeDeleteMode:
		title = "Remove Worktree"
	}
	f := newPickerFrame(t, area, defaultDialogMaxWidth, defaultDialogHeight, &w.input, &w.help, w)
	f.Breadcrumb = w.breadcrumb
	f.Title = title
	if w.loading {
		f.Help = t.Dialog.HelpView.Width(f.innerWidth).Render("Loading worktrees…")
	}
	if w.mode == worktreeCreateMode {
		f.addInput()
	} else {
		// Keep a filter input in list mode so worktrees can be searched.
		w.input.Placeholder = "Type to filter"
		f.addInput()
		f.addList(w.list, len(w.list.FilteredItems()) == 0, emptyNoMatches, nil)
	}
	if w.mode == worktreeDeleteMode {
		f.AddPart(t.Dialog.SecondaryText.Width(f.innerWidth).Render("Remove " + w.deletePath + "? (y)es / (f)orce"))
	}
	if w.err != "" {
		f.AddPart(t.Dialog.SecondaryText.Width(f.innerWidth).Render(w.err))
	}
	view := f.Render()
	cur := w.Cursor()
	DrawCenterCursor(scr, area, view, cur)
	return cur
}

// Cursor returns the cursor of the text input when it is active.
func (w *Worktrees) Cursor() *tea.Cursor {
	if w.mode == worktreeCreateMode {
		return InputCursor(w.com.Styles, w.input.Cursor())
	}
	return nil
}

// worktreeItem is a selectable worktree row.
type worktreeItem struct {
	pickerRow
	entry   gitutil.Worktree
	current string
	t       *styles.Styles
}

var _ ListItem = (*worktreeItem)(nil)

func (i *worktreeItem) Filter() string {
	return i.entry.Branch + " " + i.entry.Path
}

func (i *worktreeItem) ID() string { return i.entry.Path }

func (i *worktreeItem) Render(width int) string {
	title := i.entry.Branch
	if title == "" {
		title = "(detached)"
	}
	if i.entry.Main {
		title += "  (main)"
	}
	if i.entry.Prunable {
		title += "  (prunable)"
	}
	active := ""
	if filepath.Clean(i.entry.Path) == filepath.Clean(i.current) {
		active = "•"
	}
	return i.pickerRow.render(ListItemStyles{
		ItemBlurred:     i.t.Dialog.NormalItem,
		ItemFocused:     i.t.Dialog.SelectedItem,
		InfoTextBlurred: i.t.Dialog.SecondaryText,
		InfoTextFocused: i.t.Dialog.SecondaryText,
	}, title, active, width)
}
