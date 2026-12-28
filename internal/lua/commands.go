package lua

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"unicode"

	"github.com/charmbracelet/crush/internal/stringext"
	glua "github.com/yuin/gopher-lua"
)

// Quit asks the UI to end Crush, as the user does in the quit dialog.
type Quit struct{}

// commandSet is what plugins register with the functions of this file and of
// keys.go.
type commandSet struct {
	commands  registry[*command]
	shortcuts registry[*shortcut]
	bindings  registry[*binding]
	titles    registry[string]

	keys      atomic.Pointer[map[string][]string] // see SetKeys
	keysKnown chan struct{}                       // closed once there are keys
}

// Command is something a plugin added to the command palette. Typing "/name"
// into the editor runs it as well.
type Command struct {
	Name        string
	Description string
	// Plugin is the name of the plugin.
	Plugin string
	// Key is its shortcut, or "" for none.
	Key  string
	Args []CommandArg
}

// CommandArg is something a [Command] wants to know from the user.
type CommandArg struct {
	Name        string
	Description string
	Required    bool
	// Choices are the only values it can have, unless there are none.
	Choices []string
	// Suggests means that [Manager.Suggest] knows values for it.
	Suggests bool
}

// Accepts reports whether value will do for the argument.
func (a CommandArg) Accepts(value string) bool {
	if strings.TrimSpace(value) == "" {
		return !a.Required
	}
	return len(a.Choices) == 0 || slices.Contains(a.Choices, value)
}

// CutCommand splits a command as the user types it, such as "/deploy staging",
// into its name and what follows.
func CutCommand(text string) (name, rest string) {
	text = strings.TrimPrefix(text, "/")
	if i := strings.IndexFunc(text, unicode.IsSpace); i >= 0 {
		return text[:i], strings.TrimSpace(text[i:])
	}
	return text, ""
}

// ParseArgs takes what the user typed after the command's name apart: a word
// for each argument, or several in quotes, and the rest for the last one. ok
// means that the command can run with that.
func (c Command) ParseArgs(text string) (args map[string]string, ok bool) {
	args = make(map[string]string)
	ok = true
	for i, arg := range c.Args {
		var value string
		if i == len(c.Args)-1 {
			value = strings.TrimSpace(text)
			if word, rest := cutWord(value); rest == "" {
				value = word
			}
		} else {
			value, text = cutWord(text)
		}
		if value != "" {
			args[arg.Name] = value
		}
		ok = ok && arg.Accepts(value)
	}
	return args, ok
}

// cutWord cuts off the first word of text, or what is in quotes there.
func cutWord(text string) (word, rest string) {
	text = strings.TrimSpace(text)
	if text != "" && strings.ContainsRune(`"'`, rune(text[0])) {
		if word, rest, ok := strings.Cut(text[1:], text[:1]); ok {
			return word, strings.TrimSpace(rest)
		}
	}
	if i := strings.IndexFunc(text, unicode.IsSpace); i >= 0 {
		return text[:i], strings.TrimSpace(text[i:])
	}
	return text, ""
}

type command struct {
	Command
	p       *Plugin
	run     *glua.LFunction
	when    *condition
	suggest map[string]*glua.LFunction // by argument
}

func (c *command) what() string { return fmt.Sprintf("the %q command", c.Name) }

// Commands returns the commands that the user can run at the moment, in the
// order they were registered. Of several with one name it is the last.
func (m *Manager) Commands() []Command {
	if m == nil {
		return nil
	}
	var commands []Command
	for _, c := range m.activeCommands((*condition).met) {
		commands = append(commands, c.Command)
	}
	return commands
}

func (m *Manager) activeCommands(active func(when *condition) bool) []*command {
	return newest(m.commands.all(), func(c *command) (string, bool) { return c.Name, active(c.when) })
}

// HasCommand reports whether a plugin has a command of that name, even one
// that can't be run at the moment.
func (m *Manager) HasCommand(name string) bool {
	return m != nil && slices.ContainsFunc(m.commands.all(), func(c *command) bool { return c.Name == name })
}

func (m *Manager) command(name string) *command {
	for _, c := range m.activeCommands((*condition).mayBeMet) {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// RunCommand runs a command without waiting for it. args are the values of
// its arguments by name, and text is what the user typed after its name.
func (m *Manager) RunCommand(name, text string, args map[string]string) {
	if m == nil || m.swap.postpone(func() { m.runCommand(name, text, args) }) {
		return
	}
	m.runCommand(name, text, args)
}

func (m *Manager) runCommand(name, text string, args map[string]string) {
	c := m.command(name)
	if c == nil {
		// It went away while the user was filling in its arguments.
		m.notify(Notify{Text: fmt.Sprintf("There is no command %q anymore", name), Level: LevelWarn})
		return
	}
	args = maps.Clone(args)
	maps.DeleteFunc(args, func(_, value string) bool { return value == "" })
	if text == "" {
		var values []string
		for _, arg := range c.Args {
			if value, ok := args[arg.Name]; ok {
				values = append(values, value)
			}
		}
		text = strings.Join(values, " ")
	}
	c.p.runLater(c.what(), c.run, func(L *glua.LState) []glua.LValue {
		table := mapToLua(L, args)
		table.RawSetString("text", glua.LString(text))
		return []glua.LValue{table}
	})
}

// Suggest asks a command for values of an argument that go with what the user
// typed so far. It waits for the plugin, so it must not be called on the UI's
// goroutine.
func (m *Manager) Suggest(ctx context.Context, name, arg, typed string) []string {
	if m == nil {
		return nil
	}
	c := m.command(name)
	if c == nil || c.suggest[arg] == nil {
		return nil
	}
	var values []string
	err := c.p.call(ctx, c.suggest[arg], func(*glua.LState) []glua.LValue {
		return []glua.LValue{glua.LString(typed)}
	}, func(_ *glua.LState, results []glua.LValue) (err error) {
		if len(results) > 0 {
			values, err = choicesFromLua(results[0])
		}
		return err
	})
	c.p.report(fmt.Sprintf("the choices for %q of %s", arg, c.what()), err)
	return values
}

// runLater runs fn after what the plugin already has to do, and reports its
// failure. what names it for that.
func (p *Plugin) runLater(what string, fn *glua.LFunction, args func(L *glua.LState) []glua.LValue) {
	p.post("", func(ctx context.Context) {
		p.report(what, p.call(ctx, fn, args, nil))
	})
}

// commandsModule adds commands, keys and what acts on Crush as a whole.
func commandsModule(p *Plugin, L *glua.LState, crush *glua.LTable) {
	L.SetFuncs(crush, map[string]glua.LGFunction{
		"command":  p.addCommand,
		"commands": p.listCommands,
		"key":      p.addKey,
		"reload":   p.reload,
		// quit() ends Crush.
		"quit": func(L *glua.LState) int {
			// Without a UI, Crush ends by itself.
			_, _ = p.askUI(L, Quit{})
			return 0
		},
	})
	crush.RawSetString("keys", p.newKeys(L))

	// title(text) sets the title of the terminal window until the plugin
	// unloads. title(nil) gives it back.
	untitle := func() {}
	namespace(L, crush, "ui").RawSetString("title", L.NewFunction(func(L *glua.LState) int {
		old := untitle
		untitle = func() {}
		if L.Get(1) != glua.LNil {
			untitle = p.keep(p.m.titles.add(oneLine(L.CheckString(1))))
		}
		old()
		p.m.redraw()
		return 0
	}))
}

// Title returns the window title that a plugin wants, or "".
func (m *Manager) Title() string {
	if m == nil {
		return ""
	}
	if titles := m.titles.all(); len(titles) > 0 {
		return titles[len(titles)-1]
	}
	return ""
}

// addCommand implements crush.command(name, fn | spec), where spec has
//
//	description   shown in the palette and searched
//	args          the name of an argument, or a list of tables with name,
//	              description, required and choices, which is a list or a
//	              function that returns one for what is typed so far
//	key           a shortcut
//	when          a function that returns whether the command is available
//	run           a function that gets a table with the value of each argument
//	              and with text, all that was typed after the name
func (p *Plugin) addCommand(L *glua.LState) int {
	name := L.CheckString(1)
	if name == "" || oneLine(name) != name || strings.ContainsAny(name, " /") {
		L.ArgError(1, fmt.Sprintf("%q can't be the name of a command; use letters, digits and dashes, without a slash or spaces", name))
	}
	c := &command{p: p, Command: Command{Name: name, Plugin: p.name}, suggest: make(map[string]*glua.LFunction)}
	s := spec{table: runOrTable(L, 2)}
	c.Description = oneLine(s.str("description", ""))
	c.run = s.fn("run")
	when := s.fn("when")
	key := s.str("key", "")
	args := s.get("args")
	err := s.done()
	if err == nil && c.run == nil {
		err = errors.New("run is missing, the function to call")
	}
	if err == nil {
		err = c.readArgs(args)
	}
	if err == nil && key != "" {
		c.Key, err = parseShortcut(key)
	}
	if err != nil {
		L.ArgError(2, err.Error())
	}
	c.when = p.newCondition(L, c.what(), when)

	for _, other := range p.m.commands.all() {
		if other.Name == name {
			slog.Info("Command replaced by one with the same name", "command", name, "from", other.Plugin, "by", p.name)
		}
	}
	removeCommand := register(p, &p.m.commands, c)
	removeKey := func() {}
	if c.Key != "" {
		removeKey = p.addShortcut(&shortcut{p: p, when: c.when, Shortcut: Shortcut{Key: c.Key, Description: c.Description, Plugin: p.name, Command: name}})
	}
	L.Push(p.newHandle(L, p.keep(func() {
		removeKey()
		removeCommand()
		c.when.forget()
	}), nil))
	return 1
}

// readArgs reads the args of a command's spec.
func (c *command) readArgs(value glua.LValue) error {
	switch v := value.(type) {
	case *glua.LNilType:
		return nil
	case glua.LString:
		if c.Args = []CommandArg{{Name: oneLine(string(v)), Required: true}}; c.Args[0].Name == "" {
			return errors.New("args must not be empty")
		}
		return nil
	case *glua.LTable:
		for i := 1; i <= v.Len(); i++ {
			arg, err := c.readArg(v.RawGetInt(i))
			if err != nil {
				return fmt.Errorf("args[%d]: %w", i, err)
			}
			if slices.ContainsFunc(c.Args, func(other CommandArg) bool { return other.Name == arg.Name }) {
				return fmt.Errorf("args[%d]: there already is an argument %q", i, arg.Name)
			}
			c.Args = append(c.Args, arg)
		}
		if len(c.Args) == 0 {
			return errors.New("args must be a list of tables with a name each")
		}
		if len(c.Args) > 1 && slices.ContainsFunc(c.Args, func(arg CommandArg) bool { return arg.Name == "text" }) {
			return errors.New(`one of several arguments can't be called "text", since run gets all of them as args.text`)
		}
		return nil
	}
	return fmt.Errorf("args must be the name of an argument or a list of tables, not %s", describe(value))
}

func (c *command) readArg(value glua.LValue) (CommandArg, error) {
	table, ok := value.(*glua.LTable)
	if !ok {
		return CommandArg{}, fmt.Errorf("expected a table, got %s", describe(value))
	}
	s := spec{table: table}
	arg := CommandArg{
		Name:        oneLine(s.str("name", "")),
		Description: oneLine(s.str("description", "")),
		Required:    s.flag("required", false),
	}
	choices := s.get("choices")
	if err := s.done(); err != nil {
		return arg, err
	}
	if arg.Name == "" {
		return arg, errors.New("name is missing")
	}
	if fn, ok := choices.(*glua.LFunction); ok {
		c.suggest[arg.Name] = fn
		arg.Suggests = true
		return arg, nil
	}
	var err error
	if arg.Choices, err = choicesFromLua(choices); err != nil {
		return arg, fmt.Errorf("choices: %w", err)
	}
	return arg, nil
}

// choicesFromLua reads a list of values to choose from.
func choicesFromLua(value glua.LValue) ([]string, error) {
	switch v := value.(type) {
	case *glua.LNilType:
		return nil, nil
	case *glua.LTable:
		var choices []string
		seen := make(map[string]bool)
		for i := 1; i <= v.Len(); i++ {
			switch item := v.RawGetInt(i).(type) {
			case glua.LString, glua.LNumber:
				if choice := oneLine(item.String()); choice != "" && !seen[choice] {
					seen[choice] = true
					choices = append(choices, choice)
				}
			default:
				return nil, fmt.Errorf("item %d must be a string, not %s", i, describe(item))
			}
		}
		return choices, nil
	}
	return nil, fmt.Errorf("expected a list of strings, got %s", describe(value))
}

// listCommands implements crush.commands(), which returns what the user can
// run right now, as tables with name, description, key and plugin.
func (p *Plugin) listCommands(L *glua.LState) int {
	list := L.NewTable()
	for _, c := range p.m.Commands() {
		item := map[string]any{"name": c.Name, "description": c.Description, "plugin": c.Plugin}
		if c.Key != "" {
			item["key"] = c.Key
		}
		list.Append(toLua(L, item))
	}
	L.Push(list)
	return 1
}

// runOrTable returns the options of a registration that can also be given as
// just the function that is its run.
func runOrTable(L *glua.LState, n int) *glua.LTable {
	switch v := L.Get(n).(type) {
	case *glua.LTable:
		return v
	case *glua.LFunction:
		table := L.NewTable()
		table.RawSetString("run", v)
		return table
	}
	L.ArgError(n, "expected a function or a table with run")
	return nil
}

// maxLineLength is more than anyone can read in a line. Longer texts of plugins
// would only slow the UI down.
const maxLineLength = 1000

// oneLine makes a text of a plugin's safe to show in a single line.
func oneLine(s string) string {
	s = s[:min(len(s), maxLineLength)]
	return strings.Join(strings.Fields(stringext.Printable(strings.ToValidUTF8(s, ""))), " ")
}

// condition is a function that says whether something of a plugin applies at
// the moment. It runs like a view: whenever the plugin's code did, and never
// on the goroutine of the UI, which goes by the last answer. Until there is
// one, it is no. A nil condition always applies.
type condition struct {
	view    *View
	untrack func()
}

// newCondition returns the condition for a when function, nil without one.
// what names the thing it is for.
func (p *Plugin) newCondition(L *glua.LState, what string, when *glua.LFunction) *condition {
	if when == nil {
		return nil
	}
	// A view that shows something stands for yes. Views only fail to be made
	// from what isn't a function.
	view, _ := newView(p, "when of "+what, L.NewFunction(func(L *glua.LState) int {
		L.Push(when)
		L.Call(0, 1)
		if glua.LVIsFalse(L.Get(-1)) {
			return 0
		}
		L.Push(glua.LString("yes"))
		return 1
	}))
	c := &condition{view: view, untrack: view.track()}
	c.met() // The first look has it run for the first time.
	return c
}

func (c *condition) met() bool { return c == nil || c.view.Node(1, 1) != nil }

// mayBeMet is met, but with a yes while there is no answer. That is so right
// after a reload, and the user went by what the plugin said before it.
func (c *condition) mayBeMet() bool {
	if c.met() {
		return true
	}
	c.view.mu.Lock()
	defer c.view.mu.Unlock()
	return !c.view.drawn
}

func (c *condition) forget() {
	if c != nil {
		c.untrack()
	}
}
