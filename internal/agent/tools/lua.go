package tools

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"time"

	"charm.land/fantasy"
	"charm.land/fantasy/schema"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/filepathext"
	"github.com/charmbracelet/crush/internal/home"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/google/uuid"
)

const (
	// maxLuaImageSize is the largest picture a plugin can show the model, as
	// for attachments. Providers turn down a larger one with every later
	// request.
	maxLuaImageSize = 5 << 20

	// maxLuaCallDepth ends plugins that call tools in a circle, such as from
	// a handler for calls of the same tool.
	maxLuaCallDepth = 16
)

var errImageTooLarge = fmt.Errorf("it is larger than %d MB", maxLuaImageSize>>20)

// LuaTool is an agent tool that a Lua plugin implements. It shows its calls
// and asks for permission the way a [CustomTool] does.
type LuaTool struct {
	*CustomTool
	tool *lua.Tool
	// original is the tool this one took the place of, if any.
	original fantasy.AgentTool
	parallel bool
	progress pubsub.Publisher[ToolProgress]
	// properties and required are what the input is checked against.
	properties map[string]any
	required   []string
}

// NewLuaTool returns the agent tool for one a plugin registered. original is
// the tool it takes the place of, or nil.
func NewLuaTool(tool *lua.Tool, original fantasy.AgentTool, permissions permission.Service, progress pubsub.Publisher[ToolProgress], wd, spillDir string) *LuaTool {
	t := &LuaTool{tool: tool, original: original, progress: progress}
	t.properties, t.required = lua.SchemaFields(tool.Schema)
	cfg := LuaToolConfig(tool)
	if original != nil {
		info := original.Info()
		// Lua code never runs next to other Lua code of its plugin, so a
		// replacement is as safe to run in parallel as what it calls.
		t.parallel = info.Parallel
		cfg.Description = cmp.Or(cfg.Description, info.Description)
		if tool.Schema == nil {
			t.properties, t.required = info.Parameters, info.Required
			cfg.Schema, cfg.Required = map[string]any{"properties": info.Parameters}, info.Required
		}
	}
	// Every request adapts the schema to what providers accept, in place.
	// Do it here, to a copy, so that sessions don't do it at the same time.
	budget := maxInlineNodes
	cfg.Schema, _ = inlineRefs(cfg.Schema, cfg.Schema, nil, &budget).(map[string]any)
	schema.Normalize(cfg.Schema)
	t.CustomTool = NewCustomTool(tool.Name, cfg, permissions, wd, spillDir, nil)
	return t
}

// LuaToolConfig describes a plugin's tool as a custom tool, whose calls the
// chat knows how to show.
func LuaToolConfig(tool *lua.Tool) config.CustomToolConfig {
	properties, required := lua.SchemaFields(tool.Schema)
	return config.CustomToolConfig{
		Description: tool.Description,
		Schema:      tool.Schema,
		Required:    required,
		Title:       displayTemplate(tool.Title, properties),
		Summary:     displayTemplate(tool.Summary, properties),
	}
}

// displayTemplate turns a title or summary such as "in {city}" into the
// template that a custom tool has for it.
func displayTemplate(text string, properties map[string]any) string {
	var b strings.Builder
	end := 0
	for _, m := range lua.ToolPlaceholder.FindAllStringSubmatchIndex(text, -1) {
		name := text[m[2]:m[3]]
		param, _ := properties[name].(map[string]any)
		fmt.Fprintf(&b, "{{%q}}{{or (index . %q) %q}}", text[end:m[0]], name, valueText(param["default"]))
		end = m[1]
	}
	if end < len(text) {
		fmt.Fprintf(&b, "{{%q}}", text[end:])
	}
	return b.String()
}

// Info implements [fantasy.AgentTool].
func (t *LuaTool) Info() fantasy.ToolInfo {
	info := t.CustomTool.Info()
	info.Parallel = t.parallel
	return info
}

// MCP returns the server whose tool this one took the place of, or "", so
// that sessions without the server don't get it.
func (t *LuaTool) MCP() string {
	if tool, ok := t.original.(interface{ MCP() string }); ok {
		return tool.MCP()
	}
	return ""
}

// risk implements [riskyTool].
func (t *LuaTool) risk(ctx context.Context, input string) (danger, refusal string) {
	if original, ok := t.original.(riskyTool); ok {
		return original.risk(ctx, input)
	}
	return "", ""
}

type (
	luaCallKey  struct{} // *luaCall in progress
	luaDepthKey struct{} // how many calls of plugins the call is within
)

// luaCall is a running call of a [LuaTool]. The calls of other tools that the
// plugin makes meanwhile are part of it.
type luaCall struct {
	id      string
	session string
	tool    *LuaTool
	// input is what the plugin got, which is what hooks, plugins and the user
	// agreed to, with defaults.
	input json.RawMessage
	// outer is the call that this one was made from, if any.
	outer *luaCall
	// original is what the tool's original returned last, if it was called.
	original *fantasy.ToolResponse
	// stopped is what a tool returned that ended the turn, such as when the
	// user turned it down.
	stopped *fantasy.ToolResponse
}

// luaCallOf returns the call that ctx is part of, or nil. A subagent is not part
// of the call that started it, though that may wait for it.
func luaCallOf(ctx context.Context) *luaCall {
	call, _ := ctx.Value(luaCallKey{}).(*luaCall)
	if call == nil || call.session != GetSessionFromContext(ctx) {
		return nil
	}
	return call
}

// Fit returns the input of a call the way the plugin gets it, which is what
// guards have to see: with defaults, and values of the types they have to be.
func (t *LuaTool) Fit(input string) (string, error) {
	fields, err := lua.ParseInput(input)
	if err == nil {
		err = lua.FitInput(t.properties, t.required, fields)
	}
	if err != nil {
		return "", err
	}
	fitted, err := json.Marshal(fields)
	return string(fitted), err
}

// CheckFields returns an error if the input of a call has a field that is not
// the same to a guard as to the tool: Go takes COMMAND for command, and the
// last of two, but a guard looks for command, or at the first. Such a field is
// a mistake of the model, or worse. params are the parameters of the tool.
func CheckFields(input string, params map[string]any) error {
	if name := unclearField([]byte(input), map[string]any{"properties": params}); name != "" {
		return fmt.Errorf("the field %q is not clear; give each parameter once, by its exact name", name)
	}
	return nil
}

func unclearField(input []byte, schema map[string]any) string {
	var list []json.RawMessage
	if items, ok := schema["items"].(map[string]any); ok && json.Unmarshal(input, &list) == nil {
		for _, item := range list {
			if name := unclearField(item, items); name != "" {
				return name
			}
		}
		return ""
	}
	params, _ := schema["properties"].(map[string]any)
	decoder := json.NewDecoder(bytes.NewReader(input))
	if start, _ := decoder.Token(); start != json.Delim('{') {
		return ""
	}
	seen := make(map[string]bool)
	for decoder.More() {
		key, _ := decoder.Token()
		var value json.RawMessage
		if decoder.Decode(&value) != nil {
			return "" // No tool takes what is not JSON.
		}
		name, _ := key.(string)
		param, known := params[name]
		if known && seen[name] {
			return name
		}
		seen[name] = true
		for other := range params {
			if !known && strings.EqualFold(name, other) {
				return name
			}
		}
		if inner, ok := param.(map[string]any); ok {
			if name := unclearField(value, inner); name != "" {
				return name
			}
		}
	}
	return ""
}

// Run implements [fantasy.AgentTool].
func (t *LuaTool) Run(ctx context.Context, params fantasy.ToolCall) (fantasy.ToolResponse, error) {
	sessionID := GetSessionFromContext(ctx)
	if sessionID == "" {
		return fantasy.ToolResponse{}, errors.New("session ID is required for running a plugin's tool")
	}

	tool, done := t.tool.Current(ctx)
	defer done()
	if tool == nil {
		// Nor does the tool run that it took the place of: that may be what
		// the plugin was there to guard.
		return fantasy.NewTextErrorResponse(fmt.Sprintf("%s failed: the %s plugin no longer provides it", t.name, t.tool.Plugin())), nil
	}
	if tool != t.tool {
		t = NewLuaTool(tool, t.original, t.permissions, t.progress, t.workingDir, t.spillDir)
	}

	fitted, err := t.Fit(params.Input)
	if err != nil {
		return fantasy.NewTextErrorResponse(fmt.Sprintf("%s: %s", t.name, err)), nil
	}
	input, err := lua.ParseInput(fitted)
	if err != nil {
		return fantasy.ToolResponse{}, err
	}

	outer := luaCallOf(ctx)
	newCall := func() *luaCall {
		return &luaCall{id: params.ID, session: sessionID, tool: t, input: json.RawMessage(fitted), outer: outer}
	}
	ask, question, err := t.tool.Asks(context.WithValue(ctx, luaCallKey{}, newCall()), sessionID, input)
	if err != nil {
		return fantasy.NewTextErrorResponse(fmt.Sprintf("%s failed: %s", t.name, err)), nil
	}
	if ask {
		danger, refusal := t.risk(ctx, fitted)
		if refusal != "" && t.permissions.PermissionMode().RefusesDangerous() {
			return fantasy.NewTextErrorResponse(refusal), nil
		}
		grant := question
		if t.tool.Replace {
			// "Allow for this session" may have been about one command.
			grant = fitted
		}
		ok, err := t.permissions.Request(ctx, permission.CreatePermissionRequest{
			SessionID:   sessionID,
			ToolCallID:  params.ID,
			Path:        t.workingDir,
			ToolName:    t.name,
			Action:      "execute",
			Description: printable(strings.TrimSpace(t.headline("execute", fitted) + "\n\n" + cmp.Or(question, t.tool.Description))),
			Params:      printable(t.permissionDetails("execute", input, "")),
			Danger:      danger,
			GrantKey:    grant,
		})
		if err != nil {
			return fantasy.ToolResponse{}, err
		}
		if !ok {
			return NewPermissionDeniedResponse(), nil
		}
		// If the original now runs with this input, the user has already
		// agreed to it.
		ctx = permission.WithHookApproval(ctx, params.ID)
	}

	call := newCall()
	progress := pacedProgress{reporter: newProgressReporter(ctx, t.progress, sessionID, params.ID)}
	result, err := t.tool.Run(context.WithValue(ctx, luaCallKey{}, call), lua.ToolCall{
		ID:       params.ID,
		Session:  sessionID,
		Input:    input,
		Progress: progress.show,
	})
	if err != nil {
		result = lua.ToolResult{Text: fmt.Sprintf("%s failed: %s", t.name, err), Failed: true}
	}
	return t.respond(ctx, call, result), nil
}

// respond turns what the plugin returned into the response to the call.
func (t *LuaTool) respond(ctx context.Context, call *luaCall, result lua.ToolResult) fantasy.ToolResponse {
	text := strings.ToValidUTF8(result.Text, "\uFFFD")
	resp := fantasy.NewTextResponse("")
	switch {
	case result.Failed && call.stopped != nil:
		// The turn ends as if it had been this call that the user turned
		// down.
		resp = *call.stopped
	case call.original != nil && call.original.IsError == result.Failed:
		// The chat draws the call from what the original recorded.
		resp = *call.original
	}
	// The original has limits of its own.
	if text != resp.Content {
		text = TruncateOutput(ctx, text, t.spillDir)
	}

	if result.Image != nil && !result.Failed {
		image := t.image(ctx, *result.Image, text)
		image.Metadata, image.StopTurn = resp.Metadata, resp.StopTurn
		resp, text = image, image.Content
		result.Failed = image.IsError
	}
	if text == "" && len(resp.Data) == 0 {
		text = "(no output)"
	}
	resp.Content, resp.IsError = text, result.Failed
	resp.StopTurn = resp.StopTurn || result.Stop

	var data any
	_ = json.Unmarshal(result.Data, &data)
	// What the original returned is there already.
	if data != nil && !reflect.DeepEqual(data, luaData(resp.Metadata)) {
		var fields map[string]json.RawMessage
		_ = json.Unmarshal([]byte(resp.Metadata), &fields)
		if fields == nil {
			fields = make(map[string]json.RawMessage)
		}
		if t.tool.Replace {
			// The chat looks for what the original would have recorded, such
			// as both versions of an edited file.
			_ = json.Unmarshal(result.Data, &fields)
		}
		fields["data"] = result.Data
		metadata, _ := json.Marshal(fields)
		resp.Metadata = string(metadata)
	}
	return resp
}

// image returns the response with a picture from the plugin and the text that
// goes with it.
func (t *LuaTool) image(ctx context.Context, image lua.ToolImage, text string) fantasy.ToolResponse {
	var err error
	if image.Path != "" {
		image.Data, err = t.readImage(image.Path)
	} else if len(image.Data) > maxLuaImageSize {
		err = errImageTooLarge
	}
	if err == nil {
		resp := imageResponse(image.Data, image.Type)
		if !resp.IsError {
			return mcpToolResponse(ctx, mcp.ToolResult{Type: "image", Content: text, Data: resp.Data, MediaType: resp.MediaType})
		}
		err = errors.New(resp.Content)
	}
	return fantasy.NewTextErrorResponse(fmt.Sprintf("%s failed to show an image: %s", t.name, err))
}

func (t *LuaTool) readImage(path string) ([]byte, error) {
	full := filepathext.SmartJoin(t.workingDir, home.Long(path))
	info, err := os.Stat(full)
	switch {
	case err != nil:
		return nil, err
	case !info.Mode().IsRegular():
		return nil, fmt.Errorf("%s is not a file", path)
	case info.Size() > maxLuaImageSize:
		return nil, errImageTooLarge
	}
	return os.ReadFile(full)
}

// CallFromLua runs a tool for a plugin as the model would. What a tool of the
// plugin calls while it runs is part of its own call, which is where the
// permission prompts and the live output show. find returns the tool, unless
// a tool calls its own name, by which it reaches the one it took the place
// of. guard then has that one run through the hooks and the plugins, for an
// input that they have not seen because the given plugin changed it.
func CallFromLua(ctx context.Context, call lua.CallTool, find func(ctx context.Context) (fantasy.AgentTool, error), guard func(original fantasy.AgentTool, plugin string) fantasy.AgentTool) (lua.ToolOutput, error) {
	depth, _ := ctx.Value(luaDepthKey{}).(int)
	if depth == maxLuaCallDepth {
		return lua.ToolOutput{}, errors.New("plugins call tools in a circle")
	}
	ctx = context.WithValue(ctx, luaDepthKey{}, depth+1)

	current := luaCallOf(ctx)
	// replaced is the call around this one that took the place of the tool.
	replaced := current
	for replaced != nil && replaced.tool.name != call.Name {
		replaced = replaced.outer
	}
	var tool fantasy.AgentTool
	if replaced != nil {
		if tool = replaced.tool.original; tool == nil {
			return lua.ToolOutput{}, fmt.Errorf("%s can't call itself", call.Name)
		}
	} else {
		var err error
		if tool, err = find(ctx); err != nil {
			return lua.ToolOutput{}, err
		}
	}

	info := tool.Info()
	// MCP servers check their input themselves.
	if !strings.HasPrefix(call.Name, "mcp_") {
		if err := lua.FitInput(info.Parameters, info.Required, call.Input); err != nil {
			return lua.ToolOutput{}, fmt.Errorf("%s: %w", call.Name, err)
		}
	}
	var input json.RawMessage
	same := replaced != nil && lua.Same(replaced.input, call.Input)
	if same {
		// To the letter, as Lua has no large numbers, nor empty lists.
		input = replaced.input
	} else {
		var err error
		if input, err = json.Marshal(call.Input); err != nil {
			return lua.ToolOutput{}, fmt.Errorf("%s: %w", call.Name, err)
		}
		if replaced != nil {
			tool = guard(tool, replaced.tool.tool.Plugin())
		}
	}
	if err := CheckFields(string(input), info.Parameters); err != nil {
		return lua.ToolOutput{}, fmt.Errorf("%s: %w", call.Name, err)
	}
	if !same || replaced != current {
		// An answer to the call around this one, or to another input, is not
		// one to this.
		ctx = permission.WithHookApproval(ctx, "")
	}

	id := uuid.NewString()
	// The session of a subagent is named after the message and the call that
	// started it, and one call may start several.
	ctx = context.WithValue(ctx, MessageIDContextKey, id)
	if current != nil {
		id = current.id
	}
	resp, err := tool.Run(ctx, fantasy.ToolCall{ID: id, Name: call.Name, Input: string(input)})
	if err != nil {
		return lua.ToolOutput{}, err
	}
	if current != nil {
		if replaced == current {
			current.original = &resp
		}
		if resp.IsError && resp.StopTurn {
			current.stopped = &resp
		}
	}
	return lua.ToolOutput{Text: resp.Content, Data: luaData(resp.Metadata), Failed: resp.IsError}, nil
}

// luaData is what a tool recorded about a call as plugins see it: the data
// that a plugin's tool returned, or the metadata of any other.
func luaData(metadata string) any {
	var fields map[string]any
	if json.Unmarshal([]byte(metadata), &fields) != nil {
		return nil
	}
	if data, ok := fields["data"]; ok {
		return data
	}
	// What hooks did is no business of the tool.
	delete(fields, "hook")
	if len(fields) == 0 {
		return nil
	}
	return fields
}

// pacedProgress shows the latest text of a call, no more often than the
// output of a command is updated.
type pacedProgress struct {
	reporter *progressReporter

	mu      sync.Mutex
	text    string
	last    time.Time
	waiting bool
}

func (p *pacedProgress) show(text string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.text = strings.ToValidUTF8(text, "\uFFFD")
	if !p.waiting {
		p.waiting = true
		time.AfterFunc(progressPollInterval-time.Since(p.last), p.publish)
	}
}

func (p *pacedProgress) publish() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.waiting, p.last = false, time.Now()
	p.reporter.publishOutput("", p.text, "")
}
