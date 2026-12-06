//go:build liteprovider

package openaicompat

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"

	"github.com/andybalholm/brotli"

	"charm.land/fantasy"

	"github.com/charmbracelet/crush/internal/agent/liteprovider/openai"
	"github.com/charmbracelet/crush/internal/agent/liteprovider/sse"
	"github.com/charmbracelet/crush/internal/agent/liteprovider/transport"
)

// RequestEncoding identifies a Content-Encoding used for request bodies.
type RequestEncoding string

const (
	// EncodingGzip compresses request bodies with gzip.
	EncodingGzip RequestEncoding = "gzip"
	// EncodingBrotli compresses request bodies with brotli.
	EncodingBrotli RequestEncoding = "br"
)

type options struct {
	baseURL          string
	apiKey           string
	name             string
	metadataName     string
	userAgent        string
	headers          map[string]string
	httpClient       *http.Client
	objectMode       fantasy.ObjectMode
	extraBody        map[string]any
	query            map[string]string
	disableAuth      bool
	useResponses     bool
	responsesAPIFunc func(string) bool
	compression      []RequestEncoding
	compressor       *requestCompressor
	headerFunc       openai.LanguageModelHeaderFunc

	prepareCall  PrepareCallFunc
	streamExtra  StreamExtraFunc
	extraContent ExtraContentFunc
	toPrompt     ToPromptFunc
	usageFunc    UsageFunc
	streamUsage  StreamUsageFunc
	cacheControl CacheControlFunc
}

// Option configures the OpenAI-compatible provider.
type Option = func(*options)

// WithBaseURL sets the base URL.
func WithBaseURL(baseURL string) Option {
	return func(o *options) { o.baseURL = baseURL }
}

// WithAPIKey sets the API key.
func WithAPIKey(apiKey string) Option {
	return func(o *options) { o.apiKey = apiKey }
}

// WithName sets the provider name.
func WithName(name string) Option {
	return func(o *options) { o.name = name }
}

// WithMetadataName sets the provider metadata key.
func WithMetadataName(name string) Option {
	return func(o *options) { o.metadataName = name }
}

// WithHeaders sets request headers.
func WithHeaders(headers map[string]string) Option {
	return func(o *options) {
		for k, v := range headers {
			o.headers[k] = v
		}
	}
}

// HTTPClient is the HTTP client type accepted by WithHTTPClient.
type HTTPClient = *http.Client

// WithHTTPClient sets the HTTP client.
func WithHTTPClient(client HTTPClient) Option {
	return func(o *options) { o.httpClient = client }
}

// WithUserAgent sets an explicit User-Agent header.
func WithUserAgent(ua string) Option {
	return func(o *options) { o.userAgent = ua }
}

// WithObjectMode sets the object generation mode.
func WithObjectMode(mode fantasy.ObjectMode) Option {
	return func(o *options) { o.objectMode = mode }
}

// WithExtraBody merges extra fields into every request body.
func WithExtraBody(extra map[string]any) Option {
	return func(o *options) { mergeMap(o.extraBody, extra) }
}

// WithQueryParam adds a query parameter to every request.
func WithQueryParam(key, value string) Option {
	return func(o *options) { o.query[key] = value }
}

// WithDisableAuthorization suppresses the Authorization header.
func WithDisableAuthorization() Option {
	return func(o *options) { o.disableAuth = true }
}

// WithUseResponsesAPI enables the Responses API for matching models.
func WithUseResponsesAPI() Option {
	return func(o *options) { o.useResponses = true }
}

// WithResponsesAPIFunc sets a custom Responses API model filter.
func WithResponsesAPIFunc(fn func(modelID string) bool) Option {
	return func(o *options) { o.responsesAPIFunc = fn }
}

// WithRequestCompression compresses request bodies, most preferred first.
func WithRequestCompression(encodings ...RequestEncoding) Option {
	return func(o *options) { o.compression = append(o.compression, encodings...) }
}

// WithLanguageModelHeaderFunc sets the response header function.
func WithLanguageModelHeaderFunc(fn openai.LanguageModelHeaderFunc) Option {
	return func(o *options) { o.headerFunc = fn }
}

// WithPrepareCallFunc sets the request preparation hook.
func WithPrepareCallFunc(fn PrepareCallFunc) Option {
	return func(o *options) { o.prepareCall = fn }
}

// WithStreamExtraFunc sets the streaming extra hook.
func WithStreamExtraFunc(fn StreamExtraFunc) Option {
	return func(o *options) { o.streamExtra = fn }
}

// WithExtraContentFunc sets the non-streaming extra content hook.
func WithExtraContentFunc(fn ExtraContentFunc) Option {
	return func(o *options) { o.extraContent = fn }
}

// WithToPromptFunc sets the prompt conversion hook.
func WithToPromptFunc(fn ToPromptFunc) Option {
	return func(o *options) { o.toPrompt = fn }
}

// WithUsageFunc sets the non-streaming usage hook.
func WithUsageFunc(fn UsageFunc) Option {
	return func(o *options) { o.usageFunc = fn }
}

// WithStreamUsageFunc sets the streaming usage hook.
func WithStreamUsageFunc(fn StreamUsageFunc) Option {
	return func(o *options) { o.streamUsage = fn }
}

// WithCacheControlFunc sets the cache-control hook used by the prompt builder.
func WithCacheControlFunc(fn CacheControlFunc) Option {
	return func(o *options) { o.cacheControl = fn }
}

type provider struct {
	options options
}

// New creates a new OpenAI-compatible provider.
func New(opts ...Option) (fantasy.Provider, error) {
	o := options{
		name:         Name,
		metadataName: Name,
		headers:      map[string]string{},
		extraBody:    map[string]any{},
		query:        map[string]string{},
		objectMode:   fantasy.ObjectModeTool,
		prepareCall:  DefaultPrepareCallFunc,
		streamExtra:  DefaultStreamExtraFunc,
		extraContent: DefaultExtraContentFunc,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	if o.metadataName == Name && o.name != Name {
		o.metadataName = o.name
	}
	if o.objectMode == fantasy.ObjectModeAuto || o.objectMode == fantasy.ObjectModeJSON {
		o.objectMode = fantasy.ObjectModeTool
	}
	if len(o.compression) > 0 {
		o.compressor = newRequestCompressor()
	}
	return &provider{options: o}, nil
}

// Name implements fantasy.Provider.
func (p *provider) Name() string {
	return p.options.name
}

// LanguageModel implements fantasy.Provider.
func (p *provider) LanguageModel(_ context.Context, modelID string) (fantasy.LanguageModel, error) {
	return &languageModel{
		id:      modelID,
		options: p.options,
	}, nil
}

type languageModel struct {
	id      string
	options options
}

func (m *languageModel) Provider() string { return m.options.name }
func (m *languageModel) Model() string    { return m.id }

func (m *languageModel) Generate(ctx context.Context, call fantasy.Call) (*fantasy.Response, error) {
	params, warnings, err := m.buildParams(call, false)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("marshal request body: %w", err)
	}
	resp, err := m.doRequest(ctx, call, body)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode >= 400 {
		return nil, transport.ErrorFromResponse(resp)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response body: %w", err)
	}

	var wire wireResponse
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, fmt.Errorf("unmarshal response body: %w", err)
	}

	choice := wire.choices()[0]
	chunk := Chunk{
		ID:       wire.ID,
		Choices:  []Choice{choice},
		Usage:    wire.Usage,
		Provider: wire.Provider,
		Raw:      wire.raw(),
	}
	content := m.options.extraContent(choice)
	if choice.Message.Content != "" {
		content = append(content, fantasy.TextContent{Text: choice.Message.Content})
	}
	for _, tc := range choice.Message.ToolCalls {
		content = append(content, fantasy.ToolCallContent{
			ToolCallID: tc.ID,
			ToolName:   tc.Function.Name,
			Input:      tc.Function.Arguments,
		})
	}

	usage, metadata := m.usage(chunk)
	if m.options.headerFunc != nil {
		if openaiMetadata, ok := metadata.(*openai.ProviderMetadata); ok {
			m.options.headerFunc(resp.Header.Clone(), openaiMetadata)
		}
	}

	return &fantasy.Response{
		Content:          content,
		FinishReason:     mapFinishReason(choice.FinishReason, len(choice.Message.ToolCalls) > 0),
		Usage:            usage,
		Warnings:         warnings,
		ProviderMetadata: fantasy.ProviderMetadata{m.options.metadataName: metadata},
	}, nil
}

func (m *languageModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	params, warnings, err := m.buildParams(call, true)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("marshal request body: %w", err)
	}
	resp, err := m.doRequest(ctx, call, body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		defer resp.Body.Close() //nolint:errcheck
		return nil, transport.ErrorFromResponse(resp)
	}
	header := resp.Header.Clone()

	return func(yield func(fantasy.StreamPart) bool) {
		defer resp.Body.Close() //nolint:errcheck

		if len(warnings) > 0 {
			if !yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeWarnings, Warnings: warnings}) {
				return
			}
		}

		type streamedTool struct {
			id        string
			name      string
			arguments string
		}
		toolCalls := map[int64]*streamedTool{}
		var order []int64
		var finishReason string
		var usage fantasy.Usage
		metadata := fantasy.ProviderMetadata{}
		extraContext := map[string]any{}
		isActiveText := false

		decoder := sse.NewDecoder(resp.Body)
		for {
			event, err := decoder.Next()
			if err != nil {
				if errors.Is(err, io.EOF) {
					break
				}
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: err})
				return
			}
			data := bytes.TrimSpace(event.Data)
			if len(data) == 0 {
				continue
			}
			if bytes.Equal(data, []byte("[DONE]")) {
				break
			}
			var wire wireChunk
			if err := json.Unmarshal(data, &wire); err != nil {
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: err})
				return
			}
			chunk := wire.toChunk()
			updated, cont := m.options.streamExtra(chunk, yield, extraContext)
			if !cont {
				return
			}
			extraContext = updated
			if chunk.Usage != nil && chunk.Usage.TotalTokens != 0 {
				usage, metadata = m.streamUsage(chunk, metadata)
			}
			for _, choice := range chunk.Choices {
				if choice.FinishReason != "" {
					finishReason = choice.FinishReason
				}
				if choice.Delta.Content != "" {
					if !isActiveText {
						isActiveText = true
						if !yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "0"}) {
							return
						}
					}
					if !yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "0", Delta: choice.Delta.Content}) {
						return
					}
				}
				for _, tc := range choice.Delta.ToolCalls {
					var index int64
					if tc.Index != nil {
						index = *tc.Index
					}
					if isActiveText {
						isActiveText = false
						if !yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "0"}) {
							return
						}
					}
					existing, ok := toolCalls[index]
					if !ok {
						id := tc.ID
						if id == "" {
							id = fmt.Sprintf("tool-call-%d", index)
						}
						existing = &streamedTool{id: id, name: tc.Function.Name}
						toolCalls[index] = existing
						order = append(order, index)
						if !yield(fantasy.StreamPart{
							Type:         fantasy.StreamPartTypeToolInputStart,
							ID:           id,
							ToolCallName: tc.Function.Name,
						}) {
							return
						}
					}
					if tc.Function.Arguments != "" {
						existing.arguments += tc.Function.Arguments
						if !yield(fantasy.StreamPart{
							Type:  fantasy.StreamPartTypeToolInputDelta,
							ID:    existing.id,
							Delta: tc.Function.Arguments,
						}) {
							return
						}
					}
				}
			}
		}

		if isActiveText {
			isActiveText = false
			if !yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "0"}) {
				return
			}
		}

		mapped := mapFinishReason(finishReason, len(toolCalls) > 0)
		suppressed := mapped == fantasy.FinishReasonLength ||
			mapped == fantasy.FinishReasonError ||
			mapped == fantasy.FinishReasonContentFilter
		for _, index := range order {
			tc := toolCalls[index]
			if !yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeToolInputEnd, ID: tc.id}) {
				return
			}
			if !suppressed {
				if !yield(fantasy.StreamPart{
					Type:          fantasy.StreamPartTypeToolCall,
					ID:            tc.id,
					ToolCallName:  tc.name,
					ToolCallInput: tc.arguments,
				}) {
					return
				}
			}
		}

		if m.options.headerFunc != nil && len(metadata) > 0 {
			if openaiMetadata, ok := metadata[m.options.metadataName].(*openai.ProviderMetadata); ok {
				m.options.headerFunc(header, openaiMetadata)
			}
		}
		yield(fantasy.StreamPart{
			Type:             fantasy.StreamPartTypeFinish,
			Usage:            usage,
			FinishReason:     mapped,
			ProviderMetadata: metadata,
		})
	}, nil
}

func (m *languageModel) GenerateObject(ctx context.Context, call fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
	if m.options.objectMode == fantasy.ObjectModeText {
		return generateObjectWithText(ctx, m, call)
	}
	return generateObjectWithTool(ctx, m, call)
}

func (m *languageModel) StreamObject(ctx context.Context, call fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	if m.options.objectMode == fantasy.ObjectModeText {
		return streamObjectWithText(ctx, m, call)
	}
	return streamObjectWithTool(ctx, m, call)
}

func (m *languageModel) buildParams(call fantasy.Call, stream bool) (map[string]any, []fantasy.CallWarning, error) {
	var (
		messages []PromptMessage
		warnings []fantasy.CallWarning
	)
	if m.options.toPrompt != nil {
		messages, warnings = m.options.toPrompt(call.Prompt, m.options.name, m.id)
	} else {
		messages, warnings = BuildMessages(call.Prompt, m.options.cacheControl)
	}
	params := map[string]any{
		"model":    m.id,
		"messages": messages,
	}
	if stream {
		params["stream"] = true
		params["stream_options"] = map[string]any{"include_usage": true}
	}
	if call.MaxOutputTokens != nil {
		params["max_tokens"] = *call.MaxOutputTokens
	}
	if call.Temperature != nil {
		params["temperature"] = *call.Temperature
	}
	if call.TopP != nil {
		params["top_p"] = *call.TopP
	}
	if call.PresencePenalty != nil {
		params["presence_penalty"] = *call.PresencePenalty
	}
	if call.FrequencyPenalty != nil {
		params["frequency_penalty"] = *call.FrequencyPenalty
	}
	if len(call.Tools) > 0 {
		params["tools"] = toolsToWire(call.Tools)
	}
	if call.ToolChoice != nil {
		params["tool_choice"] = string(*call.ToolChoice)
	}

	prepareWarnings, err := m.options.prepareCall(m, params, call)
	if err != nil {
		return nil, nil, err
	}
	warnings = append(warnings, prepareWarnings...)
	mergeMap(params, m.options.extraBody)
	return params, warnings, nil
}

func (m *languageModel) doRequest(ctx context.Context, call fantasy.Call, body []byte) (*http.Response, error) {
	endpoint, err := m.endpoint()
	if err != nil {
		return nil, err
	}
	client := m.options.httpClient
	if client == nil {
		client = http.DefaultClient
	}

	start := 0
	if m.options.compressor != nil && len(body) >= requestCompressionMinBytes {
		start = int(m.options.compressor.settled.Load())
	} else {
		start = len(m.options.compression)
	}

	attempted := false
	for i := start; i < len(m.options.compression); i++ {
		encoded, ok := encodeBody(body, m.options.compression[i])
		if !ok {
			continue
		}
		attempted = true
		resp, err := m.sendRequest(ctx, client, endpoint, call, encoded, m.options.compression[i])
		if err != nil {
			return nil, err
		}
		if isBodyRejected(resp) {
			drainAndClose(resp)
			continue
		}
		m.options.compressor.settled.Store(int64(i))
		return resp, nil
	}

	resp, err := m.sendRequest(ctx, client, endpoint, call, body, "")
	if err != nil {
		return nil, err
	}
	if attempted && !isBodyRejected(resp) {
		m.options.compressor.settled.Store(int64(len(m.options.compression)))
	}
	return resp, nil
}

func (m *languageModel) sendRequest(ctx context.Context, client *http.Client, endpoint string, call fantasy.Call, body []byte, encoding RequestEncoding) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if encoding != "" {
		req.Header.Set("Content-Encoding", string(encoding))
	}
	userAgent := call.UserAgent
	if userAgent == "" {
		userAgent = m.options.userAgent
	}
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	for key, value := range m.options.headers {
		req.Header.Set(key, value)
	}
	if !m.options.disableAuth && m.options.apiKey != "" && req.Header.Get("Authorization") == "" {
		req.Header.Set("Authorization", "Bearer "+m.options.apiKey)
	}
	for key, value := range call.Headers {
		req.Header.Set(key, value)
	}
	return client.Do(req)
}

func (m *languageModel) endpoint() (string, error) {
	base := strings.TrimRight(m.options.baseURL, "/")
	if base == "" {
		base = openai.DefaultURL
	}
	base += "/chat/completions"
	if len(m.options.query) == 0 {
		return base, nil
	}
	parsed, err := url.Parse(base)
	if err != nil {
		return "", fmt.Errorf("parse base URL: %w", err)
	}
	query := parsed.Query()
	for key, value := range m.options.query {
		query.Set(key, value)
	}
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

func (m *languageModel) usage(chunk Chunk) (fantasy.Usage, fantasy.ProviderOptionsData) {
	if m.options.usageFunc != nil {
		return m.options.usageFunc(chunk)
	}
	usage := usageFromChunk(chunk)
	return usage, defaultMetadata(chunk)
}

func (m *languageModel) streamUsage(chunk Chunk, metadata fantasy.ProviderMetadata) (fantasy.Usage, fantasy.ProviderMetadata) {
	if m.options.streamUsage != nil {
		return m.options.streamUsage(chunk, nil, metadata)
	}
	usage := usageFromChunk(chunk)
	metadata = fantasy.ProviderMetadata{m.options.metadataName: defaultMetadata(chunk)}
	return usage, metadata
}

func defaultMetadata(chunk Chunk) *openai.ProviderMetadata {
	metadata := &openai.ProviderMetadata{}
	if chunk.Usage != nil {
		metadata.ExtraFields = chunk.Usage.ExtraFields
	}
	return metadata
}

func usageFromChunk(chunk Chunk) fantasy.Usage {
	if chunk.Usage == nil {
		return fantasy.Usage{}
	}
	usage := chunk.Usage
	inputTokens := max(usage.PromptTokens-usage.PromptTokensDetails.CachedTokens, 0)
	outputTokens, totalTokens := openai.FoldDisjointReasoning(
		usage.CompletionTokens,
		usage.CompletionTokensDetails.ReasoningTokens,
		usage.TotalTokens,
	)
	return fantasy.Usage{
		InputTokens:     inputTokens,
		OutputTokens:    outputTokens,
		TotalTokens:     totalTokens,
		ReasoningTokens: usage.CompletionTokensDetails.ReasoningTokens,
		CacheReadTokens: usage.PromptTokensDetails.CachedTokens,
	}
}

func mapFinishReason(reason string, hasToolCalls bool) fantasy.FinishReason {
	switch reason {
	case "stop":
		return fantasy.FinishReasonStop
	case "length":
		return fantasy.FinishReasonLength
	case "tool_calls", "function_call":
		return fantasy.FinishReasonToolCalls
	case "content_filter":
		return fantasy.FinishReasonContentFilter
	case "":
		if hasToolCalls {
			return fantasy.FinishReasonToolCalls
		}
		return fantasy.FinishReasonUnknown
	default:
		return fantasy.FinishReasonOther
	}
}

const (
	// requestCompressionMinBytes leaves short bodies alone: compressing a
	// few hundred bytes of JSON saves nothing and costs a header.
	requestCompressionMinBytes = 1024
	// requestCompressionGzipLevel balances ratio against CPU on the request
	// path.
	requestCompressionGzipLevel = 6
	// requestCompressionBrotliLevel balances ratio against latency.
	requestCompressionBrotliLevel = 4
)

// requestCompressor carries the encoding preference list and the index the
// server has accepted so far, so a gzip-only server costs one refused brotli
// request per client rather than one per request.
type requestCompressor struct {
	settled atomic.Int64
}

func newRequestCompressor() *requestCompressor {
	return &requestCompressor{}
}

// encodeBody compresses body with enc, reporting whether the result is worth
// sending: incompressible JSON would spend the header and the server's
// inflation for nothing.
func encodeBody(body []byte, enc RequestEncoding) ([]byte, bool) {
	switch enc {
	case EncodingGzip:
		var buf bytes.Buffer
		writer, err := gzip.NewWriterLevel(&buf, requestCompressionGzipLevel)
		if err != nil {
			return nil, false
		}
		if _, err := writer.Write(body); err != nil {
			return nil, false
		}
		if err := writer.Close(); err != nil {
			return nil, false
		}
		if buf.Len() >= len(body) {
			return nil, false
		}
		return buf.Bytes(), true
	case EncodingBrotli:
		var buf bytes.Buffer
		writer := brotli.NewWriterLevel(&buf, requestCompressionBrotliLevel)
		if _, err := writer.Write(body); err != nil {
			return nil, false
		}
		if err := writer.Close(); err != nil {
			return nil, false
		}
		if buf.Len() >= len(body) {
			return nil, false
		}
		return buf.Bytes(), true
	default:
		return nil, false
	}
}

// isBodyRejected reports whether the server refused the request body itself,
// the only statuses where replaying with another encoding is safe.
func isBodyRejected(resp *http.Response) bool {
	return resp.StatusCode == http.StatusBadRequest ||
		resp.StatusCode == http.StatusUnsupportedMediaType
}

// drainAndClose empties resp so the connection can be reused before a retry.
func drainAndClose(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
}

func toolsToWire(tools []fantasy.Tool) []map[string]any {
	var out []map[string]any
	for _, tool := range tools {
		function, ok := tool.(fantasy.FunctionTool)
		if !ok {
			continue
		}
		out = append(out, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        function.Name,
				"description": function.Description,
				"parameters":  function.InputSchema,
			},
		})
	}
	return out
}

func base64Encode(data []byte) string {
	return base64.StdEncoding.EncodeToString(data)
}

type wireResponse struct {
	ID       string          `json:"id"`
	Provider string          `json:"provider"`
	Choices  []wireChoice    `json:"choices"`
	Usage    *Usage          `json:"usage,omitempty"`
	Raw      json.RawMessage `json:"-"`
}

func (w *wireResponse) UnmarshalJSON(data []byte) error {
	type plain wireResponse
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	p.Raw = append(json.RawMessage(nil), data...)
	*w = wireResponse(p)
	return nil
}

type wireChoice struct {
	Index        int             `json:"index"`
	Message      Message         `json:"message"`
	Delta        Delta           `json:"delta"`
	FinishReason string          `json:"finish_reason"`
	Raw          json.RawMessage `json:"-"`
}

type wireChunk struct {
	ID       string          `json:"id"`
	Provider string          `json:"provider"`
	Choices  []wireChoice    `json:"choices"`
	Usage    *Usage          `json:"usage,omitempty"`
	Raw      json.RawMessage `json:"-"`
}

func (w *wireChunk) UnmarshalJSON(data []byte) error {
	type plain wireChunk
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	p.Raw = append(json.RawMessage(nil), data...)
	*w = wireChunk(p)
	return nil
}

func (w wireResponse) choices() []Choice {
	if len(w.Choices) == 0 {
		return []Choice{{}}
	}
	out := make([]Choice, len(w.Choices))
	rawChoices := rawChoices(w.Raw)
	for i, choice := range w.Choices {
		raw := choice.Raw
		if len(raw) == 0 && i < len(rawChoices) {
			raw = rawChoices[i]
		}
		if len(raw) == 0 {
			raw, _ = json.Marshal(choice)
		}
		out[i] = Choice{
			Index:        choice.Index,
			Message:      choice.Message,
			Delta:        choice.Delta,
			FinishReason: choice.FinishReason,
			Raw:          raw,
		}
	}
	return out
}

func (w wireResponse) raw() map[string]json.RawMessage {
	var out map[string]json.RawMessage
	if len(w.Raw) > 0 {
		_ = json.Unmarshal(w.Raw, &out)
	}
	return out
}

func (w wireChunk) toChunk() Chunk {
	choices := make([]Choice, len(w.Choices))
	rawChoices := rawChoices(w.Raw)
	for i, choice := range w.Choices {
		raw := choice.Raw
		if len(raw) == 0 && i < len(rawChoices) {
			raw = rawChoices[i]
		}
		if len(raw) == 0 {
			raw, _ = json.Marshal(choice)
		}
		choices[i] = Choice{
			Index:        choice.Index,
			Message:      choice.Message,
			Delta:        choice.Delta,
			FinishReason: choice.FinishReason,
			Raw:          raw,
		}
	}
	var raw map[string]json.RawMessage
	if len(w.Raw) > 0 {
		_ = json.Unmarshal(w.Raw, &raw)
	}
	return Chunk{
		ID:       w.ID,
		Choices:  choices,
		Usage:    w.Usage,
		Provider: w.Provider,
		Raw:      raw,
	}
}

func rawChoices(raw json.RawMessage) []json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	var object struct {
		Choices []json.RawMessage `json:"choices"`
	}
	if err := json.Unmarshal(raw, &object); err != nil {
		return nil
	}
	return object.Choices
}
