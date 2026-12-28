package model

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	agenttools "github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/plan"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// newChatUI returns a UI with a plugin, in a session without messages.
func newChatUI(t testing.TB, source string) *pluginUI {
	t.Helper()
	p := newPluginUI(t, source)
	p.session = &session.Session{ID: "s"}
	p.plugins.SetSession("s")
	p.resize(100, 40)
	p.load()
	return p
}

// load opens the session with the given messages.
func (p *pluginUI) load(msgs ...message.Message) {
	p.t.Helper()
	p.setSessionMessages(msgs)
	finishChatWarm(p.t, p.chat)
	p.updateLayoutAndSize()
	p.update(nil)
}

func (p *pluginUI) create(msg message.Message) {
	p.update(pubsub.Event[message.Message]{Type: pubsub.CreatedEvent, Payload: msg})
}

func (p *pluginUI) change(msg message.Message) {
	p.update(pubsub.Event[message.Message]{Type: pubsub.UpdatedEvent, Payload: msg})
}

// chatText returns the chat as the user sees it, without the empty rows.
func (p *pluginUI) chatText() string {
	var rows []string
	for row := range strings.SplitSeq(ansi.Strip(p.chat.list.Render()), "\n") {
		if row = strings.TrimRight(row, " "); row != "" {
			rows = append(rows, row)
		}
	}
	return strings.Join(rows, "\n")
}

// chatShows waits for the chat to be exactly rows.
func (p *pluginUI) chatShows(rows ...string) {
	p.t.Helper()
	want := strings.Join(rows, "\n")
	p.until("showing just\n"+want+"\n", func() bool { return p.chatText() == want })
}

func chatAssistant(id string, parts ...message.ContentPart) message.Message {
	return message.Message{ID: id, SessionID: "s", Role: message.Assistant, Parts: parts}
}

func chatResult(id string, result message.ToolResult) message.Message {
	return message.Message{ID: id, SessionID: "s", Role: message.Tool, Parts: []message.ContentPart{result}}
}

func chatPrompt(id, text string) message.Message {
	return message.Message{ID: id, SessionID: "s", Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: text}}}
}

func chatCard(id, kind string, data any) message.Message {
	raw, _ := json.Marshal(data)
	return message.Message{ID: id, SessionID: "s", Role: message.Plugin, Parts: []message.ContentPart{
		message.Card{Kind: kind, Data: raw}, message.Finish{Reason: "stop"},
	}}
}

// A drawing is there from the first frame a plugin can have one and stays
// until the plugin draws another: Crush's own never shows in between.
func TestPluginDrawsACallThroughItsLife(t *testing.T) {
	t.Parallel()
	p := newChatUI(t, `
		crush.ui.draw("bash", function(call, w)
			local code = call.data and call.data.code
			return "$ " .. (call.input.command or "") .. " | " .. call.status .. " | " .. call.output .. (code and " | " .. code or "")
		end, { header = false })
	`)
	call := message.ToolCall{ID: "call", Name: agenttools.BashToolName}
	p.create(chatAssistant("m"))
	p.change(chatAssistant("m", message.TextContent{Text: "Look."}, call))
	p.chatShows("  Look.", "  $  | pending |")
	p.eachFrame = func() {
		require.Contains(t, p.chatText(), "$ ")
		require.NotContains(t, p.chatText(), "Bash", "Crush's own drawing showed again")
		require.NotContains(t, p.chatText(), "a hook", "the drawing replaces all of the call")
	}

	call.Input = `{"command":"go te`
	p.change(chatAssistant("m", message.TextContent{Text: "Look."}, call))
	p.chatShows("  Look.", "  $ go te | pending |")
	call.Input, call.Finished = `{"command":"go test"}`, true
	p.change(chatAssistant("m", message.TextContent{Text: "Look."}, call))
	p.chatShows("  Look.", "  $ go test | pending |")
	call.StartedAtMs = time.Now().UnixMilli()
	p.change(chatAssistant("m", message.TextContent{Text: "Look."}, call))
	p.chatShows("  Look.", "  $ go test | running |")
	p.update(pubsub.Event[agenttools.ToolProgress]{Payload: agenttools.ToolProgress{SessionID: "s", ToolCallID: "call", Output: "ok a"}})
	p.chatShows("  Look.", "  $ go test | running | ok a")
	p.create(chatResult("r", message.ToolResult{
		ToolCallID: "call", Name: "bash", Content: "ok a\nok b\n\n<cwd>/tmp</cwd>",
		Metadata: `{"code":7,"hook":{"hook_count":1,"hooks":[{"name":"a hook"}]}}`,
	}))
	p.chatShows("  Look.", "  $ go test | done | ok a", "  ok b | 7")
}

func TestStatusOfADrawnCall(t *testing.T) {
	t.Parallel()
	p := newChatUI(t, `
		crush.ui.draw("*", function(call) return call.id .. " " .. call.status .. " " .. call.seconds .. " " .. call.output end, { header = false })
	`)
	parts := []message.ContentPart{message.Finish{Reason: message.FinishReasonToolUse}}
	msgs := []message.Message{{}}
	for i, result := range []*message.ToolResult{
		{Content: "good", FinishedAtMs: 2500},
		{Content: "bad", IsError: true, FinishedAtMs: 1500},
		{Content: "User denied permission", IsError: true, Outcome: message.ToolResultOutcomeDenied},
		{Content: "stopped", IsError: true, Outcome: message.ToolResultOutcomeCancelled},
		{Content: "died", IsError: true, Outcome: message.ToolResultOutcomeInterrupted},
	} {
		id := fmt.Sprint(i + 1)
		parts = append(parts, message.ToolCall{ID: id, Name: "view", Input: "{}", Finished: true, StartedAtMs: 1000})
		result.ToolCallID = id
		msgs = append(msgs, chatResult("r"+id, *result))
	}
	msgs[0] = chatAssistant("m", parts...)
	p.load(msgs...)
	p.chatShows("  1 done 1.5 good", "  2 failed 0.5 bad", "  3 failed 0 User denied permission", "  4 canceled 0 stopped", "  5 canceled 0 died")

	p.load(chatAssistant("m",
		message.ToolCall{ID: "open", Name: "view", Input: "{}", Finished: true},
		message.Finish{Reason: message.FinishReasonCanceled}))
	p.chatShows("  open canceled 0")
}

// Unless told otherwise a plugin draws what goes below Crush's header line.
func TestPluginDrawsBelowTheHeader(t *testing.T) {
	t.Parallel()
	p := newChatUI(t, `
		crush.ui.draw("bash", function(call, w)
			if call.output == "leave" then return nil end
			if call.output == "empty" then return "" end
			return "drawn in " .. w
		end)
		crush.ui.draw("bash", function(call) if call.output == "other" then return "the other" end end)
	`)
	show := func(output string, rows ...string) {
		t.Helper()
		p.load(
			chatAssistant("m", message.ToolCall{ID: "call", Name: "bash", Input: `{"command":"ls","description":"List"}`, Finished: true}),
			chatResult("r", message.ToolResult{ToolCallID: "call", Content: output}),
		)
		p.chatShows(rows...)
	}
	show("draw", "  ✓ Bash ls", fmt.Sprintf("    drawn in %d", p.chat.list.Width()-6))
	show("empty", "  ✓ Bash ls")
	show("leave", "  ✓ Bash List", "    ls", "     leave")
	show("other", "  ✓ Bash ls", "    the other")
}

func TestExpandingADrawnCall(t *testing.T) {
	t.Parallel()
	p := newChatUI(t, `
		crush.ui.draw("bash", function(call)
			if not call.expanded then return { "call " .. call.id, "more", "end " .. call.id } end
			local lines = { "call " .. call.id }
			for i = 1, 8 do lines[i + 1] = "line " .. i end
			return lines
		end, { header = false })
	`)
	var parts []message.ContentPart
	for i := range 40 {
		parts = append(parts, message.ToolCall{ID: fmt.Sprint(i), Name: "bash", Input: "{}", Finished: true})
	}
	p.load(chatAssistant("m", parts...))
	p.shows("end 39")
	p.showsNo("Bash")
	p.settle()

	// The user expands a call whose first row is out of view. It grows
	// downwards, so that what they were looking at stays where it is.
	p.chat.ScrollBy(-50)
	p.update(nil)
	p.showsNo("Bash")
	first, line := p.chat.ScrollPosition()
	p.chat.ScrollBy(1 - line)
	p.update(nil)
	p.showsNo("Bash")
	p.settle()
	p.chat.SetSelected(first)
	p.chat.ToggleExpandedSelectedItem()
	p.update(nil)
	p.shows("line 8")
	now, line := p.chat.ScrollPosition()
	require.Equal(t, first, now)
	require.Equal(t, 1, line)
	require.True(t, strings.HasPrefix(p.chatText(), "  line 1\n"), p.chatText())

	p.click(5, p.layout.main.Min.Y, tea.MouseLeft)
	p.shows(fmt.Sprintf("end %d", first))
}

// Whatever happens to a plugin, there is always something to see.
func TestCrushDrawsWhatPluginsLeave(t *testing.T) {
	t.Parallel()
	p := newChatUI(t, `
		local broken = false
		crush.ui.draw("bash", function(call)
			if broken then error("oops") end
			return "mine"
		end, { header = false })
		crush.ui.rewrite("assistant", function(text) return "mine: " .. text end)
		crush.on("break.it", function(ev) broken = ev.broken end)
	`)
	p.load(
		chatAssistant("m", message.TextContent{Text: "Text."}, message.ToolCall{ID: "call", Name: "bash", Input: `{"command":"ls"}`, Finished: true}, message.Finish{}),
		chatResult("r", message.ToolResult{ToolCallID: "call", Content: "out"}),
	)
	p.chatShows("  mine: Text.", "  mine")
	p.emit("break.it", lua.Event{"broken": true})
	p.chatShows("  mine: Text.", "  ✓ Bash ls", "     out")
	p.emit("break.it", lua.Event{"broken": false})
	p.chatShows("  mine: Text.", "  mine")

	p.plugins.SetEnabled(t.Context(), "test", false)
	p.chatShows("  Text.", "  ✓ Bash ls", "     out")
}

// However long a session is, plugins are only asked for what is on screen and
// a little around it.
func TestOnlyWhatIsNearIsDrawn(t *testing.T) {
	t.Parallel()
	p := newChatUI(t, `
		local asked, drawings = {}, 0
		crush.ui.draw("bash", function(call)
			asked[call.id] = true
			drawings = drawings + 1
			return "drawn " .. call.id
		end, { header = false })
		crush.on("count.them", function(ev)
			ev.calls = 0
			for _ in pairs(asked) do ev.calls = ev.calls + 1 end
			ev.drawings, drawings = drawings, 0
		end)
	`)
	count := func() (calls, drawings float64) {
		ev := p.emit("count.them", nil)
		return ev["calls"].(float64), ev["drawings"].(float64)
	}
	const total = 3000
	var msgs []message.Message
	for i := range total {
		id := fmt.Sprint(i)
		msgs = append(msgs,
			chatAssistant("m"+id, message.ToolCall{ID: id, Name: "bash", Input: `{"command":"ls"}`, Finished: true}, message.Finish{}),
			chatResult("r"+id, message.ToolResult{ToolCallID: id, Content: strings.Repeat("out\n", 8)}))
	}
	p.load(msgs...)
	p.shows("drawn 2999")
	p.showsNo("Bash") // Everything on screen is drawn.
	p.settle()
	calls, _ := count()
	screenful := float64(p.chat.Height())
	require.Less(t, calls, 2*screenful)

	// What runs in the plugin has only what is on screen drawn again.
	p.until("drawing no more than that", func() bool {
		p.settle()
		_, drawings := count()
		return drawings > 0 && drawings <= screenful/2+2
	})

	// Scrolling asks for more, and what was seen before is still there.
	seen := p.chatText()
	p.chat.ScrollBy(-200)
	p.update(nil)
	p.showsNo("Bash")
	p.settle()
	p.chat.ScrollToBottom()
	p.update(nil)
	require.Equal(t, seen, p.chatText(), "no other drawing on the way back")
	p.settle()
	calls, _ = count()
	require.Less(t, calls, 6*screenful)
	require.Less(t, len(p.chat.plugins.near), int(3*screenful))

	p.chat.ClearMessages()
	p.update(nil)
	p.until("drawing nothing for what is gone", func() bool {
		p.settle()
		_, drawings := count()
		return drawings == 0
	})
}

// While a message streams, its rewritten text only ever grows, and no part of
// it shows as it was.
func TestRewritingAStreamedMessage(t *testing.T) {
	t.Parallel()
	p := newChatUI(t, `
		crush.ui.rewrite("assistant", function(text, message)
			return (text:gsub("#(%d+)", "issue%1")) .. (message.done and " Done." or "")
		end)
		crush.ui.rewrite("assistant", function(text) return (text:gsub("issue", "i-")) end)
	`)
	const text = "See #12 and #345 for the reasons, then close #6789 when all of it is done."
	last, since, overdue := "", time.Now(), false
	p.eachFrame = func() {
		frame := strings.TrimSpace(p.chatText())
		require.NotContains(t, frame, "issue", "half of the rewriting showed")
		// After a second without an answer the text shows as it is, until the
		// plugin has caught up.
		overdue = strings.Contains(frame, "#1") && (overdue || time.Since(since) > time.Second/2)
		if frame != last {
			since = time.Now()
		}
		if overdue {
			last = ""
			return
		}
		require.NotContains(t, frame, "#1")
		if strings.HasPrefix(frame, "S") {
			require.GreaterOrEqual(t, len(frame), len(last), "%q came after %q", frame, last)
			last = frame
		} else {
			require.Empty(t, last, "the text was gone again")
		}
	}
	p.create(chatAssistant("m"))
	p.change(chatAssistant("m", message.TextContent{Text: "See #12"}))
	p.chatShows("  See i-12") // Without any answer, a finished text would show as it is.
	for end := len("See #12"); end <= len(text); end++ {
		p.change(chatAssistant("m", message.TextContent{Text: text[:end]}))
		if end%7 == 0 {
			p.wait(time.Millisecond)
		}
	}
	p.change(chatAssistant("m", message.TextContent{Text: text}, message.Finish{Reason: message.FinishReasonToolUse}))
	p.chatShows("  See i-12 and i-345 for the reasons, then close i-6789 when all of it is done. Done.")
}

// The card of a plan needs the markers in its text, which are none of a
// plugin's business.
func TestRewritingAPlan(t *testing.T) {
	t.Parallel()
	p := newChatUI(t, `crush.ui.rewrite("assistant", function(text) return (text:gsub("CRUSH_PLAN", "seen"):gsub("step", "STEP")) end)`)
	p.create(chatAssistant("m"))
	p.change(chatAssistant("m", message.TextContent{Text: "First step."}))
	p.chatShows("  First STEP.")
	p.change(chatAssistant("m", message.TextContent{Text: "First step.\n" + plan.ReadyMarker}))
	p.shows("╭──")
	require.Contains(t, p.chatText(), "First STEP.")
	require.NotContains(t, p.chatText(), "seen")
}

// Text that is on screen stays there when a plugin comes along to rewrite it.
func TestPluginLoadedDuringAMessage(t *testing.T) {
	t.Parallel()
	p := newChatUI(t, `
		crush.on("rewrite.now", function()
			crush.ui.rewrite("assistant", function(text) return text:upper() end)
		end)
		crush.ui.draw("nothing", function() end)
	`)
	p.create(chatAssistant("m"))
	p.change(chatAssistant("m", message.TextContent{Text: "Hello"}))
	p.chatShows("  Hello")
	p.eachFrame = func() { require.Contains(t, []string{"  Hello", "  HELLO"}, p.chatText()) }
	p.emit("rewrite.now", nil)
	p.chatShows("  HELLO")
}

// Someone who scrolls past a lot of calls while a plugin is busy is not
// waiting for the drawings of all of them afterwards.
func TestScrollingPastCallsLeavesNoWork(t *testing.T) {
	t.Parallel()
	p := newChatUI(t, `
		local asked = {}
		crush.ui.draw("bash", function(call) asked[call.id] = true return "drawn " .. call.id end, { header = false })
		crush.on("be.busy", function(ev)
			local free
			repeat free = io.open(ev.till) until free
			free:close()
		end)
		crush.on("count.them", function(ev)
			ev.calls = 0
			for _ in pairs(asked) do ev.calls = ev.calls + 1 end
		end)
	`)
	till := filepath.Join(t.TempDir(), "free")
	p.plugins.Post("be.busy", "", lua.Event{"till": till})
	var parts []message.ContentPart
	for i := range 500 {
		parts = append(parts, message.ToolCall{ID: fmt.Sprint(i), Name: "bash", Input: `{"command":"ls"}`, Finished: true})
	}
	p.load(chatAssistant("m", parts...))
	for range 20 {
		p.chat.ScrollBy(-p.chat.Height())
		p.update(nil)
	}
	require.Contains(t, p.chatText(), "Bash")
	require.NoError(t, os.WriteFile(till, nil, 0o644))
	p.until("drawing what is on screen", func() bool {
		return !strings.Contains(p.chatText(), "Bash") && strings.Contains(p.chatText(), "drawn")
	})
	p.settle()
	calls := p.emit("count.them", nil)["calls"].(float64)
	require.Less(t, calls, float64(4*p.chat.Height()))
}

// What has gone out of view does not follow the terminal's size until it is
// back.
func TestResizeAsksForWhatIsNear(t *testing.T) {
	t.Parallel()
	p := newChatUI(t, `
		local widths = {}
		crush.ui.draw("bash", function(call, w)
			if widths[w] == nil then widths[w] = 0 end
			widths[w] = widths[w] + 1
			return call.id .. " in " .. w
		end, { header = false })
		crush.on("get.widths", function(ev) for w, n in pairs(widths) do ev["w" .. w] = n end end)
	`)
	var parts []message.ContentPart
	for i := range 500 {
		parts = append(parts, message.ToolCall{ID: fmt.Sprint(i), Name: "bash", Input: "{}", Finished: true})
	}
	p.load(chatAssistant("m", parts...))
	for range 10 {
		p.shows(" in 9")
		p.settle()
		p.chat.ScrollBy(-p.chat.Height())
		p.update(nil)
	}
	p.resize(70, p.height)
	want := fmt.Sprintf("in %d", p.chat.list.Width()-4)
	p.until("drawing everything "+want, func() bool {
		return strings.Count(p.chatText(), want) == strings.Count(p.chatText(), "\n")+1
	})
	p.settle()
	drawings := p.emit("get.widths", nil)[fmt.Sprintf("w%d", p.chat.list.Width()-4)]
	require.LessOrEqual(t, drawings, float64(4*p.chat.Height()))
}

// While the model writes a call that a plugin draws, or while it runs, there
// is still something that moves.
func TestTurnTimerNextToADrawnCall(t *testing.T) {
	t.Parallel()
	for source, covered := range map[string]bool{
		`crush.ui.draw("bash", function() return "drawn" end, { header = false })`: true,
		`crush.ui.draw("bash", function() return "drawn" end)`:                     false,
	} {
		p := newChatUI(t, source)
		p.pending.sessionID = "s"
		p.create(chatPrompt("p", "Go"))
		call := message.ToolCall{ID: "t", Name: "bash", Input: `{"comm`}
		p.create(chatAssistant("m", call))
		p.shows("drawn")
		p.update(nil)
		require.Equal(t, covered, p.chat.MessageItem(chat.PendingAssistantID) != nil)
		if covered {
			require.True(t, p.pending.spinner.Live())
		}
		call.Input, call.Finished, call.StartedAtMs = "{}", true, time.Now().UnixMilli()
		p.change(chatAssistant("m", call, message.Finish{Reason: message.FinishReasonToolUse}))
		require.NotNil(t, p.chat.MessageItem(chat.PendingAssistantID))
		require.False(t, p.pending.spinner.Live())
	}
}

func TestRewritingPrompts(t *testing.T) {
	t.Parallel()
	p := newChatUI(t, `
		crush.ui.rewrite("user", function(text)
			if text == "hide me" then return "" end
			return (text:gsub("secret", "*****"))
		end)
	`)
	p.load(chatPrompt("a", "my secret"), chatPrompt("b", "hide me"), chatPrompt("c", "<loaded_skill><name>secret</name></loaded_skill>"))
	p.chatShows("│ my *****", "│   Loaded Skill → secret")
	require.Equal(t, 1, strings.Count(ansi.Strip(p.chat.list.Render()), "\n\n"), "a hidden message leaves no gap")
}

func TestRewritingThinking(t *testing.T) {
	t.Parallel()
	p := newChatUI(t, `
		local mode = "hide"
		crush.on("set.mode", function(ev) mode = ev.mode end)
		crush.ui.rewrite("thinking", function(text)
			if mode == "hide" then return "" end
			if mode == "label" then return "Pondering" end
		end)
	`)
	thinking := func(id, text string) message.Message {
		return chatAssistant(id, message.ReasoningContent{Thinking: text, StartedAt: 1, FinishedAt: 4},
			message.ToolCall{ID: "call-" + id, Name: "ls", Input: "{}", Finished: true}, message.Finish{Reason: message.FinishReasonToolUse})
	}
	p.load(thinking("a", "deep thoughts"), thinking("b", "more thoughts"))
	p.chatShows("  ● List .", "  ● List .")
	require.Equal(t, 1, strings.Count(ansi.Strip(p.chat.list.Render()), "\n\n"), "hidden thinking leaves no gap")

	p.emit("set.mode", lua.Event{"mode": "label"})
	p.chatShows("  Pondering", "  Thought for 3s", "  ● List .", "  Pondering", "  Thought for 3s", "  ● List .")
	p.emit("set.mode", lua.Event{"mode": "show"})
	p.shows("deep thoughts")
}

// A plugin that is stuck must not keep the answer from the user.
func TestTextShowsWhileThePluginIsStuck(t *testing.T) {
	t.Parallel()
	done := filepath.Join(t.TempDir(), "done")
	p := newChatUI(t, `
		crush.on("get.stuck", function()
			local file
			repeat file = io.open([[`+done+`]]) until file
			file:close()
		end)
		crush.ui.rewrite("assistant", function(text) return "mine: " .. text end)
	`)
	p.create(chatAssistant("m"))
	p.change(chatAssistant("m", message.TextContent{Text: "One"}))
	p.chatShows("  mine: One")
	p.plugins.Post("get.stuck", "", nil)
	p.change(chatAssistant("m", message.TextContent{Text: "One two"}))
	start := time.Now()
	p.until("showing the text as it is", func() bool {
		p.update(nil) // A turn has other updates too, such as those of its spinner.
		return p.chatText() == "  One two"
	})
	require.Less(t, time.Since(start), 8*time.Second, "it was stopped by then")
	require.NoError(t, os.WriteFile(done, nil, 0o644))
	p.chatShows("  mine: One two")
}

func TestExpandTools(t *testing.T) {
	t.Parallel()
	p := newChatUI(t, `
		crush.on("expand.tools", function(ev) crush.ui.expand_tools(ev.expand) end)
	`)
	call := func(id string) message.Message {
		return chatAssistant("m"+id, message.ToolCall{ID: id, Name: "ls", Input: "{}", Finished: true}, message.Finish{})
	}
	output := message.ToolResult{ToolCallID: "a", Content: strings.Repeat("row\n", 14) + "last"}
	p.load(call("a"), chatResult("ra", output))
	require.NotContains(t, p.chatText(), "last")

	p.emit("expand.tools", lua.Event{"expand": true})
	p.shows("last")
	output.ToolCallID = "b"
	p.create(call("b"))
	p.create(chatResult("rb", output))
	require.Equal(t, 2, strings.Count(p.chatText(), "last"), "new calls are expanded too")

	p.emit("expand.tools", lua.Event{"expand": false})
	p.showsNo("last")
}

func TestCardsInTheChat(t *testing.T) {
	t.Parallel()
	p := newChatUI(t, `
		crush.chat.card("deploy", function(data, w, card)
			if data.state == "hidden" then return "" end
			return data.name .. " is " .. data.state .. (card.expanded and " (" .. card.session .. "/" .. card.id .. ")" or "")
		end)
	`)
	p.load(
		chatPrompt("a", "Hi"),
		chatCard("c1", "test/deploy", map[string]any{"name": "web", "state": "up"}),
		chatCard("c2", "other/deploy", nil),
	)
	p.chatShows("│ Hi", "  web is up", "  deploy card of the other plugin")

	p.create(chatCard("c3", "test/deploy", map[string]any{"name": "api", "state": "down"}))
	p.chatShows("│ Hi", "  web is up", "  deploy card of the other plugin", "  api is down")
	p.change(chatCard("c1", "test/deploy", map[string]any{"name": "web", "state": "gone"}))
	p.chatShows("│ Hi", "  web is gone", "  deploy card of the other plugin", "  api is down")
	p.click(5, p.layout.main.Min.Y+2, tea.MouseLeft)
	p.shows("web is gone (s/c1)")
	p.press("tab") // Back to the input, which leaves no card selected.
	p.chatShows("│ Hi", "  web is gone (s/c1)", "  deploy card of the other plugin", "  api is down")
	p.change(chatCard("c1", "test/deploy", map[string]any{"name": "web", "state": "hidden"}))
	p.chatShows("│ Hi", "  deploy card of the other plugin", "  api is down")
	p.update(pubsub.Event[message.Message]{Type: pubsub.DeletedEvent, Payload: chatCard("c3", "", nil)})
	p.chatShows("│ Hi", "  deploy card of the other plugin")

	p.change(chatCard("c1", "test/deploy", map[string]any{"name": "web", "state": "up"}))
	p.chatShows("│ Hi", "  web is up (s/c1)", "  deploy card of the other plugin")
	p.plugins.SetEnabled(t.Context(), "test", false)
	p.chatShows("│ Hi", "  deploy card of the test plugin", "  deploy card of the other plugin")
}

// A card can come at any time. The message that is being written goes on as
// if it were not there, and all is in the order it is stored in.
func TestCardDuringATurn(t *testing.T) {
	t.Parallel()
	p := newChatUI(t, `crush.chat.card("note", function(data) return "note " .. data end)`)
	order := func() (ids []string) {
		for i := range p.chat.Len() {
			ids = append(ids, p.chat.MessageItemAt(i).ID())
		}
		return ids
	}
	p.pending.sessionID = "s"
	p.create(chatPrompt("p", "Go"))
	p.create(chatCard("old", "test/note", 0))
	p.create(chatAssistant("m"))
	p.change(chatAssistant("m", message.TextContent{Text: "Sure."}))
	p.create(chatCard("new", "test/note", 1))
	require.Equal(t, []string{"p", "old", "m", "new", chat.PendingAssistantID}, order())

	first, second := message.ToolCall{ID: "t1", Name: "ls"}, message.ToolCall{ID: "t2", Name: "ls"}
	p.change(chatAssistant("m", message.TextContent{Text: "Sure."}, first))
	require.Equal(t, []string{"p", "old", "m", "t1", "new"}, order(), "the spinner is on the call")
	p.change(chatAssistant("m", message.TextContent{Text: "Sure."}, first, second))
	require.Equal(t, []string{"p", "old", "m", "t1", "t2", "new"}, order())
	require.Same(t, p.chat.MessageItem("new"), p.chat.MessageItemAt(5))

	// A retry drops what the failed attempt streamed, past the card.
	p.change(chatAssistant("m", message.TextContent{Text: "Sure."}, first))
	require.Equal(t, []string{"p", "old", "m", "t1", "new"}, order())

	first.Input, first.Finished, first.StartedAtMs = "{}", true, time.Now().UnixMilli()
	done := chatAssistant("m", message.TextContent{Text: "Sure."}, first, message.Finish{Reason: message.FinishReasonToolUse})
	p.change(done)
	require.Equal(t, []string{"p", "old", "m", "t1", "new", chat.PendingAssistantID}, order())
	require.False(t, p.pending.spinner.Live(), "the turn still waits for the tool")
	result := chatResult("r", message.ToolResult{ToolCallID: "t1", Content: "out"})
	p.create(result)
	p.pending.sessionID = ""
	last := chatAssistant("n", message.TextContent{Text: "Done."}, message.Finish{Reason: message.FinishReasonEndTurn})
	p.create(last)

	live := order()
	p.load(chatPrompt("p", "Go"), chatCard("old", "test/note", 0), done, chatCard("new", "test/note", 1), result, last)
	require.Equal(t, live, order(), "opened again, the session looks the same")
	p.shows("note 1")
}

// Plugins add their first cards when a session opens, which is while its
// messages are being read. What was read then is older than what is shown.
func TestCardsAddedWhileASessionOpens(t *testing.T) {
	t.Parallel()
	p := newChatUI(t, `crush.chat.card("note", function(data) return "note " .. data end)`)
	_, seq := p.beginSessionLoad()
	read := []message.Message{chatCard("a", "test/note", 1), chatCard("b", "test/note", 2)}
	p.create(read[1])
	p.create(chatPrompt("p", "Go"))
	p.create(chatCard("c", "test/note", 3))
	p.change(chatCard("a", "test/note", 4))
	p.update(pubsub.Event[message.Message]{Type: pubsub.DeletedEvent, Payload: read[1]})
	elsewhere := chatCard("d", "test/note", 5)
	elsewhere.SessionID = "other"
	p.create(elsewhere)
	p.update(loadSessionMsg{seq: seq, session: p.session, messages: read})
	p.chatShows("  note 4", "│ Go", "  note 3")

	// The next load knows nothing of it.
	_, seq = p.beginSessionLoad()
	p.update(loadSessionMsg{seq: seq, session: p.session, messages: read})
	p.chatShows("  note 1", "  note 2")
}

// A message that turns out to have only tool calls loses its text item, which
// must not put its calls below an earlier card.
func TestToolOnlyMessageKeepsItsPlace(t *testing.T) {
	t.Parallel()
	p := newChatUI(t, "")
	p.create(chatCard("before", "test/note", 0))
	p.create(chatAssistant("m"))
	p.create(chatCard("after", "test/note", 1))
	p.change(chatAssistant("m", message.ToolCall{ID: "t1", Name: "ls"}))
	p.change(chatAssistant("m", message.ToolCall{ID: "t1", Name: "ls"}, message.ToolCall{ID: "t2", Name: "ls"}))
	var ids []string
	for i := range p.chat.Len() {
		ids = append(ids, p.chat.MessageItemAt(i).ID())
	}
	require.Equal(t, []string{"before", "t1", "t2", "after"}, ids)
}

// Reading further up goes on undisturbed when a card comes.
func TestCardLeavesAReaderAlone(t *testing.T) {
	t.Parallel()
	p := newChatUI(t, `crush.chat.card("note", function() return "a note" end)`)
	var msgs []message.Message
	for i := range 60 {
		msgs = append(msgs, chatPrompt(fmt.Sprint(i), fmt.Sprintf("Prompt %d", i)))
	}
	p.load(msgs...)
	p.create(chatCard("c1", "test/note", nil))
	p.shows("a note")
	p.chat.ScrollBy(-30)
	p.update(nil)
	before := p.chatText()
	p.create(chatCard("c2", "test/note", nil))
	p.settle()
	require.Equal(t, before, p.chatText())
}

// Selecting skips what is hidden.
func TestHiddenItemsAreNotSelected(t *testing.T) {
	t.Parallel()
	p := newChatUI(t, `crush.ui.rewrite("user", function(text) return text ~= "hide" and text or "" end)`)
	p.load(chatPrompt("a", "one"), chatPrompt("b", "hide"), chatPrompt("c", "two"))
	p.chatShows("│ one", "│ two")
	p.chat.SelectLast()
	require.Equal(t, 2, p.chat.Selected())
	p.chat.SelectPrev()
	require.Equal(t, 0, p.chat.Selected())
}

// Plugins that have nothing to do with the chat leave it as fast as it was.
func TestPluginsWithoutAPartInTheChat(t *testing.T) {
	t.Parallel()
	p := newChatUI(t, `crush.on("start", function() end)`)
	require.Empty(t, p.chatText())
	p.eachFrame = func() { require.Equal(t, "│ one", p.chatText()) }
	p.load(chatPrompt("a", "one"))
	require.Empty(t, p.chat.plugins.near)
}

// BenchmarkLongSession compares a session of 3000 calls that Crush draws with
// one that a plugin does.
func BenchmarkLongSession(b *testing.B) {
	var msgs []message.Message
	for i := range 3000 {
		id := fmt.Sprint(i)
		msgs = append(msgs,
			chatAssistant("m"+id, message.ToolCall{ID: id, Name: "bash", Input: `{"command":"ls"}`, Finished: true}, message.Finish{}),
			chatResult("r"+id, message.ToolResult{ToolCallID: id, Content: strings.Repeat("out\n", 8)}))
	}
	for name, source := range map[string]string{
		"crush":  "",
		"plugin": `crush.ui.draw("bash", function(call) return "$ " .. call.input.command end, { header = false })`,
	} {
		p := newChatUI(b, source)
		frame := func() {
			p.Update(nil)
			p.View()
		}
		b.Run("open/"+name, func(b *testing.B) {
			for b.Loop() {
				p.setSessionMessages(msgs)
				frame()
			}
		})
		p.load(msgs...)
		b.Run("scroll/"+name, func(b *testing.B) {
			for b.Loop() {
				p.chat.ScrollBy(-5)
				if p.chat.list.Offset() == 0 {
					p.chat.ScrollToBottom()
				}
				frame()
			}
		})
	}
}
