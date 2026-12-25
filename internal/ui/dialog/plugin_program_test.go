package dialog

import (
	"image"
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/charmbracelet/crush/internal/ui/common"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// newTestProgram opens a program with the given fields. Unless they say
// otherwise, it shows its size and then what it got, the latest first.
func newTestProgram(t *testing.T, fields string) *PluginProgram {
	t.Helper()
	opened := make(chan *lua.Program, 1)
	fake := &luatest.Fake{Answer: func(request any) (any, error) {
		if program, ok := request.(*lua.Program); ok {
			opened <- program
			<-program.Done()
		}
		return nil, nil
	}}
	luatest.Load(t, `
		local program = { log = {} }
		function program:update(msg)
			local words, names = {}, {}
			for name in pairs(msg) do if name ~= "type" then names[#names + 1] = name end end
			table.sort(names)
			for _, name in ipairs(names) do words[#words + 1] = name .. "=" .. tostring(msg[name]) end
			table.insert(self.log, 1, msg.type .. " " .. table.concat(words, " "))
		end
		function program:view(w, h) return { w .. "x" .. h, unpack(self.log) } end
		for name, value in pairs { `+fields+` } do program[name] = value end
		crush.on("start", function() crush.ui.run(program) end)`, fake)
	return NewPluginProgram(newPickerTestCommon(), <-opened, func() int { return 30 })
}

// programScreen draws a program until want is on the screen and returns the lines
// without blanks at their ends.
func programScreen(t *testing.T, p *PluginProgram, w, h int, want string) []string {
	t.Helper()
	var lines []string
	draw := func() bool {
		scr := uv.NewScreenBuffer(w, h)
		require.Nil(t, p.Draw(scr, scr.Bounds()))
		lines = strings.Split(ansi.Strip(scr.Render()), "\n")
		for i := range lines {
			lines[i] = strings.TrimRight(lines[i], " \r")
		}
		return strings.Contains(strings.Join(lines, "\n"), want)
	}
	for deadline := time.Now().Add(30 * time.Second); !draw(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no %q on the screen:\n%s", want, strings.Join(lines, "\n"))
		}
	}
	return lines
}

func TestPluginProgramPlaces(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		fields string
		want   []string
	}{
		"as tall as what it shows": {
			`title = "Hi", width = 12, help = { { "x", "do" } }`,
			[]string{
				"", "", "",
				"       ╭──────────────╮",
				"       │ Hi ╱╱╱╱╱╱╱╱╱ │",
				"       │ 12x8         │",
				"       │ second       │",
				"       │ esc exit …   │",
				"       ╰──────────────╯",
				"", "", "",
			},
		},
		"with a size": {
			`width = 100, height = "50%"`,
			[]string{
				"", "", "",
				"╭────────────────────────────╮",
				"│ 26x4                       │",
				"│ second                     │",
				"│                            │",
				"│                            │",
				"│ esc exit                   │",
				"╰────────────────────────────╯",
				"", "",
			},
		},
		"in a corner": {
			`width = 8, height = 2, anchor = "bottom_right", escape = true`,
			[]string{
				"", "", "", "", "", "", "", "",
				"                  ╭──────────╮",
				"                  │ 8x2      │",
				"                  │ second   │",
				"                  ╰──────────╯",
			},
		},
		"without a frame": {
			`width = 14, height = 2, anchor = "top_left", border = false`,
			[]string{"14x2", "second", " esc exit", "", "", "", "", "", "", "", "", ""},
		},
		"over everything": {
			`where = "full", title = "Full", width = 3, height = 3`,
			[]string{
				"╭────────────────────────────╮",
				"│ Full ╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱ │",
				"│ 26x8                       │",
				"│ second                     │",
				"│                            │",
				"│                            │",
				"│                            │",
				"│                            │",
				"│                            │",
				"│                            │",
				"│ esc exit                   │",
				"╰────────────────────────────╯",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newTestProgram(t, `view = function(self, w, h) return { w .. "x" .. h, "second" } end, `+test.fields)
			require.Equal(t, test.want, programScreen(t, p, 30, 12, "second"))
		})
	}
}

// Whatever is behind the program must not show through, and there is nothing
// to see before the program has drawn.
func TestPluginProgramCoversWhatIsBehind(t *testing.T) {
	t.Parallel()
	p := newTestProgram(t, `where = "full", border = false, escape = true, view = function() return "here" end`)
	scr := uv.NewScreenBuffer(10, 4)
	behind := strings.TrimSuffix(strings.Repeat("##########\n", 4), "\n")
	uv.NewStyledString(behind).Draw(scr, scr.Bounds())
	p.Draw(scr, scr.Bounds())
	require.Contains(t, scr.Render(), "####")
	programScreen(t, p, 10, 4, "here")
	p.Draw(scr, scr.Bounds())
	require.NotContains(t, scr.Render(), "#")
}

// If the first drawing takes long, an empty frame shows who has the keyboard.
func TestPluginProgramThatDoesNotDraw(t *testing.T) {
	t.Parallel()
	p := newTestProgram(t, `title = "Slow", init = function() while true do end end`)
	start := time.Now()
	programScreen(t, p, 80, 20, "Slow ╱")
	require.GreaterOrEqual(t, time.Since(start), programPatience/2)
}

func TestPluginProgramFitsAnyScreen(t *testing.T) {
	t.Parallel()
	for _, fields := range []string{
		`title = "A title", help = { { "enter", "go on" } }`,
		`title = "A title", width = 50, height = 12`,
		`where = "full", border = false, title = "A title"`,
		`where = "editor"`,
	} {
		p := newTestProgram(t, fields)
		programScreen(t, p, 60, 20, "resize")
		for w := range 12 {
			for h := range 12 {
				scr := uv.NewScreenBuffer(w, h)
				p.Draw(scr, scr.Bounds())
				require.True(t, p.content.In(scr.Bounds()), "%s: %v in %dx%d", fields, p.content, w, h)
				p.HandleMsg(tea.MouseClickMsg{X: w / 2, Y: h / 2, Button: tea.MouseLeft})
				p.Height(w)
			}
		}
		programScreen(t, p, 60, 20, "resize")
	}
}

func TestPluginProgramInput(t *testing.T) {
	t.Parallel()
	p := newTestProgram(t, `width = 60, height = 1, releases = true, view = function(self) return self.log[1] end`)
	programScreen(t, p, 80, 9, "resize")
	require.Equal(t, image.Rect(10, 3, 70, 4), p.content)
	for _, test := range []struct {
		msg  tea.Msg
		want string
	}{
		{tea.KeyPressMsg{Code: 'a', Text: "a"}, "key action=press key=a text=a"},
		{tea.KeyPressMsg{Code: 'a', Text: "A", Mod: tea.ModShift, IsRepeat: true}, "key action=repeat key=A shift=true text=A"},
		{tea.KeyReleaseMsg{Code: 'a', Text: "a"}, "key action=release key=a"},
		{tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl | tea.ModAlt}, "key action=press alt=true ctrl=true key=ctrl+alt+a"},
		{tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}, "key action=press key=space text= "},
		{tea.KeyPressMsg{Code: tea.KeyUp}, "key action=press key=up"},
		{tea.PasteMsg{Content: "some text"}, "paste text=some text"},
		{tea.MouseMotionMsg{X: 10, Y: 3}, "mouse action=move x=1 y=1"},
		{tea.MouseClickMsg{X: 69, Y: 3, Button: tea.MouseRight, Mod: tea.ModCtrl}, "mouse action=press button=right ctrl=true x=60 y=1"},
		{tea.MouseMotionMsg{X: 1, Y: 8, Button: tea.MouseRight}, "mouse action=drag button=right x=1 y=1"},
		{tea.MouseReleaseMsg{X: 79, Y: 0, Button: tea.MouseRight}, "mouse action=release button=right x=60 y=1"},
		{common.CoalescedWheelMsg{Mouse: tea.Mouse{X: 11, Y: 3, Button: tea.MouseWheelUp}, DeltaY: -1}, "mouse action=wheel_up x=2 y=1"},
		{common.CoalescedWheelMsg{Mouse: tea.Mouse{X: 11, Y: 3}, DeltaX: 1}, "mouse action=wheel_right x=2 y=1"},
	} {
		require.Nil(t, p.HandleMsg(test.msg))
		programScreen(t, p, 80, 9, test.want+strings.Repeat(" ", 61-len(test.want))+"│")
	}

	// None of these are the program's business.
	p.HandleMsg(tea.MouseClickMsg{X: 9, Y: 3, Button: tea.MouseLeft})
	p.HandleMsg(tea.MouseMotionMsg{X: 70, Y: 3, Button: tea.MouseLeft})
	p.HandleMsg(tea.MouseMotionMsg{X: 11, Y: 2})
	p.HandleMsg(tea.FocusMsg{})
	p.HandleMsg(nil)
	p.SetKeyboard(true)
	p.SetKeyboard(false)
	programScreen(t, p, 80, 9, "focus focused=false ")
	p.SetKeyboard(true)
	programScreen(t, p, 80, 9, "focus focused=true ")
}

// Each step of the wheel is a message of its own, however many arrive at once.
func TestPluginProgramWheel(t *testing.T) {
	t.Parallel()
	p := newTestProgram(t, `height = 6`)
	programScreen(t, p, 80, 12, "resize")
	p.HandleMsg(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: 40, Y: 5}, DeltaY: 3})
	screen := strings.Join(programScreen(t, p, 80, 12, "wheel_down"), "\n")
	for range 100 {
		if strings.Count(screen, "wheel_down") == 3 {
			return
		}
		time.Sleep(time.Millisecond)
		screen = strings.Join(programScreen(t, p, 80, 12, "wheel_down"), "\n")
	}
	t.Fatal(screen)
}

func TestPluginProgramClosing(t *testing.T) {
	t.Parallel()
	escape := tea.KeyPressMsg{Code: tea.KeyEscape}
	over := func(p *PluginProgram) bool {
		select {
		case <-p.Program().Done():
			return true
		default:
			return false
		}
	}

	p := newTestProgram(t, `width = 60, help = { { "x", "do" } }`)
	require.Equal(t, "exit", escLabel(p.ShortHelp()))
	p.HandleMsg(escape)
	require.True(t, over(p))

	p = newTestProgram(t, `width = 60, escape = true`)
	require.Empty(t, p.ShortHelp())
	p.HandleMsg(escape)
	require.False(t, over(p))
	programScreen(t, p, 80, 20, "key=esc")
	p.HandleMsg(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	require.True(t, over(p))

	// A hint of the plugin's own takes the place of the usual one.
	p = newTestProgram(t, `help = { { "esc", "give up" }, { "x", "do" } }`)
	require.Equal(t, "give up", escLabel(p.ShortHelp()))
	require.Len(t, p.ShortHelp(), 2)
	require.True(t, key.Matches(tea.KeyPressMsg{Code: 'x', Text: "x"}, p.ShortHelp()[1]))
}

func TestPluginProgramInPlaceOfTheEditor(t *testing.T) {
	t.Parallel()
	inline := func(p *PluginProgram, h int) string {
		scr := uv.NewScreenBuffer(30, h)
		p.Draw(scr, scr.Bounds())
		return ansi.Strip(scr.Render())
	}
	p := newTestProgram(t, `where = "editor", view = function(self, w, h) return { w .. "x" .. h, "two", "three" } end`)
	require.Equal(t, 5, p.Height(30), "as tall as the editor until there is something to show")
	inline(p, 5)
	require.Eventually(t, func() bool { return p.Height(30) == 4 }, 30*time.Second, time.Millisecond)
	require.Contains(t, inline(p, 4), "30x15")
	node := p.Program().View().Node(30, 15)
	for range 5 {
		p.Height(32)
		inline(p, 4)
		time.Sleep(5 * time.Millisecond)
	}
	require.Same(t, node, p.Program().View().Node(30, 15), "only drawing gives the program a size")
	require.Contains(t, inline(p, 4), "three")
	require.NotContains(t, inline(p, 3), "three", "the last row is blank")

	p = newTestProgram(t, `where = "editor", height = "20%"`)
	require.Equal(t, 7, p.Height(30))
	programScreen(t, p, 30, 7, "30x6")
	// There may be less room than the program wants.
	programScreen(t, p, 30, 4, "30x3")
}
