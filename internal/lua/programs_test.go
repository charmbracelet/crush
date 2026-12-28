package lua_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// programStage is a UI that shows programs. Tests play the user.
type programStage struct {
	luatest.Fake
	opened chan *lua.Program
}

// playPrograms runs a plugin with a stage for programs.
func playPrograms(t testing.TB, source string) (*lua.Manager, *programStage) {
	t.Helper()
	s := &programStage{opened: make(chan *lua.Program, 8)}
	s.Answer = func(request any) (any, error) {
		if program, ok := request.(*lua.Program); ok {
			program.SetVisible(true)
			s.opened <- program
			<-program.Done()
		}
		return nil, nil
	}
	return luatest.Load(t, source, &s.Fake), s
}

// next returns the program that opens next and draws it in 20 by 10 cells.
func (s *programStage) next(t testing.TB) *lua.Program {
	t.Helper()
	select {
	case program := <-s.opened:
		program.Send(lua.Event{"type": "resize", "width": 20, "height": 10})
		program.View().Node(20, 10)
		return program
	case <-time.After(30 * time.Second):
		t.Fatal("no program opened")
		return nil
	}
}

func pressKeys(program *lua.Program, keys ...string) {
	for _, key := range keys {
		msg := lua.Event{"type": "key", "key": key, "action": "press"}
		if len([]rune(key)) == 1 {
			msg["text"] = key
		}
		program.Send(msg)
	}
}

// programShows waits until the program shows the given text.
func programShows(t testing.TB, program *lua.Program, want string) {
	t.Helper()
	require.EventuallyWithT(t, func(c *collect) {
		assert.Equal(c, want, programText(program.View().Node(20, 10)))
	}, 30*time.Second, time.Millisecond)
}

// programText is the text of a node and all in it, one line for each column.
func programText(n *lua.Node) string {
	if n == nil {
		return ""
	}
	var parts []string
	for _, child := range n.Children {
		parts = append(parts, programText(child))
	}
	separator := ""
	if n.Kind == "col" {
		separator = "\n"
	}
	return n.Text + strings.Join(parts, separator)
}

func requireOver(t testing.TB, program *lua.Program) {
	t.Helper()
	select {
	case <-program.Done():
	case <-time.After(30 * time.Second):
		t.Fatal("the program did not end")
	}
}

func TestProgram(t *testing.T) {
	t.Parallel()
	_, s := playPrograms(t, `
		crush.on("start", function()
			local result, more = crush.ui.run {
				title = "Counter", count = 0,
				init = function(self) self.seen = { "init" } end,
				update = function(self, msg)
					self.seen[#self.seen + 1] = msg.key or msg.type
					if msg.key == "up" then self.count = self.count + 1 end
					if msg.key == "enter" then self:quit(self.count, self.seen) end
				end,
				view = function(self, w, h) return self.count .. " in " .. w .. "x" .. h end,
			}
			crush.notify(result .. ": " .. table.concat(more, " "))
		end)`)
	program := s.next(t)
	require.Equal(t, "Counter", program.Options().Title)
	pressKeys(program, "up", "up")
	programShows(t, program, "2 in 20x10")
	require.True(t, program.Drawn())
	pressKeys(program, "enter", "up")
	s.WaitMessages(t, "2: init resize up up enter")
	requireOver(t, program)
}

func TestUserClosesAProgram(t *testing.T) {
	t.Parallel()
	_, s := playPrograms(t, `
		crush.on("start", function()
			crush.notify("returned " .. tostring(crush.ui.run { view = function() return "x" end }))
		end)`)
	s.next(t).Close()
	s.WaitMessages(t, "returned nil")
}

func TestProgramWithoutAUI(t *testing.T) {
	t.Parallel()
	m := luatest.Load(t, `
		crush.on("go.on", function(ev)
			local program = {
				init = function() ev.ran = true end, update = function() ev.ran = true end,
				view = function() ev.ran = true end,
			}
			ev.result = crush.ui.run(program) == nil
			local open = crush.ui.open(program)
			open:send { type = "hello" }
			open:quit(1)
			ev.waited = open:wait() == nil and open == program
		end)`, &luatest.Fake{NoUI: true})
	require.Equal(t, lua.Event{"result": true, "waited": true}, m.Emit(t.Context(), "go.on", "", lua.Event{}))
}

// The size is the first message even if the plugin sent one before the
// program was on the screen, and only movements that are out of date get
// lost.
func TestProgramMessagesKeepTheirOrder(t *testing.T) {
	t.Parallel()
	sent := filepath.Join(t.TempDir(), "sent")
	_, s := playPrograms(t, `
		crush.on("start", function()
			crush.ui.run {
				seen = {},
				init = function(self) self:send { type = "own" } self.send { type = "own too" } end,
				update = function(self, msg)
					if msg.type == "own" then
						-- Everything else arrives meanwhile.
						crush.notify("busy")
						local file
						repeat file = io.open([[`+sent+`]]) until file
						file:close()
					end
					self.seen[#self.seen + 1] = (msg.key or msg.action or msg.type) .. (msg.x or msg.width or "")
					if msg.key == "q" then crush.notify(table.concat(self.seen, " ")) end
				end,
				view = function() end,
			}
		end)`)
	program := s.next(t)
	s.WaitMessages(t, "busy")
	mouse := func(action string, x int) {
		program.Send(lua.Event{"type": "mouse", "action": action, "x": x})
	}
	for x := range 5 {
		mouse("move", x)
	}
	mouse("press", 5)
	mouse("drag", 6)
	mouse("drag", 7)
	mouse("release", 7)
	mouse("press", 8)
	mouse("drag", 9)
	mouse("wheel_down", 9)
	mouse("wheel_down", 9)
	program.Send(lua.Event{"type": "resize", "width": 30})
	program.Send(lua.Event{"type": "resize", "width": 40})
	pressKeys(program, "a", "a", "q")
	write(t, sent, "")
	s.WaitMessages(t, "busy", "resize20 own own too move4 press5 drag7 release7 press8 drag9 wheel_down9 wheel_down9 resize40 a a q")
}

// A program that has yet to load something can't be drawn or handle a key.
func TestProgramWaitsForInit(t *testing.T) {
	t.Parallel()
	m, stage := playPrograms(t, `
		crush.command("open", function()
			crush.ui.run {
				init = function(self)
					self.keys = nil
					while not loaded do crush.sleep(0.001) end
					self.keys = {}
				end,
				update = function(self, msg) table.insert(self.keys, msg.key or msg.type) end,
				view = function(self) return table.concat(self.keys, " ") end,
			}
		end)
		crush.command("load", function() loaded = true end)
	`)
	m.RunCommand("open", "", nil)
	program := stage.next(t)
	pressKeys(program, "a", "b")
	require.Never(t, func() bool { return program.View().Node(20, 10) != nil || program.Drawn() }, 50*time.Millisecond, time.Millisecond)
	m.RunCommand("load", "", nil)
	require.Eventually(t, func() bool {
		node := program.View().Node(20, 10)
		return node != nil && node.Text == "resize a b"
	}, 30*time.Second, time.Millisecond)
	require.Empty(t, stage.Messages())
}

func TestProgramGoesOnWhileUpdateWaits(t *testing.T) {
	t.Parallel()
	_, s := playPrograms(t, `
		crush.on("start", function()
			crush.ui.run {
				state = "idle",
				update = function(self, msg)
					if msg.key == "l" then
						self.state = "loading"
						while not self.go do crush.sleep(0.001) end
						self.state = "loaded"
					elseif msg.key == "g" then
						self.go = true
					end
				end,
				view = function(self) return self.state end,
			}
		end)`)
	program := s.next(t)
	pressKeys(program, "l")
	programShows(t, program, "loading")
	pressKeys(program, "g")
	programShows(t, program, "loaded")
}

func TestErrorsEndAProgram(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct{ source, want string }{
		"update": {
			`update = function(self, msg)
				if msg.key then local x = msg.key.oops.oops end
			end`,
			`test: the program "Bad" failed: test.lua:5: attempt to index a non-table object(nil) with key 'oops'`,
		},
		"init": {
			`init = function() crush.sleep(0.001) error("no data") end`,
			`test: the program "Bad" failed: test.lua:4: no data`,
		},
		"view": {
			`update = function(self, msg) self.broken = msg.key end, view = function(self) if self.broken then error("no picture") end end`,
			`test: the view of the program "Bad" failed: test.lua:4: no picture`,
		},
		"first drawing": {
			`view = function() return true end`,
			`test: the view of the program "Bad" failed: a view shows strings and what crush.ui returns, not a boolean`,
		},
		"options": {
			`update = function(self, msg) if msg.key then self.width = "wide" end end`,
			`test: the view of the program "Bad" failed: width must be a number of cells or a share of the screen such as "80%"`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, s := playPrograms(t, `
				crush.on("start", function()
					local result = crush.ui.run { title = "Bad", view = function() end,
						`+test.source+` }
					crush.notify("returned " .. tostring(result))
				end)`)
			program := s.next(t)
			pressKeys(program, "x")
			requireOver(t, program)
			require.Eventually(t, func() bool { return len(s.Messages()) == 2 }, 30*time.Second, time.Millisecond)
			require.ElementsMatch(t, []string{test.want, "returned nil"}, s.Messages())
		})
	}
}

// Closing a program stops what it waits for, but the code that quits is not
// cut off.
func TestQuitStopsTheRest(t *testing.T) {
	t.Parallel()
	_, s := playPrograms(t, `
		crush.on("start", function()
			local result = crush.ui.run {
				update = function(self, msg)
					if msg.key == "w" then
						crush.ui.run { view = function() return "waiting" end }
						crush.notify("must not get here")
					elseif msg.key == "q" then
						self:quit("first")
						self:quit("second")
						crush.sleep(0.05)
						crush.notify("finished")
					end
				end,
				view = function() return "x" end,
			}
			crush.notify("got " .. result)
		end)`)
	program := s.next(t)
	pressKeys(program, "w")
	waiting := s.next(t)
	pressKeys(program, "q")
	requireOver(t, waiting)
	require.Eventually(t, func() bool { return len(s.Messages()) == 2 }, 30*time.Second, time.Millisecond)
	require.ElementsMatch(t, []string{"got first", "finished"}, s.Messages())
}

func TestClosingAProgramThatHangs(t *testing.T) {
	t.Parallel()
	_, s := playPrograms(t, `
		crush.on("start", function()
			crush.ui.run {
				update = function(self, msg) if msg.key then crush.notify("hanging") while true do end end end,
				view = function() return "x" end,
			}
			crush.notify("closed")
		end)`)
	program := s.next(t)
	pressKeys(program, "x")
	s.WaitMessages(t, "hanging")
	program.Close()
	s.WaitMessages(t, "hanging", "closed")
}

func TestTicks(t *testing.T) {
	t.Parallel()
	start := time.Now()
	_, s := playPrograms(t, `
		crush.on("start", function()
			crush.ui.run {
				tick = 0.02, ticks = 0,
				update = function(self, msg)
					if msg.type == "tick" then self.ticks = self.ticks + 1 end
					if msg.key == "s" then self.tick = nil end
					if msg.key == "f" then self.tick = 0.000001 end
				end,
				view = function(self) return self.ticks end,
			}
		end)`)
	program := s.next(t)
	ticks := func() (n int) {
		_, err := fmt.Sscan(programText(program.View().Node(20, 10)), &n)
		if err != nil {
			return 0
		}
		return n
	}
	// A busy machine may take longer for ten ticks, but none takes less.
	tenMore := func(than int, since time.Time, every time.Duration) {
		t.Helper()
		require.Eventually(t, func() bool { return ticks() >= than+10 }, 30*time.Second, time.Millisecond)
		require.Greater(t, time.Since(since), 8*every)
	}
	stops := func() {
		t.Helper()
		require.Eventually(t, func() bool {
			before := ticks()
			time.Sleep(100 * time.Millisecond)
			return ticks() == before
		}, 30*time.Second, time.Millisecond)
	}
	tenMore(0, start, 20*time.Millisecond)
	program.SetVisible(false)
	stops()
	program.SetVisible(true)
	pressKeys(program, "s")
	stops()

	before := ticks()
	start = time.Now()
	pressKeys(program, "f")
	tenMore(before, start, time.Second/60) // They come no faster than that.
}

// A program that needs longer for a tick than there is until the next one
// must neither pile up ticks nor run several at once.
func TestTicksOfABusyProgram(t *testing.T) {
	t.Parallel()
	_, s := playPrograms(t, `
		crush.on("start", function()
			crush.ui.run {
				tick = 0.01, running = 0, most = 0, ticks = 0,
				update = function(self, msg)
					if msg.type ~= "tick" then return end
					self.running = self.running + 1
					self.most = math.max(self.most, self.running)
					crush.sleep(0.1)
					self.running = self.running - 1
					self.ticks = self.ticks + 1
					if self.ticks == 3 then crush.notify("at once: " .. self.most) end
				end,
				view = function() end,
			}
		end)`)
	s.next(t)
	s.WaitMessages(t, "at once: 1")
}

func TestOptionsFollowTheModel(t *testing.T) {
	t.Parallel()
	m, s := playPrograms(t, `
		crush.on("start", function()
			program = crush.ui.open {
				title = "One\n\27[31mline\0", where = "editor", width = "80%", height = 5, help = { { "arrows", "move" } },
				view = function() return "same" end,
			}
		end)
		crush.on("change.it", function()
			program.title, program.where, program.width, program.help, program.escape = "Two", "full", nil, nil, true
		end)`)
	program := s.next(t)
	first := program.Options()
	require.Equal(t, "One [31mline", first.Title)
	require.Equal(t, lua.ProgramSize{Share: 0.8}, first.Width)
	require.Equal(t, lua.ProgramSize{Cells: 5}, first.Height)
	require.Equal(t, []lua.ProgramKey{{Key: "arrows", Does: "move"}}, first.Help)
	require.True(t, first.Border)
	require.False(t, first.Escape)
	programShows(t, program, "same")
	redraws := s.Redraws()
	m.Emit(t.Context(), "change.it", "", lua.Event{})
	require.EventuallyWithT(t, func(c *collect) {
		assert.Equal(c, lua.ProgramOptions{
			Title: "Two", Where: lua.ProgramEditor, Anchor: "center", Height: lua.ProgramSize{Cells: 5}, Border: true, Escape: true,
		}, program.Options())
	}, 30*time.Second, time.Millisecond)
	require.Eventually(t, func() bool { return s.Redraws() > redraws }, 30*time.Second, time.Millisecond, "a new title needs a new frame even if the view stayed the same")
}

func TestProgramSize(t *testing.T) {
	t.Parallel()
	require.Equal(t, 60, lua.ProgramSize{}.Of(100, 60))
	require.Equal(t, 40, lua.ProgramSize{}.Of(40, 60))
	require.Equal(t, 70, lua.ProgramSize{Cells: 70}.Of(100, 60))
	require.Equal(t, 80, lua.ProgramSize{Share: 0.8}.Of(100, 60))
	require.Equal(t, 1, lua.ProgramSize{Share: 0.8}.Of(1, 60))
	require.Equal(t, 1, lua.ProgramSize{Cells: 70}.Of(-5, 60))
}

func TestBadPrograms(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]string{
		`crush.ui.run()`:                              `table expected`,
		`crush.ui.run {}`:                             `a program needs a view, a function that returns what to show`,
		`crush.ui.run { view = "text" }`:              `view must be a function, not a string`,
		`crush.ui.run { view = v, update = {} }`:      `update must be a function, not a table`,
		`crush.ui.run { view = v, title = 1 }`:        `title must be a string, not a number`,
		`crush.ui.run { view = v, where = "ful" }`:    `where can't be "ful" (did you mean "full"?); it is one of overlay, editor and full`,
		`crush.ui.run { view = v, anchor = "north" }`: `anchor can't be "north"; it is one of center, top, `,
		`crush.ui.run { view = v, width = "wide" }`:   `width must be a number of cells or a share of the screen such as "80%"`,
		`crush.ui.run { view = v, height = {} }`:      `height must be a number of cells`,
		`crush.ui.run { view = v, help = "x" }`:       `help must be a list such as { { "enter", "open" } }, not a string`,
		`crush.ui.run { view = v, help = { "x" } }`:   `but item 1 is not a key and what it does`,
		`crush.ui.run { view = v, tick = "fast" }`:    `tick must be a number, not a string`,
		`crush.ui.run { view = v, wait = 3 }`:         `every program has a method called wait; give that field another name`,
		`crush.ui.open { view = v }:send()`:           `a message expected`,
	} {
		_, s := playPrograms(t, `
			local function v() end
			crush.on("start", function()
				local ok, err = pcall(function() `+source+` end)
				crush.notify(err)
			end)`)
		require.Eventually(t, func() bool { return len(s.Messages()) == 1 }, 30*time.Second, time.Millisecond, source)
		require.Contains(t, s.Messages()[0], want, source)
	}
}

func TestOddNumbersInOptions(t *testing.T) {
	t.Parallel()
	_, s := playPrograms(t, `
		crush.on("start", function()
			for _, n in ipairs { 0 / 0, 1 / 0, -1 / 0, -5, 0, 1e300, 2.7 } do
				crush.ui.open { width = n, height = n, tick = n, view = function(self) return self.width end }
			end
		end)`)
	for range 7 {
		program := s.next(t)
		options := program.Options()
		require.GreaterOrEqual(t, options.Width.Cells, 1)
		require.LessOrEqual(t, options.Width.Cells, 10_000)
		require.Equal(t, options.Width, options.Height)
		program.Close()
	}
}

func TestProgramsAreRejectedWhereTheyCannotRun(t *testing.T) {
	t.Parallel()
	m := luatest.LoadFiles(t, map[string]string{"test.lua": `crush.ui.run { view = function() end }`}, lua.Options{}, &luatest.Fake{})
	require.ErrorContains(t, m.Plugins()[0].Err, "Crush is still starting")

	_, s := playPrograms(t, `
		crush.on("start", function()
			crush.ui.run { view = function() crush.ui.open { view = function() end } end }
		end)`)
	program := s.next(t)
	require.EventuallyWithT(t, func(c *collect) {
		if messages := s.Messages(); assert.Len(c, messages, 1) {
			assert.Contains(c, messages[0], "a view can't do")
		}
	}, 30*time.Second, time.Millisecond)
	requireOver(t, program)
}

// What crush.ui.open returns is the program itself, so whoever has it can
// change what is on the screen.
func TestOpenProgram(t *testing.T) {
	t.Parallel()
	m, s := playPrograms(t, `
		local seen = false
		crush.on("was.seen", function() seen = true end)
		crush.on("start", function()
			local bar = crush.ui.open {
				done = 0,
				update = function(self, msg) if msg.type == "more" then self.done = self.done + 1 end end,
				view = function(self) return self.done end,
			}
			crush.notify("opened")
			crush.sleep(0.02)
			bar.done = 5
			bar:send { type = "more" }
			crush.sleep(0.02)
			crush.spawn(function() while not seen do crush.sleep(0.001) end bar:quit("over") end)
			crush.notify("waited: " .. bar:wait() .. " " .. bar.wait())
			-- Neither does anything any more.
			bar:quit("again")
			bar:send { type = "more" }
			crush.notify("still " .. bar:wait())
		end)`)
	program := s.next(t)
	programShows(t, program, "6")
	m.Emit(t.Context(), "was.seen", "", lua.Event{})
	s.WaitMessages(t, "opened", "waited: over over", "still over")
}

func TestProgramEndsWithItsCaller(t *testing.T) {
	t.Parallel()
	m, s := playPrograms(t, `
		crush.on("run.it", function() crush.ui.run { view = function() end } end)
		crush.on("open.it", function() crush.ui.open { view = function() end } end)`)
	ctx, cancel := context.WithCancel(t.Context())
	go m.Emit(ctx, "run.it", "", lua.Event{})
	program := s.next(t)
	cancel()
	requireOver(t, program)

	m.Emit(t.Context(), "open.it", "", lua.Event{})
	program = s.next(t)
	m.Reload(t.Context())
	requireOver(t, program)
}

func TestProgramInsideAProgram(t *testing.T) {
	t.Parallel()
	_, s := playPrograms(t, `
		crush.on("start", function()
			crush.ui.run {
				update = function(self, msg)
					if msg.key == "enter" then
						self.answer = crush.ui.run {
							update = function(self, msg) if msg.key then self:quit(msg.key) end end,
							view = function() return "inner" end,
						}
					end
				end,
				view = function(self) return "outer " .. (self.answer or "") end,
			}
		end)`)
	outer := s.next(t)
	pressKeys(outer, "enter")
	inner := s.next(t)
	programShows(t, inner, "inner")
	pressKeys(inner, "y")
	requireOver(t, inner)
	programShows(t, outer, "outer y")

	// Closing the outer one takes the inner one with it.
	pressKeys(outer, "enter")
	inner = s.next(t)
	outer.Close()
	requireOver(t, inner)
}

func TestProgramRunsAgain(t *testing.T) {
	t.Parallel()
	_, s := playPrograms(t, `
		-- Methods and options may come from a metatable.
		local Game = { title = "Game" }
		Game.__index = Game
		function Game:update(msg)
			if msg.key == "enter" then self:quit(self.score) end
			if msg.key == "u" then self.score = self.score + 1 end
		end
		function Game:view() return "score " .. self.score end

		crush.on("start", function()
			local game = setmetatable({ score = 0 }, Game)
			crush.notify("first " .. crush.ui.run(game))
			crush.ui.open(game)
			local ok, err = pcall(crush.ui.run, game)
			crush.notify(err)
			crush.notify("second " .. game:wait())
		end)`)
	program := s.next(t)
	require.Equal(t, "Game", program.Options().Title)
	pressKeys(program, "u", "enter")
	program = s.next(t)
	programShows(t, program, "score 1")
	pressKeys(program, "u", "enter")
	require.Eventually(t, func() bool { return len(s.Messages()) == 3 }, 30*time.Second, time.Millisecond)
	require.Equal(t, "first 1", s.Messages()[0])
	require.Contains(t, s.Messages()[1], "the program is already open")
	require.Equal(t, "second 2", s.Messages()[2])
}

// BenchmarkProgramLatency measures the time from a key to the request for a
// frame that shows what it did.
func BenchmarkProgramLatency(b *testing.B) {
	_, s := playPrograms(b, `
		crush.on("start", function()
			crush.ui.run {
				x = 0,
				update = function(self, msg) if msg.key then self.x = self.x + 1 end end,
				view = function(self)
					local rows = {}
					for y = 1, 10 do rows[y] = crush.ui.row { crush.ui.text("x", { fg = "primary" }), self.x } end
					return rows
				end,
			}
		end)`)
	program := s.next(b)
	view := program.View()
	node := view.Node(20, 10)
	for node == nil {
		time.Sleep(time.Millisecond)
		node = view.Node(20, 10)
	}
	for b.Loop() {
		pressKeys(program, "x")
		for view.Node(20, 10) == node {
			time.Sleep(5 * time.Microsecond)
		}
		node = view.Node(20, 10)
	}
}
