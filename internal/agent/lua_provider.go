package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"charm.land/fantasy"
	"charm.land/fantasy/object"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/google/uuid"
)

// luaName is the key of what Crush and the models of Lua plugins tell each
// other in a call's options and a reply's metadata.
const luaName = string(config.TypeLua)

// luaProvider is a provider that a Lua plugin serves.
type luaProvider struct {
	c        *coordinator
	id       string
	subAgent bool
}

var _ fantasy.Provider = luaProvider{}

// Name implements [fantasy.Provider].
func (p luaProvider) Name() string { return p.id }

// LanguageModel implements [fantasy.Provider].
func (p luaProvider) LanguageModel(_ context.Context, model string) (fantasy.LanguageModel, error) {
	return luaModel{luaProvider: p, model: model}, nil
}

// luaModel is one of its models. It looks the provider up for every request,
// so a reloaded plugin takes over at once.
type luaModel struct {
	luaProvider
	model string
}

var _ fantasy.LanguageModel = luaModel{}

// Provider implements [fantasy.LanguageModel].
func (m luaModel) Provider() string { return m.id }

// Model implements [fantasy.LanguageModel].
func (m luaModel) Model() string { return m.model }

type luaModelsKey struct{}

// Stream implements [fantasy.LanguageModel].
func (m luaModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	plugins := m.c.cfg.Plugins()
	// A reload brings the provider back, or else a start handler does.
	plugins.Settle(ctx)
	provider := plugins.Provider(m.id)
	if provider == nil {
		plugins.AwaitStart(ctx)
		provider = plugins.Provider(m.id)
	}
	if provider == nil {
		return nil, &fantasy.ProviderError{
			Title:   "Plugin not loaded",
			Message: fmt.Sprintf("No plugin serves %q at the moment. Load it again or choose another model.", m.id),
		}
	}
	// The plugin's code can ask models too, and ctx reaches those requests.
	name := m.id + "/" + m.model
	answering, _ := ctx.Value(luaModelsKey{}).([]string)
	if slices.Contains(answering, name) {
		return nil, &fantasy.ProviderError{
			Title:   "Plugin asked itself",
			Message: fmt.Sprintf("Answering a request to %s took another request to it, which would never end. Its plugin has to use another model there.", name),
		}
	}
	ctx = context.WithValue(ctx, luaModelsKey{}, append(slices.Clip(answering), name))

	if provider.Routes() {
		return m.route(ctx, provider, call)
	}
	return runLuaModel(ctx, provider, luaRequest(ctx, m.model, call)), nil
}

// Generate implements [fantasy.LanguageModel].
func (m luaModel) Generate(ctx context.Context, call fantasy.Call) (*fantasy.Response, error) {
	stream, err := m.Stream(ctx, call)
	if err != nil {
		return nil, err
	}
	var text, thinking strings.Builder
	var calls, content fantasy.ResponseContent
	response := &fantasy.Response{}
	for part := range stream {
		switch part.Type {
		case fantasy.StreamPartTypeReasoningDelta:
			thinking.WriteString(part.Delta)
		case fantasy.StreamPartTypeTextDelta:
			text.WriteString(part.Delta)
		case fantasy.StreamPartTypeToolCall:
			calls = append(calls, fantasy.ToolCallContent{ToolCallID: part.ID, ToolName: part.ToolCallName, Input: part.ToolCallInput})
		case fantasy.StreamPartTypeFinish:
			response.FinishReason, response.Usage, response.ProviderMetadata = part.FinishReason, part.Usage, part.ProviderMetadata
		case fantasy.StreamPartTypeError:
			return nil, part.Error
		}
	}
	if thinking.Len() > 0 {
		content = append(content, fantasy.ReasoningContent{Text: thinking.String()})
	}
	if text.Len() > 0 {
		content = append(content, fantasy.TextContent{Text: text.String()})
	}
	response.Content = append(content, calls...)
	return response, nil
}

// GenerateObject implements [fantasy.LanguageModel].
func (m luaModel) GenerateObject(ctx context.Context, call fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
	return object.GenerateWithText(ctx, m, call)
}

// StreamObject implements [fantasy.LanguageModel].
func (m luaModel) StreamObject(ctx context.Context, call fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	return object.StreamWithText(ctx, m, call)
}

// runLuaModel streams the reply that a plugin's run function writes.
func runLuaModel(ctx context.Context, provider *lua.Provider, request lua.ModelRequest) fantasy.StreamResponse {
	return func(yield func(fantasy.StreamPart) bool) {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		reply := &luaReply{parts: make(chan fantasy.StreamPart), over: ctx.Done()}
		done := make(chan error, 1)
		go func() { done <- provider.Run(ctx, request, reply) }()
		for {
			select {
			case part := <-reply.parts:
				if !yield(part) {
					return
				}
			case err := <-done:
				if err != nil {
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: luaError(err)})
					return
				}
				cancel()
				for _, part := range reply.finish() {
					if !yield(part) {
						return
					}
				}
				return
			}
		}
	}
}

// luaError makes a plugin's failure one of the provider, which is shown to the
// user and tried again only if the plugin wants that.
func luaError(err error) error {
	failed, ok := errors.AsType[*lua.ModelError](err)
	if !ok {
		return err
	}
	return &fantasy.ProviderError{
		Title:          "Plugin " + failed.Plugin + " failed",
		Message:        failed.Message,
		TransientError: failed.Retry,
	}
}

var errLuaReplyOver = errors.New("the reply is over, so nothing can be added to it")

// luaBlock is a kind of text in a stream.
type luaBlock struct{ start, delta, end fantasy.StreamPartType }

var (
	luaText     = luaBlock{fantasy.StreamPartTypeTextStart, fantasy.StreamPartTypeTextDelta, fantasy.StreamPartTypeTextEnd}
	luaThinking = luaBlock{fantasy.StreamPartTypeReasoningStart, fantasy.StreamPartTypeReasoningDelta, fantasy.StreamPartTypeReasoningEnd}
)

// luaReply turns what a plugin's run function sends into the parts of a
// stream.
type luaReply struct {
	parts chan fantasy.StreamPart
	over  <-chan struct{} // closed once nobody takes parts anymore

	mu      sync.Mutex
	block   luaBlock // the one being written, zero for none
	blocks  int
	partial string // the start of a character that the next chunk completes
	called  bool   // a tool was called
	usage   lua.ModelUsage
}

var _ lua.ModelReply = (*luaReply)(nil)

// Text implements [lua.ModelReply].
func (r *luaReply) Text(ctx context.Context, chunk string) error {
	return r.write(ctx, luaText, chunk)
}

// Thinking implements [lua.ModelReply].
func (r *luaReply) Thinking(ctx context.Context, chunk string) error {
	return r.write(ctx, luaThinking, chunk)
}

func (r *luaReply) write(ctx context.Context, block luaBlock, chunk string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if chunk == "" {
		return nil
	}
	var parts []fantasy.StreamPart
	if r.block != block {
		parts = r.endBlock()
		r.block = block
		r.blocks++
		parts = append(parts, fantasy.StreamPart{Type: block.start, ID: strconv.Itoa(r.blocks)})
	}
	// Plugins pass on chunks as they arrive, and those can end anywhere.
	chunk, r.partial = splitPartialRune(r.partial + chunk)
	if chunk != "" {
		parts = append(parts, r.delta(chunk))
	}
	return r.send(ctx, parts)
}

func (r *luaReply) delta(chunk string) fantasy.StreamPart {
	return fantasy.StreamPart{
		Type:  r.block.delta,
		ID:    strconv.Itoa(r.blocks),
		Delta: strings.ToValidUTF8(chunk, string(utf8.RuneError)),
	}
}

// endBlock returns the parts that end the text being written.
func (r *luaReply) endBlock() []fantasy.StreamPart {
	if r.block == (luaBlock{}) {
		return nil
	}
	var parts []fantasy.StreamPart
	if r.partial != "" {
		parts = append(parts, r.delta(r.partial))
	}
	parts = append(parts, fantasy.StreamPart{Type: r.block.end, ID: strconv.Itoa(r.blocks)})
	r.block, r.partial = luaBlock{}, ""
	return parts
}

// Tool implements [lua.ModelReply].
func (r *luaReply) Tool(ctx context.Context, name string, input json.RawMessage) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.called = true
	id := "call_" + uuid.NewString()
	return r.send(ctx, append(
		r.endBlock(),
		fantasy.StreamPart{Type: fantasy.StreamPartTypeToolInputStart, ID: id, ToolCallName: name},
		fantasy.StreamPart{Type: fantasy.StreamPartTypeToolInputDelta, ID: id, Delta: string(input)},
		fantasy.StreamPart{Type: fantasy.StreamPartTypeToolInputEnd, ID: id},
		fantasy.StreamPart{Type: fantasy.StreamPartTypeToolCall, ID: id, ToolCallName: name, ToolCallInput: string(input)},
	))
}

// Usage implements [lua.ModelReply]. The last one counts.
func (r *luaReply) Usage(_ context.Context, usage lua.ModelUsage) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.usage = usage
	return nil
}

func (r *luaReply) send(ctx context.Context, parts []fantasy.StreamPart) error {
	for _, part := range parts {
		select {
		case r.parts <- part:
		case <-r.over:
			return errLuaReplyOver
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	}
	return nil
}

// finish returns the parts that end the reply.
func (r *luaReply) finish() []fantasy.StreamPart {
	r.mu.Lock()
	defer r.mu.Unlock()
	finish := fantasy.StreamPart{
		Type:         fantasy.StreamPartTypeFinish,
		FinishReason: fantasy.FinishReasonStop,
		Usage: fantasy.Usage{
			InputTokens:     max(r.usage.Input-r.usage.Cached, 0),
			CacheReadTokens: r.usage.Cached,
			OutputTokens:    r.usage.Output,
			TotalTokens:     r.usage.Input + r.usage.Output,
		},
	}
	if r.called {
		finish.FinishReason = fantasy.FinishReasonToolCalls
	}
	if r.usage.Cost != nil {
		finish.ProviderMetadata = fantasy.ProviderMetadata{luaName: luaMetadata{cost: r.usage.Cost}}
	}
	return append(r.endBlock(), finish)
}

// splitPartialRune splits off the last character of s if its end is missing.
func splitPartialRune(s string) (whole, partial string) {
	for i := len(s) - 1; i >= 0 && i >= len(s)-utf8.UTFMax; i-- {
		if utf8.RuneStart(s[i]) {
			if !utf8.FullRuneInString(s[i:]) {
				return s[:i], s[i:]
			}
			break
		}
	}
	return s, ""
}

// luaRequest is a call as plugins see it.
func luaRequest(ctx context.Context, model string, call fantasy.Call) lua.ModelRequest {
	request := lua.ModelRequest{
		Model:       model,
		Messages:    []lua.ModelMessage{},
		Tools:       []lua.ModelTool{},
		Temperature: call.Temperature,
		Session:     tools.GetSessionFromContext(ctx),
	}
	if call.MaxOutputTokens != nil {
		request.MaxTokens = *call.MaxOutputTokens
	}
	if options, ok := call.ProviderOptions[luaName].(luaOptions); ok {
		request.Effort = options.effort
	}
	var system []string
	for _, msg := range call.Prompt {
		switch msg.Role {
		case fantasy.MessageRoleSystem:
			system = append(system, luaMessage(msg).Text)
		case fantasy.MessageRoleTool:
			for _, part := range msg.Content {
				if result, ok := fantasy.AsMessagePart[fantasy.ToolResultPart](part); ok {
					request.Messages = append(request.Messages, luaToolMessage(result))
				}
			}
		default:
			request.Messages = append(request.Messages, luaMessage(msg))
		}
	}
	request.System = strings.Join(system, "\n\n")
	for _, tool := range call.Tools {
		if tool, ok := tool.(fantasy.FunctionTool); ok {
			request.Tools = append(request.Tools, lua.ModelTool{Name: tool.Name, Description: tool.Description, Schema: tool.InputSchema})
		}
	}
	return request
}

func luaMessage(msg fantasy.Message) lua.ModelMessage {
	var texts, thinking []string
	message := lua.ModelMessage{Role: string(msg.Role)}
	for _, part := range msg.Content {
		if text, ok := fantasy.AsMessagePart[fantasy.TextPart](part); ok {
			texts = append(texts, text.Text)
		} else if reasoning, ok := fantasy.AsMessagePart[fantasy.ReasoningPart](part); ok {
			thinking = append(thinking, reasoning.Text)
		} else if file, ok := fantasy.AsMessagePart[fantasy.FilePart](part); ok {
			message.Images = append(message.Images, lua.ModelImage{Type: file.MediaType, Data: base64.StdEncoding.EncodeToString(file.Data)})
		} else if call, ok := fantasy.AsMessagePart[fantasy.ToolCallPart](part); ok {
			input := json.RawMessage(call.Input)
			if !json.Valid(input) {
				input, _ = json.Marshal(call.Input)
			}
			message.ToolCalls = append(message.ToolCalls, lua.ModelToolCall{ID: call.ToolCallID, Name: call.ToolName, Input: input})
		}
	}
	message.Text, message.Thinking = strings.Join(texts, "\n"), strings.Join(thinking, "\n")
	return message
}

func luaToolMessage(result fantasy.ToolResultPart) lua.ModelMessage {
	message := lua.ModelMessage{Role: string(fantasy.MessageRoleTool), ToolResult: &lua.ModelToolResult{ID: result.ToolCallID}}
	if text, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentText](result.Output); ok {
		message.ToolResult.Text = text.Text
	} else if failed, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentError](result.Output); ok {
		message.ToolResult.Text, message.ToolResult.Error = failed.Error.Error(), true
	} else if media, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentMedia](result.Output); ok {
		message.ToolResult.Text = media.Text
		message.Images = []lua.ModelImage{{Type: media.MediaType, Data: media.Data}}
	}
	return message
}

// luaOptions are the call options for a plugin's model. Calls that are not
// about the user's task, such as for a title, have none.
type luaOptions struct {
	notStored
	effort string
}

// luaMetadata is what a plugin's model says about a reply besides the tokens.
type luaMetadata struct {
	notStored
	// cost is what the reply cost, nil to go by the model's prices.
	cost *float64
	// answered is the model that a route picked, zero without one.
	answered prismModel
}

// notStored has the methods fantasy wants of provider data. Data with it only
// travels between the parts of Crush, so its JSON form is never used.
type notStored struct{}

func (notStored) Options()                     {}
func (notStored) MarshalJSON() ([]byte, error) { return []byte("null"), nil }
func (notStored) UnmarshalJSON([]byte) error   { return nil }

func luaMetadataOf(metadata fantasy.ProviderMetadata) luaMetadata {
	said, _ := metadata[luaName].(luaMetadata)
	return said
}
