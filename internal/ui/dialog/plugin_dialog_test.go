package dialog

import (
	"context"
	"fmt"
	"image"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/charmbracelet/crush/internal/ui/anim"
	"github.com/charmbracelet/crush/internal/ui/common"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// pluginTest is a dialog of a plugin with what it answered so far.
type pluginTest struct {
	PluginDialog
	t       *testing.T
	cmd     tea.Cmd // what set the dialog going
	answers []any
	errs    []error
}

func newPluginTest(t *testing.T, request any) *pluginTest {
	t.Helper()
	p := &pluginTest{t: t}
	p.PluginDialog, p.cmd = NewPluginDialog(t.Context(), newPickerTestCommon(), request, func(value any, err error) {
		p.answers, p.errs = append(p.answers, value), append(p.errs, err)
	})
	return p
}

// press sends keys by name, or a text as it is typed.
func (p *pluginTest) press(keys ...string) (last Action) {
	p.t.Helper()
	codes := map[string]tea.KeyPressMsg{
		"enter": {Code: tea.KeyEnter}, "esc": {Code: tea.KeyEscape}, "tab": {Code: tea.KeyTab},
		"shift+tab": {Code: tea.KeyTab, Mod: tea.ModShift}, "ctrl+enter": {Code: tea.KeyEnter, Mod: tea.ModCtrl},
		"up": {Code: tea.KeyUp}, "down": {Code: tea.KeyDown}, "left": {Code: tea.KeyLeft}, "right": {Code: tea.KeyRight},
		"pgup": {Code: tea.KeyPgUp}, "pgdown": {Code: tea.KeyPgDown}, "home": {Code: tea.KeyHome}, "end": {Code: tea.KeyEnd},
		"space": {Code: tea.KeySpace, Text: " "}, "backspace": {Code: tea.KeyBackspace},
		"ctrl+j": {Code: 'j', Mod: tea.ModCtrl}, "ctrl+o": {Code: 'o', Mod: tea.ModCtrl},
	}
	for _, name := range keys {
		if key, ok := codes[name]; ok {
			last = p.HandleMsg(key)
			continue
		}
		for _, r := range name {
			last = p.HandleMsg(keyMsg(r))
		}
	}
	return last
}

// click presses the mouse button on text on a screen of 100 by 30 cells.
func (p *pluginTest) click(text string) Action {
	p.t.Helper()
	at := paintedTextPoint(p.t, drawScreen(p, image.Rect(0, 0, 100, 30)), text)
	action := p.HandleMsg(tea.MouseClickMsg{X: at.X, Y: at.Y, Button: tea.MouseLeft})
	p.HandleMsg(tea.MouseReleaseMsg{X: at.X, Y: at.Y})
	return action
}

// screen returns what the dialog looks like on a screen of 100 by 30 cells.
func (p *pluginTest) screen() string {
	p.t.Helper()
	return strings.Join(drawFits(p.t, p, 100, 30), "\n")
}

// answered checks that the dialog gave exactly one answer, and closes.
func (p *pluginTest) answered(action Action, want any) {
	p.t.Helper()
	require.Equal(p.t, ActionClosePluginDialog{ID: p.ID()}, action)
	require.Equal(p.t, []any{want}, p.answers)
	require.Equal(p.t, []error{nil}, p.errs)
}

func (p *pluginTest) dismissed(action Action) {
	p.t.Helper()
	require.Equal(p.t, ActionClosePluginDialog{ID: p.ID()}, action)
	require.Equal(p.t, []error{lua.ErrDismissed}, p.errs)
}

// timedOut checks that the dialog gave want as its answer because the time was
// up, and closes.
func (p *pluginTest) timedOut(action Action, want any) {
	p.t.Helper()
	require.Equal(p.t, ActionClosePluginDialog{ID: p.ID()}, action)
	require.Equal(p.t, []any{want}, p.answers)
	require.Equal(p.t, []error{lua.ErrTimeout}, p.errs)
}

func (p *pluginTest) open() {
	p.t.Helper()
	require.Empty(p.t, p.errs, "the dialog must still be open")
}

// messages runs a command and returns the messages it has for the dialog.
func (p *pluginTest) messages(cmd tea.Cmd) (msgs []tea.Msg) {
	p.t.Helper()
	if cmd == nil {
		return nil
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, cmd := range msg {
			msgs = append(msgs, p.messages(cmd)...)
		}
	case PluginDialogMsg:
		require.Equal(p.t, p.ID(), msg.ID)
		msgs = append(msgs, msg.Msg)
	}
	return msgs
}

func TestPluginConfirm(t *testing.T) {
	t.Parallel()
	ask := lua.Confirm{Question: "Deploy?", Detail: "To everyone.", Yes: "Deploy", Default: true}
	no := ask
	no.Default = false
	for _, tt := range []struct {
		ask  lua.Confirm
		keys []string
		want bool
	}{
		{ask, []string{"enter"}, true},
		{no, []string{"enter"}, false},
		{ask, []string{"space"}, true},
		{ask, []string{"right", "enter"}, false},
		{ask, []string{"tab", "enter"}, false},
		{ask, []string{"left", "left", "enter"}, true},
		{no, []string{"shift+tab", "enter"}, true},
		{no, []string{"y"}, true},
		{no, []string{"Y"}, true},
		{ask, []string{"n"}, false},
	} {
		p := newPluginTest(t, tt.ask)
		p.answered(p.press(tt.keys...), tt.want)
	}

	p := newPluginTest(t, ask)
	screen := p.screen()
	require.Contains(t, screen, "Deploy?")
	require.Contains(t, screen, "To everyone.")
	require.True(t, p.Asks())
	p.press("x", "7", "down")
	p.open()
	p.dismissed(p.press("esc"))
	p.closed()
	require.Len(t, p.errs, 1, "closing the dialog must not answer again")

	p = newPluginTest(t, ask)
	p.answered(p.click("  No  "), false)
	p = newPluginTest(t, no)
	require.Nil(t, p.click("To everyone."))
	p.answered(p.click("  Deploy  "), true)
}

func TestPluginConfirmTimeout(t *testing.T) {
	t.Parallel()
	ask := lua.Confirm{Question: "Go on?", Timeout: 2500 * time.Millisecond}
	p := newPluginTest(t, ask)
	require.NotNil(t, p.cmd)
	require.Contains(t, p.screen(), "No (3)")
	require.NotNil(t, p.HandleMsg(countdownMsg{}))
	require.Contains(t, p.screen(), "No (2)")
	p.HandleMsg(countdownMsg{})
	require.Contains(t, p.screen(), "No (1)")
	p.open()
	p.timedOut(p.HandleMsg(countdownMsg{}), false)

	// Whoever uses the dialog wants to decide.
	p = newPluginTest(t, ask)
	p.press("left")
	require.NotContains(t, p.screen(), "(")
	for range 5 {
		p.HandleMsg(countdownMsg{})
	}
	p.open()
	p.answered(p.press("enter"), true)

	require.Nil(t, newPluginTest(t, lua.Confirm{Question: "Go on?"}).cmd)

	// Other dialogs have no answer to give.
	for _, ask := range []any{
		lua.Choose{Title: "x", Items: []lua.Choice{{Label: "a"}}, Timeout: time.Second},
		lua.Input{Title: "x", Value: "a", Timeout: time.Second},
		lua.Write{Title: "x", Value: "a", Timeout: time.Second},
		lua.Form{Title: "x", Fields: []lua.Field{{Ask: lua.Confirm{Default: true}}}, Timeout: time.Second},
	} {
		p := newPluginTest(t, ask)
		require.Contains(t, p.screen(), " 1s ")
		p.timedOut(p.HandleMsg(countdownMsg{}), nil)
	}
}

func cities(names ...string) []lua.Choice {
	items := make([]lua.Choice, len(names))
	for i, name := range names {
		items[i].Label = name
	}
	return items
}

func TestPluginChoose(t *testing.T) {
	t.Parallel()
	few := lua.Choose{Title: "City", Items: cities("Rome", "Oslo", "Bonn")}
	many := lua.Choose{Title: "City", Items: cities("Rome", "Oslo", "Bonn", "Riga", "Bern", "Kyiv", "Lima", "Quito", "Lagos")}
	many.Items[7].Detail = "in Ecuador"
	later := many
	later.Selected = []int{6}
	for _, tt := range []struct {
		ask  lua.Choose
		keys []string
		want int
	}{
		{few, []string{"enter"}, 0},
		{few, []string{"down", "enter"}, 1},
		{few, []string{"j", "j", "k", "enter"}, 1},
		{few, []string{"up", "enter"}, 2},
		{few, []string{"end", "down", "enter"}, 0},
		{few, []string{"pgdown", "pgdown", "enter"}, 2},
		{few, []string{"pgdown", "pgdown", "home", "enter"}, 0},
		{many, []string{"oslo", "enter"}, 1},
		{many, []string{"ecu", "enter"}, 7},
		{many, []string{"r", "down", "backspace", "enter"}, 0},
		{later, []string{"enter"}, 6},
		{later, []string{"down", "enter"}, 7},
	} {
		p := newPluginTest(t, tt.ask)
		p.screen()
		p.answered(p.press(tt.keys...), []int{tt.want})
	}

	p := newPluginTest(t, many)
	require.Contains(t, p.screen(), "Type to filter")
	require.NotContains(t, newPluginTest(t, few).screen(), "Type to filter")
	p.press("zz")
	require.Contains(t, p.screen(), "No matches.")
	require.Nil(t, p.press("enter"))
	p.open()
	p.dismissed(p.press("esc"))
}

func TestPluginChooseSeveral(t *testing.T) {
	t.Parallel()
	ask := lua.Choose{Title: "Cities", Multiple: true, Selected: []int{1}, Items: cities("Rome", "Oslo", "Bonn", "New York", "Riga", "Bern", "Kyiv", "Lima")}
	p := newPluginTest(t, ask)
	screen := p.screen()
	require.Contains(t, screen, "○ Rome")
	require.Contains(t, screen, "◉ Oslo")
	p.answered(p.press("enter"), []int{1})

	// What is picked stays picked while the filter hides it.
	p = newPluginTest(t, ask)
	p.answered(p.press("space", "newyork", "space", "enter"), []int{0, 1, 3})

	p = newPluginTest(t, ask)
	p.answered(p.press("down", "space", "enter"), []int{})

	p = newPluginTest(t, ask)
	require.Nil(t, p.click("Bonn"))
	require.Nil(t, p.click("Oslo"))
	p.answered(p.press("enter"), []int{2})
}

func TestPluginChooseWithTheMouse(t *testing.T) {
	t.Parallel()
	ask := lua.Choose{Title: "City"}
	for i := range 40 {
		ask.Items = append(ask.Items, lua.Choice{Label: fmt.Sprintf("City %02d", i)})
	}
	p := newPluginTest(t, ask)
	require.Nil(t, p.click("City 03"))
	require.Nil(t, p.click("City 05"))
	p.answered(p.click("City 05"), []int{5})

	p = newPluginTest(t, ask)
	at := paintedTextPoint(t, drawScreen(p, image.Rect(0, 0, 100, 30)), "City 03")
	p.HandleMsg(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: at.X, Y: at.Y}, DeltaY: 10})
	screen := p.screen()
	require.NotContains(t, screen, "City 09")
	require.Contains(t, screen, "City 10")
	p.HandleMsg(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: at.X, Y: at.Y}, DeltaY: 1000})
	require.Contains(t, p.screen(), "City 39")
	p.answered(p.press("enter"), []int{0})
}

// Long lists must not be drawn, measured or searched as a whole every time.
func TestPluginChooseFromThousands(t *testing.T) {
	t.Parallel()
	ask := lua.Choose{Title: "Commit", Selected: []int{15_000}}
	for i := range 20_000 {
		ask.Items = append(ask.Items, lua.Choice{Label: fmt.Sprintf("commit %05d", i), Detail: strings.Repeat("a long story ", 9)})
	}
	p := newPluginTest(t, ask)
	screen := p.screen()
	require.Contains(t, screen, "commit 15000")
	p.press("pgdown", "down", "up")
	p.screen()
	p.press("commit 19999")
	require.Contains(t, p.screen(), "commit 19999")
	drawn := 0
	for _, item := range p.PluginDialog.(*PluginPrompt).fields[0].promptWidget.(*chooseWidget).all {
		if item.(*promptItem).cache.ok {
			drawn++
		}
	}
	require.Less(t, drawn, 200)
	p.answered(p.press("enter"), []int{19_999})
}

func TestPluginInput(t *testing.T) {
	t.Parallel()
	p := newPluginTest(t, lua.Input{Title: "Name", Detail: "Yours", Value: "An", Placeholder: "Who?"})
	require.Contains(t, p.screen(), "> An")
	p.press("n", "a", "up", "down")
	p.HandleMsg(tea.PasteMsg{Content: " Bell"})
	p.answered(p.press("enter"), "Anna Bell")

	p = newPluginTest(t, lua.Input{Title: "Name", Placeholder: "Who?"})
	require.Contains(t, p.screen(), "> Who?")
	p.answered(p.press("enter"), "")

	p = newPluginTest(t, lua.Input{Title: "Password", Password: true})
	p.press("s3cret")
	screen := p.screen()
	require.Contains(t, screen, "> ••••••")
	require.NotContains(t, screen, "s3cret")
	p.answered(p.press("enter"), "s3cret")
}

func TestPluginInputValidation(t *testing.T) {
	t.Parallel()
	calls := make(chan string, 10)
	ask := lua.Input{Title: "Version", Validate: func(ctx context.Context, text string) string {
		calls <- text
		switch text {
		case "slow":
			<-ctx.Done()
			return "canceled"
		case "v1":
			return ""
		}
		return "Not a version."
	}}
	p := newPluginTest(t, ask)

	// The dialog hands the work to a command, and stays open meanwhile.
	action, ok := p.press("x1", "enter").(ActionCmd)
	require.True(t, ok)
	require.Empty(t, calls)
	require.False(t, p.Asks(), "the plugin has to be able to ask something itself")
	require.Nil(t, p.press("enter"), "one check is enough")
	batch := action.Cmd().(tea.BatchMsg)
	checked := p.messages(batch[0])[0]
	require.NotContains(t, p.screen(), "Checking")
	p.HandleMsg(p.messages(batch[1])[0])
	require.Contains(t, p.screen(), "Checking…")
	p.HandleMsg(checked)
	screen := p.screen()
	require.Contains(t, screen, "> x1")
	require.Contains(t, screen, "Not a version.")
	require.NotContains(t, screen, "Checking")
	require.True(t, p.Asks())
	p.open()

	// Moving the cursor does not make the text better, typing may.
	p.press("left", "right")
	require.Contains(t, p.screen(), "Not a version.")
	p.press("backspace")
	require.NotContains(t, p.screen(), "Not a version.")

	// Typing stops a check, whose result no longer counts.
	p.press("backspace", "slow")
	action = p.press("enter").(ActionCmd)
	batch = action.Cmd().(tea.BatchMsg)
	late := make(chan tea.Msg)
	go func() { late <- batch[0]() }()
	p.press("er")
	require.True(t, p.Asks())
	require.Nil(t, p.HandleMsg((<-late).(PluginDialogMsg).Msg))
	require.Contains(t, p.screen(), "> slower")
	p.open()

	for range "slower" {
		p.press("backspace")
	}
	p.press("v1")
	batch = p.press("enter").(ActionCmd).Cmd().(tea.BatchMsg)
	p.answered(p.HandleMsg(p.messages(batch[0])[0]), "v1")

	// Closing the dialog stops the check too.
	p = newPluginTest(t, ask)
	p.press("slow")
	batch = p.press("enter").(ActionCmd).Cmd().(tea.BatchMsg)
	go func() { late <- batch[0]() }()
	p.dismissed(p.press("esc"))
	p.closed()
	<-late
}

func TestPluginWrite(t *testing.T) {
	t.Parallel()
	p := newPluginTest(t, lua.Write{Title: "Notes", Value: "one", Placeholder: "Go on"})
	require.Contains(t, p.screen(), "┃ one")
	p.press("ctrl+j", "two")
	require.Contains(t, p.screen(), "┃ two")
	require.Equal(t, ActionEditPluginText{ID: p.ID(), Text: "one\ntwo", Line: 2, Column: 4}, p.press("ctrl+o"))
	p.HandleMsg(PluginTextMsg("three\nfour"))
	p.answered(p.press("!", "enter"), "three\nfour!")

	// A long text shows the end, where the cursor is, and takes more.
	long := strings.Repeat("line\n", 300) + "the end"
	p = newPluginTest(t, lua.Write{Title: "Notes", Value: long})
	require.Contains(t, p.screen(), "the end")
	for range 20 {
		p.press("ctrl+j")
	}
	p.answered(p.press("enter"), long+strings.Repeat("\n", 20))
}

func TestPluginWriteWithTheMouse(t *testing.T) {
	t.Parallel()
	p := newPluginTest(t, lua.Write{Title: "Notes", Value: "one two three"})
	p.click("two")
	p.press("and ")
	at := paintedTextPoint(t, drawScreen(p, image.Rect(0, 0, 100, 30)), "three")
	p.HandleMsg(tea.MouseClickMsg{X: at.X, Y: at.Y, Button: tea.MouseLeft})
	p.HandleMsg(tea.MouseMotionMsg{X: at.X + 5, Y: at.Y, Button: tea.MouseLeft})
	p.HandleMsg(tea.MouseReleaseMsg{X: at.X + 5, Y: at.Y})
	p.answered(p.press("four", "enter"), "one and two four")
}

func pluginForm() lua.Form {
	return lua.Form{
		Title:  "Release",
		Detail: "This starts the pipeline.",
		Fields: []lua.Field{
			{Label: "Environment", Ask: lua.Choose{Items: cities("staging", "production"), Selected: []int{1}}},
			{Label: "Version", Required: true, Ask: lua.Input{Placeholder: "v1.2.0"}},
			{Label: "Parts", Ask: lua.Choose{Items: cities("api", "web", "docs"), Multiple: true}},
			{Label: "Notes", Ask: lua.Write{Detail: "Markdown is fine."}},
			{Label: "Tell the team", Ask: lua.Confirm{}},
		},
	}
}

func TestPluginForm(t *testing.T) {
	t.Parallel()
	p := newPluginTest(t, pluginForm())
	p.press("up", "enter") // staging
	p.press("v3", "enter")
	p.press("down", "space", "enter")
	p.press("one", "ctrl+j", "two", "enter")
	p.press("y")
	p.open()
	p.answered(p.press("enter"), []any{[]int{0}, "v3", []int{1}, "one\ntwo", true})

	// Tab goes around, and ctrl+enter submits from anywhere.
	p = newPluginTest(t, pluginForm())
	p.press("shift+tab", "left", "tab", "tab", "v4")
	p.answered(p.press("ctrl+enter"), []any{[]int{1}, "v4", []int{}, "", true})

	// The arrows go through everything there is on the page.
	p = newPluginTest(t, pluginForm())
	p.press("up", "down", "down", "v", "down", "space", "down", "down", "space", "down")
	p.press("a", "ctrl+j", "b", "down", "y", "up", "up", "c", "up", "up", "up", "up", "5")
	p.answered(p.press("ctrl+enter"), []any{[]int{1}, "v5", []int{0, 2}, "ac\nb", true})

	p = newPluginTest(t, pluginForm())
	p.dismissed(p.press("tab", "x", "esc"))
}

func TestPluginFormProblems(t *testing.T) {
	t.Parallel()
	form := pluginForm()
	form.Fields[2].Required = true
	form.Fields[3].Ask = lua.Write{Validate: func(_ context.Context, text string) string {
		if text == "" {
			return "Say something."
		}
		return ""
	}}
	p := newPluginTest(t, form)
	require.Nil(t, p.press("ctrl+enter"))
	require.Contains(t, p.screen(), "This can't be empty.")
	p.press("v1") // goes into the field with the problem
	require.NotContains(t, p.screen(), "This can't be empty.")
	require.Nil(t, p.press("ctrl+enter"))
	require.Contains(t, p.screen(), "Pick at least one.")
	p.press("space")

	submit := func() Action {
		t.Helper()
		batch := p.press("ctrl+enter").(ActionCmd).Cmd().(tea.BatchMsg)
		return p.HandleMsg(p.messages(batch[0])[0])
	}
	require.Nil(t, submit())
	require.Contains(t, p.screen(), "Say something.")
	p.press("hi")
	p.answered(submit(), []any{[]int{1}, "v1", []int{0}, "hi", false})
}

func TestPluginFormWithTheMouse(t *testing.T) {
	t.Parallel()
	p := newPluginTest(t, pluginForm())
	p.click("Version")
	p.press("v5")
	p.click("web")
	p.click("api")
	p.click("web")
	p.click("staging")
	require.Nil(t, p.click("  Yes  "), "a button in a form does not submit it")
	p.answered(p.press("enter"), []any{[]int{0}, "v5", []int{0}, "", true})
}

// A form that does not fit scrolls to the field the user is in, and to
// wherever they turn the wheel.
func TestPluginFormScrolls(t *testing.T) {
	t.Parallel()
	form := lua.Form{Title: "Many", Detail: "Quite a lot."}
	for i := range 20 {
		form.Fields = append(form.Fields, lua.Field{Label: fmt.Sprintf("Field %02d", i), Ask: lua.Input{}})
	}
	p := newPluginTest(t, form)
	draw := func() string { return strings.Join(drawFits(t, p, 80, 24), "\n") }
	require.Contains(t, draw(), "Quite a lot.")
	for i := range 20 {
		screen := draw()
		require.Contains(t, screen, fmt.Sprintf("Field %02d", i))
		require.NotNil(t, p.Draw(uv.NewScreenBuffer(80, 24), image.Rect(0, 0, 80, 24)), "the cursor must be in sight")
		p.press(fmt.Sprintf("value %d", i), "tab")
	}
	require.Contains(t, draw(), "Quite a lot.", "back at the first field")

	p.HandleMsg(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: 40, Y: 12}, DeltaY: 1000})
	screen := draw()
	require.Contains(t, screen, "Field 19")
	require.NotContains(t, screen, "Field 00")
	p.press("!")
	require.Contains(t, draw(), "value 0!")

	p.press("pgdown")
	require.NotContains(t, draw(), "value 0!")
	action := p.press("ctrl+enter")
	values := p.answers[0].([]any)
	require.Equal(t, ActionClosePluginDialog{ID: p.ID()}, action)
	require.Equal(t, "value 0!", values[0])
	require.Equal(t, "value 19", values[19])
}

// However small the screen and strange the texts, a dialog keeps its frame.
func TestPluginDialogsFit(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("Ein sehr langer Satz 日本語 ", 40)
	wide := strings.Repeat("日本語", 60)
	form := pluginForm()
	form.Title, form.Detail = long, wide
	form.Fields = append(form.Fields, lua.Field{Label: wide, Required: true, Ask: lua.Input{Detail: long, Placeholder: wide, Value: wide}})
	for name, request := range map[string]any{
		"confirm":       lua.Confirm{Question: "Go?"},
		"empty confirm": lua.Confirm{},
		"long confirm":  lua.Confirm{Question: long, Detail: strings.Repeat(long+"\n", 20), Yes: wide, No: long, Danger: true, Timeout: time.Hour},
		"choose":        lua.Choose{Title: "City", Items: cities("Rome", "Oslo")},
		"long choose": lua.Choose{
			Title: wide, Detail: long, Placeholder: wide, Multiple: true, Timeout: time.Hour,
			Items: append(cities(long, wide, "", "a", "b", "c", "d", "e"), lua.Choice{Label: wide, Detail: long}, lua.Choice{Detail: wide}),
		},
		"input":      lua.Input{Title: "Name"},
		"long input": lua.Input{Title: long, Detail: wide, Placeholder: wide, Value: ""},
		"wide input": lua.Input{Title: wide, Value: wide, Password: true},
		"write":      lua.Write{Title: "Notes", Placeholder: "Go on"},
		"long write": lua.Write{Title: long, Detail: strings.Repeat(wide+"\n", 20), Value: strings.Repeat(long+"\n"+wide, 5), Placeholder: wide},
		"form":       form,
		"pager":      lua.Pager{Title: long, Content: pagerContent(t, "([["+long+"]]):rep(9)")},
		"nodes":      lua.Pager{Title: "x", Content: pagerContent(t, `{ crush.ui.box("in"), "out" }`)},
		"nothing":    lua.Pager{Title: "", Content: pagerContent(t, `nil`)},
		"spin":       lua.Spin{Title: long},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newPluginTest(t, request)
			for _, size := range []image.Point{{140, 42}, {80, 24}, {60, 15}, {40, 10}, {30, 8}, {20, 6}, {12, 5}} {
				for range 3 {
					drawFits(t, p, size.X, size.Y)
					p.press("down", "tab")
				}
			}
		})
	}
}

func TestPluginDetailScrolls(t *testing.T) {
	t.Parallel()
	ask := lua.Confirm{Question: "Run this?"}
	for i := range 100 {
		ask.Detail += fmt.Sprintf("line %02d\n", i)
	}
	p := newPluginTest(t, ask)
	screen := p.screen()
	require.Contains(t, screen, "line 00")
	require.NotContains(t, screen, "line 99")
	require.Contains(t, screen, "  Yes  ", "the buttons stay in sight")
	p.press("down", "down")
	require.NotContains(t, p.screen(), "line 01")
	for range 10 {
		p.press("pgdown")
		p.screen()
	}
	require.Contains(t, p.screen(), "line 99")
	p.HandleMsg(common.CoalescedWheelMsg{DeltaY: -1000})
	require.Contains(t, p.screen(), "line 00")
	p.answered(p.press("n"), false)
}

// pagerContent returns what a plugin shows with crush.ui.pager("x", source).
func pagerContent(t *testing.T, source string) *lua.View {
	t.Helper()
	views := make(chan *lua.View, 1)
	luatest.Load(t, `crush.on("start", function() crush.ui.pager("x", `+source+`) end)`, &luatest.Fake{Answer: func(request any) (any, error) {
		views <- request.(lua.Pager).Content
		return nil, nil
	}})
	return <-views
}

func TestPluginPager(t *testing.T) {
	t.Parallel()
	var lines strings.Builder
	for i := range 100 {
		fmt.Fprintf(&lines, "line %d.\n", i+1)
	}
	p := newPluginTest(t, lua.Pager{Title: "Log", Content: pagerContent(t, "[["+lines.String()+"]]")})
	require.False(t, p.Asks())
	screen := p.screen()
	require.Contains(t, screen, "line 1.")
	require.NotContains(t, screen, "line 40.")
	p.press("down")
	require.NotContains(t, p.screen(), "line 1.")
	p.press("end")
	require.Contains(t, p.screen(), "line 100.")
	p.press("home")
	p.HandleMsg(common.CoalescedWheelMsg{DeltaY: 3})
	screen = p.screen()
	require.NotContains(t, screen, "line 3.")
	require.Contains(t, screen, "line 4.")
	require.Nil(t, p.click("line 4."))
	p.answered(p.press("q"), nil)

	// A click beside it closes it, as with Crush's own previews.
	p = newPluginTest(t, lua.Pager{Title: "Log", Content: pagerContent(t, `"short"`)})
	p.screen()
	p.answered(p.HandleMsg(tea.MouseClickMsg{X: 1, Y: 1, Button: tea.MouseLeft}), nil)
}

// A text is cleaned and kept to a size the UI can handle, also if it comes
// from a function.
func TestPluginPagerText(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]string{
		`"\27[31mred\27[0m\r\n\talert\7"`:                      "red\n    alert",
		`function() return "\27]0;title\7red\27[2J alert" end`: "red alert",
	} {
		p := newPluginTest(t, lua.Pager{Title: "x", Content: pagerContent(t, source)})
		require.Eventually(t, func() bool {
			return strings.Contains(p.screen(), "alert")
		}, 30*time.Second, time.Millisecond, source)
		require.Equal(t, want, p.PluginDialog.(*PluginPager).viewport.GetContent(), source)
	}
	p := newPluginTest(t, lua.Pager{Title: "x", Content: pagerContent(t, `("x"):rep(1e7)`)})
	p.screen()
	require.Less(t, len(p.PluginDialog.(*PluginPager).viewport.GetContent()), 2<<20)
}

func TestPluginSpinner(t *testing.T) {
	t.Parallel()
	p := newPluginTest(t, lua.Spin{Title: "Building"})
	require.False(t, p.Asks())
	first := p.screen()
	require.Contains(t, first, "Building")
	for range 30 {
		require.NotNil(t, p.HandleMsg(spinnerFrameMsg{}))
	}
	require.NotEqual(t, first, p.screen())
	require.Nil(t, p.press("enter", "q", "x"))
	p.open()
	p.dismissed(p.press("esc"))
}

// How a plugin wants to see that the model works is not for this one. Not
// parallel: the look is the same for all animations.
func TestPluginSpinnerIgnoresTheWorkingLook(t *testing.T) {
	t.Cleanup(func() { anim.SetLook(nil) })
	anim.SetLook(&anim.Look{Text: func() string { return "Pondering" }})
	require.NotContains(t, newPluginTest(t, lua.Spin{Title: "Building"}).screen(), "Pondering")
}

// The plugin hears of it however its dialog closes.
func TestClosedPluginDialogAnswers(t *testing.T) {
	t.Parallel()
	o := NewOverlay()
	first, second := newPluginTest(t, lua.Input{Title: "a"}), newPluginTest(t, lua.Input{Title: "b"})
	o.OpenPluginDialog(first)
	o.OpenPluginDialog(second)
	o.CloseFrontDialog()
	require.Equal(t, []error{lua.ErrDismissed}, second.errs)
	first.open()
	o.CloseDialog(first.ID())
	require.Equal(t, []error{lua.ErrDismissed}, first.errs)
}

// clocked returns an overlay whose time only passes when the test says so.
func clocked() (o *Overlay, pass func(time.Duration)) {
	now := time.Now()
	o = NewOverlay()
	o.SetClock(func() time.Time { return now })
	return o, func(d time.Duration) { now = now.Add(d) }
}

// A key that was meant for something else must not answer a plugin, but the
// next question of a plugin that just got an answer is no surprise.
func TestPluginDialogsHaveAGracePeriod(t *testing.T) {
	t.Parallel()
	o, pass := clocked()
	deploy := newPluginTest(t, lua.Confirm{Plugin: "deploy", Question: "a"})
	o.OpenPluginDialog(deploy)
	o.Update(keyMsg('y'))
	deploy.open()
	pass(time.Second)
	o.Update(keyMsg('y'))
	require.Equal(t, []any{true}, deploy.answers)
	o.CloseDialog(deploy.ID())

	next := newPluginTest(t, lua.Confirm{Plugin: "deploy", Question: "b"})
	o.OpenPluginDialog(next)
	o.Update(keyMsg('n'))
	require.Equal(t, []any{false}, next.answers)
	o.CloseDialog(next.ID())

	other := newPluginTest(t, lua.Confirm{Plugin: "other", Question: "c"})
	o.OpenPluginDialog(other)
	o.Update(keyMsg('y'))
	other.open()

	// The same goes for a question that shows again after something else
	// was in front of it.
	pass(time.Second)
	o.OpenDialog(&stubDialog{id: "permission"})
	o.CloseDialog("permission")
	o.Update(keyMsg('y'))
	other.open()
	pass(time.Second)
	o.Update(keyMsg('y'))
	require.Equal(t, []any{true}, other.answers)
}

// What comes to the front gets no key that was meant for what closed, unless
// the user expects it.
func TestWhatADialogUncovers(t *testing.T) {
	t.Parallel()
	question := func(plugin string) func(t *testing.T) Dialog {
		return func(t *testing.T) Dialog {
			return newPluginTest(t, lua.Confirm{Plugin: plugin, Question: "?"}).PluginDialog
		}
	}
	program := func(t *testing.T) Dialog { return newTestProgram(t, "") } // of a plugin called test
	crush := func(*testing.T) Dialog { return &stubDialog{id: PermissionsID} }
	other := func(*testing.T) Dialog { return &stubDialog{id: "models"} }
	for name, tt := range map[string]struct {
		beneath, closed func(t *testing.T) Dialog
		grace           bool
	}{
		"a prompt beneath a question":                  {crush, question("test"), true},
		"a prompt beneath a program":                   {crush, program, true},
		"a question beneath one of another plugin":     {question("test"), question("other"), true},
		"a program beneath a question of another":      {program, question("other"), true},
		"a question beneath a program":                 {question("test"), program, true},
		"a question beneath a dialog of Crush":         {question("test"), other, true},
		"a question beneath another of the plugin":     {question("test"), question("test"), false},
		"a program beneath a question it asked":        {program, question("test"), false},
		"a program beneath another of the plugin":      {program, program, false},
		"a program beneath a dialog of Crush":          {program, other, false},
		"a dialog of Crush beneath another of Crush's": {crush, other, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o, pass := clocked()
			o.OpenDialog(tt.beneath(t))
			o.OpenDialog(tt.closed(t))
			o.CloseFrontDialog()
			pass(50 * time.Millisecond)
			require.Equal(t, tt.grace, o.grace.absorb(o.clock()))
			pass(time.Second)
			require.False(t, o.grace.absorb(o.clock()))
		})
	}
}

// Something that a plugin opens can't take the place of what needs an answer,
// nor the rest of its grace period.
func TestPluginsOpenBeneathWhatNeedsAnAnswer(t *testing.T) {
	t.Parallel()
	o, pass := clocked()
	prompt := &stubDialog{id: PermissionsID}
	o.OpenDialogWithGrace(prompt)
	program := newTestProgram(t, "")
	o.OpenPluginProgram(program, true)
	require.Equal(t, []Dialog{program, prompt}, o.dialogs)
	o.Update(keyMsg('y'))
	require.Empty(t, prompt.received)
	pass(time.Second)
	o.Update(keyMsg('y'))
	require.Len(t, prompt.received, 1)

	// A plugin that asks again and again must not keep the user from quitting.
	o, _ = clocked()
	quit := &stubDialog{id: QuitID}
	o.OpenDialog(quit)
	question := newPluginTest(t, lua.Confirm{Plugin: "test", Question: "?"})
	o.OpenPluginDialog(question.PluginDialog)
	o.OpenPluginProgram(program, false)
	require.Equal(t, []Dialog{question.PluginDialog, program, quit}, o.dialogs)
	o.Update(keyMsg('y'))
	require.Len(t, quit.received, 1)
}

func TestPluginSpinnerOpensBeneath(t *testing.T) {
	t.Parallel()
	o := NewOverlay()
	palette := &stubDialog{id: "commands"}
	o.OpenDialog(palette)
	outer, inner := newPluginTest(t, lua.Spin{Title: "outer"}), newPluginTest(t, lua.Spin{Title: "inner"})
	o.OpenPluginDialog(outer.PluginDialog)
	o.OpenPluginDialog(inner.PluginDialog)
	require.Equal(t, []Dialog{outer.PluginDialog, inner.PluginDialog, palette}, o.dialogs)
	require.Nil(t, o.PluginQuestion())

	o = NewOverlay()
	o.OpenPluginDialog(outer.PluginDialog)
	o.OpenPluginDialog(inner.PluginDialog)
	require.Equal(t, inner.ID(), o.DialogLast().ID())
}

// Crush's own dialogs wait for messages, such as the end of a sign-in, and
// must get them although a plugin's dialog came up in front of them.
func TestPluginDialogLeavesMessagesToTheOneBeneath(t *testing.T) {
	t.Parallel()
	o, pass := clocked()
	signIn := &stubDialog{id: "oauth"}
	o.OpenDialog(signIn)
	question := newPluginTest(t, lua.Input{Title: "a"})
	o.OpenPluginDialog(question.PluginDialog)
	pass(time.Second)

	o.Update(ActionCompleteOAuth{})
	require.Equal(t, []tea.Msg{ActionCompleteOAuth{}}, signIn.received)
	o.Update(keyMsg('x'))
	o.Update(tea.PasteMsg{Content: "y"})
	o.Update(tea.MouseClickMsg{})
	o.Update(common.CoalescedWheelMsg{})
	require.Len(t, signIn.received, 1)
	question.answered(question.press("enter"), "xy")

	o.CloseDialog("oauth")
	require.Nil(t, o.Update(ActionCompleteOAuth{}))
}

// Nobody can object to a countdown they don't see.
func TestCoveredCountdownStandsStill(t *testing.T) {
	t.Parallel()
	o := NewOverlay()
	p := newPluginTest(t, lua.Confirm{Question: "Go?", Default: true, Timeout: time.Second})
	o.OpenPluginDialog(p.PluginDialog)
	o.OpenDialog(&stubDialog{id: "permission"})
	for range 3 {
		require.NotNil(t, o.UpdatePlugin(PluginDialogMsg{ID: p.ID(), Msg: countdownMsg{}}))
	}
	p.open()
	o.CloseDialog("permission")
	p.timedOut(o.UpdatePlugin(PluginDialogMsg{ID: p.ID(), Msg: countdownMsg{}}), true)

	require.Nil(t, o.UpdatePlugin(PluginDialogMsg{ID: "gone", Msg: countdownMsg{}}))
}

func TestPluginDialogsFollowTheTheme(t *testing.T) {
	t.Parallel()
	for _, request := range []any{
		lua.Confirm{Question: "Go?"},
		lua.Choose{Title: "City", Items: cities("Rome", "Oslo")},
		lua.Input{Title: "Name", Value: "x"},
		lua.Write{Title: "Notes", Value: "x"},
	} {
		com := newPickerTestCommon()
		d, _ := NewPluginDialog(t.Context(), com, request, func(any, error) {})
		before := drawScreen(d, image.Rect(0, 0, 80, 24))
		*com.Styles = common.LoadThemeStyles("gruvbox-dark")
		after := drawScreen(d, image.Rect(0, 0, 80, 24))
		require.Equal(t, ansi.Strip(before.Render()), ansi.Strip(after.Render()))
		fresh, _ := NewPluginDialog(t.Context(), com, request, func(any, error) {})
		want := drawScreen(fresh, image.Rect(0, 0, 80, 24))
		require.Equal(t, want.Render(), after.Render(), "%T", request)
	}
}
