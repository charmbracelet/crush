package lua

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/crush/internal/stringext"
	"github.com/charmbracelet/x/ansi"
	glua "github.com/yuin/gopher-lua"
)

var (
	// ErrDismissed is the UI's answer to a dialog the user closed without
	// deciding.
	ErrDismissed = errors.New("dismissed")

	// ErrTimeout comes with the UI's answer if the user gave none in time.
	ErrTimeout = errors.New("timeout")
)

type (
	// Confirm asks the user a yes or no question. The result is a bool.
	Confirm struct {
		Plugin   string
		Question string
		Detail   string
		Yes, No  string // the buttons, "" for the UI's words
		// Default is the button that starts selected.
		Default bool
		// Danger marks a yes that cannot be undone.
		Danger bool
		// Timeout answers for the user, with Default and [ErrTimeout], once
		// it has passed without them touching the dialog. Zero waits forever.
		Timeout time.Duration
	}

	// Choose asks the user to pick from a list. The result is the indexes
	// of the picked items, a []int.
	Choose struct {
		Plugin      string
		Title       string
		Detail      string
		Placeholder string
		Items       []Choice
		Selected    []int
		// Multiple lets the user pick any number of items instead of one.
		Multiple bool
		// Timeout dismisses the dialog, with [ErrTimeout], once it has passed
		// without the user touching it. Zero waits forever.
		Timeout time.Duration
	}

	// Choice is an item of [Choose].
	Choice struct {
		Label  string
		Detail string
	}

	// Input asks the user for a line of text. The result is a string.
	Input struct {
		Plugin      string
		Title       string
		Detail      string
		Placeholder string
		Value       string
		// Password hides what is typed.
		Password bool
		// Validate returns what is wrong with a text, or "". It waits for
		// the plugin, so it must not be called on the UI's goroutine. Nil
		// accepts everything.
		Validate func(ctx context.Context, text string) string
		// Timeout is as for [Choose].
		Timeout time.Duration
	}

	// Write asks the user for a text of several lines. The result is a
	// string.
	Write struct {
		Plugin      string
		Title       string
		Detail      string
		Placeholder string
		Value       string
		// Validate is as for [Input].
		Validate func(ctx context.Context, text string) string
		// Timeout is as for [Choose].
		Timeout time.Duration
	}

	// Form asks for several things on one page. The result is a []any with
	// what the dialog of each field would return.
	Form struct {
		Plugin string
		Title  string
		Detail string
		Fields []Field
		// Timeout is as for [Choose].
		Timeout time.Duration
	}

	// Field is one question of a [Form].
	Field struct {
		Label string
		// Required keeps the form open while the field is empty.
		Required bool
		// Ask is a [Confirm], [Choose], [Input] or [Write]. Its title and
		// timeout are not used.
		Ask any
	}

	// Pager shows something long until the user closes it. There is no
	// result.
	Pager struct {
		Plugin  string
		Title   string
		Content *View
	}

	// Spin shows that the plugin is working until the request's context
	// ends. If the user cancels before that, the error is [ErrDismissed].
	Spin struct {
		Plugin string
		Title  string
	}
)

const (
	// spinDelay is how long a function may take before crush.ui.spin shows
	// anything, so quick ones do not flash a dialog.
	spinDelay = 150 * time.Millisecond

	// The UI lays dialogs out on its own goroutine, which must not take
	// long whatever a plugin comes up with. What is shown is cut off, a row
	// after some cells and text that wraps after some bytes. More than what
	// can be edited or picked from is an error.
	maxLineWidth   = 500
	maxDetailSize  = 32 << 10
	maxContentSize = 1 << 20
	maxValueSize   = 256 << 10
	maxChoices     = 100_000
	maxFields      = 100

	// maxTimeout is about thirty years, well within a time.Duration.
	maxTimeout = 1e9
)

// errNoChoices is what a plugin gets for asking to pick from an empty list.
var errNoChoices = errors.New("nothing to choose from")

// DetachUI says that the UI has ended. What plugins ask of it from then on, for
// example because Crush is about to exit, fails with [ErrNoUI] instead of
// waiting for an answer.
func (m *Manager) DetachUI() { m.AttachUI(noUI{}) }

// noUI takes the place of a UI that has ended.
type noUI struct{}

func (noUI) Do(context.Context, any) (any, error) { return nil, ErrNoUI }

func (noUI) Redraw() {}

// dialogModule adds the functions of crush.ui that ask the user something.
// They wait for the answer, which is nil when the user closes the dialog and
// when there is no UI.
func dialogModule(p *Plugin, L *glua.LState, crush *glua.LTable) {
	L.SetFuncs(namespace(L, crush, "ui"), map[string]glua.LGFunction{
		"confirm": p.askConfirm,
		"choose":  p.askChoose,
		"input":   p.askInput,
		"write":   p.askWrite,
		"form":    p.askForm,
		"pager":   p.showPager,
		"spin":    p.spin,
	})
}

// askConfirm implements crush.ui.confirm(question, options).
func (p *Plugin) askConfirm(L *glua.LState) int {
	title, s := dialogLine(L.CheckString(1)), optionsArg(L, 2)
	request := p.confirmFrom(s)
	request.Question, request.Timeout = title, timeoutFrom(s)
	checkOptions(L, 2, s)
	answer, late := p.askUser(L, request)
	return pushAnswer(L, toLua(L, answer), late)
}

// askChoose implements crush.ui.choose(title, items, options). It returns the
// item and its index, or a list of items if the user may pick several.
func (p *Plugin) askChoose(L *glua.LState) int {
	title, s := dialogLine(L.CheckString(1)), optionsArg(L, 3)
	from, err := choicesFrom(L.CheckTable(2))
	if err != nil {
		L.ArgError(2, err.Error())
	}
	request := p.chooseFrom(s, from, s.get("selected"))
	request.Title, request.Timeout = title, timeoutFrom(s)
	checkOptions(L, 3, s)
	if len(from.items) == 0 {
		L.Push(glua.LNil)
		L.Push(glua.LString(errNoChoices.Error()))
		return 2
	}
	answer, late := p.askUser(L, request)
	if late {
		return pushAnswer(L, glua.LNil, late)
	}
	picked, index := from.picked(L, answer, request.Multiple)
	L.Push(picked)
	L.Push(index)
	return 2
}

// askInput implements crush.ui.input(title, options).
func (p *Plugin) askInput(L *glua.LState) int {
	title, s := dialogLine(L.CheckString(1)), optionsArg(L, 2)
	request := p.inputFrom(s)
	request.Title, request.Timeout = title, timeoutFrom(s)
	checkOptions(L, 2, s)
	answer, late := p.askUser(L, request)
	return pushAnswer(L, toLua(L, answer), late)
}

// askWrite implements crush.ui.write(title, options).
func (p *Plugin) askWrite(L *glua.LState) int {
	title, s := dialogLine(L.CheckString(1)), optionsArg(L, 2)
	request := p.writeFrom(s)
	request.Title, request.Timeout = title, timeoutFrom(s)
	checkOptions(L, 2, s)
	answer, late := p.askUser(L, request)
	return pushAnswer(L, toLua(L, answer), late)
}

// askForm implements crush.ui.form(title, fields, options). It returns a
// table with the value of each field by its name.
func (p *Plugin) askForm(L *glua.LState) int {
	title, list, s := dialogLine(L.CheckString(1)), L.CheckTable(2), optionsArg(L, 3)
	request := Form{Plugin: p.name, Title: title, Detail: dialogText(s.str("detail", "")), Timeout: timeoutFrom(s)}
	checkOptions(L, 3, s)
	if n := list.Len(); n > maxFields {
		L.ArgError(2, fmt.Sprintf("%d fields are too many for a form; the limit is %d", n, maxFields))
	}

	var fields []formField
	for i := 1; i <= list.Len(); i++ {
		// `cond and field` leaves a field out.
		if !glua.LVAsBool(list.RawGetInt(i)) {
			continue
		}
		field, err := p.fieldFrom(list.RawGetInt(i))
		if slices.ContainsFunc(fields, func(f formField) bool { return f.name == field.name }) && err == nil {
			err = fmt.Errorf("there already is a field called %q", field.name)
		}
		switch {
		case errors.Is(err, errNoChoices):
			L.Push(glua.LNil)
			L.Push(glua.LString(fmt.Sprintf("%s: %v", field.name, err)))
			return 2
		case err != nil:
			L.ArgError(2, fmt.Sprintf("field %d: %v", i, err))
		}
		fields = append(fields, field)
		request.Fields = append(request.Fields, field.Field)
	}
	if len(fields) == 0 {
		L.ArgError(2, `expected a list of fields, such as { name = "city" }`)
	}

	answer, late := p.askUser(L, request)
	answers, ok := answer.([]any)
	if !ok || len(answers) != len(fields) {
		return pushAnswer(L, glua.LNil, late)
	}
	values := L.CreateTable(0, len(fields))
	for i, field := range fields {
		value := field.value(L, answers[i])
		values.RawSetString(field.name, value)
	}
	L.Push(values)
	return 1
}

// showPager implements crush.ui.pager(title, content). content is what any
// view can show.
func (p *Plugin) showPager(L *glua.LState) int {
	title := dialogLine(L.CheckString(1))
	view, err := newView(p, "the pager", L.CheckAny(2))
	if err != nil {
		L.ArgError(2, err.Error())
	}
	defer view.track()()
	p.askUser(L, Pager{Plugin: p.name, Title: title, Content: view})
	return 0
}

// spin implements crush.ui.spin(title, fn). It runs fn right here and returns
// its results, and meanwhile the UI shows that something is going on. If the
// user cancels, fn ends early and the results are nil and "canceled".
func (p *Plugin) spin(L *glua.LState) int {
	title, fn := dialogLine(L.CheckString(1)), L.CheckFunction(2)
	caller := L.Context()
	switch {
	case caller.Value(loadingKey{}) != nil:
		L.RaiseError("%s", errLoading.Error())
	case isDrawing(caller):
		L.RaiseError("%s", errDrawing.Error())
	}
	ctx, cancel := context.WithCancelCause(caller)
	defer cancel(nil)
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(spinDelay):
		}
		if _, err := p.m.do(ctx, Spin{Plugin: p.name, Title: title}); errors.Is(err, ErrDismissed) {
			cancel(ErrDismissed)
		}
	}()

	L.SetTop(0)
	L.Push(fn)
	L.SetContext(ctx)
	returned := protectedCall(L, nil)
	L.SetContext(caller)
	if L.Get(-returned) == glua.LTrue {
		return returned - 1
	}
	if errors.Is(context.Cause(ctx), ErrDismissed) && caller.Err() == nil {
		L.Push(glua.LNil)
		L.Push(glua.LString("canceled"))
		return 2
	}
	// What fn raised is for the caller, just as if it had called fn itself.
	L.Error(L.Get(-1), 0)
	return 0
}

// askUser has the UI show a dialog and returns the user's answer, or nil if
// they closed it or there is no UI. late means that the time ran out.
func (p *Plugin) askUser(L *glua.LState, request any) (answer any, late bool) {
	answer, err := p.askUI(L, request)
	late = errors.Is(err, ErrTimeout)
	if err != nil && !late && !errors.Is(err, ErrDismissed) && !errors.Is(err, ErrNoUI) {
		L.RaiseError("%s", err.Error())
	}
	return answer, late
}

// pushAnswer returns an answer to Lua. A second result says if it is not the
// user's but came with the end of the time.
func pushAnswer(L *glua.LState, answer glua.LValue, late bool) int {
	L.Push(answer)
	if !late {
		return 1
	}
	L.Push(glua.LString(ErrTimeout.Error()))
	return 2
}

func (p *Plugin) confirmFrom(s *spec) Confirm {
	danger := s.flag("danger", false)
	return Confirm{
		Plugin: p.name,
		Detail: dialogText(s.str("detail", "")),
		Yes:    dialogLine(s.str("yes", "")),
		No:     dialogLine(s.str("no", "")),
		Danger: danger,
		// As with permissions, a reflex must not do something that cannot
		// be undone.
		Default: s.flag("default", !danger),
	}
}

func (p *Plugin) chooseFrom(s *spec, from choices, selected glua.LValue) Choose {
	return Choose{
		Plugin:      p.name,
		Detail:      dialogText(s.str("detail", "")),
		Placeholder: dialogLine(s.str("placeholder", "")),
		Multiple:    s.flag("multiple", false),
		Items:       from.items,
		Selected:    from.find(s, selected),
	}
}

func (p *Plugin) inputFrom(s *spec) Input {
	return Input{
		Plugin:      p.name,
		Detail:      dialogText(s.str("detail", "")),
		Placeholder: dialogLine(s.str("placeholder", "")),
		Value:       textFrom(s),
		Password:    s.flag("password", false),
		Validate:    p.validator(s.fn("validate")),
	}
}

func (p *Plugin) writeFrom(s *spec) Write {
	return Write{
		Plugin:      p.name,
		Detail:      dialogText(s.str("detail", "")),
		Placeholder: dialogLine(s.str("placeholder", "")),
		Value:       textFrom(s),
		Validate:    p.validator(s.fn("validate")),
	}
}

// formField is a [Field] as Lua knows it.
type formField struct {
	Field
	name string
	from choices // the items of a [Choose]
}

// fieldKinds are the kinds of fields a form can have.
var fieldKinds = []string{"choose", "confirm", "input", "write"}

// fieldFrom reads a field of a form: its name, label and kind, whether it is
// required, and the options of its kind. value is what the field starts with,
// whatever its kind.
func (p *Plugin) fieldFrom(value glua.LValue) (field formField, err error) {
	table, ok := value.(*glua.LTable)
	if !ok {
		return field, fmt.Errorf(`expected a table, such as { name = "city" }, not %s`, describe(value))
	}
	s := &spec{table: table}
	field.name = s.str("name", "")
	words := strings.NewReplacer("_", " ", "-", " ").Replace(dialogLine(field.name))
	field.Label = cmp.Or(dialogLine(s.str("label", "")), stringext.Capitalize(words))
	field.Required = s.flag("required", false)
	switch kind := s.str("kind", "input"); kind {
	case "confirm":
		ask := p.confirmFrom(s)
		ask.Default = s.flag("value", ask.Default)
		field.Ask = ask
	case "choose":
		items, ok := s.get("items").(*glua.LTable)
		if !ok {
			return field, errors.New("items must be a list")
		}
		if field.from, err = choicesFrom(items); err != nil {
			return field, err
		}
		selected := s.get("selected")
		if v := s.get("value"); v != glua.LNil {
			selected = v
		}
		field.Ask = p.chooseFrom(s, field.from, selected)
	case "input":
		field.Ask = p.inputFrom(s)
	case "write":
		field.Ask = p.writeFrom(s)
	default:
		return field, fmt.Errorf("there is no kind %q%s; the kinds are %s", kind, suggest(kind, fieldKinds), joinWords(fieldKinds))
	}
	switch _, choosing := field.Ask.(Choose); {
	case s.done() != nil:
		return field, s.done()
	case field.name == "":
		return field, errors.New("it needs a name")
	case choosing && len(field.from.items) == 0:
		return field, errNoChoices
	}
	return field, nil
}

// value turns the UI's answer for the field into what Lua gets.
func (f formField) value(L *glua.LState, answer any) glua.LValue {
	if ask, ok := f.Ask.(Choose); ok {
		picked, _ := f.from.picked(L, answer, ask.Multiple)
		return picked
	}
	return toLua(L, answer)
}

// choices are the items of a list that a plugin gave.
type choices struct {
	items []Choice
	// values are the items as the plugin gave them, and indexes where in
	// its list, which may change while the user makes up their mind.
	values  []glua.LValue
	indexes []int
}

// choicesFrom reads what the user can choose from: strings, or tables with a
// label, maybe a detail, and whatever else the plugin wants back. Nil and
// false are left out, so `cond and item` works.
func choicesFrom(list *glua.LTable) (from choices, err error) {
	n := list.Len()
	if n > maxChoices {
		return from, fmt.Errorf("%d items are too many to choose from; the limit is %d", n, maxChoices)
	}
	for i := 1; i <= n; i++ {
		var item Choice
		value := list.RawGetInt(i)
		switch v := value.(type) {
		case glua.LString, glua.LNumber:
			item.Label = v.String()
		case *glua.LTable:
			s := spec{table: v}
			label := s.get("label")
			if !glua.LVCanConvToString(label) {
				s.fail("label", "a string", label)
			}
			item.Label, item.Detail = label.String(), s.str("detail", "")
			if s.err != nil {
				return from, fmt.Errorf("item %d: %w", i, s.err)
			}
		default:
			if !glua.LVAsBool(v) {
				continue
			}
			return from, fmt.Errorf("item %d must be a string or a table with a label, not %s", i, describe(v))
		}
		from.items = append(from.items, Choice{Label: dialogLine(item.Label), Detail: dialogLine(item.Detail)})
		from.values = append(from.values, value)
		from.indexes = append(from.indexes, i)
	}
	if key, _ := list.Next(glua.LNil); n == 0 && key != glua.LNil {
		return from, errors.New("expected a list, not a table with named fields")
	}
	return from, nil
}

// find returns the items that selected names: by index, by label, by being
// the item, or as a list of those. What is not there is left out, since a
// plugin may remember a choice from when there were others.
func (c choices) find(s *spec, selected glua.LValue) []int {
	names := []glua.LValue{selected}
	if list, ok := selected.(*glua.LTable); ok && list.RawGetString("label") == glua.LNil {
		names = nil
		for i := 1; i <= list.Len(); i++ {
			names = append(names, list.RawGetInt(i))
		}
	}
	const want = "an index, a label or a list of those"
	labeled := func(label glua.LValue) int {
		line := dialogLine(label.String())
		return slices.IndexFunc(c.items, func(item Choice) bool { return item.Label == line })
	}
	var found []int
	for _, name := range names {
		place := -1
		switch v := name.(type) {
		case *glua.LNilType:
		case glua.LNumber:
			place = slices.Index(c.indexes, int(v))
		case glua.LString:
			place = labeled(v)
		case *glua.LTable:
			label := v.RawGetString("label")
			if label == glua.LNil {
				s.fail("selected", want, v)
			}
			if place = slices.Index(c.values, name); place < 0 {
				place = labeled(label)
			}
		default:
			s.fail("selected", want, v)
		}
		if place >= 0 {
			found = append(found, place)
		}
	}
	slices.Sort(found)
	return slices.Compact(found)
}

// picked turns the UI's answer into the item the user picked, just as the
// plugin gave it, and its index, or into a list of items.
func (c choices) picked(L *glua.LState, answer any, multiple bool) (picked, index glua.LValue) {
	places, ok := answer.([]int)
	if !ok {
		return glua.LNil, glua.LNil
	}
	items := L.CreateTable(len(places), 0)
	for _, place := range places {
		if place < 0 || place >= len(c.values) {
			continue
		}
		if !multiple {
			return c.values[place], glua.LNumber(c.indexes[place])
		}
		items.Append(c.values[place])
	}
	if !multiple {
		return glua.LNil, glua.LNil
	}
	return items, glua.LNil
}

// validator returns a function that asks fn what is wrong with a text. fn
// returns nil if nothing is. If fn itself fails, that is what is wrong: the
// text has not been checked.
func (p *Plugin) validator(fn *glua.LFunction) func(ctx context.Context, text string) string {
	if fn == nil {
		return nil
	}
	return func(ctx context.Context, text string) (problem string) {
		err := p.call(ctx, fn, func(*glua.LState) []glua.LValue {
			return []glua.LValue{glua.LString(text)}
		}, func(_ *glua.LState, results []glua.LValue) error {
			if len(results) == 0 || results[0] == glua.LNil {
				return nil
			}
			message, ok := results[0].(glua.LString)
			if !ok {
				return fmt.Errorf("validate must return nil or what is wrong with the text, not %s", describe(results[0]))
			}
			problem = dialogText(string(message))
			return nil
		})
		if err != nil {
			slog.Error("Plugin failed", "plugin", p.name, "in", "validate", "error", err)
			return dialogText(err.Error())
		}
		return problem
	}
}

// textFrom reads the text that a field starts with.
func textFrom(s *spec) string {
	text := s.str("value", "")
	if len(text) > maxValueSize && s.err == nil {
		s.err = fmt.Errorf("value is too long to edit; the limit is %d KiB", maxValueSize>>10)
	}
	return text
}

func timeoutFrom(s *spec) time.Duration {
	n := s.num("timeout", 0)
	if (n < 0 || math.IsNaN(n)) && s.err == nil {
		s.err = errors.New("timeout must be a number of seconds from 0 up")
	}
	return seconds(min(n, maxTimeout))
}

// dialogLine makes text of a plugin fit to be shown in one row.
func dialogLine(s string) string {
	return ansi.Truncate(strings.Join(strings.Fields(dialogText(s)), " "), maxLineWidth, "…")
}

// dialogText makes text of a plugin fit to be shown.
func dialogText(s string) string { return cleanText(s, maxDetailSize) }

// PagerText is dialogText for all that a pager shows.
func PagerText(s string) string { return cleanText(s, maxContentSize) }

// cleanText removes from s what would garble the screen, escape sequences and
// other control characters, and cuts off what goes beyond limit bytes.
func cleanText(s string, limit int) string {
	if len(s) > limit {
		s = s[:limit] + "…"
	}
	s = ansi.Strip(strings.ToValidUTF8(s, "\uFFFD"))
	return stringext.Printable(stringext.NormalizeSpace(s))
}
