package model

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	joyeditor "charm.land/superjoy/editor"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// PromptInfo describes a prompt line, as the prompt functions receive it.
type PromptInfo struct {
	LineNumber int
	Focused    bool
}

// promptEditor adapts joy's editor model to the prompt surface the UI was
// built around: it grows with its content between TextareaMinHeight and
// TextareaMaxHeight, renders the mode prompt through a gutter, and keeps
// the textarea-style API the rest of the UI calls.
type promptEditor struct {
	joyeditor.Model
	state *promptState
}

// promptState is shared by every copy of a promptEditor: joy's Update
// returns copies, and the gutter closure must see the latest prompt.
type promptState struct {
	placeholder string
	promptFn    func(PromptInfo) string
	promptWidth int
	focused     bool
	// counting reports that a count is typed in vim's normal mode, which
	// joy keeps to itself: the keys after it are still the editor's.
	counting bool
}

var joySetupOnce sync.Once

// promptCommands matches the names of joy's keybinds that cannot work in
// the prompt: those that open a prompt of joy's own, which the prompt does
// not draw (the : command line, searches, regex selects, shell pipes,
// renames), and those that need a file, a buffer, a window, the workspace,
// git, a language server, the REPL or the debugger.
var promptCommands = regexp.MustCompile(`(^|\.)command(-mode|-palette)?$|execute-extended-command|` +
	`search-(forward|backward)$|^helix\.r?search$|global-search|search-project|^(find|find-next|find-previous|replace)$|` +
	`isearch|query-replace|select-regex|^helix\.split-selection$|keep-selections|remove-selections|shell-|` +
	`rename|code-action|show-corrections|^(go-to-line|emacs\.goto-line)$|replace-string|dired|` +
	`file|buffer|window|picker|explorer|symbol|diagnostic|definition|declaration|implementation|reference|` +
	`hover|(^|\.)git-|repl-send|dap-|fold|format|project|workspace|recent-files|-test$|save|write|config|` +
	`^(word-wrap|line-numbers|status-bar)$`)

// promptKeeps are names promptCommands matches that only edit or move in
// the text, so they stay.
var promptKeeps = []string{
	"helix.goto-file-start",
	"helix.goto-window-top", "helix.goto-window-center", "helix.goto-window-bottom",
	"emacs.beginning-of-buffer", "emacs.end-of-buffer", "emacs.mark-whole-buffer",
	"emacs.kill-ring-save", "emacs.keyboard-quit",
}

// promptKeybinds is how the prompt rebinds joy's keys: crush owns quit, the
// clipboard and the help, and the commands that cannot work in a prompt
// are unbound, which also drops them from the key hints.
func promptKeybinds() map[string][]string {
	bindings := map[string][]string{
		"select-all": {"ctrl+shift+a"},
		"copy":       {},
		"paste":      {},
		"cut":        {},
		"quit":       {},
		"help":       {},
	}
	for _, kb := range joyeditor.AllKeybinds() {
		name := kb.Name()
		if promptCommands.MatchString(name) && !slices.Contains(promptKeeps, name) {
			bindings[name] = []string{}
		}
	}
	return bindings
}

// newPromptEditor creates the prompt editor with joy's file-oriented
// features off and the keys crush handles itself unbound.
func newPromptEditor() promptEditor {
	joySetupOnce.Do(func() {
		if err := joyeditor.Rebind(promptKeybinds()); err != nil {
			slog.Error("Failed to set the prompt's keybinds", "error", err)
		}
		// crush paints its own background.
		joyeditor.SetThemeBackground(false)
	})

	m := joyeditor.New("")
	m.SetLineNumbers(false)
	m.SetStatusBar(false)
	m.SetGutterBasedOnHeight(true)
	m.SetLineWrapping(true)
	m.SetSyntaxHighlighting(false)
	m.SetSpellCheck(false)
	m.SetAutoPairs(false)
	m.SetCompletions(false)
	m.SetAutoHover(false, 0)
	m.SetInlineDiagnostics(false)
	m.SetGitIntegration(false)
	m.SetStickyScroll(false)
	m.SetSymbolHighlight(false)
	m.SetSemanticHighlighting(false)
	m.SetInlayHints(false)
	m.SetBreadcrumbs(false)
	// The prompt is a few rows tall, too small for the which-key popup of
	// vim's and Helix's pending keys: the UI draws it over the screen.
	m.SetKeyHints(false)
	m.SetCursorShape(tea.CursorBlock)
	m.SetCursorBlink(true)
	m.SetHeight(TextareaMinHeight)

	p := promptEditor{Model: m, state: &promptState{focused: true}}
	st := p.state
	p.SetGutterFunc(func(ctx joyeditor.LineContext) string {
		if st.promptFn == nil {
			return "> "
		}
		line := ctx.Number
		if ctx.IsWrapped {
			line = 1 // continuation rows show the dots, not the icon
		}
		prompt := st.promptFn(PromptInfo{LineNumber: line, Focused: st.focused})
		return strings.Repeat(" ", max(0, st.promptWidth-ansi.StringWidth(prompt))) + prompt
	})
	return p
}

// ensure initializes a zero-value promptEditor, as a UI built without
// newPromptEditor may hold.
func (p *promptEditor) ensure() {
	if p.state == nil {
		*p = newPromptEditor()
	}
}

// SetPromptFunc sets the function rendering the prompt of each line, which goes
// to the right of a space that is width wide.
func (p *promptEditor) SetPromptFunc(width int, fn func(PromptInfo) string) {
	p.ensure()
	p.state.promptFn, p.state.promptWidth = fn, width
}

// SetPlaceholder sets the text shown while the prompt is empty.
func (p *promptEditor) SetPlaceholder(s string) {
	p.ensure()
	p.state.placeholder = s
	p.Model.SetPlaceholder(s)
}

// Placeholder returns the text shown while the prompt is empty.
func (p *promptEditor) Placeholder() string {
	if p.state == nil {
		return ""
	}
	return p.state.placeholder
}

// SetFocus sets the prompt's focus.
func (p *promptEditor) SetFocus(f bool) {
	p.ensure()
	if f {
		_ = p.Model.Focus()
	} else {
		p.Model.Blur()
	}
	p.state.focused = f
}

// Focus focuses the prompt.
func (p *promptEditor) Focus() tea.Cmd {
	p.ensure()
	p.state.focused = true
	return p.Model.Focus()
}

// SetMode selects the editing mode: "vim", "helix" or "emacs" (default).
func (p *promptEditor) SetMode(mode string) {
	p.ensure()
	switch mode {
	case "vim":
		p.SetKeymap(joyeditor.Vim)
	case "helix":
		p.SetKeymap(joyeditor.Helix)
	default:
		p.SetKeymap(joyeditor.Emacs)
	}
}

// Inserting reports whether typed keys insert text: always in emacs mode,
// and in vim's or Helix's insert mode. @ mentions open only while
// inserting; the modal modes keep their other keys to themselves.
func (p *promptEditor) Inserting() bool {
	mode := p.Mode()
	return mode == "insert" || mode == "replace"
}

// Modal reports whether vim or Helix mode is on.
func (p *promptEditor) Modal() bool {
	p.ensure()
	return p.Keymap() != joyeditor.Emacs
}

// ModeName is the vim or Helix mode to show, such as NORMAL or INSERT,
// and empty in emacs mode, which has none.
func (p *promptEditor) ModeName() string {
	p.ensure()
	if !p.Modal() {
		return ""
	}
	// Mode spells VISUAL LINE as visual-line, but O-PENDING as o-pending.
	return strings.ReplaceAll(strings.ToUpper(p.Mode()), "VISUAL-", "VISUAL ")
}

// Resting reports whether Enter and Esc are the UI's: Enter sends the
// message and Esc cancels a running request. They always are in emacs
// mode. In vim and Helix modes they are only in normal mode with no keys
// pending and no prompt or menu open; otherwise they are the editor's, so
// Enter breaks the line in insert mode and finishes a : command or an f,
// and Esc leaves insert or visual mode.
func (p *promptEditor) Resting() bool {
	if !p.Modal() {
		return true
	}
	if p.Mode() != "normal" || p.VimBusy() || p.OverlayOpen() {
		return false
	}
	return p.Keymap() != joyeditor.Vim || !p.state.counting
}

// inputEnd moves the cursor to the end of the input.
func (p *promptEditor) inputEnd() {
	last := p.Editor.LineCount() - 1
	n, _ := p.Editor.LineLength(last)
	_ = p.Editor.SetCursorPosition(last, n)
}

// Update processes msg and keeps the height fitted to the content.
func (p *promptEditor) Update(msg tea.Msg) (promptEditor, tea.Cmd) {
	p.ensure()
	if _, ok := msg.(tea.WindowSizeMsg); ok {
		// joy would resize itself to the whole terminal.
		return *p, nil
	}
	// A digit in plain normal mode starts or goes on with a count, except a
	// 0 that starts one, which goes to the line's start.
	counting := false
	if k, ok := msg.(tea.KeyPressMsg); ok && p.Keymap() == joyeditor.Vim && p.Mode() == "normal" && !p.VimBusy() {
		d := k.Text
		counting = len(d) == 1 && d[0] >= '0' && d[0] <= '9' && (p.state.counting || d != "0")
	}
	var cmd tea.Cmd
	p.Model, cmd = p.Model.Update(msg)
	if _, ok := msg.(tea.KeyPressMsg); ok {
		p.state.counting = counting && p.Mode() == "normal"
	}
	p.state.focused = p.Model.Focused()
	p.syncHeight()
	return *p, cmd
}

// Value returns the prompt's text.
func (p *promptEditor) Value() string {
	p.ensure()
	return p.Model.Value()
}

// Height returns the prompt's rendered height.
func (p *promptEditor) Height() int {
	p.ensure()
	return p.Model.Height()
}

// View renders the prompt.
func (p *promptEditor) View() string {
	p.ensure()
	p.state.focused = p.Model.Focused()
	p.syncHeight()
	return p.Model.View().Content
}

// Cursor returns the terminal cursor, or nil when joy paints its own block
// (vim's and Helix's normal modes).
func (p *promptEditor) Cursor() *tea.Cursor {
	p.ensure()
	return p.Model.View().Cursor
}

// syncHeight fits the height to the content, within the prompt's bounds.
func (p *promptEditor) syncHeight() {
	lines, _ := p.SoftwrappedDimensions()
	h := min(max(lines, TextareaMinHeight), TextareaMaxHeight)
	if h != p.Model.Height() {
		p.SetHeight(h)
	}
}

func (p *promptEditor) SetWidth(w int) {
	p.ensure()
	p.Model.SetWidth(w)
	p.syncHeight()
}

func (p *promptEditor) SetValue(s string) {
	p.ensure()
	p.Model.SetValue(s)
	p.syncHeight()
}

func (p *promptEditor) Reset() {
	p.ensure()
	p.Model.Reset()
	p.syncHeight()
}

func (p *promptEditor) InsertString(s string) {
	p.ensure()
	p.Model.InsertString(s)
	p.syncHeight()
}

func (p *promptEditor) InsertRune(r rune) {
	p.ensure()
	p.Model.InsertRune(r)
	p.syncHeight()
}

func (p *promptEditor) Blur()         { p.SetFocus(false) }
func (p *promptEditor) Focused() bool { p.ensure(); return p.Model.Focused() }
func (p *promptEditor) MoveToEnd()    { p.ensure(); p.inputEnd() }
func (p *promptEditor) MoveToBegin()  { p.ensure(); p.InputStart() }
func (p *promptEditor) CursorStart()  { p.ensure(); p.Editor.MoveCursorToStartOfLineAtAllCursors() }
func (p *promptEditor) Length() int   { return len(p.Value()) }
func (p *promptEditor) LineCount() int {
	p.ensure()
	return p.Editor.LineCount()
}
func (p *promptEditor) SelectedText() string { p.ensure(); return p.SelectionText() }
func (p *promptEditor) HasSelection() bool   { return p.SelectedText() != "" }
func (p *promptEditor) ClearSelection()      { p.ensure(); p.Editor.ClearSelection() }
func (p *promptEditor) DeleteSelection()     { p.ensure(); _ = p.Editor.DeleteSelectionAtAllCursors() }
func (p *promptEditor) Word() string         { p.ensure(); return p.Editor.WordAtCursor() }

func (p *promptEditor) Line() int {
	p.ensure()
	line, _ := p.Editor.CursorPosition()
	return line
}

func (p *promptEditor) Column() int {
	p.ensure()
	_, col := p.Editor.CursorPosition()
	return col
}

func (p *promptEditor) SetCursorColumn(col int) {
	p.ensure()
	line, _ := p.Editor.CursorPosition()
	_ = p.Editor.SetCursorPosition(line, col)
}

// promptLineInfo carries the cursor's place in its line, as the history
// boundary checks read it.
type promptLineInfo struct {
	ColumnOffset int
	CharOffset   int
	CharWidth    int
}

func (p *promptEditor) LineInfo() promptLineInfo {
	p.ensure()
	line, col := p.Editor.CursorPosition()
	width, _ := p.Editor.LineLength(line)
	return promptLineInfo{
		ColumnOffset: p.Editor.VisualColumn(line, col),
		CharOffset:   col,
		CharWidth:    width,
	}
}

// SetStyles restyles the prompt from crush's textarea styles, bridging
// them into a joy theme.
func (p *promptEditor) SetStyles(s textarea.Styles) {
	p.ensure()
	styles := map[string]any{}
	if fg := hexColor(s.Focused.Text.GetForeground()); fg != "" {
		styles["text"] = map[string]string{"fg": fg}
	}
	if fg := hexColor(s.Focused.Placeholder.GetForeground()); fg != "" {
		styles["ghost"] = map[string]string{"fg": fg}
	}
	sel := map[string]string{}
	if fg := hexColor(s.Focused.Selection.GetForeground()); fg != "" {
		sel["fg"] = fg
	}
	if bg := hexColor(s.Focused.Selection.GetBackground()); bg != "" {
		sel["bg"] = bg
	}
	if len(sel) > 0 {
		styles["selection"] = sel
	}
	if bg := hexColor(s.Cursor.Color); bg != "" {
		styles["cursor"] = map[string]string{"bg": bg}
	}

	data, err := json.Marshal(map[string]any{
		"name":     "crush",
		"inherits": "charmtone-dark",
		"dark":     true,
		"styles":   styles,
	})
	if err != nil {
		return
	}
	t, err := loadJoyTheme(data)
	if err != nil {
		slog.Error("Failed to style the prompt", "error", err)
		return
	}
	joyeditor.SetTheme(t)
	p.ApplyTheme()
	if c := hexColor(s.Cursor.Color); c != "" {
		p.SetCursorColor(c)
	}
}

// hexColor is the "#rrggbb" form of c, empty when it has none.
func hexColor(c color.Color) string {
	if c == nil {
		return ""
	}
	if _, ok := c.(lipgloss.NoColor); ok {
		return ""
	}
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("#%02x%02x%02x", r>>8, g>>8, b>>8)
}

// promptActive reports whether the prompt is on screen and takes the keys.
func (m *UI) promptActive() bool {
	return (m.state == uiChat || m.state == uiLanding) && m.focus == uiFocusEditor &&
		m.activeInline == nil && (m.dialog == nil || !m.dialog.HasDialogs())
}

// promptOwnsEscape reports whether Esc belongs to the prompt rather than
// cancelling: in vim and Helix modes until the prompt is back in normal
// mode, so that Esc leaves insert mode and never cancels by surprise.
func (m *UI) promptOwnsEscape() bool {
	return m.promptActive() && !m.prompt.Resting()
}

// drawPromptKeyHints draws the which-key popup of the keys vim or Helix
// waits for after a key such as d, g or space, at the screen's far right
// just above the help: the prompt is too short to show it itself.
func (m *UI) drawPromptKeyHints(scr uv.Screen, status image.Rectangle) {
	if !m.promptActive() {
		joyeditor.ResetKeyHintsScroll()
		return
	}
	title, hints := m.prompt.ModalHints(nil)
	if len(hints) == 0 {
		joyeditor.ResetKeyHintsScroll() // a popup opened again starts at the top
		return
	}
	box := joyeditor.KeyHintsBox(title, hints, m.width, m.height)
	w, h := lipgloss.Width(box), lipgloss.Height(box)
	area := scr.Bounds()
	x := max(area.Min.X, area.Max.X-w)
	y := max(area.Min.Y, status.Min.Y-h)
	uv.NewStyledString(box).Draw(scr, image.Rect(x, y, x+w, y+h))
}

// scrollPromptKeyHints scrolls the prompt's which-key popup when it
// overflows and msg is one of its scroll keys, and reports whether it did.
func (m *UI) scrollPromptKeyHints(msg tea.KeyPressMsg) bool {
	if !m.promptActive() {
		return false
	}
	title, hints := m.prompt.ModalHints(nil)
	return len(hints) > 0 && joyeditor.ScrollKeyHints(msg, title, hints, m.width, m.height)
}

// focusPromptToInsert moves the focus to a vim or Helix prompt when one of
// the keys entering insert mode is pressed with the chat or the sidebar
// focused, and runs it there, so i always starts typing. It reports
// whether it did.
func (m *UI) focusPromptToInsert(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	if (m.focus != uiFocusMain && m.focus != uiFocusSidebar) || m.activeInline != nil || !m.prompt.Modal() {
		return nil, false
	}
	switch msg.String() {
	case "i", "a", "I", "A", "o", "O":
	default:
		return nil, false
	}
	m.focus = uiFocusEditor
	m.sidebarScrollbarVisible = false
	m.chat.Blur()
	cmd := m.prompt.Focus()
	if !m.prompt.Resting() {
		return cmd, true // already inserting: focusing is enough
	}
	return tea.Batch(cmd, m.updateTextarea(msg)), true
}

// loadJoyTheme loads the joy theme file data: joy reads themes from a
// directory, so it is written to a temporary one, removed once loaded.
func loadJoyTheme(data []byte) (*joyeditor.Theme, error) {
	dir, err := os.MkdirTemp("", "crush-joy-")
	if err != nil {
		return nil, err //nolint:wrapcheck
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "crush.json"), data, 0o600); err != nil {
		return nil, err //nolint:wrapcheck
	}
	return joyeditor.LoadTheme("crush", dir, true) //nolint:wrapcheck
}

// SetCursorPosition moves the cursor to a line and rune column.
func (p *promptEditor) SetCursorPosition(line, col int) {
	p.ensure()
	_ = p.Editor.SetCursorPosition(line, col)
}
