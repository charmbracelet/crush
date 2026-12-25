package lua

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"charm.land/catwalk/v3/pkg/catwalk"
	glua "github.com/yuin/gopher-lua"
)

// Events around the HTTP requests to model providers. What they are about, as
// in "http_request:openai", is the provider's ID.
const (
	// EventHTTPRequest fires before a request goes out. The fields are
	// provider, method, url, headers by their name in lower case, and body,
	// which is the JSON as a string. Handlers may change headers and body.
	EventHTTPRequest = "http_request"
	// EventHTTPResponse fires when a response arrives, ahead of its body.
	// The fields are provider, status and headers.
	EventHTTPResponse = "http_response"
)

// defaultContextWindow is what a plugin's model is taken to hold unless the
// plugin says otherwise. Crush compacts a conversation before it gets there.
const defaultContextWindow = 128_000

type (
	// LLM asks the [Host] for one reply of a model, outside of any
	// conversation. The result is its text, a string.
	LLM struct {
		// Model is "small", "large" or "provider/model".
		Model    string
		System   string
		Messages []LLMMessage
		// MaxTokens and Temperature are the model's own when unset. A
		// model that can think gets room for that in any case.
		MaxTokens   int64
		Temperature *float64
		// Session pays for the reply. Empty means the one the plugin's
		// code runs for, or else the one the user is in.
		Session string
		// OnText, if set, gets the text while it comes in. An error ends
		// the reply.
		OnText func(chunk string) error
	}

	// LLMMessage is one message of an [LLM] request.
	LLMMessage struct {
		Role string // "user" or "assistant"
		Text string
	}

	// ProvidersChanged tells the [Host] that a running plugin added a
	// provider. The models are there for use once it has answered.
	ProvidersChanged struct{}
)

type (
	// ModelRequest is what a plugin's provider is asked. Its JSON form is
	// the table that run and route get.
	ModelRequest struct {
		Model       string         `json:"model"`
		System      string         `json:"system"`
		Messages    []ModelMessage `json:"messages"`
		Tools       []ModelTool    `json:"tools"`
		MaxTokens   int64          `json:"max_tokens,omitempty"`
		Temperature *float64       `json:"temperature,omitempty"`
		Effort      string         `json:"effort,omitempty"`
		Session     string         `json:"session,omitempty"`
	}

	// ModelMessage is one message of the conversation. A "tool" message
	// has the result of one tool call.
	ModelMessage struct {
		Role       string           `json:"role"`
		Text       string           `json:"text"`
		Thinking   string           `json:"thinking,omitempty"`
		ToolCalls  []ModelToolCall  `json:"tool_calls,omitempty"`
		ToolResult *ModelToolResult `json:"tool_result,omitempty"`
		Images     []ModelImage     `json:"images,omitempty"`
	}

	// ModelToolCall is a tool call the model made.
	ModelToolCall struct {
		ID    string          `json:"id"`
		Name  string          `json:"name"`
		Input json.RawMessage `json:"input"`
	}

	// ModelToolResult is what a tool call came to.
	ModelToolResult struct {
		ID    string `json:"id"`
		Text  string `json:"text"`
		Error bool   `json:"error,omitempty"`
	}

	// ModelImage is an attached file, which is an image unless its media
	// type says otherwise. Data is base64.
	ModelImage struct {
		Type string `json:"type"`
		Data string `json:"data"`
	}

	// ModelTool is a tool the model may call. Schema is a JSON Schema.
	ModelTool struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		Schema      map[string]any `json:"schema"`
	}

	// ModelUsage is what a reply took. Cached is the part of Input that the
	// provider had cached. Cost is in dollars, nil to go by the prices of
	// the model.
	ModelUsage struct {
		Input, Output, Cached int64
		Cost                  *float64
	}
)

// ModelReply takes the reply of a plugin's provider while the plugin writes
// it. The methods may block until there is room for more, and fail once the
// reply is over.
type ModelReply interface {
	Text(ctx context.Context, chunk string) error
	Thinking(ctx context.Context, chunk string) error
	// Tool calls a tool. input is a JSON object.
	Tool(ctx context.Context, name string, input json.RawMessage) error
	Usage(ctx context.Context, usage ModelUsage) error
}

// ModelError is why a plugin's provider could not answer a request.
type ModelError struct {
	Plugin  string
	Message string
	// Retry means that the same request may work in a moment.
	Retry bool
}

func (e *ModelError) Error() string { return "plugin " + e.Plugin + ": " + e.Message }

// Provider is a provider of models that a plugin serves. It answers requests
// itself, see [Provider.Run], or leaves each to another model, see
// [Provider.Route].
type Provider struct {
	ID     string
	Name   string
	Models []catwalk.Model

	p          *Plugin
	run, route *glua.LFunction // one of them is set
	fallback   string          // the model for when route picks none
	remove     func()
}

// Routes reports whether the provider's models stand for others.
func (pr *Provider) Routes() bool { return pr.route != nil }

// Providers returns the providers that plugins serve. Of two with the same ID
// the one registered last counts.
func (m *Manager) Providers() []*Provider {
	if m == nil {
		return nil
	}
	var providers []*Provider
	for _, pr := range m.providers.all() {
		providers = append(slices.DeleteFunc(providers, func(other *Provider) bool { return other.ID == pr.ID }), pr)
	}
	return providers
}

// Provider returns the provider with the given ID, or nil if no plugin serves
// one.
func (m *Manager) Provider(id string) *Provider {
	for _, pr := range m.Providers() {
		if pr.ID == id {
			return pr
		}
	}
	return nil
}

// Run has the plugin answer a request and returns once the reply is complete.
// It fails with a [ModelError], or with ctx's cause as soon as that is done.
func (pr *Provider) Run(ctx context.Context, request ModelRequest, reply ModelReply) error {
	var text string
	err := pr.ask(ctx, pr.run, request, reply, func(results []glua.LValue) error {
		switch v := results[0].(type) {
		case *glua.LNilType:
			return pr.failure(results[1])
		case *glua.LTable:
			return pr.failure(v)
		case glua.LString:
			text = string(v)
			return nil
		}
		return fmt.Errorf("run must return text, or nil and a message, not %s", describe(results[0]))
	})
	if err == nil {
		err = reply.Text(ctx, text)
	}
	return pr.explain(ctx, err)
}

// Route has the plugin pick the model that answers a request. It returns the
// "provider/model" and its reasoning effort, "" for the usual one, and fails
// like Run.
func (pr *Provider) Route(ctx context.Context, request ModelRequest) (string, string, error) {
	var model, effort string
	err := pr.ask(ctx, pr.route, request, nil, func(results []glua.LValue) (err error) {
		model, effort, err = pr.picked(results[0], results[1])
		return err
	})
	if err == nil {
		return model, effort, nil
	}
	if ctx.Err() != nil || pr.fallback == "" {
		return "", "", pr.explain(ctx, err)
	}
	if _, undecided := errors.AsType[*ModelError](err); !undecided {
		pr.p.report("the route function of "+pr.ID, err)
	}
	return pr.fallback, "", nil
}

// ask calls one of the provider's functions with a request, and with reply if
// there is one. ret gets at least two results.
func (pr *Provider) ask(ctx context.Context, fn *glua.LFunction, request ModelRequest, reply ModelReply, ret func(results []glua.LValue) error) error {
	return pr.p.call(pr.p.m.inSession(ctx, request.Session), fn, func(L *glua.LState) []glua.LValue {
		args := []glua.LValue{toLua(L, request)}
		if reply != nil {
			args = append(args, pr.p.replyToLua(L, reply))
		}
		return args
	}, func(_ *glua.LState, results []glua.LValue) error {
		return ret(append(results, glua.LNil, glua.LNil))
	})
}

// picked reads what route returned.
func (pr *Provider) picked(model, options glua.LValue) (string, string, error) {
	switch v := model.(type) {
	case *glua.LNilType:
		if err := pr.failure(options); err != nil {
			return "", "", err
		}
		return "", "", &ModelError{Plugin: pr.p.name, Message: "route picked no model, and the provider has no fallback"}
	case glua.LString:
		if !isModelName(string(v)) {
			return "", "", fmt.Errorf(`route returned %q, but a model is written "provider/model"`, string(v))
		}
		if options == glua.LNil {
			return string(v), "", nil
		}
		table, ok := options.(*glua.LTable)
		if !ok {
			return "", "", fmt.Errorf("the second value of route must be a table such as { effort = \"low\" }, not %s", describe(options))
		}
		s := spec{table: table}
		effort := s.str("effort", "")
		return string(v), effort, s.done()
	}
	return "", "", fmt.Errorf(`route must return "provider/model" or nil, not %s`, describe(model))
}

// failure reads why a request failed: a message, or a table with a message and
// retry = true when the same request may work in a moment. Nil is no failure.
func (pr *Provider) failure(value glua.LValue) error {
	failed := &ModelError{Plugin: pr.p.name}
	switch v := value.(type) {
	case *glua.LNilType:
		return nil
	case *glua.LTable:
		s := spec{table: v}
		failed.Message = s.str("message", "it gave no reason")
		if text, ok := v.RawGetInt(1).(glua.LString); ok {
			failed.Message = string(text)
			s.known = append(s.known, "1")
		}
		failed.Retry = s.flag("retry", false)
		if err := s.done(); err != nil {
			return err
		}
	default:
		failed.Message = v.String()
	}
	return failed
}

// explain turns an error of the plugin's code into a [ModelError].
func (pr *Provider) explain(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if failed, ok := errors.AsType[*ModelError](err); ok {
		return failed
	}
	return &ModelError{Plugin: pr.p.name, Message: err.Error()}
}

// replyToLua returns the object that a run function answers with.
func (p *Plugin) replyToLua(L *glua.LState, reply ModelReply) *glua.LTable {
	object := L.NewTable()
	// read gets a method's arguments. What it returns runs without the lock.
	method := func(name string, read func(L *glua.LState) func(ctx context.Context) error) {
		object.RawSetString(name, L.NewFunction(func(L *glua.LState) int {
			if L.Get(1) != object {
				L.RaiseError("call it with a colon: reply:%s(...)", name)
			}
			send := read(L)
			var err error
			p.release(L, func(ctx context.Context) { err = send(ctx) })
			if err != nil {
				L.RaiseError("%s", err.Error())
			}
			return 0
		}))
	}
	method("text", func(L *glua.LState) func(context.Context) error {
		chunk := L.CheckString(2)
		return func(ctx context.Context) error { return reply.Text(ctx, chunk) }
	})
	method("thinking", func(L *glua.LState) func(context.Context) error {
		chunk := L.CheckString(2)
		return func(ctx context.Context) error { return reply.Thinking(ctx, chunk) }
	})
	method("tool", func(L *glua.LState) func(context.Context) error {
		name := L.CheckString(2)
		input, err := mapFromLua(L.Get(3))
		if err != nil {
			L.ArgError(3, err.Error())
		}
		data, err := json.Marshal(input)
		if err != nil {
			L.ArgError(3, err.Error())
		}
		return func(ctx context.Context) error { return reply.Tool(ctx, name, data) }
	})
	method("usage", func(L *glua.LState) func(context.Context) error {
		s := spec{table: L.CheckTable(2)}
		usage := ModelUsage{Input: s.tokens("input", 0), Output: s.tokens("output", 0), Cached: s.tokens("cached", 0)}
		if s.get("cost") != glua.LNil {
			usage.Cost = new(s.amount("cost", 0))
		}
		if err := s.done(); err != nil {
			L.ArgError(2, err.Error())
		}
		return func(ctx context.Context) error { return reply.Usage(ctx, usage) }
	})
	return object
}

// modelsModule adds asking a model and providers of models.
func modelsModule(p *Plugin, L *glua.LState, crush *glua.LTable) {
	L.SetFuncs(crush, map[string]glua.LGFunction{
		"llm":      p.llm,
		"provider": p.provider,
	})
}

// llm implements crush.llm(prompt, options), which asks a model once, outside
// of the conversation. prompt is a string or a list of { role, text }. It
// returns the text of the reply, or nil and why there is none.
func (p *Plugin) llm(L *glua.LState) int {
	messages, err := llmMessages(L.Get(1))
	if err != nil {
		L.ArgError(1, err.Error())
	}
	s := spec{table: L.OptTable(2, L.NewTable())}
	request := LLM{
		Model:     s.str("model", "small"),
		System:    s.str("system", ""),
		Messages:  messages,
		MaxTokens: s.tokens("max_tokens", 0),
		Session:   s.str("session", ""),
	}
	if s.get("temperature") != glua.LNil {
		request.Temperature = new(s.amount("temperature", 0))
	}
	onText := s.fn("on_text")
	if err := s.done(); err != nil {
		L.ArgError(2, err.Error())
	}
	if m := request.Model; m != "small" && m != "large" && !isModelName(m) {
		L.ArgError(2, fmt.Sprintf(`model must be "small", "large" or "provider/model", not %q`, m))
	}

	var broken error
	if onText != nil {
		ctx := L.Context()
		request.OnText = func(chunk string) error {
			broken = p.call(ctx, onText, func(*glua.LState) []glua.LValue {
				return []glua.LValue{glua.LString(chunk)}
			}, nil)
			return broken
		}
	}
	answer, err := p.askHost(L, request)
	if broken != nil {
		// A mistake in the plugin, not a failure of the model.
		L.RaiseError("on_text: %s", broken.Error())
	}
	if err != nil {
		return pushFailure(L, err)
	}
	text, _ := answer.(string)
	L.Push(glua.LString(text))
	return 1
}

func llmMessages(prompt glua.LValue) ([]LLMMessage, error) {
	if text, ok := prompt.(glua.LString); ok {
		return []LLMMessage{{Role: "user", Text: string(text)}}, nil
	}
	list, ok := prompt.(*glua.LTable)
	if !ok {
		return nil, fmt.Errorf("expected a string or a list of messages, got %s", describe(prompt))
	}
	var messages []LLMMessage
	for i := 1; i <= list.Len(); i++ {
		item, ok := list.RawGetInt(i).(*glua.LTable)
		if !ok {
			return nil, fmt.Errorf("message %d must be a table with role and text, not %s", i, describe(list.RawGetInt(i)))
		}
		s := spec{table: item}
		msg := LLMMessage{Role: s.str("role", "user"), Text: s.str("text", "")}
		if err := s.done(); err != nil {
			return nil, fmt.Errorf("message %d: %w", i, err)
		}
		if msg.Role != "user" && msg.Role != "assistant" {
			return nil, fmt.Errorf(`message %d: role must be "user" or "assistant", not %q; the system prompt is the option called system`, i, msg.Role)
		}
		messages = append(messages, msg)
	}
	if len(messages) == 0 || messages[len(messages)-1].Role != "user" {
		return nil, errors.New("the last message must be one of the user, for the model to reply to")
	}
	return messages, nil
}

// provider implements crush.provider(id, spec), which adds a provider of
// models: one that answers requests itself in run, or one whose models stand
// for others that route picks per request. It takes the place of the plugin's
// earlier one with that ID.
func (p *Plugin) provider(L *glua.LState) int {
	id := L.CheckString(1)
	if err := checkID(id); err != nil {
		L.ArgError(1, err.Error())
	}
	if strings.Contains(id, "/") {
		L.ArgError(1, `the ID of a provider can't have a "/", which separates it from the model's`)
	}
	if slices.Contains(catwalk.KnownProviders(), catwalk.InferenceProvider(id)) {
		L.ArgError(1, fmt.Sprintf("%q is one of Crush's own providers; choose another ID", id))
	}
	s := spec{table: L.CheckTable(2)}
	pr := &Provider{
		ID:       id,
		Name:     s.str("name", id),
		p:        p,
		run:      s.fn("run"),
		route:    s.fn("route"),
		fallback: s.str("fallback", ""),
	}
	models := s.get("models")
	err := s.done()
	if err == nil {
		err = pr.check()
	}
	if err == nil {
		pr.Models, err = providerModels(models, pr.Routes())
	}
	if err != nil {
		L.ArgError(2, err.Error())
	}
	before := p.m.providers.all()
	pr.remove = p.keep(register(p, &p.m.providers, pr))
	for _, old := range before {
		if old.p == p && old.ID == id {
			old.remove()
		}
	}
	if ctx := L.Context(); ctx != nil && ctx.Value(loadingKey{}) == nil {
		// A process without a host offers no models, so its error is fine.
		_, _ = p.askHost(L, ProvidersChanged{})
	}
	L.Push(p.newHandle(L, pr.remove, nil))
	return 1
}

// check reports what is wrong with a provider apart from its models.
func (pr *Provider) check() error {
	switch {
	case (pr.run == nil) == (pr.route == nil):
		return errors.New("a provider needs either run, to answer requests itself, or route, to pick another model for each")
	case pr.fallback != "" && !pr.Routes():
		return errors.New("fallback is for providers with route")
	case pr.fallback != "" && !isModelName(pr.fallback):
		return fmt.Errorf(`fallback must be "provider/model", not %q`, pr.fallback)
	}
	return checkLabel("name", pr.Name)
}

func providerModels(value glua.LValue, routes bool) ([]catwalk.Model, error) {
	list, ok := value.(*glua.LTable)
	if !ok || list.Len() == 0 {
		return nil, errors.New(`models must be a list with at least one model, such as { { id = "echo-1" } }`)
	}
	var models []catwalk.Model
	for i := 1; i <= list.Len(); i++ {
		item, ok := list.RawGetInt(i).(*glua.LTable)
		if !ok {
			return nil, fmt.Errorf("model %d must be a table with an id, not %s", i, describe(list.RawGetInt(i)))
		}
		model, err := providerModel(item, routes)
		if err == nil && slices.ContainsFunc(models, func(m catwalk.Model) bool { return m.ID == model.ID }) {
			err = fmt.Errorf("the ID %q is already taken", model.ID)
		}
		if err != nil {
			return nil, fmt.Errorf("model %d: %w", i, err)
		}
		models = append(models, model)
	}
	return models, nil
}

// providerModel reads one model of a provider. Only its ID is required. A
// router takes images by default, since what it picks may see them.
func providerModel(table *glua.LTable, routes bool) (catwalk.Model, error) {
	s := spec{table: table}
	id := s.str("id", "")
	model := catwalk.Model{
		ID:               id,
		Name:             s.str("name", id),
		ContextWindow:    s.tokens("context_window", defaultContextWindow),
		DefaultMaxTokens: s.tokens("max_tokens", 0),
		Reasoning:        s.reasoning("reasoning"),
		Capabilities:     catwalk.Capabilities{Vision: s.flag("images", routes)},
	}
	switch cost := s.get("cost").(type) {
	case *glua.LNilType:
	case *glua.LTable:
		// Cached tokens cost as much as others unless the plugin knows better.
		prices := spec{table: cost}
		input := prices.amount("input", 0)
		model.Pricing = catwalk.Pricing{
			Input:    input,
			Output:   prices.amount("output", 0),
			CacheHit: prices.amount("cached", input),
		}
		if err := prices.done(); err != nil {
			return model, fmt.Errorf("cost: %w", err)
		}
	default:
		s.fail("cost", "a table with input and output", cost)
	}
	if err := s.done(); err != nil {
		return model, err
	}
	if err := checkID(id); err != nil {
		return model, err
	}
	return model, checkLabel("name", model.Name)
}

// amount reads a number that can't be negative, such as tokens or dollars.
func (s *spec) amount(name string, fallback float64) float64 {
	n := s.num(name, fallback)
	if s.err == nil && (math.IsNaN(n) || n < 0 || n > 1<<53) {
		s.err = fmt.Errorf("%s can't be %v", name, n)
	}
	return n
}

func (s *spec) tokens(name string, fallback int64) int64 {
	return int64(s.amount(name, float64(fallback)))
}

// reasoning reads the efforts a model can be told to reason with: true for the
// usual ones, or a list.
func (s *spec) reasoning(name string) catwalk.Reasoning {
	var levels []string
	switch v := s.get(name).(type) {
	case glua.LBool:
		if v {
			levels = []string{"low", "medium", "high"}
		}
	default:
		var err error
		levels, err = stringsFromLua(v)
		if s.err == nil && (err != nil || slices.Contains(levels, "")) {
			s.err = fmt.Errorf("%s must be true or a list of efforts such as { \"low\", \"high\" }", name)
		}
	}
	if s.err != nil || len(levels) == 0 {
		return catwalk.Reasoning{}
	}
	standard := levels[0]
	if slices.Contains(levels, "medium") {
		standard = "medium"
	}
	return catwalk.Reasoning{
		Thinking:           catwalk.ThinkingToggleable,
		EffortLevels:       catwalk.NewEffortLevels(levels...),
		DefaultEffortLevel: standard,
	}
}

func checkID(id string) error {
	if id == "" || strings.ContainsFunc(id, unicode.IsSpace) {
		return fmt.Errorf("an ID can't be empty or have spaces, but this one is %q", id)
	}
	return checkLabel("the ID", id)
}

// checkLabel refuses a text that would garble a list in the UI.
func checkLabel(what, text string) error {
	if strings.TrimSpace(text) == "" || !utf8.ValidString(text) || strings.ContainsFunc(text, unicode.IsControl) {
		return fmt.Errorf("%s can't be blank or have line breaks or control characters, but is %q", what, text)
	}
	return nil
}

// isModelName reports whether name is written "provider/model".
func isModelName(name string) bool {
	provider, model, _ := strings.Cut(name, "/")
	return provider != "" && model != ""
}
