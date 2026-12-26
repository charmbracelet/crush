// Package tracing exports OpenTelemetry traces of what an agent did: one
// span per run, one per model step and one per tool call. The spans follow
// OpenInference's conventions, so tracing back ends such as LiteLLM Lens can
// group them by agent and match model steps to a gateway's spend records.
//
// Tracing is off until the configuration or the environment says where traces
// go: the tracing options name an endpoint, or OTEL_EXPORTER_OTLP_ENDPOINT
// (or the traces-specific one) does, with OTEL_EXPORTER_OTLP_HEADERS carrying
// the credential. OTEL_TRACES_EXPORTER=none turns it off whatever else is
// set. The exporter reads the rest of the usual variables (protocol,
// certificate, compression, timeout) and the resource reads OTEL_SERVICE_NAME
// and OTEL_RESOURCE_ATTRIBUTES. The service name is also the agent name.
//
// A Tracer belongs to the workspace that built it. Each workspace's runs are
// traced by its own Tracer and no other's, so one project's configuration
// never decides what another project sends.
//
// Spans carry what the model and the tools read and wrote, which can hold
// source code and secrets. capture_content false (CRUSH_OTEL_CAPTURE_CONTENT
// in the environment) keeps the structure, timing and token counts and drops
// that text.
package tracing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
	"golang.org/x/net/http/httpguts"

	"github.com/charmbracelet/crush/internal/redact"
	"github.com/charmbracelet/crush/internal/version"
)

const (
	// instrumentationName is the OTel instrumentation scope. The
	// openinference.instrumentation. prefix is what LiteLLM Lens matches to
	// recognise the framework, so it populates the Framework column.
	instrumentationName = "openinference.instrumentation.crush"

	// defaultServiceName is the service name, and so the agent name, when
	// neither the configuration nor OTEL_SERVICE_NAME sets one.
	defaultServiceName = "crush"

	// captureContentEnv turns off the input and output text of every span.
	captureContentEnv = "CRUSH_OTEL_CAPTURE_CONTENT"

	// maxMessageBytes caps the text of one message, or of one tool call's
	// arguments, on a model step's span. A single huge paste or tool result
	// would otherwise make a span too large for a back end to take.
	maxMessageBytes = 60 * 1024

	// protocolProtobuf and protocolJSON are the encodings a configured
	// endpoint can be sent in.
	protocolProtobuf = "http/protobuf"
	protocolJSON     = "json"
)

var errTool = errors.New("the tool reported an error")

// Options is where traces go, as the configuration names it. Whatever it
// leaves unset comes from the standard OTEL_* variables, which also win over
// it where both name the same thing.
type Options struct {
	// Endpoint is the OTLP/HTTP address traces are sent to. A base URL takes
	// the usual /v1/traces path; a URL with a path is used as it is.
	Endpoint string
	// Protocol is "http/protobuf" (the default) or "json".
	Protocol string
	// Headers are sent with every export.
	Headers map[string]string
	// ServiceName names the service in the resource, and is the agent name.
	ServiceName string
	// CaptureContent keeps the text the model and the tools read and wrote.
	CaptureContent *bool

	// Processor receives the finished spans instead of an exporter. It is
	// for tests.
	Processor sdktrace.SpanProcessor
}

// Tracer exports the traces of one workspace's runs. A Tracer whose
// configuration did not work, and a nil Tracer, export nothing: their methods
// start no spans.
type Tracer struct {
	mu          sync.Mutex
	tr          trace.Tracer
	provider    *sdktrace.TracerProvider
	agentName   string
	captureText bool
	on          bool
	// turns counts the runs started per session, so each turn's span can be
	// numbered the way a tracing back end groups them.
	turns map[string]int
}

// New builds a workspace's Tracer from opts and the environment, reading the
// environment now so a misconfigured endpoint is reported at once rather than
// at the first span. A tracing problem is logged and leaves the Tracer off: it
// never stops the agent.
func New(ctx context.Context, opts Options) *Tracer {
	t := &Tracer{
		tr:          noop.NewTracerProvider().Tracer(instrumentationName),
		agentName:   defaultServiceName,
		captureText: capturesContent(os.Environ(), opts),
		turns:       map[string]int{},
	}
	if opts.Processor != nil {
		t.install(ctx, opts, opts.Processor)
		return t
	}
	env := os.Environ()
	if exporterDisabled(env) || opts.Endpoint == "" && !configured(env) {
		return t
	}
	exp, err := exporter(ctx, opts, env)
	if err != nil {
		slog.Error("Tracing is off: could not build the OpenTelemetry exporter", "error", err)
		return t
	}
	t.install(ctx, opts, sdktrace.NewBatchSpanProcessor(exp))
	return t
}

// install builds the Tracer's provider around processor and the resource,
// and takes the agent name from the resource. A resource that cannot be built
// leaves the Tracer off.
func (t *Tracer) install(ctx context.Context, opts Options, processor sdktrace.SpanProcessor) {
	res, err := buildResource(ctx, opts)
	if err != nil {
		slog.Error("Tracing is off: could not build the OpenTelemetry resource", "error", err)
		_ = processor.Shutdown(ctx)
		return
	}
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(processor), sdktrace.WithResource(res))
	name := defaultServiceName
	if v, ok := res.Set().Value("service.name"); ok {
		name = v.AsString()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.provider = tp
	t.tr = tp.Tracer(instrumentationName)
	t.agentName = name
	t.on = true
	if t.on {
		slog.Debug("Tracing is on", "agent", name, "capture_content", t.captureText)
	}
}

// Enabled reports whether the Tracer exports spans.
func (t *Tracer) Enabled() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.on
}

// Shutdown flushes buffered spans. Call it before the workspace closes, with a
// deadline, or the last few seconds of spans are lost. Runs that are still
// going end their spans unexported.
func (t *Tracer) Shutdown(ctx context.Context) {
	if t == nil {
		return
	}
	t.mu.Lock()
	tp := t.provider
	t.provider = nil
	t.tr = noop.NewTracerProvider().Tracer(instrumentationName)
	t.on = false
	t.mu.Unlock()
	if tp != nil {
		if err := tp.Shutdown(ctx); err != nil {
			slog.Error("Failed to shut down tracing", "error", err)
		}
	}
}

// exporter builds the OTLP/HTTP exporter. What the environment names is left
// to the exporter, which reads it itself, so it wins over the configuration;
// the configuration fills the rest. Headers are the one place both can speak,
// so they are merged, with the environment's winning.
func exporter(ctx context.Context, opts Options, env []string) (sdktrace.SpanExporter, error) {
	if err := ValidateEndpoint(opts.Endpoint); err != nil {
		return nil, fmt.Errorf("tracing endpoint %q: %w", opts.Endpoint, err)
	}
	var out []otlptracehttp.Option
	vars := envVars(env)
	if opts.Endpoint != "" && !namesEndpoint(vars) {
		out = append(out, otlptracehttp.WithEndpointURL(endpointURL(opts.Endpoint)))
	}
	// http/protobuf is the exporter's default, so only json has to be said.
	if opts.Protocol != "" && !namesProtocol(vars) && opts.Protocol != protocolProtobuf {
		encoding, err := encoding(opts.Protocol)
		if err != nil {
			return nil, err
		}
		out = append(out, otlptracehttp.WithEncoding(encoding))
	}
	headers, err := mergedHeaders(opts, env)
	if err != nil {
		return nil, err
	}
	if len(headers) > 0 {
		out = append(out, otlptracehttp.WithHeaders(headers))
	}
	return otlptracehttp.New(ctx, out...)
}

// endpointURL is the address the exporter posts to for the configured
// endpoint: a base URL takes the usual /v1/traces path, and a URL that
// already has one is used as it is. The exporter's own option does neither,
// and would post a base URL to its root.
func endpointURL(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil || u.Path != "" && u.Path != "/" {
		return endpoint
	}
	u.Path = "/v1/traces"
	return u.String()
}

// ValidateEndpoint reports whether endpoint is an OTLP/HTTP address: an http
// or https URL with a host. An empty endpoint is fine: the environment names
// one instead. The exporter's own option accepts anything, and
// quietly falls back to its default host for what it cannot parse, so a
// mistyped endpoint would send spans somewhere nobody asked for.
func ValidateEndpoint(endpoint string) error {
	if endpoint == "" {
		return nil
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return fmt.Errorf("not a URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("the scheme must be http or https, got %q", u.Scheme)
	}
	if u.Host == "" {
		return errors.New("the URL has no host")
	}
	return nil
}

// ValidateProtocol reports whether protocol names an encoding a configured
// endpoint can be sent in: http/protobuf (the default) or json.
func ValidateProtocol(protocol string) error {
	_, err := encoding(protocol)
	return err
}

// encoding is the exporter's encoding for a configured protocol. Empty is the
// default, http/protobuf. http/json is accepted too, since that is what the
// OTEL_EXPORTER_OTLP_PROTOCOL variable calls it.
func encoding(protocol string) (otlptracehttp.Encoding, error) {
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case "", protocolProtobuf:
		return otlptracehttp.EncodingProtobuf, nil
	case protocolJSON, "http/" + protocolJSON:
		return otlptracehttp.EncodingJSON, nil
	}
	return 0, fmt.Errorf("unknown tracing protocol %q: want %s or %s", protocol, protocolProtobuf, protocolJSON)
}

// namesEndpoint reports whether env sets an OTLP endpoint, which the exporter
// reads itself and so wins over the configured one.
func namesEndpoint(vars map[string]string) bool {
	return vars["OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"] != "" || vars["OTEL_EXPORTER_OTLP_ENDPOINT"] != ""
}

// namesProtocol reports whether env sets an OTLP protocol, which the exporter
// reads itself and so wins over the configured one.
func namesProtocol(vars map[string]string) bool {
	return vars["OTEL_EXPORTER_OTLP_TRACES_PROTOCOL"] != "" || vars["OTEL_EXPORTER_OTLP_PROTOCOL"] != ""
}

// mergedHeaders are the configured headers with the environment's over them,
// matched without regard to case as HTTP matches names. A configured header
// with a name HTTP cannot carry leaves tracing off; one from the environment
// is dropped, as the exporter drops it.
func mergedHeaders(opts Options, env []string) (map[string]string, error) {
	headers := map[string]string{}
	for k, v := range opts.Headers {
		if !validHeaderName(k) {
			return nil, fmt.Errorf("tracing header %q is not a valid header name", k)
		}
		headers[http.CanonicalHeaderKey(k)] = v
	}
	for k, v := range envHeaders(env) {
		headers[k] = v
	}
	return headers, nil
}

// envVars is env as a map, of the first value of each variable.
func envVars(env []string) map[string]string {
	vars := make(map[string]string, len(env))
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if _, seen := vars[k]; !seen {
			vars[k] = v
		}
	}
	return vars
}

// envHeaders reads OTEL_EXPORTER_OTLP_TRACES_HEADERS, or else
// OTEL_EXPORTER_OTLP_HEADERS, the way the exporter does: "name=value" pairs
// joined by commas, with URL-encoded values.
func envHeaders(env []string) map[string]string {
	vars := envVars(env)
	raw := vars["OTEL_EXPORTER_OTLP_TRACES_HEADERS"]
	if raw == "" {
		raw = vars["OTEL_EXPORTER_OTLP_HEADERS"]
	}
	out := map[string]string{}
	for _, pair := range strings.Split(raw, ",") {
		name, value, ok := strings.Cut(pair, "=")
		name = strings.TrimSpace(name)
		if !ok || !validHeaderName(name) {
			continue
		}
		if decoded, err := url.PathUnescape(strings.TrimSpace(value)); err == nil {
			value = decoded
		}
		out[http.CanonicalHeaderKey(name)] = value
	}
	return out
}

// validHeaderName is the test the exporter applies to a header name read from
// OTEL_EXPORTER_OTLP_HEADERS.
func validHeaderName(name string) bool {
	return httpguts.ValidHeaderFieldName(name)
}

// capturesContent says whether spans carry text: the environment's word
// first, then the configuration's, then yes.
func capturesContent(env []string, opts Options) bool {
	for _, kv := range env {
		if k, v, _ := strings.Cut(kv, "="); k == captureContentEnv && v != "" {
			return !isFalse(v)
		}
	}
	if opts.CaptureContent != nil {
		return *opts.CaptureContent
	}
	return true
}

// buildResource describes the process the spans come from. The environment
// comes last so OTEL_SERVICE_NAME and OTEL_RESOURCE_ATTRIBUTES win over the
// defaults.
func buildResource(ctx context.Context, opts Options) (*resource.Resource, error) {
	name := opts.ServiceName
	if name == "" {
		name = defaultServiceName
	}
	return resource.New(ctx,
		resource.WithTelemetrySDK(),
		resource.WithAttributes(
			attribute.String("service.name", name),
			attribute.String("service.version", version.Version),
		),
		resource.WithFromEnv(),
	)
}

// exporterDisabled reports whether env turns traces off outright. As the
// specification intends, OTEL_TRACES_EXPORTER=none wins over everything: the
// other variables, and the configuration.
func exporterDisabled(env []string) bool {
	return strings.EqualFold(strings.TrimSpace(envVars(env)["OTEL_TRACES_EXPORTER"]), "none")
}

// configured reports whether env asks for traces: an endpoint named, or the
// exporter switched on by name.
func configured(env []string) bool {
	vars := envVars(env)
	if strings.EqualFold(strings.TrimSpace(vars["OTEL_TRACES_EXPORTER"]), "none") {
		return false
	}
	if namesEndpoint(vars) {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(vars["OTEL_TRACES_EXPORTER"]), "otlp")
}

func isFalse(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "0", "false", "no", "off":
		return true
	}
	return false
}

// Run is one turn of a session: a prompt in, a reply out, with the model
// steps and tool calls of the turn beneath it. A nil Run means tracing is
// off; its methods do nothing.
type Run struct {
	tracer *Tracer
	span   trace.Span
	// session is the session of the run, put on every span beneath it.
	session string
	// conversation is the conversation id shared by a run and the subagents it
	// spawns, so a back end files a subagent with its caller as one conversation.
	conversation string

	// mu guards step, the span context of the run's latest model step, which
	// the tool calls it requested hang from.
	mu   sync.Mutex
	step *trace.SpanContext
}

// runKey holds the run a context is inside.
type runKey struct{}

// InRun reports whether ctx is inside a run's span. A model request or a
// tool call made outside one, such as the request that titles a session, is
// not part of any trace: recorded, it would show up as a trace of its own
// that belongs to no agent.
func InRun(ctx context.Context) bool {
	return runFrom(ctx) != nil
}

func runFrom(ctx context.Context) *Run {
	run, _ := ctx.Value(runKey{}).(*Run)
	return run
}

// FromRun is the Tracer of the run ctx is inside, or nil outside any run. A
// nil Tracer is off, so a caller needs nothing more to skip tracing.
func FromRun(ctx context.Context) *Tracer {
	if run := runFrom(ctx); run != nil {
		return run.tracer
	}
	return nil
}

// ConversationID reports the conversation id of the run ctx is inside, or the
// empty string outside one. A subagent dispatch reads it to carry the same
// conversation id down to the subagent it spawns.
func ConversationID(ctx context.Context) string {
	if run := runFrom(ctx); run != nil {
		return run.conversation
	}
	return ""
}

// StartRun starts the span for a turn and returns the context to run the
// turn in, so that its steps and tool calls become its children.
func (t *Tracer) StartRun(ctx context.Context, sessionID, conversationID, prompt string) (context.Context, *Run) {
	if !t.Enabled() {
		return ctx, nil
	}
	if conversationID == "" {
		conversationID = sessionID
	}
	t.mu.Lock()
	attrs := []attribute.KeyValue{
		attribute.String("openinference.span.kind", "AGENT"),
		attribute.String("gen_ai.agent.name", t.agentName),
		attribute.String("session.id", sessionID),
		attribute.String("gen_ai.conversation.id", conversationID),
		attribute.String("input.mime_type", "text/plain"),
	}
	if t.captureText {
		attrs = append(attrs, attribute.String("input.value", redact.Hide(ctx, prompt)))
	}
	t.turns[sessionID]++
	turn := t.turns[sessionID]
	name, tr := runSpanName(turn, prompt), t.tr
	t.mu.Unlock()
	// The turn's span is named "Turn N" plus the start of its prompt. Tracing
	// back ends list a run by its root span's name: LiteLLM Lens does, so a
	// fixed name here would list every turn of a session the same way, and
	// nothing would group the steps under their turn by number.
	ctx, span := tr.Start(ctx, name, trace.WithAttributes(attrs...))
	run := &Run{tracer: t, span: span, session: sessionID, conversation: conversationID}
	return context.WithValue(ctx, runKey{}, run), run
}

// sessionAttr is the session of the run ctx is in, for a span beneath it. A
// tracing back end may file a trace by it: LiteLLM Lens gives every span
// that names a session one trace id and leaves the rest in another, so a
// run's steps and tool calls must name the session too or they come apart
// from the run.
func (r *Run) sessionAttr() attribute.KeyValue {
	return attribute.String("session.id", r.session)
}

// conversationAttr is the conversation id of the run ctx is in, for a span
// beneath it. A subagent and the run that spawned it share one conversation id,
// so a back end files them together.
func (r *Run) conversationAttr() attribute.KeyValue {
	return attribute.String("gen_ai.conversation.id", r.conversation)
}

// hasStep reports whether the run has made a model request yet.
func (r *Run) hasStep() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.step != nil
}

// stepParent is ctx with the run's latest model step as the span to parent a
// child to. An agent runs its tools on the run's context, not on the one the
// step's span is in, so without this a tool call would be a sibling of the
// step that asked for it rather than its child. With no step yet, the run
// is the parent.
func (r *Run) stepParent(ctx context.Context) context.Context {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.step == nil || !r.step.IsValid() {
		return ctx
	}
	return trace.ContextWithSpanContext(ctx, *r.step)
}

// End closes the run's span with the reply the session showed and the error
// that stopped it, if one did. A cancelled run is not an error. Text is
// passed through redact, so secrets are hidden wherever the run hid them.
func (r *Run) End(ctx context.Context, output string, err error, cancelled bool) {
	if r == nil {
		return
	}
	if output := redact.Hide(ctx, output); r.tracer.capturesText() && output != "" {
		r.span.SetAttributes(
			attribute.String("output.mime_type", "text/plain"),
			attribute.String("output.value", output),
		)
	}
	end(ctx, r.span, err, cancelled)
}

// Prompt is what a model request sent, as far as its step's span records it.
//
// A request carries the whole conversation, so a span that recorded all of it
// would repeat every earlier message on every step, and a session's trace
// would grow with the square of its length. The earlier messages are already
// in the trace, on the spans of the steps that first sent them.
type Prompt struct {
	// System is the system prompt and any other system messages from before
	// New. Only a run's first step records it.
	System []Message
	// New is the model's last reply and the messages added since: all of the
	// conversation when the model has not replied yet. The reply is kept
	// because its reasoning is recorded nowhere else.
	New []Message
	// Total is how many messages the request carried.
	Total int
}

// Message is one message of a Prompt.
type Message struct {
	Role      string
	Content   string
	ToolCalls []ToolCall
}

// ToolCall is a tool call a Message asked for.
type ToolCall struct {
	ID        string
	Name      string
	Arguments string
}

// attrs are the prompt's messages as OpenInference's flattened
// llm.input_messages.* attributes. first says the step is its run's first,
// which also records the system prompt.
func (p Prompt) attrs(ctx context.Context, first bool) []attribute.KeyValue {
	msgs := p.New
	if first {
		msgs = append(append([]Message(nil), p.System...), p.New...)
	}
	var attrs []attribute.KeyValue
	for i, msg := range msgs {
		prefix := fmt.Sprintf("llm.input_messages.%d.message.", i)
		attrs = append(attrs,
			attribute.String(prefix+"role", msg.Role),
			attribute.String(prefix+"content", messageText(ctx, msg.Content)),
		)
		for c, call := range msg.ToolCalls {
			prefix := fmt.Sprintf("%stool_calls.%d.tool_call.", prefix, c)
			attrs = append(attrs,
				attribute.String(prefix+"function.name", call.Name),
				attribute.String(prefix+"function.arguments", messageText(ctx, call.Arguments)),
				attribute.String(prefix+"id", call.ID),
			)
		}
	}
	return attrs
}

// messageText is s as a span may carry it: with its secrets hidden, and cut
// to maxMessageBytes. Secrets are hidden first, since a cut could leave part
// of one that redact no longer recognizes.
func messageText(ctx context.Context, s string) string {
	s = redact.Hide(ctx, s)
	if len(s) <= maxMessageBytes {
		return s
	}
	cut := maxMessageBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return fmt.Sprintf("%s\n[truncated: %d of %d bytes]", s[:cut], cut, len(s))
}

// Step is one request to a model. A nil Step means tracing is off.
type Step struct {
	span   trace.Span
	tracer *Tracer
}

// runSpanName names a turn's span after its number and the start of its
// prompt, the way a tracing back end shows turns: "Turn 3: fix the bug".
func runSpanName(turn int, prompt string) string {
	title := strings.Join(strings.Fields(prompt), " ")
	if r := []rune(title); len(r) > 80 {
		title = string(r[:77]) + "..."
	}
	if title == "" {
		return fmt.Sprintf("Turn %d", turn)
	}
	return fmt.Sprintf("Turn %d: %s", turn, title)
}

// StartStep starts the span for a model request and returns the context to
// make the request in. It is a child of the run, and the tool calls the
// request goes on to make are its children. Of prompt, the span records what
// is new to the run (see Prompt), and only when text is captured; how many
// messages the request carried is recorded either way.
func (t *Tracer) StartStep(ctx context.Context, model string, prompt Prompt) (context.Context, *Step) {
	if !t.Enabled() {
		return ctx, nil
	}
	t.mu.Lock()
	attrs := []attribute.KeyValue{
		attribute.String("openinference.span.kind", "LLM"),
		attribute.String("gen_ai.request.model", model),
		attribute.String("llm.model_name", model),
		attribute.String("gen_ai.agent.name", t.agentName),
		attribute.String("output.mime_type", "text/plain"),
		attribute.Int("crush.prompt.message_count", prompt.Total),
	}
	t.mu.Unlock()
	first := true
	if run := runFrom(ctx); run != nil {
		attrs = append(attrs, run.sessionAttr(), run.conversationAttr())
		first = !run.hasStep()
	}
	if t.capturesText() {
		attrs = append(attrs, prompt.attrs(ctx, first)...)
	}
	ctx, span := t.tracer().Start(ctx, "crush.llm_request", trace.WithAttributes(attrs...))
	step := &Step{span: span, tracer: t}
	if run := runFrom(ctx); run != nil {
		sc := span.SpanContext()
		run.mu.Lock()
		run.step = &sc
		run.mu.Unlock()
	}
	return ctx, step
}

// SetUsage records the tokens the model reported for the step.
func (s *Step) SetUsage(usage Usage) {
	if s == nil {
		return
	}
	s.span.SetAttributes(
		attribute.Int64("gen_ai.usage.input_tokens", usage.InputTokens),
		attribute.Int64("gen_ai.usage.output_tokens", usage.OutputTokens),
		attribute.Int64("gen_ai.usage.total_tokens", usage.TotalTokens),
		attribute.Int64("gen_ai.usage.reasoning_tokens", usage.ReasoningTokens),
		attribute.Int64("gen_ai.usage.cache_read_input_tokens", usage.CacheReadTokens),
		attribute.Int64("gen_ai.usage.cache_creation_input_tokens", usage.CacheCreationTokens),
	)
}

// SetResponseID records the provider's response id for the step, so a tracing
// back end can tie the step to the gateway's spend record for the call.
func (s *Step) SetResponseID(id string) {
	if s == nil || id == "" {
		return
	}
	s.span.SetAttributes(attribute.String("gen_ai.response.id", id))
}

// End closes the step's span with the text the model replied and the error
// that ended the stream, if one did. A step cut off by a cancelled run is not
// an error.
func (s *Step) End(ctx context.Context, output string, err error) {
	if s == nil {
		return
	}
	if output := redact.Hide(ctx, output); s.tracer.capturesText() && output != "" {
		s.span.SetAttributes(attribute.String("output.value", output))
	}
	end(ctx, s.span, err, cancelled(ctx, err))
}

// Usage is the token count of a model step.
type Usage struct {
	InputTokens         int64
	OutputTokens        int64
	TotalTokens         int64
	ReasoningTokens     int64
	CacheCreationTokens int64
	CacheReadTokens     int64
}

// Inject adds the trace context of ctx to headers as traceparent and
// tracestate, so a gateway receiving the request can tie what it spent on it
// to this step. It never writes to the map it is given, and does nothing
// outside a run.
func Inject(ctx context.Context, headers map[string]string) map[string]string {
	if !InRun(ctx) {
		return headers
	}
	out := make(map[string]string, len(headers)+2)
	for k, v := range headers {
		out[k] = v
	}
	propagation.TraceContext{}.Inject(ctx, propagation.MapCarrier(out))
	return out
}

// Tool is one call to a tool. A nil Tool means tracing is off.
type Tool struct {
	span   trace.Span
	tracer *Tracer
}

// StartTool starts the span for a tool call and returns the context to run
// the tool in. The span is a child of the model step that requested the call
// when there is one, and of the run otherwise. id is the tool call's id, set
// as tool.id and gen_ai.tool.call.id so a back end can match the call to its
// result. The span is named with the tool's canonical name (see
// canonicalToolName) so LiteLLM Lens sorts the call into a task type; the
// real tool name stays in tool.name.
func (t *Tracer) StartTool(ctx context.Context, name, input, id string) (context.Context, *Tool) {
	if !t.Enabled() {
		return ctx, nil
	}
	attrs := []attribute.KeyValue{
		attribute.String("openinference.span.kind", "TOOL"),
		attribute.String("tool.name", name),
		attribute.String("gen_ai.operation.name", "execute_tool"),
		attribute.String("gen_ai.tool.name", name),
		attribute.String("input.mime_type", "text/plain"),
	}
	if id != "" {
		attrs = append(attrs,
			attribute.String("tool.id", id),
			attribute.String("gen_ai.tool.call.id", id),
		)
	}
	if run := runFrom(ctx); run != nil {
		attrs = append(attrs, run.sessionAttr(), run.conversationAttr())
		ctx = run.stepParent(ctx)
	}
	t.mu.Lock()
	attrs = append(attrs, attribute.String("gen_ai.agent.name", t.agentName))
	t.mu.Unlock()
	if t.capturesText() {
		attrs = append(attrs, attribute.String("input.value", redact.Hide(ctx, input)))
	}
	ctx, span := t.tracer().Start(ctx, canonicalToolName(name), trace.WithAttributes(attrs...))
	return ctx, &Tool{span: span, tracer: t}
}

// canonicalToolName maps Crush's lowercase tool names onto the bare names
// LiteLLM Lens's task classifier recognises, so a run's tool calls sort into
// task types the way Claude Code's do. Tools it does not name pass through
// unchanged and simply contribute no task kind.
func canonicalToolName(name string) string {
	switch name {
	case "bash":
		return "Bash"
	case "edit":
		return "Edit"
	case "multiedit":
		return "MultiEdit"
	case "write":
		return "Write"
	case "grep":
		return "Grep"
	case "glob":
		return "Glob"
	case "web_search":
		return "WebSearch"
	case "todos":
		return "TodoWrite"
	default:
		return name
	}
}

// End closes the tool's span with what the tool returned. isError marks a
// result the tool reported as a failure without returning a Go error. A call
// cut off by a cancelled run is not an error.
func (t *Tool) End(ctx context.Context, output string, err error, isError bool) {
	if t == nil {
		return
	}
	if output := redact.Hide(ctx, output); t.tracer.capturesText() && output != "" {
		t.span.SetAttributes(
			attribute.String("output.mime_type", "text/plain"),
			attribute.String("output.value", output),
		)
	}
	if isError && err == nil {
		err = errTool
	}
	end(ctx, t.span, err, cancelled(ctx, err))
}

func (t *Tracer) tracer() trace.Tracer {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.tr
}

func (t *Tracer) capturesText() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.captureText
}

// cancelled reports whether a step or a tool call ended because its run was
// cancelled, which is how the user stopped it and not a failure of its own.
// A deadline is not a cancellation: it is a failure, and the span says so.
func cancelled(ctx context.Context, err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled)
}

// end closes a span as ok, cancelled or failed. An error's text goes through
// redact as the output does: a provider's or a tool's error can quote a prompt
// or a URL with a credential in it, whether or not text is being captured.
func end(ctx context.Context, span trace.Span, err error, cancelled bool) {
	switch {
	case cancelled:
		span.SetAttributes(attribute.Bool("crush.cancelled", true))
	case err == nil:
		span.SetStatus(codes.Ok, "")
	default:
		msg := redact.Hide(ctx, err.Error())
		span.SetStatus(codes.Error, msg)
		span.RecordError(errors.New(msg))
	}
	span.End()
}
