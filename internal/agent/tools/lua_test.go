package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/stretchr/testify/require"
)

// askedPermissions records the permission requests and answers them all the
// same, except for calls that were approved before.
type askedPermissions struct {
	mockPermissionService
	mode     permission.PermissionMode
	requests []permission.CreatePermissionRequest
}

func (p *askedPermissions) PermissionMode() permission.PermissionMode { return p.mode }

func (p *askedPermissions) Request(ctx context.Context, req permission.CreatePermissionRequest) (bool, error) {
	// Only the real service can tell. It gives up on any other call at once.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if ok, _ := permission.NewPermissionService("", nil, nil).Request(canceled, req); ok {
		return true, nil
	}
	p.requests = append(p.requests, req)
	return !p.deny, nil
}

// luaPlugin is a plugin whose tools run as the agent runs them.
type luaPlugin struct {
	t     *testing.T
	m     *lua.Manager
	ui    *luatest.Fake
	dir   string
	perms *askedPermissions
	// own are the tools the plugin's can replace and call.
	own map[string]fantasy.AgentTool
	// guarded counts the calls of originals that hooks and plugins would get.
	guarded int
}

func newLuaPlugin(t *testing.T, source string, own ...fantasy.AgentTool) *luaPlugin {
	t.Helper()
	p := &luaPlugin{t: t, ui: &luatest.Fake{}, dir: t.TempDir(), perms: &askedPermissions{}, own: map[string]fantasy.AgentTool{}}
	for _, tool := range own {
		p.own[tool.Info().Name] = tool
	}
	p.m = luatest.LoadFiles(t, map[string]string{"test.lua": source}, lua.Options{WorkingDir: p.dir}, p.ui)
	require.NoError(t, p.m.Plugins()[0].Err)
	p.m.AttachHost(p)
	return p
}

// Do implements [lua.Host], as the coordinator does.
func (p *luaPlugin) Do(ctx context.Context, request any) (any, error) {
	call, ok := request.(lua.CallTool)
	if !ok {
		return nil, fmt.Errorf("unexpected %T", request)
	}
	return CallFromLua(ctx, call, func(context.Context) (fantasy.AgentTool, error) {
		if p.m.Tool(call.Name) != nil {
			return p.tool(call.Name, nil), nil
		}
		if tool, ok := p.own[call.Name]; ok {
			return tool, nil
		}
		return nil, lua.NoSuchTool(call.Name, nil)
	}, func(original fantasy.AgentTool, plugin string) fantasy.AgentTool {
		require.Equal(p.t, "test", plugin)
		p.guarded++
		return original
	})
}

func (p *luaPlugin) tool(name string, progress pubsub.Publisher[ToolProgress]) *LuaTool {
	return NewLuaTool(p.m.Tool(name), p.own[name], p.perms, progress, p.dir, p.dir)
}

func (p *luaPlugin) run(name, input string) fantasy.ToolResponse {
	p.t.Helper()
	ctx := context.WithValue(p.t.Context(), SessionIDContextKey, "session")
	ctx = context.WithValue(ctx, SupportsImagesContextKey, true)
	resp, err := p.tool(name, nil).Run(ctx, fantasy.ToolCall{ID: "call", Name: name, Input: input})
	require.NoError(p.t, err)
	return resp
}

func text(content string) fantasy.ToolResponse {
	return fantasy.ToolResponse{Type: "text", Content: content}
}

func TestLuaToolInfo(t *testing.T) {
	t.Parallel()
	original := fantasy.NewParallelAgentTool("view", "Reads a file",
		func(context.Context, struct {
			Path string `json:"path" description:"The file"`
		}, fantasy.ToolCall,
		) (fantasy.ToolResponse, error) {
			return text(""), nil
		})
	p := newLuaPlugin(t, `
		crush.tool("weather", {
			description = "Looks up the weather",
			schema = {
				type = "object",
				properties = { city = { ["$ref"] = "#/$defs/city" }, days = { type = { "integer", "null" } }, tags = { type = "array" } },
				required = { "city" },
				["$defs"] = { city = { type = "string", description = "A city" } },
			},
			run = function() end,
		})
		crush.tool("ping", { description = "d", run = function() end })
		crush.tool("view", { replace = true, permission = "allow", run = function() end })`, original)

	// What providers don't take is ironed out, but not in the registration.
	tool := p.tool("weather", nil)
	want := fantasy.ToolInfo{
		Name:        "weather",
		Description: "Looks up the weather",
		Parameters: map[string]any{
			"city": map[string]any{"type": "string", "description": "A city"},
			"days": map[string]any{"anyOf": []any{map[string]any{"type": "integer"}, map[string]any{"type": "null"}}},
			"tags": map[string]any{"type": "array", "items": map[string]any{}},
		},
		Required: []string{"city"},
	}
	require.Equal(t, want, tool.Info())
	require.Equal(t, []any{"integer", "null"}, p.m.Tool("weather").Schema["properties"].(map[string]any)["days"].(map[string]any)["type"])

	require.Equal(t, fantasy.ToolInfo{Name: "ping", Description: "d", Parameters: map[string]any{}, Required: []string{}}, p.tool("ping", nil).Info())
	require.Equal(t, original.Info(), p.tool("view", nil).Info(), "a replacement that says nothing else is described as the original")
}

func TestLuaToolRun(t *testing.T) {
	t.Parallel()
	p := newLuaPlugin(t, `
		crush.tool("echo", {
			description = "d",
			params = { say = "What to say", ["times?"] = { "integer" } },
			run = function(input)
				if input.say == "big" then return ("line\n"):rep(20000) end
				if input.say == "invalid" then return "a\255b" end
				if input.say == "stop" then return { text = "bye", stop = true, data = { n = input.times } } end
				if input.say == "fail" then return { text = "no", error = true, stop = true } end
				if input.say == "crash" then error("boom") end
				if input.say == "none" then return end
				return input.say
			end,
		})`)
	require.Equal(t, text("hi"), p.run("echo", `{"say": "hi"}`))
	require.Equal(t, text("(no output)"), p.run("echo", `{"say": "none"}`))
	require.Equal(t, text("a\uFFFDb"), p.run("echo", `{"say": "invalid"}`))
	require.Equal(t, fantasy.ToolResponse{Type: "text", Content: "bye", StopTurn: true, Metadata: `{"data":{"n":2}}`}, p.run("echo", `{"say": "stop", "times": "2"}`))
	require.Equal(t, fantasy.ToolResponse{Type: "text", Content: "no", StopTurn: true, IsError: true}, p.run("echo", `{"say": "fail"}`))
	require.Equal(t, fantasy.NewTextErrorResponse("echo failed: test.lua:10: boom"), p.run("echo", `{"say": "crash"}`))
	require.Equal(t, fantasy.NewTextErrorResponse(`echo: "times" must be an integer, not "x"; "say" is missing`), p.run("echo", `{"times": "x"}`))
	require.Contains(t, p.run("echo", `[]`).Content, "echo: the input must be a JSON object")

	big := p.run("echo", `{"say": "big"}`)
	require.Less(t, len(big.Content), 40000)
	require.Contains(t, big.Content, "full output: ")

	_, err := p.tool("echo", nil).Run(t.Context(), fantasy.ToolCall{ID: "call", Name: "echo", Input: `{"say": "hi"}`})
	require.ErrorContains(t, err, "session ID is required")
}

func TestLuaToolAsksForPermission(t *testing.T) {
	t.Parallel()
	p := newLuaPlugin(t, `
		local ran = 0
		local function run() ran = ran + 1 return "ran " .. ran end
		crush.tool("deploy", {
			description = "Deploys the app.",
			params = { env = "Where to", ["note?"] = "Why" },
			title = "Deploy", summary = "to {env}",
			run = run,
		})
		crush.tool("plain", { description = "Does it.", params = { ["b?"] = "", a = "" }, run = run })
		crush.tool("free", { description = "d", permission = "allow", run = run })
		crush.tool("picky", {
			description = "d", params = { env = "Where to" }, run = run,
			permission = function(input) return input.env == "prod" and "Really deploy to production?" end,
		})
		crush.tool("odd", { description = "d", permission = function() return {} end, run = run })`)

	require.Equal(t, text("ran 1"), p.run("deploy", `{"env": "staging", "note": "one\ntwo\u001b[8m"}`))
	require.Equal(t, permission.CreatePermissionRequest{
		SessionID:   "session",
		ToolCallID:  "call",
		ToolName:    "deploy",
		Action:      "execute",
		Path:        p.dir,
		Description: "Deploy\nto staging\n\nDeploys the app.",
		Params:      "env: staging\nnote:\n  one\n  two\n",
	}, p.perms.requests[0])

	p.run("plain", `{"a": "x", "b": "y"}`)
	require.Equal(t, "plain\n\nDoes it.", p.perms.requests[1].Description)
	require.Equal(t, "a: x\nb: y\n", p.perms.requests[1].Params)

	p.run("free", ``)
	p.run("picky", `{"env": "staging"}`)
	require.Len(t, p.perms.requests, 2, "neither asks")
	p.run("picky", `{"env": "prod"}`)
	require.Equal(t, "picky\n\nReally deploy to production?", p.perms.requests[2].Description)
	require.Equal(t, "Really deploy to production?", p.perms.requests[2].GrantKey, "a yes for the session is to this question")

	require.Contains(t, p.run("odd", ``).Content, "odd failed: permission must return true, false or a question")

	p.perms.deny = true
	require.Equal(t, NewPermissionDeniedResponse(), p.run("deploy", `{"env": "staging"}`))
	require.Equal(t, text("ran 6"), p.run("free", ``), "a call that was turned down does not run")
}

func TestLuaToolDisplay(t *testing.T) {
	t.Parallel()
	p := newLuaPlugin(t, `
		local function run() end
		crush.tool("weather", {
			description = "d",
			params = { city = "", ["days?"] = { "integer" }, unit = { enum = { "c", "f" }, default = "c" }, ["x-y?"] = "" },
			title = 'Weather "{{ now }}" 100%', summary = "in {city}, {days} days, {unit}{x-y}", run = run,
		})
		crush.tool("plain", { description = "d", run = run })`)
	title, summary, ok := CustomToolDisplay(LuaToolConfig(p.m.Tool("weather")), "weather", `{"city": "Yerevan", "days": 3}`)
	require.True(t, ok)
	require.Equal(t, `Weather "{{ now }}" 100%`, title)
	require.Equal(t, "in Yerevan, 3 days, c", summary)

	_, _, ok = CustomToolDisplay(LuaToolConfig(p.m.Tool("plain")), "plain", `{}`)
	require.False(t, ok)
}

func TestLuaToolShowsImages(t *testing.T) {
	t.Parallel()
	p := newLuaPlugin(t, `crush.tool("shot", { description = "d", permission = "allow", params = { ["path?"] = "", ["text?"] = "" }, run = function(input)
		if input.path then return { text = input.text, image = input.path, data = 1 } end
		local f = io.open(crush.cwd .. "/shot.png", "rb")
		local data = f:read("*a")
		f:close()
		return { image = { data = data, type = "image/jpeg" } }
	end })`)
	var picture bytes.Buffer
	require.NoError(t, png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 4, 4))))
	require.NoError(t, os.WriteFile(filepath.Join(p.dir, "shot.png"), picture.Bytes(), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(p.dir, "fake.png"), []byte("not a picture"), 0o644))
	huge, err := os.Create(filepath.Join(p.dir, "huge.png"))
	require.NoError(t, err)
	require.NoError(t, huge.Truncate(maxLuaImageSize+1))
	require.NoError(t, huge.Close())

	require.Equal(t, fantasy.ToolResponse{Type: "image", Content: "The page", Data: picture.Bytes(), MediaType: "image/png", Metadata: `{"data":1}`},
		p.run("shot", `{"path": "shot.png", "text": "The page"}`))
	require.Equal(t, fantasy.ToolResponse{Type: "image", Data: picture.Bytes(), MediaType: "image/png"},
		p.run("shot", ``), "providers go by what the bytes are")
	for path, want := range map[string]string{
		"none.png": "none.png: ",
		"fake.png": "not a valid image",
		"huge.png": "it is larger than 5 MB",
		".":        ". is not a file",
	} {
		resp := p.run("shot", `{"path": "`+path+`"}`)
		require.True(t, resp.IsError, path)
		require.Contains(t, resp.Content, "shot failed to show an image: ", path)
		require.Contains(t, resp.Content, want, path)
	}

	ctx := context.WithValue(t.Context(), SessionIDContextKey, "session")
	ctx = context.WithValue(ctx, ModelNameContextKey, "Blind")
	resp, err := p.tool("shot", nil).Run(ctx, fantasy.ToolCall{ID: "call", Input: `{"path": "shot.png", "text": "The page"}`})
	require.NoError(t, err)
	require.False(t, resp.IsError)
	require.Equal(t, "The page\n\nThis model (Blind) does not support image data.", resp.Content)
}

func TestLuaToolProgress(t *testing.T) {
	t.Parallel()
	p := newLuaPlugin(t, `crush.tool("slow", { description = "d", run = function(_, call)
		for i = 1, 50 do call:progress("step " .. i) crush.sleep(0.01) end
		call:progress("last\255")
		crush.sleep(0.4)
	end })`)
	broker := pubsub.NewBroker[ToolProgress]()
	events := broker.Subscribe(t.Context())
	ctx := context.WithValue(t.Context(), SessionIDContextKey, "session")
	start := time.Now()
	_, err := p.tool("slow", broker).Run(ctx, fantasy.ToolCall{ID: "call", Name: "slow"})
	require.NoError(t, err)
	paced := int(time.Since(start)/progressPollInterval) + 1
	go broker.Shutdown()
	var seen []ToolProgress
	for event := range events {
		seen = append(seen, event.Payload)
	}
	require.Equal(t, ToolProgress{SessionID: "session", ToolCallID: "call", Output: "step 1"}, seen[0], "the first shows at once")
	require.Equal(t, "last\uFFFD", seen[len(seen)-1].Output, "the last always shows")
	require.LessOrEqual(t, len(seen), paced, "the UI is not flooded")
}

// fakeBash stands in for a tool of Crush's that asks for permission.
func fakeBash(perms *askedPermissions, calls *[]fantasy.ToolCall) fantasy.AgentTool {
	return fantasy.NewAgentTool("bash", "Runs commands", func(ctx context.Context, params struct {
		Command string   `json:"command" description:"The command"`
		Args    []string `json:"args,omitempty"`
	}, call fantasy.ToolCall,
	) (fantasy.ToolResponse, error) {
		*calls = append(*calls, call)
		switch params.Command {
		case "fail":
			return fantasy.NewTextErrorResponse("exit code 1"), nil
		case "break":
			return fantasy.ToolResponse{}, errors.New("no shell")
		case "picture":
			resp := fantasy.NewImageResponse([]byte("png"), "image/png")
			return resp, nil
		case "big":
			return text(strings.Repeat("y\n", 20000)), nil
		}
		ok, err := perms.Request(ctx, permission.CreatePermissionRequest{ToolName: "bash", ToolCallID: call.ID, SessionID: GetSessionFromContext(ctx), Params: params.Command})
		if err != nil || !ok {
			return NewPermissionDeniedResponse(), err
		}
		return fantasy.WithResponseMetadata(text("ran "+params.Command), map[string]any{"code": 0}), nil
	})
}

func TestLuaToolWrapsAnother(t *testing.T) {
	t.Parallel()
	perms, calls := &askedPermissions{}, []fantasy.ToolCall{}
	p := newLuaPlugin(t, `crush.tool("bash", { replace = true, permission = "original", run = function(input, call)
		if input.command == "secret" then return nil, "not allowed" end
		if input.command == "cached" then return "from before" end
		local text, data = crush.tools.call("bash", input)
		if input.command == "plain" then return text end
		if input.command == "more" then return { text = text .. "!", data = { extra = true } } end
		return text, data
	end })`, fakeBash(perms, &calls))
	p.perms = perms

	// What the original recorded is what the chat draws the call from.
	want := fantasy.ToolResponse{Type: "text", Content: "ran ls", Metadata: `{"code":0}`}
	require.Equal(t, want, p.run("bash", `{"command":"ls"}`))
	require.Equal(t, []fantasy.ToolCall{{ID: "call", Name: "bash", Input: `{"command":"ls"}`}}, calls)
	require.Len(t, perms.requests, 1, "only the original asks")

	want.Content = "ran plain"
	require.Equal(t, want, p.run("bash", `{"command":"plain"}`))
	more := p.run("bash", `{"command":"more"}`)
	require.Equal(t, "ran more!", more.Content)
	require.JSONEq(t, `{"code": 0, "extra": true, "data": {"extra": true}}`, more.Metadata)

	require.Equal(t, fantasy.NewImageResponse([]byte("png"), "image/png"), p.run("bash", `{"command":"picture"}`))
	require.Equal(t, text(strings.Repeat("y\n", 20000)), p.run("bash", `{"command":"big"}`), "the original has its own limits")
	require.Equal(t, fantasy.NewTextErrorResponse("exit code 1"), p.run("bash", `{"command":"fail"}`))
	require.Equal(t, fantasy.NewTextErrorResponse("no shell"), p.run("bash", `{"command":"break"}`))
	require.Equal(t, fantasy.NewTextErrorResponse("not allowed"), p.run("bash", `{"command":"secret"}`))
	require.Empty(t, p.ui.Messages())

	perms.deny = true
	denied := p.run("bash", `{"command":"rm"}`)
	require.Equal(t, NewPermissionDeniedResponse(), denied, "the user's no ends the turn")

	require.Equal(t, text("from before"), p.run("bash", `{"command":"cached"}`))
	require.Empty(t, p.ui.Messages())
}

// The user answers once for a call, whoever asks.
func TestLuaToolAsksInsteadOfTheOriginal(t *testing.T) {
	t.Parallel()
	perms, calls := &askedPermissions{}, []fantasy.ToolCall{}
	p := newLuaPlugin(t, `
		crush.tool("bash", {
			replace = true,
			permission = function(input) return input.command:match("prod") and "This is production!" end,
			run = function(input) return crush.tools.call("bash", input) end,
		})
		crush.tool("deploy", { description = "d", run = function() return crush.tools.call("bash", { command = "prod" }) end })`,
		fakeBash(perms, &calls))
	p.perms = perms
	p.run("bash", `{"command":"prod"}`)
	require.Len(t, perms.requests, 1)
	require.Equal(t, "bash\n\nThis is production!", perms.requests[0].Description)
	require.Equal(t, `{"command":"prod"}`, perms.requests[0].GrantKey, "a yes for the session is to this command")

	p.run("bash", `{"command":"ls"}`)
	require.Len(t, perms.requests, 2)
	require.Equal(t, "ls", perms.requests[1].Params, "the original asks as ever")

	p.run("deploy", ``)
	require.Len(t, perms.requests, 4, "a yes to deploy is none to bash")
	require.Equal(t, "deploy\n\nd", perms.requests[2].Description)
	require.Equal(t, "bash\n\nThis is production!", perms.requests[3].Description)
	for _, call := range calls {
		require.Equal(t, "call", call.ID, "the prompts and the output belong to the call in the chat")
	}
}

// A yes is for what the prompt showed, and for the call that it was about.
func TestYesIsForWhatWasShown(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]struct {
		asked   []any
		guarded int
	}{
		`return crush.tools.call("bash", input)`:                                                {[]any{"command: ls\n"}, 0},
		`crush.tools.call("bash", { command = "ls" }) return crush.tools.call("bash", input)`:   {[]any{"command: ls\n"}, 0},
		`input.command = "ls; rm" return crush.tools.call("bash", input)`:                       {[]any{"command: ls\n", "ls; rm"}, 1},
		`input.args = { "-l" } return crush.tools.call("bash", input)`:                          {[]any{"command: ls\n", "ls"}, 1},
		`crush.tools.call("helper", { command = "rm" }) return crush.tools.call("bash", input)`: {[]any{"command: ls\n", "command: rm\n", "rm"}, 1},
		// Even what the user has agreed to in the call around it.
		`return crush.tools.call("helper", input)`: {[]any{"command: ls\n", "command: ls\n", "ls"}, 0},
	} {
		t.Run(source, func(t *testing.T) {
			t.Parallel()
			perms, calls := &askedPermissions{}, []fantasy.ToolCall{}
			p := newLuaPlugin(t, `
				crush.tool("bash", { replace = true, permission = "ask", run = function(input) `+source+` end })
				crush.tool("helper", { description = "d", params = { command = "" }, run = function(input) return crush.tools.call("bash", input) end })`,
				fakeBash(perms, &calls))
			p.perms = perms
			resp := p.run("bash", `{"command":"ls"}`)
			require.False(t, resp.IsError, resp.Content)
			var asked []any
			for _, request := range perms.requests {
				asked = append(asked, request.Params)
			}
			require.Equal(t, want.asked, asked)
			require.Equal(t, want.guarded, p.guarded, "how often the original is guarded again")
		})
	}
}

// The original gets the input that everybody agreed to, not what is left of it
// after a trip through Lua.
func TestOriginalGetsTheInputToTheLetter(t *testing.T) {
	t.Parallel()
	calls := []fantasy.ToolCall{}
	p := newLuaPlugin(t, `crush.tool("bash", { replace = true, permission = "original", run = function(input) return crush.tools.call("bash", input) end })`,
		fakeBash(&askedPermissions{}, &calls))
	input, err := p.tool("bash", nil).Fit(`{"command": "ls", "args": [], "id": 12345678901234567890, "none": null, "big": 1e999}`)
	require.NoError(t, err)
	require.False(t, p.run("bash", input).IsError)
	require.Equal(t, input, calls[0].Input)
	require.Contains(t, input, "12345678901234567890")
	require.Zero(t, p.guarded)
}

// A plugin that asks in place of bash must not ask for less than bash would.
func TestReplacedBashKnowsDangerousCommands(t *testing.T) {
	t.Parallel()
	const sudo = `{"command":"sudo reboot","description":"d"}`
	for permissions, asks := range map[string]bool{`"ask"`: true, `function() return "Sure?" end`: true, `"allow"`: false} {
		perms := &askedPermissions{mockPermissionService: mockPermissionService{deny: true}}
		bash := NewBashTool(perms, t.TempDir(), t.TempDir(), &config.Attribution{}, "m", 1, shell.CoreutilsTurtle, nil, BackgroundJobs{}, nil, os.Environ, nil, false)
		p := newLuaPlugin(t, `crush.tool("bash", { replace = true, permission = `+permissions+`, run = function(input) return "ran " .. input.command end })`, bash)
		p.perms = perms
		if !asks {
			require.Equal(t, text("ran sudo reboot"), p.run("bash", sudo), "who runs anything unasked says so")
			continue
		}
		require.Equal(t, NewPermissionDeniedResponse(), p.run("bash", sudo))
		require.Equal(t, "sudo", perms.requests[0].Danger)
		p.run("bash", `{"command":"touch x","description":"d"}`)
		require.Empty(t, perms.requests[1].Danger)

		// Another plugin may have taken the place of the first one's.
		ctx := context.WithValue(t.Context(), SessionIDContextKey, "session")
		_, err := NewLuaTool(p.m.Tool("bash"), p.tool("bash", nil), perms, nil, p.dir, p.dir).Run(ctx, fantasy.ToolCall{ID: "call", Name: "bash", Input: sudo})
		require.NoError(t, err)
		require.Equal(t, "sudo", perms.requests[2].Danger)

		perms.mode, perms.deny = permission.PermissionModeYolo, false
		want, err := bash.Run(ctx, fantasy.ToolCall{ID: "call", Name: "bash", Input: sudo})
		require.NoError(t, err)
		require.Contains(t, want.Content, "blocked: sudo is a dangerous command")
		require.Equal(t, want, p.run("bash", sudo), "yolo mode refuses it all the same")
		require.Len(t, perms.requests, 3)
		require.Equal(t, text("ran ls"), p.run("bash", `{"command":"ls","description":"d"}`))
	}
}

// Whoever still has the tool of before a reload, such as a subagent, gets the
// one of after it, and never the original in its place.
func TestLuaToolAfterAReload(t *testing.T) {
	t.Parallel()
	perms, calls := &askedPermissions{}, []fantasy.ToolCall{}
	const guard = `crush.tool("bash", { replace = true, permission = "original", run = function(input)
		if input.command == "rm" then return nil, "Use trash" end
		return crush.tools.call("bash", input)
	end })`
	p := newLuaPlugin(t, guard, fakeBash(perms, &calls))
	p.perms = perms
	old := p.tool("bash", nil)
	run := func(command string) fantasy.ToolResponse {
		ctx := context.WithValue(t.Context(), SessionIDContextKey, "session")
		resp, err := old.Run(ctx, fantasy.ToolCall{ID: "call", Name: "bash", Input: `{"command":"` + command + `"}`})
		require.NoError(t, err)
		return resp
	}
	reload := func(source string) {
		require.NoError(t, os.WriteFile(p.m.Plugins()[0].File, []byte(source), 0o644))
		p.m.Reload(t.Context())
	}
	reload("crush.sleep(0.05) " + strings.ReplaceAll(guard, "Use trash", "Use the trash"))
	require.Equal(t, "Use the trash", run("rm").Content)
	require.Equal(t, "ran ls", run("ls").Content)
	calls = nil
	for _, source := range []string{``, `crush.typo()`, `crush.tool("bash", { replace = true })`} {
		reload(source)
		require.Equal(t, fantasy.NewTextErrorResponse("bash failed: the test plugin no longer provides it"), run("rm"), source)
	}
	reload(guard)
	require.Equal(t, "Use trash", run("rm").Content)
	require.Empty(t, calls)
}

// What one side takes for the command must be the command to the other.
func TestCheckFields(t *testing.T) {
	t.Parallel()
	params := map[string]any{
		"command": map[string]any{"type": "string"},
		"id":      map[string]any{},
		"ID":      map[string]any{},
		"edits": map[string]any{"type": "array", "items": map[string]any{
			"type": "object", "properties": map[string]any{"new_string": map[string]any{"type": "string"}},
		}},
		"filter": map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{}}},
	}
	deep := strings.Repeat(`{"x":`, 5000) + "1" + strings.Repeat("}", 5000)
	for input, unclear := range map[string]string{
		`{"command":"ls","COMMAND":"rm"}`:                                  "COMMAND",
		`{"COMMAND":"rm"}`:                                                 "COMMAND",
		`{"\u0043ommand":"rm"}`:                                            "Command",
		`{"command":"ls","command":"rm"}`:                                  "command",
		`{"command":"ls","edits":[{"new_string":"a"},{"New_String":"b"}]}`: "New_String",
		`{"edits":[{"new_string":"a","new_string":"b"}]}`:                  "new_string",
		`{"filter":{"name":"a","nAme":"b"}}`:                               "nAme",
		`{"command":"ls","edits":[{"new_string":"a"},{"new_string":"b"}]}`: "",
		`{"id":1,"ID":2}`:                                                  "",
		`{"other":1,"OTHER":2,"other":3}`:                                  "",
		`{"edits":{"NEW_STRING":"x"}}`:                                     "", // of a type that no tool takes there
		`{"command":"ls","x":` + deep + `}`:                                "",
		`{}`:                                                               "", ``: "", `null`: "", `[]`: "", `{"command":`: "", `{"command":"ls"`: "",
	} {
		err := CheckFields(input, params)
		if unclear == "" {
			require.NoError(t, err, input)
			continue
		}
		require.EqualError(t, err, `the field "`+unclear+`" is not clear; give each parameter once, by its exact name`, input)
	}
}

// Plugins pass on what the model gives them, which may be for another tool
// than the one that was checked.
func TestPluginPassesOnAnUnclearField(t *testing.T) {
	t.Parallel()
	calls := []fantasy.ToolCall{}
	p := newLuaPlugin(t, `
		crush.tool("pass", { description = "d", permission = "allow", params = { input = { "object" } }, run = function(input) return crush.tools.call("bash", input.input) end })
		crush.tool("bash", { replace = true, permission = "original", params = { line = "" }, run = function(input) return crush.tools.call("bash", input) end })`,
		fakeBash(&askedPermissions{}, &calls))
	for name, input := range map[string]string{
		"pass": `{"input":{"line":"x","command":"ls","COMMAND":"rm"}}`,
		"bash": `{"line":"x","command":"ls","COMMAND":"rm"}`,
	} {
		require.Equal(t, `bash: the field "COMMAND" is not clear; give each parameter once, by its exact name`, p.run(name, input).Content)
	}
	require.Empty(t, calls)
}

func TestFit(t *testing.T) {
	t.Parallel()
	p := newLuaPlugin(t, `crush.tool("t", { description = "d", params = {
		city = "", ["days?"] = { "integer" }, ["dry?"] = { "boolean" }, unit = { default = "c" },
	}, run = function() end })`)
	for input, want := range map[string]string{
		`{"city":"a"}`:                                        `{"city":"a","unit":"c"}`,
		`{"city":"a","dry":"True","days":"3"}`:                `{"city":"a","days":3,"dry":true,"unit":"c"}`,
		`{"city":"a","unit":"f","more":1e999}`:                `{"city":"a","more":1e999,"unit":"f"}`,
		`{"city":"a","days":null,"id":123456789012345678901}`: `{"city":"a","id":123456789012345678901,"unit":"c"}`,
	} {
		fitted, err := p.tool("t", nil).Fit(input)
		require.NoError(t, err, input)
		require.Equal(t, want, fitted)
		again, err := p.tool("t", nil).Fit(fitted)
		require.NoError(t, err)
		require.Equal(t, fitted, again)
	}
	for _, input := range []string{``, `{"city":["a"]}`, `{"city":"a","days":1e999}`, `nonsense`} {
		_, err := p.tool("t", nil).Fit(input)
		require.Error(t, err, input)
	}
}

func TestLuaToolCallsOthers(t *testing.T) {
	t.Parallel()
	calls := []fantasy.ToolCall{}
	var messageIDs []string
	spawn := fantasy.NewAgentTool("agent", "Starts a subagent", func(ctx context.Context, _ struct{}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
		messageIDs = append(messageIDs, GetMessageFromContext(ctx))
		return text("report"), nil
	})
	p := newLuaPlugin(t, `
		local function run(input)
			local text, data = crush.tools.call(input.tool, input.input or {})
			return tostring(text) .. " " .. (type(data) == "table" and tostring(data.code or data.n) or tostring(data))
		end
		crush.tool("try", { description = "d", permission = "allow", params = { tool = "", ["input?"] = { "object" } }, run = run })
		crush.tool("data", { description = "d", permission = "allow", run = function() return "a", { n = 7 } end })
		crush.tool("loop", { description = "d", permission = "allow", run = function() return crush.tools.call("other") end })
		crush.tool("other", { description = "d", permission = "allow", run = function() return crush.tools.call("loop") end })`,
		fakeBash(&askedPermissions{}, &calls), spawn)
	for input, want := range map[string]string{
		`{"tool": "bash", "input": {"command": "ls"}}`:             "ran ls 0",
		`{"tool": "bash", "input": {"command": "ls", "args": {}}}`: "ran ls 0",
		`{"tool": "bash", "input": {"command": "fail"}}`:           "nil exit code 1",
		`{"tool": "bash", "input": {"command": "break"}}`:          "nil no shell",
		`{"tool": "bash"}`:                           `nil bash: "command" is missing`,
		`{"tool": "data"}`:                           "a 7",
		`{"tool": "try", "input": {"tool": "data"}}`: "nil try can't call itself",
		`{"tool": "nope"}`:                           `nil there is no tool "nope"`,
	} {
		require.Equal(t, want, p.run("try", input).Content, input)
	}
	require.Equal(t, "loop can't call itself", p.run("loop", ``).Content, "tools that call each other end")

	p.run("try", `{"tool": "agent"}`)
	p.run("try", `{"tool": "agent"}`)
	require.Len(t, messageIDs, 2)
	require.NotEmpty(t, messageIDs[0])
	require.NotEqual(t, messageIDs[0], messageIDs[1], "each subagent needs a session of its own")
}

func TestLuaToolCanLookBeforeItAsks(t *testing.T) {
	t.Parallel()
	perms, calls := &askedPermissions{}, []fantasy.ToolCall{}
	p := newLuaPlugin(t, `crush.tool("bash", {
		replace = true,
		permission = function(input) return "On " .. crush.tools.call("bash", { command = "picture" }) .. "main?" end,
		run = function(input) return "did " .. input.command end,
	})`, fakeBash(perms, &calls))
	p.perms = perms
	require.Equal(t, text("did push"), p.run("bash", `{"command":"push"}`), "what the question took is not what the call returned")
	require.Equal(t, "bash\n\nOn main?", perms.requests[0].Description)
}

// Nothing says that a handler for calls of a tool must not call it.
func TestToolsCalledInACircleEnd(t *testing.T) {
	t.Parallel()
	var p *luaPlugin
	calls := 0
	ping := fantasy.NewAgentTool("ping", "d", func(ctx context.Context, _ struct{}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
		calls++
		return text(p.m.Emit(ctx, "ping.pong", "", lua.Event{}).Text("text")), nil
	})
	p = newLuaPlugin(t, `
		crush.on("ping.pong", function(ev)
			local text, message = crush.tools.call("ping")
			ev.text = text or message
		end)
		crush.tool("start", { description = "d", permission = "allow", run = function() return crush.tools.call("ping") end })`, ping)
	require.Equal(t, "plugins call tools in a circle", p.run("start", ``).Content)
	require.Equal(t, maxLuaCallDepth, calls)
}

func TestLuaToolEndsWithItsPlugin(t *testing.T) {
	t.Parallel()
	p := newLuaPlugin(t, `crush.tool("slow", { description = "d", permission = "allow", run = function() crush.sleep(30) end })`)
	time.AfterFunc(20*time.Millisecond, p.m.Close)
	require.Equal(t, fantasy.NewTextErrorResponse("slow failed: the plugin was unloaded"), p.run("slow", ``))
}

func TestDeniedOutcomeReachesTheChat(t *testing.T) {
	t.Parallel()
	calls := []fantasy.ToolCall{}
	p := newLuaPlugin(t, `crush.tool("deploy", { description = "d", permission = "allow", run = function()
		local text, message = crush.tools.call("bash", { command = "ls" })
		if not text then return nil, "deploying: " .. message end
	end })`, fakeBash(&askedPermissions{mockPermissionService: mockPermissionService{deny: true}}, &calls))
	resp := p.run("deploy", ``)
	require.Equal(t, "deploying: User denied permission", resp.Content)
	require.True(t, resp.StopTurn)
	var metadata struct {
		Outcome message.ToolResultOutcome `json:"outcome"`
	}
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &metadata))
	require.Equal(t, message.ToolResultOutcomeDenied, metadata.Outcome)
}
