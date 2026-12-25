package model

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/nodes"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"
)

const (
	// keyWait is how long after it was typed a key reaches the editor at the
	// latest, whatever the plugins that look at it do.
	keyWait = 250 * time.Millisecond

	// keyWaitMin is how long plugins may look at a key that had to wait for
	// the ones before it.
	keyWaitMin = 25 * time.Millisecond

	// keyRequests is how often a key handler can ask the UI for something
	// before the time that takes counts as its own.
	keyRequests = 20

	// loadingDelay is how long plugins may search for completions before the
	// popup says so. Most are faster, and a line that comes and goes flickers.
	loadingDelay = 100 * time.Millisecond

	// maxPluginText and maxPluginLines are how much text plugins can put
	// into the editor, in bytes and lines. With more, typing gets slow.
	maxPluginText  = 100 * 1024
	maxPluginLines = 1000

	// maxPluginPrompt is how wide a plugin's prompt marker can be.
	maxPluginPrompt = 24
)

type (
	// pluginKeyMsg is what plugins say about a key they were shown.
	pluginKeyMsg struct {
		key     *shownKey
		handled bool
	}

	// pluginCompletionsMsg is what a plugin offers in the completions popup.
	pluginCompletionsMsg struct {
		search   *pluginSearch
		plugin   int
		offers   []lua.Completion
		searched bool
	}

	// pluginLoadingMsg says that a search for completions takes a while.
	pluginLoadingMsg struct{ search *pluginSearch }
)

// pluginEditor is what the UI keeps for the Lua plugins that change the
// editor.
//
// Plugins see the keys of the editor before it does, but the UI can't wait
// for them. So it shows them a key, goes on, and handles the key once they
// said that they don't want it. Whatever is typed into the editor meanwhile
// waits in line behind it, which keeps everything in the order it was typed.
type pluginEditor struct {
	// shown is the key that plugins are looking at, nil for none.
	shown *shownKey
	// waiting is what was typed since.
	waiting []typedInput
	// returned is set while a key is handled that plugins didn't want.
	returned bool
	// keyWait replaces the constant in tests.
	keyWait time.Duration

	prompt pluginPrompt
	search *pluginSearch
}

// typedInput is a tea.KeyPressMsg or tea.PasteMsg for the editor.
type typedInput struct {
	msg tea.Msg
	at  time.Time
}

type shownKey struct {
	typedInput
	// limit ends the plugins' time, which is wait.
	limit    *time.Timer
	wait     time.Duration
	requests int
}

// shownKeyCtx is where the context of a key handler has its *shownKey, which
// tells what the handler itself asks of the UI.
type shownKeyCtx struct{}

// editorHasKeyboard reports whether what is typed goes to the textarea.
func (m *UI) editorHasKeyboard() bool {
	return (m.state == uiChat || m.state == uiLanding) && m.focus == uiFocusEditor &&
		m.activeInline == nil && !m.dialog.HasDialogs()
}

// showKey shows plugins a key that is for the editor, or puts it in line
// behind one they are looking at. It reports false if the key can be handled
// right away.
func (m *UI) showKey(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	if m.pluginHost == nil || m.pluginEditor.returned || !m.editorHasKeyboard() {
		return nil, false
	}
	input := typedInput{msg: msg, at: time.Now()}
	if m.pluginEditor.shown != nil {
		m.pluginEditor.waiting = append(m.pluginEditor.waiting, input)
		return nil, true
	}
	return m.showInput(input)
}

// holdPaste puts a paste in line behind a key that plugins are looking at.
func (m *UI) holdPaste(msg tea.PasteMsg) bool {
	if m.pluginEditor.shown == nil || !m.editorHasKeyboard() {
		return false
	}
	m.pluginEditor.waiting = append(m.pluginEditor.waiting, typedInput{msg: msg, at: time.Now()})
	return true
}

func (m *UI) showInput(input typedInput) (tea.Cmd, bool) {
	press, ok := input.msg.(tea.KeyPressMsg)
	if m.completionsOpen && !m.completions.Visible() && key.Matches(press, m.keyMap.Editor.Escape) {
		// Plugins still look for completions. The popup must not open after
		// the user pressed esc, but one that nobody sees doesn't use the key.
		m.closeCompletions()
	}
	plugins := m.luaPlugins()
	if !ok || !plugins.HandlesKeys() || m.pluginCommands.sequence != "" ||
		m.attachments.TakesKeys() || m.completionsOpen && m.completions.Takes(press) ||
		// This is how to turn off a plugin that takes every key.
		key.Matches(press, m.keyMap.Commands) {
		return nil, false
	}
	wait := m.pluginEditor.keyWait
	if wait == 0 {
		// The time in line counts too, so typing never falls behind more
		// than this, however slow a plugin is.
		wait = max(keyWait-time.Since(input.at), keyWaitMin)
	}
	shown := &shownKey{typedInput: input, wait: wait}
	ctx, cancel := context.WithCancelCause(context.WithValue(context.Background(), shownKeyCtx{}, shown))
	shown.limit = time.AfterFunc(wait, func() { cancel(context.DeadlineExceeded) })
	m.pluginEditor.shown = shown
	return func() tea.Msg {
		defer cancel(nil)
		defer shown.limit.Stop()
		return pluginKeyMsg{key: shown, handled: plugins.EditorKey(ctx, press.String(), press.Text)}
	}, true
}

// keyReturned goes on with a key that plugins have looked at.
func (m *UI) keyReturned(msg pluginKeyMsg) tea.Cmd {
	if msg.key != m.pluginEditor.shown {
		return nil // keyRequested didn't wait for them.
	}
	// Something may have opened over the editor since the key was typed. A
	// permission prompt must not take a "y" that was meant for the editor.
	return m.nextInput(msg.handled, !m.editorHasKeyboard())
}

// keyRequested follows a request that the UI has carried out, made with ctx, if
// it came from the handler of the key that plugins are looking at. typing is
// whether the editor had the keyboard before.
func (m *UI) keyRequested(ctx context.Context, typing bool) tea.Cmd {
	shown := m.pluginEditor.shown
	if shown == nil || ctx.Value(shownKeyCtx{}) != any(shown) {
		return nil
	}
	if typing && !m.editorHasKeyboard() {
		// It has opened a dialog, or something else that takes the keyboard.
		// That was what the key was for, and it now waits for the user.
		shown.limit.Stop()
		return m.nextInput(true, false)
	}
	// The plugin is not to blame for the time that the UI took.
	if shown.requests++; shown.requests <= keyRequests && shown.limit.Stop() {
		shown.limit.Reset(shown.wait)
	}
	return nil
}

// nextInput handles the key that plugins were looking at, unless they did,
// and then what waited behind it, up to the next key to show them. covered
// means that something opened over the editor since all that was typed.
func (m *UI) nextInput(handled, covered bool) tea.Cmd {
	line := &m.pluginEditor
	shown := line.shown
	line.shown = nil
	var cmds []tea.Cmd
	press, _ := shown.msg.(tea.KeyPressMsg)
	switch {
	case key.Matches(press, m.keyMap.Chat.Cancel) && m.isAgentBusy() && !m.promptOwnsEscape():
		// Whatever else plugins use it for, such as leaving a mode, the user
		// can always stop the agent with it.
		cmds = append(cmds, m.cancelAgent())
	case !handled:
		cmds = append(cmds, m.typeInput(shown.msg, covered))
	}
	for line.shown == nil && len(line.waiting) > 0 {
		next := line.waiting[0]
		line.waiting = line.waiting[1:]
		if covered || m.editorHasKeyboard() {
			if cmd, ok := m.showInput(next); ok {
				cmds = append(cmds, cmd)
				continue
			}
		}
		cmds = append(cmds, m.typeInput(next.msg, covered))
	}
	// Any of it may have changed the screen, whatever came last.
	m.invalidateFrames()
	return tea.Batch(cmds...)
}

// typeInput handles input as if it just came in and there were no plugins.
func (m *UI) typeInput(msg tea.Msg, covered bool) tea.Cmd {
	if covered {
		return m.typeBeneath(msg)
	}
	m.pluginEditor.returned = true
	defer func() { m.pluginEditor.returned = false }()
	_, cmd := m.Update(msg)
	return cmd
}

// typeBeneath handles input that was typed before something opened over the
// editor, so it still goes there. Only what changes the text matters then.
func (m *UI) typeBeneath(msg tea.Msg) tea.Cmd {
	if !m.prompt.Focused() {
		m.prompt.Focus()
		defer m.prompt.Blur()
	}
	if press, ok := msg.(tea.KeyPressMsg); ok {
		switch {
		case key.Matches(press, m.keyMap.Editor.SendMessage) && m.prompt.Resting():
			return m.submitEditor()
		case key.Matches(press, m.keyMap.Editor.Newline):
			msg = tea.PasteMsg{Content: "\n"}
		}
	}
	return m.updateTextarea(msg)
}

// handleEditorRequest does what plugins ask of the editor.
func (m *UI) handleEditorRequest(msg pluginRequestMsg) tea.Cmd {
	if err := msg.ctx.Err(); err != nil {
		// The plugin was stopped before this came up. A key handler that ran
		// out of time must not act on a key that the editor got after all.
		msg.reply(nil, err)
		return nil
	}
	switch request := msg.request.(type) {
	case lua.EditorRead:
		m.markScrollOnly()
		msg.reply(m.editorState(), nil)
		return nil
	case lua.EditorSet:
		return m.editText(msg, request.Text, func() { m.setEditorText(request.Text) })
	case lua.EditorInsert:
		return m.editText(msg, m.prompt.Value()+request.Text, func() { m.insertEditorText(request.Text) })
	case lua.EditorMove:
		return m.editText(msg, "", func() { m.moveEditorCursor(request.Line, request.Column) })
	case lua.EditorSubmit:
		msg.reply(nil, nil)
		if m.state != uiChat && m.state != uiLanding {
			return nil
		}
		return m.submitEditor()
	case lua.EditorFocus:
		msg.reply(nil, nil)
		return m.focusEditor(request.Focus)
	case lua.EditorAttach:
		return m.attachForPlugin(msg, request.Path)
	}
	return nil
}

// editText runs change, which alters the text or moves the cursor, and brings
// everything that depends on those up to date. text is what there will be.
func (m *UI) editText(msg pluginRequestMsg, text string, change func()) tea.Cmd {
	if err := fitsEditor(text); err != nil {
		msg.reply(nil, err)
		return nil
	}
	prevHeight, prevValue := m.prompt.Height(), m.prompt.Value()
	change()
	m.updateHistoryDraft(prevValue)
	m.syncCompletionsToCursor()
	msg.reply(nil, nil)
	return m.updateTextareaWithPrevHeight(nil, prevHeight)
}

func fitsEditor(text string) error {
	if len(text) > maxPluginText || strings.Count(text, "\n") >= maxPluginLines {
		return fmt.Errorf("the editor can't hold more than %d KB or %d lines; write long texts to a file and attach it", maxPluginText/1024, maxPluginLines)
	}
	return nil
}

// bangPrefix is what the user typed to run a shell command, which the marker
// at the left of the editor shows.
func (m *UI) bangPrefix() string {
	switch {
	case !m.bangMode:
		return ""
	case m.privateBang:
		return "!!!"
	case m.interactiveBang:
		return "!!"
	}
	return "!"
}

func (m *UI) editorState() lua.EditorState {
	bang, value := m.bangPrefix(), m.prompt.Value()
	before := bang + value[:m.textareaCursorOffset()]
	return lua.EditorState{
		Text:   bang + value,
		Line:   1 + strings.Count(before, "\n"),
		Column: len(before) - strings.LastIndexByte(before, '\n'),
	}
}

// promptText is what the prompt takes of a plugin's text. Unlike in a file,
// control characters and broken ones have no place there.
func promptText(text string) string {
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\t", "    ").Replace(strings.ToValidUTF8(text, ""))
	return strings.Map(func(r rune) rune {
		if r != '\n' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, text)
}

// setEditorText replaces the text and puts the cursor at its end.
func (m *UI) setEditorText(text string) {
	m.bangMode, m.interactiveBang, m.privateBang = false, false, false
	m.prompt.SetValue(promptText(text))
	m.syncBangModeFromTextarea()
	for m.bangMode && !m.privateBang && strings.HasPrefix(m.prompt.Value(), "!") {
		m.syncBangModeFromTextarea()
	}
	m.prompt.MoveToEnd()
}

func (m *UI) insertEditorText(text string) {
	if !m.prompt.Modal() {
		// In vim's and Helix's normal modes, what is under the cursor counts
		// as selected.
		m.prompt.DeleteSelection()
	}
	m.prompt.InsertString(promptText(text))
	if state := m.editorState(); strings.HasPrefix(state.Text, "!") {
		// It may have become a shell command.
		m.setEditorText(state.Text)
		m.moveEditorCursor(state.Line, state.Column)
	}
}

// moveEditorCursor puts the cursor at a place in the text of [UI.editorState],
// or as close to it as there is one.
func (m *UI) moveEditorCursor(line, column int) {
	lines := strings.Split(m.prompt.Value(), "\n")
	line = min(max(line, 1), len(lines))
	if line == 1 {
		column -= len(m.bangPrefix())
	}
	offset := min(max(column, 1), len(lines[line-1])+1) - 1
	for _, before := range lines[:line-1] {
		offset += len(before) + 1
	}
	// Stepping by one byte lands inside characters that have more. Go on in
	// the same direction then.
	value, step := m.prompt.Value(), 1
	if offset < m.textareaCursorOffset() {
		step = -1
	}
	for offset > 0 && offset < len(value) && !utf8.RuneStart(value[offset]) {
		offset += step
	}
	m.setTextareaCursorOffset(offset)
}

// focusEditor gives the keyboard to the editor, or from there to the chat.
func (m *UI) focusEditor(focus bool) tea.Cmd {
	if m.state != uiChat || focus == (m.focus == uiFocusEditor) {
		return nil // Elsewhere only the editor can have it.
	}
	m.sidebarScrollbarVisible = false
	switch {
	case m.activeInline != nil && focus:
		m.focusActiveInline(uiFocusEditor)
	case m.activeInline != nil:
		m.focusActiveInline(uiFocusMain)
	case focus:
		if m.activeTerminal != nil && m.activeTerminal.fullscreen {
			m.setTerminalFullscreen(false)
		}
		m.focus = uiFocusEditor
		m.chat.Blur()
		return m.prompt.Focus()
	default:
		m.focus = uiFocusMain
		m.prompt.Blur()
		m.chat.Focus()
		m.chat.SetSelected(m.chat.Len() - 1)
	}
	return nil
}

// readAttachment returns a command that reads a file to attach, or why the
// file can't be attached.
func (m *UI) readAttachment(path string) (tea.Cmd, error) {
	switch {
	case common.IsImagePath(path) && !m.currentModelSupportsImages():
		return nil, errors.New("the current model does not support image attachments")
	case common.IsAudioPath(path) && !m.currentModelSupportsAudio():
		return nil, errors.New("the current model does not support audio attachments")
	case m.attachmentsLimitReached():
		return nil, fmt.Errorf("the current model takes no more than %d attachments", m.currentModelMaxAttachments())
	}
	return m.handleFilePathPaste(path), nil
}

// attachForPlugin attaches a file, and answers with what is wrong if it can't.
func (m *UI) attachForPlugin(msg pluginRequestMsg, path string) tea.Cmd {
	read, err := m.readAttachment(path)
	if err != nil {
		msg.reply(nil, err)
		return nil
	}
	send := m.pluginHost.send
	return func() tea.Msg {
		result := read()
		if info, ok := result.(util.InfoMsg); ok {
			msg.reply(nil, errors.New(info.Msg))
			return nil
		}
		// The file has to be there once the plugin goes on, which may be to
		// submit the prompt.
		send(result)
		msg.reply(nil, nil)
		return nil
	}
}

// syncPluginEditor follows what plugins and the user changed about the editor.
func (m *UI) syncPluginEditor() tea.Cmd {
	if m.pluginHost == nil {
		return nil
	}
	if m.completionsOpen {
		m.completions.SetMaxWidth(m.width)
	}
	return tea.Batch(m.syncPluginPrompt(), m.searchPlugins())
}

// pluginPrompt is what a plugin shows in place of the prompt marker.
type pluginPrompt struct {
	node   *lua.Node
	tokens *styles.Tokens
	space  int
	// lines are for the rows of the editor: one for the first, and one for
	// all others. Without the second those keep Crush's dots.
	lines []string
	width int
}

func (m *UI) syncPluginPrompt() tea.Cmd {
	last := m.pluginEditor.prompt
	next := pluginPrompt{tokens: m.com.Styles.Tokens, space: min(maxPluginPrompt, m.layout.editor.Dx()/2)}
	if view := m.luaPlugins().EditorPrompt(); view != nil {
		next.node = view.Node(next.space, 2)
	}
	if next.node == last.node && (next.node == nil || next.tokens == last.tokens && next.space == last.space) {
		return nil
	}
	// A row of the marker belongs to a row of the input, so it does not wrap.
	marker := &lua.Node{Kind: "col", Props: map[string]any{"wrap": false}, Children: []*lua.Node{next.node}}
	if text := nodes.RenderSnug(m.com.Styles, marker, next.space, 2); text != "" {
		next.lines = strings.Split(text, "\n")
		next.width = lipgloss.Width(text)
	}
	m.pluginEditor.prompt = next
	prevHeight := m.prompt.Height()
	m.setEditorPrompt(m.permModeCached())
	m.prompt.SetWidth(m.layout.editor.Dx())
	return m.handleTextareaHeightChange(prevHeight)
}

// usePluginPrompt has the textarea show a plugin's prompt marker, and reports
// whether there is one.
func (m *UI) usePluginPrompt() bool {
	prompt := m.pluginEditor.prompt
	if len(prompt.lines) == 0 {
		return false
	}
	const ownWidth = 4
	width, own := max(prompt.width+1, ownWidth), m.normalPromptFunc
	if m.pluginScreen.hidden.Has("editor.icon") {
		width, own = prompt.width+1, noPrompt
	}
	bang := m.bangMode
	if bang {
		// What is typed runs in a shell, so that marker stays as well.
		width, own = prompt.width+ownWidth, m.bangPromptFunc
	}
	m.prompt.SetPromptFunc(width, func(info PromptInfo) string {
		row := min(info.LineNumber, 1)
		switch {
		case row >= len(prompt.lines):
			return own(info)
		case bang:
			return prompt.lines[row] + own(info)
		}
		return prompt.lines[row] + " "
	})
	m.prompt.SetWidth(m.layout.editor.Dx())
	return true
}

// noPrompt leaves the place of the marker empty.
func noPrompt(PromptInfo) string { return "" }

// shapeCursor gives the cursor the shape a plugin chose.
func (m *UI) shapeCursor(cursor *tea.Cursor) {
	switch m.luaPlugins().EditorCursor() {
	case lua.CursorBlock:
		cursor.Shape = tea.CursorBlock
	case lua.CursorBar:
		cursor.Shape = tea.CursorBar
	case lua.CursorUnderline:
		cursor.Shape = tea.CursorUnderline
	}
}

// highlightEditor draws the texts that plugins highlight in the rendered
// textarea. One that wraps to the next row is left alone.
func (m *UI) highlightEditor(view string) string {
	highlights := m.luaPlugins().EditorHighlights()
	if len(highlights) == 0 || m.prompt.Value() == "" || m.prompt.HasSelection() && !m.prompt.Modal() {
		return view
	}
	rows := strings.Split(view, "\n")
	for i, row := range rows {
		rows[i] = m.highlightRow(row, m.prompt.state.promptWidth, highlights)
	}
	return strings.Join(rows, "\n")
}

// highlightRow highlights one row, whose text begins at column start.
func (m *UI) highlightRow(row string, start int, highlights []lua.Highlight) string {
	text := ansi.TruncateLeft(ansi.Strip(row), start, "")
	var drawn strings.Builder
	column, offset := 0, 0 // how much of row and of text is drawn
	for {
		next := -1
		var highlight lua.Highlight
		for _, h := range highlights {
			if i := strings.Index(text[offset:], h.Text); i >= 0 && (next < 0 || i < next) {
				next, highlight = i, h
			}
		}
		if next < 0 {
			return drawn.String() + ansi.TruncateLeft(row, column, "")
		}
		at := start + ansi.StringWidth(text[:offset+next])
		drawn.WriteString(ansi.Cut(row, column, at))
		drawn.WriteString(m.drawHighlight(highlight))
		column = at + ansi.StringWidth(highlight.Text)
		offset += next + len(highlight.Text)
	}
}

func (m *UI) drawHighlight(highlight lua.Highlight) string {
	draw := func(text string, color int) string {
		props := maps.Clone(highlight.Style)
		if len(highlight.Colors) > 0 {
			props["fg"] = highlight.Colors[color%len(highlight.Colors)]
		}
		return nodes.Render(m.com.Styles, &lua.Node{Kind: "text", Text: text, Props: props}, ansi.StringWidth(text), 1)
	}
	if len(highlight.Colors) <= 1 {
		return draw(highlight.Text, 0)
	}
	var drawn strings.Builder
	characters := uniseg.NewGraphemes(highlight.Text)
	for i := 0; characters.Next(); i++ {
		drawn.WriteString(draw(characters.Str(), i))
	}
	return drawn.String()
}

// pluginSearch is what plugins are asked for the completions popup.
type pluginSearch struct {
	typedCompletion
	// pending is how many plugins have not answered yet.
	pending int
	cancel  context.CancelFunc
}

// typedCompletion is what the popup completes, and where that begins.
type typedCompletion struct {
	trigger, query string
	start          int
}

// openPluginCompletions opens the completions popup when the key has completed
// a word that plugins complete, such as "#".
func (m *UI) openPluginCompletions(msg tea.KeyPressMsg) {
	if m.pluginHost == nil || msg.Text == "" || !m.prompt.Inserting() {
		return
	}
	before := m.prompt.Value()[:m.textareaCursorOffset()]
	start := strings.LastIndexAny(before, " \t\r\n") + 1
	word := before[start:]
	if m.completionsOpen && m.completionTrigger() == word || len(m.luaPlugins().Completers(word)) == 0 {
		return
	}
	m.completionsOpen = true
	m.completionsTrigger = word
	m.completionsQuery = ""
	m.completionsStartIndex = start
	m.completionsPositionStart = m.completionsPosition()
	m.completionsPositionStart.X -= ansi.StringWidth(word)
	m.completions.OpenEmpty()
	m.stopPluginSearch()
}

func (m *UI) stopPluginSearch() {
	if m.pluginEditor.search != nil {
		m.pluginEditor.search.cancel()
		m.pluginEditor.search = nil
	}
}

// searchPlugins asks plugins for completions if what is typed changed. The
// items there are stay until the new ones come in.
func (m *UI) searchPlugins() tea.Cmd {
	if !m.completionsOpen {
		m.stopPluginSearch()
		return nil
	}
	typed := typedCompletion{trigger: m.completionTrigger(), query: m.completionsQuery, start: m.completionsStartIndex}
	if last := m.pluginEditor.search; last != nil && last.typedCompletion == typed {
		return nil
	}
	m.stopPluginSearch()
	completers := m.luaPlugins().Completers(typed.trigger)
	ctx, cancel := context.WithCancel(context.Background())
	search := &pluginSearch{typedCompletion: typed, pending: len(completers), cancel: cancel}
	m.pluginEditor.search = search
	if len(completers) == 0 {
		m.completions.SetLoading(false)
		return nil
	}
	cmds := []tea.Cmd{tea.Tick(loadingDelay, func(time.Time) tea.Msg { return pluginLoadingMsg{search} })}
	for i, completer := range completers {
		cmds = append(cmds, func() tea.Msg {
			offers := completer.Complete(ctx, typed.query)
			return pluginCompletionsMsg{search: search, plugin: i, offers: offers, searched: completer.Search}
		})
	}
	return tea.Batch(cmds...)
}

// showPluginSearch shows that a search is still on.
func (m *UI) showPluginSearch(msg pluginLoadingMsg) {
	if msg.search == m.pluginEditor.search && msg.search.pending > 0 {
		m.completions.SetLoading(true)
	}
}

// addPluginCompletions shows what a plugin offers, unless the user typed on.
func (m *UI) addPluginCompletions(msg pluginCompletionsMsg) {
	if msg.search != m.pluginEditor.search {
		return
	}
	msg.search.pending--
	m.completions.SetPluginItems(msg.plugin, msg.offers, msg.search.query, msg.searched)
	if msg.search.pending == 0 {
		m.completions.SetLoading(false)
	}
}

// insertPluginCompletion puts what the user picked in place of the trigger and
// the query, followed by a space.
func (m *UI) insertPluginCompletion(picked lua.Completion) tea.Cmd {
	start, end, ok := m.completionsSpan()
	if !ok {
		return nil
	}
	prevHeight, prevValue := m.prompt.Height(), m.prompt.Value()
	if err := fitsEditor(prevValue + picked.Insert); err != nil {
		return util.ReportError(err)
	}
	rest := prevValue[end:]
	m.prompt.SetValue(prevValue[:start] + rest)
	m.setTextareaCursorOffset(start)
	text := promptText(picked.Insert)
	switch {
	case text == "" || strings.HasSuffix(text, " "):
		m.prompt.InsertString(text)
	case strings.HasPrefix(rest, " "):
		m.prompt.InsertString(text)
		m.setTextareaCursorOffset(m.textareaCursorOffset() + len(" "))
	default:
		m.prompt.InsertString(text + " ")
	}
	m.updateHistoryDraft(prevValue)
	cmd := m.updateTextareaWithPrevHeight(nil, prevHeight)
	if picked.Attach != "" {
		read, err := m.readAttachment(picked.Attach)
		if err != nil {
			read = util.ReportError(err)
		}
		cmd = tea.Batch(cmd, read)
	}
	return cmd
}
