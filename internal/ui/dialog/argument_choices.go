package dialog

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/sahilm/fuzzy"
)

// maxArgumentChoices is how many choices show at a time.
const maxArgumentChoices = 6

// argumentChoices are the values offered for an argument, in a list that
// opens under its input.
type argumentChoices struct {
	// all are the only values it can have. Otherwise suggest has some for
	// what is typed.
	all      []string
	suggest  func(ctx context.Context, typed string) []string
	required bool

	shown    []string // those that go with what is typed
	selected int      // of shown, -1 for none
	moved    bool     // the user picked selected
	// rows is the height of the list. It does not shrink again, or the
	// dialog would jump while the user types.
	rows   int
	cancel context.CancelFunc
}

// argumentSuggestionsMsg brings the choices that suggest returned.
type argumentSuggestionsMsg struct {
	choices *argumentChoices
	typed   string
	values  []string
}

// NewPluginArguments asks for the arguments of a Lua plugin's command, some
// of which may be known. suggest returns values for an argument that go with
// what is typed, and is called off the UI's goroutine.
func NewPluginArguments(com *common.Common, action ActionRunPluginCommand, known map[string]string, suggest func(ctx context.Context, arg, typed string) []string) (*Arguments, tea.Cmd) {
	command := action.Command
	fields := make([]commands.Argument, len(command.Args))
	for i, arg := range command.Args {
		fields[i] = commands.Argument{ID: arg.Name, Title: arg.Name, Description: arg.Description, Required: arg.Required}
	}
	a := NewArguments(com, command.Name, command.Description, fields, action)
	a.choices = make([]*argumentChoices, len(command.Args))
	first := -1
	for i, arg := range command.Args {
		a.inputs[i].SetValue(known[arg.Name])
		a.inputs[i].CursorEnd()
		switch {
		case arg.Suggests:
			a.choices[i] = &argumentChoices{required: arg.Required, selected: -1, suggest: func(ctx context.Context, typed string) []string {
				return suggest(ctx, arg.Name, typed)
			}}
		case len(arg.Choices) > 0:
			a.choices[i] = &argumentChoices{required: arg.Required, all: arg.Choices}
		}
		if first < 0 && !arg.Accepts(known[arg.Name]) {
			first = i
		}
	}
	return a, a.focusInput(max(0, first))
}

// choicesAt returns the choices of a field, nil if it takes any text.
func (a *Arguments) choicesAt(field int) *argumentChoices {
	if field >= len(a.choices) {
		return nil
	}
	return a.choices[field]
}

// refresh finds the choices for what is typed now.
func (c *argumentChoices) refresh(typed string) tea.Cmd {
	if c == nil {
		return nil
	}
	c.moved = false
	if c.suggest != nil {
		if c.cancel != nil {
			c.cancel()
		}
		ctx, cancel := context.WithCancel(context.Background())
		c.cancel = cancel
		return func() tea.Msg {
			defer cancel()
			return argumentSuggestionsMsg{choices: c, typed: typed, values: c.suggest(ctx, typed)}
		}
	}
	c.show(c.all, 0)
	switch i := slices.Index(c.all, typed); {
	case i >= 0:
		// Coming back to a choice that was made shows the others too.
		c.selected = i
	case typed != "":
		var matches []string
		for _, match := range fuzzy.Find(typed, c.all) {
			matches = append(matches, match.Str)
		}
		c.show(matches, 0)
	case !c.required:
		c.selected = -1
	}
	return nil
}

func (c *argumentChoices) show(values []string, selected int) {
	c.shown, c.selected = values, selected
	c.rows = max(c.rows, min(len(values), maxArgumentChoices))
}

// move selects the next choice in a direction. It reports whether there are
// any. Where none is an answer too, it has a place before the first.
func (c *argumentChoices) move(by int, typed string) bool {
	if c == nil || len(c.shown) == 0 {
		return false
	}
	first := 0
	if c.suggest != nil || !c.required && typed == "" {
		first = -1
	}
	n := len(c.shown) - first
	c.selected = first + ((c.selected-first+by)%n+n)%n
	c.moved = true
	return true
}

// take returns the selected choice.
func (c *argumentChoices) take() (string, bool) {
	if c == nil || c.selected < 0 || c.selected >= len(c.shown) {
		return "", false
	}
	return c.shown[c.selected], true
}

// handleChoices handles what is about the choices of the focused field, and
// reports whether msg was.
func (a *Arguments) handleChoices(msg tea.Msg) bool {
	c := a.choicesAt(a.focused)
	if c == nil {
		return false
	}
	input := &a.inputs[a.focused]
	switch msg := msg.(type) {
	case argumentSuggestionsMsg:
		if msg.choices == c && msg.typed == input.Value() {
			c.show(msg.values, -1)
		}
		return true
	case tea.KeyPressMsg:
		switch {
		case msg.Code == tea.KeyUp && msg.Mod == 0:
			return c.move(-1, input.Value())
		case msg.Code == tea.KeyDown && msg.Mod == 0:
			return c.move(1, input.Value())
		case key.Matches(msg, a.keyMap.Confirm),
			key.Matches(msg, a.keyMap.Next) && (c.moved || input.Value() != ""):
			if choice, ok := c.take(); ok {
				input.SetValue(choice)
				input.CursorEnd()
			}
		}
	}
	return false
}

// checkChoice returns what is wrong with the value of a field that only takes
// certain ones, and moves there.
func (a *Arguments) checkChoice(field int) tea.Cmd {
	c, value := a.choicesAt(field), a.inputs[field].Value()
	if c == nil || len(c.all) == 0 || value == "" || slices.Contains(c.all, value) {
		return nil
	}
	return tea.Batch(a.focusInput(field), util.ReportWarn(fmt.Sprintf("%q is not one of the choices for %s", value, a.arguments[field].Title)))
}

// choiceRows is how many rows the choices of the focused field take.
func (a *Arguments) choiceRows() int {
	if c := a.choicesAt(a.focused); c != nil {
		return c.rows
	}
	return 0
}

// choicesView renders the choices of the focused field, or "".
func (a *Arguments) choicesView(width int) string {
	c, rows := a.choicesAt(a.focused), a.choiceRows()
	if rows == 0 {
		return ""
	}
	t := a.com.Styles
	offset := max(0, min(c.selected-rows/2, len(c.shown)-rows))
	if len(c.shown) > rows {
		width-- // for the scrollbar
	}
	lines := make([]string, rows)
	if len(c.shown) == 0 && c.suggest == nil {
		lines[0] = " " + dialogEmptyState(t, emptyNoMatches, max(0, width-1))
	}
	for i := range min(rows, len(c.shown)) {
		style := t.Dialog.NormalItem
		if offset+i == c.selected {
			style = t.Dialog.SelectedItem
		}
		var cache rowCache
		lines[i] = " " + renderItem(ListItemStyles{ItemBlurred: style}, c.shown[offset+i], "", false, max(0, width-1), &cache, nil)
	}
	return joinScrollbar(t, strings.Join(lines, "\n"), rows, len(c.shown), rows, offset)
}

// fieldTop returns the row a field begins at, below the choices of a focused
// one before it.
func (a *Arguments) fieldTop(field int) int {
	top := field * argumentsFieldHeight
	if field > a.focused {
		top += a.choiceRows()
	}
	return top
}

// fieldView renders a field with its label, its input and its choices.
func (a *Arguments) fieldView(field int, label string, width int) string {
	parts := []string{label, a.inputs[field].View()}
	if field == a.focused {
		if choices := a.choicesView(width); choices != "" {
			parts = append(parts, choices)
		}
	}
	return lipgloss.JoinVertical(lipgloss.Left, append(parts, "")...)
}
